package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/time/rate"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/httpx"
)

// 入站与公开端点（ADR-081、082、086，第 10.12 节）：/hooks/{app}/{name}[/test] 与 /api/public/*。
// 这里只做路由、请求体上限、客户端 IP 识别、匿名端点限流与统一错误结构，不含业务逻辑：
// 定义查找、鉴权、防刷与能力调用都经 ExternalBackend 交给流程引擎（由 cmd/zeokeel 适配注入，第 3.3 节）。
// 两类端点都不要求会话，也不校验 Origin（第三方系统与匿名浏览器都会调用）。

// MaxExternalBodyBytes 是入站与公开端点的请求体上限；入站接口再按定义的 maxBodyBytes 检查。
const MaxExternalBodyBytes = 1 << 20

// InboundRequest 是一次入站请求。
type InboundRequest struct {
	Method, ContentType, RemoteIP string
	Headers                       map[string]string // 小写键；多值以 ", " 连接
	Query                         map[string]string // 多值取第一个
	Body                          []byte
}

// InboundResponse 是入站请求的 HTTP 响应：状态码与 JSON 响应体。
type InboundResponse struct {
	Status int
	Body   any
}

// ExternalBackend 处理入站与公开端点（workflow.Engine 经 cmd/zeokeel 适配实现）。
// 错误为 *contract.Error 时按统一错误结构返回；公开端点的输入为原始 JSON，输出原样序列化。
type ExternalBackend interface {
	Inbound(ctx context.Context, env contract.Env, app, name string, req *InboundRequest) (*InboundResponse, error)
	PublicForm(ctx context.Context, app, form, ip string) (any, error)
	PublicCode(ctx context.Context, app, form string, in json.RawMessage, ip string) (any, error)
	PublicUpload(ctx context.Context, app, form string, in json.RawMessage, ip string) (any, error)
	PublicSubmit(ctx context.Context, app, form string, in json.RawMessage, ip string) (any, error)
	PublicStatus(ctx context.Context, token, ip string) (any, error)
}

// ExternalOptions 配置 External。
type ExternalOptions struct {
	Backend ExternalBackend
	// TrustedProxies 是 server.trusted_proxies（按 X-Forwarded-For 识别客户端 IP）。
	TrustedProxies []netip.Prefix
	// PublicRate / PublicBurst 是 /api/public/* 按 IP 的限流；零值取默认（每分钟 30 次、突发 20）。
	PublicRate  rate.Limit
	PublicBurst int
	Logger      *slog.Logger
	Now         func() time.Time
}

// External 是入站与公开端点的 http.Handler。
type External struct {
	o       ExternalOptions
	limiter *httpx.IPLimiter
	mux     *http.ServeMux
}

var (
	extName  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	extToken = regexp.MustCompile(`^[A-Za-z0-9._~-]{1,1000}$`)
)

// NewExternal 创建入站与公开端点。
func NewExternal(o ExternalOptions) (*External, error) {
	if o.Backend == nil {
		return nil, errors.New("httpapi: ExternalBackend 必须提供")
	}
	if o.PublicRate <= 0 {
		o.PublicRate = DefaultPublicRate
	}
	if o.PublicBurst <= 0 {
		o.PublicBurst = DefaultPublicBurst
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	h := &External{o: o, limiter: httpx.NewIPLimiter(o.PublicRate, o.PublicBurst), mux: http.NewServeMux()}
	h.mux.HandleFunc("POST /hooks/{app}/{name}", h.inbound(contract.EnvProd))
	h.mux.HandleFunc("POST /hooks/{app}/{name}/test", h.inbound(contract.EnvTest))
	h.mux.HandleFunc("GET /api/public/forms/{app}/{form}", h.public(func(ctx context.Context, r *http.Request, _ json.RawMessage, ip string) (any, error) {
		return o.Backend.PublicForm(ctx, r.PathValue("app"), r.PathValue("form"), ip)
	}, false))
	h.mux.HandleFunc("POST /api/public/forms/{app}/{form}", h.public(func(ctx context.Context, r *http.Request, in json.RawMessage, ip string) (any, error) {
		return o.Backend.PublicSubmit(ctx, r.PathValue("app"), r.PathValue("form"), in, ip)
	}, true))
	h.mux.HandleFunc("POST /api/public/forms/{app}/{form}/code", h.public(func(ctx context.Context, r *http.Request, in json.RawMessage, ip string) (any, error) {
		return o.Backend.PublicCode(ctx, r.PathValue("app"), r.PathValue("form"), in, ip)
	}, true))
	h.mux.HandleFunc("POST /api/public/forms/{app}/{form}/upload", h.public(func(ctx context.Context, r *http.Request, in json.RawMessage, ip string) (any, error) {
		return o.Backend.PublicUpload(ctx, r.PathValue("app"), r.PathValue("form"), in, ip)
	}, true))
	h.mux.HandleFunc("GET /api/public/status/{token}", func(w http.ResponseWriter, r *http.Request) {
		r, reqID := withRequestID(w, r)
		if !extToken.MatchString(r.PathValue("token")) {
			h.writeError(w, contract.Errorf(contract.CodeNotFound, "链接无效或已过期"), reqID)
			return
		}
		ip, ok := h.limit(w, r, reqID)
		if !ok {
			return
		}
		v, err := o.Backend.PublicStatus(r.Context(), r.PathValue("token"), ip)
		h.reply(w, v, err, reqID)
	})
	return h, nil
}

// ServeHTTP 实现 http.Handler。未匹配的路径返回 404，方法不符返回 405（统一错误结构）。
func (h *External) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if _, pattern := h.mux.Handler(r); pattern == "" {
		// ServeMux 自身的 404 改为统一错误结构；405（同一路径存在其他方法）原样返回。
		r, reqID := withRequestID(w, r)
		h.mux.ServeHTTP(&statusProbe{ResponseWriter: w, reqID: reqID}, r)
		return
	}
	h.mux.ServeHTTP(w, r)
}

// statusProbe 只记录状态码：用于 ServeMux 自身的 404 / 405 响应。
type statusProbe struct {
	http.ResponseWriter
	status int
	reqID  string
}

func (p *statusProbe) WriteHeader(code int) {
	p.status = code
	if code == http.StatusNotFound {
		b, _ := json.Marshal(withTrace(contract.Errorf(contract.CodeNotFound, "未找到"), p.reqID))
		p.ResponseWriter.Header().Set("Content-Type", "application/json; charset=utf-8")
		p.ResponseWriter.Header().Set("Cache-Control", "no-store")
		p.ResponseWriter.WriteHeader(code)
		_, _ = p.ResponseWriter.Write(b)
		p.status = -1 // 已输出，忽略 ServeMux 的正文
		return
	}
	p.ResponseWriter.WriteHeader(code)
}

func (p *statusProbe) Write(b []byte) (int, error) {
	if p.status == -1 {
		return len(b), nil
	}
	if p.ResponseWriter.Header().Get("Content-Type") == "" {
		p.ResponseWriter.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	return p.ResponseWriter.Write(b)
}

func (h *External) inbound(env contract.Env) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r, reqID := withRequestID(w, r)
		app, name := r.PathValue("app"), r.PathValue("name")
		if !extName.MatchString(app) || !extName.MatchString(name) {
			h.writeError(w, contract.Errorf(contract.CodeNotFound, "入站接口不存在"), reqID)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, MaxExternalBodyBytes+1))
		if err != nil {
			h.writeError(w, contract.Errorf(contract.CodeInvalidInput, "读取请求体失败"), reqID)
			return
		}
		if len(body) > MaxExternalBodyBytes {
			h.writeTooLarge(w, reqID)
			return
		}
		ip := ""
		if a := httpx.ClientIP(r, h.o.TrustedProxies); a.IsValid() {
			ip = a.String()
		}
		req := &InboundRequest{Method: r.Method, ContentType: r.Header.Get("Content-Type"), RemoteIP: ip,
			Headers: map[string]string{}, Query: map[string]string{}, Body: body}
		for k, v := range r.Header {
			req.Headers[strings.ToLower(k)] = strings.Join(v, ", ")
		}
		for k, v := range r.URL.Query() {
			if len(v) > 0 {
				req.Query[k] = v[0]
			}
		}
		resp, err := h.o.Backend.Inbound(r.Context(), env, app, name, req)
		if err != nil {
			h.writeError(w, h.asError(err, reqID), reqID)
			return
		}
		status := resp.Status
		if status == 0 {
			status = http.StatusOK
		}
		writeExtJSON(w, status, resp.Body)
	}
}

type publicFn func(ctx context.Context, r *http.Request, in json.RawMessage, ip string) (any, error)

func (h *External) public(fn publicFn, withBody bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r, reqID := withRequestID(w, r)
		if !extName.MatchString(r.PathValue("app")) || !extName.MatchString(r.PathValue("form")) {
			h.writeError(w, contract.Errorf(contract.CodeNotFound, "表单不存在"), reqID)
			return
		}
		ip, ok := h.limit(w, r, reqID)
		if !ok {
			return
		}
		var in json.RawMessage
		if withBody {
			body, err := io.ReadAll(io.LimitReader(r.Body, MaxExternalBodyBytes+1))
			if err != nil {
				h.writeError(w, contract.Errorf(contract.CodeInvalidInput, "读取请求体失败"), reqID)
				return
			}
			if len(body) > MaxExternalBodyBytes {
				h.writeTooLarge(w, reqID)
				return
			}
			if !json.Valid(body) {
				h.writeError(w, contract.Errorf(contract.CodeInvalidInput, "请求内容格式不正确"), reqID)
				return
			}
			in = body
		}
		v, err := fn(r.Context(), r, in, ip)
		h.reply(w, v, err, reqID)
	}
}

// limit 对匿名端点按 IP 限流；超出时写 429 并返回 false。
func (h *External) limit(w http.ResponseWriter, r *http.Request, reqID string) (string, bool) {
	a := httpx.ClientIP(r, h.o.TrustedProxies)
	ok, wait := h.limiter.Allow(a, h.o.Now())
	if !ok {
		e := contract.Errorf(contract.CodeRateLimited, "操作太频繁了，请稍后再试")
		e.Retryable = true
		e.RetryAfterMs = max(wait.Milliseconds(), 1)
		h.writeError(w, e, reqID)
		return "", false
	}
	if !a.IsValid() {
		return "", true
	}
	return a.String(), true
}

func (h *External) reply(w http.ResponseWriter, v any, err error, reqID string) {
	if err != nil {
		h.writeError(w, h.asError(err, reqID), reqID)
		return
	}
	writeExtJSON(w, http.StatusOK, v)
}

func (h *External) asError(err error, reqID string) *contract.Error {
	var ce *contract.Error
	if errors.As(err, &ce) {
		return ce
	}
	h.o.Logger.Error("处理外部请求失败", "request_id", reqID, "error", err)
	ce = contract.Errorf(contract.CodeInternal, "服务暂时不可用，请稍后再试")
	ce.TraceID = reqID
	return ce
}

func (h *External) writeTooLarge(w http.ResponseWriter, reqID string) {
	ce := contract.Errorf(contract.CodeInvalidInput, "请求体过大")
	ce.TraceID = reqID
	writeExtJSON(w, http.StatusRequestEntityTooLarge, ce)
}

func (h *External) writeError(w http.ResponseWriter, ce *contract.Error, reqID string) {
	if ce.Code == contract.CodeRateLimited && ce.RetryAfterMs > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt((ce.RetryAfterMs+999)/1000, 10))
	}
	writeExtJSON(w, ce.Code.HTTPStatus(), withTrace(ce, reqID)) // 所有错误都带 traceId（ADR-467）
}

func writeExtJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		b, _ = json.Marshal(contract.Errorf(contract.CodeInternal, "序列化响应失败"))
		status = http.StatusInternalServerError
	}
	hd := w.Header()
	hd.Set("Content-Type", "application/json; charset=utf-8")
	hd.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}
