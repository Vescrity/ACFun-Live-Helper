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

// The feed owns a bounded, account-scoped replay for the mini view.
type roomFeed struct {
	mu          sync.Mutex
	account     *session
	state       miniRoomState
	recent      []json.RawMessage
	recentBytes int
	clients     map[chan string]bool
}

func (m *roomFeed) frame(recent []json.RawMessage) string {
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

func (m *roomFeed) sendLocked(frame string, toMain, toMini bool) {
	for client, mini := range m.clients {
		if (mini && !toMini) || (!mini && !toMain) {
			continue
		}
		select {
		case client <- frame:
		default:
			delete(m.clients, client)
			close(client)
		}
	}
}

func (m *roomFeed) changeAccount(account *session, userID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.account = account
	m.state = miniRoomState{UserID: userID, Pending: account != nil}
	m.recent, m.recentBytes = nil, 0
	m.sendLocked(m.frame(nil), false, true)
}

func (m *roomFeed) observe(account *session, liveID string, onlineCount int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.account != account {
		return
	}
	before := m.state
	if liveID != m.state.LiveID {
		m.recent, m.recentBytes = nil, 0
	}
	m.state.LiveID = liveID
	m.state.Pending = false
	m.state.OnlineCount = onlineCount
	if before != m.state {
		m.sendLocked(m.frame(nil), false, true)
	}
}

func (m *roomFeed) markPending(account *session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.account == account && !m.state.Pending {
		m.state.Pending = true
		m.sendLocked(m.frame(nil), false, true)
	}
}

func (m *roomFeed) canComment(account *session, liveID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.account == account && !m.state.Pending && liveID != "" && m.state.LiveID == liveID
}

func (m *roomFeed) danmu(account *session, liveID, message string, display bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.account != account || liveID == "" || m.state.LiveID != liveID {
		return false
	}
	toMini := display && len(message) <= 32<<10
	if toMini {
		m.recent = append(m.recent, json.RawMessage(message))
		m.recentBytes += len(message)
		for len(m.recent) > 100 || m.recentBytes > 128<<10 {
			m.recentBytes -= len(m.recent[0])
			m.recent[0] = nil
			m.recent = m.recent[1:]
		}
	}
	m.sendLocked(message, true, toMini)
	return toMini
}

func (m *roomFeed) subscribe(mini bool) (string, chan string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	client := make(chan string, 64)
	if m.clients == nil {
		m.clients = make(map[chan string]bool)
	}
	m.clients[client] = mini
	if mini {
		return m.frame(m.recent), client
	}
	return "", client
}

func (m *roomFeed) unsubscribe(client chan string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.clients[client]; ok {
		delete(m.clients, client)
		close(client)
	}
}

func (m *roomFeed) attach(ctx context.Context, conn *wsConn) error {
	initial, client := m.subscribe(conn.isMini)
	if initial != "" {
		if err := conn.send(initial); err != nil {
			m.unsubscribe(client)
			return err
		}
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
