package uimanifest_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/schema/uimanifest"
)

// 采购夹具（ADR-060、064、066）：采购申请（组成明细 lines）→ 采购订单（组成明细 lines），转换 to_order；
// 明细单价从产品带值；明细上有引用跨对象变量的规则。
const m2Source = `apiVersion: paas.example.com/v1
kind: Application
metadata: {name: crm, title: 采购}
spec: {timezone: Asia/Shanghai}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: product, title: 产品}
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 产品名称}
      list_price: {type: string, title: 标准价, x-zeokeel-type: money}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: purchase_request, title: 采购申请}
spec:
  titleField: title
  relations:
    lines:
      object: request_line
      field: request
      title: 申请明细
      composition: true
      minItems: 1
      maxItems: 50
      orderBy: [line_no]
      editableWhen: "self.state == 'draft'"
  schema:
    type: object
    properties:
      title: {type: string, title: 标题}
      state: {type: string, title: 状态, enum: [draft, approved], default: draft}
  stateMachine:
    field: state
    initial: draft
    transitions:
      - {name: approve, title: 批准, from: [draft], to: approved}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: request_line, title: 申请明细}
spec:
  titleField: line_no
  schema:
    type: object
    properties:
      request: {type: string, format: uuid, title: 采购申请, x-zeokeel-ref: {object: purchase_request, onDelete: cascade}}
      line_no: {type: integer, title: 行号}
      product: {type: string, format: uuid, title: 产品, x-zeokeel-ref: {object: product}}
      unit_price: {type: string, title: 单价, x-zeokeel-type: money, x-zeokeel-lookup: {ref: product, field: list_price}}
      quantity: {type: number, title: 数量}
      converted_qty: {type: number, title: 已转数量, readOnly: true, default: 0}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: purchase_order, title: 采购订单}
spec:
  titleField: title
  relations:
    lines: {object: order_line, field: order, title: 订单明细, composition: true}
  schema:
    type: object
    properties:
      title: {type: string, title: 标题}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: order_line, title: 订单明细}
spec:
  titleField: line_no
  schema:
    type: object
    properties:
      order: {type: string, format: uuid, title: 采购订单, x-zeokeel-ref: {object: purchase_order, onDelete: cascade}}
      line_no: {type: integer, title: 行号}
      source_line: {type: string, format: uuid, title: 来源明细, x-zeokeel-ref: {object: request_line, onDelete: setNull}}
      quantity: {type: number, title: 数量}
---
apiVersion: paas.example.com/v1
kind: Conversion
metadata: {name: to_order, title: 生成采购订单}
spec:
  from: purchase_request
  to: purchase_order
  when: "self.state == 'approved'"
  map:
    title: "self.title"
  lines:
    from: lines
    to: lines
    quantity: {source: quantity, converted: converted_qty, target: quantity}
    map:
      source_line: "line.id"
  ui: {confirmText: 将按未转数量生成采购订单}
`

// m2Perms：perms 加上动作授权与对象级 create / update 授权（"<对象>.<动作>"）。
type m2Perms struct {
	perms
	allowed map[string]bool
}

func (p m2Perms) ActionAllowed(object, name string) bool { return p.allowed[object+"."+name] }
func (p m2Perms) VerbAllowed(object, verb string) bool   { return p.allowed[object+"."+verb] }

func m2Viewer(allowed ...string) *uimanifest.Viewer {
	v := salesViewer()
	all := map[string]bool{}
	for _, a := range allowed {
		all[a] = true
	}
	v.Perms = m2Perms{
		perms: perms{readable: map[string]bool{
			"product": true, "purchase_request": true, "request_line": true, "purchase_order": true, "order_line": true,
		}},
		allowed: all,
	}
	return v
}

func m2App(t *testing.T) *dsl.App {
	t.Helper()
	return schematest.App(t, m2Source)
}

func objectOf(t *testing.T, out map[string]any, name string) map[string]any {
	t.Helper()
	o, ok := out["objects"].(map[string]any)[name].(map[string]any)
	require.True(t, ok, "manifest 应有对象 %s", name)
	return o
}

// TestBuildCompositions：父对象下发 compositions（ADR-060）：关系名、明细对象、外键、行数限制、排序与
// 当前用户能否编辑明细（按父对象 update 判定）；editableWhen 原样下发由界面求值。
func TestBuildCompositions(t *testing.T) {
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: m2Viewer("purchase_request.update")}})
	out := build(t, svc, m2App(t))
	pr := objectOf(t, out, "purchase_request")
	comps, ok := pr["compositions"].([]any)
	require.True(t, ok, "采购申请应有 compositions：%v", pr["compositions"])
	require.Len(t, comps, 1)
	assert.Equal(t, map[string]any{
		"name": "lines", "object": "request_line", "fk": "request", "title": "申请明细",
		"minItems": float64(1), "maxItems": float64(50), "editable": true,
		"editableWhen": "self.state == 'draft'", "orderBy": []any{"line_no"},
	}, comps[0])

	po := objectOf(t, out, "purchase_order")
	pc := po["compositions"].([]any)[0].(map[string]any)
	assert.Equal(t, false, pc["editable"], "没有采购订单的 update 时明细不可编辑")
	assert.Equal(t, float64(0), pc["minItems"], "minItems 缺省 0")
	assert.Equal(t, float64(200), pc["maxItems"], "maxItems 缺省 200")
	assert.NotContains(t, pc, "editableWhen")

	assert.NotContains(t, objectOf(t, out, "product"), "compositions", "没有组成关系时省略")
}

// TestBuildCompositionsUnreadableChild：明细对象不可读时不下发该组成关系。
func TestBuildCompositionsUnreadableChild(t *testing.T) {
	v := m2Viewer("purchase_request.update")
	p := v.Perms.(m2Perms)
	delete(p.readable, "request_line")
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: v}})
	out := build(t, svc, m2App(t))
	assert.NotContains(t, objectOf(t, out, "purchase_request"), "compositions")
}

// TestBuildLookup：x-zeokeel-lookup 随字段 schema 下发（ADR-064），界面据此预填。
func TestBuildLookup(t *testing.T) {
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: m2Viewer()}})
	out := build(t, svc, m2App(t))
	line := objectOf(t, out, "request_line")
	price := line["schema"].(map[string]any)["properties"].(map[string]any)["unit_price"].(map[string]any)
	assert.Equal(t, map[string]any{"ref": "product", "field": "list_price"}, price["x-zeokeel-lookup"])
}

// TestBuildConversionActions：转换作为 kind=conversion 的动作下发（ADR-066）：需要源对象上的转换授权与目标对象的 create。
func TestBuildConversionActions(t *testing.T) {
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: m2Viewer("purchase_request.to_order", "purchase_order.create")}})
	out := build(t, svc, m2App(t))
	actions := out["actions"].(map[string]any)
	require.Contains(t, actions, "to_order")
	assert.Equal(t, map[string]any{
		"id": "", "title": "生成采购订单", "object": "purchase_request", "kind": "conversion", "risk": "low", "confirm": "none",
		"confirmText": "将按未转数量生成采购订单", "bulk": false, "to": "purchase_order",
		"when":  "self.state == 'approved'",
		"lines": map[string]any{"from": "lines", "to": "lines", "quantity": "quantity", "converted": "converted_qty"},
	}, withoutEmptyID(actions["to_order"].(map[string]any)))

	for _, allowed := range [][]string{{"purchase_request.to_order"}, {"purchase_order.create"}} {
		svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: m2Viewer(allowed...)}})
		out := build(t, svc, m2App(t))
		assert.NotContains(t, out["actions"], "to_order", "授权 %v 不足时不下发", allowed)
	}
}

func withoutEmptyID(m map[string]any) map[string]any {
	if _, ok := m["id"]; !ok {
		m["id"] = ""
	}
	return m
}

// TestBuildServerOnlyRules：引用 ref / parent / children 的规则标 serverOnly（界面跳过，以保存结果为准）。
func TestBuildServerOnlyRules(t *testing.T) {
	a := m2App(t)
	line := a.Object("request_line")
	line.Spec.Schema.XValidations = []dsl.ValidationRule{
		{Rule: "self.quantity > 0", Message: "数量须大于 0"},
		{Rule: "!has(ref.product.status) || ref.product.status == 'active'", Message: "该产品已停售"},
	}
	for _, p := range line.Spec.Schema.Properties {
		if p.Name == "quantity" {
			p.Schema.XValidations = []dsl.ValidationRule{
				{Rule: "self <= parent.limit", Message: "超过单据限额"},
				{Rule: "self != 'ref.x'", Message: "字符串里的 ref 不算"},
			}
		}
	}
	svc := uimanifest.New(uimanifest.Deps{Permissions: &fakePermissions{viewer: m2Viewer()}})
	out := build(t, svc, a)
	sch := objectOf(t, out, "request_line")["schema"].(map[string]any)
	top := sch["x-zeokeel-validations"].([]any)
	assert.NotContains(t, top[0], "serverOnly")
	assert.Equal(t, true, top[1].(map[string]any)["serverOnly"])
	q := sch["properties"].(map[string]any)["quantity"].(map[string]any)["x-zeokeel-validations"].([]any)
	assert.Equal(t, true, q[0].(map[string]any)["serverOnly"])
	assert.NotContains(t, q[1], "serverOnly")
}

func TestServerOnlyExpr(t *testing.T) {
	for expr, want := range map[string]bool{
		"self.a > 0":                          false,
		"ref.customer.level == 'vip'":         true,
		"children.lines.size() > 0":           true,
		"parent.discount <= 0.5":              true,
		"self.ref == 'x'":                     false,
		"self.parent_id != ''":                false,
		`"ref.x" == self.a`:                   false,
		"has(self.x) && ( ref . y . z > 0 )":  true,
		"self.items.all(x, x.children > 0)":   false,
		`'it\'s ref.x' == self.a || parent.b`: true,
		// 工作日函数只在服务端求值（ADR-090）
		"workdaysBetween(self.a, self.b) <= 5": true,
		"self.isWorkday == true":               false,
	} {
		assert.Equal(t, want, uimanifest.ServerOnlyExpr(expr), expr)
	}
}
