package backend

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestMiniViewDropsPreviousSessionEvents(t *testing.T) {
	s, err := Start(Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	first := &session{ctx: context.Background(), uid: 123}
	second := &session{ctx: context.Background(), uid: 123}
	sub := func(account *session) *danmuSubscription {
		return &danmuSubscription{ctx: account.ctx, account: account, liveID: "broadcast"}
	}
	oldEvents, newEvents := sub(first), sub(second)
	s.view.changeAccount(first, "123")
	s.view.observe(first, "broadcast", 34)
	s.danmu = oldEvents
	s.publishDanmu(oldEvents, commentType, map[string]string{"content": "before relogin"})

	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, _, err := dialer.Dial(s.MiniURL(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	readState := func() (miniRoomState, []json.RawMessage) {
		t.Helper()
		var frame struct {
			Type int `json:"type"`
			Data struct {
				miniRoomState
				Recent []json.RawMessage `json:"recent"`
			} `json:"data"`
		}
		if err := conn.ReadJSON(&frame); err != nil || frame.Type != miniStateType {
			t.Fatalf("expected the main instance to push mini room state, got type %d (%v)", frame.Type, err)
		}
		return frame.Data.miniRoomState, frame.Data.Recent
	}
	state, recent := readState()
	if state.UserID != "123" || state.LiveID != "broadcast" || state.OnlineCount != 34 || len(recent) != 1 {
		t.Fatalf("wrong initial room snapshot: %+v (%d recent events)", state, len(recent))
	}

	// Re-login can retain the UID and live ID, but it never retains the prior session's event stream.
	s.view.changeAccount(second, "123")
	s.view.observe(second, "broadcast", 34)
	s.publishDanmu(oldEvents, commentType, map[string]string{"content": "late event"})
	s.danmu = newEvents
	s.publishDanmu(newEvents, commentType, map[string]string{"content": "current event"})
	if reset, recent := readState(); reset.LiveID != "" || len(recent) != 0 {
		t.Fatalf("old room not cleared on re-login: %+v", reset)
	}
	if current, recent := readState(); current.LiveID != "broadcast" || len(recent) != 0 {
		t.Fatalf("old events leaked into new session: %+v", current)
	}
	_, frame, err := conn.ReadMessage()
	if err != nil || !strings.Contains(string(frame), `"current event"`) {
		t.Fatalf("expected only the new session's event, got %s (%v)", frame, err)
	}
}
