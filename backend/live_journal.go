package backend

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/orzogc/acfundanmu"
)

const journalCheckpoint = 30 * time.Second
const summaryRetry = 30 * time.Second
const maxVisibleRecords = 100

type LiveJournalData struct {
	Active  *LiveRecord             `json:"active,omitempty"`
	Records []LiveRecord            `json:"records"`
	Settled map[string]liveInterval `json:"settled"`
}

type liveInterval struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}

type LiveRecord struct {
	LiveID         string          `json:"liveId"`
	Title          string          `json:"title"`
	StartedAt      int64           `json:"startedAtMs"`
	LastSeen       int64           `json:"lastSeenMs,omitempty"`
	EndedAt        int64           `json:"endedAtMs,omitempty"`
	EndReason      string          `json:"endReason,omitempty"`
	Duration       int64           `json:"durationMs"`
	DanmakuCount   int             `json:"danmakuCount"`
	OnlineCount    int             `json:"onlineCount"`
	LikeCount      string          `json:"likeCount"`
	WatchCount     string          `json:"watchCount"`
	Diamond        int             `json:"diamond"`
	Gift           int             `json:"gift"`
	Banana         int             `json:"banana"`
	SummaryPending bool            `json:"summaryPending"`
	Timeline       []timelinePoint `json:"timeline"`
}

type timelinePoint struct {
	Time         int64 `json:"time"`
	OnlineCount  int   `json:"onlineCount"`
	DanmakuCount int   `json:"danmakuCount"`
}

type journalView struct {
	Revision        int           `json:"revision"`
	ActiveStartedAt int64         `json:"activeStartedAt"`
	DayStartedAt    int64         `json:"dayStartedAt"`
	TodaySeconds    int64         `json:"todaySeconds"`
	Records         *[]LiveRecord `json:"records,omitempty"`
	SaveError       string        `json:"saveError,omitempty"`
}

type journalAccount struct {
	data       LiveJournalData
	revision   int
	dirty      bool
	savedAt    time.Time
	saveErr    error
	querying   string
	retryAfter map[string]time.Time
}

type liveJournal struct {
	mu       sync.Mutex
	accounts map[int64]*journalAccount
	load     func(int64) (LiveJournalData, error)
	save     func(int64, LiveJournalData) error
	closed   bool
}

func (j *liveJournal) account(uid int64) (*journalAccount, error) {
	if j.closed {
		return nil, errors.New("直播记录已关闭")
	}
	if a := j.accounts[uid]; a != nil {
		return a, nil
	}
	a := &journalAccount{revision: 1, retryAfter: make(map[string]time.Time)}
	if j.load != nil {
		data, err := j.load(uid)
		if err != nil {
			return nil, fmt.Errorf("读取直播记录: %w", err)
		}
		a.data = data
	}
	if a.data.Settled == nil {
		a.data.Settled = make(map[string]liveInterval)
	}
	j.accounts[uid] = a
	return a, nil
}

func (j *liveJournal) flush(uid int64, a *journalAccount, now time.Time) {
	if !a.dirty {
		return
	}
	if j.save != nil {
		a.saveErr = j.save(uid, a.data)
		if a.saveErr != nil {
			return
		}
	}
	a.dirty = false
	a.savedAt = now
}

func (j *liveJournal) close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	var err error
	for uid, a := range j.accounts {
		j.flush(uid, a, time.Now())
		if a.saveErr != nil {
			err = errors.Join(err, fmt.Errorf("保存 UID %d 的直播记录: %w", uid, a.saveErr))
		}
	}
	j.closed = true
	return err
}

// observe handles only successful AcFun status samples or explicit successful stop replies.
func (j *liveJournal) observe(uid int64, previous string, info *acfundanmu.UserLiveInfo, stop *acfundanmu.StopPushInfo, now time.Time) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	a, err := j.account(uid)
	if err != nil {
		return true
	}
	if _, done := a.data.Settled[info.LiveID]; info.LiveID != "" && done {
		return false
	}
	stamp := now.UnixMilli()
	changed := false
	if active := a.data.Active; active != nil && active.LiveID != info.LiveID {
		ended := stamp
		if previous != active.LiveID && stop == nil {
			ended = active.LastSeen
		}
		if info.LiveID != "" && info.LiveStartTime >= active.LastSeen && info.LiveStartTime < ended {
			ended = info.LiveStartTime
		}
		a.settle(ended, info.LiveID != "", stop)
		changed = true
	}
	if info.LiveID != "" {
		active := a.data.Active
		if active == nil {
			active = &LiveRecord{LiveID: info.LiveID, StartedAt: stamp}
			a.data.Active = active
			changed = true
		}
		if info.LiveStartTime > 0 && info.LiveStartTime <= stamp {
			active.StartedAt = info.LiveStartTime
		}
		if info.Title != "" {
			active.Title = info.Title
		}
		active.LastSeen = max(active.LastSeen, stamp)
		active.OnlineCount = info.OnlineCount
		active.LikeCount = fmt.Sprint(info.LikeCount)
		active.sample(stamp)
		a.dirty = true
	}
	if changed || now.Sub(a.savedAt) >= journalCheckpoint {
		j.flush(uid, a, now)
	}
	return true
}

func (r *LiveRecord) sample(stamp int64) {
	if n := len(r.Timeline); n != 0 && stamp-r.Timeline[n-1].Time < journalCheckpoint.Milliseconds() {
		return
	}
	r.Timeline = append(r.Timeline, timelinePoint{stamp, r.OnlineCount, r.DanmakuCount})
	if len(r.Timeline) > 720 {
		r.Timeline = r.Timeline[1:]
	}
}

func (a *journalAccount) settle(ended int64, replaced bool, stop *acfundanmu.StopPushInfo) {
	r := *a.data.Active
	a.data.Active = nil
	if _, done := a.data.Settled[r.LiveID]; done {
		a.dirty = true
		return
	}
	r.EndedAt = max(r.StartedAt, ended)
	r.Duration = r.EndedAt - r.StartedAt
	r.EndReason = "AcFun 显示已关播"
	if replaced {
		r.EndReason = "直播场次已变化"
	}
	if stop != nil {
		r.EndReason = "主播关播"
		if stop.EndReason != "" {
			r.EndReason = stop.EndReason
		}
		if stop.Duration > 0 {
			r.Duration = stop.Duration
		}
	}
	r.sample(r.EndedAt)
	r.SummaryPending = true
	a.data.Records = append([]LiveRecord{r}, a.data.Records...)
	if len(a.data.Records) > maxVisibleRecords {
		for _, removed := range a.data.Records[maxVisibleRecords:] {
			delete(a.retryAfter, removed.LiveID)
		}
		a.data.Records = a.data.Records[:maxVisibleRecords]
	}
	a.data.Settled[r.LiveID] = recordInterval(r)
	a.revision++
	a.dirty = true
}

func recordInterval(r LiveRecord) liveInterval {
	end := r.EndedAt
	if r.Duration > 0 && r.Duration <= end-r.StartedAt {
		end = r.StartedAt + r.Duration
	}
	return liveInterval{r.StartedAt, end}
}

func (j *liveJournal) comment(uid int64, liveID string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if a := j.accounts[uid]; !j.closed && a != nil && a.data.Active != nil && a.data.Active.LiveID == liveID {
		a.data.Active.DanmakuCount++
		a.dirty = true
	}
}

func (j *liveJournal) claimSummary(uid int64, now time.Time) string {
	j.mu.Lock()
	defer j.mu.Unlock()
	a := j.accounts[uid]
	if j.closed || a == nil || a.querying != "" {
		return ""
	}
	for _, r := range a.data.Records {
		if r.SummaryPending && !now.Before(a.retryAfter[r.LiveID]) {
			a.querying = r.LiveID
			return r.LiveID
		}
	}
	return ""
}

func (j *liveJournal) applySummary(uid int64, liveID string, summary *acfundanmu.Summary, now time.Time) {
	j.mu.Lock()
	defer j.mu.Unlock()
	a := j.accounts[uid]
	if j.closed || a == nil || a.querying != liveID {
		return
	}
	a.querying = ""
	for index := range a.data.Records {
		r := &a.data.Records[index]
		if r.LiveID != liveID {
			continue
		}
		if summary == nil {
			a.retryAfter[liveID] = now.Add(summaryRetry)
			return
		}
		delete(a.retryAfter, liveID)
		r.SummaryPending = false
		r.WatchCount, r.LikeCount = summary.WatchCount, summary.LikeCount
		r.Diamond, r.Gift, r.Banana = summary.DiamondCount, summary.GiftCount, summary.BananaCount
		if summary.Duration > 0 {
			r.Duration = summary.Duration
			if end := r.StartedAt + r.Duration; end >= r.StartedAt && end <= now.UnixMilli() {
				r.EndedAt = end
			}
		}
		a.data.Settled[liveID] = recordInterval(*r)
		a.revision++
		a.dirty = true
		j.flush(uid, a, now)
		return
	}
}

func (s *Server) scheduleSummary(account *session) {
	if s.ctx.Err() != nil || (account.client == nil && s.summaryLookup == nil) {
		return
	}
	uid := account.uid
	liveID := s.journal.claimSummary(uid, time.Now())
	if liveID == "" {
		return
	}
	lookup := s.summaryLookup
	go func() {
		var summary *acfundanmu.Summary
		var err error
		if lookup != nil {
			summary, err = lookup(account, liveID)
		} else {
			summary, err = account.client.GetSummary(liveID)
		}
		if err != nil || (summary != nil && *summary == (acfundanmu.Summary{})) {
			summary = nil
		}
		s.journal.applySummary(uid, liveID, summary, time.Now())
	}()
}

func (j *liveJournal) view(uid int64, revision int, now time.Time) (journalView, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	a, err := j.account(uid)
	if err != nil {
		return journalView{}, err
	}
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).UnixMilli()
	view := journalView{Revision: a.revision, DayStartedAt: day}
	if active := a.data.Active; active != nil {
		view.ActiveStartedAt = active.StartedAt
	}
	var elapsed int64
	for _, span := range a.data.Settled {
		elapsed += max(0, min(now.UnixMilli(), span.End)-max(day, span.Start))
	}
	view.TodaySeconds = elapsed / 1000
	if revision != a.revision {
		records := append([]LiveRecord{}, a.data.Records...)
		view.Records = &records
	}
	if a.saveErr != nil {
		view.SaveError = fmt.Sprintf("保存直播记录: %v", a.saveErr)
	}
	return view, nil
}

func (j *liveJournal) remove(uid int64, liveID string, now time.Time) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	a, err := j.account(uid)
	if err != nil {
		return err
	}
	for index, r := range a.data.Records {
		if r.LiveID != liveID {
			continue
		}
		// Keep the settlement interval: deletion must not reset the timer or allow a late summary to recreate a row.
		next := a.data
		next.Records = append(append([]LiveRecord{}, next.Records[:index]...), next.Records[index+1:]...)
		if j.save != nil {
			if err := j.save(uid, next); err != nil {
				return fmt.Errorf("删除直播记录: %w", err)
			}
		}
		a.data = next
		a.dirty, a.saveErr, a.savedAt = false, nil, now
		delete(a.retryAfter, liveID)
		a.revision++
		break
	}
	return nil
}
