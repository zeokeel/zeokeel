package dsl

import "testing"

// 第 18 章 M5 中影响 DSL 的功能：外部对象（external 注解）与流程 call: mcp。M4 不支持，M5 起支持。
func TestFeaturesM5(t *testing.T) {
	mcp := replace(m3App(), "        set: {a: 1}", "        call: mcp\n        with: {method: tools/call, transport: {http: {endpoint: 'https://mcp.example.com/mcp'}}}")
	r := validate(t, mcp, Options{Features: FeaturesM4, Expr: fakeExpr{}})
	expectDiag(t, r, 3, CodeUnsupported, "/spec/do/0/step1/call", "M5")
	if r := validate(t, mcp, Options{Features: FeaturesM5, Expr: fakeExpr{}}); !r.OK() {
		t.Fatalf("M5 应支持 call: mcp：%s", r.Diagnostics.Error())
	}

	src := []byte(extApp + extObject("", ""))
	r = ValidateSource(src, Options{APIGroup: ExampleAPIGroup, Features: FeaturesM4})
	expectDiag(t, r, 5, CodeUnsupported, "/metadata/annotations", "M5")
	if r := ValidateSource(src, Options{APIGroup: ExampleAPIGroup, Features: FeaturesM5}); !r.OK() {
		t.Fatalf("M5 应支持外部对象：%s", r.Diagnostics.Error())
	}
}
