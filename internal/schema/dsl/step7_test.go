package dsl

import (
	"strings"
	"testing"
)

const wonDef = "      won: {type: boolean, title: 已赢单, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E417}"

// 第 5.16 节第 7 步：公式依赖环。
func TestStep7FormulaCycle(t *testing.T) {
	src := replace(fullApp(), wonDef, `      f1: {type: integer, title: a, readOnly: true, x-zeokeel-formula: "self.f2 + 1"}
      f2: {type: integer, title: b, readOnly: true, x-zeokeel-formula: "self.f1 + self.quantity"}
      f3: {type: integer, title: c, readOnly: true, x-zeokeel-formula: "self.f2 + size('self.f3')"}`)
	r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 7, CodeDependency, "/spec/schema/properties/f1/x-zeokeel-formula", "f1 → f2 → f1")
	for _, d := range r.Diagnostics {
		if d.Path == "/spec/schema/properties/f3/x-zeokeel-formula" {
			t.Fatalf("f3 不在环上（字符串字面量中的 self.f3 不算引用）: %s", d)
		}
	}
	ok := replace(fullApp(), wonDef, `      f1: {type: integer, title: a, readOnly: true, x-zeokeel-formula: "self.f2 + 1"}
      f2: {type: integer, title: b, readOnly: true, x-zeokeel-formula: "self.quantity * 2"}`)
	if r := validate(t, ok, Options{Features: FeaturesAll, Expr: fakeExpr{}}); !r.OK() || r.LastStep != 7 {
		t.Fatalf("last=%d %s", r.LastStep, r.Diagnostics.Error())
	}
}

// 汇总依赖环（公式与汇总跨对象组成的环）与汇总层数（≤ 3）。
func TestStep7RollupCycleAndDepth(t *testing.T) {
	// opportunity.total 汇总 line.subtotal；line.subtotal 是公式，引用 line.opp_total（ref 不可跨对象读，这里用汇总回指）。
	src := replace(fullApp(), wonDef,
		`      won: {type: string, title: 合计, readOnly: true, x-zeokeel-type: money, x-zeokeel-rollup: {relation: lines, aggregate: sum, field: subtotal}}`)
	src = replace(src, "      subtotal: {type: string, title: 小计, x-zeokeel-type: money}",
		`      subtotal: {type: string, title: 小计, readOnly: true, x-zeokeel-type: money, x-zeokeel-rollup: {relation: subs, aggregate: sum, field: amount}}`)
	src = replace(src, "metadata: {name: line, title: 明细}\nspec:\n", "metadata: {name: line, title: 明细}\nspec:\n  relations:\n    subs: {object: opportunity, field: parent_line}\n")
	src = replace(src, "      quantity: {type: integer,", "      parent_line: {type: string, format: uuid, title: 父明细, x-zeokeel-ref: {object: line}}\n      quantity: {type: integer,")
	src = replace(src, "      amount: {type: string, title: 预计金额, x-zeokeel-type: money, x-zeokeel-precision: 18, x-zeokeel-scale: 2,",
		"      amount: {type: string, title: 预计金额, readOnly: true, x-zeokeel-type: money, x-zeokeel-precision: 18, x-zeokeel-scale: 2, x-zeokeel-formula: \"self.won\",")
	r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 7, CodeDependency, "", "依赖环")
}

func TestStep7RollupDepth(t *testing.T) {
	// 五个对象 a ← b ← c ← d ← e，每层汇总下一层的 s：a.s 为第 4 层汇总。
	src := m1App + chainObj("a", "b", "", "s") + chainObj("b", "c", "a_ref", "s") + chainObj("c", "d", "b_ref", "s") + chainObj("d", "e", "c_ref", "s") +
		chainObj("e", "", "d_ref", "")
	r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 7, CodeDependency, "/spec/schema/properties/s/x-zeokeel-rollup", "3 层")
	src = m1App + chainObj("b", "c", "", "s") + chainObj("c", "d", "b_ref", "s") + chainObj("d", "e", "c_ref", "s") + chainObj("e", "", "d_ref", "")
	if r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}}); !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
}

// chainObj 生成对象 name：refField 引用上一层（为空时不引用）；有 child 时 s 汇总 child.<childField>（childField 为空时 count）。
func chainObj(name, child, refField, childField string) string {
	src := "---\napiVersion: paas.example.com/v1\nkind: Object\nmetadata: {name: " + name + ", title: " + name + "}\nspec:\n"
	if child != "" {
		src += "  relations:\n    kids: {object: " + child + ", field: " + name + "_ref}\n"
	}
	src += "  titleField: n\n  schema:\n    type: object\n    properties:\n      n: {type: string, title: n}\n"
	if refField != "" {
		parent := strings.TrimSuffix(refField, "_ref")
		src += "      " + refField + ": {type: string, format: uuid, title: r, x-zeokeel-ref: {object: " + parent + "}}\n"
	}
	if child != "" {
		agg := "{relation: kids, aggregate: count}"
		if childField != "" {
			agg = "{relation: kids, aggregate: sum, field: " + childField + "}"
		}
		src += "      s: {type: integer, title: s, readOnly: true, x-zeokeel-rollup: " + agg + "}\n"
	} else {
		src += "      s: {type: integer, title: s}\n"
	}
	return src
}

// 状态机可达性：从 initial 不可达的状态给出警告（不阻止）。
func TestStep7StateMachineReachability(t *testing.T) {
	src := replace(fullApp(), "        from: [\"*\"]\n        to: lost", "        from: [won]\n        to: lead")
	r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	found := false
	for _, d := range r.Diagnostics {
		if d.Step == 7 && d.Severity == SeverityWarning && d.Code == CodeReachability && d.Path == "/spec/stateMachine" && contains2(d.Message, "lost") {
			found = true
		}
	}
	if !found {
		t.Fatalf("应警告 lost 不可达：%s", r.Diagnostics.Error())
	}
}
