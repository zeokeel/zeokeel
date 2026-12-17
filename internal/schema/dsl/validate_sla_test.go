package dsl

import (
	"fmt"
	"testing"
)

// slaApp 在 m1App 的商机上声明两个 SLA（ADR-091）。
func slaApp() string {
	src := replace(m1App, "      stage: {type: string, title: 阶段, enum: [lead, won, lost], x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E419}\n",
		"      stage: {type: string, title: 阶段, enum: [lead, waiting, won, lost], x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E419}\n"+
			"      first_contact_at: {type: string, format: date-time, title: 首次联系}\n"+
			"      contact_due: {type: string, format: date-time, title: 联系截止, readOnly: true}\n"+
			"      close_due: {type: string, format: date-time, title: 成交截止, readOnly: true}\n"+
			"      close_sla: {type: string, title: 成交时限, enum: [running, paused, met, breached], readOnly: true}\n"+
			"      note: {type: string, title: 备注}\n")
	return replace(src, "  capabilities:\n    disabled: [bulk_delete]\n", `  capabilities:
    disabled: [bulk_delete]
  sla:
    - name: contact
      title: 首次联系
      calendar: support
      stop: "has(self.first_contact_at)"
      target: "duration('4h')"
      fields: {due: contact_due}
      onBreach: {notify: {toRole: sales}}
    - name: close
      title: 成交时限
      pause: "self.stage == 'waiting'"
      stop: "self.stage in ['won', 'lost']"
      target: "self.quantity > 10 ? duration('16h') : duration('40h')"
      warnBefore: 1h
      fields: {due: close_due, state: close_sla}
      onWarn: {notify: {toField: sales}}
      onBreach: {notify: {toField: sales, toRole: sales}}
`)
}

type fakeCalendars map[string]bool

func (f fakeCalendars) CalendarExists(name string) bool { return f[name] }

func TestSLAValid(t *testing.T) {
	var calls []ExprRequest
	r := validate(t, slaApp(), Options{Features: FeaturesAll, Expr: fakeExpr{calls: &calls}, Calendars: fakeCalendars{"support": true}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	o := r.App.Object("opportunity")
	if len(o.Spec.SLA) != 2 || o.Spec.SLA[1].Fields.State != "close_sla" {
		t.Fatalf("SLA = %+v", o.Spec.SLA)
	}
	kinds := map[string]string{}
	for _, c := range calls {
		if c.Kind == ExprSLA {
			kinds[c.Expr] = c.Result
		}
	}
	if kinds["duration('4h')"] != "duration" || kinds["has(self.first_contact_at)"] != "bool" || kinds["self.stage == 'waiting'"] != "bool" {
		t.Fatalf("SLA 表达式的检查请求：%v", kinds)
	}
}

func TestSLAErrors(t *testing.T) {
	cases := []struct {
		old, new string
		step     int
		path     string
		msg      string
	}{
		{"    - name: close\n", "    - name: contact\n", 5, "/spec/sla/1/name", "重复"},
		{"    - name: close\n", "    - name: Close\n", 5, "/spec/sla/1/name", "名称"},
		{"fields: {due: contact_due}", "fields: {due: nope}", 5, "/spec/sla/0/fields/due", "nope"},
		{"fields: {due: contact_due}", "fields: {due: note}", 5, "/spec/sla/0/fields/due", "datetime"},
		{"fields: {due: contact_due}", "fields: {due: close_due}", 5, "/spec/sla/1/fields/due", "close_due"},
		{"close_sla: {type: string, title: 成交时限, enum: [running, paused, met, breached], readOnly: true}",
			"close_sla: {type: string, title: 成交时限, enum: [running, met], readOnly: true}", 5, "/spec/sla/1/fields/state", "breached"},
		{"contact_due: {type: string, format: date-time, title: 联系截止, readOnly: true}",
			"contact_due: {type: string, format: date-time, title: 联系截止}", 5, "/spec/sla/0/fields/due", "只读"},
		{"contact_due: {type: string, format: date-time, title: 联系截止, readOnly: true}",
			"contact_due: {type: string, format: date-time, title: 联系截止, readOnly: true, x-zeokeel-formula: 'now'}", 5, "/spec/sla/0/fields/due", "计算"},
		{"warnBefore: 1h", "warnBefore: soon", 5, "/spec/sla/1/warnBefore", "时长"},
		{"onWarn: {notify: {toField: sales}}", "onWarn: {notify: {toField: note}}", 5, "/spec/sla/1/onWarn/notify/toField", "用户"},
		{"onBreach: {notify: {toRole: sales}}", "onBreach: {notify: {toRole: boss}}", 5, "/spec/sla/0/onBreach/notify/toRole", "boss"},
		{"calendar: support", "calendar: nope", 5, "/spec/sla/0/calendar", "nope"},
		{"calendar: support", "calendar: Bad-Name", 5, "/spec/sla/0/calendar", "日历名"},
		{"stop: \"has(self.first_contact_at)\"", "stop: \"ERR\"", 6, "/spec/sla/0/stop", "ERR"},
		{"target: \"duration('4h')\"", "target: \"ERR\"", 6, "/spec/sla/0/target", "ERR"},
		{"pause: \"self.stage == 'waiting'\"", "pause: \"ERR\"", 6, "/spec/sla/1/pause", "ERR"},
	}
	for i, c := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			r := validate(t, replace(slaApp(), c.old, c.new), Options{Features: FeaturesAll, Expr: fakeExpr{}, Calendars: fakeCalendars{"support": true}})
			code := CodeReference
			switch {
			case c.step == 6:
				code = CodeExpr
			case c.msg == "重复":
				code = CodeDuplicate
			case c.msg == "名称" || c.msg == "日历名":
				code = CodeName
			case c.msg == "只读" || c.msg == "计算" || c.msg == "时长" || c.msg == "datetime" || c.msg == "breached" || c.msg == "close_due" || c.msg == "用户":
				code = CodeSemantic
			}
			expectDiag(t, r, c.step, code, c.path, c.msg)
		})
	}
}

// 写回字段不是 readOnly 时，所有能写该对象的角色都必须把它列为只读或拒绝。
func TestSLAFieldWritableByRole(t *testing.T) {
	src := replace(slaApp(), "contact_due: {type: string, format: date-time, title: 联系截止, readOnly: true}",
		"contact_due: {type: string, format: date-time, title: 联系截止}")
	src = replace(src, "    - objects: [customer, opportunity]\n", "    - objects: [customer]\n      actions: [read, create, update]\n    - objects: [opportunity]\n      fields: {readOnly: [contact_due]}\n")
	r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}, Calendars: fakeCalendars{"support": true}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
}

// 未注入日历查询（离线校验）时不检查日历是否存在；Application.spec.calendar 同样检查。
func TestSLACalendarLookup(t *testing.T) {
	r := validate(t, slaApp(), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	src := replace(slaApp(), "  timezone: Asia/Shanghai\n", "  timezone: Asia/Shanghai\n  calendar: nope\n")
	r = validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}, Calendars: fakeCalendars{"support": true}})
	expectDiag(t, r, 5, CodeReference, "/spec/calendar", "nope")
}
