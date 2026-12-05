package backend

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

const (
	obsHello      = 0
	obsIdentify   = 1
	obsIdentified = 2
	obsEvent      = 5
	obsRequest    = 6
	obsResponse   = 7
	obsOutputs    = 1 << 6
)

const obsTimeout = 8 * time.Second

type obsFrame struct {
	Op   int             `json:"op"`
	Data json.RawMessage `json:"d"`
}

type obsReply struct {
	ID     string `json:"requestId"`
	Status struct {
		OK   bool `json:"result"`
		Code int  `json:"code"`
	} `json:"requestStatus"`
	Data json.RawMessage `json:"responseData"`
}

type obsClient struct {
	ws      *websocket.Conn
	done    chan struct{}
	replies chan obsReply
	seq     uint64
}

func obsEndpoint(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = "ws://127.0.0.1:4455"
	} else if !strings.Contains(raw, "://") {
		raw = "ws://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return "", errors.New("OBS WebSocket 地址无效")
	}
	return u.String(), nil
}

func dialOBS(ctx context.Context, endpoint, password string) (*obsClient, error) {
	ctx, cancel := context.WithTimeout(ctx, obsTimeout)
	defer cancel()
	ws, response, err := (&websocket.Dialer{HandshakeTimeout: obsTimeout}).DialContext(ctx, endpoint, nil)
	if err != nil {
		if response != nil && response.Body != nil {
			_ = response.Body.Close()
		}
		return nil, errors.New("无法连接 OBS WebSocket，请检查地址和服务状态")
	}
	stop := context.AfterFunc(ctx, func() { _ = ws.Close() })
	defer stop()
	connected := false
	defer func() {
		if !connected {
			_ = ws.Close()
		}
	}()
	ws.SetReadLimit(2 << 20)
	deadline, _ := ctx.Deadline()
	_ = ws.SetReadDeadline(deadline)
	_ = ws.SetWriteDeadline(deadline)
	var hello obsFrame
	if err := ws.ReadJSON(&hello); err != nil || hello.Op != obsHello {
		return nil, errors.New("OBS 未发送握手消息，请检查是否使用 OBS WebSocket v5")
	}
	var info struct {
		RPCVersion     int `json:"rpcVersion"`
		Authentication *struct {
			Salt      string `json:"salt"`
			Challenge string `json:"challenge"`
		} `json:"authentication"`
	}
	if err := json.Unmarshal(hello.Data, &info); err != nil || info.RPCVersion < 1 {
		return nil, errors.New("OBS WebSocket 协议版本不受支持")
	}
	identify := map[string]any{"rpcVersion": 1, "eventSubscriptions": obsOutputs}
	if auth := info.Authentication; auth != nil {
		if password == "" {
			return nil, errors.New("OBS WebSocket 需要密码")
		}
		secret := sha256.Sum256([]byte(password + auth.Salt))
		proof := sha256.Sum256([]byte(base64.StdEncoding.EncodeToString(secret[:]) + auth.Challenge))
		identify["authentication"] = base64.StdEncoding.EncodeToString(proof[:])
	}
	if err := ws.WriteJSON(map[string]any{"op": obsIdentify, "d": identify}); err != nil {
		return nil, errors.New("向 OBS 发送握手失败")
	}
	var identified obsFrame
	if err := ws.ReadJSON(&identified); err != nil || identified.Op != obsIdentified {
		return nil, errors.New("OBS 未确认连接，请检查 WebSocket 密码和设置")
	}
	if !stop() || ctx.Err() != nil {
		return nil, errors.New("OBS 连接已取消")
	}
	_ = ws.SetReadDeadline(time.Time{})
	connected = true
	return &obsClient{ws: ws, done: make(chan struct{}), replies: make(chan obsReply, 4)}, nil
}

func (c *obsClient) close() { _ = c.ws.Close() }

func (c *obsClient) receive(streamChanged func(bool), disconnected func()) {
	defer close(c.done)
	defer disconnected()
	defer c.close()
	for {
		var frame obsFrame
		if err := c.ws.ReadJSON(&frame); err != nil {
			return
		}
		switch frame.Op {
		case obsEvent:
			var event struct {
				Type string `json:"eventType"`
				Data struct {
					Active *bool `json:"outputActive"`
				} `json:"eventData"`
			}
			if json.Unmarshal(frame.Data, &event) == nil && event.Type == "StreamStateChanged" && event.Data.Active != nil {
				streamChanged(*event.Data.Active)
			}
		case obsResponse:
			var reply obsReply
			if json.Unmarshal(frame.Data, &reply) == nil {
				select {
				case c.replies <- reply:
				default:
					return
				}
			}
		}
	}
}

// The controller serializes operations, so each connection has one outstanding request.
func (c *obsClient) request(ctx context.Context, kind string, data any, result any) error {
	ctx, cancel := context.WithTimeout(ctx, obsTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	c.seq++
	id := strconv.FormatUint(c.seq, 10)
	payload := map[string]any{"requestType": kind, "requestId": id}
	if data != nil {
		payload["requestData"] = data
	}
	deadline, _ := ctx.Deadline()
	_ = c.ws.SetWriteDeadline(deadline)
	if err := c.ws.WriteJSON(map[string]any{"op": obsRequest, "d": payload}); err != nil {
		c.close()
		return fmt.Errorf("向 OBS 发送 %s 失败", kind)
	}
	for {
		select {
		case <-ctx.Done():
			c.close()
			return fmt.Errorf("OBS 没有确认 %s: %w", kind, ctx.Err())
		case <-c.done:
			return errors.New("OBS WebSocket 连接已关闭")
		case reply := <-c.replies:
			if reply.ID != id {
				continue
			}
			if !reply.Status.OK {
				return fmt.Errorf("OBS 拒绝 %s（错误码 %d）", kind, reply.Status.Code)
			}
			if result != nil {
				return json.Unmarshal(reply.Data, result)
			}
			return nil
		}
	}
}
