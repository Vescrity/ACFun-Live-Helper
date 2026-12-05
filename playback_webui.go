//go:build !wails

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"
)

type stagedPlayback struct {
	path  string
	name  string
	timer *time.Timer
}

type webPlayback struct {
	app   *App
	slots chan struct{}
	mu    sync.Mutex
	ready map[string]*stagedPlayback
}

func registerWebPlayback(mux *http.ServeMux, app *App) func() {
	downloads := &webPlayback{app: app, slots: make(chan struct{}, 2), ready: make(map[string]*stagedPlayback)}
	mux.HandleFunc("POST /api/playback/prepare", downloads.prepare)
	mux.HandleFunc("GET /api/playback/download/{ticket}", downloads.serve)
	return downloads.close
}

func isPlaybackRequest(r *http.Request) bool {
	if !isLocalWebUIRequest(r) {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
		return false
	}
	site := r.Header.Get("Sec-Fetch-Site")
	return site == "" || site == "none" || site == "same-origin"
}

func (p *webPlayback) prepare(w http.ResponseWriter, r *http.Request) {
	if !isPlaybackRequest(r) {
		http.Error(w, "仅支持从本机助手下载录播", http.StatusForbidden)
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		http.Error(w, "需要 JSON 请求", http.StatusUnsupportedMediaType)
		return
	}
	var request struct {
		UserID string `json:"userId"`
		LiveID string `json:"liveId"`
		Name   string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&request); err != nil || request.UserID == "" || request.LiveID == "" {
		http.Error(w, "缺少账号或直播场次", http.StatusBadRequest)
		return
	}
	select {
	case p.slots <- struct{}{}:
	default:
		http.Error(w, "录播下载任务已满，请稍后重试", http.StatusTooManyRequests)
		return
	}
	var staged bool
	defer func() {
		if !staged {
			<-p.slots
		}
	}()
	ctx, cancel := context.WithCancel(r.Context())
	stopShutdown := context.AfterFunc(p.app.ctx, cancel)
	defer cancel()
	defer stopShutdown()
	download, err := p.app.openPlayback(ctx, request.UserID, request.LiveID, request.Name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer download.Close()
	file, err := os.CreateTemp("", "aclivehelper-replay-*")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer func() {
		if !staged {
			_ = os.Remove(file.Name())
		}
	}()
	if err := download.save(ctx, file); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		http.Error(w, "无法准备录播下载", http.StatusInternalServerError)
		return
	}
	ticket := hex.EncodeToString(id[:])
	item := &stagedPlayback{path: file.Name(), name: download.name}
	p.mu.Lock()
	if p.ready == nil {
		p.mu.Unlock()
		http.Error(w, "助手正在关闭", http.StatusServiceUnavailable)
		return
	}
	p.ready[ticket] = item
	item.timer = time.AfterFunc(5*time.Minute, func() { p.expire(ticket) })
	p.mu.Unlock()
	staged = true
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]string{"url": "/api/playback/download/" + ticket})
}

func (p *webPlayback) take(ticket string) *stagedPlayback {
	p.mu.Lock()
	defer p.mu.Unlock()
	item := p.ready[ticket]
	if item != nil {
		delete(p.ready, ticket)
		item.timer.Stop()
	}
	return item
}

func (p *webPlayback) release(item *stagedPlayback) {
	if err := os.Remove(item.path); err != nil && !os.IsNotExist(err) {
		log.Printf("清理临时录播失败: %v", err)
	}
	<-p.slots
}

func (p *webPlayback) expire(ticket string) {
	if item := p.take(ticket); item != nil {
		p.release(item)
	}
}

func (p *webPlayback) close() {
	p.mu.Lock()
	ready := p.ready
	p.ready = nil
	p.mu.Unlock()
	for _, item := range ready {
		item.timer.Stop()
		p.release(item)
	}
}

func (p *webPlayback) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || !isPlaybackRequest(r) {
		http.NotFound(w, r)
		return
	}
	item := p.take(r.PathValue("ticket"))
	if item == nil {
		http.NotFound(w, r)
		return
	}
	defer p.release(item)
	file, err := os.Open(item.path)
	if err != nil {
		http.Error(w, "无法读取已准备的录播", http.StatusInternalServerError)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		http.Error(w, "无法读取录播大小", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": item.name}))
	if _, err := io.Copy(w, file); err != nil && r.Context().Err() == nil {
		log.Printf("传输录播失败: %v", err)
	}
}
