package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/httpx"
	"github.com/zeokeel/zeokeel/internal/obs"
	"github.com/zeokeel/zeokeel/internal/registry"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// DefaultMaxBodyBytes 是 /api/call 请求体的默认上限。
const DefaultMaxBodyBytes = 4 << 20

// Capabilities 是 httpapi 使用的注册表功能（*registry.Registry 实现）。
type Capabilities interface {
	Invoke(ctx context.Context, p *contract.Principal, capabilityID string, rawArgs json.RawMessage) (*contract.Result, error)
	ListFor(ctx context.Context, p *contract.Principal, app string) ([]*registry.Capability, error)
}

// Options 配置 HTTP 适配器。
type Options struct {
	Registry Capabilities
	Sessions contract.SessionVerifier
	// Tokens 校验 Authorization: Bearer 令牌（oauth 实现，ADR-080）；为 nil 时带 Bearer 的请求一律 401。
	Tokens contract.TokenVerifier
	// PublicURL 是 server.public_url；非 GET 请求的 Origin 必须等于它的 origin（第 9.2 节）。
	PublicURL string
	// TrustedProxies 是 server.trusted_proxies：来自这些地址的请求按 X-Forwarded-For 识别客户端 IP（第 15.1.2 节）。
	TrustedProxies []netip.Prefix
	MaxBodyBytes   int64
	Logger         *slog.Logger
	// Version 写入 OpenAPI 文档的 info.version。
	Version string
	// SSEHeartbeat 是流式响应的心跳间隔（注释行 ": ping"），默认 DefaultSSEHeartbeat。
	SSEHeartbeat time.Duration
}

// Server 提供 /api/call/{capability}、/api/capabilities、/api/openapi.json（规格第 10.11 节）。
type Server struct {
	opts   Options
	origin string
	// resource 是开放 API 的资源标识 <public_url>/api（令牌受众，ADR-080）。
	resource string
	mux      *http.ServeMux
}

// New 创建 HTTP 适配器。
func New(opts Options) (*Server, error) {
	if opts.Registry == nil || opts.Sessions == nil {
		return nil, errors.New("httpapi: Registry 与 Sessions 必须提供")
	}
	u, err := url.Parse(opts.PublicURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("httpapi: PublicURL %q 无效", opts.PublicURL)
	}
	if opts.MaxBodyBytes <= 0 {
		opts.MaxBodyBytes = DefaultMaxBodyBytes
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Version == "" {
		opts.Version = "1"
	}
	if opts.SSEHeartbeat <= 0 {
		opts.SSEHeartbeat = DefaultSSEHeartbeat
	}
	base := strings.TrimRight(u.Scheme+"://"+u.Host+u.Path, "/")
	s := &Server{opts: opts, origin: u.Scheme + "://" + u.Host, resource: base + "/api", mux: http.NewServeMux()}
	s.mux.Handle("POST /api/call/{capability}", s.guard(s.handleCall))
	s.mux.Handle("GET /api/capabilities", s.guard(s.handleCapabilities))
	s.mux.Handle("GET /api/openapi.json", s.guard(s.handleOpenAPI))
	return s, nil
}

// ServeHTTP 实现 http.Handler。
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

type handlerFunc func(w http.ResponseWriter, r *http.Request, p *contract.Principal)

// guard 依次执行 Origin 校验（CSRF）与 BFF 会话认证；带 Authorization: Bearer 时改为令牌认证（ADR-080）。
func (s *Server) guard(h handlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r, reqID := withRequestID(w, r)
		if token, ok := bearerToken(r); ok {
			s.serveBearer(w, r, h, token, reqID)
			return
		}
		// 非 GET 请求必须带 Origin 且同源；GET 带了不同源的 Origin 同样拒绝（第 9.2 节、第 16 章）。
		// 同源 = 站点 origin 或请求自身的 origin（站点可经任意地址访问，ADR-521）。
		origin := r.Header.Get("Origin")
		sameOrigin := httpx.SameOrigin(r, s.origin, s.opts.TrustedProxies)
		if (r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin) || (origin != "" && !sameOrigin) {
			s.writeError(w, contract.Errorf(contract.CodeForbidden, "请求来源不被允许"), reqID)
			return
		}
		p, err := s.opts.Sessions.VerifySession(r)
		if err != nil || p == nil {
			ce := contract.Errorf(contract.CodeUnauthenticated, "未登录或会话已过期")
			var ve *contract.Error
			if errors.As(err, &ve) {
				ce = ve
			} else if err != nil {
				s.opts.Logger.Error("校验会话失败", "request_id", reqID, "error", err)
				ce = contract.AsError(err)
				ce.TraceID = reqID
			}
			s.writeError(w, ce, reqID)
			return
		}
		cp := *p
		cp.Channel = contract.ChannelUI
		cp.ClientID = contract.ClientWebConsole
		if err := applyEnvHeaders(r, &cp); err != nil {
			s.writeError(w, err, reqID)
			return
		}
		ctx := registry.WithRequestInfo(r.Context(), registry.RequestInfo{RequestID: reqID, IP: s.clientIP(r)})
		h(w, r.WithContext(ctx), &cp)
	})
}

// requestID 返回本请求的请求 ID（ADR-467）：优先取最外层 obs.HTTPMiddleware 放入上下文的 ID，
// 使访问日志、业务日志、调用日志与错误结构的 traceId 是同一个编号；未经该中间件时沿用合法的入站 X-Request-Id，否则生成 UUIDv7。
func requestID(r *http.Request) string {
	if id := obs.RequestIDFrom(r.Context()); id != "" {
		return id
	}
	if id := r.Header.Get(obs.RequestIDHeader); obs.ValidRequestID(id) {
		return id
	}
	return obs.NewRequestID()
}

// withRequestID 确定请求 ID，写入响应头并放入上下文的日志字段（未经 obs.HTTPMiddleware 时补上）。
func withRequestID(w http.ResponseWriter, r *http.Request) (*http.Request, string) {
	id := requestID(r)
	w.Header().Set(obs.RequestIDHeader, id)
	if obs.RequestIDFrom(r.Context()) != id {
		r = r.WithContext(obs.WithLogFields(r.Context(), obs.LogFields{RequestID: id}))
	}
	return r, id
}

// clientIP 返回用于调用日志与令牌最近使用记录的客户端 IP（第 15.1.2 节 trusted_proxies 规则）。
// 无法识别来源时返回空串，调用方按未知 IP 处理（调用日志写 NULL、不记入最近使用 IP）。
func (s *Server) clientIP(r *http.Request) string {
	if a := httpx.ClientIP(r, s.opts.TrustedProxies); a.IsValid() {
		return a.String()
	}
	return ""
}

func (s *Server) handleCall(w http.ResponseWriter, r *http.Request, p *contract.Principal) {
	reqID := registry.RequestInfoFrom(r.Context()).RequestID
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		s.writeError(w, contract.Errorf(contract.CodeInvalidInput, "请求体必须是 application/json"), reqID)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, s.opts.MaxBodyBytes))
	if err != nil {
		s.writeError(w, contract.Errorf(contract.CodeInvalidInput, "请求体过大或读取失败"), reqID)
		return
	}
	ctx := r.Context()
	var sink *sseSink
	if wantsSSE(r) {
		sink = newSSESink(ctx, w, s.opts.SSEHeartbeat, s.opts.Logger)
		ctx = contract.WithStreamSink(ctx, sink)
		// 断线续传（ADR-326）：客户端上次收到的事件 ID，由能力自行解释（如任务事件的 seq）
		if id := strings.TrimSpace(r.Header.Get("Last-Event-ID")); id != "" {
			ctx = contract.WithLastEventID(ctx, id)
		}
	}
	res, err := s.opts.Registry.Invoke(ctx, p, r.PathValue("capability"), body)
	if sink != nil {
		var event string
		var data []byte
		if err != nil {
			event, data = sseEventError, s.errorBody(withTrace(contract.AsError(err), reqID))
		} else {
			event, data = sseEventResult, s.marshal(res.Value, reqID)
		}
		if sink.finish(event, data) {
			return
		}
	}
	if err != nil {
		s.writeError(w, withTrace(contract.AsError(err), reqID), reqID)
		return
	}
	if res.Replayed {
		w.Header().Set(brand.Header("Replayed"), "true")
	}
	s.writeJSON(w, http.StatusOK, res.Value, reqID)
}

func (s *Server) writeJSON(w http.ResponseWriter, status int, v any, reqID string) {
	b, err := json.Marshal(v)
	if err != nil {
		s.opts.Logger.Error("序列化响应失败", "request_id", reqID, "error", err)
		ce := contract.AsError(err)
		ce.TraceID = reqID
		b, _ = json.Marshal(ce)
		status = http.StatusInternalServerError
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

// withTrace 为错误补上 traceId（请求 ID）：所有错误响应都带编号，便于按编号查日志（ADR-467）。不修改原错误对象。
func withTrace(ce *contract.Error, reqID string) *contract.Error {
	if ce.TraceID == "" && reqID != "" {
		cp := *ce
		cp.TraceID = reqID
		return &cp
	}
	return ce
}

// marshal 序列化结果值；失败时返回 internal 错误结构。
func (s *Server) marshal(v any, reqID string) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		s.opts.Logger.Error("序列化响应失败", "request_id", reqID, "error", err)
		return s.errorBody(withTrace(contract.AsError(err), reqID))
	}
	return b
}

// errorBody 返回统一错误结构（规格第 10.5.1 节）。确认指引（428）的字段放在顶层（第 10.6.3 节）。
func (s *Server) errorBody(ce *contract.Error) []byte {
	var body any = ce
	if ce.Code == contract.CodeConfirmationRequired || ce.Code == contract.CodeConfirmationPending {
		b, _ := json.Marshal(ce)
		m := map[string]any{}
		_ = json.Unmarshal(b, &m)
		delete(m, "details")
		for k, v := range ce.Details {
			m[k] = v
		}
		body = m
	}
	b, _ := json.Marshal(body)
	return b
}

// writeError 输出统一错误结构；所有错误都带 traceId（ADR-467）。
func (s *Server) writeError(w http.ResponseWriter, ce *contract.Error, reqID string) {
	if ce.Code == contract.CodeRateLimited && ce.RetryAfterMs > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt((ce.RetryAfterMs+999)/1000, 10))
	}
	ce = withTrace(ce, reqID)
	s.writeJSON(w, ce.Code.HTTPStatus(), json.RawMessage(s.errorBody(ce)), reqID)
}

// bearerToken 取出 Authorization: Bearer 令牌；其他认证方案返回 false（按会话处理）。
func bearerToken(r *http.Request) (string, bool) {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	return strings.TrimSpace(token), true
}

// serveBearer 是开放 API 的令牌认证（ADR-080）：通道为 api，ClientID 与 Scopes 取自令牌；不校验 Origin，忽略 Cookie。
func (s *Server) serveBearer(w http.ResponseWriter, r *http.Request, h handlerFunc, token, reqID string) {
	ctx := registry.WithRequestInfo(r.Context(), registry.RequestInfo{RequestID: reqID, IP: s.clientIP(r)})
	var p *contract.Principal
	var err error
	if s.opts.Tokens != nil && token != "" {
		p, err = s.opts.Tokens.VerifyBearer(ctx, token, s.resource)
	}
	if err != nil {
		var ce *contract.Error
		if !errors.As(err, &ce) {
			s.opts.Logger.Error("校验令牌失败", "request_id", reqID, "error", err)
			ce = contract.AsError(err)
			ce.TraceID = reqID
		}
		if ce.Code != contract.CodeUnauthenticated {
			s.writeError(w, ce, reqID)
			return
		}
		p = nil
	}
	if p == nil {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer error="invalid_token", resource_metadata="%s"`, s.prmURL()))
		s.writeError(w, contract.Errorf(contract.CodeUnauthenticated, "访问令牌无效、已过期或已吊销"), reqID)
		return
	}
	cp := *p
	cp.Channel = contract.ChannelAPI
	if err := applyEnvHeaders(r, &cp); err != nil {
		s.writeError(w, err, reqID)
		return
	}
	h(w, r.WithContext(ctx), &cp)
}

// prmURL 返回开放 API 的 Protected Resource Metadata 地址（RFC 9728）。
func (s *Server) prmURL() string {
	return strings.TrimSuffix(s.resource, "/api") + "/.well-known/oauth-protected-resource/api"
}
