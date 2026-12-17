package expr

import (
	"context"
	"errors"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/expr/worktime"
)

// fakeCalendars：default 为周一到周五 09:00–18:00；cn 另有 2026-10-01～07 国庆。
type fakeCalendars map[string]*worktime.Calendar

func (f fakeCalendars) Calendar(_ context.Context, name string) (*worktime.Calendar, error) {
	if c, ok := f[name]; ok {
		return c, nil
	}
	return nil, errors.New("工作日历 " + name + " 不存在")
}

func testCalendars() fakeCalendars {
	cn := worktime.Default(shanghai)
	cn.Name = "cn"
	cn.Days = map[string]worktime.Day{}
	for d := 1; d <= 7; d++ {
		cn.Days[time.Date(2026, 10, d, 0, 0, 0, 0, time.UTC).Format(worktime.DateLayout)] = worktime.Day{Kind: worktime.Holiday}
	}
	return fakeCalendars{"default": worktime.Default(shanghai), "cn": cn, "always": worktime.Always(shanghai)}
}

func calEval(t *testing.T, eng *Engine, src string, a Activation) (any, error) {
	t.Helper()
	leave := &Record{Name: "leave", Fields: append(SystemFields(),
		Field{Name: "start_date", Type: "date"}, Field{Name: "end_date", Type: "date"}, Field{Name: "at", Type: "datetime"})}
	env, err := eng.Env(FormulaDecls(leave), shanghai)
	if err != nil {
		t.Fatal(err)
	}
	p, err := env.Compile(src, AnyResult)
	if err != nil {
		t.Fatalf("%q：%v", src, err)
	}
	self, err := leave.Value(map[string]any{"start_date": "2026-09-30", "end_date": "2026-10-09", "at": "2026-12-18T09:00:00Z"}, shanghai)
	if err != nil {
		t.Fatal(err)
	}
	a.Self = self
	if a.Now.IsZero() {
		a.Now = evalNow
	}
	return p.Eval(context.Background(), a)
}

func TestCalendarFunctions(t *testing.T) {
	eng := NewEngine(EngineOptions{Calendars: testCalendars()})
	cases := map[string]any{
		// 9-30（周三）到 10-09（周五）含首尾：default 日历 8 个工作日，cn 日历跳过国庆为 3 个
		"workdaysBetween(self.start_date, addDays(self.end_date, 1))":                int64(8),
		"workdaysBetween(self.start_date, addDays(self.end_date, 1), 'cn')":          int64(3),
		"isWorkday(self.start_date)":                                                 true,
		"isWorkday(timestamp('2026-10-01T02:00:00Z'), 'cn')":                         false,
		"isWorkday(timestamp('2026-10-01T02:00:00Z'))":                               true,
		"addWorkdays(self.start_date, 1, 'cn') == timestamp('2026-10-07T16:00:00Z')": true, // 上海 10-08 00:00
		// 上海 2026-12-18（周五）17:00 + 2 工作小时 = 下周一 10:00
		"addWorkHours(self.at, duration('2h')) == timestamp('2026-12-21T02:00:00Z')": true,
		"workHoursBetween(self.at, timestamp('2026-12-21T02:00:00Z'))":               2 * time.Hour,
		"workHoursBetween(self.at, timestamp('2026-12-21T02:00:00Z'), 'always')":     65 * time.Hour,
	}
	for src, want := range cases {
		got, err := calEval(t, eng, src, Activation{})
		if err != nil {
			t.Errorf("%s：%v", src, err)
			continue
		}
		if got != want {
			t.Errorf("%s = %v，期望 %v", src, got, want)
		}
	}
}

// 省略日历名时取 Activation.Calendar（应用默认日历），再省略为 default。
func TestCalendarDefaultFromActivation(t *testing.T) {
	eng := NewEngine(EngineOptions{Calendars: testCalendars()})
	got, err := calEval(t, eng, "workdaysBetween(self.start_date, addDays(self.end_date, 1))", Activation{Calendar: "cn"})
	if err != nil || got != int64(3) {
		t.Errorf("应用默认日历：%v %v", got, err)
	}
}

func TestCalendarErrors(t *testing.T) {
	eng := NewEngine(EngineOptions{Calendars: testCalendars()})
	if _, err := calEval(t, eng, "isWorkday(now, 'nope')", Activation{}); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("日历不存在应出错：%v", err)
	}
	if _, err := calEval(t, eng, "addWorkdays(now, 100000)", Activation{}); err == nil {
		t.Error("超出 ±10 年应出错")
	}
	// 未注入日历：求值出错，编译成功
	bare := NewEngine(EngineOptions{})
	if _, err := calEval(t, bare, "isWorkday(now)", Activation{}); err == nil || !strings.Contains(err.Error(), "工作日历") {
		t.Errorf("未提供日历应出错：%v", err)
	}
	// SetCalendars 之后可用
	bare.SetCalendars(testCalendars())
	if _, err := calEval(t, bare, "isWorkday(now)", Activation{}); err != nil {
		t.Errorf("SetCalendars 后应可求值：%v", err)
	}
}

func TestCalendarTypeErrors(t *testing.T) {
	env := mustEnv(t, FormulaDecls(dealRecord()))
	for _, src := range []string{
		"isWorkday('2026-01-01')",
		"addWorkdays(now, 1.5)",
		"addWorkHours(now, 2)",
		"workdaysBetween(now)",
		"workHoursBetween(now, now, 1)",
	} {
		if _, err := env.Compile(src, AnyResult); err == nil {
			t.Errorf("%q 应编译失败", src)
		}
	}
	if _, err := env.Compile("workHoursBetween(now, addWorkHours(now, duration('1h')))", DurationResult); err != nil {
		t.Errorf("duration 结果类型：%v", err)
	}
	if _, err := env.Compile("1", DurationResult); err == nil {
		t.Error("int 不应满足 duration 结果类型")
	}
	if r, err := CELResult("duration"); err != nil || r.name != "duration" {
		t.Errorf("CELResult(duration)：%v %v", r, err)
	}
}

// Go 与前端 cel 包的 serverOnly 函数列表一致。
func TestServerOnlyFunctionsMatchWeb(t *testing.T) {
	src, err := os.ReadFile("../../web/packages/cel/src/serveronly.ts")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`SERVER_ONLY_FUNCTIONS[^=]*=\s*\[([^\]]*)\]`).FindSubmatch(src)
	if m == nil {
		t.Fatal("serveronly.ts 中没有 SERVER_ONLY_FUNCTIONS")
	}
	var web []string
	for _, s := range regexp.MustCompile(`'([A-Za-z]+)'`).FindAllSubmatch(m[1], -1) {
		web = append(web, string(s[1]))
	}
	goList := append([]string(nil), ServerOnlyFunctions...)
	sort.Strings(web)
	sort.Strings(goList)
	if strings.Join(web, ",") != strings.Join(goList, ",") {
		t.Errorf("前端 %v 与后端 %v 不一致", web, goList)
	}
}

func TestUsesServerOnlyFunction(t *testing.T) {
	for src, want := range map[string]bool{
		"workdaysBetween(self.a, self.b) > 3": true,
		"self.isWorkday":                      false, // 字段名
		"'isWorkday(now)' == self.x":          false, // 字符串
		"addDays(now, 1) > now":               false,
		"x || addWorkHours (now, d)":          true,
	} {
		if got := UsesServerOnlyFunction(src); got != want {
			t.Errorf("UsesServerOnlyFunction(%q) = %v", src, got)
		}
	}
}

// 上下文中的应用默认日历（data 写入管道设置）：Activation.Calendar 为空时使用。
func TestCalendarDefaultFromContext(t *testing.T) {
	eng := NewEngine(EngineOptions{Calendars: testCalendars()})
	env, err := eng.Env(Decls{}, shanghai)
	if err != nil {
		t.Fatal(err)
	}
	p, err := env.Compile("isWorkday(timestamp('2026-10-01T02:00:00Z'))", BoolResult)
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithDefaultCalendar(context.Background(), "cn")
	if ok, err := p.EvalBool(ctx, Activation{Now: evalNow}); err != nil || ok {
		t.Fatalf("上下文日历 cn：%v %v", ok, err)
	}
	if ok, err := p.EvalBool(ctx, Activation{Now: evalNow, Calendar: "default"}); err != nil || !ok {
		t.Fatalf("Activation 优先：%v %v", ok, err)
	}
	if CalendarFromContext(WithDefaultCalendar(context.Background(), "")) != "" {
		t.Fatal("空名不设置")
	}
}
