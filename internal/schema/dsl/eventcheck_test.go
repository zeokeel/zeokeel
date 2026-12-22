package dsl

import (
	"strings"
	"testing"
)

// fullWfApp 是 fullApp（含状态机、审批）加一个流程；body 同 wfApp。
func fullWfApp(body string) string {
	return fullApp() + strings.TrimPrefix(wfApp(body), m1App)
}

// 事件过滤写死的 type / subject / data 必须能被某个事件匹配：否则流程永远不会触发或唤醒（逻辑错误，ADR-509）。
func TestEventFilterSemantics(t *testing.T) {
	on := "  schedule:\n    on:\n      one:\n        with: %s\n  do:\n    - a: {set: {a: 1}}\n"
	cases := []struct{ with, path, msg string }{
		{`{type: com.zeokeel.record.create, subject: crm/opportunity}`, "/spec/schedule/on/one/with/type", "record.created"},
		{`{type: com.zeokeel.record.created, subject: crm/deal}`, "/spec/schedule/on/one/with/subject", "deal"},
		{`{type: com.zeokeel.record.created, subject: hr/opportunity}`, "/spec/schedule/on/one/with/subject", "crm"},
		{`{type: com.zeokeel.record.created, subject: opportunity}`, "/spec/schedule/on/one/with/subject", "crm/<对象名>"},
		{`{type: com.zeokeel.record.transitioned, subject: crm/opportunity, data: {transition: close}}`, "/spec/schedule/on/one/with/data/transition", "win"},
		{`{type: com.zeokeel.record.transitioned, subject: crm/opportunity, data: {to: closed}}`, "/spec/schedule/on/one/with/data/to", "closed"},
		{`{type: com.zeokeel.record.transitioned, subject: crm/customer, data: {transition: win}}`, "/spec/schedule/on/one/with/data/transition", "状态机"},
		{`{type: com.zeokeel.record.updated, subject: crm/opportunity, data: {record: {phase: won}}}`, "/spec/schedule/on/one/with/data/record/phase", "phase"},
		{`{type: com.zeokeel.record.updated, subject: crm/opportunity, data: {record: {stage: closed}}}`, "/spec/schedule/on/one/with/data/record/stage", "closed"},
		{`{type: com.zeokeel.record.updated, subject: crm/opportunity, data: {record: {quantity: many}}}`, "/spec/schedule/on/one/with/data/record/quantity", "整数"},
		{`{type: com.zeokeel.record.created, subject: crm/opportunity, data: {transition: win}}`, "/spec/schedule/on/one/with/data/transition", "record.created"},
		{`{type: com.zeokeel.approval.completed, subject: crm/huge, data: {result: approved}}`, "/spec/schedule/on/one/with/subject", "huge"},
		{`{type: com.zeokeel.approval.completed, subject: crm/big_deal, data: {result: ok}}`, "/spec/schedule/on/one/with/data/result", "approved"},
		{`{type: com.zeokeel.schedule.fired, subject: crm/nope}`, "/spec/schedule/on/one/with/subject", "nope"},
		{`{type: com.acme.custom.thing}`, "/spec/schedule/on/one/with/type", "emit"},
	}
	for _, c := range cases {
		r := validate(t, fullWfApp(fmtBody(on, c.with)), Options{Features: FeaturesAll, Expr: fakeExpr{}})
		expectDiag(t, r, 5, CodeReference, c.path, c.msg)
	}
	oks := []string{
		`{type: com.zeokeel.record.transitioned, subject: crm/opportunity, data: {transition: win, from: lead, to: won, record: {stage: won, quantity: 3}}}`,
		`{type: com.zeokeel.record.updated, subject: crm/opportunity, data: {record: {id: x, owner_id: y}}}`,
		`{type: com.zeokeel.approval.completed, subject: crm/big_deal, data: {result: rejected}}`,
		`{type: com.zeokeel.schedule.fired, subject: crm/flow}`,
		`{subject: crm/opportunity}`,
		`{type: com.zeokeel.sla.breached, subject: crm/opportunity}`,
	}
	for _, w := range oks {
		if r := validate(t, fullWfApp(fmtBody(on, w)), Options{Features: FeaturesAll, Expr: fakeExpr{}}); !r.OK() {
			t.Fatalf("%s 应通过：%s", w, r.Diagnostics.Error())
		}
	}
	// 本应用流程 emit 的自定义事件可以订阅。
	emit := "  do:\n    - e: {emit: {event: {with: {type: com.acme.custom.thing, source: x}}}}\n    - w:\n        listen:\n          to:\n            one: {with: {type: com.acme.custom.thing}}\n"
	if r := validate(t, fullWfApp(emit), Options{Features: FeaturesAll, Expr: fakeExpr{}}); !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
}

// 视图过滤 eq / in 的字面量必须能是字段的值（ADR-509）。
func TestViewFilterValues(t *testing.T) {
	base := fullApp() + extraKinds
	cases := []struct{ old, new, path string }{
		{"{field: stage, op: nin, value: [won]}", "{field: stage, op: nin, value: [closed]}", "/spec/filter/and/0/value/0"},
		{"{field: customer.level, op: eq, value: A}", "{field: customer.level, op: eq, value: C}", "/spec/filter/and/1/value"},
		{"{field: stage, op: nin, value: [won]}", "{field: quantity, op: eq, value: lots}", "/spec/filter/and/0/value"},
		{"{field: stage, op: nin, value: [won]}", "{field: stage, op: in, value: won}", "/spec/filter/and/0/value"},
	}
	for _, c := range cases {
		r := validate(t, replace(base, c.old, c.new), Options{Features: FeaturesAll, Expr: fakeExpr{}})
		expectDiag(t, r, 5, CodeReference, c.path, "")
	}
	for _, ok := range []string{"{field: owner_id, op: eq, value: $me}", "{field: won, op: eq, value: true}", "{field: quantity, op: in, value: [1, 2]}"} {
		r := validate(t, replace(base, "{field: stage, op: nin, value: [won]}", ok), Options{Features: FeaturesAll, Expr: fakeExpr{}})
		if !r.OK() {
			t.Fatalf("%s 应通过：%s", ok, r.Diagnostics.Error())
		}
	}
}

// 事件触发流程中的 event.<属性>、event.data.<键>、event.data.record.<字段> 按订阅的事件类型与对象核对（ADR-509）。
func TestWorkflowEventPaths(t *testing.T) {
	flow := "  schedule:\n    on:\n      one:\n        with: {type: com.zeokeel.record.transitioned, subject: crm/opportunity}\n  do:\n    - a: {set: {x: '%s'}}\n"
	cases := []struct{ expr, msg string }{
		{"${ event.data.record.amout }", "amout"},
		{"${ event.data.recrd.amount }", "recrd"},
		{"${ event.subjct }", "subjct"},
	}
	for _, c := range cases {
		r := validate(t, fullWfApp(fmtBody(flow, c.expr)), Options{Features: FeaturesAll, Expr: fakeExpr{}})
		expectDiag(t, r, 6, CodeExpr, "/spec/do/0/a/set/x", c.msg)
	}
	for _, ok := range []string{"${ event.data.record.amount }", "${ event.data.transition }", "${ event.data.record.id }", "${ event.subject }", "${ event.data.input.reason }"} {
		if r := validate(t, fullWfApp(fmtBody(flow, ok)), Options{Features: FeaturesAll, Expr: fakeExpr{}}); !r.OK() {
			t.Fatalf("%s 应通过：%s", ok, r.Diagnostics.Error())
		}
	}
	// 订阅多种类型或不同对象时只检查共同的部分；自定义事件的 data 不检查。
	multi := "  schedule:\n    on:\n      any:\n        - with: {type: com.zeokeel.record.created, subject: crm/opportunity}\n        - with: {type: com.zeokeel.record.created, subject: crm/customer}\n  do:\n    - a: {set: {x: '${ event.data.record.level }'}}\n"
	if r := validate(t, fullWfApp(multi), Options{Features: FeaturesAll, Expr: fakeExpr{}}); !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
}
