package queue

import (
	"testing"
	"time"
)

// ADR-507：续约一直出错（数据库抖动）时，到下一次续约前租约就会过期，处理器应停止，
// 否则租约被回收后另一个实例会把同一任务再执行一遍。
func TestLeaseLikelyExpired(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	cases := []struct {
		since time.Duration
		want  bool
	}{{0, false}, {20 * time.Second, false}, {39 * time.Second, false}, {40 * time.Second, true}, {2 * time.Minute, true}}
	for _, c := range cases {
		if got := leaseLikelyExpired(t0, t0.Add(c.since), 20*time.Second); got != c.want {
			t.Errorf("距上次续约成功 %v：%v，want %v", c.since, got, c.want)
		}
	}
}
