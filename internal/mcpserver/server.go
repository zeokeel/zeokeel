package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/httpx"
)

// Options 配置 MCP 适配器。
type Options struct {
	PublicURL      string   // server.public_url；资源 URI 与 PRM URL 以它为基准（规格第 9.3.4 节）
	AllowedOrigins []string // server.allowed_origins
	APIGroup       string   // dsl.api_group；结果 _meta 的键前缀为其反转形式（第 5.2.4 节）
	Version        string   // 服务器版本（serverInfo）

	Tokens   contract.TokenVerifier
	Registry Registry
	// Confirmations 为空时不支持带 requestState 的重试。
	Confirmations ConfirmationStore
	// Signer 为空时不返回 MRTR 结果，确认一律降级为 isError 文本。
	Signer StateSigner
	// Analyzer 是 catalog_search 的中文分词（规格第 10.9.1 节；cmd/zeokeel 注入 *search.Segmenter）。
	// 为空时使用 Tokenizer。
	Analyzer Analyzer
	// Tokenizer 在 Analyzer 为空时用于索引与查询；也为空时使用内置的简单切分（中文单字 + 二字）。
	Tokenizer Tokenizer
	Logger    *slog.Logger
	// Jobs 为空时不提供 Tasks 扩展（第 10.10.3 节）。
	Jobs JobService
	// UIPages 为空时不提供 MCP Apps（第 12.8 节）。
	UIPages UIPageSource
	// Apps 为空时不提供聚合端点 /mcp（P2，第 10.10.2 节）。
	Apps AppLister

	ConfirmWait   time.Duration // 默认 25 秒
	ConfirmPoll   time.Duration // 默认 500 毫秒
	ProgressEvery time.Duration // 默认 5 秒
	// ServerCacheTTL / ServerCacheSize 控制按请求构建的 *mcp.Server 的缓存（默认 60 秒、1024 个）。
	ServerCacheTTL  time.Duration
	ServerCacheSize int
	Now             func() time.Time
}

// Handler 是无状态 Streamable HTTP MCP 服务，处理 /mcp/platform 与 /mcp/apps/{app}（规格第 10.10.2 节）。
type Handler struct {
	opts        Options
	base        string
	snapshotKey string
	codec       *stateCodec
	mux         *http.ServeMux
	sdk         *mcp.StreamableHTTPHandler
	servers     *serverCache
	listeners   *listenerHub
	aggServer   *mcp.Server // 聚合端点的 *mcp.Server（只有目录工具，与用户无关，构建一次）
}

// New 创建适配器。
func New(opts Options) (*Handler, error) {
	if opts.Tokens == nil || opts.Registry == nil {
		return nil, errors.New("mcpserver: Tokens 与 Registry 必须提供")
	}
	base, err := normalizeURL(opts.PublicURL)
	if err != nil {
		return nil, fmt.Errorf("mcpserver: public_url: %w", err)
	}
	origin, err := newOriginChecker(opts.PublicURL, opts.AllowedOrigins)
	if err != nil {
		return nil, fmt.Errorf("mcpserver: allowed_origins: %w", err)
	}
	if opts.ConfirmWait <= 0 {
		opts.ConfirmWait = 25 * time.Second
	}
	if opts.ConfirmPoll <= 0 {
		opts.ConfirmPoll = 500 * time.Millisecond
	}
	if opts.ProgressEvery <= 0 {
		opts.ProgressEvery = 5 * time.Second
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.ServerCacheTTL <= 0 {
		opts.ServerCacheTTL = 60 * time.Second
	}
	if opts.ServerCacheSize <= 0 {
		opts.ServerCacheSize = 1024
	}
	if opts.Tokenizer == nil {
		opts.Tokenizer = defaultTokenize
	}
	if opts.Analyzer == nil {
		opts.Analyzer = tokenizerAnalyzer{opts.Tokenizer}
	}
	if opts.Version == "" {
		opts.Version = "dev"
	}
	h := &Handler{opts: opts, base: base, snapshotKey: reverseGroup(opts.APIGroup) + "/snapshot", mux: http.NewServeMux(),
		servers: newServerCache(opts.ServerCacheTTL, opts.ServerCacheSize), listeners: newListenerHub()}
	if opts.Signer != nil {
		h.codec = &stateCodec{signer: opts.Signer}
	}
	h.sdk = mcp.NewStreamableHTTPHandler(h.getServer, &mcp.StreamableHTTPOptions{
		Stateless:                    true,
		Logger:                       opts.Logger,
		PropagateRequestCancellation: true,
		// 平台自己做 Origin 校验与 Bearer 认证；SDK 的 localhost 保护会拒绝同机反向代理转发的请求。
		DisableLocalhostProtection: true,
	})
	h.mux.Handle("/mcp/platform", origin.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.serveEndpoint(w, r, "")
	})))
	h.mux.Handle("/mcp/apps/{app}", origin.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.serveEndpoint(w, r, r.PathValue("app"))
	})))
	// v2：应用测试环境端点（第 10.10.2 节）：独立受众与 PRM，Principal.Env = test。
	h.mux.Handle("/mcp/apps/{app}/test", origin.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.serveEndpointIn(w, r, r.PathValue("app"), contract.EnvTest)
	})))
	if opts.Apps != nil {
		h.aggServer = h.buildAggregateServer()
		h.mux.Handle(aggregatePath, origin.wrap(http.HandlerFunc(h.serveAggregate)))
	}
	return h, nil
}

// ServeHTTP 实现 http.Handler。cmd/zeokeel 把 /mcp/ 前缀交给它。
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.mux.ServeHTTP(w, r) }

func (h *Handler) now() time.Time { return h.opts.Now() }

// reverseGroup 把 "paas.example.com" 反转为 "com.example.paas"。
func reverseGroup(g string) string {
	parts := strings.Split(g, ".")
	slices.Reverse(parts)
	return strings.Join(parts, ".")
}

// requestCtx 是一次请求经过认证与视图解析后的状态，供 getServer 构建按用户裁剪的 *mcp.Server。
type requestCtx struct {
	app       string
	principal *contract.Principal
	view      *EndpointView
	tools     *toolset
	ui        bool // 客户端在本次请求中声明了 io.modelcontextprotocol/ui（第 12.8 节）
	aggregate bool // 聚合端点 /mcp（第 10.10.2 节）
}

type requestCtxKey struct{}

// requestFrom 取本次请求的状态。缓存的 *mcp.Server 被多个请求共用，handler 不得捕获构建时的 requestCtx。
func requestFrom(ctx context.Context) (*requestCtx, bool) {
	rc, ok := ctx.Value(requestCtxKey{}).(*requestCtx)
	return rc, ok
}

type endpointInfo struct {
	path      string
	resource  string
	prm       string
	baseScope string
}

func (h *Handler) endpoint(app string) endpointInfo { return h.endpointIn(app, contract.EnvProd) }

// endpointIn 返回端点信息；测试环境的路径为 /mcp/apps/<app>/test，scope 同正式版。
func (h *Handler) endpointIn(app string, env contract.Env) endpointInfo {
	path, scope := "/mcp/platform", "platform:read"
	if app != "" {
		path, scope = "/mcp/apps/"+app, "app:"+app+":read"
		if env.IsTest() {
			path += "/test"
		}
	}
	return endpointInfo{
		path:      path,
		resource:  h.base + path,
		prm:       h.base + "/.well-known/oauth-protected-resource" + path,
		baseScope: scope,
	}
}

// serveEndpoint：Bearer 认证 → 端点视图 → scope 检查 → SDK（规格第 3.6 节第 1–3 步）。
func (h *Handler) serveEndpoint(w http.ResponseWriter, r *http.Request, app string) {
	h.serveEndpointIn(w, r, app, contract.EnvProd)
}

// serveEndpointIn 处理应用（环境 env）或平台端点；Principal.Env 由端点决定，不取自令牌。
func (h *Handler) serveEndpointIn(w http.ResponseWriter, r *http.Request, app string, env contract.Env) {
	ep := h.endpointIn(app, env)
	pc, ok := h.authenticate(w, r, ep)
	if !ok {
		return
	}
	pc.Env, pc.ActAs = env, "" // MCP 不支持 ZeoKeel-Act-As（第 6.20.3 节）
	view, err := h.opts.Registry.Endpoint(r.Context(), pc, app)
	if err != nil {
		writeError(w, contract.AsError(err))
		return
	}
	if view.Stage == StageOff {
		writeError(w, contract.Errorf(contract.CodeNotFound, "端点不存在"))
		return
	}
	ts := buildToolset(view, app, ep.baseScope)

	peek, err := peekRequest(r)
	if err != nil {
		writeError(w, contract.Wrap(contract.CodeInvalidInput, err, "读取请求失败"))
		return
	}
	var required [][]string
	for _, name := range peek.tools {
		if req, known := ts.requiredScopes(name); known {
			required = append(required, req)
		}
	}
	for _, uri := range peek.resources {
		if req, known := ts.resourceScopes(uri); known {
			required = append(required, req)
		}
	}
	if h.tasksEnabled(app) {
		for _, m := range peek.methods {
			if req, known := ts.taskScopes(m); known {
				required = append(required, req)
			}
		}
	}
	for _, req := range required {
		if !scopeSatisfied(pc.Scopes, req) {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer error="insufficient_scope", scope=%q, resource_metadata=%q`,
				weakestScope(req), ep.prm))
			writeError(w, contract.Errorf(contract.CodeInsufficientScope, "令牌的 scope 不足：需要 %s", weakestScope(req)))
			return
		}
	}
	rc := &requestCtx{app: app, principal: pc, view: view, tools: ts, ui: peek.ui && h.opts.UIPages != nil && app != ""}
	if h.serveTask(w, r, rc, peek.single) {
		return
	}
	h.sdk.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestCtxKey{}, rc)))
}

// authenticate 校验 Bearer 令牌（受众为端点 URL），失败时写出 401 / 5xx 并返回 false。
// 返回的 Principal 是副本，通道设为 ChannelMCP。
func (h *Handler) authenticate(w http.ResponseWriter, r *http.Request, ep endpointInfo) (*contract.Principal, bool) {
	token, ok := bearerToken(r)
	if !ok {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata=%q, scope=%q`, ep.prm, ep.baseScope))
		writeError(w, contract.Errorf(contract.CodeUnauthenticated, "需要 Bearer 令牌"))
		return nil, false
	}
	p, err := h.opts.Tokens.VerifyBearer(r.Context(), token, ep.resource)
	if err != nil {
		e := contract.AsError(err)
		if e.Code != contract.CodeInternal && e.Code != contract.CodeUnavailable {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer error="invalid_token", resource_metadata=%q, scope=%q`, ep.prm, ep.baseScope))
			e = contract.Errorf(contract.CodeUnauthenticated, "令牌无效或已过期")
		}
		writeError(w, e)
		return nil, false
	}
	pc := *p
	pc.Channel = contract.ChannelMCP
	return &pc, true
}

func bearerToken(r *http.Request) (string, bool) {
	scheme, tok, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(tok) == "" {
		return "", false
	}
	return strings.TrimSpace(tok), true
}

func writeError(w http.ResponseWriter, e *contract.Error) {
	httpx.WriteJSON(w, e.Code.HTTPStatus(), e, httpx.JSONOptions{})
}

const maxPeekBytes = mcp.DefaultMaxRequestBodyBytes

// peekedRequest 是 scope 中间件从请求体中读出的内容。
type peekedRequest struct {
	tools     []string    // tools/call 的工具名
	resources []string    // resources/read 的 URI
	ui        bool        // 客户端在请求 _meta 中声明了 io.modelcontextprotocol/ui
	methods   []string    // 全部方法名
	single    *rpcMessage // 非批量请求时的消息（Tasks 适配器使用）
}

// peekRequest 读取请求体（读取后还原），取出 tools/call 的工具名与 resources/read 的 URI。
// 2026-07-28 请求的 Mcp-Method / Mcp-Name 头由 SDK 随后校验与请求体一致（不一致返回 -32020），
// 因此这里一律以请求体为准。
func peekRequest(r *http.Request) (*peekedRequest, error) {
	out := &peekedRequest{}
	if r.Method != http.MethodPost || r.Body == nil {
		return out, nil
	}
	buf, err := io.ReadAll(io.LimitReader(r.Body, maxPeekBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取请求体: %w", err)
	}
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(buf), r.Body), r.Body}

	type msg struct {
		Method string `json:"method"`
		Params struct {
			Name string                     `json:"name"`
			URI  string                     `json:"uri"`
			Meta map[string]json.RawMessage `json:"_meta"`
		} `json:"params"`
	}
	var msgs []msg
	trimmed := bytes.TrimSpace(buf)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		_ = json.Unmarshal(trimmed, &msgs)
	} else {
		var m msg
		if json.Unmarshal(trimmed, &m) == nil {
			msgs = append(msgs, m)
			var full rpcMessage
			if json.Unmarshal(trimmed, &full) == nil {
				out.single = &full
			}
		}
	}
	for _, m := range msgs {
		out.methods = append(out.methods, m.Method)
		if clientDeclaresUI(m.Params.Meta) {
			out.ui = true
		}
		switch m.Method {
		case "tools/call":
			out.tools = append(out.tools, m.Params.Name)
		case "resources/read":
			out.resources = append(out.resources, m.Params.URI)
		}
	}
	return out, nil
}

// getServer 按请求的 Principal 与端点视图取得 *mcp.Server（规格第 10.10.1 节；按快照号 + 授权范围缓存）。
func (h *Handler) getServer(r *http.Request) *mcp.Server {
	rc, ok := requestFrom(r.Context())
	if !ok {
		return nil
	}
	if rc.aggregate {
		return h.aggServer
	}
	return h.serverFor(rc)
}

// buildServer 构建 *mcp.Server。注册的 handler 只按名称查找，请求状态在调用时从 ctx 取得。
func (h *Handler) buildServer(rc *requestCtx) *mcp.Server {
	ext := map[string]any{"io.modelcontextprotocol/oauth-client-credentials": map[string]any{}} // client_credentials，第 9.3.2 节
	if rc.app != "" && h.opts.UIPages != nil {
		ext[extUI] = map[string]any{"mimeTypes": []string{mimeMCPApp}}
	}
	tasks := h.tasksEnabled(rc.app)
	if tasks {
		ext[extTasks] = tasksCapability()
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "zeokeel", Version: h.opts.Version}, &mcp.ServerOptions{
		Logger: h.opts.Logger,
		Capabilities: &mcp.ServerCapabilities{
			// 快照变化时推送 notifications/tools/list_changed（subscriptions/listen，第 10.10.1 节）。
			Tools: &mcp.ToolCapabilities{ListChanged: true},
			// 显式声明，避免 SDK 推断出 listChanged：subscriptions/listen 只接受 toolsListChanged（第 10.10.1 节）。
			Prompts:    &mcp.PromptCapabilities{},
			Resources:  &mcp.ResourceCapabilities{},
			Extensions: ext,
		},
		SetCacheable: setCacheable,
	})
	ui := h.uiTools(rc)
	for _, name := range rc.tools.order {
		if t, ok := rc.tools.direct[name]; ok {
			mt := mcpTool(t)
			if ui[name] {
				mt.Meta = mcp.Meta{"ui": map[string]any{"resourceUri": uiURI(rc.app, name)}}
			}
			if tasks && t.Kind == contract.KindJob {
				if mt.Meta == nil {
					mt.Meta = mcp.Meta{}
				}
				mt.Meta[extTasks] = map[string]any{"taskSupport": "optional"}
			}
			s.AddTool(mt, h.directHandler(name))
		}
	}
	if rc.tools.progressive {
		for _, t := range catalogTools() {
			s.AddTool(t, h.catalogHandler(t.Name))
		}
	}
	h.addPrompts(s, rc)
	h.addResources(s, rc)
	h.addUIResources(s, rc, ui)
	s.AddReceivingMiddleware(h.trackListens)
	return s
}

// setCacheable：按用户裁剪的结果一律 private，server/discover 为 public；ttlMs = 60000（规格第 10.10.1 节）。
func setCacheable(_ context.Context, req mcp.Request, c *mcp.Cacheable) {
	c.TTLMs = 60000
	c.CacheScope = "private"
	if _, ok := req.GetParams().(*mcp.DiscoverParams); ok {
		c.CacheScope = "public"
	}
}

func (h *Handler) directHandler(name string) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		rc, ok := requestFrom(ctx)
		if !ok {
			return nil, errNoRequest
		}
		t, ok := rc.tools.direct[name]
		if !ok {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf("未知工具 %q", name)}
		}
		return h.invoke(ctx, rc, req, t, req.Params.Arguments)
	}
}

// errNoRequest 表示 handler 的 ctx 中没有请求状态（不应发生）。
var errNoRequest = &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "缺少请求上下文"}

// invoke 调用能力并映射结果；处理确认指引与带 requestState 的重试。
func (h *Handler) invoke(ctx context.Context, rc *requestCtx, req *mcp.CallToolRequest, t *ToolSpec, args json.RawMessage) (*mcp.CallToolResult, error) {
	if res, handled, err := h.retryConfirmation(ctx, rc, req, t); handled {
		return res, err
	}
	if len(bytes.TrimSpace(args)) == 0 || string(bytes.TrimSpace(args)) == "null" {
		args = json.RawMessage(`{}`)
	}
	res, err := h.opts.Registry.Invoke(ctx, rc.principal, t.CapabilityID, args)
	if err != nil {
		if errors.Is(err, ErrCapabilityNotFound) {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf("未知工具 %q", t.Name)}
		}
		e := contract.AsError(err)
		if e.Code == contract.CodeConfirmationRequired {
			return h.confirmationResult(req, e), nil
		}
		return errorResult(e), nil
	}
	app, snap := rc.origin(t)
	return mapResult(res, app, snap, h.snapshotKey), nil
}
