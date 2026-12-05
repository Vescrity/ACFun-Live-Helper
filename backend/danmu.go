package backend

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/orzogc/acfundanmu"
)

func setLiverUIDWithRetry(ctx context.Context, ac *acfundanmu.AcFunLive, uid int64) (*acfundanmu.AcFunLive, error) {
	const maxAttempts = 7
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		client, err := ac.SetLiverUID(uid)
		if err == nil {
			return client, nil
		}
		lastErr = err
		if !isTransientUpstreamError(err.Error()) {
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
	for _, signal := range []string{
		"server closed connection before returning the first response byte", "connection was forcibly closed",
		"broken pipe", "reset by peer", "EOF", "timeout",
	} {
		if strings.Contains(msg, signal) {
			return true
		}
	}
	return false
}

type danmuSubscription struct {
	account *session
	liveID  string
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
}

type danmuListener func(*danmuSubscription, func(int, any)) error

func (s *Server) reconcileDanmu(account *session, liveID string, restart bool) {
	s.danmuMu.Lock()
	defer s.danmuMu.Unlock()
	old := s.danmu
	if liveID == "" {
		if old != nil {
			old.cancel()
		}
		return
	}
	if old != nil {
		if !restart && old.account == account && old.liveID == liveID && old.ctx.Err() == nil {
			return
		}
		old.cancel()
	}
	ctx, cancel := context.WithCancel(account.ctx)
	sub := &danmuSubscription{account: account, liveID: liveID, ctx: ctx, cancel: cancel, done: make(chan struct{})}
	s.danmu = sub
	go s.runDanmu(sub, old)
}

func (s *Server) runDanmu(sub, previous *danmuSubscription) {
	defer close(sub.done)
	defer sub.cancel()
	// Repeated restarts must wait for the old upstream connection to finish closing.
	if previous != nil {
		<-previous.done
	}
	if sub.ctx.Err() != nil {
		return
	}
	err := s.listenDanmu(sub, func(kind int, data any) { s.publishDanmu(sub, kind, data) })
	if sub.ctx.Err() != nil {
		return
	}
	if err == nil {
		s.publishDanmu(sub, danmuStopType, nil)
	} else {
		s.publishDanmu(sub, danmuStopErrType, map[string]string{"error": err.Error()})
	}
}

func (s *Server) publishDanmu(sub *danmuSubscription, kind int, data any) {
	message, err := json.Marshal(struct {
		UID    int64  `json:"liverUID"`
		LiveID string `json:"liveID"`
		Type   int    `json:"type"`
		Data   any    `json:"data,omitempty"`
	}{sub.account.uid, sub.liveID, kind, data})
	if err != nil {
		return
	}
	var display bool
	switch kind {
	case commentType, enterRoomType, followAuthorType, throwBananaType, giftType, richTextType, joinClubType, recentCommentType:
		display = true
	}
	s.danmuMu.Lock()
	defer s.danmuMu.Unlock()
	if s.danmu != sub || sub.ctx.Err() != nil {
		return
	}
	frame := string(message)
	if s.view.danmu(sub.account, sub.liveID, frame, display) {
		if kind == commentType {
			s.journal.comment(sub.account.uid, sub.liveID)
		}
		if display && len(frame) <= 32<<10 && s.onDanmu != nil {
			s.onDanmu(frame)
		}
	}
}

func listenAcFunDanmu(sub *danmuSubscription, publish func(int, any)) error {
	ac, err := setLiverUIDWithRetry(sub.ctx, sub.account.client, sub.account.uid)
	if err != nil {
		return err
	}
	if ac.GetLiveID() != sub.liveID {
		return errors.New("弹幕连接返回了不同的直播场次，等待确认")
	}
	if err := sub.ctx.Err(); err != nil {
		return err
	}
	ac.OnComment(func(_ *acfundanmu.AcFunLive, d *acfundanmu.Comment) { publish(commentType, d) })
	ac.OnLike(func(_ *acfundanmu.AcFunLive, d *acfundanmu.Like) { publish(likeType, d) })
	ac.OnEnterRoom(func(_ *acfundanmu.AcFunLive, d *acfundanmu.EnterRoom) { publish(enterRoomType, d) })
	ac.OnFollowAuthor(func(_ *acfundanmu.AcFunLive, d *acfundanmu.FollowAuthor) { publish(followAuthorType, d) })
	ac.OnThrowBanana(func(_ *acfundanmu.AcFunLive, d *acfundanmu.ThrowBanana) { publish(throwBananaType, d) })
	ac.OnGift(func(_ *acfundanmu.AcFunLive, d *acfundanmu.Gift) { publish(giftType, d) })
	ac.OnRichText(func(_ *acfundanmu.AcFunLive, d *acfundanmu.RichText) { publish(richTextType, richTextPayload(d)) })
	ac.OnJoinClub(func(_ *acfundanmu.AcFunLive, d *acfundanmu.JoinClub) { publish(joinClubType, d) })
	ac.OnShareLive(func(_ *acfundanmu.AcFunLive, d *acfundanmu.ShareLive) { publish(shareLiveType, d) })
	ac.OnBananaCount(func(_ *acfundanmu.AcFunLive, count string) {
		publish(bananaCountType, map[string]string{"bananaCount": count})
	})
	ac.OnDisplayInfo(func(_ *acfundanmu.AcFunLive, d *acfundanmu.DisplayInfo) { publish(displayInfoType, d) })
	ac.OnTopUsers(func(_ *acfundanmu.AcFunLive, d []acfundanmu.TopUser) { publish(topUsersType, d) })
	ac.OnRecentComment(func(_ *acfundanmu.AcFunLive, d []acfundanmu.Comment) { publish(recentCommentType, d) })
	ac.OnRedpackList(func(_ *acfundanmu.AcFunLive, d []acfundanmu.Redpack) { publish(redpackListType, d) })
	ac.OnChatCall(func(_ *acfundanmu.AcFunLive, d *acfundanmu.ChatCall) { publish(chatCallType, d) })
	ac.OnChatAccept(func(_ *acfundanmu.AcFunLive, d *acfundanmu.ChatAccept) { publish(chatAcceptType, d) })
	ac.OnChatReady(func(_ *acfundanmu.AcFunLive, d *acfundanmu.ChatReady) { publish(chatReadyType, d) })
	ac.OnChatEnd(func(_ *acfundanmu.AcFunLive, d *acfundanmu.ChatEnd) { publish(chatEndType, d) })
	ac.OnKickedOut(func(_ *acfundanmu.AcFunLive, reason string) {
		publish(kickedOutType, map[string]string{"kickedOutReason": reason})
	})
	ac.OnViolationAlert(func(_ *acfundanmu.AcFunLive, content string) {
		publish(violationAlertType, map[string]string{"violationContent": content})
	})
	ac.OnManagerState(func(_ *acfundanmu.AcFunLive, state acfundanmu.ManagerState) {
		publish(managerStateType, map[string]acfundanmu.ManagerState{"managerState": state})
	})
	return <-ac.StartDanmu(sub.ctx, true)
}

func richTextPayload(message *acfundanmu.RichText) any {
	type segment struct {
		Type int `json:"type"`
		Data any `json:"segment"`
	}
	segments := make([]segment, 0, len(message.Segments))
	for _, item := range message.Segments {
		var kind int
		switch item.(type) {
		case *acfundanmu.RichTextUserInfo:
			kind = richTextUserInfoType
		case *acfundanmu.RichTextPlain:
			kind = richTextPlainType
		case *acfundanmu.RichTextImage:
			kind = richTextImageType
		default:
			continue
		}
		segments = append(segments, segment{kind, item})
	}
	return struct {
		SendTime int64     `json:"sendTime"`
		Segments []segment `json:"segments"`
	}{message.SendTime, segments}
}
