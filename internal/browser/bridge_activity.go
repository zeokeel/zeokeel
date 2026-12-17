package browser

import (
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
)

// ---------------------------------------------------------------------------
// 活动时间线
// ---------------------------------------------------------------------------

// ActivityFilter 是活动时间线查询条件：UserID 必填；SessionID 为空表示该用户全部会话；Cursor 为上一页最后一条的序号；
// From / To 为时间范围（From 含、To 不含，零值表示不限）。
type ActivityFilter struct {
	UserID    uuid.UUID
	SessionID string
	Limit     int
	Cursor    uint64
	From      time.Time
	To        time.Time
}

// ActivityPage 是活动时间线一页：Items 最新在前；NextCursor 为空表示没有更多。
type ActivityPage struct {
	Items      []ActivityEntry
	NextCursor string
}

// ActivityEntry 是活动时间线的一条记录（/me/browser 的「时间、站点、JS 摘要、结果」）。
type ActivityEntry struct {
	At            time.Time       `json:"at"`
	SessionID     string          `json:"sessionId,omitempty"`
	Action        string          `json:"action"` // evaluate | confirm | grant
	URL           string          `json:"url"`
	Origin        string          `json:"origin,omitempty"`
	Result        json.RawMessage `json:"result"`
	TaskID        string          `json:"taskId,omitempty"`
	ScriptSummary string          `json:"scriptSummary,omitempty"` // JS 摘要（单行、截断），不含完整脚本
	ScriptSHA256  string          `json:"scriptSha256,omitempty"`
	Outcome       string          `json:"outcome,omitempty"` // ok | denied | error
	DurationMS    int             `json:"durationMs,omitempty"`
	TabID         int             `json:"tabId,omitempty"`
	// UserID 用于按用户过滤，不输出到能力结果（防止管理员时间线混入其他用户字段）。
	UserID uuid.UUID `json:"-"`
}

type activityRecord struct {
	seq   uint64
	entry ActivityEntry
}

type activityRing struct {
	mu       sync.Mutex
	entries  []activityRecord
	nextSeq  uint64
	capacity int
}

func newActivityRing(capacity int) *activityRing {
	if capacity <= 0 {
		capacity = defaultActivityCapacity
	}
	return &activityRing{capacity: capacity}
}

func (r *activityRing) add(e ActivityEntry) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextSeq++
	seq := r.nextSeq
	r.entries = append(r.entries, activityRecord{seq: seq, entry: e})
	if len(r.entries) > r.capacity {
		r.entries = append([]activityRecord(nil), r.entries[len(r.entries)-r.capacity:]...)
	}
	return seq
}

func (r *activityRing) query(f ActivityFilter) ActivityPage {
	limit := f.Limit
	if limit <= 0 {
		limit = defaultActivityLimit
	}
	if limit > maxActivityLimit {
		limit = maxActivityLimit
	}
	page := ActivityPage{Items: make([]ActivityEntry, 0, limit)}
	r.mu.Lock()
	defer r.mu.Unlock()
	var lastSeq uint64
	more := false
	for i := len(r.entries) - 1; i >= 0; i-- {
		rec := r.entries[i]
		if rec.entry.UserID != f.UserID {
			continue
		}
		if f.SessionID != "" && rec.entry.SessionID != f.SessionID {
			continue
		}
		if f.Cursor > 0 && rec.seq >= f.Cursor {
			continue
		}
		if !f.From.IsZero() && rec.entry.At.Before(f.From) {
			continue
		}
		if !f.To.IsZero() && !rec.entry.At.Before(f.To) {
			continue
		}
		if len(page.Items) == limit {
			more = true
			break
		}
		page.Items = append(page.Items, rec.entry)
		lastSeq = rec.seq
	}
	if more && lastSeq > 0 {
		page.NextCursor = strconv.FormatUint(lastSeq, 10)
	}
	return page
}

func parseActivityCursor(raw string) (uint64, error) {
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || n == 0 {
		return 0, errors.New("cursor 无效")
	}
	return n, nil
}
