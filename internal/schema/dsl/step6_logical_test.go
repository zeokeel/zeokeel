package dsl

import (
	"strings"
	"testing"
)

// Field.Logical 携带逻辑类型（区分 uuid / ref / user、multiref / multifile），与 checker.Field 对应；
// 字段级规则带上 SelfLogical / SelfMaxLength / SelfMaxItems。
func TestStep6LogicalTypes(t *testing.T) {
	var calls []ExprRequest
	src := replace(m1App+celObject, "      owner2: {type: string, format: uuid, title: 负责人2, x-zeokeel-type: user}",
		"      owner2: {type: string, format: uuid, title: 负责人2, x-zeokeel-type: user}\n"+
			"      tags: {type: array, title: 标签, maxItems: 5, items: {type: string, enum: [x, y]}, x-zeokeel-type: multienum, x-zeokeel-validations: [{rule: \"size(self) < 9\", message: m}]}")
	r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{calls: &calls}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	var formula, tagRule, nameRule *ExprRequest
	for i, c := range calls {
		switch {
		case c.Kind == ExprFormula:
			formula = &calls[i]
		case c.Expr == "size(self) < 9":
			tagRule = &calls[i]
		case c.Expr == "size(self) > 1":
			nameRule = &calls[i]
		}
	}
	if formula == nil || formula.Self["owner2"].Logical != "user" || formula.Self["amount"].Logical != "money" || formula.Self["tags"].Logical != "multienum" {
		t.Fatalf("formula self = %+v", formula)
	}
	if tagRule == nil || tagRule.SelfLogical != "multienum" || tagRule.SelfMaxItems != 5 || tagRule.SelfType != "list(string)" {
		t.Fatalf("字段级规则 = %+v", tagRule)
	}
	if nameRule == nil || nameRule.SelfLogical != "text" || nameRule.SelfMaxLength != 100 {
		t.Fatalf("字段级规则 = %+v", nameRule)
	}
}

// 作用于多个对象（含 "*"）的行级 filter：对每个目标对象分别做可翻译检查（第 8.6 节）。
func TestStep6RowFilterPerObject(t *testing.T) {
	var calls []ExprRequest
	src := replace(m1App+celObject, "    - objects: [deal]\n      actions: [read]\n      rows: [{filter: \"self.stage == 'a'\"}]",
		"    - objects: [\"*\"]\n      actions: [read]\n      rows: [{filter: \"has(self.name)\"}]")
	r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{calls: &calls}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	seen := map[string]bool{}
	for _, c := range calls {
		if c.Kind == ExprRowFilter {
			if c.Self == nil {
				t.Fatal("每个目标对象的 self 都应给出字段")
			}
			_, deal := c.Self["total"]
			_, opp := c.Self["quantity"]
			_, cust := c.Self["level"]
			seen["deal"] = seen["deal"] || deal
			seen["opportunity"] = seen["opportunity"] || opp
			seen["customer"] = seen["customer"] || cust
		}
	}
	if len(seen) != 3 || !seen["deal"] || !seen["opportunity"] || !seen["customer"] {
		t.Fatalf("应对 3 个对象分别检查: %v", seen)
	}
	// 任一对象上不可翻译即报错，消息指明对象。
	bad := replace(src, `rows: [{filter: "has(self.name)"}]`, `rows: [{filter: "has(self.name) && matches"}]`)
	r = validate(t, bad, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 6, CodeExpr, "/spec/permissions/0/rows/0/filter", "对象 customer")
	if n := strings.Count(r.Diagnostics.Error(), "/spec/permissions/0/rows/0/filter"); n != 3 {
		t.Fatalf("每个对象一条: %d\n%s", n, r.Diagnostics.Error())
	}
}

// 作用于多个对象的 when：对每个目标对象分别检查（when 引用某个对象没有的字段时，发布时编译权限才失败，应用无法上线）。
func TestStep6PermissionWhenPerObject(t *testing.T) {
	var calls []ExprRequest
	src := replace(m1App+celObject, "    - objects: [deal]\n      actions: [read]\n      rows: [{filter: \"self.stage == 'a'\"}]",
		"    - objects: [\"*\"]\n      actions: [update]\n      when: \"has(self.name)\"")
	r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{calls: &calls}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	seen := map[string]bool{}
	for _, c := range calls {
		if c.Kind == ExprPermissionWhen {
			if c.Self == nil {
				t.Fatal("每个目标对象的 self 都应给出字段")
			}
			_, deal := c.Self["total"]
			_, opp := c.Self["quantity"]
			_, cust := c.Self["level"]
			seen["deal"] = seen["deal"] || deal
			seen["opportunity"] = seen["opportunity"] || opp
			seen["customer"] = seen["customer"] || cust
		}
	}
	if len(seen) != 3 || !seen["deal"] || !seen["opportunity"] || !seen["customer"] {
		t.Fatalf("应对 3 个对象分别检查: %v", seen)
	}
	bad := replace(src, `when: "has(self.name)"`, `when: "has(self.name) && ERR"`)
	r = validate(t, bad, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 6, CodeExpr, "/spec/permissions/0/when", "对象 customer")
}
