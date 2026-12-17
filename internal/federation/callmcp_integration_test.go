package federation

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// specInvoker 模拟 registry：按能力 ID 找到 spec 并调用 handler（去掉 idempotency_key）。
type specInvoker struct {
	f     *fixture
	calls []string
}

func (i *specInvoker) Invoke(ctx context.Context, p *contract.Principal, id string, raw json.RawMessage) (*contract.Result, error) {
	i.calls = append(i.calls, id+" "+string(raw))
	if _, ok := i.f.specByID(id); !ok {
		return nil, contract.Errorf(contract.CodeNotFound, "能力不存在")
	}
	return i.f.call(p, id, string(raw))
}

// 流程 call: mcp 只能调用已登记的 MCP 服务，经调用管道执行（规格第 10.14.7 节）。
func TestCallMCPFromWorkflow(t *testing.T) {
	f := newFixture(t)
	ext := newFakeMCP(t, objSchemaTool("get_issue", "读取工单", readOnlyAnn()), objSchemaTool("close_issue", "关闭工单", nil), objSchemaTool("secret", "未批准", nil))
	id, prefix := f.registerMCP(ext.URL())
	f.mustCall(f.admin, "platform.federation.sync", `{"id":"`+id+`"}`)
	f.mustCall(f.admin, "platform.federation.tool.approve", `{"id":"`+id+`","tools":["get_issue","close_issue"]}`)
	inv := &specInvoker{f: f}
	f.svc.SetInvoker(inv)
	p := f.user()
	p.Channel = contract.ChannelWorkflow
	ctx := context.Background()

	res, err := f.svc.CallMCP(ctx, p, MCPCall{Endpoint: ext.URL(), Method: "tools/call",
		Parameters: json.RawMessage(`{"name":"get_issue","arguments":{"id":"A-9"}}`)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Value.(extOutput).Content, "A-9") {
		t.Fatalf("%+v", res.Value)
	}
	if len(inv.calls) != 1 || !strings.HasPrefix(inv.calls[0], CapabilityID(prefix, "get_issue")+" ") {
		t.Fatalf("应经 Invoker 调用能力: %v", inv.calls)
	}

	// mutation 带幂等键。
	if _, err := f.svc.CallMCP(ctx, p, MCPCall{Endpoint: ext.URL(), Method: "tools/call", IdempotencyKey: "wf-1",
		Parameters: json.RawMessage(`{"name":"close_issue","arguments":{"id":"A-9"}}`)}); err != nil {
		t.Fatal(err)
	}
	if last := inv.calls[len(inv.calls)-1]; !strings.Contains(last, `"idempotency_key":"wf-1"`) {
		t.Fatalf("mutation 应带幂等键: %s", last)
	}
	// query 不带幂等键。
	_, _ = f.svc.CallMCP(ctx, p, MCPCall{Endpoint: ext.URL(), Method: "tools/call", IdempotencyKey: "wf-2",
		Parameters: json.RawMessage(`{"name":"get_issue","arguments":{}}`)})
	if last := inv.calls[len(inv.calls)-1]; strings.Contains(last, "idempotency_key") {
		t.Fatalf("query 不带幂等键: %s", last)
	}

	// tools/list 只返回已批准的工具。
	res, err = f.svc.CallMCP(ctx, p, MCPCall{Endpoint: ext.URL() + "#frag", Method: "tools/list"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Value)
	if !strings.Contains(string(b), "get_issue") || strings.Contains(string(b), `"secret"`) {
		t.Fatalf("tools/list: %s", b)
	}

	cases := map[string]MCPCall{
		"未登记的端点": {Endpoint: "https://other.example.com/mcp", Method: "tools/list"},
		"不支持的方法": {Endpoint: ext.URL(), Method: "prompts/list"},
		"带请求头":   {Endpoint: ext.URL(), Method: "tools/list", Headers: map[string]string{"Authorization": "Bearer x"}},
		"缺少工具名":  {Endpoint: ext.URL(), Method: "tools/call", Parameters: json.RawMessage(`{"arguments":{}}`)},
		"stdio":  {Method: "tools/list"},
	}
	for name, call := range cases {
		if _, err := f.svc.CallMCP(ctx, p, call); codeOf(err) != contract.CodeInvalidInput {
			t.Errorf("%s: 应为 invalid_input，得到 %v", name, err)
		}
	}
	if _, err := f.svc.CallMCP(ctx, p, MCPCall{Endpoint: ext.URL(), Method: "tools/call",
		Parameters: json.RawMessage(`{"name":"secret","arguments":{}}`)}); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("未批准的工具应为 not_found: %v", err)
	}
	f.mustCall(f.admin, "platform.federation.disable", `{"id":"`+id+`"}`)
	if _, err := f.svc.CallMCP(ctx, p, MCPCall{Endpoint: ext.URL(), Method: "tools/list"}); codeOf(err) != contract.CodeInvalidInput {
		t.Fatalf("停用的服务视为未登记: %v", err)
	}
}

func TestCallMCPWithoutInvoker(t *testing.T) {
	f := newFixture(t)
	ext := newFakeMCP(t, objSchemaTool("get_issue", "读取", readOnlyAnn()))
	id, _ := f.registerMCP(ext.URL())
	f.mustCall(f.admin, "platform.federation.sync", `{"id":"`+id+`"}`)
	f.mustCall(f.admin, "platform.federation.tool.approve", `{"id":"`+id+`","tools":["get_issue"]}`)
	_, err := f.svc.CallMCP(context.Background(), f.user(), MCPCall{Endpoint: ext.URL(), Method: "tools/call",
		Parameters: json.RawMessage(`{"name":"get_issue","arguments":{}}`)})
	if codeOf(err) != contract.CodeInternal {
		t.Fatalf("未注入 Invoker: %v", err)
	}
}
