package dsl

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// 单据引擎（ADR-060～066）的夹具：入库单（组成明细、过账）、库存余额（约束、nullsNotDistinct）、退货单（转换）。
const docApp = `apiVersion: paas.example.com/v1
kind: Application
metadata: {name: inv, title: 进销存}
spec: {timezone: Asia/Shanghai}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: item, title: 物料}
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 名称, maxLength: 100}
      standard_cost: {type: string, title: 标准成本, x-zeokeel-type: money}
      status: {type: string, title: 状态, enum: [active, inactive]}
      secret_cost: {type: string, title: 内部成本, x-zeokeel-type: money, x-zeokeel-sensitive: true}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: warehouse, title: 仓库}
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 名称, maxLength: 100}
      allow_negative: {type: boolean, title: 允许负库存}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: stock_in, title: 入库单}
spec:
  titleField: code
  schema:
    type: object
    properties:
      code: {type: string, title: 单号, maxLength: 40}
      warehouse: {type: string, format: uuid, title: 仓库, x-zeokeel-ref: {object: warehouse}}
      state: {type: string, title: 状态, x-zeokeel-type: enum, oneOf: [{const: draft, title: 草稿}, {const: confirmed, title: 已确认}, {const: cancelled, title: 已撤销}]}
      total: {type: string, title: 合计, readOnly: true, x-zeokeel-type: money, x-zeokeel-rollup: {relation: lines, aggregate: sum, field: amount}}
  relations:
    lines:
      object: stock_in_line
      field: doc
      title: 明细
      composition: true
      minItems: 1
      maxItems: 100
      editableWhen: "self.state == 'draft'"
      orderBy: [line_no]
  constraints:
    - name: lines_positive
      rule: "children.lines.all(l, l.qty > 0.0) && has(ref.warehouse.name)"
      message: 明细数量必须大于 0
  stateMachine:
    field: state
    initial: draft
    transitions:
      - {name: confirm, title: 确认, from: [draft], to: confirmed}
      - {name: cancel, title: 撤销, from: [confirmed], to: cancelled}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: stock_in_line, title: 入库明细}
spec:
  titleField: item
  schema:
    type: object
    x-zeokeel-validations:
      - rule: "!has(ref.item.status) || ref.item.status == 'active'"
        message: 该物料已停用
    properties:
      doc: {type: string, format: uuid, title: 入库单, x-zeokeel-ref: {object: stock_in, onDelete: cascade}}
      line_no: {type: integer, title: 行号}
      item: {type: string, format: uuid, title: 物料, x-zeokeel-ref: {object: item}}
      qty: {type: string, title: 数量, x-zeokeel-type: decimal, x-zeokeel-scale: 3}
      returned_qty: {type: string, title: 已退数量, readOnly: true, default: "0", x-zeokeel-type: decimal, x-zeokeel-scale: 3}
      unit_cost: {type: string, title: 单价, x-zeokeel-type: money, x-zeokeel-lookup: {ref: item, field: standard_cost}}
      wh_name: {type: string, title: 仓库名, maxLength: 100, x-zeokeel-lookup: {ref: parent, field: code, editable: false}}
      batch_no: {type: string, title: 批次, maxLength: 64}
      amount: {type: string, title: 金额, readOnly: true, x-zeokeel-type: money, x-zeokeel-formula: "has(self.qty) && has(self.unit_cost) ? self.qty * self.unit_cost : 0.0"}
  constraints:
    - name: returned_le_qty
      rule: "self.returned_qty <= self.qty && parent.state != ''"
      message: 退货数量超过入库数量
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: stock_balance, title: 库存余额}
spec:
  titleField: item
  schema:
    type: object
    properties:
      item: {type: string, format: uuid, title: 物料, x-zeokeel-ref: {object: item, onDelete: restrict}}
      warehouse: {type: string, format: uuid, title: 仓库, x-zeokeel-ref: {object: warehouse, onDelete: restrict}}
      batch_no: {type: string, title: 批次, maxLength: 64}
      qty: {type: string, title: 数量, default: "0", x-zeokeel-type: decimal, x-zeokeel-scale: 3}
      amount: {type: string, title: 金额, default: "0", x-zeokeel-type: money}
      last_in_at: {type: string, title: 最近入库, format: date-time}
      label: {type: string, title: 标签, readOnly: true, maxLength: 200, x-zeokeel-formula: "'x'"}
  indexes:
    - {fields: [item, warehouse, batch_no], unique: true, nullsNotDistinct: true}
  constraints:
    - name: non_negative
      rule: "self.qty >= 0.0 || ref.warehouse.allow_negative"
      messageExpression: "'库存不足：' + ref.item.name + ' 仅剩 ' + string(oldSelf.qty)"
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: stock_return, title: 退货单}
spec:
  titleField: code
  schema:
    type: object
    properties:
      code: {type: string, title: 单号, maxLength: 40}
      source: {type: string, format: uuid, title: 原入库单, x-zeokeel-ref: {object: stock_in, onDelete: setNull}}
      state: {type: string, title: 状态, x-zeokeel-type: enum, oneOf: [{const: draft, title: 草稿}, {const: void, title: 作废}]}
  relations:
    lines: {object: return_line, field: doc, title: 退货明细, composition: true}
  stateMachine:
    field: state
    initial: draft
    transitions:
      - {name: void, title: 作废, from: [draft], to: void}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: return_line, title: 退货明细}
spec:
  titleField: item
  schema:
    type: object
    properties:
      doc: {type: string, format: uuid, title: 退货单, x-zeokeel-ref: {object: stock_return, onDelete: cascade}}
      item: {type: string, format: uuid, title: 物料, x-zeokeel-ref: {object: item}}
      qty: {type: string, title: 数量, x-zeokeel-type: decimal, x-zeokeel-scale: 3}
      source_line: {type: string, format: uuid, title: 原明细, x-zeokeel-ref: {object: stock_in_line, onDelete: setNull}}
---
apiVersion: paas.example.com/v1
kind: Role
metadata: {name: clerk, title: 库管}
spec:
  permissions:
    - objects: [stock_in, stock_return]
      actions: [read, create, update, confirm, to_return]
      rows: [{scope: owner}]
    - objects: [stock_in_line]
      actions: [read]
      fields: {readOnly: [unit_cost]}
---
apiVersion: paas.example.com/v1
kind: Posting
metadata: {name: stock_in_post, title: 入库过账}
spec:
  object: stock_in
  on: [confirm]
  reverseOn: [cancel]
  for: lines
  where: "line.qty > 0.0"
  target: stock_balance
  key:
    item: "line.item"
    warehouse: "self.warehouse"
    batch_no: "line.?batch_no"
  create: true
  increment:
    qty: "line.qty"
    amount: "line.qty * line.unit_cost"
  set:
    last_in_at: "now"
---
apiVersion: paas.example.com/v1
kind: Conversion
metadata: {name: to_return, title: 生成退货单}
spec:
  from: stock_in
  to: stock_return
  when: "self.state == 'confirmed'"
  map:
    source: "self.id"
    code: "self.code"
  lines:
    from: lines
    to: lines
    where: "line.qty - line.returned_qty > 0.0"
    quantity: {source: qty, converted: returned_qty, target: qty}
    map:
      item: "line.item"
      source_line: "line.id"
  reverseOn: [void]
  ui: {confirmText: 将按可退数量生成退货单}
`

func docOpts(calls *[]ExprRequest) Options {
	return Options{Features: FeaturesAll, Expr: fakeExpr{calls: calls}}
}

func TestDocumentAppValid(t *testing.T) {
	r := validate(t, docApp, docOpts(nil))
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	a := r.App
	if len(a.Postings) != 1 || len(a.Conversions) != 1 {
		t.Fatalf("Postings/Conversions：%d %d", len(a.Postings), len(a.Conversions))
	}
	rel := a.Object("stock_in").Spec.Relations["lines"]
	if !rel.Composition || rel.Min() != 1 || rel.Max() != 100 || rel.EditableWhen == "" {
		t.Fatalf("relation：%+v", rel)
	}
	if a.Object("stock_return").Spec.Relations["lines"].Max() != CompositionDefaultMaxItems {
		t.Fatal("maxItems 缺省 200")
	}
	if !a.Object("stock_balance").Spec.Indexes[0].NullsNotDistinct {
		t.Fatal("nullsNotDistinct")
	}
	if lk := a.Object("stock_in_line").Field("wh_name").XLookup; lk == nil || lk.IsEditable() {
		t.Fatalf("lookup：%+v", lk)
	}
}

// 未开启单据引擎功能时（M4 及以前）给出尚未支持。
func TestDocumentFeaturesGated(t *testing.T) {
	r := validate(t, docApp, Options{Features: FeaturesM4, Expr: fakeExpr{}})
	for _, f := range []string{FeatureComposition, FeatureConstraints, FeatureLookup, FeaturePosting, FeatureConversion} {
		found := false
		for _, d := range r.Diagnostics {
			if d.Code == CodeUnsupported && strings.Contains(d.Message, f) {
				found = true
			}
		}
		if !found {
			t.Errorf("应报 %s 尚未支持；实际：\n%s", f, r.Diagnostics.Error())
		}
	}
}

func TestDocumentInvalid(t *testing.T) {
	const (
		lines  = "/spec/relations/lines"
		lineFP = "/spec/schema/properties/"
	)
	cases := []struct {
		name      string
		old, new  string
		step      int
		code      string
		path, msg string
	}{
		// 组成关系
		{"明细 ref 非 cascade", "x-zeokeel-ref: {object: stock_in, onDelete: cascade}", "x-zeokeel-ref: {object: stock_in}",
			5, CodeReference, lines + "/field", "onDelete: cascade"},
		{"明细有状态机", "  constraints:\n    - name: returned_le_qty",
			"  stateMachine: {field: batch_no, initial: a}\n  constraints:\n    - name: returned_le_qty",
			5, CodeSemantic, "/spec/stateMachine", "明细不能有自己的状态机"},
		{"非组成关系带 minItems", "lines: {object: return_line, field: doc, title: 退货明细, composition: true}",
			"lines: {object: return_line, field: doc, title: 退货明细, minItems: 1}", 3, CodeSemantic, "/spec/relations/lines/minItems", "composition"},
		{"minItems 大于 maxItems", "      minItems: 1\n      maxItems: 100", "      minItems: 10\n      maxItems: 5",
			3, CodeSemantic, lines + "/minItems", "不能大于"},
		{"orderBy 字段不存在", "orderBy: [line_no]", "orderBy: [nope]", 5, CodeReference, lines + "/orderBy/0", "nope"},
		{"关系名与字段同名", "  relations:\n    lines:\n      object: stock_in_line", "  relations:\n    code:\n      object: stock_in_line",
			5, CodeSemantic, "/spec/relations/code", "字段同名"},
		{"明细角色含 rows", "      actions: [read]\n      fields: {readOnly: [unit_cost]}", "      actions: [read]\n      rows: [{scope: all}]",
			5, CodeSemantic, "/spec/permissions/1/rows", "明细"},
		// lookup
		{"lookup ref 不是 ref 字段", "x-zeokeel-lookup: {ref: item, field: standard_cost}", "x-zeokeel-lookup: {ref: qty, field: standard_cost}",
			5, CodeReference, lineFP + "unit_cost/x-zeokeel-lookup/ref", "ref 字段"},
		{"lookup 目标字段不存在", "x-zeokeel-lookup: {ref: item, field: standard_cost}", "x-zeokeel-lookup: {ref: item, field: nope}",
			5, CodeReference, lineFP + "unit_cost/x-zeokeel-lookup/field", "nope"},
		{"lookup 类型不兼容", "x-zeokeel-lookup: {ref: item, field: standard_cost}", "x-zeokeel-lookup: {ref: item, field: status}",
			5, CodeReference, lineFP + "unit_cost/x-zeokeel-lookup/field", "类型"},
		{"lookup 敏感字段", "x-zeokeel-lookup: {ref: item, field: standard_cost}", "x-zeokeel-lookup: {ref: item, field: secret_cost}",
			5, CodeReference, lineFP + "unit_cost/x-zeokeel-lookup/field", "敏感"},
		{"lookup parent 但不是明细", "      last_in_at: {type: string, title: 最近入库, format: date-time}",
			"      last_in_at: {type: string, title: 最近入库, format: date-time, x-zeokeel-lookup: {ref: parent, field: x}}",
			5, CodeReference, lineFP + "last_in_at/x-zeokeel-lookup/ref", "组成明细"},
		{"lookup 与公式同用", "      label: {type: string, title: 标签, readOnly: true, maxLength: 200, x-zeokeel-formula: \"'x'\"}",
			"      label: {type: string, title: 标签, readOnly: true, maxLength: 200, x-zeokeel-formula: \"'x'\", x-zeokeel-lookup: {ref: item, field: name}}",
			3, CodeFieldType, lineFP + "label/x-zeokeel-lookup", "计算字段"},
		// 索引
		{"nullsNotDistinct 非 unique", "{fields: [item, warehouse, batch_no], unique: true, nullsNotDistinct: true}",
			"{fields: [item, warehouse, batch_no], nullsNotDistinct: true}", 3, CodeSemantic, "/spec/indexes/0/nullsNotDistinct", "unique"},
		// Posting
		{"Posting 源对象不存在", "  object: stock_in\n  on: [confirm]", "  object: nope\n  on: [confirm]", 5, CodeReference, "/spec/object", "nope"},
		{"Posting on 不是流转", "  on: [confirm]", "  on: [nope]", 5, CodeReference, "/spec/on/0", "流转"},
		{"Posting reverseOn 不是流转", "  reverseOn: [cancel]\n  for: lines", "  reverseOn: [nope]\n  for: lines", 5, CodeReference, "/spec/reverseOn/0", "流转"},
		{"Posting for 不是组成关系", "  for: lines\n  where", "  for: nope\n  where", 5, CodeReference, "/spec/for", "组成关系"},
		{"Posting key 不匹配 unique 索引", "    batch_no: \"line.?batch_no\"\n", "", 5, CodeSemantic, "/spec/key", "unique 索引"},
		{"Posting key 是加密字段", "onDelete: restrict}}\n      batch_no: {type: string, title: 批次, maxLength: 64}\n      qty: {type: string",
			"onDelete: restrict}}\n      batch_no: {type: string, title: 批次, maxLength: 64, x-zeokeel-sensitive: true, x-zeokeel-encrypted: true}\n      qty: {type: string",
			5, CodeSemantic, "/spec/key/batch_no", "加密"},
		{"Posting increment 非数值", "    qty: \"line.qty\"\n", "    qty: \"line.qty\"\n    batch_no: \"line.qty\"\n", 5, CodeSemantic, "/spec/increment/batch_no", "数值"},
		{"Posting 写计算字段", "    last_in_at: \"now\"", "    label: \"'y'\"", 5, CodeSemantic, "/spec/set/label", "计算字段"},
		{"Posting 字段不存在", "    last_in_at: \"now\"", "    nope: \"now\"", 5, CodeReference, "/spec/set/nope", "nope"},
		{"Posting 目标不存在", "  target: stock_balance", "  target: nope", 5, CodeReference, "/spec/target", "nope"},
		// Conversion
		{"Conversion to 不存在", "  to: stock_return", "  to: nope", 5, CodeReference, "/spec/to", "nope"},
		{"Conversion lines.from 非组成", "    from: lines\n    to: lines", "    from: nope\n    to: lines", 5, CodeReference, "/spec/lines/from", "组成关系"},
		{"Conversion 数量字段非数值", "quantity: {source: qty, converted: returned_qty, target: qty}",
			"quantity: {source: batch_no, converted: returned_qty, target: qty}", 5, CodeSemantic, "/spec/lines/quantity/source", "数值"},
		{"Conversion 目标明细无源明细 ref", "      source_line: \"line.id\"\n", "", 5, CodeSemantic, "/spec/lines/map", "line.id"},
		{"Conversion map 字段不存在", "    code: \"self.code\"", "    nope: \"self.code\"", 5, CodeReference, "/spec/map/nope", "nope"},
		{"Conversion reverseOn 不是目标流转", "  reverseOn: [void]", "  reverseOn: [cancel]", 5, CodeReference, "/spec/reverseOn/0", "流转"},
		{"Conversion 名与流转冲突", "metadata: {name: to_return, title: 生成退货单}", "metadata: {name: confirm, title: 生成退货单}",
			4, CodeDuplicate, "/metadata/name", "流转"},
		{"Conversion 名为生成动词", "metadata: {name: to_return, title: 生成退货单}", "metadata: {name: create, title: 生成退货单}",
			4, CodeReserved, "/metadata/name", "生成动词"},
	}
	for i, c := range cases {
		t.Run(fmt.Sprint(i, c.name), func(t *testing.T) {
			r := validate(t, replace(docApp, c.old, c.new), docOpts(nil))
			expectDiag(t, r, c.step, c.code, c.path, c.msg)
		})
	}
}

// 不支持多级嵌套：明细本身不能再有组成关系；一个明细只能有一个父。
func TestDocumentNested(t *testing.T) {
	src := replace(docApp, "  constraints:\n    - name: returned_le_qty",
		"  relations:\n    subs: {object: return_line, field: source_line, composition: true}\n  constraints:\n    - name: returned_le_qty")
	r := validate(t, src, docOpts(nil))
	expectDiag(t, r, 5, CodeSemantic, "/spec/relations/subs", "两层")
	// 同一明细被两个组成关系拥有
	src = replace(docApp, "    lines: {object: return_line, field: doc, title: 退货明细, composition: true}",
		"    lines: {object: return_line, field: doc, title: 退货明细, composition: true}\n    again: {object: return_line, field: doc, composition: true}")
	r = validate(t, src, docOpts(nil))
	expectDiag(t, r, 5, CodeSemantic, "", "只能属于一个组成关系")
}

// 表达式位置声明的变量（第 5.15.1 节表）。
func TestDocumentExprVars(t *testing.T) {
	var calls []ExprRequest
	r := validate(t, docApp, docOpts(&calls))
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	find := func(kind ExprKind, src string) ExprRequest {
		for _, c := range calls {
			if c.Kind == kind && c.Expr == src {
				return c
			}
		}
		t.Fatalf("没有检查 %s %q", kind, src)
		return ExprRequest{}
	}
	// 明细对象级校验：ref + parent
	v := find(ExprValidation, "!has(ref.item.status) || ref.item.status == 'active'")
	if !slices.Contains(v.Vars, "ref") || !slices.Contains(v.Vars, "parent") || slices.Contains(v.Vars, "children") {
		t.Errorf("明细校验 Vars=%v", v.Vars)
	}
	if v.Ref["item"]["status"].Type != "string" || v.Parent["state"].Type != "string" {
		t.Errorf("Ref/Parent 字段表：%v %v", v.Ref, v.Parent)
	}
	if _, ok := v.Ref["item"]["secret_cost"]; ok {
		t.Error("敏感字段不应出现在 ref 字段表中")
	}
	if _, ok := v.Ref["doc"]; ok {
		t.Error("指向父的 ref 字段由 parent 表示，不在 ref 中")
	}
	// 父对象约束：children + ref，maxItems 作为列表上界
	c := find(ExprConstraint, "children.lines.all(l, l.qty > 0.0) && has(ref.warehouse.name)")
	if !slices.Contains(c.Vars, "children") || !slices.Contains(c.Vars, "oldSelf") || c.ChildrenMax["lines"] != 100 || c.Children["lines"]["qty"].Type != "double" {
		t.Errorf("约束：%v %v %v", c.Vars, c.ChildrenMax, c.Children)
	}
	m := find(ExprMessageExpression, "'库存不足：' + ref.item.name + ' 仅剩 ' + string(oldSelf.qty)")
	if !slices.Contains(m.Vars, "ref") || !slices.Contains(m.Vars, "oldSelf") {
		t.Errorf("约束消息：%v", m.Vars)
	}
	// 公式不允许跨对象
	f := find(ExprFormula, "has(self.qty) && has(self.unit_cost) ? self.qty * self.unit_cost : 0.0")
	if slices.Contains(f.Vars, "ref") || slices.Contains(f.Vars, "parent") {
		t.Errorf("公式 Vars=%v", f.Vars)
	}
	// editableWhen：self 为父
	e := find(ExprEditableWhen, "self.state == 'draft'")
	if e.Self["state"].Type != "string" || slices.Contains(e.Vars, "ref") {
		t.Errorf("editableWhen：%v", e.Vars)
	}
	// Posting：self 为源、line 为明细、ref 为源的 ref
	p := find(ExprPosting, "line.qty * line.unit_cost")
	if !slices.Contains(p.Vars, "line") || p.Line["unit_cost"].Type != "double" || p.Self["warehouse"].Type != "string" || p.Ref["warehouse"] == nil {
		t.Errorf("Posting：%v", p.Vars)
	}
	if w := find(ExprPosting, "line.qty > 0.0"); w.Result != "bool" {
		t.Errorf("where 结果应为 bool：%q", w.Result)
	}
	// Conversion：表头 map 无 line，lines.map 有 line
	if h := find(ExprConversion, "self.code"); slices.Contains(h.Vars, "line") {
		t.Errorf("表头 map 不应有 line：%v", h.Vars)
	}
	if l := find(ExprConversion, "line.item"); !slices.Contains(l.Vars, "line") || l.Line["returned_qty"].Type != "double" {
		t.Errorf("明细 map：%v", l.Vars)
	}
}

// 生成能力：转换是源对象上的能力 <app>.<from>.<name>，可在角色 actions 与 mcp.names 中引用。
func TestConversionTool(t *testing.T) {
	r := validate(t, docApp, docOpts(nil))
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	found := false
	for _, tl := range r.App.Tools() {
		if tl.Capability == "inv.stock_in.to_return" && tl.Verb == "to_return" {
			found = true
		}
	}
	if !found {
		t.Fatal("缺少转换能力 inv.stock_in.to_return")
	}
}

// 表单可用 scope: "#/properties/<组成关系名>" 放置明细子表（第 12 章）；条件中的 scope 仍只能是字段。
func TestFormCompositionScope(t *testing.T) {
	form := `---
apiVersion: paas.example.com/v1
kind: Form
metadata: {name: stock_in_default, title: 入库单}
spec:
  object: stock_in
  purpose: [create, edit]
  uischema:
    type: VerticalLayout
    elements:
      - {type: Control, scope: "#/properties/code"}
      - {type: Control, scope: "#/properties/lines"}
`
	r := validate(t, docApp+form, docOpts(nil))
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	r = validate(t, docApp+strings.Replace(form, "#/properties/lines", "#/properties/nope", 1), docOpts(nil))
	expectDiag(t, r, 5, CodeReference, "/spec/uischema/elements/1/scope", "nope")
}
