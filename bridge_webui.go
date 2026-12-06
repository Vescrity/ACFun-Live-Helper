//go:build !wails

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
)

func isLocalWebUIOrigin(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	if host != "127.0.0.1" && host != "localhost" {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
		return false
	}
	site := r.Header.Get("Sec-Fetch-Site")
	return site == "" || site == "none" || site == "same-origin"
}

func registerWebUIHandlers(root *http.ServeMux, app *App) func() {
	mux := http.NewServeMux()
	// The public identifier changes with the backend address without exposing its access key.
	digest := sha256.Sum256([]byte(app.GetBackendURL()))
	instance := hex.EncodeToString(digest[:16])
	mux.HandleFunc("GET /api/profile", jsonHandler(func() any {
		return map[string]string{"name": app.GetProfileName(), "instance": instance}
	}))
	mux.HandleFunc("GET /api/stats", jsonHandler(func() any { return app.GetSystemStats() }))
	mux.HandleFunc("GET /api/delay", jsonHandler(func() any { return map[string]int{"delay": app.GetNetworkDelay()} }))
	mux.HandleFunc("GET /api/fonts", jsonHandler(func() any { return app.GetSystemFonts() }))
	mux.HandleFunc("GET /api/backend-url", func(w http.ResponseWriter, r *http.Request) {
		if app.backendServer == nil {
			http.Error(w, "主实例未启动", http.StatusServiceUnavailable)
			return
		}
		if r.URL.Query().Get("view") == "mini" {
			writeJSON(w, app.backendServer.MiniURL())
			return
		}
		writeJSON(w, app.GetBackendURL())
	})
	mux.HandleFunc("GET /api/overlay-url", func(w http.ResponseWriter, r *http.Request) {
		target, err := app.GetOverlayBaseUrl()
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		writeJSON(w, target)
	})
	mux.HandleFunc("GET /api/tts/voices", func(w http.ResponseWriter, r *http.Request) {
		voices, err := app.GetTTSVoices()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, voices)
	})
	mux.HandleFunc("POST /api/tts/generate", func(w http.ResponseWriter, r *http.Request) {
		if !requireJSON(w, r) {
			return
		}
		var req struct {
			Provider     string  `json:"provider"`
			VoiceName    string  `json:"voiceName"`
			Text         string  `json:"text"`
			Speed        float64 `json:"speed"`
			Volume       int     `json:"volume"`
			Pitch        float64 `json:"pitch"`
			LanguageHint string  `json:"languageHint"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		audio, err := app.GenerateTTS(req.Provider, req.VoiceName, req.Text, req.Speed, req.Volume, req.Pitch, req.LanguageHint)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"audio": audio})
	})
	mux.HandleFunc("GET /api/log-path", func(w http.ResponseWriter, r *http.Request) {
		path, err := app.GetLogPath()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, path)
	})
	mux.HandleFunc("POST /api/log", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := app.AppendLog(string(body)); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/log-folder", func(w http.ResponseWriter, r *http.Request) {
		if err := app.OpenLogFolder(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		data, err := app.GetSharedState()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, data)
	})
	mux.HandleFunc("PATCH /api/state", func(w http.ResponseWriter, r *http.Request) {
		if !requireJSON(w, r) {
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<20))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := app.PatchSharedState(string(body)); err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, errInvalidProfilePatch) {
				status = http.StatusBadRequest
			}
			http.Error(w, err.Error(), status)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	closePlayback := registerWebPlayback(mux, app)
	registerWebCover(mux, app)
	root.Handle("/api/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLocalWebUIOrigin(r) {
			http.Error(w, "只接受本机助手页面的请求", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.URL.Path != "/api/profile" {
			id := r.Header.Get("X-ACLIVE-Instance")
			if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/cover/") {
				id = r.URL.Query().Get("instance")
			}
			// The download URL already carries a one-time ticket scoped to this instance.
			isDownload := r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/playback/download/")
			if !isDownload && id != instance {
				http.Error(w, "主实例已更换，请刷新助手页面", http.StatusConflict)
				return
			}
		}
		mux.ServeHTTP(w, r)
	}))
	return closePlayback
}

func jsonHandler(fn func() any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { writeJSON(w, fn()) }
}

func writeJSON(w http.ResponseWriter, val any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(val)
}

func requireJSON(w http.ResponseWriter, r *http.Request) bool {
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err == nil && mediaType == "application/json" {
		return true
	}
	http.Error(w, "请求必须使用 JSON", http.StatusUnsupportedMediaType)
	return false
}
