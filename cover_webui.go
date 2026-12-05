//go:build !wails

package main

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"
)

func registerWebCover(mux *http.ServeMux, app *App) {
	mux.HandleFunc("POST /api/cover/import", func(w http.ResponseWriter, r *http.Request) {
		if !isLocalWebUIOrigin(r) {
			http.Error(w, "仅支持从本机助手导入封面", http.StatusForbidden)
			return
		}
		var ref string
		var err error
		mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		switch mediaType {
		case "application/octet-stream":
			ref, err = app.importCover(http.MaxBytesReader(w, r.Body, coverByteLimit))
		case "application/json":
			var input struct {
				URL string `json:"url"`
			}
			if err = json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&input); err == nil {
				ref, err = app.importCoverURL(r.Context(), input.URL)
			}
		default:
			http.Error(w, "需要上传图片或提供网络封面地址", http.StatusUnsupportedMediaType)
			return
		}
		if err != nil {
			var limit *http.MaxBytesError
			if errors.As(err, &limit) {
				http.Error(w, "封面导入请求超过大小限制", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]string{"ref": ref})
	})
	mux.HandleFunc("GET /api/cover/{ref}", func(w http.ResponseWriter, r *http.Request) {
		if !isLocalWebUIOrigin(r) {
			http.Error(w, "仅支持从本机助手读取封面", http.StatusForbidden)
			return
		}
		data, format, err := app.readStoredCover(r.PathValue("ref"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Type", format.mime)
		_, _ = w.Write(data)
	})
}
