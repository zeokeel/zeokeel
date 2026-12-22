package dsl

import (
	"fmt"
	"testing"
	"time"
)

func TestStep5ObjectRefs(t *testing.T) {
	cases := []struct {
		src, path, msg string
	}{
		{replace(m1App, "  titleField: name\n  schema:\n    type: object\n    required: [name, customer]", "  titleField: nope\n  schema:\n    type: object\n    required: [name, customer]"), "/spec/titleField", "nope"},
		{replace(m1App, "x-zeokeel-ref: {object: customer, onDelete: restrict}", "x-zeokeel-ref: {object: client}"), "/spec/schema/properties/customer/x-zeokeel-ref/object", "client"},
		{replace(m1App, "fields: [customer, stage]", "fields: [customer, nope]"), "/spec/indexes/0/fields/1", "nope"},
		{replace(m1App, "disabled: [bulk_delete]", "disabled: [query]"), "/spec/capabilities/disabled/0", "不能禁用"},
		{replace(m1App, "disabled: [bulk_delete]", "disabled: [share]"), "/spec/capabilities/disabled", "同时"},
		{replace(m1App, "disabled: [bulk_delete]", "disabled: [fly]"), "/spec/capabilities/disabled/0", "fly"},
		{replace(m1App, "      query: 查询商机", "      fly: 查询商机"), "/spec/mcp/descriptions/fly", "fly"},
	}
	for i, c := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			r := validate(t, c.src, Options{})
			expectDiag(t, r, 5, CodeReference, c.path, c.msg)
		})
	}
	// 系统列可以出现在索引中
	r := validate(t, replace(m1App, "fields: [customer, stage]", "fields: [customer, owner_id]"), Options{Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
}

const smApp = `
  relations:
    lines: {object: line, field: opportunity, title: 明细}
  stateMachine:
    field: stage
    initial: lead
    transitions:
      - name: win
        title: 赢单
        from: [lead]
        to: won
        requiredFields: [close_date]
        approval: {name: big_deal}
        roles: [sales]
      - name: lose
        title: 输单
        from: ["*"]
        to: lost
  search: {fields: [name]}
`

const lineObj = `---
apiVersion: zeokeel.com/v1
kind: Object
metadata: {name: line, title: 明细}
spec:
  titleField: product
  schema:
    type: object
    properties:
      product: {type: string, title: 产品}
      subtotal: {type: string, title: 小计, x-zeokeel-type: money}
      opportunity: {type: string, format: uuid, title: 商机, x-zeokeel-ref: {object: opportunity}}
---
apiVersion: zeokeel.com/v1
kind: Approval
metadata: {name: big_deal, title: 大额}
spec:
  object: opportunity
  steps:
    - {name: d, title: 总监, assignees: [{role: sales}, {field: sales}]}
`

func fullApp() string {
	return replace(m1App, "  indexes:\n", smApp+"  indexes:\n") + lineObj
}

func TestStep5FullValid(t *testing.T) {
	r := validate(t, fullApp(), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
}

func TestStep5StateMachine(t *testing.T) {
	cases := []struct {
		old, new, path, msg string
	}{
		{"    field: stage\n    initial: lead", "    field: name\n    initial: lead", "/spec/stateMachine/field", "enum"},
		{"    initial: lead", "    initial: draft", "/spec/stateMachine/initial", "draft"},
		{"        from: [lead]", "        from: [x]", "/spec/stateMachine/transitions/0/from/0", "x"},
		{"        to: lost", "        to: y", "/spec/stateMachine/transitions/1/to", "y"},
		{"requiredFields: [close_date]", "requiredFields: [nope]", "/spec/stateMachine/transitions/0/requiredFields/0", "nope"},
		{"approval: {name: big_deal}", "approval: {name: none}", "/spec/stateMachine/transitions/0/approval/name", "none"},
		{"roles: [sales]", "roles: [boss]", "/spec/stateMachine/transitions/0/roles/0", "boss"},
		{"lines: {object: line, field: opportunity", "lines: {object: line, field: product", "/spec/relations/lines/field", "opportunity"},
		{"lines: {object: line, field: opportunity", "lines: {object: liner, field: product", "/spec/relations/lines/object", "liner"},
		{"search: {fields: [name]}", "search: {fields: [zz]}", "/spec/search/fields/0", "zz"},
		{"assignees: [{role: sales}, {field: sales}]", "assignees: [{role: boss}, {field: name}]", "/spec/steps/0/assignees/0/role", "boss"},
		{"assignees: [{role: sales}, {field: sales}]", "assignees: [{field: name}]", "/spec/steps/0/assignees/0/field", "user"},
		{"  object: opportunity\n  steps:", "  object: nobody\n  steps:", "/spec/object", "nobody"},
	}
	for i, c := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			r := validate(t, replace(fullApp(), c.old, c.new), Options{Features: FeaturesAll})
			expectDiag(t, r, 5, CodeReference, c.path, c.msg)
		})
	}
}

func TestStep5Rollup(t *testing.T) {
	base := replace(fullApp(), "      won: {type: boolean, title: 已赢单, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E417}",
		"      won: {type: string, title: 合计, readOnly: true, x-zeokeel-type: money, x-zeokeel-rollup: {relation: lines, aggregate: sum, field: subtotal}}")
	r := validate(t, base, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	r = validate(t, replace(base, "relation: lines,", "relation: nope,"), Options{Features: FeaturesAll})
	expectDiag(t, r, 5, CodeReference, wonPath+"/x-zeokeel-rollup/relation", "nope")
	r = validate(t, replace(base, "field: subtotal}", "field: zz}"), Options{Features: FeaturesAll})
	expectDiag(t, r, 5, CodeReference, wonPath+"/x-zeokeel-rollup/field", "zz")
}

func TestStep5Autonumber(t *testing.T) {
	cases := []struct {
		format, reset, msg string
	}{
		{"OPP-{seq:6}", "", ""},
		{"OPP-{yyyy}{mm}-{seq:4}", "monthly", ""},
		{"OPP-{yy}-{seq:12}", "yearly", ""},
		{"OPP-{x}-{seq:3}", "", "{x}"},
		{"OPP", "", "恰好包含一个"},
		{"{seq:1}{seq:2}", "", "恰好包含一个"},
		{"{seq:0}", "", "1–12"},
		{"{seq:13}", "", "1–12"},
		{"{seq:3}", "yearly", "{yyyy}"},
		{"{yyyy}{seq:3}", "monthly", "{mm}"},
	}
	for _, c := range cases {
		err := CheckAutonumberFormat(c.format, c.reset)
		if (err == nil) != (c.msg == "") || (err != nil && !contains2(err.Error(), c.msg)) {
			t.Errorf("%s %s: %v", c.format, c.reset, err)
		}
	}
	src := withField(`{type: string, title: x, readOnly: true, x-zeokeel-type: autonumber, x-zeokeel-autonumber: {format: "A{seq:3}", reset: yearly}}`)
	r := validate(t, src, Options{Features: FeaturesAll})
	expectDiag(t, r, 5, CodeAutonumber, wonPath+"/x-zeokeel-autonumber/format", "{yyyy}")
}

func contains2(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOf(s, sub) >= 0)
}
func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestStep5Role(t *testing.T) {
	cases := []struct {
		old, new, path, msg string
	}{
		{"    - objects: [customer, opportunity]", "    - objects: [customer, nope]", "/spec/permissions/0/objects/1", "nope"},
		{"      actions: [read, create, update]", "      actions: [read, fly]", "/spec/permissions/0/actions/1", "fly"},
	}
	for _, c := range cases {
		r := validate(t, replace(m1App, c.old, c.new), Options{})
		expectDiag(t, r, 5, CodeReference, c.path, c.msg)
	}
	full := fullApp()
	r := validate(t, replace(full, "      actions: [read, create, update]", "      actions: [read, win]\n      fields: {deny: [zz]}"), Options{Features: FeaturesAll})
	expectDiag(t, r, 5, CodeReference, "/spec/permissions/0/fields/deny/0", "zz")
	r = validate(t, replace(full, "        - scope: owner", "        - {scope: field, field: name}"), Options{Features: FeaturesAll})
	expectDiag(t, r, 5, CodeReference, "/spec/permissions/0/rows/0/field", "user")
}

func TestStep5Application(t *testing.T) {
	src := replace(m1App, "    stage: readonly", "    stage: readonly\n    defaultRisk: {delete: low, bulk: critical}\n  webhooks:\n    - {name: erp, url: https://e.example.com/h, events: [com.zeokeel.record.created, com.zeokeel.record.foo, com.acme.record.created], secretRef: k}")
	r := validate(t, src, Options{Features: FeaturesAll})
	expectDiag(t, r, 5, CodeSemantic, "/spec/mcp/defaultRisk/delete", "medium")
	expectDiag(t, r, 5, CodeReference, "/spec/webhooks/0/events/1", "record.foo")
	expectDiag(t, r, 5, CodeReference, "/spec/webhooks/0/events/2", "com.acme")
}

const extraKinds = `---
apiVersion: zeokeel.com/v1
kind: Action
metadata: {name: calc, title: 计算}
spec:
  object: opportunity
  kind: query
  run: {script: pricing}
---
apiVersion: zeokeel.com/v1
kind: Action
metadata: {name: sync_all, title: 同步}
spec:
  kind: mutation
  confirm: approval
  run: {workflow: sync_flow}
---
apiVersion: zeokeel.com/v1
kind: Approval
metadata: {name: capability_sync_all, title: 能力审批}
spec:
  steps: [{name: a, title: 管理员, assignees: [{role: sales}]}]
---
apiVersion: zeokeel.com/v1
kind: Script
metadata: {name: pricing, title: 报价}
spec: {language: javascript, source: "function main(ctx, input) { return {}; }"}
---
apiVersion: zeokeel.com/v1
kind: Workflow
metadata: {name: sync_flow, title: 同步}
spec:
  document: {dsl: '1.1.0', namespace: crm, name: sync-flow, version: '1.0.0'}
  evaluate: {language: cel}
  do:
    - step1:
        set: {a: 1}
---
apiVersion: zeokeel.com/v1
kind: Form
metadata: {name: opp_form, title: 表单}
spec:
  object: opportunity
  uischema:
    type: VerticalLayout
    elements:
      - {type: Control, scope: "#/properties/name"}
      - type: Control
        scope: "#/properties/amount"
        rule: {effect: SHOW, condition: {scope: "#/properties/won", schema: {const: true}}}
---
apiVersion: zeokeel.com/v1
kind: View
metadata: {name: pipeline, title: 看板}
spec:
  object: opportunity
  type: kanban
  kanban: {groupBy: stage, card: [name, amount, owner_id]}
  filter: {and: [{field: stage, op: nin, value: [won]}, {field: customer.level, op: eq, value: A}]}
  sort: [{field: updated_at, dir: desc}]
  actions: [win, calc]
---
apiVersion: zeokeel.com/v1
kind: Navigation
metadata: {name: main, title: 主菜单}
spec:
  items:
    - title: 销售
      children: [{view: pipeline}, {object: customer}]
    - {title: 待办, builtin: my_tasks}
`

func TestStep5OtherKinds(t *testing.T) {
	base := fullApp() + extraKinds
	r := validate(t, base, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	cases := []struct {
		old, new, path, msg string
	}{
		{"run: {script: pricing}", "run: {script: nope}", "/spec/run/script", "nope"},
		{"run: {workflow: sync_flow}", "run: {workflow: nope}", "/spec/run/workflow", "nope"},
		{"        set: {a: 1}", "        wait: {seconds: 1}", "/spec/run/workflow", "wait"},
		{"metadata: {name: capability_sync_all", "metadata: {name: capability_other", "/metadata/name", "capability_"},
		{"scope: \"#/properties/name\"}", "scope: \"#/properties/nope\"}", "/spec/uischema/elements/0/scope", "nope"},
		{"condition: {scope: \"#/properties/won\"", "condition: {scope: \"#/properties/wan\"", "/spec/uischema/elements/1/rule/condition/scope", "wan"},
		{"groupBy: stage", "groupBy: name", "/spec/kanban/groupBy", "enum"},
		{"card: [name, amount, owner_id]", "card: [name, zz]", "/spec/kanban/card/1", "zz"},
		{"{field: customer.level, op: eq", "{field: customer.nope, op: eq", "/spec/filter/and/1/field", "nope"},
		{"sort: [{field: updated_at", "sort: [{field: zz", "/spec/sort/0/field", "zz"},
		{"actions: [win, calc]", "actions: [win, zz]", "/spec/actions/1", "zz"},
		{"  type: kanban\n", "  type: table\n", "/spec/kanban", "table"},
		{"children: [{view: pipeline}", "children: [{view: nope}", "/spec/items/0/children/0/view", "nope"},
		{"{title: 待办, builtin: my_tasks}", "{title: 待办, builtin: my_tasks, object: customer}", "/spec/items/1", "只能"},
	}
	for i, c := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			r := validate(t, replace(base, c.old, c.new), Options{Features: FeaturesAll})
			expectDiag(t, r, 5, CodeReference, c.path, c.msg)
		})
	}
}

func TestStep5Connector(t *testing.T) {
	src := m1App + `---
apiVersion: zeokeel.com/v1
kind: Connector
metadata: {name: erp, title: ERP}
spec:
  baseUrl: ftp://erp
  auth: {type: bearer}
  allowedPaths: ["orders/*"]
`
	r := validate(t, src, Options{Features: FeaturesAll})
	expectDiag(t, r, 5, CodeSemantic, "/spec/baseUrl", "https")
	expectDiag(t, r, 5, CodeSemantic, "/spec/allowedPaths/0", "/")
	expectDiag(t, r, 5, CodeSemantic, "/spec/auth", "secretRef")
	expectDiag(t, r, 5, CodeSemantic, "/spec/baseUrl", "http://")
	// 内网服务常用 http://（ADR-027）：http 与 https 都允许，没有任何诊断。
	r = validate(t, replace(src, "ftp://erp", "http://erp"), Options{Features: FeaturesAll})
	for _, d := range r.Diagnostics {
		if d.Path == "/spec/baseUrl" {
			t.Fatalf("http:// 的 baseUrl 不应有诊断：%s", d.Message)
		}
	}
}

func TestStep5FieldPath(t *testing.T) {
	src := replace(m1App, "    required: [name, customer]", "    required: [name, customer]\n    x-zeokeel-validations: [{rule: \"true\", message: m, fieldPath: nope}]")
	r := validate(t, src, Options{Features: FeaturesAll})
	expectDiag(t, r, 5, CodeReference, "/spec/schema/x-zeokeel-validations/0/fieldPath", "nope")
}

func TestParseDuration(t *testing.T) {
	ok := map[string]time.Duration{"48h": 48 * time.Hour, "3d": 72 * time.Hour, "1d12h": 36 * time.Hour, "90s": 90 * time.Second, "500ms": 500 * time.Millisecond}
	for s, want := range ok {
		if d, err := ParseDuration(s); err != nil || d != want {
			t.Errorf("%s = %v %v", s, d, err)
		}
	}
	for _, s := range []string{"", "-1h", "PT48H", "3x", "d"} {
		if _, err := ParseDuration(s); err == nil {
			t.Errorf("%q 应非法", s)
		}
	}
}

func TestStep5TimezoneAndTimeout(t *testing.T) {
	r := validate(t, replace(m1App, "timezone: Asia/Shanghai", "timezone: Mars/Base"), Options{})
	expectDiag(t, r, 5, CodeSemantic, "/spec/timezone", "IANA")
	r = validate(t, replace(fullApp(), "  object: opportunity\n  steps:", "  object: opportunity\n  timeout: {after: PT48H, action: remind}\n  steps:"), Options{Features: FeaturesAll})
	expectDiag(t, r, 5, CodeSemantic, "/spec/timeout/after", "ISO 8601")
}

type fakeApps map[string]bool

func (f fakeApps) ObjectExists(app, object string) bool { return f[app+"."+object] }

// 跨应用引用（第 5.5.3 节）：校验第 5 步只检查目标应用和对象存在；未注入 Apps 时（离线校验）跳过。
func TestStep5CrossAppRef(t *testing.T) {
	src := replace(m1App, "x-zeokeel-ref: {object: customer, onDelete: restrict}", "x-zeokeel-ref: {object: employee, app: hr}")
	if r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}}); !r.OK() {
		t.Fatalf("离线校验应跳过跨应用检查：\n%s", r.Diagnostics.Error())
	}
	if r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}, Apps: fakeApps{"hr.employee": true}}); !r.OK() {
		t.Fatalf("目标存在时应通过：\n%s", r.Diagnostics.Error())
	}
	r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}, Apps: fakeApps{"hr.dept": true}})
	expectDiag(t, r, 5, CodeReference, "/spec/schema/properties/customer/x-zeokeel-ref", "employee")
}

func TestRefSpecCrossApp(t *testing.T) {
	for _, c := range []struct {
		app  string
		want bool
	}{{"", false}, {"crm", false}, {"hr", true}} {
		if got := (&RefSpec{Object: "x", App: c.app}).CrossApp("crm"); got != c.want {
			t.Errorf("CrossApp(%q) = %v", c.app, got)
		}
	}
}

// 字段列表中的重复项与属于别的对象的流转审批是冲突（ADR-508，由负向用例库发现）。
func TestStep5ListConflicts(t *testing.T) {
	r := validate(t, replace(m1App, "fields: [customer, stage]", "fields: [customer, customer]"), Options{Features: FeaturesAll})
	expectDiag(t, r, 5, CodeReference, "/spec/indexes/0/fields/1", "重复")
	full := fullApp()
	src := replace(replace(full, "{role: sales}, {field: sales}]}", "{role: sales}]}"), "metadata: {name: big_deal, title: 大额}\nspec:\n  object: opportunity",
		"metadata: {name: big_deal, title: 大额}\nspec:\n  object: customer")
	r = validate(t, src, Options{Features: FeaturesAll})
	expectDiag(t, r, 5, CodeReference, "/spec/stateMachine/transitions/0/approval/name", "customer")
}
