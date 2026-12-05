package backend

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestEmbeddedSessionAccess(t *testing.T) {
	server, err := Start(Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	base := server.URL()[:strings.LastIndex(server.URL(), "/")+1]
	conn, response, err := dialer.Dial(base, nil)
	if conn != nil {
		_ = conn.Close()
	}
	if response != nil {
		_ = response.Body.Close()
	}
	if err == nil || response == nil || response.StatusCode != http.StatusNotFound {
		t.Fatal("the command endpoint was reachable without the instance address")
	}

	for _, tc := range []struct {
		name   string
		url    string
		kind   int
		result int
	}{
		{"main can query login state", server.URL(), getSessionType, 1},
		{"mini cannot start a login", server.MiniURL(), loginType, invalidReqType},
		{"mini cannot log out the instance", server.MiniURL(), logoutType, invalidReqType},
		{"main cannot act without an account", server.URL(), stopLiveType, needLogin},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, _, err := dialer.Dial(tc.url, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			if tc.url == server.MiniURL() {
				var initial struct {
					Type int `json:"type"`
				}
				if err := conn.ReadJSON(&initial); err != nil || initial.Type != miniStateType {
					t.Fatalf("missing initial mini state: %+v (%v)", initial, err)
				}
			}
			if err := conn.WriteJSON(map[string]any{"type": tc.kind, "requestID": "test"}); err != nil {
				t.Fatal(err)
			}
			var reply struct {
				Result int               `json:"result"`
				Data   map[string]string `json:"data"`
			}
			if err := conn.ReadJSON(&reply); err != nil {
				t.Fatal(err)
			}
			if reply.Result != tc.result {
				t.Fatalf("result = %d, want %d", reply.Result, tc.result)
			}
			if tc.kind == getSessionType && (len(reply.Data) != 1 || reply.Data["userID"] != "") {
				t.Fatalf("unexpected session response: %v", reply.Data)
			}
		})
	}
}
