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
	"github.com/orzogc/acfundanmu"
)

type obsFixture struct {
	server      *Server
	connections atomic.Int32
	stops       atomic.Int32
	streaming   atomic.Bool
}

func newOBSFixture(t *testing.T) *obsFixture {
	t.Helper()
	fixture := new(obsFixture)
	fixture.streaming.Store(true)
	upgrader := websocket.Upgrader{}
	obs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		fixture.connections.Add(1)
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
				fixture.stops.Add(1)
				fixture.streaming.Store(false)
			}
			if err := conn.WriteJSON(map[string]any{"op": 7, "d": map[string]any{
				"requestId": request.ID, "requestStatus": map[string]bool{"result": true},
				"responseData": map[string]bool{"outputActive": fixture.streaming.Load()},
			}}); err != nil {
				return
			}
		}
	}))
	t.Cleanup(obs.Close)
	server, err := Start(Options{
		LoadOBSSettings: func() (OBSSettings, error) {
			return OBSSettings{
				URL: "ws" + strings.TrimPrefix(obs.URL, "http"), Enabled: true,
				RestoreConnection: true, StopAfterLive: true, AutoStartLive: true,
			}, nil
		},
		SaveOBSConnection: func(bool, bool) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	fixture.server = server
	return fixture
}

func (f *obsFixture) dial(t *testing.T) *websocket.Conn {
	t.Helper()
	conn, _, err := (&websocket.Dialer{HandshakeTimeout: 5 * time.Second}).Dial(f.server.URL(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func sendOBS(t *testing.T, conn *websocket.Conn, kind int) {
	t.Helper()
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := conn.WriteJSON(map[string]any{"type": kind, "requestID": "obs-test"}); err != nil {
		t.Fatal(err)
	}
}

func readOBS(t *testing.T, conn *websocket.Conn) obsStatus {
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

func TestOBSUsesOneConnectionAndDoesNotStopAReplacementOutput(t *testing.T) {
	f := newOBSFixture(t)
	first, second := f.dial(t), f.dial(t)
	sendOBS(t, first, obsConnectType)
	sendOBS(t, second, obsConnectType)
	a, b := readOBS(t, first), readOBS(t, second)
	if !a.Connected || !b.Streaming || a.OutputID == 0 || a.OutputID != b.OutputID || f.connections.Load() != 1 {
		t.Fatalf("main clients did not share one OBS connection: %+v / %+v", a, b)
	}

	f.streaming.Store(false)
	sendOBS(t, second, obsConnectType)
	if readOBS(t, second).Streaming {
		t.Fatal("inactive OBS output still appeared active")
	}
	f.streaming.Store(true)
	sendOBS(t, second, obsConnectType)
	replacement := readOBS(t, second)
	if !replacement.Streaming || replacement.OutputID == a.OutputID {
		t.Fatal("OBS replacement output should have a new identity")
	}

	// This is the snapshot captured when the previous broadcast was confirmed ended.
	scene := obsLiveOutput{liveID: "previous-broadcast", outputID: a.OutputID, ended: true}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	account := &session{ctx: ctx, cancel: cancel, obsLive: scene}
	server := f.server
	server.sessionMu.Lock()
	server.session = account
	server.sessionMu.Unlock()
	server.stopOBSForEndedScene(account, scene)
	if f.stops.Load() != 0 || !f.streaming.Load() {
		t.Fatal("late AcFun close stopped the replacement output")
	}
	sendOBS(t, first, obsStopType)
	if readOBS(t, first).Streaming || f.stops.Load() != 1 {
		t.Fatal("the explicit stop command did not stop the current output")
	}
}

func TestOBSStopsTheFirstOutputSeenBetweenTheLastLiveCheckAndConfirmedEnd(t *testing.T) {
	for _, mode := range []string{"manual", "automatic"} {
		t.Run(mode, func(t *testing.T) {
			f := newOBSFixture(t)
			f.streaming.Store(false)
			conn := f.dial(t)
			sendOBS(t, conn, obsConnectType)
			if readOBS(t, conn).Streaming {
				t.Fatal("OBS must be idle when the broadcast is first observed")
			}

			s := f.server
			s.listenDanmu = func(sub *danmuSubscription, _ func(int, any)) error {
				<-sub.ctx.Done()
				return nil
			}
			ctx, cancel := context.WithCancel(s.ctx)
			defer cancel()
			account := &session{ctx: ctx, cancel: cancel, uid: 123}
			s.sessionMu.Lock()
			s.session = account
			s.view.changeAccount(account, account.userID())
			s.applyRoomObservation(account, &acfundanmu.UserLiveInfo{LiveID: "short-stream"}, nil, s.observeOBSOutput())
			s.sessionMu.Unlock()

			f.streaming.Store(true)
			sendOBS(t, conn, obsConnectType)
			if output := readOBS(t, conn); !output.Streaming || output.OutputID == 0 {
				t.Fatal("OBS must have started before the AcFun request")
			}
			s.sessionMu.Lock()
			output := s.observeOBSOutput()
			if mode == "manual" {
				s.observeBroadcastReply(account, stopLiveType, "short-stream", "", output, `{"result":1,"data":{"duration":1000}}`)
			} else {
				s.applyRoomObservation(account, &acfundanmu.UserLiveInfo{}, nil, output)
			}
			s.sessionMu.Unlock()

			deadline := time.NewTimer(5 * time.Second)
			defer deadline.Stop()
			tick := time.NewTicker(10 * time.Millisecond)
			defer tick.Stop()
			for f.streaming.Load() {
				select {
				case <-tick.C:
				case <-deadline.C:
					t.Fatal("confirmed broadcast end did not stop OBS")
				}
			}
			if stops := f.stops.Load(); stops != 1 {
				t.Fatalf("OBS received %d stop requests, want one", stops)
			}
		})
	}
}

type gatedTranscode struct {
	requested chan string
	release   chan struct{}
	starts    atomic.Int32
}

func (g *gatedTranscode) GetTranscodeInfo(streamName string) ([]acfundanmu.TranscodeInfo, error) {
	g.requested <- streamName
	<-g.release
	return []acfundanmu.TranscodeInfo{{}}, nil
}

func (*gatedTranscode) GetUserLiveInfo(int64) (*acfundanmu.UserLiveInfo, error) {
	return &acfundanmu.UserLiveInfo{}, nil
}

func (g *gatedTranscode) StartLive(string, string, string, bool, bool, *acfundanmu.LiveType) (string, error) {
	g.starts.Add(1)
	return "new-broadcast", nil
}

func TestStoppingOBSDiscardsALateTranscodeResult(t *testing.T) {
	f := newOBSFixture(t)
	owner, viewer := f.dial(t), f.dial(t)
	sendOBS(t, owner, obsConnectType)
	output := readOBS(t, owner)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	account := &session{ctx: ctx, cancel: cancel}
	s := f.server
	s.sessionMu.Lock()
	s.session = account
	s.sessionMu.Unlock()
	job := s.obs.queueAutoStart(account, s.obs.current(), 123, output.OutputID, "original-stream", liveStartOptions{})
	if job == nil {
		t.Fatal("OBS automation did not accept the active output")
	}
	upstream := &gatedTranscode{requested: make(chan string, 1), release: make(chan struct{})}
	defer func() {
		select {
		case <-upstream.release:
		default:
			close(upstream.release)
		}
	}()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.runAutoStart(job, upstream)
	}()
	_ = owner.Close()
	select {
	case streamName := <-upstream.requested:
		if streamName != "original-stream" {
			t.Fatalf("transcode lookup used %q, want the original stream", streamName)
		}
	case <-ctx.Done():
		t.Fatal("closing the initiating client should not stop the backend job")
	}
	sendOBS(t, viewer, obsStopType)
	stopped := readOBS(t, viewer)
	if stopped.Streaming || stopped.AutoStart.Phase != "cancelled" || f.stops.Load() != 1 {
		t.Fatalf("manual stop did not cancel the waiting job: %+v", stopped)
	}
	close(upstream.release)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("the cancelled job did not exit after the late response")
	}
	sendOBS(t, viewer, obsStatusType)
	if got := readOBS(t, viewer); upstream.starts.Load() != 0 || got.AutoStart.Phase != "cancelled" {
		t.Fatalf("late transcode response changed the cancelled job: %+v", got)
	}
}
