// Package worktime 是工作日历的纯函数运算（ADR-090）：工作日判断、工作日加减、按营业时间累计时长。
// 不访问数据库；日历数据由调用方（platform 缓存）提供。expr 的 CEL 工作日函数、workflow 的 SLA 计时共用本包。
package worktime

import (
	"errors"
	"fmt"
	"sort"
	"time"
)

// DateLayout 是特殊日期键的格式。
const DateLayout = "2006-01-02"

// maxDays 是单次运算可查找的最大天数（±10 年）。
const maxDays = 10*366 + 1

// ErrRange 表示超出计算范围（±10 年），或日历在该范围内没有工作时间。
var ErrRange = errors.New("超出工作日历的计算范围（±10 年内没有足够的工作时间）")

// Span 是一天内的一个工作时段，单位为自零点起的分钟，End 最大 1440（24:00）。
type Span struct{ Start, End int }

// DayKind 是特殊日期的类别。
type DayKind string

const (
	Holiday DayKind = "holiday" // 放假
	Workday DayKind = "workday" // 调休上班
)

// Day 是一个特殊日期；Hours 为空时调休上班日使用日历的默认时段。
type Day struct {
	Kind  DayKind
	Hours []Span
}

// Weekdays 按 time.Weekday 下标标记工作日。
type Weekdays [7]bool

// WeekdaysFromISO 由 ISO 星期（1 = 周一 … 7 = 周日）构造。
func WeekdaysFromISO(days []int) Weekdays {
	var w Weekdays
	for _, d := range days {
		if d >= 1 && d <= 7 {
			w[d%7] = true
		}
	}
	return w
}

// ISO 返回升序的 ISO 星期列表。
func (w Weekdays) ISO() []int {
	var out []int
	for d := 1; d <= 7; d++ {
		if w[d%7] {
			out = append(out, d)
		}
	}
	return out
}

// Calendar 是一个工作日历。Days 的键为日历时区中的日期（DateLayout）。
type Calendar struct {
	Name     string
	Loc      *time.Location
	Weekdays Weekdays
	Hours    []Span
	Days     map[string]Day
}

// Default 返回内置 default 日历：周一到周五 09:00–18:00。
func Default(loc *time.Location) *Calendar {
	return &Calendar{Name: "default", Loc: orUTC(loc), Weekdays: WeekdaysFromISO([]int{1, 2, 3, 4, 5}), Hours: []Span{{9 * 60, 18 * 60}}}
}

// Always 返回内置 always 日历：7×24。
func Always(loc *time.Location) *Calendar {
	return &Calendar{Name: "always", Loc: orUTC(loc), Weekdays: WeekdaysFromISO([]int{1, 2, 3, 4, 5, 6, 7}), Hours: []Span{{0, 1440}}}
}

func orUTC(loc *time.Location) *time.Location {
	if loc == nil {
		return time.UTC
	}
	return loc
}

// civil 是不带时区的日期（以 UTC 零点表示，便于逐日步进）。
type civil time.Time

func (c *Calendar) dateOf(t time.Time) civil {
	y, m, d := t.In(orUTC(c.Loc)).Date()
	return civil(time.Date(y, m, d, 0, 0, 0, 0, time.UTC))
}

func (d civil) add(n int) civil { return civil(time.Time(d).AddDate(0, 0, n)) }
func (d civil) key() string     { return time.Time(d).Format(DateLayout) }
func (d civil) before(o civil) bool {
	return time.Time(d).Before(time.Time(o))
}

// at 返回日期 d 在日历时区中第 min 分钟的时刻（1440 为次日零点）。
func (c *Calendar) at(d civil, min int) time.Time {
	y, m, dd := time.Time(d).Date()
	return time.Date(y, m, dd, min/60, min%60, 0, 0, orUTC(c.Loc))
}

func (c *Calendar) isWorkdate(d civil) bool {
	if sp, ok := c.Days[d.key()]; ok {
		return sp.Kind == Workday
	}
	return c.Weekdays[time.Time(d).Weekday()]
}

// spans 返回日期 d 的工作时段（非工作日为空）。
func (c *Calendar) spans(d civil) []Span {
	if sp, ok := c.Days[d.key()]; ok {
		if sp.Kind != Workday {
			return nil
		}
		if len(sp.Hours) > 0 {
			return sp.Hours
		}
		return c.Hours
	}
	if c.Weekdays[time.Time(d).Weekday()] {
		return c.Hours
	}
	return nil
}

// IsWorkday 报告 t 在日历时区中的日期是否为工作日。
func (c *Calendar) IsWorkday(t time.Time) bool { return c.isWorkdate(c.dateOf(t)) }

func checkRange(a, b time.Time) error {
	if b.Before(a) {
		a, b = b, a
	}
	if b.After(a.AddDate(10, 0, 0)) {
		return ErrRange
	}
	return nil
}

// WorkdaysBetween 返回日期区间 [a, b) 中的工作日数（按日历时区取日期）；b 早于 a 时为负数。
func (c *Calendar) WorkdaysBetween(a, b time.Time) (int, error) {
	if err := checkRange(a, b); err != nil {
		return 0, err
	}
	sign := 1
	da, db := c.dateOf(a), c.dateOf(b)
	if db.before(da) {
		da, db, sign = db, da, -1
	}
	n := 0
	for d := da; d.before(db); d = d.add(1) {
		if c.isWorkdate(d) {
			n++
		}
	}
	return sign * n, nil
}

// AddWorkdays 返回 t 之后（n < 0 时之前）第 |n| 个工作日的同一当地钟点；n = 0 返回 t。
func (c *Calendar) AddWorkdays(t time.Time, n int) (time.Time, error) {
	if n == 0 {
		return t, nil
	}
	step := 1
	if n < 0 {
		step, n = -1, -n
	}
	lt := t.In(orUTC(c.Loc))
	d := c.dateOf(t)
	for i := 1; i <= maxDays; i++ {
		d = d.add(step)
		if c.isWorkdate(d) {
			n--
			if n == 0 {
				y, m, dd := time.Time(d).Date()
				return time.Date(y, m, dd, lt.Hour(), lt.Minute(), lt.Second(), lt.Nanosecond(), orUTC(c.Loc)), nil
			}
		}
	}
	return time.Time{}, ErrRange
}

// AddWorkDuration 从 t 起按工作时段累计 d，返回到达的时刻；d < 0 时向前回溯。
// t 不在工作时间时从下一个（回溯时为上一个）工作时段开始；恰好用完时停在时段边界。
func (c *Calendar) AddWorkDuration(t time.Time, d time.Duration) (time.Time, error) {
	if d == 0 {
		return t, nil
	}
	if d > 0 {
		day := c.dateOf(t)
		for i := 0; i <= maxDays; i++ {
			for _, s := range c.spans(day) {
				from, to := c.at(day, s.Start), c.at(day, s.End)
				if !to.After(t) {
					continue
				}
				if from.Before(t) {
					from = t
				}
				if avail := to.Sub(from); avail >= d {
					return from.Add(d), nil
				} else {
					d -= avail
				}
			}
			day = day.add(1)
		}
		return time.Time{}, ErrRange
	}
	d = -d
	day := c.dateOf(t)
	for i := 0; i <= maxDays; i++ {
		sp := c.spans(day)
		for j := len(sp) - 1; j >= 0; j-- {
			from, to := c.at(day, sp[j].Start), c.at(day, sp[j].End)
			if !from.Before(t) {
				continue
			}
			if to.After(t) {
				to = t
			}
			if avail := to.Sub(from); avail >= d {
				return to.Add(-d), nil
			} else {
				d -= avail
			}
		}
		day = day.add(-1)
	}
	return time.Time{}, ErrRange
}

// WorkDurationBetween 返回 [a, b) 与工作时段重叠的总时长；b 早于 a 时为负数。
func (c *Calendar) WorkDurationBetween(a, b time.Time) (time.Duration, error) {
	if err := checkRange(a, b); err != nil {
		return 0, err
	}
	sign := time.Duration(1)
	if b.Before(a) {
		a, b, sign = b, a, -1
	}
	var sum time.Duration
	last := c.dateOf(b)
	for day := c.dateOf(a); !last.before(day); day = day.add(1) {
		for _, s := range c.spans(day) {
			from, to := c.at(day, s.Start), c.at(day, s.End)
			if from.Before(a) {
				from = a
			}
			if to.After(b) {
				to = b
			}
			if to.After(from) {
				sum += to.Sub(from)
			}
		}
	}
	return sign * sum, nil
}

// ParseClock 解析 "HH:MM"（00:00–24:00）为分钟数。
func ParseClock(s string) (int, error) {
	if len(s) != 5 || s[2] != ':' {
		return 0, fmt.Errorf("时刻 %q 格式应为 HH:MM", s)
	}
	h, m := 0, 0
	for i, c := range []byte(s) {
		if i == 2 {
			continue
		}
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("时刻 %q 格式应为 HH:MM", s)
		}
	}
	h = int(s[0]-'0')*10 + int(s[1]-'0')
	m = int(s[3]-'0')*10 + int(s[4]-'0')
	if m > 59 || h > 24 || (h == 24 && m != 0) {
		return 0, fmt.Errorf("时刻 %q 超出 00:00–24:00", s)
	}
	return h*60 + m, nil
}

// ParseSpans 解析 [["09:00","12:00"], …]：每段开始早于结束，按时间先后排列且互不重叠。
func ParseSpans(in [][]string) ([]Span, error) {
	var out []Span
	for i, p := range in {
		if len(p) != 2 {
			return nil, fmt.Errorf("第 %d 个时段应为 [开始, 结束]", i+1)
		}
		a, err := ParseClock(p[0])
		if err != nil {
			return nil, err
		}
		b, err := ParseClock(p[1])
		if err != nil {
			return nil, err
		}
		if a >= b {
			return nil, fmt.Errorf("时段 %s–%s 的开始须早于结束", p[0], p[1])
		}
		if len(out) > 0 && a < out[len(out)-1].End {
			return nil, fmt.Errorf("时段 %s–%s 与前一时段重叠或未按时间顺序排列", p[0], p[1])
		}
		out = append(out, Span{a, b})
	}
	return out, nil
}

// FormatSpans 是 ParseSpans 的逆运算。
func FormatSpans(sp []Span) [][]string {
	out := make([][]string, 0, len(sp))
	for _, s := range sp {
		out = append(out, []string{clock(s.Start), clock(s.End)})
	}
	return out
}

func clock(m int) string { return fmt.Sprintf("%02d:%02d", m/60, m%60) }

// SortedDays 返回按日期排序的特殊日期键（便于输出）。
func (c *Calendar) SortedDays() []string {
	keys := make([]string, 0, len(c.Days))
	for k := range c.Days {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
