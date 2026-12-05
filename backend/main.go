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
	"time"

	"github.com/gorilla/websocket"
	"github.com/orzogc/acfundanmu"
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
	LoadLiveJournal   func(int64) (LiveJournalData, error)
	SaveLiveJournal   func(int64, LiveJournalData) error
	PrepareCover      func(context.Context, CoverSelection) (string, func(), error)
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
	ctx             context.Context
	cancel          context.CancelFunc
	port            int
	mu              sync.Mutex
	clients         map[*websocket.Conn]struct{}
	danmuMu         sync.Mutex
	danmu           *danmuSubscription
	listenDanmu     danmuListener
	onDanmu         func(string)
	debugEnabled    bool
	tcp             bool
	logAll          bool
	accessKey       string
	miniKey         string
	sessionMu       sync.Mutex
	session         *session
	sessionRevision uint64
	loadCredential  func() ([]byte, error)
	saveCredential  func([]byte) error
	obs             *obsController
	view            roomFeed
	journal         liveJournal
	summaryLookup   func(*session, string) (*acfundanmu.Summary, error)
	resolveCover    func(context.Context, CoverSelection) (string, func(), error)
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

	ctx, cancel := context.WithCancel(context.Background())
	server := &Server{
		ctx:            ctx,
		cancel:         cancel,
		port:           listener.Addr().(*net.TCPAddr).Port,
		clients:        make(map[*websocket.Conn]struct{}),
		listenDanmu:    listenAcFunDanmu,
		onDanmu:        opts.OnDanmu,
		debugEnabled:   opts.Debug || opts.LogAll,
		tcp:            opts.TCP,
		logAll:         opts.LogAll,
		accessKey:      hex.EncodeToString(key[:32]),
		miniKey:        hex.EncodeToString(key[32:]),
		loadCredential: opts.LoadCredential,
		saveCredential: opts.SaveCredential,
		obs:            newOBSController(opts),
		resolveCover:   opts.PrepareCover,
		journal: liveJournal{
			accounts: make(map[int64]*journalAccount), load: opts.LoadLiveJournal, save: opts.SaveLiveJournal,
		},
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
	if opts.LoadCredential != nil {
		go server.restoreSavedSession()
	}
	if server.debugEnabled {
		log.Printf("WebSocket server is listening on %s", listener.Addr())
	}
	return server, nil
}

func (server *Server) URL() string {
	return fmt.Sprintf("ws://127.0.0.1:%d/%s", server.port, server.accessKey)
}

func (server *Server) MiniURL() string {
	return fmt.Sprintf("ws://127.0.0.1:%d/%s", server.port, server.miniKey)
}

func (server *Server) Close() error {
	server.cancel()
	journalErr := server.journal.close()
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
	return errors.Join(err, journalErr)
}

func (server *Server) danmuClient() acfundanmu.DanmuClient {
	if server.tcp {
		return &acfundanmu.TCPDanmuClient{}
	}
	return &acfundanmu.WebSocketDanmuClient{}
}

func (conn *wsConn) debug(format string, v ...interface{}) {
	if conn.server.debugEnabled {
		addr := fmt.Sprintf("[%s] ", conn.remoteAddr)
		log.Printf(addr+format, v...)
	}
}

func (conn *wsConn) debugAll(format string, v ...interface{}) {
	if conn.server.logAll {
		addr := fmt.Sprintf("[%s] ", conn.remoteAddr)
		log.Printf(addr+format, v...)
	}
}

// 发送 WebSocket 消息
func (conn *wsConn) send(msg string) error {
	conn.debugAll("Sending WebSocket message (%d bytes)", len(msg))
	conn.writeMu.Lock()
	defer conn.writeMu.Unlock()
	_ = conn.c.SetWriteDeadline(time.Now().Add(timeout))
	err := conn.c.WriteMessage(websocket.TextMessage, []byte(msg))
	if err != nil {
		conn.debug("Failed to send WebSocket message: %v", err)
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

	if mini {
		c.SetReadLimit(16 << 10)
	}
	if err := server.view.attach(ctx, conn); err != nil {
		return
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
			go conn.send(fmt.Sprintf(respErrJSON, 0, quote(""), jsonParseErr, quote("Invalid JSON")))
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
				conn.handleSessionCommand(ctx, reqType, reqID, v)
			}()
		}
	}
}
