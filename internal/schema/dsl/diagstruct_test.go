package dsl

import (
	"encoding/json"
	"strings"
	"testing"
)

// 结构化诊断（ADR-510）：资源 ID、资源内行号、实际值、可选值、最接近的建议与可直接套用的修复操作；
// 旧字段不变（新增字段在 JSON 中省略空值）。
func TestStructuredDiagnostics(t *testing.T) {
	src := replace(fullApp()+extraKinds, "sort: [{field: updated_at", "sort: [{field: updatd_at")
	src = replace(src, "        roles: [sales]\n", "        roles: [salse]\n")
	r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}})
	var sortD, roleD *Diagnostic
	for i, d := range r.Diagnostics.Errors() {
		switch d.Path {
		case "/spec/sort/0/field":
			sortD = &r.Diagnostics.Errors()[i]
		case "/spec/stateMachine/transitions/0/roles/0":
			roleD = &r.Diagnostics.Errors()[i]
		}
	}
	if sortD == nil || roleD == nil {
		t.Fatalf("缺少诊断：\n%s", r.Diagnostics.Error())
	}
	if sortD.Actual != `"updatd_at"` || sortD.Suggestion != "updated_at" || !contains(sortD.Allowed, "updated_at") {
		t.Fatalf("排序字段诊断 = %+v", sortD)
	}
	if len(sortD.Fix) != 1 || sortD.Fix[0].Op != "replace" || sortD.Fix[0].Path != "/spec/sort/0/field" || sortD.Fix[0].Value != "updated_at" {
		t.Fatalf("修复操作 = %+v", sortD.Fix)
	}
	if roleD.Suggestion != "sales" || roleD.Rule == "" {
		t.Fatalf("角色诊断 = %+v", roleD)
	}
	if sortD.ResourceLine <= 0 || sortD.ResourceLine >= sortD.Line || sortD.ResourceID != "" && !strings.HasPrefix(sortD.ResourceID, "viw_") {
		t.Fatalf("资源内行号 / 资源 ID = %d / %q（全局行 %d）", sortD.ResourceLine, sortD.ResourceID, sortD.Line)
	}
	// 没有接近的候选时不给建议与修复。
	r = validate(t, replace(fullApp()+extraKinds, "sort: [{field: updated_at", "sort: [{field: zzzzzzzz"), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	for _, d := range r.Diagnostics.Errors() {
		if d.Path == "/spec/sort/0/field" && (d.Suggestion != "" || len(d.Fix) > 0 || len(d.Allowed) == 0) {
			t.Fatalf("远离候选时不应建议：%+v", d)
		}
	}
	// JSON 中旧字段照旧，空的新字段省略。
	b, _ := json.Marshal(Diagnostic{Severity: SeverityError, Code: "x", Doc: -1, Message: "m"})
	if string(b) != `{"severity":"error","step":0,"code":"x","doc":-1,"path":"","message":"m"}` {
		t.Fatalf("JSON = %s", b)
	}
}
