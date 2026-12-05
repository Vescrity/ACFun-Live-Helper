//go:build !wails

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWebUIReportsSettingsErrorsAndKeepsTheAPILocal(t *testing.T) {
	dir := t.TempDir()
	app := NewApp(profile{name: "test", dir: dir}, false)
	t.Cleanup(app.cancel)
	mux := http.NewServeMux()
	t.Cleanup(registerWebUIHandlers(mux, app))
	request := func(method, origin, payload string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://127.0.0.1:15369/api/state", strings.NewReader(payload))
		r.Header.Set("Origin", origin)
		if method == http.MethodPatch {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	const local = "http://127.0.0.1:15369"
	const patch = `{"set":{"[\"overlay\",\"fontSize\"]":26}}`
	for _, method := range []string{http.MethodGet, http.MethodPatch} {
		if w := request(method, "https://another-site.example", patch); w.Code != http.StatusForbidden {
			t.Fatalf("%s accepted a foreign origin: HTTP %d", method, w.Code)
		}
	}
	if w := request(http.MethodPatch, local, `{"set":{"[\"overlay\",\"fontSize\"]":0}}`); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid setting was not reported: HTTP %d (%s)", w.Code, w.Body)
	}
	if w := request(http.MethodPatch, local, patch); w.Code != http.StatusNoContent {
		t.Fatalf("valid local write failed: HTTP %d (%s)", w.Code, w.Body)
	}
	w := request(http.MethodGet, local, "")
	var saved profileState
	if err := json.Unmarshal(w.Body.Bytes(), &saved); w.Code != http.StatusOK || err != nil || string(saved[overlayKey("fontSize")]) != "26" {
		t.Fatalf("successful write did not round trip: HTTP %d (%s, %v)", w.Code, w.Body, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "profile-state.json"), []byte("invalid config"), 0o600); err != nil {
		t.Fatal(err)
	}
	if w := request(http.MethodPatch, local, patch); w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "读取配置") {
		t.Fatalf("settings failure was hidden: HTTP %d (%s)", w.Code, w.Body)
	}
}
