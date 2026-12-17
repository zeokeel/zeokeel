package mcpserver

import (
	"context"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// MCP Apps（规格第 12.8 节，M5）：扩展 io.modelcontextprotocol/ui。go-sdk v1.9.1 没有专门的 API，
// 用通用原语实现：capabilities.extensions 声明、工具 _meta.ui.resourceUri、ui:// 资源。
const (
	extUI      = "io.modelcontextprotocol/ui"
	mimeMCPApp = "text/html;profile=mcp-app"
)

// UIPageSource 提供 UI 资源 ui://<app>/<name> 的 HTML：由 packages/renderer 构建的独立页面，
// 不嵌入记录数据和令牌（数据通过宿主转发的工具调用获取）。name 为工具名。由 cmd/zeokeel 注入。
type UIPageSource interface {
	UIPage(ctx context.Context, app, name string) (string, error)
}

func uiURI(app, tool string) string { return "ui://" + app + "/" + tool }

// providesUI 判断能力是否提供 UI 资源：create、update、流转、<app>.approval.decide，
// 且在当前 MCP 阶段与第 10.6.2 节下不需要人工确认。
func providesUI(t *ToolSpec, app string, v *EndpointView) bool {
	decide := t.CapabilityID == app+".approval.decide"
	switch {
	case decide:
		if !v.ApprovalDecideNoConfirm { // 条件 4
			return false
		}
	case t.Verb == contract.VerbCreate, t.Verb == contract.VerbUpdate, t.Verb == contract.VerbTransition:
	default:
		return false
	}
	if t.Confirm == contract.ConfirmHuman { // 条件 1
		return false
	}
	if v.Stage == StageWriteConfirm && t.Kind != contract.KindQuery { // 条件 2
		return false
	}
	if t.Verb == contract.VerbDelete || t.Risk >= contract.RiskHigh { // 条件 3
		return false
	}
	return true
}

// uiTools 返回本次请求中带 UI 引用的直接工具名（客户端声明了扩展且配置了页面源时）。
func (h *Handler) uiTools(rc *requestCtx) map[string]bool {
	out := map[string]bool{}
	if !rc.ui || h.opts.UIPages == nil || rc.app == "" {
		return out
	}
	for name, t := range rc.tools.direct {
		if providesUI(t, rc.app, rc.view) {
			out[name] = true
		}
	}
	return out
}

func (h *Handler) addUIResources(s *mcp.Server, rc *requestCtx, ui map[string]bool) {
	for _, name := range rc.tools.order {
		if !ui[name] {
			continue
		}
		t := rc.tools.direct[name]
		s.AddResource(&mcp.Resource{URI: uiURI(rc.app, name), Name: name + "_ui", Title: t.Title, MIMEType: mimeMCPApp},
			h.uiHandler(name))
	}
}

func (h *Handler) uiHandler(name string) mcp.ResourceHandler {
	return func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		rc, ok := requestFrom(ctx)
		if !ok {
			return nil, errNoRequest
		}
		if !h.uiTools(rc)[name] {
			return nil, mcp.ResourceNotFoundError(req.Params.URI)
		}
		html, err := h.opts.UIPages.UIPage(ctx, rc.app, name)
		if err != nil {
			e := contract.AsError(err)
			data, _ := json.Marshal(e)
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: e.Message, Data: data}
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, MIMEType: mimeMCPApp, Text: html}}}, nil
	}
}

// clientDeclaresUI 读取请求 _meta 中的 clientCapabilities.extensions（第 10.10.1 节：按请求读取）。
func clientDeclaresUI(meta map[string]json.RawMessage) bool {
	var caps struct {
		Extensions map[string]json.RawMessage `json:"extensions"`
	}
	if raw, ok := meta["io.modelcontextprotocol/clientCapabilities"]; !ok || json.Unmarshal(raw, &caps) != nil {
		return false
	}
	_, ok := caps.Extensions[extUI]
	return ok
}
