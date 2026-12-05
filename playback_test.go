package main

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPlaybackReplacesDestinationOnlyWithACompleteRecording(t *testing.T) {
	first := append([]byte{0x47}, bytes.Repeat([]byte{1}, 187)...)
	second := append([]byte{0x47}, bytes.Repeat([]byte{2}, 187)...)
	mux := http.NewServeMux()
	for _, playlist := range []struct{ path, segment string }{
		{"/incomplete.m3u8", "missing.ts"},
		{"/complete.m3u8", "second.ts"},
	} {
		mux.HandleFunc("GET "+playlist.path, func(w http.ResponseWriter, r *http.Request) {
			_, _ = fmt.Fprintf(w, "#EXTM3U\n#EXTINF:1,\nfirst.ts\n#EXTINF:1,\n%s\n#EXT-X-ENDLIST\n", playlist.segment)
		})
	}
	mux.HandleFunc("GET /first.ts", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(first) })
	mux.HandleFunc("GET /second.ts", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(second) })
	fixture := httptest.NewServer(mux)
	t.Cleanup(fixture.Close)
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, fixture.Listener.Addr().String())
		},
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	directory := t.TempDir()
	destination := filepath.Join(directory, "recording.ts")
	original := []byte("existing recording")
	if err := os.WriteFile(destination, original, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		playlist string
		want     []byte
		failed   bool
	}{
		{"incomplete", original, true},
		{"complete", append(first, second...), false},
	} {
		download, err := readPlayback(ctx, client, "http://media.example.test/"+tc.playlist+".m3u8", "recording")
		if err != nil {
			t.Fatal(err)
		}
		err = download.saveAs(ctx, destination)
		download.Close()
		if tc.failed && (err == nil || !strings.Contains(err.Error(), "2/2")) {
			t.Fatalf("expected the missing segment to fail the download, got %v", err)
		}
		if !tc.failed && err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(destination)
		if err != nil || !bytes.Equal(got, tc.want) {
			t.Fatalf("unexpected contents after %s download (%d bytes): %v", tc.playlist, len(got), err)
		}
		files, err := os.ReadDir(directory)
		if err != nil || len(files) != 1 {
			t.Fatalf("download left temporary files: %v (%v)", files, err)
		}
	}
}
