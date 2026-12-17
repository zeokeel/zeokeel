package workflow

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type fakeMCP struct {
	mu    sync.Mutex
	calls []MCPCall
	ps    []contract.Principal
	err   error
}

func (f *fakeMCP) CallMCP(_ context.Context, p *contract.Principal, c MCPCall) (*contract.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c)
	f.ps = append(f.ps, *p)
	if f.err != nil {
		return nil, f.err
	}
	return &contract.Result{Value: map[string]any{"echo": c.Method}}, nil
}

func initiatorWf(name, id, spec string) string {
	return `{"apiVersion":"paas.example.com/v1","kind":"Workflow","metadata":{"name":"` + name + `","id":"` + id +
		`","annotations":{"paas.example.com/run-as":"initiator"}},"spec":` + spec + `}`
}

func mcpTask(method, params string) string {
	if params != "" {
		params = `"parameters": ` + params + `, `
	}
	return `[{"m": {"call": "mcp", "with": {"method": "` + method + `", ` + params +
		`"transport": {"http": {"endpoint": "https://m.example.com/mcp"}}}}}]`
}

func runMCPAction(t *testing.T, te *testEnv, do string) (*contract.Result, *contract.Principal, error) {
	t.Helper()
	te.publish(t, 1, actionResource("a", "act_a", `{"kind":"mutation","run":{"workflow":"w"}}`),
		initiatorWf("w", "flw_w", flowSpec(te.app, "", do)))
	caller := &contract.Principal{UserID: uuid.New(), Channel: contract.ChannelUI}
	res, err := te.e.RunAction(context.Background(), te.app, "a", &contract.Call{Principal: caller, Args: json.RawMessage(`{"q":"x"}`), RequestID: "r1"})
	return res, caller, err
}

// 第 10.14.7 节：call: mcp 经注入的 MCPCaller 以流程身份调用；幂等键按任务实例生成（第 11.4.2 节）。
func TestCallMCPToolsCall(t *testing.T) {
	te := newTestEnv(t)
	mc := &fakeMCP{}
	te.deps.MCP = mc
	te.rebuild(t)
	res, caller, err := runMCPAction(t, te, mcpTask("tools/call", `{"name": "search", "arguments": {"q": "${ input.q }"}}`))
	if err != nil || res.Value.(map[string]any)["echo"] != "tools/call" {
		t.Fatal(res, err)
	}
	if len(mc.calls) != 1 {
		t.Fatal(mc.calls)
	}
	c := mc.calls[0]
	var params map[string]any
	json.Unmarshal(c.Parameters, &params)
	if c.Endpoint != "https://m.example.com/mcp" || c.Method != "tools/call" || params["name"] != "search" || params["arguments"].(map[string]any)["q"] != "x" {
		t.Fatalf("%+v %s", c, c.Parameters)
	}
	in := te.instances(t)[0]
	if c.IdempotencyKey != IdempotencyKey(in.ID, "/do/0/m", "", 1) {
		t.Fatalf("幂等键: %s", c.IdempotencyKey)
	}
	if p := mc.ps[0]; p.UserID != caller.UserID || p.Channel != contract.ChannelWorkflow {
		t.Fatalf("%+v", p)
	}
}

func TestCallMCPErrorsAndUnavailable(t *testing.T) {
	te := newTestEnv(t)
	_, _, err := runMCPAction(t, te, mcpTask("tools/list", ""))
	if contract.AsError(err) == nil {
		t.Fatal("未注入 MCPCaller 时应失败")
	}
	te2 := newTestEnv(t)
	mc := &fakeMCP{err: contract.Errorf(contract.CodeNotFound, "工具不存在")}
	te2.deps.MCP = mc
	te2.rebuild(t)
	_, _, err = runMCPAction(t, te2, `[{"t": {"try": `+mcpTask("tools/call", `{"name": "nope"}`)+`,
	  "catch": {"errors": {"with": {"status": 404}}, "do": [{"c": {"set": {"caught": true}}}]}}}]`)
	if err != nil {
		t.Fatalf("not_found 可被 try 捕获: %v", err)
	}
}

func TestCompileCallMCP(t *testing.T) {
	compile := func(do string) error {
		_, err := CompileWorkflow(WorkflowResource{ID: "w", Name: "w", Spec: []byte(flowSpec("crm", "", do)),
			Annotations: map[string]string{"paas.example.com/run-as": "initiator"}}, testEngine, nil, "paas.example.com")
		return err
	}
	if err := compile(mcpTask("tools/list", "")); err != nil {
		t.Fatal(err)
	}
	if err := compile(mcpTask("prompts/list", "")); err == nil {
		t.Fatal("只支持 tools/call 与 tools/list")
	}
	if err := compile(`[{"m": {"call": "mcp", "with": {"method": "tools/list", "transport": {"http": {"endpoint": "https://m/mcp", "headers": {"A": "b"}}}}}}]`); err == nil {
		t.Fatal("不允许 headers")
	}
	if err := compile(`[{"m": {"call": "mcp", "with": {"method": "tools/list", "transport": {"stdio": {"command": "x"}}}}}]`); err == nil {
		t.Fatal("不支持 stdio")
	}
}
