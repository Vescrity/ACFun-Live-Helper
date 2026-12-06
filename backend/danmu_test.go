package backend

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/orzogc/acfundanmu"
)

func TestSharedDanmuSurvivesTheLastMainTabAndRecoversAfterConfirmation(t *testing.T) {
	overlay := make(chan string, 4)
	s, err := Start(Options{OnDanmu: func(event string) { overlay <- event }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx, cancel := context.WithTimeout(s.ctx, 8*time.Second)
	defer cancel()
	account := &session{ctx: ctx, cancel: cancel, uid: 123}
	s.sessionMu.Lock()
	s.session = account
	s.view.changeAccount(account, account.userID())
	s.sessionMu.Unlock()

	type listener struct {
		sub     *danmuSubscription
		publish func(int, any)
		exit    chan error
	}
	listeners := make(chan listener, 4)
	s.listenDanmu = func(sub *danmuSubscription, publish func(int, any)) error {
		l := listener{sub: sub, publish: publish, exit: make(chan error, 1)}
		select {
		case listeners <- l:
		case <-sub.ctx.Done():
			return nil
		}
		select {
		case err := <-l.exit:
			return err
		case <-sub.ctx.Done():
			return nil
		}
	}

	dial := func(url string) *websocket.Conn {
		t.Helper()
		conn, _, err := (&websocket.Dialer{HandshakeTimeout: 5 * time.Second}).DialContext(ctx, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		deadline, _ := ctx.Deadline()
		_ = conn.SetReadDeadline(deadline)
		return conn
	}
	read := func(conn *websocket.Conn, expected string) {
		t.Helper()
		_, data, err := conn.ReadMessage()
		if err != nil || !strings.Contains(string(data), expected) {
			t.Fatalf("wanted %q, received %s (%v)", expected, data, err)
		}
	}
	mainA, mainB, mini := dial(s.URL()), dial(s.URL()), dial(s.MiniURL())
	for _, conn := range []*websocket.Conn{mainA, mainB} {
		if err := conn.WriteJSON(map[string]any{"type": getSessionType, "requestID": "ready"}); err != nil {
			t.Fatal(err)
		}
		read(conn, `"requestID":"ready"`)
	}
	read(mini, `"userId":"123"`)
	sample := &acfundanmu.UserLiveInfo{LiveID: "broadcast", OnlineCount: 34}
	observe := func(info *acfundanmu.UserLiveInfo, err error) *danmuSubscription {
		s.sessionMu.Lock()
		defer s.sessionMu.Unlock()
		s.applyRoomObservation(account, info, err, obsOutput{})
		s.danmuMu.Lock()
		defer s.danmuMu.Unlock()
		return s.danmu
	}
	awaitListener := func() listener {
		t.Helper()
		select {
		case l := <-listeners:
			return l
		case <-ctx.Done():
			t.Fatal("expected exactly one upstream listener to start")
			return listener{}
		}
	}
	readOverlay := func(expected string) {
		t.Helper()
		select {
		case event := <-overlay:
			if !strings.Contains(event, expected) {
				t.Fatalf("wanted overlay event %q, received %s", expected, event)
			}
		case <-ctx.Done():
			t.Fatalf("overlay did not receive %q", expected)
		}
	}

	observe(sample, nil)
	first := awaitListener()
	if observe(sample, nil) != first.sub {
		t.Fatal("an unchanged room replaced its active listener")
	}
	read(mini, `"liveId":"broadcast"`)
	first.publish(commentType, map[string]string{"content": "with main tabs"})
	read(mainA, "with main tabs")
	read(mainB, "with main tabs")
	read(mini, "with main tabs")
	readOverlay("with main tabs")
	_ = mainA.Close()
	_ = mainB.Close()
	first.publish(commentType, map[string]string{"content": "without main tabs"})
	read(mini, "without main tabs")
	readOverlay("without main tabs")

	first.exit <- errors.New("upstream socket closed")
	select {
	case <-first.sub.done:
	case <-ctx.Done():
		t.Fatal("the failed listener did not exit")
	}
	if observe(nil, errors.New("status timeout")) != first.sub {
		t.Fatal("unknown live status replaced the listener instead of waiting for confirmation")
	}
	read(mini, `"liveId":"broadcast","onlineCount":34,"pending":true`)
	observe(sample, nil)
	second := awaitListener()
	if second.sub == first.sub || second.sub.liveID != first.sub.liveID {
		t.Fatal("the next confirmed sample did not resume the same broadcast")
	}
	read(mini, `"liveId":"broadcast","onlineCount":34,"pending":false`)
	second.publish(commentType, map[string]string{"content": "after reconnect"})
	read(mini, "after reconnect")
	readOverlay("after reconnect")
}
