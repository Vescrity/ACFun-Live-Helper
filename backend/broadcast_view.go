package backend

import "github.com/valyala/fastjson"

// The account lock orders AcFun observations and successful manual stop commands.
func (s *Server) observeBroadcastReply(account *session, kind int, requestedID string, outputID uint64, response string) {
	unknown := func() {
		if kind == getUserLiveInfoType {
			s.mini.markPending(account)
		}
	}
	var p fastjson.Parser
	message, err := p.Parse(response)
	if err != nil || message.GetInt("result") != 1 {
		unknown()
		return
	}
	data := message.Get("data")
	if data == nil || data.Type() != fastjson.TypeObject {
		unknown()
		return
	}
	if kind == stopLiveType {
		s.mini.endRoom(account, requestedID)
		if s.obs != nil {
			s.obs.cancelAutoStart("已手动关播")
			s.endOBSScene(account, requestedID)
		}
		return
	}
	id := data.Get("liveID")
	if id == nil || id.Type() != fastjson.TypeString {
		unknown()
		return
	}
	liveID := string(id.GetStringBytes())
	if liveID == "" && kind == startLiveType {
		return
	}
	var onlineCount *int
	if kind == getUserLiveInfoType {
		count := data.GetInt("onlineCount")
		onlineCount = &count
	}
	s.mini.observe(account, liveID, onlineCount)
	if s.obs == nil {
		return
	}
	if liveID == "" {
		s.endOBSScene(account, account.obsLive.liveID)
		return
	}
	if kind == startLiveType {
		s.obs.cancelAutoStart("已手动开播")
	}
	scene := &account.obsLive
	if scene.liveID != liveID {
		*scene = obsLiveOutput{liveID: liveID, outputID: outputID}
	} else if !scene.ended && scene.outputID == 0 {
		scene.outputID = outputID
	}
}
