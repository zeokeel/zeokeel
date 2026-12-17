package checker

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/expr"
)

// dealFields 与 dsl.RecordFields 的形式一致：CEL 类型名（系统列 + 字段）。
func dealFields() map[string]Field {
	return map[string]Field{
		"id": {Type: "string"}, "owner_id": {Type: "string"}, "created_by": {Type: "string"},
		"created_at": {Type: "timestamp"}, "row_version": {Type: "int"},
		"name":       {Type: "string", MaxLength: 100},
		"amount":     {Type: "double"},
		"qty":        {Type: "int"},
		"ok":         {Type: "bool"},
		"tags":       {Type: "list(string)", MaxItems: 10},
		"bigtags":    {Type: "list(string)"},
		"close_date": {Type: "timestamp", Logical: "date"},
		"assignee":   {Type: "string", Logical: "user"},
		"files":      {Type: "list(string)", Logical: "multifile"},
		"meta":       {Type: "map"},
	}
}

var recVars = []string{"self", "user", "now"}

func newChecker() *Checker { return New(expr.NewEngine(expr.EngineOptions{})) }

func TestCheckOK(t *testing.T) {
	c := newChecker()
	cases := []struct {
		name string
		req  Request
		vars []string
	}{
		{"公式 double", Request{Expr: "self.amount * 2.0", Kind: KindFormula, Result: "double", Vars: recVars, Self: dealFields()}, []string{"self"}},
		{"公式 timestamp", Request{Expr: "addDays(self.close_date, 1)", Kind: KindFormula, Result: "timestamp", Vars: recVars, Self: dealFields()}, []string{"self"}},
		{"公式 int", Request{Expr: "size(self.tags)", Kind: KindFormula, Result: "int", Vars: recVars, Self: dealFields()}, []string{"self"}},
		{"公式 list", Request{Expr: "self.tags", Kind: KindFormula, Result: "list(string)", Vars: recVars, Self: dealFields()}, []string{"self"}},
		{"公式 map", Request{Expr: "self.meta", Kind: KindFormula, Result: "map", Vars: recVars, Self: dealFields()}, []string{"self"}},
		{"对象级规则 oldSelf", Request{Expr: "self.qty >= oldSelf.qty", Kind: KindValidation, Result: "bool",
			Vars: []string{"self", "oldSelf", "user", "now"}, Self: dealFields()}, []string{"oldSelf", "self"}},
		{"optionalOldSelf", Request{Expr: "!oldSelf.hasValue() || self.qty >= oldSelf.value().qty", Kind: KindValidation, Result: "bool",
			Vars: []string{"self", "oldSelf", "user", "now"}, Self: dealFields(), OptionalOldSelf: true}, []string{"oldSelf", "self"}},
		{"字段级规则", Request{Expr: "self > 0.0 && user.hasRole('x')", Kind: KindValidation, Result: "bool",
			Vars: []string{"self", "oldSelf", "user", "now"}, SelfType: "double"}, []string{"self", "user"}},
		{"字段级规则 optional", Request{Expr: "!oldSelf.hasValue() || self.all(t, t in oldSelf.value())", Kind: KindValidation, Result: "bool",
			Vars: []string{"self", "oldSelf", "user", "now"}, SelfType: "list(string)", SelfMaxItems: 20, OptionalOldSelf: true}, []string{"oldSelf", "self"}},
		{"messageExpression", Request{Expr: "'数量 ' + string(self.qty)", Kind: KindMessageExpression, Result: "string",
			Vars: []string{"self", "oldSelf", "user", "now"}, Self: dealFields()}, []string{"self"}},
		{"守卫 input", Request{Expr: "has(input.reason) && self.ok", Kind: KindGuard, Result: "bool",
			Vars: []string{"self", "user", "now", "input"}, Self: dealFields(), Input: map[string]Field{"reason": {Type: "string"}}}, []string{"input", "self"}},
		{"行级条件", Request{Expr: "self.owner_id == user.id || isSubordinateOf(self.owner_id, user.id) || self.close_date < today()",
			Kind: KindRowFilter, Result: "bool", Translatable: true, Vars: recVars, Self: dealFields()}, []string{"self", "user"}},
		{"行级条件 逻辑类型", Request{Expr: "inDepartment(self.assignee, user.departments[0]) || self.assignee in self.tags",
			Kind: KindPermissionWhen, Result: "bool", Vars: recVars, Self: dealFields()}, []string{"self", "user"}},
		{"汇总过滤", Request{Expr: "child.amount > 0.0 && !has(child.created_by)", Kind: KindRollupFilter, Result: "bool",
			Translatable: true, Vars: []string{"child"}, Child: dealFields()}, []string{"child"}},
		{"审批人", Request{Expr: "[self.owner_id]", Kind: KindAssigneeList, Result: "list(string)", Vars: recVars, Self: dealFields()}, []string{"self"}},
		{"审批人 无记录", Request{Expr: "user.id", Kind: KindAssigneeUser, Result: "string", Vars: []string{"user", "now"}}, []string{"user"}},
		{"表单条件", Request{Expr: "has(self.name) && size(self.name) > 0", Kind: KindFormCondition, Result: "bool",
			Vars: []string{"self", "user"}, Self: dealFields()}, []string{"self"}},
		{"self 结构未知", Request{Expr: "self.anything == 1", Kind: KindPermissionWhen, Result: "bool", Vars: recVars}, []string{"self"}},
		{"宏变量不计入", Request{Expr: "self.tags.exists(t, t == 'a')", Kind: KindGuard, Result: "bool", Vars: recVars, Self: dealFields()}, []string{"self"}},
		{"流程变量", Request{Expr: "context.n + input.n > 1", Kind: "workflow", Result: "bool", Vars: []string{"input", "context", "user", "now"}}, []string{"context", "input"}},
		{"记录结构未知时跳过列检查", Request{Expr: "self.x == 1", Kind: KindRowFilter, Result: "bool", Translatable: true, Vars: recVars}, []string{"self"}},
		{"结果 dyn", Request{Expr: "self.meta.k", Kind: KindFormula, Result: "dyn", Vars: recVars, Self: dealFields()}, []string{"self"}},
	}
	for _, tc := range cases {
		info, err := c.Check(tc.req)
		if err != nil {
			t.Errorf("%s：%v", tc.name, err)
			continue
		}
		if !reflect.DeepEqual(info.Vars, tc.vars) {
			t.Errorf("%s：Vars %v，期望 %v", tc.name, info.Vars, tc.vars)
		}
	}
}

func TestCheckErrors(t *testing.T) {
	c := newChecker()
	cases := []struct {
		name string
		req  Request
		msg  string
	}{
		{"语法错误", Request{Expr: "self.qty >", Kind: KindGuard, Result: "bool", Vars: recVars, Self: dealFields()}, "语法错误"},
		{"未知字段", Request{Expr: "self.nope > 1", Kind: KindGuard, Result: "bool", Vars: recVars, Self: dealFields()}, "nope"},
		{"未声明 input", Request{Expr: "input.x == 1", Kind: KindRowFilter, Result: "bool", Vars: recVars, Self: dealFields()}, "input"},
		{"未声明 oldSelf", Request{Expr: "oldSelf.qty > 1", Kind: KindFormula, Result: "bool", Vars: recVars, Self: dealFields()}, "oldSelf"},
		{"未声明 self", Request{Expr: "self.qty > 1", Kind: KindAssigneeUser, Result: "bool", Vars: []string{"user", "now"}}, "self"},
		{"结果类型", Request{Expr: "self.qty", Kind: KindGuard, Result: "bool", Vars: recVars, Self: dealFields()}, "期望 bool"},
		{"公式结果类型", Request{Expr: "self.name", Kind: KindFormula, Result: "double", Vars: recVars, Self: dealFields()}, "期望 double"},
		{"成本", Request{Expr: "self.bigtags.all(x, self.bigtags.all(y, x == y))", Kind: KindGuard, Result: "bool", Vars: recVars, Self: dealFields()}, "成本"},
		{"字段级成本", Request{Expr: "self.all(x, self.all(y, x == y))", Kind: KindValidation, Result: "bool",
			Vars: []string{"self", "oldSelf", "user", "now"}, SelfType: "list(string)"}, "成本"},
		{"不可翻译", Request{Expr: "self.tags.exists(t, t == 'a')", Kind: KindRowFilter, Result: "bool", Translatable: true, Vars: recVars, Self: dealFields()}, "可翻译子集"},
		{"不可翻译 multifile", Request{Expr: "size(self.files) > 0", Kind: KindRowFilter, Result: "bool", Translatable: true, Vars: recVars, Self: dealFields()}, "multifile"},
		{"汇总过滤 user", Request{Expr: "child.owner_id == user.id", Kind: KindRollupFilter, Result: "bool", Translatable: true,
			Vars: []string{"child", "user"}, Child: dealFields()}, "汇总过滤"},
		{"ext.Strings 未启用", Request{Expr: "self.name.upperAscii() == 'A'", Kind: KindGuard, Result: "bool", Vars: recVars, Self: dealFields()}, "upperAscii"},
		{"未知结果类型", Request{Expr: "1", Kind: KindFormula, Result: "bytes", Vars: recVars}, "bytes"},
		{"未知字段类型", Request{Expr: "true", Kind: KindGuard, Result: "bool", Vars: recVars, Self: map[string]Field{"x": {Type: "bytes"}}}, "bytes"},
		{"长度", Request{Expr: "true" + strings.Repeat(" ", 2045), Kind: KindGuard, Result: "bool", Vars: recVars}, "2048"},
	}
	for _, tc := range cases {
		_, err := c.Check(tc.req)
		if err == nil {
			t.Errorf("%s：期望错误", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), tc.msg) {
			t.Errorf("%s：错误 %q 不含 %q", tc.name, err, tc.msg)
		}
	}
	// 编译与翻译错误是 *expr.CompileError（带位置）
	_, err := c.Check(Request{Expr: "self.qty >", Kind: KindGuard, Result: "bool", Vars: recVars, Self: dealFields()})
	var ce *expr.CompileError
	if !errors.As(err, &ce) {
		t.Fatalf("期望 *expr.CompileError，得到 %T", err)
	}
}

// 跨对象变量（ADR-062）：ref / parent / children / line 按请求中的字段表声明，Info 返回引用路径。
func TestCheckCrossObject(t *testing.T) {
	c := newChecker()
	prod := map[string]Field{"id": {Type: "string"}, "status": {Type: "string", Logical: "enum"}, "price": {Type: "double", Logical: "money"}}
	r := Request{Expr: "self.amount <= ref.customer.price && parent.qty > 0 && children.lines.all(l, l.qty > 0) && line.qty > 0",
		Kind: KindValidation, Result: "bool", Vars: []string{"self", "user", "now", "ref", "parent", "children", "line"},
		Self: dealFields(), Ref: map[string]map[string]Field{"customer": prod}, Parent: dealFields(),
		Children: map[string]map[string]Field{"lines": dealFields()}, ChildrenMax: map[string]int{"lines": 50}, Line: dealFields()}
	info, err := c.Check(r)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(info.RefPaths, map[string][]string{"customer": {"price"}, "parent": {"qty"}}) ||
		!reflect.DeepEqual(info.ChildPaths, map[string][]string{"lines": {"qty"}}) {
		t.Errorf("路径：%v %v", info.RefPaths, info.ChildPaths)
	}
	// 位置不允许时（Vars 不含 ref）即使给了字段表也不声明
	r.Vars = recVars
	r.Expr = "ref.customer.price > 0.0"
	if _, err := c.Check(r); err == nil || !strings.Contains(err.Error(), "未声明的标识符 'ref'") {
		t.Errorf("应拒绝 ref：%v", err)
	}
	// 目标字段不存在
	r.Vars = []string{"self", "ref"}
	r.Expr = "ref.customer.nope > 0.0"
	if _, err := c.Check(r); err == nil || !strings.Contains(err.Error(), "未定义的字段 'nope'") {
		t.Errorf("应报未定义字段：%v", err)
	}
}
