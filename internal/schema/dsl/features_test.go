package dsl

import (
	"os"
	"strings"
	"testing"
)

// m3App 是 M3 范围内合法的应用：状态机、审批、动作、脚本、流程、表单、看板视图、导航、汇总（不含 search）。
func m3App() string {
	src := replace(fullApp()+extraKinds, "  search: {fields: [name]}\n", "")
	return replace(src, "      won: {type: boolean, title: 已赢单, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E417}",
		"      won: {type: string, title: 合计, readOnly: true, x-zeokeel-type: money, x-zeokeel-rollup: {relation: lines, aggregate: sum, field: subtotal}}")
}

// 里程碑功能集（第 18 章）：后一个里程碑支持前一个里程碑支持的全部功能。
func TestFeaturePresetsMonotonic(t *testing.T) {
	seq := []*Features{FeaturesM1, FeaturesM2, FeaturesM3, FeaturesM4, FeaturesM5, FeaturesAll}
	for i := 1; i < len(seq); i++ {
		prev, cur := seq[i-1], seq[i]
		for k := range prev.Kinds {
			if !cur.Kinds[k] {
				t.Errorf("%s 不支持 %s 支持的 kind %s", cur.Name, prev.Name, k)
			}
		}
		for lt := range prev.LogicalTypes {
			if !cur.LogicalTypes[lt] {
				t.Errorf("%s 不支持 %s 支持的类型 %s", cur.Name, prev.Name, lt)
			}
		}
		for k := range cur.Unsupported {
			if prev.Unsupported[k] == "" {
				t.Errorf("%s 不支持 %s 已支持的功能 %s", cur.Name, prev.Name, k)
			}
		}
	}
	for _, f := range seq {
		for k := range f.Unsupported {
			if !contains(FeatureKeys, k) {
				t.Errorf("%s: 未登记的功能键 %s", f.Name, k)
			}
		}
	}
	for _, k := range FeatureKeys {
		if FeaturesM1.Unsupported[k] == "" {
			t.Errorf("M1 应不支持 %s", k)
		}
	}
	for k := range documentFeatures {
		if FeaturesM4.Unsupported[k] != "M5" {
			t.Errorf("M4 应不支持单据引擎功能 %s", k)
		}
	}
	if len(FeaturesM4.Unsupported) != 3+len(documentFeatures)+len(orgFeatures) || FeaturesM4.Unsupported[FeatureEncrypted] != "M5" || FeaturesM4.Unsupported[FeatureExternal] != "M5" ||
		FeaturesM4.Unsupported[FeatureWorkflowMCP] != "M5" || len(FeaturesM4.Kinds) != len(AllKinds) || len(FeaturesM4.LogicalTypes) != len(AllLogicalTypes) {
		t.Errorf("M4 应只缺 M5 的功能（加密字段、外部对象、call: mcp、单据引擎、按部门授权）: %v", FeaturesM4.Unsupported)
	}
	if len(FeaturesM5.Unsupported) != 0 || len(FeaturesM5.Kinds) != len(AllKinds) || len(FeaturesM5.LogicalTypes) != len(AllLogicalTypes) {
		t.Errorf("M5 应支持完整规格: %v", FeaturesM5.Unsupported)
	}
}

func TestFeaturesM2(t *testing.T) {
	f := FeaturesM2
	for _, k := range []Kind{KindForm, KindView, KindNavigation} {
		if !f.Kinds[k] {
			t.Errorf("M2 应支持 %s", k)
		}
	}
	for _, k := range []Kind{KindWorkflow, KindApproval, KindAction, KindScript, KindPrompt, KindConnector} {
		if f.Kinds[k] {
			t.Errorf("M2 不应支持 %s", k)
		}
	}
	if len(f.LogicalTypes) != len(AllLogicalTypes) {
		t.Error("M2 支持全部逻辑类型")
	}
	want := map[string]string{FeatureRollup: "M3", FeatureSensitive: "M3", FeatureRoleAppActions: "M3", FeatureViewTypePrefix + "kanban": "M3",
		FeatureViewTypePrefix + "calendar": "M3", FeatureViewTypePrefix + "dashboard": "M4", FeatureSearch: "M4", FeatureAppWebhooks: "M4"}
	for k, m := range want {
		if f.Unsupported[k] != m {
			t.Errorf("M2 %s = %q，期望 %q", k, f.Unsupported[k], m)
		}
	}
	for _, k := range []string{FeatureStateMachine, FeatureFormula, FeatureValidations, FeatureFile, FeatureRoleRowFilter, FeatureTransitionAction} {
		if f.Unsupported[k] != "" {
			t.Errorf("M2 应支持 %s", k)
		}
	}
	// 状态机 + 公式在 M2 中合法；汇总报 "计划于 M3"。
	r := validate(t, fullApp(), Options{Features: f, Expr: fakeExpr{}})
	expectDiag(t, r, 2, CodeUnsupported, "/kind", "Approval")
	r = validate(t, replace(m1App, "  indexes:\n", "  stateMachine: {field: stage, initial: lead}\n  indexes:\n"), Options{Features: f, Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	r = validate(t, replace(m1App, "  indexes:\n", "  search: {fields: [name]}\n  indexes:\n"), Options{Features: f})
	expectDiag(t, r, 3, CodeUnsupported, "/spec/search", "M4")
}

func TestFeaturesM3(t *testing.T) {
	r := validate(t, m3App(), Options{Features: FeaturesM3, Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	cases := []struct{ old, new, path, msg string }{
		{"        set: {a: 1}", "        fork: {branches: [{b: {set: {a: 1}}}]}", "/spec/do/0/step1/fork", "M4"},
		{"        set: {a: 1}", "        call: http\n        with: {method: get, endpoint: x}", "/spec/do/0/step1/call", "M4"},
		{"        set: {a: 1}", "        run: {script: {code: x}}", "/spec/do/0/step1/run/script", "M4"},
		{"        set: {a: 1}", "        run: {workflow: {name: x}}", "/spec/do/0/step1/run/workflow", "M4"},
		{"  object: opportunity\n  steps:", "  object: opportunity\n  timeout: {after: 48h, action: remind}\n  steps:", "/spec/timeout", "M4"},
		{"  type: kanban\n  kanban: {groupBy: stage, card: [name, amount, owner_id]}", "  type: dashboard\n  dashboard: {widgets: [{type: metric, title: 数, aggregate: {}}]}", "/spec/type", "M4"},
	}
	for _, c := range cases {
		r := validate(t, replace(m3App(), c.old, c.new), Options{Features: FeaturesM3, Expr: fakeExpr{}})
		expectDiag(t, r, 3, CodeUnsupported, c.path, c.msg)
	}
	r = validate(t, m3App()+`---
apiVersion: paas.example.com/v1
kind: Prompt
metadata: {name: weekly, title: 周报}
spec:
  messages: [{role: user, text: 写周报}]
`, Options{Features: FeaturesM3})
	expectDiag(t, r, 2, CodeUnsupported, "/kind", "Prompt")
	// M4 全部支持。
	r = validate(t, replace(m3App(), "        set: {a: 1}", "        fork: {branches: [{b: {set: {a: 1}}}]}"), Options{Features: FeaturesM4, Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
}

// 第 18 章 M5 一节须列出 M5 起才支持的单据引擎与组织功能键（与 FeaturesM4.Unsupported 一致）。
func TestRoadmapListsM5FeatureKeys(t *testing.T) {
	b, err := os.ReadFile("../../../docs/spec/18-roadmap.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	start := strings.Index(doc, "## M5 ")
	end := strings.Index(doc[start+1:], "\n## ")
	if start < 0 || end < 0 {
		t.Fatal("找不到第 18 章 M5 一节")
	}
	m5 := doc[start : start+1+end]
	for _, set := range []map[string]string{documentFeatures, orgFeatures} {
		for k := range set {
			if !strings.Contains(m5, "`"+k+"`") {
				t.Errorf("第 18 章 M5 未列出功能键 `%s`", k)
			}
		}
	}
}
