package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeokeel/zeokeel/internal/contract"
)

const (
	searchDefaultLimit = 10
	searchMaxLimit     = 20
	describeMaxNames   = 10
	summaryMaxRunes    = 200
)

// catalogHandler 实现三个目录工具（规格第 10.9.1 节）。
func (h *Handler) catalogHandler(name string) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		rc, ok := requestFrom(ctx)
		if !ok {
			return nil, errNoRequest
		}
		switch name {
		case toolCatalogSearch:
			return h.catalogSearch(rc, req.Params.Arguments), nil
		case toolCatalogDescribe:
			return h.catalogDescribe(rc, req.Params.Arguments), nil
		default:
			return h.catalogInvoke(ctx, rc, req)
		}
	}
}

func invalidInput(format string, a ...any) *mcp.CallToolResult {
	return errorResult(contract.Errorf(contract.CodeInvalidInput, format, a...))
}

type searchHit struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
	Kind    string `json:"kind"`
	Risk    string `json:"risk"`
}

func (h *Handler) catalogSearch(rc *requestCtx, raw json.RawMessage) *mcp.CallToolResult {
	var in struct {
		Query string `json:"query"`
		Limit *int   `json:"limit"`
	}
	if err := json.Unmarshal(orEmpty(raw), &in); err != nil {
		return invalidInput("参数格式错误：%v", err)
	}
	limit := searchDefaultLimit
	if in.Limit != nil {
		if *in.Limit < 1 || *in.Limit > searchMaxLimit {
			return invalidInput("limit 必须在 1 到 %d 之间", searchMaxLimit)
		}
		limit = *in.Limit
	}
	docs := make([]searchDoc, 0, len(rc.tools.order))
	for _, n := range rc.tools.order {
		t := rc.tools.catalog[n]
		docs = append(docs, searchDoc{key: n, text: t.Name + " " + t.Title + " " + t.Description})
	}
	hits := []searchHit{}
	for _, n := range newSearchIndex(docs, h.opts.Analyzer).search(in.Query, limit) {
		t := rc.tools.catalog[n]
		hits = append(hits, searchHit{Name: t.Name, Title: t.Title, Summary: truncateRunes(t.Description, summaryMaxRunes),
			Kind: string(t.Kind), Risk: t.Risk.String()})
	}
	return mapResult(&contract.Result{Value: map[string]any{"tools": hits}}, rc.app, rc.view.SnapshotNo, h.snapshotKey)
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

type toolDefinition struct {
	Name         string               `json:"name"`
	Title        string               `json:"title,omitempty"`
	Description  string               `json:"description"`
	InputSchema  json.RawMessage      `json:"inputSchema"`
	OutputSchema json.RawMessage      `json:"outputSchema,omitempty"`
	Annotations  *mcp.ToolAnnotations `json:"annotations"`
	Kind         string               `json:"kind"`
	Risk         string               `json:"risk"`
	Confirm      string               `json:"confirm"`
	Details      json.RawMessage      `json:"details,omitempty"`
}

func (h *Handler) catalogDescribe(rc *requestCtx, raw json.RawMessage) *mcp.CallToolResult {
	var in struct {
		Names []string `json:"names"`
	}
	if err := json.Unmarshal(orEmpty(raw), &in); err != nil {
		return invalidInput("参数格式错误：%v", err)
	}
	if len(in.Names) == 0 || len(in.Names) > describeMaxNames {
		return invalidInput("names 必须包含 1 到 %d 个能力名", describeMaxNames)
	}
	defs := []toolDefinition{}
	var missing []string
	for _, n := range in.Names {
		t, ok := rc.tools.catalog[n]
		if !ok {
			missing = append(missing, n)
			continue
		}
		confirm := string(t.Confirm)
		if confirm == "" {
			confirm = string(contract.ConfirmNone)
		}
		defs = append(defs, toolDefinition{
			Name: t.Name, Title: t.Title, Description: t.Description, InputSchema: t.Input, OutputSchema: t.Output,
			Annotations: annotationsOf(t.Annotations, t.Title), Kind: string(t.Kind), Risk: t.Risk.String(),
			Confirm: confirm, Details: t.Details,
		})
	}
	out := map[string]any{"tools": defs}
	if len(missing) > 0 {
		out["notFound"] = missing
	}
	return mapResult(&contract.Result{Value: out}, rc.app, rc.view.SnapshotNo, h.snapshotKey)
}

func (h *Handler) catalogInvoke(ctx context.Context, rc *requestCtx, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var in struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(orEmpty(req.Params.Arguments), &in); err != nil {
		return invalidInput("参数格式错误：%v", err), nil
	}
	t, ok := rc.tools.catalog[in.Name]
	if !ok {
		// 未找到或未暴露（含 hidden、阶段不允许的能力）：JSON-RPC -32602（规格第 10.5 节第 ① 步）。
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf("未知工具 %q", in.Name)}
	}
	// 被调用能力的 scope 在这里检查：只能返回 isError，不会触发客户端 step-up（规格第 10.5 节）。
	if required := scopesOf(t, rc.tools.baseScope); !scopeSatisfied(rc.principal.Scopes, required) {
		w := weakestScope(required)
		return errorResult(&contract.Error{Code: contract.CodeInsufficientScope,
			Message: fmt.Sprintf("令牌的 scope 不足，调用 %s 需要 %s", t.Name, w),
			Hint:    fmt.Sprintf("请重新授权并申请 scope %s", w)}), nil
	}
	return h.invoke(ctx, rc, req, t, in.Arguments)
}

func orEmpty(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return json.RawMessage(`{}`)
	}
	return raw
}
