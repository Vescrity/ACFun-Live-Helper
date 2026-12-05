package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOverlayStartsWithSavedStyleAndKeepsConcurrentEdits(t *testing.T) {
	p := profile{name: "style-test", dir: t.TempDir()}
	first := NewApp(p, false)
	defer first.cancel()
	set := func(a *App, field, value string) error {
		patch, err := json.Marshal(profileStatePatch{Set: profileState{overlayKey(field): json.RawMessage(value)}})
		if err != nil {
			return err
		}
		return a.PatchSharedState(string(patch))
	}
	if err := set(first, "nameColor", `"#aabbcc"`); err != nil {
		t.Fatal(err)
	}
	if err := set(first, "fontSize", "22"); err != nil {
		t.Fatal(err)
	}

	// A fresh instance serves the profile without a main window opening it.
	app := NewApp(p, false)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	app.serveOverlay(listener)
	t.Cleanup(func() {
		app.stopOverlayServer(context.Background())
		app.cancel()
	})
	url, err := app.GetOverlayBaseUrl()
	if err != nil {
		t.Fatal(err)
	}
	endpoint := strings.TrimSuffix(url, "danmaku-overlay.html") + "events"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	connect := func() *bufio.Scanner {
		t.Helper()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = response.Body.Close() })
		if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != "text/event-stream" {
			t.Fatalf("unexpected stream response: %s", response.Status)
		}
		return bufio.NewScanner(response.Body)
	}
	nextStyle := func(stream *bufio.Scanner) map[string]any {
		t.Helper()
		for stream.Scan() {
			if stream.Text() != "event: style" {
				continue
			}
			if !stream.Scan() || !strings.HasPrefix(stream.Text(), "data: ") {
				t.Fatal("style event has no payload")
			}
			var style map[string]any
			if err := json.Unmarshal([]byte(strings.TrimPrefix(stream.Text(), "data: ")), &style); err != nil {
				t.Fatal(err)
			}
			return style
		}
		t.Fatalf("style event missing: %v", stream.Err())
		return nil
	}
	stream := connect()
	if style := nextStyle(stream); style["nameColor"] != "#aabbcc" || style["fontSize"] != float64(22) {
		t.Fatalf("fresh instance did not serve the persisted style: %v", style)
	}

	results := make(chan error, 2)
	go func() { results <- set(app, "fontSize", "26") }()
	go func() { results <- set(app, "scale", "1.5") }()
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	assertBothEdits := func(style map[string]any) {
		t.Helper()
		if style["fontSize"] != float64(26) || style["scale"] != 1.5 || style["nameColor"] != "#aabbcc" {
			t.Fatalf("concurrent edits did not preserve independent fields: %v", style)
		}
	}
	merged := nextStyle(stream)
	if merged["fontSize"] != float64(26) || merged["scale"] != 1.5 {
		merged = nextStyle(stream)
	}
	assertBothEdits(merged)

	// A broken settings file must not make an uncommitted style visible to OBS.
	if err := os.WriteFile(filepath.Join(p.dir, "profile-state.json"), []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := set(app, "fontSize", "40"); err == nil {
		t.Fatal("settings update succeeded with an unreadable profile")
	}
	assertBothEdits(nextStyle(connect()))
}
