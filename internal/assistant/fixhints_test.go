package assistant

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const hintWorkflowYAML = `apiVersion: zeokeel.com/v1
kind: Workflow
metadata:
  name: warranty_reminder
spec:
  do:
    - findValid:
        call: zeokeel
        with: {capability: crm.asset.query, args: {limit: 10}}
        export:
          as: valid
`

const hintRoleYAML = `apiVersion: zeokeel.com/v1
kind: Role
metadata:
  name: dept_handler
spec:
  permissions:
    - objects: [complaint, complaint_followup]
      actions: [read]
      rows:
        - filter: 'self.assignee_dept in user.departments'
`

func hintObjectYAML(name string, fields ...string) string {
	var b strings.Builder
	b.WriteString("apiVersion: zeokeel.com/v1\nkind: Object\nmetadata:\n  name: " + name + "\nspec:\n  schema:\n    type: object\n    properties:\n")
	for _, f := range fields {
		b.WriteString("      " + f + ": {type: string}\n")
	}
	return b.String()
}

const hintFormYAML = `apiVersion: zeokeel.com/v1
kind: Form
metadata:
  name: contract_form
spec:
  object: contract
  uischema:
    type: VerticalLayout
    elements:
      - {type: Control, scope: '#/properties/name'}
      - {type: Control, scope: '#/properties/owner_id'}
`

func hintResources(t *testing.T, srcs ...string) Resources {
	t.Helper()
	r, err := ParseDSL(strings.Join(srcs, "---\n"))
	require.NoError(t, err)
	return r
}

const runtimeExprMsg = "运行时表达式必须写成 ${ … }（evaluate.mode 只支持 strict，第 5.7 节）"

// 第 14.3.2 节：交回模型的校验错误按错误码注册表附修正指引：说明、正例与反例、出错位置的当前片段。
func TestFixHintRuntimeExpression(t *testing.T) {
	res := hintResources(t, hintWorkflowYAML)
	d := diagnostic{Severity: "error", Code: "embedded_schema", Kind: "Workflow", Name: "warranty_reminder",
		Path: "/spec/do/0/findValid/export/as", Message: runtimeExprMsg}
	errs, pending := annotate([]diagnostic{d}, res, nil, false)
	require.Len(t, errs, 1)
	assert.Empty(t, pending)
	e := errs[0]
	assert.Equal(t, "Workflow/warranty_reminder", e.Resource)
	assert.Equal(t, "embedded_schema", e.Code)
	assert.Equal(t, "/spec/do/0/findValid/export/as", e.Path)
	assert.Contains(t, e.Hint, "export.as")
	assert.Contains(t, e.Good, "${")
	assert.NotEmpty(t, e.Bad)
	assert.Contains(t, e.Current, "as: valid", "标出出错位置的当前片段")
	assert.Contains(t, e.Suggestion, `${ {"valid": output} }`, "按当前值给出具体替换")
	assert.False(t, e.Repeated)
}

// CEL 未定义字段：列出相关对象实际存在的字段名（权限项含多个对象时逐个列出，并指出哪个对象没有该字段）。
func TestFixHintUndefinedFieldListsObjectFields(t *testing.T) {
	res := hintResources(t, hintRoleYAML, hintObjectYAML("complaint", "title", "assignee_dept"),
		hintObjectYAML("complaint_followup", "summary", "complaint"))
	d := diagnostic{Severity: "error", Code: "expr", Kind: "Role", Name: "dept_handler", Path: "/spec/permissions/0/rows/0/filter",
		Message: "CEL 表达式错误：第 1 行第 5 列：未定义的字段 'assignee_dept'"}
	errs, _ := annotate([]diagnostic{d}, res, nil, false)
	require.Len(t, errs, 1)
	e := errs[0]
	assert.Contains(t, e.Context, "complaint 的字段：assignee_dept、title")
	assert.Contains(t, e.Context, "complaint_followup 的字段：complaint、summary（没有 assignee_dept）")
	assert.Contains(t, e.Hint, "拆成")
	assert.Contains(t, e.Current, "self.assignee_dept in user.departments")
}

// Form scope 字段不存在：列出该对象的字段名，并说明系统列不能作为表单控件。
func TestFixHintFormScopeListsFields(t *testing.T) {
	res := hintResources(t, hintFormYAML, hintObjectYAML("contract", "name", "amount"))
	d := diagnostic{Severity: "error", Code: "reference", Kind: "Form", Name: "contract_form", Path: "/spec/uischema/elements/1/scope",
		Message: `scope "#/properties/owner_id" 应为 "#/properties/<字段名>" 且字段 "owner_id" 存在`}
	errs, _ := annotate([]diagnostic{d}, res, nil, false)
	require.Len(t, errs, 1)
	e := errs[0]
	assert.Contains(t, e.Context, "contract 的字段：amount、name")
	assert.Contains(t, e.Hint, "系统列")
	assert.Contains(t, e.Good, "#/properties/")
	assert.Contains(t, e.Current, "#/properties/owner_id")
}

// 引用尚未提交的资源：中间批次视为待定（不计错误），最后一批（final）或本轮结束时才是错误。
func TestPendingReferenceClassification(t *testing.T) {
	ds := []diagnostic{
		{Severity: "error", Code: "reference", Kind: "Approval", Name: "big_deal_approval", Path: "/spec/steps/0/assignees/0/role", Message: `角色 "sales_director" 不存在`},
		{Severity: "error", Code: "reference", Kind: "View", Name: "deal_list", Path: "/spec/object", Message: `对象 "deal" 不存在`},
		{Severity: "error", Code: "reference", Kind: "Navigation", Name: "main", Path: "/spec/items/0/view", Message: `视图 "deal_list" 不存在`},
		{Severity: "error", Code: "expr", Kind: "Object", Name: "a", Message: "CEL 表达式错误：未定义的字段 'x'"},
		{Severity: "warning", Code: "reachability", Kind: "Object", Name: "a", Message: "不可达"},
	}
	errs, pending := annotate(ds, Resources{}, nil, false)
	require.Len(t, pending, 3)
	require.Len(t, errs, 1)
	assert.Equal(t, "Object/a", errs[0].Resource)
	assert.Contains(t, pending[0].Hint, "尚未提交")

	errs, pending = annotate(ds, Resources{}, nil, true)
	assert.Empty(t, pending, "最后一批：待定引用即错误")
	assert.Len(t, errs, 4)
}

// 视图 actions 引用的对象级 Action 尚未提交（ADR-050 动作按钮）：中间批次视为待定，最后一批为错误。
func TestPendingViewActionReference(t *testing.T) {
	ds := []diagnostic{{Severity: "error", Code: "reference", Kind: "View", Name: "customer_pool", Path: "/spec/actions/0",
		Message: `"claim" 不是对象 customer 的流转或动作`}}
	errs, pending := annotate(ds, Resources{}, nil, false)
	require.Len(t, pending, 1)
	assert.Empty(t, errs)
	assert.Contains(t, pending[0].Hint, "尚未提交")

	errs, pending = annotate(ds, Resources{}, nil, true)
	assert.Empty(t, pending)
	assert.Len(t, errs, 1)
}

// M4 新资源（PublicForm、Inbound、PrintTemplate）引用尚未提交的表单、对象、能力、角色：中间批次视为待定（ADR-089）。
// 回归：visitor 模板先提交对象与流程、后提交表单时，公开表单引用的表单被当成错误，续写原因误为 errors。
func TestPendingM4ResourceReferences(t *testing.T) {
	ds := []diagnostic{
		{Severity: "error", Code: "reference", Kind: "PublicForm", Name: "booking", Path: "/spec/form", Message: `表单 "visit_request_default" 不存在`},
		{Severity: "error", Code: "reference", Kind: "PublicForm", Name: "booking", Path: "/spec/object", Message: `对象 "visit_request" 不存在`},
		{Severity: "error", Code: "reference", Kind: "Inbound", Name: "mail_in", Path: "/spec/call/capability", Message: `入站接口调用的能力 itsm.ticket.create 不存在`},
		{Severity: "error", Code: "reference", Kind: "PrintTemplate", Name: "po", Path: "/spec/roles/0", Message: `角色 "buyer" 不存在`},
	}
	errs, pending := annotate(ds, Resources{}, nil, false)
	assert.Empty(t, errs)
	require.Len(t, pending, 4)
	for _, p := range pending {
		assert.Contains(t, p.Hint, "尚未提交")
	}
}

// 同一错误在连续两轮中原样重复：升级说明（上一轮未修改此处）并给出具体替换建议（第 14.3.2 节）。
func TestRepeatedErrorEscalates(t *testing.T) {
	res := hintResources(t, hintWorkflowYAML)
	d := diagnostic{Severity: "error", Code: "embedded_schema", Kind: "Workflow", Name: "warranty_reminder",
		Path: "/spec/do/0/findValid/export/as", Line: 12, Message: runtimeExprMsg}
	first, _ := annotate([]diagnostic{d}, res, nil, false)
	d.Line = 40 // 行号随批次变化，不影响判断
	second, _ := annotate([]diagnostic{d}, res, signatures(first), false)
	require.Len(t, second, 1)
	e := second[0]
	assert.True(t, e.Repeated)
	assert.Contains(t, e.Escalation, "上一轮未修改此处")
	assert.Contains(t, e.Escalation, `${ {"valid": output} }`)
	assert.Contains(t, e.Escalation, "as: valid")

	// 不同的错误不升级
	other := diagnostic{Severity: "error", Code: "expr", Kind: "Object", Name: "b", Message: "其他"}
	third, _ := annotate([]diagnostic{other}, res, signatures(first), false)
	assert.False(t, third[0].Repeated)
	assert.Empty(t, third[0].Escalation)
}

// 未登记的错误码：没有指引，但仍标出当前片段。
func TestUnknownCodeHasSnippetOnly(t *testing.T) {
	res := hintResources(t, hintRoleYAML)
	d := diagnostic{Severity: "error", Code: "semantic", Kind: "Role", Name: "dept_handler", Path: "/spec/permissions/0/actions", Message: "某个语义错误"}
	errs, _ := annotate([]diagnostic{d}, res, nil, false)
	require.Len(t, errs, 1)
	assert.Empty(t, errs[0].Hint)
	assert.Contains(t, errs[0].Current, "read")
}

// 注册表自洽：每项有键、错误码、可编译的匹配式与说明；键唯一。
func TestFixHintRegistryWellFormed(t *testing.T) {
	seen := map[string]bool{}
	for _, h := range FixHints() {
		require.NotEmpty(t, h.Key)
		assert.False(t, seen[h.Key], "键 %s 重复", h.Key)
		seen[h.Key] = true
		assert.NotEmpty(t, h.Code, h.Key)
		assert.NotEmpty(t, h.Hint, h.Key)
		assert.NotNil(t, h.re(), h.Key)
	}
	for _, k := range []string{"workflow_runtime_expr", "cel_undefined_field", "cel_field_access", "form_scope_field", "missing_role", "missing_object", "missing_view"} {
		assert.True(t, seen[k], "缺少 %s", k)
	}
}

// 新建第二个 Navigation 来补导航入口（导航缺项的常见错误修法）：指引要求合并到唯一的 Navigation。
func TestFixHintDuplicateNavigation(t *testing.T) {
	var h *FixHint
	for _, x := range FixHints() {
		if x.Key == "duplicate_navigation" {
			h = x
		}
	}
	require.NotNil(t, h, "注册表缺少 duplicate_navigation")
	_, ok := h.Matches("duplicate", "每个应用只能有一个 Navigation 资源，实际 2 个")
	assert.True(t, ok)
	assert.Contains(t, h.Hint, "合并")
	assert.Contains(t, h.Hint, "op: delete")
}

// 服务时限引用的工作日历不存在（ADR-090）：日历由平台管理员维护，DSL 不能创建；不是 "尚未提交"，中间批次也是错误。
func TestFixHintMissingCalendar(t *testing.T) {
	d := diagnostic{Severity: "error", Code: "reference", Kind: "Object", Name: "ticket", Path: "/spec/sla/0/calendar",
		Message: `工作日历 "cn_support" 不存在（平台管理员在 平台管理 → 工作日历 中创建）`}
	errs, pending := annotate([]diagnostic{d}, Resources{}, nil, false)
	require.Len(t, errs, 1)
	assert.Empty(t, pending, "日历不能在 DSL 中提交，不能视为待定")
	e := errs[0]
	assert.Contains(t, e.Hint, "平台管理员")
	assert.Contains(t, e.Hint, "default")
	assert.Contains(t, e.Suggestion, "cn_support")
}

// 写回字段可写（ADR-091）：写回字段必须只读，给出 readOnly: true 的正例并点名字段。
func TestFixHintSLAFieldWritable(t *testing.T) {
	d := diagnostic{Severity: "error", Code: "semantic", Kind: "Object", Name: "ticket", Path: "/spec/sla/0/fields/due",
		Message: "写回字段 due_at 必须只读：设置 readOnly: true，或在角色 agent 的 fields.readOnly 中列出"}
	errs, _ := annotate([]diagnostic{d}, Resources{}, nil, false)
	require.Len(t, errs, 1)
	e := errs[0]
	assert.Contains(t, e.Hint, "平台")
	assert.Contains(t, e.Good, "readOnly: true")
	assert.Contains(t, e.Suggestion, "due_at")
}

// 流程调用更新/流转能力缺少必填的 row_version：给出可操作的修正指引与正例。
func TestFixHintCallArgsMissingRowVersion(t *testing.T) {
	res := hintResources(t, `apiVersion: zeokeel.com/v1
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
`)
	d := diagnostic{Severity: "error", Code: "call_args", Kind: "Workflow", Name: "close_customer",
		Path: "/spec/do/0/close/with/args", Message: `调用 crm.customer.update 的参数不符合能力定义：缺少必需的键 "row_version"`}
	errs, _ := annotate([]diagnostic{d}, res, nil, false)
	require.Len(t, errs, 1)
	e := errs[0]
	assert.Contains(t, e.Hint, "row_version")
	assert.Contains(t, e.Hint, "query")
	assert.Contains(t, e.Good, "row_version")
	assert.Contains(t, e.Bad, "id:")
}

// Form 元素的 schema 条件缺少 scope 或 schema：提示两种字段必须同时给出。
func TestFixHintFormConditionScopeSchema(t *testing.T) {
	res := hintResources(t, `apiVersion: zeokeel.com/v1
kind: Form
metadata: {name: contract_form, title: 合同}
spec:
  object: contract
  uischema:
    type: VerticalLayout
    elements:
      - type: Control
        scope: '#/properties/name'
        rule:
          effect: HIDE
          condition:
            scope: '#/properties/name'
`)
	d := diagnostic{Severity: "error", Code: "embedded_schema", Kind: "Form", Name: "contract_form",
		Path: "/spec/uischema/elements/0/rule/condition", Message: "Schema 条件必须给出 scope 与 schema"}
	errs, _ := annotate([]diagnostic{d}, res, nil, false)
	require.Len(t, errs, 1)
	e := errs[0]
	assert.Contains(t, e.Hint, "scope")
	assert.Contains(t, e.Hint, "schema")
	assert.Contains(t, e.Good, "schema:")
	assert.Contains(t, e.Bad, "condition:")
}

// CEL 类型不一致（double 与 int）：提示把整数常量写成小数或统一类型。
func TestFixHintExprTypeMismatch(t *testing.T) {
	d := diagnostic{Severity: "error", Code: "expr", Kind: "View", Name: "signup_stats",
		Message: "CEL 表达式错误：第 1 行第 12 列：函数或运算符 '_>_' 不接受参数类型 (double, int)"}
	errs, _ := annotate([]diagnostic{d}, Resources{}, nil, false)
	require.Len(t, errs, 1)
	e := errs[0]
	assert.Contains(t, e.Hint, "100.0")
	assert.Contains(t, e.Hint, "小数")
	assert.Contains(t, e.Bad, "100")
}

// Application 的 branding 写错到顶层：提示移到 spec.branding 下并重新提交完整 Application。
func TestFixHintApplicationBrandingUnderSpec(t *testing.T) {
	d := diagnostic{Severity: "error", Code: "structure", Kind: "Application", Name: "crm",
		Message: `不允许的键 "branding"`}
	errs, _ := annotate([]diagnostic{d}, Resources{}, nil, false)
	require.Len(t, errs, 1)
	e := errs[0]
	assert.Contains(t, e.Hint, "spec.branding")
	assert.Contains(t, e.Good, "branding:")
	assert.Contains(t, e.Bad, "branding:")
}
