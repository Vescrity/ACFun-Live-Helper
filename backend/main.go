package backend

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/orzogc/acfundanmu"
	"github.com/segmentio/encoding/json"
	"github.com/ugjka/messenger"
	"github.com/valyala/fastjson"
)

var wsUpgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	CheckOrigin: func(r *http.Request) bool {
		return true
	},
}

//go:generate go run github.com/ACFUN-FOSS/acfunlive-backend/cmd -o cmd_gen.go

// Options controls the embedded backend WebSocket server.
type Options struct {
	Debug             bool
	TCP               bool
	LogAll            bool
	OnDanmu           func(string)
	LoadCredential    func() ([]byte, error)
	SaveCredential    func([]byte) error
	LoadOBSSettings   func() (OBSSettings, error)
	SaveOBSConnection func(enabled, restore bool) error
	OverlayURL        func() (string, error)
}

// newAcFunLiveWithRetry wraps acfundanmu.NewAcFunLive with a few quick retries
// to absorb transient upstream fasthttp connection errors. AcFun's API
// occasionally closes idle keep-alive conns; fasthttp evicts the bad conn on
// each error so subsequent attempts pick up a fresh one.
func newAcFunLiveWithRetry(opts ...acfundanmu.Option) (*acfundanmu.AcFunLive, error) {
	const maxAttempts = 7
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		ac, err := acfundanmu.NewAcFunLive(opts...)
		if err == nil {
			return ac, nil
		}
		lastErr = err
		if !isTransientUpstreamError(err.Error()) {
			return nil, err
		}
		if attempt < maxAttempts-1 {
			time.Sleep(time.Duration(500*(attempt+1)) * time.Millisecond)
		}
	}
	return nil, lastErr
}

type Server struct {
	httpServer      *http.Server
	port            int
	mu              sync.Mutex
	clients         map[*websocket.Conn]struct{}
	overlayMu       sync.Mutex
	overlay         *danmuSubscription
	onDanmu         func(string)
	accessKey       string
	miniKey         string
	sessionMu       sync.Mutex
	session         *session
	sessionRevision uint64
	loadCredential  func() ([]byte, error)
	saveCredential  func([]byte) error
	obs             *obsController
	mini            miniView
}

// Start binds the loopback listener before returning the server to the caller.
func Start(opts Options) (*Server, error) {
	var key [64]byte
	if _, err := rand.Read(key[:]); err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}

	debugFlag := opts.Debug || opts.LogAll
	tcpFlag := opts.TCP
	logAllFlag := opts.LogAll
	isDebug = &debugFlag
	isTCP = &tcpFlag
	isLogAll = &logAllFlag

	server_ch = messenger.New(1024, false)

	server := &Server{
		port:           listener.Addr().(*net.TCPAddr).Port,
		clients:        make(map[*websocket.Conn]struct{}),
		onDanmu:        opts.OnDanmu,
		accessKey:      hex.EncodeToString(key[:32]),
		miniKey:        hex.EncodeToString(key[32:]),
		loadCredential: opts.LoadCredential,
		saveCredential: opts.SaveCredential,
		obs:            newOBSController(opts),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", server.wsHandler)
	server.httpServer = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: timeout,
		IdleTimeout:       idleTimeout,
	}
	go func() {
		if err := server.httpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("acfunlive-backend WebSocket server error: %v", err)
		}
	}()
	debug("WebSocket server is listening on %s", listener.Addr())
	return server, nil
}

func (server *Server) URL() string {
	return fmt.Sprintf("ws://127.0.0.1:%d/%s", server.port, server.accessKey)
}

func (server *Server) MiniURL() string {
	return fmt.Sprintf("ws://127.0.0.1:%d/%s", server.port, server.miniKey)
}

func (server *Server) Close() error {
	if server.obs != nil {
		server.obs.close()
	}
	server.mu.Lock()
	clients := server.clients
	server.clients = nil
	server.mu.Unlock()

	err := server.httpServer.Close()
	// WebSocket connections are hijacked and must be closed separately.
	for client := range clients {
		_ = client.Close()
	}
	return err
}

func danmuClient() acfundanmu.DanmuClient {
	if *isTCP {
		return &acfundanmu.TCPDanmuClient{}
	}
	return &acfundanmu.WebSocketDanmuClient{}
}

// 打印调试信息
func debug(format string, v ...interface{}) {
	if *isDebug {
		log.Printf(format, v...)
	}
}

// 打印调试信息
func (conn *wsConn) debug(format string, v ...interface{}) {
	if *isDebug {
		addr := fmt.Sprintf("[%s] ", conn.remoteAddr)
		log.Printf(addr+format, v...)
	}
}

// 打印调试信息，isLogAll 为 true 才会打印
func (conn *wsConn) debugAll(format string, v ...interface{}) {
	if *isDebug && *isLogAll {
		addr := fmt.Sprintf("[%s] ", conn.remoteAddr)
		log.Printf(addr+format, v...)
	}
}

// 发送 WebSocket 消息
func (conn *wsConn) send(msg string) error {
	conn.debugAll("Send message: %s", msg)
	conn.writeMu.Lock()
	defer conn.writeMu.Unlock()
	_ = conn.c.SetWriteDeadline(time.Now().Add(timeout))
	err := conn.c.WriteMessage(websocket.TextMessage, []byte(msg))
	if err != nil {
		conn.debug("Failed to send message: %s, error: %v", msg, err)
	}
	return err
}

// 处理 WebSocket 连接
func (server *Server) wsHandler(w http.ResponseWriter, r *http.Request) {
	mini := subtle.ConstantTimeCompare([]byte(r.URL.Path), []byte("/"+server.miniKey)) == 1
	if !mini && subtle.ConstantTimeCompare([]byte(r.URL.Path), []byte("/"+server.accessKey)) != 1 {
		http.NotFound(w, r)
		return
	}
	c, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("WebSocket upgrade failed: %v", err)
		return
	}
	server.mu.Lock()
	if server.clients == nil {
		server.mu.Unlock()
		_ = c.Close()
		return
	}
	server.clients[c] = struct{}{}
	server.mu.Unlock()
	defer func() {
		_ = c.Close()
		server.mu.Lock()
		delete(server.clients, c)
		server.mu.Unlock()
	}()
	conn := &wsConn{
		c:          c,
		remoteAddr: c.RemoteAddr().String(),
		server:     server,
		isMini:     mini,
	}
	_ = c.SetReadDeadline(time.Now().Add(idleTimeout))
	c.SetPongHandler(func(string) error {
		return c.SetReadDeadline(time.Now().Add(idleTimeout))
	})

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer conn.debug("WebSocket connection close")
	conn.debug("WebSocket connection open")

	var pool fastjson.ParserPool
	var msg []byte
	var clientID atomic.Value
	clientID.Store("")
	// map(int64, *acLive)
	acMap := new(sync.Map)

	if mini {
		c.SetReadLimit(16 << 10)
		if err := server.mini.attach(ctx, conn); err != nil {
			return
		}
	} else {
		forwardCh, err := server_ch.Sub()
		if err != nil {
			conn.debug("Server's main channel has been killed")
			return
		}
		defer server_ch.Unsub(forwardCh)
		go func() {
			for msg := range forwardCh {
				id := clientID.Load().(string)
				switch msg := msg.(type) {
				case *forwardMsg:
					if msg.clientID == "" || msg.clientID == id {
						data, err := json.Marshal(msg)
						if err != nil {
							conn.debug("Forward message error: cannot marshal to json: %+v", msg)
							go conn.send(fmt.Sprintf(respErrJSON, forwardDataType, quote(msg.requestID), reqHandleErr, quote(err.Error())))
						} else {
							go conn.send(fmt.Sprintf(respJSON, forwardDataType, quote(msg.requestID), string(data)))
						}
					}
				case *broadcastMsg:
					if msg.clientID == "" || msg.clientID == id {
						go conn.send(msg.Message)
					}
				}
			}
		}()
	}

	for {
		_, msg, err = c.ReadMessage()
		if err != nil {
			if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway, websocket.CloseAbnormalClosure) {
				conn.debug("WebSocket error: %v", err)
			}
			break
		}
		_ = c.SetReadDeadline(time.Now().Add(idleTimeout))

		p := pool.Get()
		v, err := p.ParseBytes(msg)
		if err != nil {
			conn.debug("Invalid JSON in WebSocket request")
			go conn.send(fmt.Sprintf(respErrJSON, 0, "", jsonParseErr, quote("Invalid JSON")))
			pool.Put(p)
			continue
		}

		reqType := v.GetInt("type")
		reqID := string(v.GetStringBytes("requestID"))
		if reqType != loginType {
			conn.debugAll("Receive message type %d", reqType)
		}
		if mini && reqType != heartbeatType && reqType != sendCommentType {
			_ = conn.send(fmt.Sprintf(respErrJSON, reqType, quote(reqID), invalidReqType, quote("悬浮窗仅支持查看直播间和发送弹幕")))
			pool.Put(p)
			continue
		}

		switch reqType {
		case heartbeatType:
			go conn.send(heartbeatJSON)
			pool.Put(p)
		case loginType, QRCodeLoginType:
			account := string(v.GetStringBytes("data", "account"))
			password := string(v.GetStringBytes("data", "password"))
			server.sessionMu.Lock()
			server.sessionRevision++
			revision := server.sessionRevision
			server.sessionMu.Unlock()
			go func() {
				var response string
				if reqType == loginType {
					response = conn.login(ctx, revision, account, password, reqID)
				} else {
					response = conn.loginWithQRCode(ctx, revision, reqID)
				}
				_ = conn.send(response)
			}()
			pool.Put(p)
		case setClientIDType:
			clientID.Store(string(v.GetStringBytes("data", "clientID")))
			go conn.send(fmt.Sprintf(respNoDataJSON, setClientIDType, quote(reqID)))
			pool.Put(p)
		case requestForwardDataType:
			msg := new(forwardMsg)
			msg.requestID = reqID
			msg.SourceID = clientID.Load().(string)
			msg.clientID = string(v.GetStringBytes("data", "clientID"))
			msg.Message = string(v.GetStringBytes("data", "message"))
			go func() {
				server_ch.Broadcast(msg)
				_ = conn.send(fmt.Sprintf(respNoDataJSON, requestForwardDataType, quote(reqID)))
			}()
			pool.Put(p)
		case obsStatusType, obsConnectType, obsDisconnectType, obsSyncSourceType, obsPushConfigType, obsStartType, obsStopType:
			userID := string(v.GetStringBytes("userID"))
			var options liveStartOptions
			if reqType == obsStartType {
				options = readLiveStartOptions(v)
			}
			go conn.handleOBSCommand(ctx, reqType, reqID, userID, options)
			pool.Put(p)
		default:
			go func() {
				defer pool.Put(p)
				conn.handleSessionCommand(ctx, cancel, acMap, reqType, reqID, v)
			}()
		}
	}
}
