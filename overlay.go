package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const overlayPreferredPort = 15370

type overlaySubscriber struct {
	danmu        chan string
	styleChanged chan struct{}
}

type overlayFeed struct {
	mu          sync.Mutex
	style       string
	subscribers map[*overlaySubscriber]struct{}
}

func (f *overlayFeed) publishDanmu(message string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for subscriber := range f.subscribers {
		select {
		case subscriber.danmu <- message:
		default:
		}
	}
}

func (f *overlayFeed) setStyle(style string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.style == style {
		return
	}
	f.style = style
	for subscriber := range f.subscribers {
		// A chat burst may drop danmu but cannot displace a saved style update.
		select {
		case subscriber.styleChanged <- struct{}{}:
		default:
		}
	}
}

func (f *overlayFeed) serveEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := w.(http.Flusher); !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	subscriber := &overlaySubscriber{danmu: make(chan string, 64), styleChanged: make(chan struct{}, 1)}
	f.mu.Lock()
	if f.subscribers == nil {
		f.subscribers = make(map[*overlaySubscriber]struct{})
	}
	f.subscribers[subscriber] = struct{}{}
	initial := f.style
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.subscribers, subscriber)
		f.mu.Unlock()
	}()

	controller := http.NewResponseController(w)
	send := func(event, payload string) error {
		_ = controller.SetWriteDeadline(time.Now().Add(2 * time.Second))
		var err error
		if event == "" {
			_, err = io.WriteString(w, ": keepalive\n\n")
		} else {
			cleaned := strings.ReplaceAll(strings.ReplaceAll(payload, "\r", ""), "\n", " ")
			_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, cleaned)
		}
		if err != nil {
			return err
		}
		return controller.Flush()
	}
	if initial == "" {
		initial = "{}"
	}
	if err := send("style", initial); err != nil {
		return
	}
	keepalive := time.NewTicker(25 * time.Second)
	defer keepalive.Stop()
	for {
		var event, payload string
		select {
		case <-r.Context().Done():
			return
		case <-subscriber.styleChanged:
			f.mu.Lock()
			event, payload = "style", f.style
			f.mu.Unlock()
		case payload = <-subscriber.danmu:
			event = "danmu"
		case <-keepalive.C:
		}
		if err := send(event, payload); err != nil {
			return
		}
	}
}

func (a *App) GetOverlayBaseUrl() (string, error) {
	if a.overlayError != nil {
		return "", a.overlayError
	}
	if a.overlayURL == "" {
		return "", errors.New("弹幕源服务未启动")
	}
	return a.overlayURL + "/danmaku-overlay.html", nil
}

func (a *App) startOverlayServer() error {
	if a.overlayServer != nil {
		return nil
	}
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(overlayPreferredPort)))
	if err != nil {
		a.overlayError = fmt.Errorf("无法监听弹幕源端口 %d: %w", overlayPreferredPort, err)
		return a.overlayError
	}
	a.serveOverlay(listener)
	return nil
}

func (a *App) serveOverlay(listener net.Listener) {
	a.stateMu.Lock()
	state, err := a.readProfileState()
	if err != nil {
		log.Printf("读取已保存的弹幕源样式失败: %v", err)
	}
	a.overlay.setStyle(overlayStyleSnapshot(state))
	a.stateMu.Unlock()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /events", a.overlay.serveEvents)
	mux.HandleFunc("GET /danmaku-overlay.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !serveEmbeddedAsset(w, r, "danmaku-overlay.html") {
			http.NotFound(w, r)
		}
	})
	prefix := "/overlay/" + a.profile.name
	router := http.NewServeMux()
	router.Handle(prefix+"/", http.StripPrefix(prefix, mux))
	ctx, cancel := context.WithCancel(a.ctx)
	a.overlayCancel = cancel
	a.overlayError = nil
	a.overlayURL = "http://" + listener.Addr().String() + prefix
	server := &http.Server{
		Handler:           router,
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 5 * time.Second,
	}
	a.overlayServer = server
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("danmaku overlay server stopped: %v", err)
		}
	}()
}

func (a *App) stopOverlayServer(parent context.Context) {
	if a.overlayServer == nil {
		return
	}
	a.overlayCancel()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 2*time.Second)
	defer cancel()
	if err := a.overlayServer.Shutdown(ctx); err != nil {
		log.Printf("failed to stop danmaku overlay server: %v", err)
		_ = a.overlayServer.Close()
	}
}

type overlayFieldRule struct {
	kind     string
	min, max float64
}

var overlayFields = map[string]overlayFieldRule{
	"width": {"number", 240, 1920}, "height": {"number", 240, 1080},
	"maxItems": {"number", 4, 80}, "fontSize": {"number", 12, 48},
	"rounded": {"number", 0, 40}, "gap": {"number", 0, 32}, "scale": {"number", 0.5, 2},
	"fontFamily": {kind: "string"}, "nameFontFamily": {kind: "string"}, "contentFontFamily": {kind: "string"},
	"textColor": {kind: "string"}, "nameColor": {kind: "string"}, "bubbleColor": {kind: "string"},
	"animation": {kind: "string"}, "convertChinese": {kind: "string"},
	"bubbleEnabled": {kind: "bool"}, "showAvatar": {kind: "bool"},
}

func overlayKey(name string) string { return `["overlay","` + name + `"]` }

func (rule overlayFieldRule) accepts(raw json.RawMessage) bool {
	var decoded any
	if json.Unmarshal(raw, &decoded) != nil {
		return false
	}
	switch value := decoded.(type) {
	case float64:
		return rule.kind == "number" && value >= rule.min && value <= rule.max
	case string:
		return rule.kind == "string" && len(value) <= 512
	case bool:
		return rule.kind == "bool"
	default:
		return false
	}
}

func overlayStyleSnapshot(state profileState) string {
	style := make(map[string]json.RawMessage, len(overlayFields))
	for name, rule := range overlayFields {
		if raw, ok := state[overlayKey(name)]; ok && rule.accepts(raw) {
			style[name] = raw
		}
	}
	data, _ := json.Marshal(style)
	return string(data)
}
