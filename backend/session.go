package backend

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"time"

	"github.com/orzogc/acfundanmu"
	"github.com/segmentio/encoding/json"
	"github.com/valyala/fastjson"
)

type session struct {
	client          *acfundanmu.AcFunLive
	ctx             context.Context
	cancel          context.CancelFunc
	uid             int64
	obsLive         obsLiveOutput
	room            *acfundanmu.UserLiveInfo
	roomErr         error
	lastEndedLiveID string
}

func (s *session) userID() string {
	return strconv.FormatInt(s.uid, 10)
}

func sessionResponse(kind int, reqID, userID string) string {
	return fmt.Sprintf(respJSON, kind, quote(reqID), `{"userID":`+quote(userID)+`}`)
}

func (s *Server) loadSession() (*session, error) {
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}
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
	client, err := newAcFunLiveWithRetry(acfundanmu.SetTokenInfo(&token), acfundanmu.SetDanmuClient(s.danmuClient()))
	if err != nil {
		return nil, err
	}
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}
	s.installSession(client)
	return s.session, nil
}

func (s *Server) restoreSavedSession() {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if _, err := s.loadSession(); err != nil && s.ctx.Err() == nil {
		log.Print("AcFun 会话未能在启动时恢复，可以在主窗口重试或重新登录")
	}
}

func (s *Server) installSession(client *acfundanmu.AcFunLive) {
	if client == nil {
		s.session = nil
		s.view.changeAccount(nil, "")
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	account := &session{client: client, ctx: ctx, cancel: cancel, uid: client.GetUserID()}
	s.session = account
	s.view.changeAccount(account, account.userID())
	go s.watchRoom(account)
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
	if ctx.Err() != nil || s.ctx.Err() != nil || s.sessionRevision != revision {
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

func (conn *wsConn) handleSessionCommand(ctx context.Context, kind int, reqID string, v *fastjson.Value) {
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
	if conn.account != account {
		conn.account = account
		conn.client = &acLive{conn: conn, ac: account.client}
	}
	ac := conn.client
	switch kind {
	case restartDanmuType:
		liveID := string(v.GetStringBytes("data", "liveID"))
		if !s.view.canComment(account, liveID) {
			fail(invalidReqData, "直播场次已变更或暂未确认")
			return
		}
		s.reconcileDanmu(account, liveID, true)
		reply(fmt.Sprintf(respNoDataJSON, kind, quote(reqID)))
	case sendCommentType:
		uid := v.GetInt64("data", "liverUID")
		if uid != account.uid || !s.view.canComment(account, string(v.GetStringBytes("data", "liveID"))) {
			fail(invalidReqData, "当前直播间已变更或状态待确认，请稍后再发送")
			return
		}
		reply(ac.sendComment(v, reqID))
	case getUserLiveInfoType:
		if v.GetInt64("data", "userID") == account.uid {
			if v.GetBool("data", "refresh") {
				s.refreshRoom(account)
			}
			reply(account.roomReply(reqID))
		} else {
			reply(ac.getUserLiveInfo(v, reqID))
		}
	case getLiveCutInfoType:
		reply(ac.getLiveCutInfo(v, reqID))
	case getLiveJournalType:
		view, err := s.journal.view(account.uid, v.GetInt("data", "revision"), time.Now())
		if err != nil {
			fail(reqHandleErr, err.Error())
			return
		}
		data, err := json.Marshal(view)
		if err != nil {
			fail(reqHandleErr, err.Error())
			return
		}
		reply(fmt.Sprintf(respJSON, kind, quote(reqID), data))
	case deleteLiveRecordType:
		liveID := string(v.GetStringBytes("data", "liveID"))
		if liveID == "" {
			fail(invalidReqData, "缺少直播场次")
			return
		}
		if err := s.journal.remove(account.uid, liveID, time.Now()); err != nil {
			fail(reqHandleErr, err.Error())
			return
		}
		reply(fmt.Sprintf(respNoDataJSON, kind, quote(reqID)))
	default:
		if handle, ok := cmdDispatch[kind]; ok {
			if kind == startLiveType || kind == stopLiveType {
				output := s.observeOBSOutput()
				response := handle(ac, v, reqID)
				s.observeBroadcastReply(account, kind, string(v.GetStringBytes("data", "liveID")), string(v.GetStringBytes("data", "title")), output, response)
				reply(response)
			} else {
				reply(handle(ac, v, reqID))
			}
		} else {
			fail(invalidReqType, "Unknown request type")
		}
	}
}
