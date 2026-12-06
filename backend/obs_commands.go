package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

type obsCommandResult struct {
	obsStatus
	Started bool `json:"started,omitempty"`
}

func (s *Server) RestoreOBS(ctx context.Context) error {
	if s.obs == nil {
		return nil
	}
	return s.obs.run(ctx, func(ctx context.Context, settings OBSSettings) error {
		if settings.RestoreConnection {
			return s.obs.connect(ctx, settings)
		}
		return nil
	})
}

func (conn *wsConn) handleOBSCommand(ctx context.Context, kind int, reqID, userID string, options liveStartOptions) {
	result, err := conn.server.obsCommand(ctx, kind, userID, options)
	if err == nil {
		var data []byte
		data, err = json.Marshal(result)
		if err == nil {
			_ = conn.send(fmt.Sprintf(respJSON, kind, quote(reqID), data))
			return
		}
	}
	_ = conn.send(fmt.Sprintf(respErrJSON, kind, quote(reqID), reqHandleErr, quote(err.Error())))
}

func (s *Server) obsCommand(ctx context.Context, kind int, userID string, options liveStartOptions) (obsCommandResult, error) {
	o := s.obs
	var result obsCommandResult
	if o == nil {
		return result, errors.New("主实例未启用 OBS 控制")
	}
	if kind == obsStatusType {
		result.obsStatus = o.status()
		return result, nil
	}
	var account *session
	if kind == obsPushConfigType || kind == obsStartType {
		s.sessionMu.Lock()
		defer s.sessionMu.Unlock()
		var err error
		account, err = s.loadSession()
		if err != nil {
			return result, err
		}
		if account == nil || account.userID() != userID {
			return result, errors.New("主实例的 AcFun 账号已变化，请先登录或恢复会话")
		}
	}
	err := o.run(ctx, func(ctx context.Context, settings OBSSettings) error {
		switch kind {
		case obsConnectType:
			return o.connect(ctx, settings)
		case obsDisconnectType:
			return o.disconnect(settings)
		case obsSyncSourceType:
			return o.syncSource(ctx, o.current(), settings.BrowserSourceName)
		case obsStopType:
			return o.stopStream(ctx, 0)
		case obsPushConfigType, obsStartType:
			if kind == obsPushConfigType && o.status().AutoStart.Phase == "waiting" {
				return errors.New("主实例正在等待自动开播，暂不能改写 OBS 推流配置")
			}
			if err := o.connect(ctx, settings); err != nil {
				return err
			}
			if kind == obsStartType && o.outputBusy() {
				return nil
			}
			autoStart := kind == obsStartType && settings.AutoStartLive
			uid := account.client.GetUserID()
			if inputErr := options.validate(); autoStart && inputErr != nil {
				liveID, err := currentBroadcast(account.client, uid)
				if err != nil {
					return err
				}
				if liveID == "" {
					return inputErr
				}
				autoStart = false
			}
			config, err := account.client.GetPushConfig()
			if err != nil {
				return err
			}
			if config == nil {
				return errors.New("AcFun 未返回推流配置")
			}
			if autoStart && config.StreamName == "" {
				return errors.New("AcFun 没有返回用于检测转码的直播源")
			}
			server := config.RTMPServer
			if server == "" && len(config.StreamPushAddress) > 0 {
				server = config.StreamPushAddress[0]
			}
			c := o.current()
			if err := o.setStream(ctx, c, server, config.StreamKey); err != nil {
				return err
			}
			if kind == obsStartType {
				outputID, err := o.startStream(ctx, c)
				if err != nil || outputID == 0 {
					return err
				}
				result.Started = true
				if autoStart {
					job := o.queueAutoStart(account, c, uid, outputID, config.StreamName, options)
					if job == nil {
						return errors.New("OBS 输出已停止，未启动自动开播")
					}
					go s.runAutoStart(job, account.client)
				}
			}
			return nil
		default:
			return errors.New("未知的 OBS 操作")
		}
	})
	result.obsStatus = o.status()
	return result, err
}

type obsLiveOutput struct {
	liveID       string
	outputID     uint64
	lastOutputID uint64
	ended        bool
}

type obsOutput struct {
	activeID uint64
	latestID uint64
}

func (s *Server) observeOBSOutput() obsOutput {
	if s.obs == nil {
		return obsOutput{}
	}
	s.obs.mu.Lock()
	defer s.obs.mu.Unlock()
	return obsOutput{activeID: s.obs.state.OutputID, latestID: s.obs.outputSequence}
}

func (s *Server) endOBSScene(account *session, liveID string, output obsOutput) {
	scene := &account.obsLive
	if liveID == "" || scene.liveID != liveID || scene.ended {
		return
	}
	// Between room checks, only the first new output can belong to a previously unbound scene.
	if scene.outputID == 0 && output.activeID != 0 && output.activeID == scene.lastOutputID+1 {
		scene.outputID = output.activeID
	}
	scene.ended = true
	if scene.outputID != 0 {
		go s.stopOBSForEndedScene(account, *scene)
	}
}

func (s *Server) stopOBSForEndedScene(account *session, scene obsLiveOutput) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if s.session != account || account.obsLive != scene || s.obs.status().OutputID != scene.outputID {
		return
	}
	_ = s.obs.run(account.ctx, func(ctx context.Context, settings OBSSettings) error {
		if settings.Enabled && settings.StopAfterLive {
			return s.obs.stopStream(ctx, scene.outputID)
		}
		return nil
	})
}
