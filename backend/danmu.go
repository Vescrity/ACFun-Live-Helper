package backend

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/orzogc/acfundanmu"
	"github.com/segmentio/encoding/json"
)

// setLiverUIDWithRetry retries on transient upstream fasthttp connection errors
// (AcFun servers occasionally close idle keep-alive conns).
func setLiverUIDWithRetry(ctx context.Context, ac *acfundanmu.AcFunLive, uid int64) (*acfundanmu.AcFunLive, error) {
	const maxAttempts = 7
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		newAC, err := ac.SetLiverUID(uid)
		if err == nil {
			return newAC, nil
		}
		lastErr = err
		msg := err.Error()
		if !isTransientUpstreamError(msg) {
			return nil, err
		}
		if attempt < maxAttempts-1 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(500*(attempt+1)) * time.Millisecond):
			}
		}
	}
	return nil, lastErr
}

func isTransientUpstreamError(msg string) bool {
	transient := []string{
		"server closed connection before returning the first response byte",
		"connection was forcibly closed",
		"broken pipe",
		"reset by peer",
		"EOF",
		"timeout",
	}
	for _, signal := range transient {
		if strings.Contains(msg, signal) {
			return true
		}
	}
	return false
}

func (ac *acLive) cacheDisplayInfo(info *acfundanmu.DisplayInfo) {
	if info == nil {
		return
	}
	ac.stateMu.Lock()
	defer ac.stateMu.Unlock()
	if info.WatchingCount != "" {
		ac.displayInfo.WatchingCount = info.WatchingCount
	}
	if info.LikeCount != "" {
		ac.displayInfo.LikeCount = info.LikeCount
	}
	ac.displayInfo.LikeDelta = info.LikeDelta
	ac.hasDisplayInfo = true
}

func (ac *acLive) cacheBananaCount(count string) {
	ac.stateMu.Lock()
	defer ac.stateMu.Unlock()
	ac.bananaCount = count
}

func (ac *acLive) danmuSnapshotJSON(uid int64) string {
	type liveState struct {
		AllBananaCount string                  `json:"allBananaCount,omitempty"`
		DisplayInfo    *acfundanmu.DisplayInfo `json:"displayInfo,omitempty"`
	}
	type snapshot struct {
		LiverUID   int64                  `json:"liverUID"`
		StreamInfo *acfundanmu.StreamInfo `json:"StreamInfo,omitempty"`
		LiveInfo   *liveState             `json:"LiveInfo,omitempty"`
	}

	ac.stateMu.RLock()
	state := liveState{
		AllBananaCount: ac.bananaCount,
	}
	if ac.hasDisplayInfo {
		info := ac.displayInfo
		state.DisplayInfo = &info
	}
	ac.stateMu.RUnlock()

	resp := snapshot{
		LiverUID:   uid,
		StreamInfo: ac.ac.GetStreamInfo(),
	}
	if state.AllBananaCount != "" || state.DisplayInfo != nil {
		resp.LiveInfo = &state
	}
	data, err := json.Marshal(resp)
	if err != nil {
		return fmt.Sprintf(`{"liverUID":%d}`, uid)
	}
	return string(data)
}

type danmuSubscription struct {
	ctx     context.Context
	cancel  context.CancelFunc
	ready   chan struct{}
	account *session
	liveID  string
	client  *acLive
	err     error
}

func (server *Server) publishOverlay(subscription *danmuSubscription, message string) {
	server.overlayMu.Lock()
	defer server.overlayMu.Unlock()
	if subscription.ctx.Err() != nil {
		return
	}
	if server.overlay == nil || server.overlay.ctx.Err() != nil ||
		((server.overlay.account != subscription.account || server.overlay.liveID != subscription.liveID) &&
			server.mini.matchesRoom(subscription.account, subscription.liveID)) {
		server.overlay = subscription
	}
	if server.overlay == subscription {
		server.mini.danmu(subscription.account, subscription.liveID, message)
		if server.onDanmu != nil {
			server.onDanmu(message)
		}
	}
}

func (conn *wsConn) getDanmu(ctx context.Context, cancel context.CancelFunc, acMap *sync.Map, account *session, uid int64, reqID string) {
	subCtx, subCancel := context.WithCancel(account.ctx)
	stop := context.AfterFunc(ctx, subCancel)
	subscription := &danmuSubscription{ctx: subCtx, cancel: func() { stop(); subCancel() }, ready: make(chan struct{}), account: account}
	if existing, ok := acMap.Load(uid); ok && existing.(*danmuSubscription).ctx.Err() != nil {
		acMap.CompareAndDelete(uid, existing)
	}
	if existing, loaded := acMap.LoadOrStore(uid, subscription); loaded {
		subscription.cancel()
		go conn.replyDanmuStart(existing.(*danmuSubscription), uid, reqID)
		return
	}
	go conn.runDanmu(subscription, cancel, acMap, uid, reqID)
}

func (conn *wsConn) replyDanmuStart(subscription *danmuSubscription, uid int64, reqID string) bool {
	select {
	case <-subscription.ctx.Done():
		_ = conn.send(fmt.Sprintf(respErrJSON, getDanmuType, quote(reqID), reqHandleErr, quote("弹幕订阅已停止")))
		return false
	case <-subscription.ready:
	}
	err := subscription.err
	if err == nil {
		err = subscription.ctx.Err()
	}
	if err != nil {
		_ = conn.send(fmt.Sprintf(respErrJSON, getDanmuType, quote(reqID), reqHandleErr, quote(err.Error())))
		return false
	}
	return conn.send(fmt.Sprintf(respJSON, getDanmuType, quote(reqID), subscription.client.danmuSnapshotJSON(uid))) == nil
}

func (conn *wsConn) runDanmu(subscription *danmuSubscription, cancel context.CancelFunc, acMap *sync.Map, uid int64, reqID string) {
	defer acMap.CompareAndDelete(uid, subscription)
	defer subscription.cancel()
	accountClient := subscription.account.client
	ownRoom := accountClient.GetUserID() == uid
	client, err := setLiverUIDWithRetry(subscription.ctx, accountClient, uid)
	subscription.err = err
	if err == nil {
		subscription.client = &acLive{conn: conn, ac: client}
		subscription.liveID = client.GetLiveID()
	}
	close(subscription.ready)
	if !conn.replyDanmuStart(subscription, uid, reqID) {
		return
	}
	ac := subscription.client
	forward := func(kind int, data string) error {
		if subscription.ctx.Err() != nil {
			return nil
		}
		message := fmt.Sprintf(danmuJSON, uid, kind, data)
		if ownRoom && conn.server != nil {
			conn.server.publishOverlay(subscription, message)
		}
		return conn.send(message)
	}

	errCh := make(chan error, 100)
	likeInfo, err := ac.ac.GetUserLiveInfo(uid)
	if err != nil {
		conn.debug("getDanmu(): cannot get initial live info: %v", err)
	} else if likeInfo != nil {
		info := acfundanmu.DisplayInfo{LikeCount: fmt.Sprintf("%d", likeInfo.LikeCount)}
		ac.cacheDisplayInfo(&info)
		data, err := json.Marshal(info)
		if err != nil {
			conn.debug("getDanmu(): cannot marshal initial display info: %+v", info)
		} else {
			err = conn.send(fmt.Sprintf(danmuJSON, uid, displayInfoType, string(data)))
			if err != nil {
				errCh <- err
			}
		}
	}

	ac.ac.OnComment(func(ac *acfundanmu.AcFunLive, d *acfundanmu.Comment) {
		data, err := json.Marshal(d)
		if err != nil {
			conn.debug("OnComment(): cannot marshal to json: %+v", d)
			return
		}
		err = forward(commentType, string(data))
		if err != nil {
			errCh <- err
		}
	})

	ac.ac.OnLike(func(ac *acfundanmu.AcFunLive, d *acfundanmu.Like) {
		data, err := json.Marshal(d)
		if err != nil {
			conn.debug("OnLike(): cannot marshal to json: %+v", d)
			return
		}
		err = conn.send(fmt.Sprintf(danmuJSON, uid, likeType, string(data)))
		if err != nil {
			errCh <- err
		}
	})

	ac.ac.OnEnterRoom(func(ac *acfundanmu.AcFunLive, d *acfundanmu.EnterRoom) {
		data, err := json.Marshal(d)
		if err != nil {
			conn.debug("OnEnterRoom(): cannot marshal to json: %+v", d)
			return
		}
		err = forward(enterRoomType, string(data))
		if err != nil {
			errCh <- err
		}
	})

	ac.ac.OnFollowAuthor(func(ac *acfundanmu.AcFunLive, d *acfundanmu.FollowAuthor) {
		data, err := json.Marshal(d)
		if err != nil {
			conn.debug("OnFollowAuthor(): cannot marshal to json: %+v", d)
			return
		}
		err = forward(followAuthorType, string(data))
		if err != nil {
			errCh <- err
		}
	})

	ac.ac.OnThrowBanana(func(ac *acfundanmu.AcFunLive, d *acfundanmu.ThrowBanana) {
		data, err := json.Marshal(d)
		if err != nil {
			conn.debug("OnThrowBanana(): cannot marshal to json: %+v", d)
			return
		}
		err = forward(throwBananaType, string(data))
		if err != nil {
			errCh <- err
		}
	})

	ac.ac.OnGift(func(ac *acfundanmu.AcFunLive, d *acfundanmu.Gift) {
		data, err := json.Marshal(d)
		if err != nil {
			conn.debug("OnGift(): cannot marshal to json: %+v", d)
			return
		}
		err = forward(giftType, string(data))
		if err != nil {
			errCh <- err
		}
	})

	ac.ac.OnRichText(func(ac *acfundanmu.AcFunLive, d *acfundanmu.RichText) {
		data := `{"sendTime":%d,"segments":[%s]}`
		richText := `{"type":%d,"segment":%s}`
		s := make([]string, len(d.Segments))
		for i, r := range d.Segments {
			switch r := r.(type) {
			case *acfundanmu.RichTextUserInfo:
				t, err := json.Marshal(r)
				if err != nil {
					conn.debug("OnRichText(): cannot marshal to json: %+v", r)
					return
				}
				s[i] = fmt.Sprintf(richText, richTextUserInfoType, string(t))
			case *acfundanmu.RichTextPlain:
				t, err := json.Marshal(r)
				if err != nil {
					conn.debug("OnRichText(): cannot marshal to json: %+v", r)
					return
				}
				s[i] = fmt.Sprintf(richText, richTextPlainType, string(t))
			case *acfundanmu.RichTextImage:
				t, err := json.Marshal(r)
				if err != nil {
					conn.debug("OnRichText(): cannot marshal to json: %+v", r)
					return
				}
				s[i] = fmt.Sprintf(richText, richTextImageType, string(t))
			}
		}
		data = fmt.Sprintf(data, d.SendTime, strings.Join(s, `,`))
		err := forward(richTextType, data)
		if err != nil {
			errCh <- err
		}
	})

	ac.ac.OnJoinClub(func(ac *acfundanmu.AcFunLive, d *acfundanmu.JoinClub) {
		data, err := json.Marshal(d)
		if err != nil {
			conn.debug("OnJoinClub(): cannot marshal to json: %+v", d)
			return
		}
		err = forward(joinClubType, string(data))
		if err != nil {
			errCh <- err
		}
	})

	ac.ac.OnShareLive(func(ac *acfundanmu.AcFunLive, d *acfundanmu.ShareLive) {
		data, err := json.Marshal(d)
		if err != nil {
			conn.debug("OnShareLive(): cannot marshal to json: %+v", d)
			return
		}
		err = conn.send(fmt.Sprintf(danmuJSON, uid, shareLiveType, string(data)))
		if err != nil {
			errCh <- err
		}
	})

	ac.ac.OnBananaCount(func(ac *acfundanmu.AcFunLive, allBananaCount string) {
		conn.debug("OnBananaCount(): allBananaCount=%s", allBananaCount)
		data := fmt.Sprintf(`{"bananaCount":%s}`, quote(allBananaCount))
		err := conn.send(fmt.Sprintf(danmuJSON, uid, bananaCountType, data))
		if err != nil {
			errCh <- err
		}
	})

	ac.ac.OnDisplayInfo(func(ac *acfundanmu.AcFunLive, d *acfundanmu.DisplayInfo) {
		conn.debug("OnDisplayInfo(): watchingCount=%s likeCount=%s likeDelta=%d", d.WatchingCount, d.LikeCount, d.LikeDelta)
		data, err := json.Marshal(d)
		if err != nil {
			conn.debug("OnDisplayInfo(): cannot marshal to json: %+v", d)
			return
		}
		err = conn.send(fmt.Sprintf(danmuJSON, uid, displayInfoType, string(data)))
		if err != nil {
			errCh <- err
		}
	})

	ac.ac.OnTopUsers(func(ac *acfundanmu.AcFunLive, d []acfundanmu.TopUser) {
		data, err := json.Marshal(d)
		if err != nil {
			conn.debug("OnTopUsers(): cannot marshal to json: %+v", d)
			return
		}
		err = conn.send(fmt.Sprintf(danmuJSON, uid, topUsersType, string(data)))
		if err != nil {
			errCh <- err
		}
	})

	ac.ac.OnRecentComment(func(ac *acfundanmu.AcFunLive, d []acfundanmu.Comment) {
		data, err := json.Marshal(d)
		if err != nil {
			conn.debug("OnRecentComment(): cannot marshal to json: %+v", d)
			return
		}
		err = forward(recentCommentType, string(data))
		if err != nil {
			errCh <- err
		}
	})

	ac.ac.OnRedpackList(func(ac *acfundanmu.AcFunLive, d []acfundanmu.Redpack) {
		data, err := json.Marshal(d)
		if err != nil {
			conn.debug("OnRedpackList(): cannot marshal to json: %+v", d)
			return
		}
		err = conn.send(fmt.Sprintf(danmuJSON, uid, redpackListType, string(data)))
		if err != nil {
			errCh <- err
		}
	})

	ac.ac.OnChatCall(func(ac *acfundanmu.AcFunLive, d *acfundanmu.ChatCall) {
		data, err := json.Marshal(d)
		if err != nil {
			conn.debug("OnChatCall(): cannot marshal to json: %+v", d)
			return
		}
		err = conn.send(fmt.Sprintf(danmuJSON, uid, chatCallType, string(data)))
		if err != nil {
			errCh <- err
		}
	})

	ac.ac.OnChatAccept(func(ac *acfundanmu.AcFunLive, d *acfundanmu.ChatAccept) {
		data, err := json.Marshal(d)
		if err != nil {
			conn.debug("OnChatAccept(): cannot marshal to json: %+v", d)
			return
		}
		err = conn.send(fmt.Sprintf(danmuJSON, uid, chatAcceptType, string(data)))
		if err != nil {
			errCh <- err
		}
	})

	ac.ac.OnChatReady(func(ac *acfundanmu.AcFunLive, d *acfundanmu.ChatReady) {
		data, err := json.Marshal(d)
		if err != nil {
			conn.debug("OnChatReady(): cannot marshal to json: %+v", d)
			return
		}
		err = conn.send(fmt.Sprintf(danmuJSON, uid, chatReadyType, string(data)))
		if err != nil {
			errCh <- err
		}
	})

	ac.ac.OnChatEnd(func(ac *acfundanmu.AcFunLive, d *acfundanmu.ChatEnd) {
		data, err := json.Marshal(d)
		if err != nil {
			conn.debug("OnChatEnd(): cannot marshal to json: %+v", d)
			return
		}
		err = conn.send(fmt.Sprintf(danmuJSON, uid, chatEndType, string(data)))
		if err != nil {
			errCh <- err
		}
	})

	ac.ac.OnKickedOut(func(ac *acfundanmu.AcFunLive, kickedOutReason string) {
		data := fmt.Sprintf(`{"kickedOutReason":%s}`, quote(kickedOutReason))
		err := conn.send(fmt.Sprintf(danmuJSON, uid, kickedOutType, data))
		if err != nil {
			errCh <- err
		}
	})

	ac.ac.OnViolationAlert(func(ac *acfundanmu.AcFunLive, violationContent string) {
		data := fmt.Sprintf(`{"violationContent":%s}`, quote(violationContent))
		err := conn.send(fmt.Sprintf(danmuJSON, uid, violationAlertType, data))
		if err != nil {
			errCh <- err
		}
	})

	ac.ac.OnManagerState(func(ac *acfundanmu.AcFunLive, d acfundanmu.ManagerState) {
		data := fmt.Sprintf(`{"managerState":%d}`, d)
		err := conn.send(fmt.Sprintf(danmuJSON, uid, managerStateType, data))
		if err != nil {
			errCh <- err
		}
	})

	if subscription.ctx.Err() != nil {
		return
	}
	danmuCh := ac.ac.StartDanmu(subscription.ctx, true)
	conn.debug("Start getting liver(%d) danmu", uid)
	defer conn.debug("Stop getting liver(%d) danmu", uid)
	select {
	case err := <-danmuCh:
		if !acMap.CompareAndDelete(uid, subscription) || subscription.ctx.Err() != nil {
			return
		}
		if err == nil {
			_ = conn.send(fmt.Sprintf(danmuNoDataJSON, uid, danmuStopType))
		} else {
			msg := fmt.Sprintf(`{"error":%s}`, quote(err.Error()))
			_ = conn.send(fmt.Sprintf(danmuJSON, uid, danmuStopErrType, msg))
		}
	case <-subscription.ctx.Done():
	case <-errCh:
		cancel()
	}
}

func stopDanmu(acMap *sync.Map, uid int64, reqID string) string {
	entry, ok := acMap.LoadAndDelete(uid)
	if !ok {
		return fmt.Sprintf(respErrJSON, stopDanmuType, quote(reqID), reqHandleErr, quote(fmt.Sprintf("Not getting liver(%d) danmu", uid)))
	}
	entry.(*danmuSubscription).cancel()
	return fmt.Sprintf(respJSON, stopDanmuType, quote(reqID), fmt.Sprintf(`{"liverUID":%d}`, uid))
}
