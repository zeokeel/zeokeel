package workflow

import (
	"slices"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/expr/worktime"
)

var slaLoc, _ = time.LoadLocation("Asia/Shanghai")

// slaCal：周一到周五 09:00–18:00；2026-12-16（周三）放假。
func slaCal() *worktime.Calendar {
	c := worktime.Default(slaLoc)
	c.Days = map[string]worktime.Day{"2026-12-16": {Kind: worktime.Holiday}}
	return c
}

func slaAt(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, slaLoc)
	if err != nil {
		panic(err)
	}
	return t
}

func adv(t *testing.T, c *slaClock, in slaConds, now string) (*slaClock, []string) {
	t.Helper()
	out, evs, err := advanceClock(c, in, slaAt(now), slaCal(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return out, evs
}

func TestSLAClockStartPauseResumeStop(t *testing.T) {
	// 周一 10:00 创建，目标 4 工作小时 → 14:00 到期，13:00 预警
	c, evs := adv(t, nil, slaConds{Start: true, Target: 4 * time.Hour}, "2026-12-14 10:00")
	if c.Status != slaRunning || !c.DueAt.Equal(slaAt("2026-12-14 14:00")) || !c.WarnAt.Equal(slaAt("2026-12-14 13:00")) || len(evs) != 0 {
		t.Fatalf("开始：%+v %v", c, evs)
	}
	// 11:00 暂停（已用 1 小时）
	c, _ = adv(t, c, slaConds{Start: true, Pause: true, Target: 4 * time.Hour}, "2026-12-14 11:00")
	if c.Status != slaPaused || c.ElapsedS != 3600 || c.SegmentFrom != nil || c.DueAt != nil {
		t.Fatalf("暂停：%+v", c)
	}
	// 次日 10:00 恢复：剩余 3 小时 → 13:00 到期；暂停累计 23 小时（自然时间）
	c, _ = adv(t, c, slaConds{Start: true, Target: 4 * time.Hour}, "2026-12-15 10:00")
	if c.Status != slaRunning || !c.DueAt.Equal(slaAt("2026-12-15 13:00")) || c.PausedS != 23*3600 {
		t.Fatalf("恢复：%+v", c)
	}
	// 12:00 停止 → 达成
	c, evs = adv(t, c, slaConds{Start: true, Stop: true, Target: 4 * time.Hour}, "2026-12-15 12:00")
	if c.Status != slaMet || c.StoppedAt == nil || c.ElapsedS != 3*3600 || !slices.Equal(evs, []string{"met"}) {
		t.Fatalf("停止：%+v %v", c, evs)
	}
	// 已停止后的事件不再产生新事件
	c, evs = adv(t, c, slaConds{Start: true, Stop: true, Target: 4 * time.Hour}, "2026-12-15 15:00")
	if c.Status != slaMet || len(evs) != 0 {
		t.Fatalf("重复停止：%+v %v", c, evs)
	}
}

func TestSLAClockStartCondition(t *testing.T) {
	c, _ := adv(t, nil, slaConds{Start: false, Target: time.Hour}, "2026-12-14 10:00")
	if c != nil {
		t.Fatalf("未满足开始条件不应计时：%+v", c)
	}
	// 创建时已满足停止条件：立即达成
	c, evs := adv(t, nil, slaConds{Start: true, Stop: true, Target: time.Hour}, "2026-12-14 10:00")
	if c.Status != slaMet || !slices.Equal(evs, []string{"met"}) {
		t.Fatalf("立即达成：%+v %v", c, evs)
	}
}

// 目标变化（如优先级提高）时按已用时长重算截止时间；新截止时间已过则立即超时。
func TestSLAClockTargetChange(t *testing.T) {
	c, _ := adv(t, nil, slaConds{Start: true, Target: 8 * time.Hour}, "2026-12-14 10:00")
	if !c.DueAt.Equal(slaAt("2026-12-14 18:00")) {
		t.Fatalf("8 小时：%v", c.DueAt)
	}
	c, _ = adv(t, c, slaConds{Start: true, Target: 2 * time.Hour}, "2026-12-14 11:00")
	if !c.DueAt.Equal(slaAt("2026-12-14 12:00")) || c.Status != slaRunning {
		t.Fatalf("改为 2 小时：%+v", c)
	}
	c, evs := adv(t, c, slaConds{Start: true, Target: 30 * time.Minute}, "2026-12-14 11:00")
	if c.Status != slaBreached || c.BreachedAt == nil || !slices.Equal(evs, []string{"breached"}) {
		t.Fatalf("改为 30 分钟应立即超时：%+v %v", c, evs)
	}
	// 超时后停止：保持 breached，不再发事件
	c, evs = adv(t, c, slaConds{Start: true, Stop: true, Target: 30 * time.Minute}, "2026-12-14 12:00")
	if c.Status != slaBreached || c.StoppedAt == nil || len(evs) != 0 {
		t.Fatalf("超时后停止：%+v %v", c, evs)
	}
}

// 节假日不计时：周二 17:00 起 2 小时，周三放假 → 周四 10:00。
func TestSLAClockHoliday(t *testing.T) {
	c, _ := adv(t, nil, slaConds{Start: true, Target: 2 * time.Hour}, "2026-12-15 17:00")
	if !c.DueAt.Equal(slaAt("2026-12-17 10:00")) {
		t.Fatalf("跳过节假日：%v", c.DueAt)
	}
}

func TestSLAClockTick(t *testing.T) {
	c, _ := adv(t, nil, slaConds{Start: true, Target: 4 * time.Hour}, "2026-12-14 10:00")
	if evs := tickClock(c, slaAt("2026-12-14 12:59")); len(evs) != 0 {
		t.Fatalf("未到预警：%v", evs)
	}
	if evs := tickClock(c, slaAt("2026-12-14 13:00")); !slices.Equal(evs, []string{"warning"}) || !c.Warned {
		t.Fatalf("预警：%v %+v", evs, c)
	}
	if evs := tickClock(c, slaAt("2026-12-14 13:30")); len(evs) != 0 {
		t.Fatalf("只预警一次：%v", evs)
	}
	if evs := tickClock(c, slaAt("2026-12-14 14:00")); !slices.Equal(evs, []string{"breached"}) || c.Status != slaBreached {
		t.Fatalf("超时：%v %+v", evs, c)
	}
	if evs := tickClock(c, slaAt("2026-12-14 15:00")); len(evs) != 0 {
		t.Fatalf("只超时一次：%v", evs)
	}
	// 暂停中的不超时
	p, _ := adv(t, nil, slaConds{Start: true, Pause: true, Target: time.Hour}, "2026-12-14 10:00")
	if evs := tickClock(p, slaAt("2026-12-20 10:00")); len(evs) != 0 || p.Status != slaPaused {
		t.Fatalf("暂停中：%v %+v", evs, p)
	}
}

func TestSLAClockDeleteRestoreReopen(t *testing.T) {
	c, _ := adv(t, nil, slaConds{Start: true, Target: 4 * time.Hour}, "2026-12-14 10:00")
	c, _ = adv(t, c, slaConds{Deleted: true}, "2026-12-14 11:00")
	if c.Status != slaCanceled || c.ElapsedS != 3600 || c.DueAt != nil {
		t.Fatalf("删除：%+v", c)
	}
	if evs := tickClock(c, slaAt("2026-12-20 10:00")); len(evs) != 0 {
		t.Fatalf("已取消不超时：%v", evs)
	}
	// 恢复：继续计时（已用 1 小时）
	c, _ = adv(t, c, slaConds{Start: true, Target: 4 * time.Hour}, "2026-12-15 09:00")
	if c.Status != slaRunning || !c.DueAt.Equal(slaAt("2026-12-15 12:00")) {
		t.Fatalf("恢复：%+v", c)
	}
	c, _ = adv(t, c, slaConds{Start: true, Stop: true, Target: 4 * time.Hour}, "2026-12-15 10:00")
	// 重新打开（停止条件不再成立）：继续计时
	c, evs := adv(t, c, slaConds{Start: true, Target: 4 * time.Hour}, "2026-12-15 14:00")
	if c.Status != slaRunning || c.StoppedAt != nil || !c.DueAt.Equal(slaAt("2026-12-15 16:00")) || len(evs) != 0 {
		t.Fatalf("重新打开：%+v %v", c, evs)
	}
}

func TestSLAClockRemaining(t *testing.T) {
	c, _ := adv(t, nil, slaConds{Start: true, Target: 4 * time.Hour}, "2026-12-14 10:00")
	r, err := c.remaining(slaAt("2026-12-14 12:30"), slaCal())
	if err != nil || r != 90*time.Minute {
		t.Fatalf("剩余：%v %v", r, err)
	}
	r, _ = c.remaining(slaAt("2026-12-14 15:00"), slaCal())
	if r != -time.Hour {
		t.Fatalf("超出为负：%v", r)
	}
	if st := c.stateValue(); st != "running" {
		t.Fatalf("stateValue：%s", st)
	}
}
