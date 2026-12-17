package workflow

import (
	"time"

	"github.com/zeokeel/zeokeel/internal/expr/worktime"
)

// 服务时限计时的状态机（第 11.12 节，ADR-091）：纯函数，不访问数据库。

// SLA 计时状态（sla_clock.status）。
const (
	slaRunning  = "running"
	slaPaused   = "paused"
	slaMet      = "met"
	slaBreached = "breached"
	slaCanceled = "canceled"
)

// SLA 事件后缀（<反转组名>.sla.<后缀>）。
const (
	slaEventWarning  = "warning"
	slaEventBreached = "breached"
	slaEventMet      = "met"
)

// slaClock 是 sla_clock 的一行。ElapsedS 为已累计的工作秒数（不含当前运行段 SegmentFrom 起的部分）。
type slaClock struct {
	Status      string
	Calendar    string
	Title       string
	StartedAt   time.Time
	SegmentFrom *time.Time
	ElapsedS    int64
	PausedS     int64
	PausedAt    *time.Time
	TargetS     int64
	DueAt       *time.Time
	WarnAt      *time.Time
	Warned      bool
	BreachedAt  *time.Time
	StoppedAt   *time.Time
	RowVersion  int64
	NotifyTo    map[string]string // 通知字段的取值快照
}

// slaConds 是一次求值的条件结果。Deleted 表示记录已删除。
type slaConds struct {
	Start, Pause, Stop bool
	Target             time.Duration
	Deleted            bool
}

func tp(t time.Time) *time.Time { return &t }

// advanceClock 按条件推进计时（c 为 nil 表示尚未开始），返回新状态与产生的事件（met / breached）。
// 规则：未开始且 start 为真 → 开始；stop 为真 → 停止（到期前为 met，否则 breached）；已停止而 stop 不再为真 → 重新打开继续计时；
// pause 为真 → 暂停（累计工作时长），否则恢复；运行中按目标重算截止与预警时刻，截止时刻已过则立即超时；
// 记录删除 → canceled（已超时的保持 breached），恢复后继续计时。
func advanceClock(c *slaClock, in slaConds, now time.Time, cal *worktime.Calendar, warnBefore time.Duration) (*slaClock, []string, error) {
	if c == nil {
		if in.Deleted || !in.Start {
			return nil, nil, nil
		}
		c = &slaClock{Status: slaRunning, Calendar: cal.Name, StartedAt: now, SegmentFrom: tp(now)}
	} else {
		cp := *c
		c = &cp
	}
	var evs []string
	closeSeg := func() error {
		if c.SegmentFrom == nil {
			return nil
		}
		d, err := cal.WorkDurationBetween(*c.SegmentFrom, now)
		if err != nil {
			return err
		}
		c.ElapsedS += int64(d / time.Second)
		c.SegmentFrom = nil
		return nil
	}
	endPause := func() {
		if c.PausedAt != nil {
			c.PausedS += int64(now.Sub(*c.PausedAt) / time.Second)
			c.PausedAt = nil
		}
	}
	if in.Deleted {
		if c.Status != slaCanceled && c.StoppedAt == nil {
			if err := closeSeg(); err != nil {
				return nil, nil, err
			}
			endPause()
			c.DueAt, c.WarnAt = nil, nil
			if c.Status != slaBreached { // 已超时的保留超时记录
				c.Status = slaCanceled
			}
		}
		return c, nil, nil
	}
	c.TargetS = int64(in.Target / time.Second)
	if c.Status == slaCanceled { // 记录恢复：继续计时
		c.Status, c.SegmentFrom = slaRunning, tp(now)
		if c.BreachedAt != nil {
			c.Status = slaBreached
		}
	}
	if in.Stop {
		if c.StoppedAt == nil {
			if err := closeSeg(); err != nil {
				return nil, nil, err
			}
			endPause()
			c.StoppedAt, c.WarnAt = tp(now), nil
			switch {
			case c.Status == slaBreached:
			case c.ElapsedS <= c.TargetS:
				c.Status = slaMet
				evs = append(evs, slaEventMet)
			default:
				c.Status, c.BreachedAt = slaBreached, tp(now)
				evs = append(evs, slaEventBreached)
			}
		}
		return c, evs, nil
	}
	if c.StoppedAt != nil { // 重新打开
		c.StoppedAt, c.SegmentFrom = nil, tp(now)
		c.Status = slaRunning
		if c.BreachedAt != nil {
			c.Status = slaBreached
		}
	}
	if in.Pause {
		if c.SegmentFrom != nil {
			if err := closeSeg(); err != nil {
				return nil, nil, err
			}
			c.PausedAt, c.DueAt, c.WarnAt = tp(now), nil, nil
			if c.Status == slaRunning {
				c.Status = slaPaused
			}
		}
		return c, evs, nil
	}
	if c.SegmentFrom == nil { // 恢复
		endPause()
		c.SegmentFrom = tp(now)
		if c.Status == slaPaused {
			c.Status = slaRunning
		}
	}
	if err := c.schedule(cal, warnBefore, now); err != nil {
		return nil, nil, err
	}
	if c.Status == slaRunning && !c.DueAt.After(now) {
		c.Status, c.BreachedAt = slaBreached, tp(now)
		evs = append(evs, slaEventBreached)
	}
	return c, evs, nil
}

// schedule 按剩余目标时长从当前运行段起点计算截止与预警时刻；预警时刻推后时重新允许预警。
func (c *slaClock) schedule(cal *worktime.Calendar, warnBefore time.Duration, now time.Time) error {
	left := time.Duration(c.TargetS-c.ElapsedS) * time.Second
	due := *c.SegmentFrom
	if left > 0 {
		d, err := cal.AddWorkDuration(*c.SegmentFrom, left)
		if err != nil {
			return err
		}
		due = d
	}
	c.DueAt, c.WarnAt = tp(due), nil
	if warnBefore > 0 {
		w := *c.SegmentFrom
		if left-warnBefore > 0 {
			d, err := cal.AddWorkDuration(*c.SegmentFrom, left-warnBefore)
			if err != nil {
				return err
			}
			w = d
		}
		c.WarnAt = tp(w)
		if c.Warned && w.After(now) {
			c.Warned = false
		}
	}
	return nil
}

// tickClock 是每分钟扫描对一条运行中计时的判定：到期 → breached；到预警时刻 → warning（只一次）。
func tickClock(c *slaClock, now time.Time) []string {
	if c.Status != slaRunning {
		return nil
	}
	if c.DueAt != nil && !c.DueAt.After(now) {
		c.Status, c.BreachedAt, c.Warned = slaBreached, tp(now), true
		return []string{slaEventBreached}
	}
	if !c.Warned && c.WarnAt != nil && !c.WarnAt.After(now) {
		c.Warned = true
		return []string{slaEventWarning}
	}
	return nil
}

// remaining 返回到截止的剩余工作时长（已超出为负）：运行中扣除当前运行段，暂停中不变。
func (c *slaClock) remaining(now time.Time, cal *worktime.Calendar) (time.Duration, error) {
	used := time.Duration(c.ElapsedS) * time.Second
	if c.SegmentFrom != nil {
		d, err := cal.WorkDurationBetween(*c.SegmentFrom, now)
		if err != nil {
			return 0, err
		}
		used += d
	}
	return time.Duration(c.TargetS)*time.Second - used, nil
}

// stateValue 是状态写回字段的取值（running | paused | met | breached）；已取消不写回。
func (c *slaClock) stateValue() string {
	if c.Status == slaCanceled {
		return ""
	}
	return c.Status
}
