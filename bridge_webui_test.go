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
	instance := fetchWebUIInstance(t, mux)
	request := func(method, origin, payload string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://127.0.0.1:15369/api/state", strings.NewReader(payload))
		r.Header.Set("Origin", origin)
		r.Header.Set("X-ACLIVE-Instance", instance)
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

func fetchWebUIInstance(t *testing.T, mux *http.ServeMux) string {
	t.Helper()
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:15369/api/profile", nil))
	var profile struct {
		Instance string `json:"instance"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &profile); w.Code != http.StatusOK || err != nil || profile.Instance == "" {
		t.Fatalf("instance bootstrap failed: HTTP %d (%s, %v)", w.Code, w.Body, err)
	}
	return profile.Instance
}

func TestWebUIRejectsWritesFromAPreviousInstanceAtTheSameAddress(t *testing.T) {
	newProfile := func(name, backendURL string) *http.ServeMux {
		app := NewApp(profile{name: name, dir: t.TempDir()}, false)
		app.backendURL = backendURL
		t.Cleanup(app.cancel)
		mux := http.NewServeMux()
		t.Cleanup(registerWebUIHandlers(mux, app))
		return mux
	}
	first := newProfile("first", "ws://127.0.0.1:25000/first-fixture")
	second := newProfile("second", "ws://127.0.0.1:25000/second-fixture")
	stale := fetchWebUIInstance(t, first)
	current := fetchWebUIInstance(t, second)
	const stateURL = "http://127.0.0.1:15369/api/state"
	write := func(instance, value string) int {
		r := httptest.NewRequest(http.MethodPatch, stateURL, strings.NewReader(`{"set":{"[\"overlay\",\"fontSize\"]":`+value+`}}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-ACLIVE-Instance", instance)
		w := httptest.NewRecorder()
		second.ServeHTTP(w, r)
		return w.Code
	}
	if status := write(stale, "40"); status != http.StatusConflict {
		t.Fatalf("stale tab was allowed to write to the new profile: HTTP %d", status)
	}
	if status := write(current, "21"); status != http.StatusNoContent {
		t.Fatalf("current tab could not write: HTTP %d", status)
	}
	r := httptest.NewRequest(http.MethodGet, stateURL, nil)
	r.Header.Set("X-ACLIVE-Instance", current)
	w := httptest.NewRecorder()
	second.ServeHTTP(w, r)
	var state profileState
	if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil || string(state[overlayKey("fontSize")]) != "21" {
		t.Fatalf("unexpected settings for current profile: %s (%v)", w.Body, err)
	}
}
