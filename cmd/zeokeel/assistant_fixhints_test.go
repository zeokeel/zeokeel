package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/cmd/zeokeel/internal/adapt"
	"github.com/zeokeel/zeokeel/internal/assistant"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// 修正指引注册表与校验器对应（第 14.3.2 节、ADR-034）：每一项都有一份会触发它的最小 DSL，校验器对它报出的错误
// 恰好被该项匹配（错误码与消息）；校验器改动错误码或措辞而注册表未更新时测试失败。

const hintApp = `apiVersion: zeokeel.com/v1
kind: Application
metadata: {name: crm, title: 客户}
spec: {timezone: Asia/Shanghai}
`

const hintObj = `apiVersion: zeokeel.com/v1
kind: Object
metadata: {name: customer, title: 客户}
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 名称}
      dept: {type: string, title: 部门}
`

const hintObj2 = `apiVersion: zeokeel.com/v1
kind: Object
metadata: {name: visit, title: 拜访}
spec:
  titleField: note
  schema:
    type: object
    properties:
      note: {type: string, title: 备注}
`

func hintDocs(docs ...string) string {
	return strings.Join(append([]string{hintApp, hintObj, hintObj2}, docs...), "---\n")
}

var fixHintSamples = map[string]string{
	"duplicate_navigation": hintDocs(`apiVersion: zeokeel.com/v1
kind: Navigation
metadata: {name: main, title: 主菜单}
spec:
  items:
    - {object: customer}
`, `apiVersion: zeokeel.com/v1
kind: Navigation
metadata: {name: more, title: 更多}
spec:
  items:
    - {object: visit}
`),
	"workflow_runtime_expr": hintDocs(`apiVersion: zeokeel.com/v1
kind: Workflow
metadata: {name: remind, title: 提醒}
spec:
  document: {dsl: 1.1.0, namespace: crm, name: remind, version: 1.0.0}
  evaluate: {language: cel}
  schedule: {cron: '0 9 * * *'}
  do:
    - find:
        set: {a: 1}
        export: {as: found}
`),
	"cel_undefined_field": hintDocs(`apiVersion: zeokeel.com/v1
kind: Role
metadata: {name: handler, title: 处理人}
spec:
  permissions:
    - objects: [customer, visit]
      actions: [read]
      rows:
        - filter: 'self.dept in user.departments'
`),
	"cel_field_access": hintDocs(`apiVersion: zeokeel.com/v1
kind: Object
metadata: {name: contract, title: 合同}
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 名称}
      start_date: {type: string, format: date, title: 生效日期}
      end_date:
        type: string
        format: date
        title: 到期日期
        x-zeokeel-validations:
          - {rule: '!has(self.end_date) || self.end_date >= self.start_date', message: 到期日期不能早于生效日期}
`),
	"form_scope_field": hintDocs(`apiVersion: zeokeel.com/v1
kind: Form
metadata: {name: customer_form, title: 客户}
spec:
  object: customer
  uischema:
    type: VerticalLayout
    elements:
      - {type: Control, scope: '#/properties/owner_id'}
`),
	"view_field": hintDocs(`apiVersion: zeokeel.com/v1
kind: View
metadata: {name: customer_list, title: 客户}
spec:
  object: customer
  type: table
  table: {columns: [name, nope]}
`),
	"filter_field": hintDocs(`apiVersion: zeokeel.com/v1
kind: View
metadata: {name: customer_list, title: 客户}
spec:
  object: customer
  type: table
  filter: {field: nope, op: eq, value: x}
`),
	"missing_object": hintDocs(`apiVersion: zeokeel.com/v1
kind: View
metadata: {name: deal_list, title: 商机}
spec: {object: deal, type: table}
`),
	"missing_role": hintDocs(`apiVersion: zeokeel.com/v1
kind: Approval
metadata: {name: big_deal, title: 大单审批}
spec:
  object: customer
  steps:
    - name: s1
      title: 总监
      assignees: [{role: sales_director}]
      mode: single
`),
	"missing_view": hintDocs(`apiVersion: zeokeel.com/v1
kind: Navigation
metadata: {name: main, title: 菜单}
spec:
  items:
    - {view: nope_list}
`),
	"missing_approval": hintDocs(`apiVersion: zeokeel.com/v1
kind: Object
metadata: {name: deal, title: 商机}
spec:
  titleField: status
  schema:
    type: object
    properties:
      status: {type: string, title: 状态, x-zeokeel-type: enum, enum: [draft, done]}
  stateMachine:
    field: status
    initial: draft
    transitions:
      - name: finish
        title: 完成
        from: [draft]
        to: done
        approval: {name: nope}
`),
	"missing_script": hintDocs(`apiVersion: zeokeel.com/v1
kind: Action
metadata: {name: recalc, title: 重算}
spec:
  object: customer
  kind: mutation
  risk: low
  confirm: none
  run: {script: nope}
`),
	"missing_workflow": hintDocs(`apiVersion: zeokeel.com/v1
kind: Action
metadata: {name: recalc, title: 重算}
spec:
  object: customer
  kind: mutation
  risk: low
  confirm: none
  run: {workflow: nope}
`),
	"missing_action": hintDocs(`apiVersion: zeokeel.com/v1
kind: Role
metadata: {name: clerk, title: 文员}
spec:
  permissions:
    - objects: [customer]
      actions: [read]
  appActions: [nope]
`),
	"missing_object_action": hintDocs(`apiVersion: zeokeel.com/v1
kind: View
metadata: {name: customer_list, title: 客户}
spec:
  type: table
  object: customer
  table: {columns: [name]}
  actions: [nope]
`),
	"missing_capability": hintDocs(`apiVersion: zeokeel.com/v1
kind: Workflow
metadata: {name: remind, title: 提醒}
spec:
  document: {dsl: 1.1.0, namespace: crm, name: remind, version: 1.0.0}
  evaluate: {language: cel}
  schedule: {cron: '0 9 * * *'}
  do:
    - find:
        call: zeokeel
        with: {capability: crm.deal.query, args: {}}
`),
	"workflow_then_target": hintDocs(`apiVersion: zeokeel.com/v1
kind: Workflow
metadata: {name: remind, title: 提醒}
spec:
  document: {dsl: 1.1.0, namespace: crm, name: remind, version: 1.0.0}
  evaluate: {language: cel}
  schedule: {cron: '0 9 * * *'}
  do:
    - fetch: {set: {n: 1}}
    - loop:
        for: {each: c, in: '${ [1, 2] }'}
        do:
          - next: {set: {x: 1}, then: fetch}
`),
	"missing_calendar": hintDocs(`apiVersion: zeokeel.com/v1
kind: Object
metadata: {name: ticket, title: 工单}
spec:
  titleField: title
  schema:
    type: object
    properties:
      title: {type: string, title: 标题}
  sla:
    - {name: resolve, calendar: cn_support, stop: "false", target: "duration('4h')"}
`),
	"sla_field_writable": hintDocs(`apiVersion: zeokeel.com/v1
kind: Object
metadata: {name: ticket, title: 工单}
spec:
  titleField: title
  schema:
    type: object
    properties:
      title: {type: string, title: 标题}
      due_at: {type: string, format: date-time, x-zeokeel-type: datetime, title: 截止时间}
  sla:
    - {name: resolve, stop: "false", target: "duration('4h')", fields: {due: due_at}}
`, `apiVersion: zeokeel.com/v1
kind: Role
metadata: {name: agent, title: 坐席}
spec:
  permissions:
    - {objects: [ticket], actions: [read, create, update]}
`),
	"missing_form": hintDocs(`apiVersion: zeokeel.com/v1
kind: PublicForm
metadata: {name: apply, title: 申请}
spec:
  object: customer
  fields: [name]
  form: customer_public
`),
	"application_branding_under_spec": `apiVersion: zeokeel.com/v1
kind: Application
metadata: {name: crm, title: 客户}
spec: {timezone: Asia/Shanghai}
branding: {title: 客户}
`,
	"call_args_missing_row_version": hintDocs(`apiVersion: zeokeel.com/v1
kind: Workflow
metadata: {name: close_customer, title: 关闭客户}
spec:
  document: {dsl: 1.1.0, namespace: crm, name: close_customer, version: 1.0.0}
  evaluate: {language: cel}
  schedule: {cron: '0 9 * * *'}
  do:
    - close:
        call: zeokeel
        with:
          capability: crm.customer.update
          args: {id: '${ input.id }'}
`),
	"form_condition_scope_schema": hintDocs(`apiVersion: zeokeel.com/v1
kind: Form
metadata: {name: contract_form, title: 合同}
spec:
  object: customer
  uischema:
    type: VerticalLayout
    elements:
      - type: Control
        scope: '#/properties/name'
        rule:
          effect: HIDE
          condition:
            scope: '#/properties/name'
`),
	"cel_type_mismatch": hintDocs(`apiVersion: zeokeel.com/v1
kind: Object
metadata: {name: invoice, title: 发票}
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 名称}
      amount: {type: number, title: 金额}
    x-zeokeel-validations:
      - {rule: 'self.amount > "x"', message: 金额校验}
`),
}

// 入站接口调用尚未提交的能力（ADR-089）：同样由 missing_capability 匹配，中间批次视为待定。
func TestFixHintInboundCapabilityMatchesValidator(t *testing.T) {
	checker := adapt.NewExprChecker(expr.NewEngine(expr.EngineOptions{}))
	src := hintDocs(`apiVersion: zeokeel.com/v1
kind: Inbound
metadata: {name: erp, title: ERP}
spec:
  auth: {type: token, secretRef: erp_hook, header: X-Token}
  call: {capability: crm.deal.create, args: "{'name': request.body.title}"}
`)
	r := dsl.ValidateSource([]byte(src), dsl.Options{APIGroup: dsl.ExampleAPIGroup, Features: dsl.FeaturesAll, Expr: checker})
	var h *assistant.FixHint
	for _, x := range assistant.FixHints() {
		if x.Key == "missing_capability" {
			h = x
		}
	}
	require.NotNil(t, h)
	var got []string
	for _, d := range r.Diagnostics.Errors() {
		got = append(got, d.Code+" "+d.Message)
		if _, ok := h.Matches(d.Code, d.Message); ok {
			assert.True(t, h.Pending)
			return
		}
	}
	t.Fatalf("入站接口调用不存在的能力应被 missing_capability 匹配，实际：\n%s", strings.Join(got, "\n"))
}

// hintCalendars 是样例校验用的平台日历：只有 default。
type hintCalendars struct{}

func (hintCalendars) CalendarExists(name string) bool { return name == "default" }

func TestFixHintsMatchValidator(t *testing.T) {
	checker := adapt.NewExprChecker(expr.NewEngine(expr.EngineOptions{}))
	keys := map[string]bool{}
	for _, h := range assistant.FixHints() {
		keys[h.Key] = true
	}
	for k := range fixHintSamples {
		assert.True(t, keys[k], "样例 %s 在注册表中没有对应项", k)
	}
	for _, h := range assistant.FixHints() {
		t.Run(h.Key, func(t *testing.T) {
			src, ok := fixHintSamples[h.Key]
			require.True(t, ok, "注册表项 %s 缺少触发它的样例", h.Key)
			r := dsl.ValidateSource([]byte(src), dsl.Options{APIGroup: dsl.ExampleAPIGroup, Features: dsl.FeaturesAll, Expr: checker, Calendars: hintCalendars{},
				OwnCapabilities: adapt.DraftInputSchemas})
			var got []string
			for _, d := range r.Diagnostics.Errors() {
				got = append(got, d.Code+" "+d.Message)
				if _, ok := h.Matches(d.Code, d.Message); ok {
					return
				}
			}
			t.Fatalf("校验器没有报出与 %s 匹配的错误（错误码 %s、消息 %q），实际：\n%s", h.Key, h.Code, h.Pattern, strings.Join(got, "\n"))
		})
	}
}

// assistant_guide.md 的 "常见错误" 突出评测中出现的易错点，每条注明对应的校验错误码（与注册表一致）。
func TestAssistantGuideCommonErrorsMatchFixHints(t *testing.T) {
	sum := dsl.AssistantSummary(dsl.ExampleAPIGroup)
	i := strings.Index(sum, "### 常见错误")
	require.GreaterOrEqual(t, i, 0)
	sec := sum[i:]
	if j := strings.Index(sec[4:], "\n## "); j >= 0 {
		sec = sec[:j+4]
	}
	lines := strings.Split(sec, "\n")
	for _, h := range assistant.FixHints() {
		if h.Guide == "" {
			continue
		}
		found := false
		for _, l := range lines {
			if strings.Contains(l, h.Guide) && strings.Contains(l, "错误码 `"+h.Code+"`") {
				found = true
			}
		}
		assert.True(t, found, "常见错误中缺少 %s（%q，错误码 %s）", h.Key, h.Guide, h.Code)
	}
	for _, k := range []string{"workflow_runtime_expr", "cel_undefined_field", "cel_field_access", "form_scope_field", "missing_role"} {
		for _, h := range assistant.FixHints() {
			if h.Key == k {
				assert.NotEmpty(t, h.Guide, "%s 必须列在常见错误中", k)
			}
		}
	}
	assert.Contains(t, sec, "每个对象的 Form 与 table 视图", "新建应用的完整性要求")
}
