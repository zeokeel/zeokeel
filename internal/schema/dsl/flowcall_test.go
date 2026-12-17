package dsl

import (
	"fmt"
	"testing"
)

// fakeCatalog 是测试用的能力目录。
type fakeCatalog map[string]CapabilityInfo

func (c fakeCatalog) CapabilityInfo(id string) (CapabilityInfo, bool) {
	i, ok := c[id]
	return i, ok
}

var testCatalog = fakeCatalog{
	"platform.notification.send": {Kind: "mutation", Idempotent: true, MCP: true},
	"platform.user.list":         {Kind: "query", MCP: true},
	"hr.leave.create":            {Kind: "mutation", Idempotent: true, MCP: true},
	"hr.leave.query":             {Kind: "query", MCP: true},
	"hr.secret_op":               {Kind: "mutation", Idempotent: true, MCP: false},
	"hr.legacy":                  {Kind: "mutation", Idempotent: false, MCP: true},
}

func flowApp(capability, runAs string) string {
	ann := ""
	if runAs != "" {
		ann = ", annotations: {paas.example.com/run-as: " + runAs + "}"
	}
	return replace(m3App(), "metadata: {name: sync_flow, title: 同步}", "metadata: {name: sync_flow, title: 同步"+ann+"}") + `---
apiVersion: paas.example.com/v1
kind: Workflow
metadata: {name: notify` + ann + `, title: 通知}
spec:
  document: {dsl: '1.1.0', namespace: crm, name: notify, version: '1.0.0'}
  evaluate: {language: cel}
  do:
    - a:
        call: zeokeel:1.0.0@default
        with: {capability: ` + capability + `, args: {}}
`
}

// 第 5.16 节第 5 步：流程调用的能力存在、MCP 暴露、Kind = query 或 Idempotent；run-as: system 只能调用本应用能力与
// platform.notification.send（第 5.7、11.4.2 节）。
func TestStep5WorkflowCalls(t *testing.T) {
	ok := []struct{ cap, runAs string }{
		{"crm.opportunity.query", ""},
		{"crm.opportunity.create", "system"},
		{"crm.opportunity.win", ""},
		{"crm.opportunity.calc", ""}, // 对象级动作
		{"platform.notification.send", ""},
		{"hr.leave.create", "initiator"},
		{"platform.user.list", "initiator"},
		{"\"${ input.cap }\"", ""}, // 运行时计算的能力 ID 不做静态检查
	}
	for _, c := range ok {
		r := validate(t, flowApp(c.cap, c.runAs), Options{Features: FeaturesAll, Expr: fakeExpr{}, Capabilities: testCatalog})
		if !r.OK() {
			t.Errorf("%s/%s: %s", c.cap, c.runAs, r.Diagnostics.Error())
		}
	}
	bad := []struct{ cap, runAs, msg string }{
		{"crm.opportunity.fly", "", "不存在"},
		{"crm.secret.set", "", "MCP"}, // hidden
		{"hr.nope", "initiator", "不存在"},
		{"hr.secret_op", "initiator", "MCP"},
		{"hr.legacy", "initiator", "Idempotent"},
		{"hr.leave.create", "", "system"},
		{"hr.leave.query", "system", "system"},
		{"platform.user.list", "", "system"},
	}
	for i, c := range bad {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			r := validate(t, flowApp(c.cap, c.runAs), Options{Features: FeaturesAll, Expr: fakeExpr{}, Capabilities: testCatalog})
			expectDiag(t, r, 5, CodeReference, "/spec/do/0/a/with/capability", c.msg)
		})
	}
	// 没有能力目录时只检查本应用能力与 system 边界。
	r := validate(t, flowApp("hr.leave.query", "initiator"), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	if !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
	// 简写 call: zeokeel 同样检查。
	r = validate(t, replace(flowApp("crm.opportunity.fly", ""), "call: zeokeel:1.0.0@default", "call: zeokeel"), Options{Features: FeaturesAll, Expr: fakeExpr{}})
	expectDiag(t, r, 5, CodeReference, "/spec/do/0/a/with/capability", "不存在")
}
