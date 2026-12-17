package platform

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adhocore/gronx"
)

// 定时任务时间规则（第 21.13.1 节，ADR-252）：员工不写 cron，选择 "每天 / 每个工作日 / 每周几 / 每月几号 / 每隔一段时间"，
// 服务端换算为 5 段 cron（gronx），"每个工作日" 另按平台工作日历 default 判定（放假不跑、调休上班要跑）。
// 本文件只含纯函数，不访问数据库。

// RoutineSchedule 是定时任务的业务化时间规则（agent_routine.schedule）。
type RoutineSchedule struct {
	Kind         string `json:"kind"`
	Time         string `json:"time,omitempty"`
	Weekdays     []int  `json:"weekdays,omitempty"`
	MonthDay     int    `json:"monthDay,omitempty"`
	EveryMinutes int    `json:"everyMinutes,omitempty"`
}

// routineCron 是换算结果：5 段 cron 与是否只在工作日运行。
type routineCron struct {
	Cron         string
	WorkdaysOnly bool
}

const (
	RoutineKindDaily    = "daily"
	RoutineKindWorkdays = "workdays"
	RoutineKindWeekly   = "weekly"
	RoutineKindMonthly  = "monthly"
	RoutineKindInterval = "interval"
)

var routineWeekdayNames = []string{"", "周一", "周二", "周三", "周四", "周五", "周六", "周日"}

func routineScheduleErr(field, msg string) error {
	return validation("schedule."+field, reasonInvalid, msg)
}

// parseRoutineTime 解析 "H:MM" / "HH:MM"。
func parseRoutineTime(s string) (int, int, bool) {
	hs, ms, ok := strings.Cut(strings.TrimSpace(s), ":")
	if !ok || len(ms) != 2 || hs == "" || len(hs) > 2 {
		return 0, 0, false
	}
	h, err1 := strconv.Atoi(hs)
	m, err2 := strconv.Atoi(ms)
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, false
	}
	return h, m, true
}

// compileRoutineSchedule 校验并规整时间规则，返回规整后的规则与 cron。minInterval 为最短间隔（分钟）。
func compileRoutineSchedule(in RoutineSchedule, minInterval int) (RoutineSchedule, routineCron, error) {
	out := RoutineSchedule{Kind: strings.TrimSpace(in.Kind)}
	var h, m int
	needTime := out.Kind != RoutineKindInterval
	if needTime {
		var ok bool
		h, m, ok = parseRoutineTime(in.Time)
		if !ok {
			return out, routineCron{}, routineScheduleErr("time", "请选择运行时间（格式 HH:MM）")
		}
		out.Time = fmt.Sprintf("%02d:%02d", h, m)
	}
	switch out.Kind {
	case RoutineKindDaily:
		return out, routineCron{Cron: fmt.Sprintf("%d %d * * *", m, h)}, nil
	case RoutineKindWorkdays:
		// 每天检查，按工作日历过滤（调休上班的周六也要运行）
		return out, routineCron{Cron: fmt.Sprintf("%d %d * * *", m, h), WorkdaysOnly: true}, nil
	case RoutineKindWeekly:
		days := []int{}
		for _, d := range in.Weekdays {
			if d < 1 || d > 7 {
				return out, routineCron{}, routineScheduleErr("weekdays", "星期只能是 1（周一）到 7（周日）")
			}
			if !slices.Contains(days, d) {
				days = append(days, d)
			}
		}
		if len(days) == 0 {
			return out, routineCron{}, routineScheduleErr("weekdays", "请至少选择一天")
		}
		slices.Sort(days)
		out.Weekdays = days
		cronDays := make([]int, 0, len(days))
		for _, d := range days {
			cronDays = append(cronDays, d%7) // cron 中 0 = 周日
		}
		slices.Sort(cronDays)
		parts := make([]string, len(cronDays))
		for i, d := range cronDays {
			parts[i] = strconv.Itoa(d)
		}
		return out, routineCron{Cron: fmt.Sprintf("%d %d * * %s", m, h, strings.Join(parts, ","))}, nil
	case RoutineKindMonthly:
		if in.MonthDay < 1 || in.MonthDay > 31 {
			return out, routineCron{}, routineScheduleErr("monthDay", "每月几号只能是 1 到 31")
		}
		out.MonthDay = in.MonthDay
		return out, routineCron{Cron: fmt.Sprintf("%d %d %d * *", m, h, in.MonthDay)}, nil
	case RoutineKindInterval:
		n := in.EveryMinutes
		if minInterval < 1 {
			minInterval = 1
		}
		if n < minInterval {
			return out, routineCron{}, routineScheduleErr("everyMinutes", fmt.Sprintf("运行间隔不能少于 %d 分钟", minInterval))
		}
		out.EveryMinutes = n
		switch {
		case n == 1:
			return out, routineCron{Cron: "* * * * *"}, nil
		case n < 60 && 60%n == 0:
			return out, routineCron{Cron: fmt.Sprintf("*/%d * * * *", n)}, nil
		case n == 60:
			return out, routineCron{Cron: "0 * * * *"}, nil
		case n%60 == 0 && 1440%n == 0:
			return out, routineCron{Cron: fmt.Sprintf("0 */%d * * *", n/60)}, nil
		}
		return out, routineCron{}, routineScheduleErr("everyMinutes", "间隔只能是能整除 1 小时的分钟数（如 15、20、30），或能整除 24 小时的小时数（如 1、2、3、4、6、8、12 小时）")
	}
	return out, routineCron{}, routineScheduleErr("kind", "频率只能是每天、每个工作日、每周、每月或每隔一段时间")
}

// describeRoutineSchedule 返回规则的中文描述（界面与确认卡使用）。
func describeRoutineSchedule(s RoutineSchedule) string {
	switch s.Kind {
	case RoutineKindDaily:
		return "每天 " + s.Time
	case RoutineKindWorkdays:
		return "每个工作日 " + s.Time
	case RoutineKindWeekly:
		names := make([]string, 0, len(s.Weekdays))
		for _, d := range s.Weekdays {
			if d >= 1 && d <= 7 {
				names = append(names, routineWeekdayNames[d])
			}
		}
		return "每" + strings.Join(names, "、") + " " + s.Time
	case RoutineKindMonthly:
		return fmt.Sprintf("每月 %d 日 %s", s.MonthDay, s.Time)
	case RoutineKindInterval:
		switch {
		case s.EveryMinutes == 60:
			return "每小时"
		case s.EveryMinutes > 60 && s.EveryMinutes%60 == 0:
			return fmt.Sprintf("每 %d 小时", s.EveryMinutes/60)
		case s.EveryMinutes == 1:
			return "每分钟"
		}
		return fmt.Sprintf("每 %d 分钟", s.EveryMinutes)
	}
	return "自定义"
}

// routineNextRuns 返回 after 之后（不含）的 n 个计划时间；workdaysOnly 时按 isWorkday 过滤（nil 视为每天都是工作日）。
// 计算以 loc 中的时间为参考（第 11.6 节：gronx 使用参考时间的时区）。
func routineNextRuns(rc routineCron, loc *time.Location, after time.Time, n int, isWorkday func(time.Time) bool) []time.Time {
	if loc == nil {
		loc = time.UTC
	}
	out := make([]time.Time, 0, n)
	ref := after.In(loc)
	for guard := 0; len(out) < n && guard < 400; guard++ {
		next, err := gronx.NextTickAfter(rc.Cron, ref, false)
		if err != nil {
			return out
		}
		ref = next
		if rc.WorkdaysOnly && isWorkday != nil && !isWorkday(next) {
			continue
		}
		out = append(out, next)
	}
	return out
}

// routineLatestSlot 返回 ≤ now 的最晚计划时间（停机错过的只补最近一次）；workdaysOnly 时跳过非工作日。
func routineLatestSlot(rc routineCron, loc *time.Location, now time.Time, isWorkday func(time.Time) bool) (time.Time, bool) {
	if loc == nil {
		loc = time.UTC
	}
	ref := now.In(loc)
	incl := true
	for guard := 0; guard < 400; guard++ {
		prev, err := gronx.PrevTickBefore(rc.Cron, ref, incl)
		if err != nil {
			return time.Time{}, false
		}
		if !rc.WorkdaysOnly || isWorkday == nil || isWorkday(prev) {
			return prev, true
		}
		ref, incl = prev, false
	}
	return time.Time{}, false
}
