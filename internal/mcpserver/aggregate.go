package mcpserver

import (
	"context"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// aggregatePath 是聚合端点（P2，规格第 10.10.2 节）。
const aggregatePath = "/mcp"

func (h *Handler) aggregateEndpoint() endpointInfo {
	return endpointInfo{
		path:      aggregatePath,
		resource:  h.base + aggregatePath,
		prm:       h.base + "/.well-known/oauth-protected-resource" + aggregatePath,
		baseScope: "platform:read",
	}
}

// serveAggregate：Bearer 认证（受众 /mcp）→ 用户可访问的应用 → 逐个取端点视图并合并为目录 → SDK。
// 目录工具 catalog_search / describe 只需有效令牌；catalog_invoke 在 handler 中检查目标能力的 scope，
// 因此这里不做 scope 中间件检查，也不提供 Tasks 扩展。
func (h *Handler) serveAggregate(w http.ResponseWriter, r *http.Request) {
	p, ok := h.authenticate(w, r, h.aggregateEndpoint())
	if !ok {
		return
	}
	ts, err := h.aggregateToolset(r.Context(), p)
	if err != nil {
		writeError(w, contract.AsError(err))
		return
	}
	rc := &requestCtx{principal: p, view: &EndpointView{}, tools: ts, aggregate: true}
	h.sdk.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestCtxKey{}, rc)))
}

// aggregateToolset 合并平台端点与每个可访问应用端点的目录（各自按 hidden、阶段、用户角色筛选）。
// 目录名称为能力 ID；未声明 scope 的能力取所属端点的基础读 scope；不附 app:// 资源 URI。
func (h *Handler) aggregateToolset(ctx context.Context, p *contract.Principal) (*toolset, error) {
	apps, err := h.opts.Apps.MCPApps(ctx, p)
	if err != nil {
		return nil, err
	}
	ts := &toolset{
		direct:      map[string]*ToolSpec{},
		catalog:     map[string]*ToolSpec{},
		byCap:       map[string]*ToolSpec{},
		objects:     map[string]*ObjectSpec{},
		progressive: true,
		origins:     map[string]toolOrigin{},
	}
	for _, app := range append([]string{""}, apps...) {
		v, err := h.opts.Registry.Endpoint(ctx, p, app)
		if err != nil {
			if contract.AsError(err).Code == contract.CodeNotFound {
				continue
			}
			return nil, err
		}
		if v.Stage == StageOff {
			continue
		}
		vv := *v
		vv.Objects = nil // 聚合端点没有资源
		sub := buildToolset(&vv, app, h.endpoint(app).baseScope)
		for _, n := range sub.order {
			src := sub.catalog[n]
			if _, dup := ts.catalog[src.CapabilityID]; dup || src.CapabilityID == "" {
				continue
			}
			t := *src
			t.Scopes = scopesOf(src, sub.baseScope)
			t.Name = src.CapabilityID
			ts.catalog[t.Name] = &t
			ts.byCap[t.CapabilityID] = &t
			ts.order = append(ts.order, t.Name)
			ts.origins[t.Name] = toolOrigin{app: app, snapshot: v.SnapshotNo}
		}
	}
	return ts, nil
}

// buildAggregateServer 构建聚合端点的 *mcp.Server：固定只有三个目录工具，工具列表不变化（listChanged = false），
// 不注册资源与提示词。handler 在调用时从 ctx 取本次请求的目录。
func (h *Handler) buildAggregateServer() *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "zeokeel", Version: h.opts.Version}, &mcp.ServerOptions{
		Logger: h.opts.Logger,
		Capabilities: &mcp.ServerCapabilities{
			Tools: &mcp.ToolCapabilities{},
			Extensions: map[string]any{
				"io.modelcontextprotocol/oauth-client-credentials": map[string]any{}, // 第 9.3.2 节
			},
		},
		SetCacheable: setCacheable,
	})
	for _, t := range catalogTools() {
		s.AddTool(t, h.catalogHandler(t.Name))
	}
	return s
}
