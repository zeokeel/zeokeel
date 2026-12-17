package calc

import (
	"context"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/expr"
)

func crossFixture() (line, product, order *model.Object) {
	product = &model.Object{Name: "product", Fields: []*model.Field{
		{Name: "status", Type: model.TypeText}, {Name: "max_discount", Type: model.TypeDecimal, JSONNumber: true},
	}}
	order = &model.Object{Name: "sales_order", Fields: []*model.Field{{Name: "level", Type: model.TypeText}}}
	line = &model.Object{Name: "line", Fields: []*model.Field{
		{Name: "product", Type: model.TypeRef, Ref: &model.Ref{Object: "product"}},
		{Name: "qty", Type: model.TypeDecimal, JSONNumber: true},
	}, Validations: []model.Validation{
		{Rule: "!has(ref.product.status) || ref.product.status == 'active'", Message: "该产品已停售"},
		{Rule: "!has(parent.level) || parent.level != 'frozen'", Message: "单据已冻结"},
	}}
	return
}

// 对象级规则可读 ref / parent（ADR-062）：目标缺失时 has() 为假。
func TestValidateCrossObject(t *testing.T) {
	line, product, order := crossFixture()
	c := New(expr.NewEngine(expr.EngineOptions{}), time.UTC)
	x := &Cross{Refs: map[string]*model.Object{"product": product}, Parent: order,
		RefVals: map[string]map[string]any{"product": {"status": "stopped"}}, ParentVal: map[string]any{"level": "frozen"}}
	errs := c.ValidateX(context.Background(), line, map[string]any{"qty": 1.0}, nil, true, nil, time.Now(), x)
	if len(errs) != 2 || errs[0].Message != "该产品已停售" || errs[1].Message != "单据已冻结" {
		t.Fatalf("errs = %+v", errs)
	}
	x.RefVals, x.ParentVal = nil, nil
	if errs := c.ValidateX(context.Background(), line, map[string]any{"qty": 1.0}, nil, true, nil, time.Now(), x); len(errs) != 0 {
		t.Fatalf("目标缺失时应通过：%+v", errs)
	}
}

// 约束：children 可用；访问空值字段视为违反；messageExpression 可用 oldSelf（ADR-063）。
func TestConstraints(t *testing.T) {
	line, _, order := crossFixture()
	order.Fields = append(order.Fields, &model.Field{Name: "limit", Type: model.TypeDecimal, JSONNumber: true})
	order.Constraints = []model.Validation{
		{Rule: "children.lines.size() <= 2", Message: "最多两行", FieldPath: "max_lines", Reason: "Constraint"},
		{Rule: "self.limit >= 0.0", MessageExpression: "'额度不足，原为 ' + string(oldSelf.limit)", FieldPath: "non_negative", Reason: "Constraint"},
	}
	c := New(expr.NewEngine(expr.EngineOptions{}), time.UTC)
	x := &Cross{Children: map[string]*model.Object{"lines": line},
		ChildVals: map[string][]map[string]any{"lines": {{"qty": 1.0}, {"qty": 2.0}, {"qty": 3.0}}}}
	errs := c.Constraints(context.Background(), order, map[string]any{"limit": -1.0}, map[string]any{"limit": 5.0}, time.Now(), x)
	if len(errs) != 2 || errs[0].Field != "max_lines" || errs[1].Message != "额度不足，原为 5" {
		t.Fatalf("errs = %+v", errs)
	}
	// limit 为空：访问空值字段视为违反
	x.ChildVals = nil
	errs = c.Constraints(context.Background(), order, map[string]any{}, nil, time.Now(), x)
	if len(errs) != 1 || errs[0].Field != "non_negative" {
		t.Fatalf("errs = %+v", errs)
	}
}

// children 的列表上界取组成关系的 maxItems（Cross.ChildMax）：守卫中对明细的 all / has 比较不超出成本上限（ADR-062）。
func TestCrossChildrenCostUsesMaxItems(t *testing.T) {
	line := &model.Object{Name: "order_line", Fields: []*model.Field{
		{Name: "quantity", Type: model.TypeInteger}, {Name: "received_qty", Type: model.TypeInteger},
	}}
	order := &model.Object{Name: "purchase_order", Fields: []*model.Field{{Name: "status", Type: model.TypeText}}}
	c := New(expr.NewEngine(expr.EngineOptions{}), time.UTC)
	x := &Cross{Children: map[string]*model.Object{"lines": line}, ChildMax: map[string]int{"lines": 200},
		ChildVals: map[string][]map[string]any{"lines": {{"quantity": int64(6), "received_qty": int64(6)}}}}
	env, err := c.eng.Env(expr.ConditionDecls(Record(order), x.Options()...), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	p, err := env.Compile("children.lines.all(l, has(l.received_qty) && l.received_qty >= l.quantity)", expr.BoolResult)
	if err != nil {
		t.Fatal(err)
	}
	act := expr.Activation{Self: map[string]any{"status": "issued"}, Now: time.Now()}
	if err := c.Bind(x, &act); err != nil {
		t.Fatal(err)
	}
	if ok, err := p.EvalBool(context.Background(), act); err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}
