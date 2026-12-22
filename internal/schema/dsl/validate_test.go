package dsl

import (
	"strings"
	"testing"
)

// m1App 是一份 M1 范围内合法的应用 DSL。
const m1App = `apiVersion: zeokeel.com/v1
kind: Application
metadata:
  name: crm
  id: app_01JF8Z6X3T8ZK4MNT9Q2W7E400
  title: 客户关系管理
spec:
  timezone: Asia/Shanghai
  mcp:
    stage: readonly
---
apiVersion: zeokeel.com/v1
kind: Object
metadata:
  name: customer
  id: obj_01JF8Z6X3T8ZK4MNT9Q2W7E401
  title: 客户
  description: 购买产品的企业
spec:
  titleField: name
  schema:
    $schema: https://json-schema.org/draft/2020-12/schema
    type: object
    required: [name]
    properties:
      name: {type: string, title: 客户名称, maxLength: 200, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E402}
      level:
        type: string
        title: 等级
        oneOf:
          - {const: A, title: 重点}
          - {const: B, title: 普通}
        x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E403
---
apiVersion: zeokeel.com/v1
kind: Object
metadata:
  name: opportunity
  id: obj_01JF8Z6X3T8ZK4MNT9Q2W7E410
  title: 商机
spec:
  titleField: name
  schema:
    type: object
    required: [name, customer]
    properties:
      name: {type: string, title: 商机名称, maxLength: 200, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E411}
      customer:
        type: string
        format: uuid
        title: 客户
        x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E412
        x-zeokeel-ref: {object: customer, onDelete: restrict}
      amount: {type: string, title: 预计金额, x-zeokeel-type: money, x-zeokeel-precision: 18, x-zeokeel-scale: 2, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E413}
      quantity: {type: integer, title: 数量, minimum: 0, default: 1, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E414}
      rate: {type: number, title: 比率, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E415}
      close_date: {type: string, format: date, title: 预计成交日期, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E416}
      won: {type: boolean, title: 已赢单, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E417}
      sales: {type: string, format: uuid, title: 销售, x-zeokeel-type: user, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E418}
      stage: {type: string, title: 阶段, enum: [lead, won, lost], x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E419}
  indexes:
    - id: idx_01JF8Z6X3T8ZK4MNT9Q2W7E420
      fields: [customer, stage]
    - {id: idx_01JF8Z6X3T8ZK4MNT9Q2W7E421, fields: [name], unique: true}
  capabilities:
    disabled: [bulk_delete]
  mcp:
    tier: core
    descriptions:
      query: 查询商机
---
apiVersion: zeokeel.com/v1
kind: Role
metadata:
  name: sales
  id: rol_01JF8Z6X3T8ZK4MNT9Q2W7E430
  title: 销售
spec:
  permissions:
    - objects: [customer, opportunity]
      actions: [read, create, update]
      rows:
        - scope: owner
    - objects: ["*"]
      actions: [read]
`

func validate(t *testing.T, src string, opts Options) *Result {
	t.Helper()
	if opts.APIGroup == "" {
		opts.APIGroup = ExampleAPIGroup
	}
	return ValidateSource([]byte(src), opts)
}

// expectDiag 断言存在满足条件的诊断。
func expectDiag(t *testing.T, r *Result, step int, code, path, substr string) {
	t.Helper()
	for _, d := range r.Diagnostics {
		if d.Step == step && d.Code == code && (path == "" || d.Path == path) && strings.Contains(d.Message, substr) {
			return
		}
	}
	t.Fatalf("未找到 step=%d code=%s path=%s %q；实际：\n%s", step, code, path, substr, r.Diagnostics.Error())
}

func replace(src, old, new string) string {
	if !strings.Contains(src, old) {
		panic("测试替换未命中: " + old)
	}
	return strings.Replace(src, old, new, 1)
}

func TestValidM1App(t *testing.T) {
	r := validate(t, m1App, Options{RequireIDs: true, Expr: fakeExpr{}})
	if !r.OK() || r.LastStep != 7 {
		t.Fatalf("应通过（last=%d）：\n%s", r.LastStep, r.Diagnostics.Error())
	}
	if r.App == nil || r.App.Key != "crm" || len(r.App.Objects) != 2 || len(r.App.Roles) != 1 {
		t.Fatalf("App = %+v", r.App)
	}
	if r.App.Object("opportunity") == nil || r.App.Role("sales") == nil || r.App.Doc(r.App.Application) == nil {
		t.Fatal("查找")
	}
	if len(r.App.Resources()) != 4 {
		t.Fatal("Resources")
	}
}

func TestStep1(t *testing.T) {
	r := validate(t, replace(m1App, "apiVersion: zeokeel.com/v1\nkind: Role", "apiVersion: corp.acme.io/v1\nkind: Role"), Options{})
	expectDiag(t, r, 1, CodeAPIVersion, "/apiVersion", "本部署的组名")
	// 一次报出全部错误（ADR-510）：其他资源继续检查，出错的资源在后面各步不再给出诊断。
	for _, d := range r.Diagnostics {
		if d.Kind == KindRole && d.Step > 1 {
			t.Fatalf("出错资源在后面各步不应再有诊断：%s", d)
		}
	}
	r = validate(t, replace(m1App, "zeokeel.com/v1\nkind: Role", "zeokeel.com/v2\nkind: Role"), Options{})
	expectDiag(t, r, 1, CodeAPIVersion, "/apiVersion", "不支持的 DSL 版本")
	r = validate(t, replace(m1App, "zeokeel.com/v1\nkind: Role", "v1\nkind: Role"), Options{})
	expectDiag(t, r, 1, CodeAPIVersion, "/apiVersion", "格式非法")
	// API 组名按 DNS label 严格校验：段不能以 - 开头或结尾。
	r = validate(t, replace(m1App, "apiVersion: zeokeel.com/v1\nkind: Role", "apiVersion: -a.example.com/v1\nkind: Role"), Options{})
	expectDiag(t, r, 1, CodeAPIVersion, "/apiVersion", "格式非法")
	r = validate(t, replace(m1App, "apiVersion: zeokeel.com/v1\nkind: Role", "apiVersion: a-.example.com/v1\nkind: Role"), Options{})
	expectDiag(t, r, 1, CodeAPIVersion, "/apiVersion", "格式非法")
	// 离线校验：任意组名，但必须一致
	r = ValidateSource([]byte(strings.ReplaceAll(m1App, "zeokeel.com", "corp.acme.io")), Options{Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatalf("离线校验应接受任意组名：%s", r.Diagnostics.Error())
	}
	r = ValidateSource([]byte(replace(m1App, "zeokeel.com/v1\nkind: Role", "corp.acme.io/v1\nkind: Role")), Options{})
	expectDiag(t, r, 1, CodeAPIVersion, "/apiVersion", "组名不一致")
	r = validate(t, m1App+"---\nkind: [\n", Options{})
	expectDiag(t, r, 1, CodeSyntax, "", "YAML 语法错误")
}

func TestStep2Structure(t *testing.T) {
	r := validate(t, replace(m1App, "  timezone: Asia/Shanghai\n", "  timezon: Asia/Shanghai\n"), Options{})
	expectDiag(t, r, 2, CodeStructure, "/spec", "缺少必需的键 \"timezone\"")
	expectDiag(t, r, 2, CodeStructure, "/spec", "不允许的键 \"timezon\"")
	if r.LastStep != 7 { // 其余资源继续检查（ADR-510）
		t.Fatal(r.LastStep)
	}
	d := r.Diagnostics[0]
	if d.Line != 7 || d.Kind != KindApplication || d.Name != "crm" {
		t.Fatalf("诊断应带行号与资源：%+v", d)
	}
	r = validate(t, replace(m1App, "stage: readonly", "stage: maybe"), Options{})
	expectDiag(t, r, 2, CodeStructure, "/spec/mcp/stage", "不在允许范围内")
	r = validate(t, replace(m1App, "kind: Role", "kind: Rol"), Options{})
	expectDiag(t, r, 2, CodeStructure, "/kind", "未知的 kind")
	r = validate(t, replace(m1App, "  titleField: name\n  schema:\n    type: object\n    required: [name, customer]", "  titleField: 1\n  schema:\n    type: object\n    required: [name, customer]"), Options{})
	expectDiag(t, r, 2, CodeStructure, "/spec/titleField", "应为字符串")
}

func TestStep2Deprecated(t *testing.T) {
	r := validate(t, replace(m1App, "    stage: readonly", "    stage: readonly\n    enabled: true"), Options{})
	expectDiag(t, r, 2, CodeDeprecated, "/spec/mcp/enabled", "mcp.stage")
	for _, d := range r.Diagnostics {
		if d.Code == CodeStructure && strings.Contains(d.Message, "enabled") {
			t.Fatalf("废弃键不应重复报错：%s", d.Message)
		}
	}
	r = validate(t, replace(m1App, "    tier: core", "    tier: core\n    hidden: true"), Options{})
	expectDiag(t, r, 2, CodeDeprecated, "/spec/mcp/hidden", "capabilities.disabled")
}

func TestStep2UnsupportedKind(t *testing.T) {
	src := m1App + `---
apiVersion: zeokeel.com/v1
kind: Prompt
metadata: {name: weekly, title: 周报}
spec:
  messages: [{role: user, text: hi}]
`
	r := validate(t, src, Options{})
	expectDiag(t, r, 2, CodeUnsupported, "/kind", "Prompt 尚未支持")
	r = validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatalf("FeaturesAll 应接受 Prompt：%s", r.Diagnostics.Error())
	}
}

func TestStep2MissingApplication(t *testing.T) {
	i := strings.Index(m1App, "---\n")
	r := validate(t, m1App[i+4:], Options{})
	expectDiag(t, r, 2, CodeStructure, "", "缺少 Application")
}

func TestStep2NonMapping(t *testing.T) {
	r := validate(t, m1App+"---\n- a\n", Options{})
	expectDiag(t, r, 1, CodeAPIVersion, "/apiVersion", "格式非法")
}
