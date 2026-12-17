package platform

import (
	"testing"
	"time"
)

// 定时任务时间规则（第 21.13.1 节，ADR-252）：业务化规则 → 5 段 cron、中文描述、下次运行时间。
func TestRoutineScheduleCompile(t *testing.T) {
	cases := []struct {
		name     string
		in       RoutineSchedule
		cron     string
		workdays bool
		desc     string
	}{
		{"每天", RoutineSchedule{Kind: "daily", Time: "09:00"}, "0 9 * * *", false, "每天 09:00"},
		{"工作日", RoutineSchedule{Kind: "workdays", Time: "9:05"}, "5 9 * * *", true, "每个工作日 09:05"},
		{"每周多天", RoutineSchedule{Kind: "weekly", Time: "18:30", Weekdays: []int{3, 1, 7, 1}}, "30 18 * * 0,1,3", false, "每周一、周三、周日 18:30"},
		{"每月", RoutineSchedule{Kind: "monthly", Time: "08:00", MonthDay: 1}, "0 8 1 * *", false, "每月 1 日 08:00"},
		{"每 30 分钟", RoutineSchedule{Kind: "interval", EveryMinutes: 30}, "*/30 * * * *", false, "每 30 分钟"},
		{"每 2 小时", RoutineSchedule{Kind: "interval", EveryMinutes: 120}, "0 */2 * * *", false, "每 2 小时"},
		{"每小时", RoutineSchedule{Kind: "interval", EveryMinutes: 60}, "0 * * * *", false, "每小时"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			norm, rc, err := compileRoutineSchedule(c.in, 15)
			if err != nil {
				t.Fatal(err)
			}
			if rc.Cron != c.cron || rc.WorkdaysOnly != c.workdays {
				t.Fatalf("cron = %q workdays=%v，want %q %v", rc.Cron, rc.WorkdaysOnly, c.cron, c.workdays)
			}
			if got := describeRoutineSchedule(norm); got != c.desc {
				t.Fatalf("描述 = %q，want %q", got, c.desc)
			}
		})
	}
}

func TestRoutineScheduleInvalid(t *testing.T) {
	bad := []RoutineSchedule{
		{Kind: "hourly"},
		{Kind: "daily"},
		{Kind: "daily", Time: "25:00"},
		{Kind: "daily", Time: "09:60"},
		{Kind: "weekly", Time: "09:00"},
		{Kind: "weekly", Time: "09:00", Weekdays: []int{0}},
		{Kind: "monthly", Time: "09:00", MonthDay: 32},
		{Kind: "interval", EveryMinutes: 10},  // 小于最短间隔 15
		{Kind: "interval", EveryMinutes: 45},  // 不是 60 的约数
		{Kind: "interval", EveryMinutes: 300}, // 5 小时不是 1440 的约数
	}
	for _, b := range bad {
		if _, _, err := compileRoutineSchedule(b, 15); err == nil {
			t.Errorf("%+v 应校验失败", b)
		}
	}
	// 最短间隔可配置：设为 1 时允许每分钟
	if _, rc, err := compileRoutineSchedule(RoutineSchedule{Kind: "interval", EveryMinutes: 1}, 1); err != nil || rc.Cron != "* * * * *" {
		t.Fatalf("每分钟：%v %q", err, rc.Cron)
	}
}

func TestRoutineNextRuns(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	// 2026-12-18 是周五
	after := time.Date(2026, 12, 18, 10, 0, 0, 0, loc)
	_, rc, err := compileRoutineSchedule(RoutineSchedule{Kind: "workdays", Time: "09:00"}, 15)
	if err != nil {
		t.Fatal(err)
	}
	weekday := func(d time.Time) bool { return d.Weekday() != time.Saturday && d.Weekday() != time.Sunday }
	got := routineNextRuns(rc, loc, after, 3, weekday)
	want := []time.Time{
		time.Date(2026, 12, 21, 9, 0, 0, 0, loc),
		time.Date(2026, 12, 22, 9, 0, 0, 0, loc),
		time.Date(2026, 12, 23, 9, 0, 0, 0, loc),
	}
	if len(got) != 3 {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if !got[i].Equal(want[i]) {
			t.Fatalf("第 %d 次 = %v，want %v", i, got[i], want[i])
		}
	}
	// 调休：周六上班（日历说是工作日）也要运行
	saturdayWork := func(d time.Time) bool { return weekday(d) || d.Day() == 19 }
	got = routineNextRuns(rc, loc, after, 1, saturdayWork)
	if !got[0].Equal(time.Date(2026, 12, 19, 9, 0, 0, 0, loc)) {
		t.Fatalf("调休日 = %v", got[0])
	}
	// 时区：每天 09:00 上海 = 01:00 UTC
	_, daily, _ := compileRoutineSchedule(RoutineSchedule{Kind: "daily", Time: "09:00"}, 15)
	got = routineNextRuns(daily, loc, time.Date(2026, 12, 18, 0, 30, 0, 0, time.UTC), 1, nil)
	if !got[0].Equal(time.Date(2026, 12, 18, 1, 0, 0, 0, time.UTC)) {
		t.Fatalf("时区换算 = %v", got[0].UTC())
	}
}

// 停机错过的只补最近一次：计划时间取 ≤ now 的最晚一个。
func TestRoutineLatestSlot(t *testing.T) {
	loc := time.UTC
	_, rc, _ := compileRoutineSchedule(RoutineSchedule{Kind: "interval", EveryMinutes: 15}, 15)
	now := time.Date(2026, 12, 18, 10, 37, 0, 0, loc)
	slot, ok := routineLatestSlot(rc, loc, now, nil)
	if !ok || !slot.Equal(time.Date(2026, 12, 18, 10, 30, 0, 0, loc)) {
		t.Fatalf("slot = %v %v", slot, ok)
	}
}
