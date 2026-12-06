package backend

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/orzogc/acfundanmu"
)

func TestLiveJournalSettlesWithoutAViewAndBackfillsTheOriginalAccount(t *testing.T) {
	dir := t.TempDir()
	path := func(uid int64) string { return filepath.Join(dir, strconv.FormatInt(uid, 10)+".json") }
	load := func(uid int64) (LiveJournalData, error) {
		var data LiveJournalData
		encoded, err := os.ReadFile(path(uid))
		if errors.Is(err, os.ErrNotExist) {
			return data, nil
		}
		if err != nil {
			return data, err
		}
		err = json.Unmarshal(encoded, &data)
		return data, err
	}
	savedSummary := make(chan struct{}, 1)
	s, err := Start(Options{
		LoadLiveJournal: load,
		SaveLiveJournal: func(uid int64, data LiveJournalData) error {
			encoded, err := json.Marshal(data)
			if err != nil {
				return err
			}
			if err := os.WriteFile(path(uid), encoded, 0o600); err != nil {
				return err
			}
			if uid == 100 && len(data.Records) != 0 && !data.Records[0].SummaryPending {
				select {
				case savedSummary <- struct{}{}:
				default:
				}
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx, cancel := context.WithTimeout(s.ctx, 8*time.Second)
	defer cancel()
	s.listenDanmu = func(sub *danmuSubscription, _ func(int, any)) error { <-sub.ctx.Done(); return nil }
	activate := func(uid int64) *session {
		s.sessionMu.Lock()
		defer s.sessionMu.Unlock()
		if s.session != nil {
			s.session.cancel()
		}
		accountCtx, closeAccount := context.WithCancel(ctx)
		a := &session{ctx: accountCtx, cancel: closeAccount, uid: uid}
		s.session = a
		s.view.changeAccount(a, a.userID())
		return a
	}
	observe := func(a *session, profile *acfundanmu.UserLiveInfo) {
		s.sessionMu.Lock()
		defer s.sessionMu.Unlock()
		s.applyRoomObservation(a, profile, nil, obsOutput{})
	}
	started := time.Now().Add(-time.Minute).UnixMilli()
	first := activate(100)
	requested := make(chan string, 1)
	answer := make(chan *acfundanmu.Summary, 1)
	s.summaryLookup = func(a *session, liveID string) (*acfundanmu.Summary, error) {
		select {
		case requested <- a.userID() + ":" + liveID:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		select {
		case reply := <-answer:
			return reply, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	observe(first, &acfundanmu.UserLiveInfo{LiveID: "first-live", Title: "原始标题", LiveStartTime: started, OnlineCount: 12})
	observe(first, &acfundanmu.UserLiveInfo{})
	observe(first, &acfundanmu.UserLiveInfo{})
	select {
	case request := <-requested:
		if request != "100:first-live" {
			t.Fatalf("unexpected summary request %q", request)
		}
	case <-ctx.Done():
		t.Fatal("confirmed end did not start a summary request")
	}
	data, err := load(100)
	if err != nil || len(data.Records) != 1 || len(data.Settled) != 1 || !data.Records[0].SummaryPending {
		t.Fatalf("no settled record was saved before summary lookup finished: %+v (%v)", data, err)
	}
	observe(first, &acfundanmu.UserLiveInfo{LiveID: "next-live", Title: "下一场", OnlineCount: 55})
	second := activate(200)
	observe(second, &acfundanmu.UserLiveInfo{LiveID: "other-account", Title: "另一账号"})
	answer <- &acfundanmu.Summary{WatchCount: "500", Duration: 61_000}
	select {
	case <-savedSummary:
	case <-ctx.Done():
		t.Fatal("late summary was not saved for the original account")
	}

	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, _, err := dialer.DialContext(ctx, s.URL(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	_ = conn.SetReadDeadline(deadline)
	read := func(userID string) journalView {
		t.Helper()
		if err := conn.WriteJSON(map[string]any{"type": getLiveJournalType, "requestID": "journal", "userID": userID}); err != nil {
			t.Fatal(err)
		}
		var reply struct {
			Result int         `json:"result"`
			Data   journalView `json:"data"`
		}
		if err := conn.ReadJSON(&reply); err != nil || reply.Result != 1 || reply.Data.Records == nil {
			t.Fatalf("journal reply for %s: %+v (%v)", userID, reply, err)
		}
		return reply.Data
	}
	if current := read("200"); len(*current.Records) != 0 || current.ActiveStartedAt == 0 {
		t.Fatalf("previous account's late summary affected current journal: %+v", current)
	}
	activate(100)
	records := *read("100").Records
	if len(records) != 1 {
		t.Fatalf("expected one record, got %d", len(records))
	}
	r := records[0]
	if r.LiveID != "first-live" || r.Title != "原始标题" || r.WatchCount != "500" || r.Duration != 61_000 || r.SummaryPending ||
		len(r.Timeline) == 0 || r.Timeline[0].OnlineCount != 12 {
		t.Fatalf("late summary did not enrich the original broadcast: %+v", r)
	}
	data, err = load(100)
	if err != nil || data.Active == nil || data.Active.LiveID != "next-live" || len(data.Settled) != 1 {
		t.Fatalf("late summary changed the next broadcast or settled twice: %+v (%v)", data, err)
	}
}

func TestLiveJournalRestoresAndDoesNotResurrectAnEndedRecord(t *testing.T) {
	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.Local)
	start := now.Add(-2 * time.Minute).UnixMilli()
	lastSeen := now.Add(-time.Minute).UnixMilli()
	j := liveJournal{
		accounts: make(map[int64]*journalAccount),
		load: func(int64) (LiveJournalData, error) {
			return LiveJournalData{Active: &LiveRecord{LiveID: "broadcast", StartedAt: start, LastSeen: lastSeen}}, nil
		},
	}
	j.observe(100, "", &acfundanmu.UserLiveInfo{}, nil, now)
	view, err := j.view(100, 0, now)
	if err != nil || view.Records == nil || len(*view.Records) != 1 || (*view.Records)[0].EndedAt != lastSeen || view.TodaySeconds != 60 {
		t.Fatalf("restored timer counted downtime as live: %+v (%v)", view, err)
	}
	liveID := j.claimSummary(100, now)
	if liveID != "broadcast" {
		t.Fatalf("expected summary for restored broadcast, got %q", liveID)
	}
	if err := j.remove(100, liveID, now); err != nil {
		t.Fatal(err)
	}
	j.applySummary(100, liveID, &acfundanmu.Summary{WatchCount: "123"}, now)
	if j.observe(100, "", &acfundanmu.UserLiveInfo{LiveID: liveID}, nil, now) {
		t.Fatal("a stale sample reopened a settled broadcast")
	}
	view, err = j.view(100, 0, now)
	if err != nil || view.Records == nil || len(*view.Records) != 0 || view.ActiveStartedAt != 0 || view.TodaySeconds != 60 {
		t.Fatalf("deletion was reversed or changed the settled timer: %+v (%v)", view, err)
	}
}
