package adapt

import (
	"context"
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

// 单据引擎（ADR-060～066）的数据模型转换夹具，与 internal/schema/dsl/document_test.go 的 docApp 相同。
const docSrc = `apiVersion: paas.example.com/v1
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

func docModel(t *testing.T) (*dsl.App, *model.App) {
	t.Helper()
	src, _, ds := dsl.AssignIDs([]byte(docSrc))
	if ds.HasErrors() {
		t.Fatal(ds.Error())
	}
	r := dsl.ValidateSource(src, dsl.Options{APIGroup: dsl.ExampleAPIGroup, AppKey: "inv", Features: dsl.FeaturesAll, Expr: newChecker()})
	if !r.OK() {
		t.Fatalf("DSL 不合法:\n%s", r.Diagnostics.Errors().Error())
	}
	docs, _ := dsl.Parse(src)
	m, err := physical.Compile(r.App, physical.Options{Key: "inv", Content: dsl.Content(docs), Policies: &PolicyCompiler{Engine: newChecker().Engine}})
	if err != nil {
		t.Fatal(err)
	}
	a, err := BuildDataModel(context.Background(), r.App, m, DataModelOptions{SnapshotNo: 1, APIGroup: dsl.ExampleAPIGroup})
	if err != nil {
		t.Fatal(err)
	}
	return r.App, a
}

func TestDataModelDocument(t *testing.T) {
	_, a := docModel(t)
	in, line := a.Object("stock_in"), a.Object("stock_in_line")
	// 组成关系与反向指针
	if len(in.Compositions) != 1 {
		t.Fatalf("Compositions = %+v", in.Compositions)
	}
	c := in.Compositions[0]
	if c.Name != "lines" || c.Title != "明细" || c.Child != line || c.ChildName != "stock_in_line" || c.Parent != in || c.ParentName != "stock_in" ||
		c.FK != "doc" || c.Min != 1 || c.Max != 100 || c.EditableWhen != "self.state == 'draft'" || !reflect.DeepEqual(c.OrderBy, []string{"line_no"}) {
		t.Fatalf("Composition = %+v", c)
	}
	if line.Parent != c || in.Composition("lines") != c {
		t.Fatal("明细的 Parent 应指向同一组成关系")
	}
	if ret := a.Object("stock_return").Compositions[0]; ret.Max != 200 || ret.Min != 0 {
		t.Fatalf("缺省 maxItems：%+v", ret)
	}
	// 约束
	bal := a.Object("stock_balance")
	if len(bal.Constraints) != 1 || bal.Constraints[0].FieldPath != "non_negative" || bal.Constraints[0].Reason != "Constraint" ||
		bal.Constraints[0].MessageExpression == "" {
		t.Fatalf("Constraints = %+v", bal.Constraints)
	}
	// 带值
	if lk := line.Field("unit_cost").Lookup; lk == nil || *lk != (model.Lookup{Ref: "item", Field: "standard_cost", Editable: true}) {
		t.Fatalf("lookup = %+v", lk)
	}
	if lk := line.Field("wh_name").Lookup; lk == nil || lk.Editable || lk.Ref != model.LookupParent {
		t.Fatalf("lookup parent = %+v", lk)
	}
	// 跨对象依赖（校验、约束中引用的目标字段；lookup 的目标字段也要预取）
	if !reflect.DeepEqual(line.RefDeps, map[string][]string{"item": {"standard_cost", "status"}, "parent": {"code", "state"}}) {
		t.Fatalf("line.RefDeps = %v", line.RefDeps)
	}
	if !reflect.DeepEqual(bal.RefDeps, map[string][]string{"item": {"name"}, "warehouse": {"allow_negative"}}) {
		t.Fatalf("balance.RefDeps = %v", bal.RefDeps)
	}
	if !reflect.DeepEqual(in.RefDeps, map[string][]string{"warehouse": {"name"}}) || !reflect.DeepEqual(in.ChildDeps, map[string][]string{"lines": {"qty"}}) {
		t.Fatalf("stock_in deps = %v %v", in.RefDeps, in.ChildDeps)
	}
	// 过账
	if len(in.Postings) != 1 || len(a.PostingsByTarget["stock_balance"]) != 1 {
		t.Fatalf("Postings = %+v", in.Postings)
	}
	p := in.Postings[0]
	if p.Name != "stock_in_post" || p.Title != "入库过账" || p.ID == "" || p.Object != "stock_in" || p.For != "lines" || p.Target != "stock_balance" ||
		!p.Create || p.Key["batch_no"] != "line.?batch_no" || p.Increment["qty"] != "line.qty" || p.Set["last_in_at"] != "now" ||
		!reflect.DeepEqual(p.On, []string{"confirm"}) || !reflect.DeepEqual(p.ReverseOn, []string{"cancel"}) || p.Where != "line.qty > 0.0" {
		t.Fatalf("Posting = %+v", p)
	}
	// 转换
	if len(in.Conversions) != 1 || len(a.Converted["stock_return"]) != 1 {
		t.Fatalf("Conversions = %+v", in.Conversions)
	}
	cv := in.Conversions[0]
	want := &model.ConvLines{From: "lines", To: "lines", Where: "line.qty - line.returned_qty > 0.0", Source: "qty", Converted: "returned_qty",
		Target: "qty", SourceRef: "source_line", Map: map[string]string{"item": "line.item", "source_line": "line.id"}}
	if cv.Name != "to_return" || cv.From != "stock_in" || cv.To != "stock_return" || cv.When == "" || cv.Map["code"] != "self.code" ||
		!reflect.DeepEqual(cv.ReverseOn, []string{"void"}) || cv.ConfirmText != "将按可退数量生成退货单" || !reflect.DeepEqual(cv.Lines, want) {
		t.Fatalf("Conversion = %+v %+v", cv, cv.Lines)
	}
}

func TestAuthzInputParent(t *testing.T) {
	src, _, _ := dsl.AssignIDs([]byte(docSrc))
	r := dsl.ValidateSource(src, dsl.Options{APIGroup: dsl.ExampleAPIGroup, AppKey: "inv", Features: dsl.FeaturesAll})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Errors().Error())
	}
	in := AuthzInput(r.App)
	for _, o := range in.Objects {
		switch o.Name {
		case "stock_in_line":
			if o.Parent == nil || o.Parent.Object != "stock_in" || o.Parent.FK != "doc" {
				t.Fatalf("Parent = %+v", o.Parent)
			}
		case "stock_in":
			if o.Parent != nil || !reflect.DeepEqual(o.Actions, []string{"to_return"}) {
				t.Fatalf("stock_in = %+v", o)
			}
		}
	}
}
