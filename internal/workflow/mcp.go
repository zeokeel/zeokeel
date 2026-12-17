package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/open-workflow-specification/sdk-go/v4/model"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// MCPCall 是流程 call: mcp 的一次调用（第 10.14.7 节）。
type MCPCall struct {
	Endpoint       string            // transport.http.endpoint
	Headers        map[string]string // 平台不允许在 DSL 中声明（凭据只来自外部服务登记），恒为空
	Method         string            // tools/call | tools/list
	Parameters     json.RawMessage   // 求值后的 parameters
	IdempotencyKey string            // 第 11.4.2 节按任务实例生成的幂等键
}

// MCPCaller 调用已登记的外部 MCP 服务（internal/federation.Service 实现、cmd/zeokeel 注入）。
type MCPCaller interface {
	CallMCP(ctx context.Context, p *contract.Principal, call MCPCall) (*contract.Result, error)
}

// checkMCPCall 编译期检查 call: mcp：只支持 tools/call、tools/list 与 HTTP 传输，不允许 headers；
// run-as: system 的流程不能调用外部工具（第 10.14 节）。
func checkMCPCall(t *model.CallMCP, runAs string) error {
	if runAs == RunAsSystem {
		return fmt.Errorf("run-as: system 的流程不能使用 call: mcp（system 用户不能调用外部工具）")
	}
	if t.With.Method != "tools/call" && t.With.Method != "tools/list" {
		return fmt.Errorf("call: mcp 只支持 tools/call 与 tools/list")
	}
	tr := t.With.Transport
	if tr == nil || tr.HTTP == nil || tr.Stdio != nil || tr.HTTP.Endpoint == nil {
		return fmt.Errorf("call: mcp 只支持 transport.http")
	}
	if len(tr.HTTP.Headers) > 0 {
		return fmt.Errorf("call: mcp 不允许声明 headers（凭据来自外部服务登记）")
	}
	return nil
}

// mcpHost 是 call: mcp 需要的宿主能力（flowHostImpl 实现）。
type mcpHost interface {
	callMCP(ctx context.Context, c MCPCall) (any, error)
}

func (m *machine) execMCP(ctx context.Context, item *model.TaskItem, t *model.CallMCP, ptr string, tin any, task map[string]any, started time.Time) (runOutcome, bool) {
	h, ok := m.host.(mcpHost)
	if !ok {
		return m.fault(ctx, errorFromCall(contract.Errorf(contract.CodeUnavailable, "MCP 调用不可用")), ptr, "call", tin, started)
	}
	ep, ferr := m.evalValue(ctx, endpointSource(t.With.Transport.HTTP.Endpoint), tin, task)
	if ferr != nil {
		return m.fault(ctx, ferr, ptr, "call", tin, started)
	}
	es, _ := ep.(string)
	var params any = map[string]any{}
	if t.With.Parameters != nil {
		v, ferr := m.evalValue(ctx, t.With.Parameters.GetValue(), tin, task)
		if ferr != nil {
			return m.fault(ctx, ferr, ptr, "call", tin, started)
		}
		params = v
	}
	raw, _ := json.Marshal(params)
	out, err := h.callMCP(ctx, MCPCall{Endpoint: es, Method: t.With.Method, Parameters: raw,
		IdempotencyKey: IdempotencyKey(m.instanceID, ptr, m.forPath(), m.attempt())})
	if err != nil {
		return m.fault(ctx, errorFromCall(err), ptr, "call", tin, started)
	}
	return m.complete(ctx, item, ptr, "call", tin, normalizeJSON(out), started, item.GetBase().Then)
}

func (h *flowHostImpl) callMCP(ctx context.Context, c MCPCall) (any, error) {
	if h.e.d.MCP == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "外部 MCP 调用未启用")
	}
	if h.principal.UserID == contract.SystemUserID {
		return nil, contract.Errorf(contract.CodeForbidden, "system 用户不能调用外部工具")
	}
	if h.queryOnly && c.Method == "tools/call" {
		return nil, contract.Errorf(contract.CodeForbidden, "query 动作不能调用外部工具")
	}
	if h.principal.Env.IsTest() { // 测试环境：不调用外部工具，记录并返回模拟结果（第 6.20.4 节）
		target := stripQuery(c.Endpoint)
		var tool struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(c.Parameters, &tool) == nil && tool.Name != "" {
			target += "#" + tool.Name
		}
		if err := h.e.intercept(ctx, nil, h.app, Effect{Kind: EffectMCP, Source: strings.TrimPrefix(h.principal.ClientID, "workflow:"),
			Target: target, Summary: map[string]any{"method": c.Method}}); err != nil {
			return nil, err
		}
		return interceptedResult(), nil
	}
	res, err := h.e.d.MCP.CallMCP(contract.WithChainDepth(ctx, h.depth+1), h.principal, c)
	if err != nil {
		return nil, err
	}
	return res.Value, nil
}
