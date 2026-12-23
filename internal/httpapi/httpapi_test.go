package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/registry"
)

const site = "https://paas.example.com"

var userA = uuid.MustParse("01900000-0000-7000-8000-00000000000a")

type fakeSessions struct{ err error }

func (f fakeSessions) VerifySession(r *http.Request) (*contract.Principal, error) {
	if f.err != nil {
		return nil, f.err
	}
	c, err := r.Cookie("__Host-zeokeel_sid")
	if err != nil || c.Value != "ok" {
		return nil, contract.Errorf(contract.CodeUnauthenticated, "未登录")
	}
	// 故意返回错误的通道，适配器必须改为 UI / web-console
	return &contract.Principal{UserID: userA, ClientID: "x", Channel: contract.ChannelMCP}, nil
}

type invokeCall struct {
	p    *contract.Principal
	id   string
	args string
	info registry.RequestInfo
}

type fakeReg struct {
	calls   []invokeCall
	res     *contract.Result
	err     error
	caps    []*registry.Capability
	listP   *contract.Principal
	listApp string
	listErr error
	// fn 非空时代替 res / err（可经 contract.StreamSinkFrom 输出流式事件）。
	fn func(ctx context.Context) (*contract.Result, error)
}

func (f *fakeReg) Invoke(ctx context.Context, p *contract.Principal, id string, raw json.RawMessage) (*contract.Result, error) {
	f.calls = append(f.calls, invokeCall{p: p, id: id, args: string(raw), info: registry.RequestInfoFrom(ctx)})
	if f.fn != nil {
		return f.fn(ctx)
	}
	return f.res, f.err
}

func (f *fakeReg) ListFor(_ context.Context, p *contract.Principal, app string) ([]*registry.Capability, error) {
	f.listP, f.listApp = p, app
	return f.caps, f.listErr
}

func mustCap(t *testing.T, id, app string, kind contract.Kind) *registry.Capability {
	t.Helper()
	s := contract.CapabilitySpec{
		ID: id, Scope: contract.ScopeApp, App: app, Kind: kind, Title: "标题", Description: "说明",
		Input:    json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"},"idempotency_key":{"type":"string"}}}`),
		Output:   json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}}}`),
		Examples: []contract.Example{{Title: "例", Input: json.RawMessage(`{"name":"x"}`)}},
		Risk:     contract.RiskLow, Expose: contract.Exposure{MCP: true, UI: true}, Idempotent: kind != contract.KindQuery,
		Handler: func(context.Context, *contract.Call) (*contract.Result, error) { return nil, nil },
	}
	if app == "" {
		s.Scope = contract.ScopePlatform
	}
	c, err := registry.Build(s)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func newServer(t *testing.T, reg *fakeReg, sess contract.SessionVerifier) http.Handler {
	t.Helper()
	if sess == nil {
		sess = fakeSessions{}
	}
	s, err := New(Options{Registry: reg, Sessions: sess, PublicURL: site + "/"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

type reqOpt func(*http.Request)

func withOrigin(o string) reqOpt { return func(r *http.Request) { r.Header.Set("Origin", o) } }
func noCookie() reqOpt           { return func(r *http.Request) { r.Header.Del("Cookie") } }
func withCT(ct string) reqOpt    { return func(r *http.Request) { r.Header.Set("Content-Type", ct) } }

func do(t *testing.T, h http.Handler, method, path, body string, opts ...reqOpt) (*http.Response, map[string]any, string) {
	t.Helper()
	var r *http.Request
	if body != "" || method == http.MethodPost {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	r.RemoteAddr = "10.1.2.3:5555"
	r.AddCookie(&http.Cookie{Name: "__Host-zeokeel_sid", Value: "ok"})
	if method != http.MethodGet {
		r.Header.Set("Origin", site)
	}
	for _, o := range opts {
		o(r)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	resp := w.Result()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return resp, m, string(raw)
}

func TestNewValidatesOptions(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Fatal("缺少依赖")
	}
	if _, err := New(Options{Registry: &fakeReg{}, Sessions: fakeSessions{}, PublicURL: "not a url"}); err == nil {
		t.Fatal("非法 PublicURL")
	}
}

func TestCallSuccess(t *testing.T) {
	reg := &fakeReg{res: &contract.Result{Value: map[string]any{"id": "r1"}}}
	h := newServer(t, reg, nil)
	resp, m, _ := do(t, h, http.MethodPost, "/api/call/crm.opportunity.create", `{"name":"甲"}`,
		func(r *http.Request) { r.Header.Set("X-Request-Id", "req-7") })
	if resp.StatusCode != 200 || m["id"] != "r1" {
		t.Fatalf("%d %v", resp.StatusCode, m)
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("响应头")
	}
	if resp.Header.Get("X-Request-Id") != "req-7" || resp.Header.Get("ZeoKeel-Replayed") != "" {
		t.Fatal("请求 ID")
	}
	c := reg.calls[0]
	if c.id != "crm.opportunity.create" || c.args != `{"name":"甲"}` {
		t.Fatalf("%+v", c)
	}
	if c.p.Channel != contract.ChannelUI || c.p.ClientID != contract.ClientWebConsole || c.p.UserID != userA {
		t.Fatalf("Principal 必须为 UI / web-console: %+v", c.p)
	}
	if c.info.RequestID != "req-7" || c.info.IP != "10.1.2.3" {
		t.Fatalf("请求信息 %+v", c.info)
	}
}

func TestCallGeneratesRequestIDAndReplayHeader(t *testing.T) {
	reg := &fakeReg{res: &contract.Result{Value: map[string]any{"id": "r1"}, Replayed: true}}
	h := newServer(t, reg, nil)
	resp, _, _ := do(t, h, http.MethodPost, "/api/call/x.y", `{}`,
		func(r *http.Request) { r.Header.Set("X-Request-Id", strings.Repeat("a", 200)) })
	if resp.Header.Get("ZeoKeel-Replayed") != "true" {
		t.Fatal("重放标记")
	}
	if id := reg.calls[0].info.RequestID; id == "" || len(id) > 128 {
		t.Fatalf("过长的请求 ID 被替换: %q", id)
	}
}

func TestCallEmptyBody(t *testing.T) {
	reg := &fakeReg{res: &contract.Result{Value: map[string]any{}}}
	h := newServer(t, reg, nil)
	resp, _, _ := do(t, h, http.MethodPost, "/api/call/x.y", "")
	if resp.StatusCode != 200 || reg.calls[0].args != "" {
		t.Fatalf("%d %+v", resp.StatusCode, reg.calls)
	}
}

func TestCallErrors(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{contract.Errorf(contract.CodeInvalidInput, "x"), 400, "invalid_input"},
		{contract.Errorf(contract.CodeForbidden, "x"), 403, "forbidden"},
		{contract.Errorf(contract.CodeNotFound, "x"), 404, "not_found"},
		{contract.Errorf(contract.CodeConflict, "x"), 409, "conflict"},
		{contract.Errorf(contract.CodeValidationFailed, "x"), 422, "validation_failed"},
		{contract.Errorf(contract.CodeUnavailable, "x"), 503, "unavailable"},
		{errors.New("pq: secret"), 500, "internal"},
	}
	for _, c := range cases {
		reg := &fakeReg{err: c.err}
		resp, m, raw := do(t, newServer(t, reg, nil), http.MethodPost, "/api/call/x.y", `{}`)
		if resp.StatusCode != c.status || m["code"] != c.code {
			t.Errorf("%v: %d %s", c.err, resp.StatusCode, raw)
		}
		if strings.Contains(raw, "secret") {
			t.Error("不暴露内部细节")
		}
	}
}

func TestCallFieldErrorsAndRateLimit(t *testing.T) {
	e := contract.Errorf(contract.CodeValidationFailed, "折扣超过 30%% 必须填写理由")
	e.FieldErrors = []contract.FieldError{{Field: "reason", Reason: "FieldValueRequired", Message: "必填"}}
	e.Hint = "请补充 reason 字段后重试"
	_, m, _ := do(t, newServer(t, &fakeReg{err: e}, nil), http.MethodPost, "/api/call/x.y", `{}`)
	fe := m["fieldErrors"].([]any)[0].(map[string]any)
	if fe["field"] != "reason" || m["hint"] == nil || m["retryable"] != false {
		t.Fatalf("%v", m)
	}
	rl := contract.Errorf(contract.CodeRateLimited, "太快")
	rl.Retryable, rl.RetryAfterMs = true, 1200
	resp, m, _ := do(t, newServer(t, &fakeReg{err: rl}, nil), http.MethodPost, "/api/call/x.y", `{}`)
	if resp.StatusCode != 429 || resp.Header.Get("Retry-After") != "2" || m["retryAfterMs"] != float64(1200) {
		t.Fatalf("%d %v %v", resp.StatusCode, resp.Header, m)
	}
}

func TestCallConfirmationRequired(t *testing.T) {
	e := contract.Errorf(contract.CodeConfirmationRequired, "需要确认")
	e.Details = map[string]any{"confirmUrl": site + "/confirm/abc", "confirmationId": "abc", "expiresAt": "2026-12-10T08:10:00Z"}
	resp, m, _ := do(t, newServer(t, &fakeReg{err: e}, nil), http.MethodPost, "/api/call/x.y", `{}`)
	if resp.StatusCode != 428 || m["code"] != "confirmation_required" || m["confirmUrl"] != site+"/confirm/abc" ||
		m["confirmationId"] != "abc" || m["expiresAt"] != "2026-12-10T08:10:00Z" {
		t.Fatalf("428 确认指引 body: %d %v", resp.StatusCode, m)
	}
	if _, ok := m["details"]; ok {
		t.Fatal("确认指引字段在顶层")
	}
	p := contract.Errorf(contract.CodeConfirmationPending, "执行中")
	p.Details = map[string]any{"confirmationId": "abc"}
	resp, m, _ = do(t, newServer(t, &fakeReg{err: p}, nil), http.MethodPost, "/api/call/x.y", `{}`)
	if resp.StatusCode != 428 || m["confirmationId"] != "abc" {
		t.Fatalf("%d %v", resp.StatusCode, m)
	}
}

func TestCallRequestValidation(t *testing.T) {
	reg := &fakeReg{res: &contract.Result{Value: 1}}
	h := newServer(t, reg, nil)
	resp, m, _ := do(t, h, http.MethodPost, "/api/call/x.y", `name=1`, withCT("application/x-www-form-urlencoded"))
	if resp.StatusCode != 400 || m["code"] != "invalid_input" {
		t.Fatalf("非 JSON 内容类型: %d", resp.StatusCode)
	}
	resp, _, _ = do(t, h, http.MethodPost, "/api/call/x.y", `{}`, withCT("application/json; charset=utf-8"))
	if resp.StatusCode != 200 {
		t.Fatal("带 charset 的 JSON")
	}
	s, _ := New(Options{Registry: reg, Sessions: fakeSessions{}, PublicURL: site, MaxBodyBytes: 10})
	resp, m, _ = do(t, s, http.MethodPost, "/api/call/x.y", `{"name":"0123456789"}`)
	if resp.StatusCode != 400 || m["code"] != "invalid_input" {
		t.Fatalf("请求体过大: %d", resp.StatusCode)
	}
	resp, _, _ = do(t, h, http.MethodGet, "/api/call/x.y", "")
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("只接受 POST: %d", resp.StatusCode)
	}
	if len(reg.calls) != 1 {
		t.Fatal("无效请求不调用注册表")
	}
}

func TestOriginCheck(t *testing.T) {
	reg := &fakeReg{res: &contract.Result{Value: 1}}
	h := newServer(t, reg, nil)
	for _, o := range []string{"", "https://evil.example.com", "http://paas.example.com", "null"} {
		resp, m, _ := do(t, h, http.MethodPost, "/api/call/x.y", `{}`, func(r *http.Request) {
			if o == "" {
				r.Header.Del("Origin")
			} else {
				r.Header.Set("Origin", o)
			}
		})
		if resp.StatusCode != 403 || m["code"] != "forbidden" {
			t.Errorf("Origin %q: %d", o, resp.StatusCode)
		}
	}
	if len(reg.calls) != 0 {
		t.Fatal("Origin 不符时不调用")
	}
	// GET 不带 Origin 放行；带了不符的 Origin 拒绝
	resp, _, _ := do(t, h, http.MethodGet, "/api/capabilities", "")
	if resp.StatusCode != 200 {
		t.Fatalf("GET 无 Origin: %d", resp.StatusCode)
	}
	resp, _, _ = do(t, h, http.MethodGet, "/api/capabilities", "", withOrigin("https://evil.example.com"))
	if resp.StatusCode != 403 {
		t.Fatalf("GET 跨站 Origin: %d", resp.StatusCode)
	}
	resp, _, _ = do(t, h, http.MethodGet, "/api/capabilities", "", withOrigin(site))
	if resp.StatusCode != 200 {
		t.Fatalf("GET 同站 Origin: %d", resp.StatusCode)
	}
}

// 任意访问地址（ADR-521）：Origin 等于请求自身的 origin（Host）时同样放行；与 Host 不符的仍拒绝。
func TestOriginCheckRequestOrigin(t *testing.T) {
	reg := &fakeReg{res: &contract.Result{Value: 1}}
	h := newServer(t, reg, nil)
	lan := func(origin string) reqOpt {
		return func(r *http.Request) {
			r.Host = "192.168.1.20:8080"
			r.Header.Set("Origin", origin)
		}
	}
	resp, _, _ := do(t, h, http.MethodPost, "/api/call/x.y", `{}`, lan("http://192.168.1.20:8080"))
	if resp.StatusCode != 200 {
		t.Fatalf("Origin 等于 Host 应放行: %d", resp.StatusCode)
	}
	for _, o := range []string{"https://192.168.1.20", "http://192.168.1.20", "http://evil.example"} {
		resp, _, _ := do(t, h, http.MethodPost, "/api/call/x.y", `{}`, lan(o))
		if resp.StatusCode != 403 {
			t.Errorf("Origin %q 与 Host 不符应拒绝: %d", o, resp.StatusCode)
		}
	}
}

func TestSessionRequired(t *testing.T) {
	reg := &fakeReg{res: &contract.Result{Value: 1}}
	h := newServer(t, reg, nil)
	for _, path := range []string{"/api/call/x.y", "/api/capabilities", "/api/openapi.json"} {
		method := http.MethodGet
		body := ""
		if strings.HasPrefix(path, "/api/call") {
			method, body = http.MethodPost, "{}"
		}
		resp, m, _ := do(t, h, method, path, body, noCookie())
		if resp.StatusCode != 401 || m["code"] != "unauthenticated" {
			t.Errorf("%s: %d", path, resp.StatusCode)
		}
	}
	// 会话校验内部错误不暴露细节
	resp, m, raw := do(t, newServer(t, reg, fakeSessions{err: errors.New("redis down")}), http.MethodGet, "/api/capabilities", "")
	if resp.StatusCode != 500 || m["code"] != "internal" || strings.Contains(raw, "redis") {
		t.Fatalf("%d %s", resp.StatusCode, raw)
	}
}

func TestCapabilities(t *testing.T) {
	reg := &fakeReg{caps: []*registry.Capability{
		mustCap(t, "crm.opportunity.query", "crm", contract.KindQuery),
		mustCap(t, "crm.opportunity.win", "crm", contract.KindMutation),
	}}
	h := newServer(t, reg, nil)
	resp, m, raw := do(t, h, http.MethodGet, "/api/capabilities?app=crm", "")
	if resp.StatusCode != 200 {
		t.Fatal(raw)
	}
	if reg.listApp != "crm" || reg.listP.Channel != contract.ChannelUI {
		t.Fatal("按 app 过滤、以 UI 通道裁剪")
	}
	caps := m["capabilities"].([]any)
	if len(caps) != 2 {
		t.Fatal(raw)
	}
	c := caps[1].(map[string]any)
	for _, k := range []string{"id", "app", "kind", "title", "description", "inputSchema", "outputSchema", "examples", "annotations", "risk", "confirm", "reauth", "idempotent", "tier"} {
		if _, ok := c[k]; !ok {
			t.Errorf("缺少 %s: %s", k, raw)
		}
	}
	if c["risk"] != "low" || c["confirm"] != "none" || c["idempotent"] != true || c["inputSchema"].(map[string]any)["type"] != "object" {
		t.Fatalf("%v", c)
	}
	ann := c["annotations"].(map[string]any)
	if len(ann) != 4 {
		t.Fatalf("注解四个值都输出: %v", ann)
	}
	reg.listErr = errors.New("x")
	resp, _, _ = do(t, h, http.MethodGet, "/api/capabilities", "")
	if resp.StatusCode != 500 {
		t.Fatal(resp.StatusCode)
	}
}

func TestOpenAPI(t *testing.T) {
	reg := &fakeReg{caps: []*registry.Capability{
		mustCap(t, "crm.opportunity.query", "crm", contract.KindQuery),
		mustCap(t, "platform.user.me", "", contract.KindQuery),
	}}
	h := newServer(t, reg, nil)
	resp, m, raw := do(t, h, http.MethodGet, "/api/openapi.json", "")
	if resp.StatusCode != 200 {
		t.Fatal(raw)
	}
	if m["openapi"] != "3.2.0" || m["jsonSchemaDialect"] != "https://json-schema.org/draft/2020-12/schema" {
		t.Fatalf("%v", m["openapi"])
	}
	if reg.listApp != "" {
		t.Fatal("默认全部能力")
	}
	paths := m["paths"].(map[string]any)
	op := paths["/api/call/crm.opportunity.query"].(map[string]any)["post"].(map[string]any)
	if op["operationId"] != "crm.opportunity.query" || op["summary"] != "标题" {
		t.Fatalf("%v", op)
	}
	if op["tags"].([]any)[0] != "crm" {
		t.Fatal("按应用分组")
	}
	if paths["/api/call/platform.user.me"].(map[string]any)["post"].(map[string]any)["tags"].([]any)[0] != "platform" {
		t.Fatal("平台能力分组")
	}
	body := op["requestBody"].(map[string]any)["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)
	if body["type"] != "object" {
		t.Fatal("请求体 schema")
	}
	r200 := op["responses"].(map[string]any)["200"].(map[string]any)["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)
	if r200["type"] != "object" {
		t.Fatal("响应 schema")
	}
	if _, ok := op["responses"].(map[string]any)["428"]; !ok {
		t.Fatal("428 确认指引")
	}
	comps := m["components"].(map[string]any)
	if _, ok := comps["schemas"].(map[string]any)["Error"]; !ok {
		t.Fatal("Error schema")
	}
	if _, ok := comps["securitySchemes"].(map[string]any)["session"]; !ok {
		t.Fatal("会话认证")
	}
	_, _, _ = do(t, h, http.MethodGet, "/api/openapi.json?app=crm", "")
	if reg.listApp != "crm" {
		t.Fatal("app 过滤")
	}
	reg.listErr = errors.New("x")
	resp, _, _ = do(t, h, http.MethodGet, "/api/openapi.json", "")
	if resp.StatusCode != 500 {
		t.Fatal(resp.StatusCode)
	}
}

func TestOpenAPICatalogInvokeWithoutOutput(t *testing.T) {
	s := contract.CapabilitySpec{
		ID: "crm.catalog.invoke", Scope: contract.ScopeApp, App: "crm", Kind: contract.KindMutation, Title: "调用", Description: "调用",
		Input:    json.RawMessage(`{"type":"object","properties":{"idempotency_key":{"type":"string"}}}`),
		Examples: []contract.Example{{Title: "例", Input: json.RawMessage(`{}`)}}, Risk: contract.RiskLow, Idempotent: true,
		Expose: contract.Exposure{MCP: true}, Handler: func(context.Context, *contract.Call) (*contract.Result, error) { return nil, nil },
	}
	c, err := registry.Build(s)
	if err != nil {
		t.Fatal(err)
	}
	_, m, _ := do(t, newServer(t, &fakeReg{caps: []*registry.Capability{c}}, nil), http.MethodGet, "/api/openapi.json", "")
	op := m["paths"].(map[string]any)["/api/call/crm.catalog.invoke"].(map[string]any)["post"].(map[string]any)
	r200 := op["responses"].(map[string]any)["200"].(map[string]any)
	if _, ok := r200["content"]; ok {
		t.Fatal("没有 outputSchema 时不声明响应内容")
	}
}

func TestUnknownRoute(t *testing.T) {
	resp, _, _ := do(t, newServer(t, &fakeReg{}, nil), http.MethodGet, "/api/other", "")
	if resp.StatusCode != 404 {
		t.Fatal(resp.StatusCode)
	}
}
