package adapt

import (
	"slices"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

func newChecker() ExprChecker { return NewExprChecker(expr.NewEngine(expr.EngineOptions{})) }

var _ dsl.ExprChecker = ExprChecker{}

// 夹具中的全部表达式（公式、校验、守卫、汇总过滤、行级 filter、when）都能通过检查。
func TestExprCheckerFixture(t *testing.T) {
	fixtureApp(t, newChecker())
}

func oppSelf(t *testing.T) map[string]dsl.Field {
	return dsl.RecordFields(fixtureApp(t, nil).Object("opportunity"))
}

func TestExprCheckerRecord(t *testing.T) {
	c := newChecker()
	self := oppSelf(t)
	base := dsl.ExprRequest{Kind: dsl.ExprValidation, Result: "bool", Vars: []string{"self", "oldSelf", "user", "now"}, Self: self}
	cases := []struct {
		name, expr string
		mod        func(r *dsl.ExprRequest)
		wantErr    string
		wantVars   []string
	}{
		{name: "ok", expr: "self.amount >= 0.0", wantVars: []string{"self"}},
		{name: "类型错误", expr: `self.amount == "x"`, wantErr: "string"},
		{name: "结果类型", expr: "self.quantity", wantErr: "bool"},
		{name: "未知字段", expr: "self.nope == 1", wantErr: "nope"},
		{name: "oldSelf", expr: "self.quantity >= oldSelf.quantity", wantVars: []string{"oldSelf", "self"}},
		{name: "optional oldSelf", expr: "!oldSelf.hasValue() || self.quantity >= oldSelf.value().quantity",
			mod: func(r *dsl.ExprRequest) { r.OptionalOldSelf = true }, wantVars: []string{"oldSelf", "self"}},
		{name: "user now", expr: "self.reviewer == user.id && self.created_at < now", wantVars: []string{"now", "self", "user"}},
		{name: "date 为 timestamp", expr: "has(self.close_date) && self.close_date > now", wantVars: []string{"now", "self"}},
		{name: "multiuser 列表", expr: "user.id in self.watchers", wantVars: []string{"self", "user"}},
		{name: "无 oldSelf 变量", expr: "self.quantity >= oldSelf.quantity",
			mod: func(r *dsl.ExprRequest) { r.Vars = []string{"self", "user", "now"}; r.Kind = dsl.ExprFormula }, wantErr: "oldSelf"},
		{name: "字符串结果", expr: `"金额 " + string(self.quantity)`, mod: func(r *dsl.ExprRequest) {
			r.Kind, r.Result = dsl.ExprMessageExpression, "string"
		}},
		{name: "公式结果 double", expr: "has(self.amount) ? self.amount * 2.0 : 0.0", mod: func(r *dsl.ExprRequest) {
			r.Kind, r.Result, r.Vars = dsl.ExprFormula, "double", []string{"self", "user", "now"}
		}},
		{name: "公式结果不符", expr: "self.name", mod: func(r *dsl.ExprRequest) {
			r.Kind, r.Result, r.Vars = dsl.ExprFormula, "double", []string{"self", "user", "now"}
		}, wantErr: "结果类型"},
		{name: "审批人列表", expr: "self.watchers", mod: func(r *dsl.ExprRequest) {
			r.Kind, r.Result, r.Vars = dsl.ExprAssigneeList, "list(string)", []string{"self", "user", "now"}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := base
			r.Expr = tc.expr
			if tc.mod != nil {
				tc.mod(&r)
			}
			info, err := c.CheckExpr(r)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v，期望包含 %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantVars != nil && !slices.Equal(info.Vars, tc.wantVars) {
				t.Fatalf("Vars = %v，期望 %v", info.Vars, tc.wantVars)
			}
		})
	}
}

func TestExprCheckerFieldRule(t *testing.T) {
	c := newChecker()
	r := dsl.ExprRequest{Expr: "self >= 0.0", Kind: dsl.ExprValidation, Result: "bool",
		Vars: []string{"self", "oldSelf", "user", "now"}, SelfType: "double"}
	if _, err := c.CheckExpr(r); err != nil {
		t.Fatal(err)
	}
	r.Expr = "self >= 0"
	if _, err := c.CheckExpr(r); err == nil {
		t.Fatal("double 与 int 比较应报错")
	}
	r.SelfType, r.Expr = "list(string)", "size(self) < 3"
	if _, err := c.CheckExpr(r); err != nil {
		t.Fatal(err)
	}
}

func TestExprCheckerConditions(t *testing.T) {
	c := newChecker()
	self := oppSelf(t)
	// 守卫：self、input（dyn）
	r := dsl.ExprRequest{Expr: "self.quantity > 0 && input.reason != ''", Kind: dsl.ExprGuard, Result: "bool",
		Vars: []string{"self", "user", "now", "input"}, Self: self}
	info, err := c.CheckExpr(r)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(info.Vars, "input") {
		t.Fatalf("Vars = %v", info.Vars)
	}
	// 没有 input 变量时报错
	r.Vars = []string{"self", "user", "now"}
	if _, err := c.CheckExpr(r); err == nil {
		t.Fatal("未声明 input 应报错")
	}
	// objects: "*" 的 when：self 结构未知
	r = dsl.ExprRequest{Expr: "self.anything == 1", Kind: dsl.ExprPermissionWhen, Result: "bool",
		Vars: []string{"self", "user", "now", "input"}}
	if _, err := c.CheckExpr(r); err != nil {
		t.Fatal(err)
	}
	// 能力审批的步骤条件：没有 self
	r = dsl.ExprRequest{Expr: "self.x == 1", Kind: dsl.ExprStepWhen, Result: "bool", Vars: []string{"user", "now"}}
	if _, err := c.CheckExpr(r); err == nil {
		t.Fatal("没有 self 时应报错")
	}
	r.Expr = "'admin' in user.roles"
	if _, err := c.CheckExpr(r); err != nil {
		t.Fatal(err)
	}
}

func TestExprCheckerTranslatable(t *testing.T) {
	c := newChecker()
	self := oppSelf(t)
	r := dsl.ExprRequest{Expr: "self.stage == 'won' && self.reviewer == user.id", Kind: dsl.ExprRowFilter, Result: "bool",
		Translatable: true, Vars: []string{"self", "user", "now"}, Self: self}
	if _, err := c.CheckExpr(r); err != nil {
		t.Fatal(err)
	}
	r.Expr = "self.watchers.all(x, x != '')"
	if _, err := c.CheckExpr(r); err == nil {
		t.Fatal("不可翻译的表达式应报错")
	}
	r.Translatable = false
	if _, err := c.CheckExpr(r); err != nil {
		t.Fatalf("不要求翻译时应通过：%v", err)
	}
	// 汇总过滤：child
	child := dsl.RecordFields(fixtureApp(t, nil).Object("opportunity"))
	r = dsl.ExprRequest{Expr: "child.won == true && child.amount > 10.0", Kind: dsl.ExprRollupFilter, Result: "bool",
		Translatable: true, Vars: []string{"child"}, Child: child}
	info, err := c.CheckExpr(r)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(info.Vars, []string{"child"}) {
		t.Fatalf("Vars = %v", info.Vars)
	}
	r.Expr = "child.won == true && user.id != ''"
	if _, err := c.CheckExpr(r); err == nil {
		t.Fatal("汇总过滤不能使用 user")
	}
}

func TestExprCheckerNoEngine(t *testing.T) {
	if _, err := (ExprChecker{}).CheckExpr(dsl.ExprRequest{Expr: "true", Result: "bool"}); err == nil {
		t.Fatal("未设置 Engine 应报错")
	}
}

func TestToCheckerRequest(t *testing.T) {
	r := toCheckerRequest(dsl.ExprRequest{Expr: "self.a", Kind: dsl.ExprRowFilter, Result: "bool", Translatable: true,
		Vars: []string{"self"}, Self: map[string]dsl.Field{"a": {Type: "string", Logical: "uuid", MaxLength: 3, MaxItems: 4}},
		SelfType: "int", SelfLogical: "integer", SelfMaxLength: 5, SelfMaxItems: 6, OptionalOldSelf: true,
		Input: map[string]dsl.Field{}})
	if r.Expr != "self.a" || r.Kind != string(dsl.ExprRowFilter) || r.Result != "bool" || !r.Translatable || len(r.Vars) != 1 ||
		r.SelfType != "int" || r.SelfLogical != "integer" || r.SelfMaxLength != 5 || r.SelfMaxItems != 6 || !r.OptionalOldSelf {
		t.Fatalf("字段拷贝: %+v", r)
	}
	if f := r.Self["a"]; f.Type != "string" || f.Logical != "uuid" || f.MaxLength != 3 || f.MaxItems != 4 {
		t.Fatalf("Self 字段: %+v", f)
	}
	if r.Input == nil || len(r.Input) != 0 {
		t.Fatal("空 map 保持为空 map")
	}
	if r.Child != nil {
		t.Fatal("nil map 保持为 nil（与空 map 语义不同）")
	}
}

// 跨对象字段表逐字段拷贝到 checker（ADR-062），路径原样返回。
func TestExprCheckerCrossObject(t *testing.T) {
	c := newChecker()
	tgt := map[string]dsl.Field{"level": {Type: "string", Logical: "enum"}}
	info, err := c.CheckExpr(dsl.ExprRequest{Expr: "ref.customer.level == 'vip' && parent.level == 'a' && children.lines.all(l, l.level != '') && line.level != ''",
		Kind: dsl.ExprConstraint, Result: "bool", Vars: []string{"self", "ref", "parent", "children", "line"}, Self: tgt,
		Ref: map[string]map[string]dsl.Field{"customer": tgt}, Parent: tgt, Children: map[string]map[string]dsl.Field{"lines": tgt},
		ChildrenMax: map[string]int{"lines": 10}, Line: tgt})
	if err != nil {
		t.Fatal(err)
	}
	if got := info.RefPaths["customer"]; !slices.Equal(got, []string{"level"}) || !slices.Equal(info.ChildPaths["lines"], []string{"level"}) {
		t.Fatalf("%v %v", info.RefPaths, info.ChildPaths)
	}
}
