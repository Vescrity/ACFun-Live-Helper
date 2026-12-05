package backend

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"

	"github.com/orzogc/acfundanmu"
	"github.com/segmentio/encoding/json"
	"github.com/valyala/fastjson"
)

type session struct {
	client  *acfundanmu.AcFunLive
	ctx     context.Context
	cancel  context.CancelFunc
	obsLive obsLiveOutput
}

func (s *session) userID() string {
	return strconv.FormatInt(s.client.GetUserID(), 10)
}

func sessionResponse(kind int, reqID, userID string) string {
	return fmt.Sprintf(respJSON, kind, quote(reqID), `{"userID":`+quote(userID)+`}`)
}

func (s *Server) loadSession() (*session, error) {
	if s.session != nil || s.loadCredential == nil {
		return s.session, nil
	}
	data, err := s.loadCredential()
	if err != nil || len(data) == 0 {
		return nil, err
	}
	var token acfundanmu.TokenInfo
	if err := json.Unmarshal(data, &token); err != nil || token.UserID <= 0 || len(token.Cookies) == 0 {
		return nil, errors.New("保存的 AcFun 登录凭据无效")
	}
	client, err := newAcFunLiveWithRetry(acfundanmu.SetTokenInfo(&token), acfundanmu.SetDanmuClient(danmuClient()))
	if err != nil {
		return nil, err
	}
	s.installSession(client)
	return s.session, nil
}

func (s *Server) installSession(client *acfundanmu.AcFunLive) {
	if client == nil {
		s.session = nil
		s.mini.changeAccount(nil, "")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.session = &session{client: client, ctx: ctx, cancel: cancel}
	s.mini.changeAccount(s.session, s.session.userID())
}

func (s *Server) setSession(client *acfundanmu.AcFunLive) {
	if s.session != nil {
		s.session.cancel()
		if s.obs != nil {
			s.obs.cancelAutoStart("AcFun 登录会话已变化")
		}
	}
	s.sessionRevision++
	s.installSession(client)
}

func (conn *wsConn) acceptLogin(ctx context.Context, revision uint64, client *acfundanmu.AcFunLive, kind int, reqID string) string {
	s := conn.server
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if ctx.Err() != nil || s.sessionRevision != revision {
		return fmt.Sprintf(respErrJSON, kind, quote(reqID), reqHandleErr, quote("登录已被取消或账号已切换"))
	}
	data, err := json.Marshal(client.GetTokenInfo())
	if err != nil || s.saveCredential == nil {
		return fmt.Sprintf(respErrJSON, kind, quote(reqID), reqHandleErr, quote("无法保存 AcFun 登录凭据"))
	}
	if err := s.saveCredential(data); err != nil {
		return fmt.Sprintf(respErrJSON, kind, quote(reqID), reqHandleErr, quote(err.Error()))
	}
	s.setSession(client)
	return sessionResponse(kind, reqID, s.session.userID())
}

func (conn *wsConn) handleSessionCommand(ctx context.Context, cancel context.CancelFunc, subscriptions *sync.Map, kind int, reqID string, v *fastjson.Value) {
	s := conn.server
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	reply := func(message string) { _ = conn.send(message) }
	fail := func(code int, message string) {
		reply(fmt.Sprintf(respErrJSON, kind, quote(reqID), code, quote(message)))
	}
	if ctx.Err() != nil {
		return
	}
	account, err := s.loadSession()
	if err != nil {
		fail(reqHandleErr, err.Error())
		return
	}
	if kind == getSessionType {
		userID := ""
		if account != nil {
			userID = account.userID()
		}
		reply(sessionResponse(kind, reqID, userID))
		return
	}
	if account == nil || string(v.GetStringBytes("userID")) != account.userID() {
		fail(needLogin, "主实例的 AcFun 账号已变化，请恢复会话")
		return
	}
	if kind == logoutType {
		if err := s.saveCredential(nil); err != nil {
			fail(reqHandleErr, err.Error())
			return
		}
		s.setSession(nil)
		reply(fmt.Sprintf(respNoDataJSON, kind, quote(reqID)))
		return
	}
	uid := v.GetInt64("data", "liverUID")
	if conn.account != account {
		conn.account = account
		conn.client = &acLive{conn: conn, ac: account.client}
	}
	ac := conn.client
	switch kind {
	case getDanmuType, stopDanmuType:
		if uid < 1 {
			fail(invalidReqData, "缺少直播间 UID")
			return
		}
		if kind == getDanmuType {
			conn.getDanmu(ctx, cancel, subscriptions, account, uid, reqID)
		} else {
			reply(stopDanmu(subscriptions, uid, reqID))
		}
	case sendCommentType:
		if conn.isMini && (uid != account.client.GetUserID() || !s.mini.canComment(account, string(v.GetStringBytes("data", "liveID")))) {
			fail(invalidReqData, "当前直播间已变更或状态待确认，请稍后再发送")
			return
		}
		if entry, ok := subscriptions.Load(uid); ok {
			subscription := entry.(*danmuSubscription)
			select {
			case <-subscription.ready:
				if subscription.account == account && subscription.client != nil && subscription.ctx.Err() == nil {
					ac = subscription.client
				}
			default:
			}
		}
		reply(ac.sendComment(v, reqID))
	case getLiveCutInfoType:
		reply(ac.getLiveCutInfo(v, reqID))
	default:
		if handle, ok := cmdDispatch[kind]; ok {
			switch {
			case kind == startLiveType || kind == stopLiveType || kind == getLiveStatusType ||
				(kind == getUserLiveInfoType && v.GetInt64("data", "userID") == ac.ac.GetUserID()):
				var outputID uint64
				if s.obs != nil {
					outputID = s.obs.status().OutputID
				}
				response := handle(ac, v, reqID)
				s.observeBroadcastReply(account, kind, string(v.GetStringBytes("data", "liveID")), outputID, response)
				reply(response)
			default:
				reply(handle(ac, v, reqID))
			}
		} else {
			fail(invalidReqType, "Unknown request type")
		}
	}
}
