package backend

import (
	"context"
	"encoding/json"
	"sync"
)

type miniRoomState struct {
	UserID      string `json:"userId"`
	LiveID      string `json:"liveId"`
	OnlineCount int    `json:"onlineCount"`
	Pending     bool   `json:"pending"`
}

// A mini view is an in-memory projection of one authenticated room, not a separate AcFun session.
type miniView struct {
	mu          sync.Mutex
	account     *session
	state       miniRoomState
	recent      []json.RawMessage
	recentBytes int
	clients     map[chan string]struct{}
}

func (m *miniView) frame(recent []json.RawMessage) string {
	frame := struct {
		Type int `json:"type"`
		Data struct {
			miniRoomState
			Recent []json.RawMessage `json:"recent,omitempty"`
		} `json:"data"`
	}{Type: miniStateType}
	frame.Data.miniRoomState = m.state
	frame.Data.Recent = recent
	data, _ := json.Marshal(frame)
	return string(data)
}

func (m *miniView) sendLocked(frame string) {
	for client := range m.clients {
		select {
		case client <- frame:
		default:
			delete(m.clients, client)
			close(client)
		}
	}
}

func (m *miniView) changeAccount(account *session, userID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.account = account
	m.state = miniRoomState{UserID: userID, Pending: account != nil}
	m.recent, m.recentBytes = nil, 0
	m.sendLocked(m.frame(nil))
}

func (m *miniView) observe(account *session, liveID string, onlineCount *int) {
	m.updateRoom(account, liveID, onlineCount, "")
}

func (m *miniView) endRoom(account *session, liveID string) {
	if liveID != "" {
		m.updateRoom(account, "", nil, liveID)
	}
}

func (m *miniView) updateRoom(account *session, liveID string, onlineCount *int, expectedLiveID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.account != account || (expectedLiveID != "" && m.state.LiveID != expectedLiveID) {
		return
	}
	before := m.state
	if liveID != m.state.LiveID {
		m.recent, m.recentBytes = nil, 0
		m.state.OnlineCount = 0
	}
	m.state.LiveID = liveID
	m.state.Pending = false
	if liveID != "" && onlineCount != nil {
		m.state.OnlineCount = *onlineCount
	}
	if before != m.state {
		m.sendLocked(m.frame(nil))
	}
}

func (m *miniView) markPending(account *session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.account == account && !m.state.Pending {
		m.state.Pending = true
		m.sendLocked(m.frame(nil))
	}
}

func (m *miniView) canComment(account *session, liveID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.account == account && !m.state.Pending && liveID != "" && m.state.LiveID == liveID
}

func (m *miniView) matchesRoom(account *session, liveID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.account == account && liveID != "" && m.state.LiveID == liveID
}

func (m *miniView) danmu(account *session, liveID, message string) {
	if liveID == "" || len(message) > 32<<10 || !json.Valid([]byte(message)) {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.account != account || m.state.LiveID != liveID {
		return
	}
	m.recent = append(m.recent, json.RawMessage(message))
	m.recentBytes += len(message)
	for len(m.recent) > 100 || m.recentBytes > 128<<10 {
		m.recentBytes -= len(m.recent[0])
		m.recent[0] = nil
		m.recent = m.recent[1:]
	}
	m.sendLocked(message)
}

func (m *miniView) subscribe() (string, chan string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	client := make(chan string, 64)
	if m.clients == nil {
		m.clients = make(map[chan string]struct{})
	}
	m.clients[client] = struct{}{}
	return m.frame(m.recent), client
}

func (m *miniView) unsubscribe(client chan string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.clients[client]; ok {
		delete(m.clients, client)
		close(client)
	}
}

func (m *miniView) attach(ctx context.Context, conn *wsConn) error {
	initial, client := m.subscribe()
	if err := conn.send(initial); err != nil {
		m.unsubscribe(client)
		return err
	}
	go func() {
		defer m.unsubscribe(client)
		for {
			select {
			case <-ctx.Done():
				return
			case frame, ok := <-client:
				if !ok || conn.send(frame) != nil {
					_ = conn.c.Close()
					return
				}
			}
		}
	}()
	return nil
}
