package backend

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestOBSUsesOneConnectionAndDoesNotStopAReplacementOutput(t *testing.T) {
	var connections, stops atomic.Int32
	var streaming atomic.Bool
	streaming.Store(true)
	upgrader := websocket.Upgrader{}
	obs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		connections.Add(1)
		if err := conn.WriteJSON(map[string]any{"op": 0, "d": map[string]int{"rpcVersion": 1}}); err != nil {
			return
		}
		var identify obsFrame
		if err := conn.ReadJSON(&identify); err != nil || identify.Op != 1 {
			return
		}
		if err := conn.WriteJSON(map[string]any{"op": 2, "d": map[string]int{"negotiatedRpcVersion": 1}}); err != nil {
			return
		}
		for {
			var frame obsFrame
			if err := conn.ReadJSON(&frame); err != nil || frame.Op != 6 {
				return
			}
			var request struct {
				ID   string `json:"requestId"`
				Kind string `json:"requestType"`
			}
			if err := json.Unmarshal(frame.Data, &request); err != nil {
				return
			}
			if request.Kind == "StopStream" {
				stops.Add(1)
				streaming.Store(false)
			}
			if err := conn.WriteJSON(map[string]any{"op": 7, "d": map[string]any{
				"requestId": request.ID, "requestStatus": map[string]bool{"result": true},
				"responseData": map[string]bool{"outputActive": streaming.Load()},
			}}); err != nil {
				return
			}
		}
	}))
	t.Cleanup(obs.Close)
	server, err := Start(Options{
		LoadOBSSettings: func() (OBSSettings, error) {
			return OBSSettings{
				URL: "ws" + strings.TrimPrefix(obs.URL, "http"), Enabled: true, RestoreConnection: true, StopAfterLive: true,
			}, nil
		},
		SaveOBSConnection: func(bool, bool) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	dial := func() *websocket.Conn {
		t.Helper()
		conn, _, err := (&websocket.Dialer{HandshakeTimeout: 5 * time.Second}).Dial(server.URL(), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	first, second := dial(), dial()
	send := func(conn *websocket.Conn, kind int) {
		t.Helper()
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if err := conn.WriteJSON(map[string]any{"type": kind, "requestID": "obs-test"}); err != nil {
			t.Fatal(err)
		}
	}
	read := func(conn *websocket.Conn) obsStatus {
		t.Helper()
		var response struct {
			Result int       `json:"result"`
			Error  string    `json:"error"`
			Data   obsStatus `json:"data"`
		}
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		if err := conn.ReadJSON(&response); err != nil {
			t.Fatal(err)
		}
		if response.Result != 1 {
			t.Fatalf("OBS request failed: %s", response.Error)
		}
		return response.Data
	}
	send(first, obsConnectType)
	send(second, obsConnectType)
	a, b := read(first), read(second)
	if !a.Connected || !b.Streaming || a.OutputID == 0 || a.OutputID != b.OutputID || connections.Load() != 1 {
		t.Fatalf("main clients did not share one OBS connection: %+v / %+v", a, b)
	}

	streaming.Store(false)
	send(second, obsConnectType)
	if read(second).Streaming {
		t.Fatal("inactive OBS output still appeared active")
	}
	streaming.Store(true)
	send(second, obsConnectType)
	replacement := read(second)
	if !replacement.Streaming || replacement.OutputID == a.OutputID {
		t.Fatal("OBS replacement output should have a new identity")
	}

	// This is the snapshot captured when the previous broadcast was confirmed ended.
	scene := obsLiveOutput{liveID: "previous-broadcast", outputID: a.OutputID, ended: true}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	account := &session{ctx: ctx, cancel: cancel, obsLive: scene}
	server.sessionMu.Lock()
	server.session = account
	server.sessionMu.Unlock()
	server.stopOBSForEndedScene(account, scene)
	if stops.Load() != 0 || !streaming.Load() {
		t.Fatal("late AcFun close stopped the replacement output")
	}
	send(first, obsStopType)
	if read(first).Streaming || stops.Load() != 1 {
		t.Fatal("the explicit stop command did not stop the current output")
	}
}
