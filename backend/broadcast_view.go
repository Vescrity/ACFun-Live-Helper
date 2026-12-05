package backend

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/orzogc/acfundanmu"
	"github.com/valyala/fastjson"
)

const roomPollInterval = 8 * time.Second

// The account lock orders room observations with AcFun start and stop commands.
func (s *Server) watchRoom(account *session) {
	timer := time.NewTimer(roomPollInterval)
	defer timer.Stop()
	for {
		s.sessionMu.Lock()
		if account.ctx.Err() != nil || s.session != account {
			s.sessionMu.Unlock()
			return
		}
		s.refreshRoom(account)
		s.sessionMu.Unlock()
		timer.Reset(roomPollInterval)
		select {
		case <-account.ctx.Done():
			return
		case <-timer.C:
		}
	}
}

func (s *Server) refreshRoom(account *session) {
	outputID := s.obsOutputID()
	info, err := account.client.GetUserLiveInfo(account.uid)
	s.applyRoomObservation(account, info, err, outputID)
}

func (s *Server) obsOutputID() uint64 {
	if s.obs != nil {
		return s.obs.status().OutputID
	}
	return 0
}

func (s *Server) applyRoomObservation(account *session, info *acfundanmu.UserLiveInfo, err error, outputID uint64) {
	if s.session != account || account.ctx.Err() != nil {
		return
	}
	if err != nil || info == nil {
		if err == nil {
			err = errors.New("AcFun 未返回直播状态")
		}
		account.roomErr = err
		s.view.markPending(account)
		return
	}
	if info.LiveID != "" && info.LiveID == account.lastEndedLiveID {
		// AcFun may briefly return an ended broadcast after a successful stop.
		return
	}
	s.confirmRoom(account, info, outputID)
}

func (s *Server) confirmRoom(account *session, info *acfundanmu.UserLiveInfo, outputID uint64) {
	if s.session != account || account.ctx.Err() != nil {
		return
	}
	if old := account.room; old != nil && old.LiveID != "" && old.LiveID != info.LiveID {
		account.lastEndedLiveID = old.LiveID
	}
	account.room, account.roomErr = info, nil
	s.view.observe(account, info.LiveID, info.OnlineCount)
	s.reconcileDanmu(account, info.LiveID, false)
	if s.obs == nil {
		return
	}
	scene := &account.obsLive
	if info.LiveID == "" {
		s.endOBSScene(account, scene.liveID)
	} else if scene.liveID != info.LiveID {
		*scene = obsLiveOutput{liveID: info.LiveID, outputID: outputID}
	} else if !scene.ended && scene.outputID == 0 {
		scene.outputID = outputID
	}
}

func (s *Server) observeBroadcastReply(account *session, kind int, requestedID string, outputID uint64, response string) {
	var p fastjson.Parser
	message, err := p.Parse(response)
	if err != nil || message.GetInt("result") != 1 || account.ctx.Err() != nil {
		return
	}
	if kind == stopLiveType {
		if s.obs != nil {
			s.obs.cancelAutoStart("已手动关播")
		}
		if requestedID != "" && (account.room == nil || account.room.LiveID == requestedID) {
			account.lastEndedLiveID = requestedID
			s.confirmRoom(account, &acfundanmu.UserLiveInfo{}, outputID)
		}
		return
	}
	if liveID := string(message.GetStringBytes("data", "liveID")); liveID != "" {
		if s.obs != nil {
			s.obs.cancelAutoStart("已手动开播")
		}
		s.confirmRoom(account, &acfundanmu.UserLiveInfo{LiveID: liveID}, outputID)
	}
}

func (s *session) roomReply(reqID string) string {
	if s.roomErr != nil {
		return fmt.Sprintf(respErrJSON, getUserLiveInfoType, quote(reqID), reqHandleErr, quote(s.roomErr.Error()))
	}
	if s.room == nil {
		return fmt.Sprintf(respErrJSON, getUserLiveInfoType, quote(reqID), reqHandleErr, quote("直播状态待确认"))
	}
	data, err := json.Marshal(s.room)
	if err != nil {
		return fmt.Sprintf(respErrJSON, getUserLiveInfoType, quote(reqID), reqHandleErr, quote(err.Error()))
	}
	return fmt.Sprintf(respJSON, getUserLiveInfoType, quote(reqID), data)
}
