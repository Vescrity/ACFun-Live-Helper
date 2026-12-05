//go:build !wails

package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
)

func isLocalWebUIRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.Host)
	return err == nil && (host == "127.0.0.1" || host == "localhost")
}

func registerWebUIHandlers(mux *http.ServeMux, app *App) func() {
	mux.HandleFunc("/api/profile", jsonHandler(func() any { return app.GetProfileName() }))
	mux.HandleFunc("/api/stats", jsonHandler(func() any { return app.GetSystemStats() }))
	mux.HandleFunc("/api/delay", jsonHandler(func() any { return map[string]int{"delay": app.GetNetworkDelay()} }))
	mux.HandleFunc("/api/fonts", jsonHandler(func() any { return app.GetSystemFonts() }))
	mux.HandleFunc("GET /api/backend-url", func(w http.ResponseWriter, r *http.Request) {
		if !isLocalWebUIRequest(r) {
			http.Error(w, "Local request required", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, app.GetBackendURL())
	})
	closePlayback := registerWebPlayback(mux, app)
	mux.HandleFunc("/api/overlay-url", jsonHandler(func() any { return jsonOrError(app.GetOverlayBaseUrl()) }))
	mux.HandleFunc("/api/tts/voices", jsonHandler(func() any { return jsonOrError(app.GetTTSVoices()) }))
	mux.HandleFunc("/api/tts/generate", methodHandler("POST", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Provider     string  `json:"provider"`
			VoiceName    string  `json:"voiceName"`
			Text         string  `json:"text"`
			Speed        float64 `json:"speed"`
			Volume       int     `json:"volume"`
			Pitch        float64 `json:"pitch"`
			LanguageHint string  `json:"languageHint"`
		}
		// 解析前端传过来的语音合成参数
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// 调用 Go 底层 Edge TTS 进行合成，返回 Base64 字符串
		base64Uri, err := app.GenerateTTS(req.Provider, req.VoiceName, req.Text, req.Speed, req.Volume, req.Pitch, req.LanguageHint)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// 将 base64 字符串返回给前端
		writeJSON(w, map[string]string{"path": base64Uri})
	}))

	mux.HandleFunc("/api/log-path", jsonHandler(func() any { return map[string]string{"path": app.GetLogPath()} }))
	mux.HandleFunc("/api/float-state", floatStateHandler(app))
	mux.HandleFunc("/api/state", stateHandler(app))

	mux.HandleFunc("/api/copy-text", methodHandler("POST", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusOK)
			return
		}
		if runtime.GOOS == "linux" {
			// 尝试 xclip；回退到什么都不做（浏览器端已 fallback 到 clipboard API）
			cmd := exec.Command("xclip", "-selection", "clipboard")
			cmd.Stdin = strings.NewReader(string(body))
			_ = cmd.Run()
		}
		w.WriteHeader(http.StatusOK)
	}))

	mux.HandleFunc("/api/open-url", methodHandler("POST", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	mux.HandleFunc("/api/log", methodHandler("POST", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = app.AppendLog(string(body))
		w.WriteHeader(http.StatusOK)
	}))

	mux.HandleFunc("/api/log-folder", methodHandler("POST", func(w http.ResponseWriter, r *http.Request) {
		_ = app.OpenLogFolder()
		w.WriteHeader(http.StatusOK)
	}))

	mux.HandleFunc("/api/overlay-style", methodHandler("POST", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = app.BroadcastOverlayStyle(string(body))
		w.WriteHeader(http.StatusOK)
	}))

	mux.HandleFunc("/api/cover/save", methodHandler("POST", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		path, err := app.SaveCoverImage(string(body))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]string{"path": path})
	}))

	mux.HandleFunc("/api/cover/read", methodHandler("GET", func(w http.ResponseWriter, r *http.Request) {
		filePath := r.URL.Query().Get("path")
		dataURL, err := app.ReadCoverFile(filePath)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]string{"dataUrl": dataURL})
	}))
	return closePlayback
}

// ========== 辅助 ==========

func jsonHandler(fn func() any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, fn())
	}
}

func jsonOrError(val any, err error) any {
	if err != nil {
		return map[string]string{"error": err.Error()}
	}
	return val
}

func writeJSON(w http.ResponseWriter, val any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(val)
}

func methodHandler(method string, fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != method {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		fn(w, r)
	}
}

func floatStateHandler(app *App) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			writeJSON(w, map[string]string{"state": app.GetSharedFloatState()})
		case "POST":
			body, _ := io.ReadAll(r.Body)
			_ = app.SetSharedFloatState(string(body))
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}

func stateHandler(app *App) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			data, err := app.GetSharedState()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, data)
		case "PATCH":
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<20))
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if err := app.PatchSharedState(string(body)); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}
