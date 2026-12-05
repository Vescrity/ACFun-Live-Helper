package backend

import (
	"context"
	"errors"
	"strings"

	"github.com/orzogc/acfundanmu"
)

func (s *Server) Playback(ctx context.Context, userID, liveID string) (*acfundanmu.Playback, error) {
	liveID = strings.TrimSpace(liveID)
	if liveID == "" {
		return nil, errors.New("缺少直播场次")
	}
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	account, err := s.loadSession()
	if err != nil {
		return nil, err
	}
	if account == nil || account.userID() != userID {
		return nil, errors.New("主实例的 AcFun 账号已变化，请恢复会话")
	}
	return account.client.GetPlayback(liveID)
}
