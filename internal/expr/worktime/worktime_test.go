package worktime

import (
	"errors"
	"testing"
	"time"
)

var sh = mustLoc("Asia/Shanghai")
var ny = mustLoc("America/New_York")

func mustLoc(n string) *time.Location {
	l, err := time.LoadLocation(n)
	if err != nil {
		panic(err)
	}
	return l
}

// office：周一到周五 09:00–12:00、13:00–18:00；2026-10-01～10-07 国庆放假，10-10（周六）调休上班，
// 10-11（周日）调休上班但只上午。
func office() *Calendar {
	c := &Calendar{Name: "office", Loc: sh, Weekdays: WeekdaysFromISO([]int{1, 2, 3, 4, 5}),
		Hours: []Span{{9 * 60, 12 * 60}, {13 * 60, 18 * 60}}, Days: map[string]Day{}}
	for d := 1; d <= 7; d++ {
		c.Days[time.Date(2026, 10, d, 0, 0, 0, 0, time.UTC).Format(DateLayout)] = Day{Kind: Holiday}
	}
	c.Days["2026-10-10"] = Day{Kind: Workday}
	c.Days["2026-10-11"] = Day{Kind: Workday, Hours: []Span{{9 * 60, 12 * 60}}}
	return c
}

func at(loc *time.Location, s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
	if err != nil {
		panic(err)
	}
	return t
}

func TestIsWorkday(t *testing.T) {
	c := office()
	cases := []struct {
		t    string
		want bool
	}{
		{"2026-12-14 10:00", true},  // 周一
		{"2026-12-18 23:59", true},  // 周五深夜仍是工作日
		{"2026-12-19 10:00", false}, // 周六
		{"2026-12-20 10:00", false}, // 周日
		{"2026-10-01 10:00", false}, // 国庆
		{"2026-10-07 10:00", false}, // 国庆最后一天（周三）
		{"2026-10-08 10:00", true},  // 节后周四
		{"2026-10-10 10:00", true},  // 调休周六
		{"2026-10-11 10:00", true},  // 调休周日
	}
	for _, tc := range cases {
		if got := c.IsWorkday(at(sh, tc.t)); got != tc.want {
			t.Errorf("IsWorkday(%s) = %v，期望 %v", tc.t, got, tc.want)
		}
	}
	// 按日历时区换算日期：UTC 周日 17:00 = 上海周一 01:00。
	if !c.IsWorkday(time.Date(2026, 12, 13, 17, 0, 0, 0, time.UTC)) {
		t.Error("应按日历时区判断日期")
	}
}

func TestWorkdaysBetween(t *testing.T) {
	c := office()
	cases := []struct {
		a, b string
		want int
	}{
		{"2026-12-14 00:00", "2026-12-14 00:00", 0},
		{"2026-12-14 00:00", "2026-12-15 00:00", 1},
		{"2026-12-14 00:00", "2026-12-21 00:00", 5},  // 一周
		{"2026-12-14 15:00", "2026-12-21 08:00", 5},  // 只看日期
		{"2026-12-19 00:00", "2026-12-21 00:00", 0},  // 周末
		{"2026-12-21 00:00", "2026-12-14 00:00", -5}, // 反向
		{"2026-09-28 00:00", "2026-10-13 00:00", 6},  // 9-28/29/30、10-8/9/10/11/12 = 3+5 = 8？见下
		{"2026-10-01 00:00", "2026-10-08 00:00", 0},  // 整个国庆
		{"2026-10-08 00:00", "2026-10-12 00:00", 4},  // 8、9、10(调休)、11(调休)
		{"2026-12-28 00:00", "2027-01-04 00:00", 5},  // 跨年
	}
	cases[6].want = 8
	for _, tc := range cases {
		got, err := c.WorkdaysBetween(at(sh, tc.a), at(sh, tc.b))
		if err != nil || got != tc.want {
			t.Errorf("WorkdaysBetween(%s, %s) = %d, %v，期望 %d", tc.a, tc.b, got, err, tc.want)
		}
	}
}

func TestAddWorkdays(t *testing.T) {
	c := office()
	cases := []struct {
		t    string
		n    int
		want string
	}{
		{"2026-12-14 10:30", 0, "2026-12-14 10:30"},
		{"2026-12-14 10:30", 1, "2026-12-15 10:30"},
		{"2026-12-18 10:30", 1, "2026-12-21 10:30"}, // 周五 + 1 = 周一
		{"2026-12-19 10:30", 1, "2026-12-21 10:30"}, // 周六 + 1 = 周一
		{"2026-12-14 10:30", 5, "2026-12-21 10:30"},
		{"2026-12-21 10:30", -5, "2026-12-14 10:30"},
		{"2026-12-21 10:30", -1, "2026-12-18 10:30"},
		{"2026-09-30 09:00", 1, "2026-10-08 09:00"}, // 跳过国庆
		{"2026-10-09 09:00", 1, "2026-10-10 09:00"}, // 调休周六
		{"2026-10-12 09:00", -1, "2026-10-11 09:00"},
		{"2026-12-31 18:00", 1, "2027-01-01 18:00"}, // 跨年（2027-01-01 周五，未导入节假日即工作日）
	}
	for _, tc := range cases {
		got, err := c.AddWorkdays(at(sh, tc.t), tc.n)
		if err != nil || !got.Equal(at(sh, tc.want)) {
			t.Errorf("AddWorkdays(%s, %d) = %v, %v，期望 %s", tc.t, tc.n, got, err, tc.want)
		}
	}
}

func TestAddWorkDuration(t *testing.T) {
	c := office()
	cases := []struct {
		t    string
		d    time.Duration
		want string
	}{
		{"2026-12-14 09:00", 0, "2026-12-14 09:00"},
		{"2026-12-14 09:00", time.Hour, "2026-12-14 10:00"},
		{"2026-12-14 11:30", time.Hour, "2026-12-14 13:30"},        // 跨午休
		{"2026-12-14 12:30", 30 * time.Minute, "2026-12-14 13:30"}, // 起点在午休
		{"2026-12-14 07:00", time.Hour, "2026-12-14 10:00"},        // 起点在上班前
		{"2026-12-14 09:00", 8 * time.Hour, "2026-12-14 18:00"},    // 恰好到下班
		{"2026-12-14 17:00", 2 * time.Hour, "2026-12-15 10:00"},    // 跨夜
		{"2026-12-14 20:00", time.Hour, "2026-12-15 10:00"},        // 起点在下班后
		{"2026-12-18 17:00", 2 * time.Hour, "2026-12-21 10:00"},    // 跨周末
		{"2026-12-19 10:00", time.Hour, "2026-12-21 10:00"},        // 起点在周末
		{"2026-12-14 09:00", 40 * time.Hour, "2026-12-18 18:00"},   // 一整周
		{"2026-09-30 17:00", 2 * time.Hour, "2026-10-08 10:00"},    // 跨国庆
		{"2026-10-09 17:30", time.Hour, "2026-10-10 09:30"},        // 调休周六
		{"2026-10-11 11:00", 2 * time.Hour, "2026-10-12 10:00"},    // 调休日只上午
		{"2026-12-14 10:00", -time.Hour, "2026-12-14 09:00"},
		{"2026-12-14 13:30", -time.Hour, "2026-12-14 11:30"}, // 反向跨午休
		{"2026-12-15 10:00", -2 * time.Hour, "2026-12-14 17:00"},
		{"2026-12-21 09:00", -time.Hour, "2026-12-18 17:00"},  // 反向跨周末
		{"2026-12-14 09:00", -time.Hour, "2026-12-11 17:00"},  // 恰在上班时刻反向
		{"2026-12-14 09:00", time.Second, "2026-12-14 09:00"}, // 秒级
	}
	cases[len(cases)-1].want = "" // 单独断言
	for _, tc := range cases[:len(cases)-1] {
		got, err := c.AddWorkDuration(at(sh, tc.t), tc.d)
		if err != nil || !got.Equal(at(sh, tc.want)) {
			t.Errorf("AddWorkDuration(%s, %v) = %v, %v，期望 %s", tc.t, tc.d, got, err, tc.want)
		}
	}
	got, _ := c.AddWorkDuration(at(sh, "2026-12-14 09:00"), time.Second)
	if !got.Equal(at(sh, "2026-12-14 09:00").Add(time.Second)) {
		t.Errorf("秒级：%v", got)
	}
}

func TestWorkDurationBetween(t *testing.T) {
	c := office()
	cases := []struct {
		a, b string
		want time.Duration
	}{
		{"2026-12-14 09:00", "2026-12-14 09:00", 0},
		{"2026-12-14 09:00", "2026-12-14 18:00", 8 * time.Hour},
		{"2026-12-14 11:00", "2026-12-14 14:00", 2 * time.Hour},
		{"2026-12-14 12:10", "2026-12-14 12:50", 0},
		{"2026-12-14 00:00", "2026-12-15 00:00", 8 * time.Hour},
		{"2026-12-18 17:00", "2026-12-21 10:00", 2 * time.Hour},
		{"2026-12-14 00:00", "2026-12-21 00:00", 40 * time.Hour},
		{"2026-09-30 17:00", "2026-10-08 10:00", 2 * time.Hour},
		{"2026-10-10 00:00", "2026-10-12 00:00", 11 * time.Hour},
		{"2026-12-14 18:00", "2026-12-14 09:00", -8 * time.Hour},
		{"2026-12-19 00:00", "2026-12-21 00:00", 0},
	}
	for _, tc := range cases {
		got, err := c.WorkDurationBetween(at(sh, tc.a), at(sh, tc.b))
		if err != nil || got != tc.want {
			t.Errorf("WorkDurationBetween(%s, %s) = %v, %v，期望 %v", tc.a, tc.b, got, err, tc.want)
		}
	}
}

// 加上的工作时长与回算的工作时长应一致（性质测试）。
func TestAddThenBetweenRoundTrip(t *testing.T) {
	c := office()
	starts := []string{"2026-12-14 07:00", "2026-12-14 11:59", "2026-12-18 17:45", "2026-09-30 12:30", "2026-10-09 18:00"}
	for _, s := range starts {
		for _, d := range []time.Duration{time.Minute, 90 * time.Minute, 8 * time.Hour, 17 * time.Hour, 100 * time.Hour} {
			a := at(sh, s)
			b, err := c.AddWorkDuration(a, d)
			if err != nil {
				t.Fatal(err)
			}
			got, _ := c.WorkDurationBetween(a, b)
			if got != d {
				t.Errorf("%s + %v → %v，回算 %v", s, d, b, got)
			}
		}
	}
}

func TestAlways(t *testing.T) {
	c := Always(sh)
	a := at(sh, "2026-12-19 22:00")
	got, err := c.AddWorkDuration(a, 4*time.Hour)
	if err != nil || !got.Equal(a.Add(4*time.Hour)) {
		t.Errorf("7×24 应等于自然时长：%v %v", got, err)
	}
	d, _ := c.WorkDurationBetween(a, a.Add(50*time.Hour))
	if d != 50*time.Hour {
		t.Errorf("7×24 时长 %v", d)
	}
	if n, _ := c.WorkdaysBetween(a, a.AddDate(0, 0, 7)); n != 7 {
		t.Errorf("7×24 工作日 %d", n)
	}
	if !c.IsWorkday(at(sh, "2026-12-20 03:00")) {
		t.Error("7×24 周日也是工作日")
	}
}

func TestDefaultCalendar(t *testing.T) {
	c := Default(sh)
	if c.Name != "default" || c.IsWorkday(at(sh, "2026-12-19 10:00")) || !c.IsWorkday(at(sh, "2026-12-18 10:00")) {
		t.Errorf("default 日历应为周一到周五：%+v", c)
	}
	d, _ := c.WorkDurationBetween(at(sh, "2026-12-14 00:00"), at(sh, "2026-12-15 00:00"))
	if d != 9*time.Hour {
		t.Errorf("default 日历每天 09:00–18:00：%v", d)
	}
}

// DST：纽约 2026-03-08 02:00 拨快一小时；2026-11-01 02:00 回拨。7×24 日历按真实经过时间计算。
func TestDST(t *testing.T) {
	c := Always(ny)
	a := time.Date(2026, 3, 8, 0, 0, 0, 0, ny)
	b := time.Date(2026, 3, 9, 0, 0, 0, 0, ny)
	if d, _ := c.WorkDurationBetween(a, b); d != 23*time.Hour {
		t.Errorf("春季拨快当天应为 23 小时：%v", d)
	}
	a = time.Date(2026, 11, 1, 0, 0, 0, 0, ny)
	b = time.Date(2026, 11, 2, 0, 0, 0, 0, ny)
	if d, _ := c.WorkDurationBetween(a, b); d != 25*time.Hour {
		t.Errorf("秋季回拨当天应为 25 小时：%v", d)
	}
	// 营业时间日历：DST 当天的 09:00–18:00 仍是 9 小时（本地钟点）。
	o := &Calendar{Name: "ny", Loc: ny, Weekdays: WeekdaysFromISO([]int{1, 2, 3, 4, 5, 6, 7}), Hours: []Span{{9 * 60, 18 * 60}}}
	if d, _ := o.WorkDurationBetween(time.Date(2026, 3, 8, 0, 0, 0, 0, ny), time.Date(2026, 3, 9, 0, 0, 0, 0, ny)); d != 9*time.Hour {
		t.Errorf("DST 当天营业时间：%v", d)
	}
	got, _ := o.AddWorkDuration(time.Date(2026, 3, 7, 17, 0, 0, 0, ny), 2*time.Hour)
	if !got.Equal(time.Date(2026, 3, 8, 10, 0, 0, 0, ny)) {
		t.Errorf("跨 DST 的截止时间：%v", got)
	}
	n, _ := o.AddWorkdays(time.Date(2026, 3, 7, 10, 0, 0, 0, ny), 1)
	if !n.Equal(time.Date(2026, 3, 8, 10, 0, 0, 0, ny)) {
		t.Errorf("跨 DST 的工作日：%v", n)
	}
}

func TestRangeLimit(t *testing.T) {
	c := office()
	a := at(sh, "2026-12-14 09:00")
	if _, err := c.WorkdaysBetween(a, a.AddDate(11, 0, 0)); !errors.Is(err, ErrRange) {
		t.Errorf("超过 10 年应报错：%v", err)
	}
	if _, err := c.WorkDurationBetween(a.AddDate(-11, 0, 0), a); !errors.Is(err, ErrRange) {
		t.Errorf("反向超过 10 年应报错：%v", err)
	}
	if _, err := c.AddWorkdays(a, 3000); !errors.Is(err, ErrRange) {
		t.Errorf("3000 个工作日（约 12 年）应报错：%v", err)
	}
	if _, err := c.AddWorkdays(a, -3000); !errors.Is(err, ErrRange) {
		t.Errorf("-3000 个工作日应报错：%v", err)
	}
	if _, err := c.AddWorkDuration(a, 30000*time.Hour); !errors.Is(err, ErrRange) {
		t.Errorf("30000 工作小时应报错：%v", err)
	}
	// 10 年内可算
	if _, err := c.AddWorkdays(a, 2000); err != nil {
		t.Errorf("2000 个工作日应可算：%v", err)
	}
	// 没有任何工作时间的日历
	empty := &Calendar{Name: "x", Loc: sh, Weekdays: WeekdaysFromISO(nil)}
	if _, err := empty.AddWorkDuration(a, time.Hour); !errors.Is(err, ErrRange) {
		t.Errorf("没有工作时间的日历应报错：%v", err)
	}
	if _, err := empty.AddWorkdays(a, 1); !errors.Is(err, ErrRange) {
		t.Errorf("没有工作日的日历应报错：%v", err)
	}
}

func TestParseSpans(t *testing.T) {
	ok := []struct {
		in   [][]string
		want []Span
	}{
		{[][]string{{"09:00", "18:00"}}, []Span{{540, 1080}}},
		{[][]string{{"09:00", "12:00"}, {"13:00", "18:00"}}, []Span{{540, 720}, {780, 1080}}},
		{[][]string{{"00:00", "24:00"}}, []Span{{0, 1440}}},
		{nil, nil},
	}
	for _, tc := range ok {
		got, err := ParseSpans(tc.in)
		if err != nil || len(got) != len(tc.want) {
			t.Errorf("ParseSpans(%v) = %v, %v", tc.in, got, err)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("ParseSpans(%v) = %v", tc.in, got)
			}
		}
	}
	bad := [][][]string{
		{{"18:00", "09:00"}},                     // 倒序
		{{"09:00", "09:00"}},                     // 空段
		{{"09:00", "12:00"}, {"11:00", "13:00"}}, // 重叠
		{{"13:00", "18:00"}, {"09:00", "12:00"}}, // 未排序
		{{"9:00", "18:00"}},                      // 格式
		{{"09:00", "24:30"}},                     // 超出
		{{"09:00"}},                              // 缺结束
		{{"25:00", "26:00"}},
	}
	for _, in := range bad {
		if _, err := ParseSpans(in); err == nil {
			t.Errorf("ParseSpans(%v) 应报错", in)
		}
	}
	if s := FormatSpans([]Span{{540, 720}, {780, 1440}}); len(s) != 2 || s[1][1] != "24:00" || s[0][0] != "09:00" {
		t.Errorf("FormatSpans = %v", s)
	}
}

func TestWeekdaysFromISO(t *testing.T) {
	w := WeekdaysFromISO([]int{1, 7})
	if !w[time.Monday] || !w[time.Sunday] || w[time.Tuesday] {
		t.Errorf("%v", w)
	}
	if got := w.ISO(); len(got) != 2 || got[0] != 1 || got[1] != 7 {
		t.Errorf("ISO() = %v", got)
	}
}
