package dsl

import (
	"fmt"
	"strings"
	"testing"
)

// 级联选择（x-zeokeel-ref.match，第 5.5.3 节，ADR-051）的夹具：联系人属于客户，商机的联系人按商机的客户筛选。
const contactObj = `---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: contact, title: 联系人}
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 姓名}
      customer:
        type: string
        format: uuid
        title: 客户
        x-zeokeel-ref: {object: customer}
      tags: {type: array, title: 标签, x-zeokeel-type: multienum, items: {type: string, enum: [a, b]}}
      level: {type: string, title: 等级, enum: [A, B]}
`

const oppContact = `      contact:
        type: string
        format: uuid
        title: 联系人
        x-zeokeel-ref:
          object: contact
          match: {customer: customer}
`

func matchApp() string {
	return replace(m1App, "  indexes:\n    - id: idx_01JF8Z6X3T8ZK4MNT9Q2W7E420", oppContact+"  indexes:\n    - id: idx_01JF8Z6X3T8ZK4MNT9Q2W7E420") + contactObj
}

func TestRefMatchValid(t *testing.T) {
	r := validate(t, matchApp(), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	f := r.App.Object("opportunity").Field("contact")
	if f == nil || f.XRef == nil || f.XRef.Match["customer"] != "customer" {
		t.Fatalf("match 未解析：%+v", f)
	}
}

func TestRefMatchInvalid(t *testing.T) {
	const ptr = "/spec/schema/properties/contact/x-zeokeel-ref/match/"
	cases := []struct {
		match, path, msg string
	}{
		{"{nope: customer}", ptr + "nope", "nope"},
		{"{customer: nope}", ptr + "customer", "nope"},
		{"{customer: name}", ptr + "customer", "类型"},
		{"{customer: contact}", ptr + "customer", "自身"},
		{"{tags: name}", ptr + "tags", "不能用于级联"},
		{"{owner_id: sales}", ptr + "owner_id", "owner_id"},
	}
	for i, c := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			src := replace(matchApp(), "match: {customer: customer}", "match: "+c.match)
			r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}})
			expectDiag(t, r, 5, CodeReference, c.path, c.msg)
		})
	}
	// 同为枚举的字段可以匹配
	r := validate(t, replace(matchApp(), "match: {customer: customer}", "match: {level: stage}"), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	// 引用不同对象的 ref 不能匹配
	src := replace(matchApp(), "      level: {type: string, title: 等级, enum: [A, B]}\n",
		"      level: {type: string, title: 等级, enum: [A, B]}\n      peer: {type: string, format: uuid, title: 同事, x-zeokeel-ref: {object: contact}}\n")
	r = validate(t, replace(src, "match: {customer: customer}", "match: {peer: customer}"), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 5, CodeReference, ptr+"peer", "同一个对象")
}

func TestRefMatchCrossApp(t *testing.T) {
	src := replace(matchApp(), "          object: contact\n          match:", "          object: contact\n          app: other\n          match:")
	r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 5, CodeReference, "/spec/schema/properties/contact/x-zeokeel-ref/match", "跨应用")
}

// 字段的多语言显示名（x-zeokeel-titles，ADR-052）。
func TestFieldTitles(t *testing.T) {
	src := replace(m1App, "      rate: {type: number, title: 比率,", "      rate: {type: number, title: 比率, x-zeokeel-titles: {en-US: Rate},")
	r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	if got := r.App.Object("opportunity").Field("rate").XTitles["en-US"]; got != "Rate" {
		t.Fatalf("x-zeokeel-titles = %q", got)
	}
	bad := replace(m1App, "      rate: {type: number, title: 比率,", "      rate: {type: number, title: 比率, x-zeokeel-titles: {en-US: 1},")
	if r := validate(t, bad, Options{Features: FeaturesAll, Expr: fakeExpr{}}); r.OK() {
		t.Fatal("x-zeokeel-titles 的值必须是字符串")
	}
}

// Action.spec.ui（ADR-050）。
func TestActionUI(t *testing.T) {
	base := fullApp() + extraKinds
	ok := replace(base, "  kind: query\n  run: {script: pricing}", "  kind: query\n  ui: {confirmText: 确定要重新计算吗？, bulk: true}\n  run: {script: pricing}")
	r := validate(t, ok, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	var calc *Action
	for _, a := range r.App.Actions {
		if a.Metadata.Name == "calc" {
			calc = a
		}
	}
	if calc == nil || calc.Spec.UI == nil || !calc.Spec.UI.Bulk || calc.Spec.UI.ConfirmText == "" {
		t.Fatalf("ui 未解析：%+v", calc)
	}
	// 应用级动作不能 bulk
	bad := replace(base, "  confirm: approval\n  run: {workflow: sync_flow}", "  confirm: approval\n  ui: {bulk: true}\n  run: {workflow: sync_flow}")
	r = validate(t, bad, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 5, CodeReference, "/spec/ui/bulk", "对象级")
	// 确认文案最长 200 字
	long := replace(base, "  kind: query\n  run: {script: pricing}", fmt.Sprintf("  kind: query\n  ui: {confirmText: %q}\n  run: {script: pricing}", strings.Repeat("长", 201)))
	if r := validate(t, long, Options{Features: FeaturesAll, Expr: fakeExpr{}}); r.OK() {
		t.Fatal("confirmText 超过 200 字应校验失败")
	}
}
