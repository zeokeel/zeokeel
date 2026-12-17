package data

import (
	"testing"
	"time"
)

// 写回值与当前值的比较：日期时间按时刻比较（to_jsonb 的格式带会话时区偏移，与写回的 UTC 值文本不同）。
func TestSLASameValue(t *testing.T) {
	due := time.Date(2026, 12, 14, 6, 0, 0, 0, time.UTC)
	cases := []struct {
		old, new any
		want     bool
	}{
		{"2026-12-14T14:00:00+08:00", due, true},
		{"2026-12-14T06:00:00+00:00", "2026-12-14T06:00:00Z", true},
		{"2026-12-14T06:00:01+00:00", due, false},
		{"running", "running", true},
		{"running", "paused", false},
		{nil, nil, true},
		{"2026-12-14T06:00:00+00:00", nil, false},
		{nil, due, false},
		{"2026-12-31", "2026-12-31", true},
	}
	for i, c := range cases {
		if got := slaSameValue(c.old, c.new); got != c.want {
			t.Errorf("%d：%v vs %v = %v", i, c.old, c.new, got)
		}
	}
}
