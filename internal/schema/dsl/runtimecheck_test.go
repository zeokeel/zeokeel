package dsl

import "testing"

// 第 8 步：前 7 步都通过后，用服务端运行时的编译器编译草稿；编译器报告的问题按资源定位成错误（ADR-508）。
func TestRuntimeCheckStep(t *testing.T) {
	var got *App
	opts := Options{Features: FeaturesAll, Expr: fakeExpr{}, Runtime: func(a *App) []RuntimeIssue {
		got = a
		return []RuntimeIssue{{Kind: KindObject, Name: "opportunity", Message: "编译物理模型失败"}, {Message: "流程定义无效"}}
	}}
	r := validate(t, m1App, opts)
	if got == nil || got.Object("opportunity") == nil {
		t.Fatal("第 8 步应收到类型化的应用")
	}
	if r.OK() || r.LastStep != 8 {
		t.Fatalf("应在第 8 步失败：LastStep=%d %s", r.LastStep, r.Diagnostics.Error())
	}
	expectDiag(t, r, 8, CodeRuntimeCompile, "", "编译物理模型失败")
	var obj, app bool
	for _, d := range r.Diagnostics.Errors() {
		switch {
		case d.Kind == KindObject && d.Name == "opportunity" && d.Line > 0:
			obj = true
		case d.Kind == KindApplication && d.Message != "":
			app = true
		}
	}
	if !obj || !app {
		t.Fatalf("问题应定位到对应资源，没有资源的落到 Application：%s", r.Diagnostics.Error())
	}
	// 前面的步骤有错误时不运行第 8 步。
	got = nil
	validate(t, replace(m1App, "titleField: name", "titleField: nope"), opts)
	if got != nil {
		t.Fatal("前面有错误时不应运行第 8 步")
	}
}
