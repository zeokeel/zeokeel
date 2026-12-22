package dsl

import (
	"encoding/json"
	"testing"
)

// argsCatalog 在 fakeCatalog 的基础上带 inputSchema。
type argsCatalog map[string]CapabilityInfo

func (c argsCatalog) CapabilityInfo(id string) (CapabilityInfo, bool) {
	i, ok := c[id]
	return i, ok
}

const notifySchema = `{"type":"object","properties":{"toUsers":{"type":"array","items":{"type":"string"}},` +
	`"toRole":{"type":"string","pattern":"^[a-z][a-z0-9_]*$"},"title":{"type":"string","maxLength":10},"body":{"type":"string"}},` +
	`"required":["title"],"additionalProperties":false}`

const querySchema = `{"type":"object","properties":{"limit":{"type":"integer","minimum":1,"maximum":200},` +
	`"filter":{"type":"object"},"fields":{"type":"array","items":{"type":"string","enum":["id","name"]}}},"additionalProperties":false}`

var argsTestCatalog = argsCatalog{
	"platform.notification.send": {Kind: "mutation", Idempotent: true, MCP: true, Input: json.RawMessage(notifySchema)},
	"hr.leave.query":             {Kind: "query", MCP: true, Input: json.RawMessage(querySchema)},
	"hr.leave.create":            {Kind: "mutation", Idempotent: true, MCP: true}, // 没有 inputSchema：不检查参数
}

func flowArgsApp(capability, args string) string {
	return m3App() + `---
apiVersion: zeokeel.com/v1
kind: Workflow
metadata: {name: notify, title: 通知, annotations: {zeokeel.com/run-as: initiator}}
spec:
  document: {dsl: '1.1.0', namespace: crm, name: notify, version: '1.0.0'}
  evaluate: {language: cel}
  do:
    - a:
        call: zeokeel:1.0.0@default
        with:
          capability: ` + capability + `
          args: ` + args + `
`
}

// ADR-505：流程调用的参数在保存时按目标能力的 inputSchema 检查；字面量按类型、范围、枚举、未知键与必填检查，
// 整值是 ${ … } 的节点留到运行时；拿不到 inputSchema 时不检查（兼容没有提供定义的目录）。
func TestStep5WorkflowCallArgs(t *testing.T) {
	opts := Options{Features: FeaturesAll, Expr: fakeExpr{}, Capabilities: argsTestCatalog}
	ok := []struct{ cap, args string }{
		{"hr.leave.query", `{limit: 200, fields: [id, name]}`},
		{"hr.leave.query", `{limit: "${ input.n }"}`},             // 表达式：运行时检查
		{"hr.leave.query", `"${ {'limit': 500} }"`},               // 整个 args 是表达式
		{"platform.notification.send", `{title: "${ input.t }"}`}, // 必填键在场即可
		{"hr.leave.create", `{anything: 1}`},                      // 没有 inputSchema
	}
	for _, c := range ok {
		if r := validate(t, flowArgsApp(c.cap, c.args), opts); !r.OK() {
			t.Errorf("%s %s 应通过：%s", c.cap, c.args, r.Diagnostics.Error())
		}
	}
	bad := []struct{ cap, args, path, msg string }{
		{"hr.leave.query", `{limit: 500}`, "/spec/do/0/a/with/args/limit", "200"},
		{"hr.leave.query", `{fields: [id, nmae]}`, "/spec/do/0/a/with/args/fields/1", "name"},
		{"hr.leave.query", `{limt: 5}`, "/spec/do/0/a/with/args", "limt"},
		{"platform.notification.send", `{body: hi}`, "/spec/do/0/a/with/args", "title"},
		{"platform.notification.send", `{title: 很长很长很长很长很长很长很长}`, "/spec/do/0/a/with/args/title", "10"},
		{"platform.notification.send", `{title: t, toRole: Sales}`, "/spec/do/0/a/with/args/toRole", ""},
	}
	for _, c := range bad {
		t.Run(c.args, func(t *testing.T) {
			r := validate(t, flowArgsApp(c.cap, c.args), opts)
			expectDiag(t, r, 5, CodeCallArgs, c.path, c.msg)
		})
	}
}

// 本应用能力的 inputSchema 由 Options.OwnCapabilities 按草稿给出（与运行时注册的定义同源）。
func TestStep5WorkflowCallArgsOwnApp(t *testing.T) {
	own := func(*App) map[string]json.RawMessage {
		return map[string]json.RawMessage{"crm.opportunity.query": json.RawMessage(querySchema)}
	}
	src := replace(flowArgsApp("crm.opportunity.query", `{limit: 500}`), "zeokeel.com/run-as: initiator", "zeokeel.com/run-as: system")
	r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}, OwnCapabilities: own})
	expectDiag(t, r, 5, CodeCallArgs, "/spec/do/0/a/with/args/limit", "200")
	// 没有提供本应用定义时照旧不检查参数。
	if r := validate(t, src, Options{Features: FeaturesAll, Expr: fakeExpr{}}); !r.OK() {
		t.Fatal(r.Diagnostics.Error())
	}
}
