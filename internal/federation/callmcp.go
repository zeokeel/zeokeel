package federation

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// MCPCall 是流程 call: mcp 任务的参数（Open Workflow 1.0.2+ 的 with，规格第 10.14.7 节）。
type MCPCall struct {
	// Endpoint 是 with.transport.http.endpoint；stdio 传输时为空（不支持）。
	Endpoint string
	// Headers 是 with.transport.http.headers；必须为空（凭据只来自每用户外部授权）。
	Headers map[string]string
	// Method 是 with.method：只支持 tools/call、tools/list。
	Method string
	// Parameters 是 with.parameters（已求值）：tools/call 为 {name, arguments}。
	Parameters json.RawMessage
	// IdempotencyKey 是第 11.4.2 节的步骤幂等键；只用于 mutation 工具。
	IdempotencyKey string
}

// normalizeEndpoint 规范化端点：协议与主机小写、去掉片段与路径末尾的 /。
func normalizeEndpoint(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", false
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Fragment, u.RawFragment = "", ""
	u.Path = strings.TrimSuffix(u.Path, "/")
	u.RawPath = ""
	return u.String(), true
}

// CallMCP 执行流程的 call: mcp（规格第 10.14.7 节）：只能调用已登记且 active 的 mcp 服务；
// tools/call 解析为 platform.ext.* 能力并经注入的 contract.Invoker 以 p 的身份走完整调用管道。
// 由 workflow 经 workflow.MCPCaller 接口调用（cmd/zeokeel 注入）。
func (s *Service) CallMCP(ctx context.Context, p *contract.Principal, call MCPCall) (*contract.Result, error) {
	if len(call.Headers) > 0 {
		return nil, contract.Errorf(contract.CodeInvalidInput, "call: mcp 不允许设置 headers：外部凭据来自用户的外部授权")
	}
	if call.Method != "tools/call" && call.Method != "tools/list" {
		return nil, contract.Errorf(contract.CodeInvalidInput, "call: mcp 只支持 tools/call 与 tools/list，不支持 %q", call.Method)
	}
	ep, ok := normalizeEndpoint(call.Endpoint)
	if !ok {
		return nil, contract.Errorf(contract.CodeInvalidInput, "call: mcp 只支持 HTTP 传输，endpoint 必须是已登记的外部 MCP 服务地址")
	}
	srv, tools, err := s.mcpServerByEndpoint(ctx, ep)
	if err != nil {
		return nil, err
	}
	if call.Method == "tools/list" {
		type item struct {
			Name        string          `json:"name"`
			Title       string          `json:"title,omitempty"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
		}
		items := make([]item, 0, len(tools))
		for _, t := range tools {
			items = append(items, item{Name: t.Approved.Name, Title: t.Approved.Title, Description: t.Approved.Description, InputSchema: t.Approved.InputSchema})
		}
		return &contract.Result{Value: map[string]any{"tools": items}}, nil
	}
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(call.Parameters, &params); err != nil || params.Name == "" {
		return nil, contract.Errorf(contract.CodeInvalidInput, "tools/call 的 parameters 必须是 {name, arguments}")
	}
	var tool *toolRow
	for i := range tools {
		if tools[i].Name == params.Name {
			tool = &tools[i]
		}
	}
	if tool == nil {
		return nil, contract.Errorf(contract.CodeNotFound, "外部工具 %q 不存在或未批准", params.Name)
	}
	args := map[string]json.RawMessage{}
	if len(params.Arguments) > 0 && string(params.Arguments) != "null" {
		if err := json.Unmarshal(params.Arguments, &args); err != nil {
			return nil, contract.Errorf(contract.CodeInvalidInput, "tools/call 的 arguments 必须是对象")
		}
	}
	if tool.Approved.Kind() != contract.KindQuery && call.IdempotencyKey != "" {
		k, _ := json.Marshal(call.IdempotencyKey)
		args[idemKey] = k
	}
	raw, _ := json.Marshal(args)
	inv := s.getInvoker()
	if inv == nil {
		return nil, errors.New("federation: 未注入 Invoker")
	}
	return inv.Invoke(ctx, p, CapabilityID(srv.Prefix, tool.Key), raw)
}

// mcpServerByEndpoint 按规范化的端点查找 active 的 mcp 服务及其已启用的工具。
func (s *Service) mcpServerByEndpoint(ctx context.Context, ep string) (serverRef, []toolRow, error) {
	var srv serverRef
	var tools []toolRow
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: store.SystemSession(""), ReadOnly: true},
		func(ctx context.Context, tx pgx.Tx) error {
			servers, by, err := enabledTools(ctx, tx)
			if err != nil {
				return err
			}
			for _, x := range servers {
				if n, ok := normalizeEndpoint(x.URL); ok && n == ep && x.Kind == KindMCP {
					srv, tools = x, by[x.ID]
					return nil
				}
			}
			return contract.Errorf(contract.CodeInvalidInput, "endpoint 不是已登记且启用的外部 MCP 服务")
		})
	return srv, tools, err
}
