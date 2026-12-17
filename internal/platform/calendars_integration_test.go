package platform

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/expr/worktime"
	"github.com/zeokeel/zeokeel/internal/store"
)

// ADR-090：平台工作日历的增删改、特殊日期、CSV 导入、缓存失效事件与 LoadCalendars。
func TestCalendarLifecycle(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := newTestEnv(t)
	l := e.listen(t)

	list := e.mustInvoke(t, e.admin, "platform.calendar.list", nil)
	builtins := map[string]map[string]any{}
	for _, it := range list["items"].([]any) {
		m := it.(map[string]any)
		if m["builtin"] == true {
			builtins[m["name"].(string)] = m
		}
	}
	if builtins["default"] == nil || builtins["always"] == nil {
		t.Fatalf("应内置 default 与 always：%v", list)
	}
	if len(builtins["always"]["weekdays"].([]any)) != 7 {
		t.Fatalf("always：%v", builtins["always"])
	}

	name := uniq("support")
	cal := e.mustInvoke(t, e.admin, "platform.calendar.create", map[string]any{
		"name": name, "title": "客服中心", "timezone": "Asia/Shanghai",
		"weekdays": []int{1, 2, 3, 4, 5, 6}, "hours": [][]string{{"08:00", "12:00"}, {"13:00", "20:00"}},
	})
	if cal["name"] != name || cal["builtin"] != false || len(cal["hours"].([]any)) != 2 {
		t.Fatalf("create：%v", cal)
	}
	_, err := e.invoke(t, e.admin, "platform.calendar.create", map[string]any{"name": name, "title": "重复"})
	if ce := asErr(t, err); ce.Code != contract.CodeValidationFailed || ce.FieldErrors[0].Field != "name" {
		t.Fatalf("重复名称：%v", err)
	}
	_, err = e.invoke(t, e.admin, "platform.calendar.create", map[string]any{"name": uniq("bad"), "title": "x", "hours": [][]string{{"18:00", "09:00"}}})
	if ce := asErr(t, err); ce.Code != contract.CodeValidationFailed || ce.FieldErrors[0].Field != "hours" {
		t.Fatalf("非法时段：%v", err)
	}
	_, err = e.invoke(t, e.admin, "platform.calendar.create", map[string]any{"name": uniq("bad"), "title": "x", "timezone": "Mars/Base"})
	if ce := asErr(t, err); ce.Code != contract.CodeValidationFailed || ce.FieldErrors[0].Field != "timezone" {
		t.Fatalf("非法时区：%v", err)
	}

	// 逐日设置与 CSV 导入
	e.mustInvoke(t, e.admin, "platform.calendar.set_days", map[string]any{"name": name, "days": []map[string]any{
		{"date": "2026-10-01", "kind": "holiday", "note": "国庆节"},
		{"date": "2026-10-11", "kind": "workday", "hours": [][]string{{"09:00", "12:00"}}},
	}})
	out := e.mustInvoke(t, e.admin, "platform.calendar.import", map[string]any{"name": name,
		"csv": "日期,类型,时段,说明\n2026-10-02,holiday,,国庆节\n2026-10-03,放假,,\n2027-01-01,holiday,,元旦\n"})
	if out["imported"] != float64(3) {
		t.Fatalf("import：%v", out)
	}
	_, err = e.invoke(t, e.admin, "platform.calendar.import", map[string]any{"name": name, "csv": "2026-10-02,vacation\n"})
	if ce := asErr(t, err); ce.Code != contract.CodeValidationFailed || ce.FieldErrors[0].Field != "csv" {
		t.Fatalf("CSV 错误：%v", err)
	}
	got := e.mustInvoke(t, e.admin, "platform.calendar.get", map[string]any{"name": name, "year": 2026})
	days := got["days"].([]any)
	if len(days) != 4 {
		t.Fatalf("2026 年应有 4 个特殊日期：%v", days)
	}
	if d := days[0].(map[string]any); d["date"] != "2026-10-01" || d["kind"] != "holiday" || d["note"] != "国庆节" {
		t.Fatalf("days[0]：%v", d)
	}
	// replaceYear：先清空该年再导入
	e.mustInvoke(t, e.admin, "platform.calendar.import", map[string]any{"name": name, "replaceYear": 2026, "csv": "2026-05-01,holiday,,劳动节\n"})
	got = e.mustInvoke(t, e.admin, "platform.calendar.get", map[string]any{"name": name})
	if n := len(got["days"].([]any)); n != 2 { // 2026-05-01 与 2027-01-01
		t.Fatalf("replaceYear 后应剩 2 天：%v", got["days"])
	}
	// 删除特殊日期
	e.mustInvoke(t, e.admin, "platform.calendar.set_days", map[string]any{"name": name, "remove": []string{"2027-01-01"}})

	e.mustInvoke(t, e.admin, "platform.calendar.update", map[string]any{"name": name, "title": "客服中心（新）", "weekdays": []int{1, 2, 3, 4, 5}})
	// 内置日历：always 不能修改，default 与 always 不能删除
	_, err = e.invoke(t, e.admin, "platform.calendar.update", map[string]any{"name": "always", "weekdays": []int{1}})
	wantCode(t, err, contract.CodeConflict)
	_, err = e.invoke(t, e.admin, "platform.calendar.delete", map[string]any{"name": "default"})
	wantCode(t, err, contract.CodeConflict)
	_, err = e.invoke(t, e.admin, "platform.calendar.get", map[string]any{"name": "nope"})
	wantCode(t, err, contract.CodeNotFound)

	// 缓存数据：时区为空的内置日历使用服务器时区
	sh, _ := time.LoadLocation("Asia/Shanghai")
	cals, err := e.svc.LoadCalendars(context.Background(), sh)
	if err != nil {
		t.Fatal(err)
	}
	c := cals[name]
	if c == nil || c.Loc.String() != "Asia/Shanghai" || c.Weekdays[time.Saturday] || len(c.Hours) != 2 {
		t.Fatalf("LoadCalendars：%+v", c)
	}
	if d, ok := c.Days["2026-05-01"]; !ok || d.Kind != worktime.Holiday {
		t.Fatalf("特殊日期：%+v", c.Days)
	}
	if cals["default"].Loc != sh || cals["always"].Hours[0].End != 1440 {
		t.Fatalf("内置日历：%+v %+v", cals["default"], cals["always"])
	}

	e.mustInvoke(t, e.admin, "platform.calendar.delete", map[string]any{"name": name})
	if n := e.count(t, `SELECT count(*) FROM platform.calendar WHERE name = $1`, name); n != 0 {
		t.Fatal("应已删除")
	}
	var inv int
	for _, ev := range eventsOf(l.drain(t), store.EventCacheInvalidate) {
		if ev.Cache == CacheCalendar {
			inv++
		}
	}
	if inv < 5 {
		t.Fatalf("每次修改都应发出日历缓存失效事件：%d", inv)
	}
}

// 修改日历（设置、逐日、导入）在同一事务中通知 CalendarChanged（cmd/zeokeel 注入为入队 SLA 批量重算，第 11.12 节第 5 条）；
// 新建与删除不通知（新日历没有计时在用；删除的日历不再用于重算）。
func TestCalendarChangedHook(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	var got []string
	e := newTestEnv(t, func(d *Deps) {
		d.CalendarChanged = func(_ context.Context, _ pgx.Tx, name string) error {
			got = append(got, name)
			return nil
		}
	})
	name := uniq("support")
	e.mustInvoke(t, e.admin, "platform.calendar.create", map[string]any{"name": name, "title": "客服中心"})
	if len(got) != 0 {
		t.Fatalf("新建不应通知：%v", got)
	}
	e.mustInvoke(t, e.admin, "platform.calendar.update", map[string]any{"name": name, "hours": [][]string{{"08:00", "20:00"}}})
	e.mustInvoke(t, e.admin, "platform.calendar.set_days", map[string]any{"name": name, "days": []map[string]any{
		{"date": "2026-10-01", "kind": "holiday", "note": "国庆节"}}})
	if !slices.Equal(got, []string{name, name}) {
		t.Fatalf("修改应通知：%v", got)
	}
	e.mustInvoke(t, e.admin, "platform.calendar.delete", map[string]any{"name": name})
	if len(got) != 2 {
		t.Fatalf("删除不应通知：%v", got)
	}
}
