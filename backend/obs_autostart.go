package backend

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/orzogc/acfundanmu"
)

const obsAutoStartTimeout = 3 * time.Minute
const obsAutoStartInterval = 5 * time.Second

type obsBroadcastSource interface {
	liveStarter
	GetUserLiveInfo(int64) (*acfundanmu.UserLiveInfo, error)
	GetTranscodeInfo(string) ([]acfundanmu.TranscodeInfo, error)
}

type obsAutoStartStatus struct {
	Phase   string `json:"phase,omitempty"`
	UserID  int64  `json:"userId,omitempty,string"`
	LiveID  string `json:"liveId,omitempty"`
	Attempt int    `json:"attempt,omitempty"`
	Error   string `json:"error,omitempty"`
}

type obsStartJob struct {
	account    *session
	ctx        context.Context
	cancel     context.CancelFunc
	client     *obsClient
	outputID   uint64
	userID     int64
	streamName string
	options    liveStartOptions
}

func (o *obsController) outputBusyLocked() bool {
	return o.state.Streaming || o.autoStart != nil || time.Now().Before(o.awaitingOutput)
}

func (o *obsController) outputBusy() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.outputBusyLocked()
}

func (o *obsController) startStream(ctx context.Context, c *obsClient) (uint64, error) {
	o.mu.Lock()
	if c == nil || c != o.client {
		o.mu.Unlock()
		return 0, errors.New("OBS WebSocket 连接已关闭")
	}
	if o.outputBusyLocked() {
		o.mu.Unlock()
		return 0, nil
	}
	outputID := o.outputSequence + 1
	o.mu.Unlock()
	if err := c.request(ctx, "StartStream", nil, nil); err != nil {
		return 0, err
	}
	o.mu.Lock()
	if o.client == c && o.outputSequence < outputID {
		o.awaitingOutput = time.Now().Add(obsTimeout)
	}
	o.mu.Unlock()
	return outputID, o.refresh(ctx, c)
}

func (o *obsController) queueAutoStart(account *session, c *obsClient, uid int64, outputID uint64, streamName string, options liveStartOptions) *obsStartJob {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.client != c || o.outputSequence > outputID || (o.outputSequence == outputID && !o.state.Streaming) {
		return nil
	}
	o.cancelAutoStartLocked("自动开播已被新任务替换")
	ctx, cancel := context.WithTimeout(account.ctx, obsAutoStartTimeout)
	job := &obsStartJob{
		account: account, ctx: ctx, cancel: cancel, client: c, outputID: outputID,
		userID: uid, streamName: streamName, options: options,
	}
	o.autoStart = job
	o.update(func(state *obsStatus) { state.AutoStart = obsAutoStartStatus{Phase: "waiting", UserID: uid} })
	return job
}

func (o *obsController) cancelAutoStartLocked(reason string) {
	if o.autoStart == nil || o.state.AutoStart.Phase != "waiting" {
		return
	}
	o.autoStart.cancel()
	o.autoStart = nil
	o.update(func(state *obsStatus) {
		state.AutoStart.Phase = "cancelled"
		state.AutoStart.Error = reason
	})
}

func (o *obsController) cancelAutoStart(reason string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.cancelAutoStartLocked(reason)
}

func (o *obsController) finishAutoStart(job *obsStartJob, liveID string, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.autoStart != job {
		return
	}
	o.autoStart = nil
	phase, message := "live", ""
	if err != nil {
		phase, message = "failed", err.Error()
		if errors.Is(err, context.DeadlineExceeded) {
			message = "等待 AcFun 接收 OBS 推流超时"
		} else if errors.Is(err, context.Canceled) {
			phase, message = "cancelled", "自动开播已取消"
		}
	}
	o.update(func(state *obsStatus) {
		state.AutoStart.Phase = phase
		state.AutoStart.LiveID = liveID
		state.AutoStart.Error = message
	})
}

func (o *obsController) autoStartReady(job *obsStartJob, attempt int, commit bool) (bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := job.ctx.Err(); err != nil {
		return false, err
	}
	if o.autoStart != job || o.client != job.client || o.ctx.Err() != nil {
		return false, context.Canceled
	}
	if o.outputSequence > job.outputID || (o.outputSequence == job.outputID && !o.state.Streaming) {
		return false, errors.New("OBS 输出已停止或变更")
	}
	ready := o.state.OutputID == job.outputID
	o.update(func(state *obsStatus) {
		if attempt != 0 {
			state.AutoStart.Attempt = attempt
		}
		if commit && ready {
			state.AutoStart.Phase = "starting"
		}
	})
	return ready, nil
}

func (s *Server) runAutoStart(job *obsStartJob, upstream obsBroadcastSource) {
	defer job.cancel()
	liveID, err := s.waitForOBSInput(job, upstream)
	s.obs.finishAutoStart(job, liveID, err)
}

func (s *Server) waitForOBSInput(job *obsStartJob, upstream obsBroadcastSource) (string, error) {
	ticker := time.NewTicker(obsAutoStartInterval)
	defer ticker.Stop()
	for attempt := 1; ; attempt++ {
		ready, err := s.obs.autoStartReady(job, attempt, false)
		if err != nil {
			return "", err
		}
		if ready {
			ready, err := s.checkTranscode(job, upstream)
			if err != nil && !isTransientUpstreamError(err.Error()) {
				return "", err
			}
			if ready {
				return s.commitAutoStart(job, upstream)
			}
		}
		select {
		case <-job.ctx.Done():
			return "", job.ctx.Err()
		case <-ticker.C:
		}
	}
}

func (s *Server) checkTranscode(job *obsStartJob, upstream obsBroadcastSource) (bool, error) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if s.session != job.account {
		return false, context.Canceled
	}
	if ready, err := s.obs.autoStartReady(job, 0, false); !ready || err != nil {
		return false, err
	}
	transcodes, err := upstream.GetTranscodeInfo(job.streamName)
	return len(transcodes) > 0 && err == nil, err
}

func (s *Server) commitAutoStart(job *obsStartJob, upstream obsBroadcastSource) (string, error) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if s.session != job.account {
		return "", context.Canceled
	}
	if ready, err := s.obs.autoStartReady(job, 0, false); !ready || err != nil {
		if err == nil {
			err = context.Canceled
		}
		return "", err
	}
	liveID, err := currentBroadcast(upstream, job.userID)
	if err != nil {
		return "", err
	}
	if liveID != "" {
		return liveID, nil
	}

	// Serialize the final output check and submission with manual OBS commands.
	err = s.obs.run(job.ctx, func(ctx context.Context, settings OBSSettings) error {
		if !settings.AutoStartLive {
			s.obs.cancelAutoStart("已关闭自动开播设置")
			return context.Canceled
		}
		if ready, err := s.obs.autoStartReady(job, 0, false); !ready || err != nil {
			return context.Canceled
		}
		if err := s.obs.refresh(ctx, job.client); err != nil {
			return err
		}
		cover, cleanup, err := s.prepareLiveCover(ctx, job.options.cover)
		if err != nil {
			return err
		}
		defer cleanup()
		if ready, err := s.obs.autoStartReady(job, 0, true); !ready || err != nil {
			return context.Canceled
		}
		liveID, err = job.options.start(upstream, job.streamName, cover)
		if err == nil {
			s.confirmRoom(job.account, &acfundanmu.UserLiveInfo{LiveID: liveID, Title: job.options.title}, obsOutput{activeID: job.outputID, latestID: job.outputID}, nil)
		}
		return err
	})
	return liveID, err
}

func currentBroadcast(upstream obsBroadcastSource, userID int64) (string, error) {
	info, err := upstream.GetUserLiveInfo(userID)
	if err != nil {
		return "", fmt.Errorf("无法确认当前直播状态: %w", err)
	}
	if info == nil {
		return "", errors.New("AcFun 未返回当前直播状态")
	}
	return info.LiveID, nil
}
