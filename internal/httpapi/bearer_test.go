package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/registry"
)

// fakeTokens 是 contract.TokenVerifier 的测试实现：令牌 "good" 有效。
type fakeTokens struct {
	resource string
	err      error
	ip       string
}

func (f *fakeTokens) VerifyBearer(ctx context.Context, token, resource string) (*contract.Principal, error) {
	f.resource = resource
	f.ip = registry.RequestInfoFrom(ctx).IP
	if f.err != nil {
		return nil, f.err
	}
	if token != "good" {
		return nil, contract.Errorf(contract.CodeUnauthenticated, "令牌无效")
	}
	return &contract.Principal{UserID: userA, ClientID: "pat:abc", Scopes: []string{"app:crm:read"}, Channel: contract.ChannelMCP}, nil
}

func newBearerServer(t *testing.T, reg *fakeReg, tok contract.TokenVerifier) http.Handler {
	t.Helper()
	s, err := New(Options{Registry: reg, Sessions: fakeSessions{}, Tokens: tok, PublicURL: site + "/"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func bearer(tok string) reqOpt {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }
}

// ADR-080：带 Bearer 时走令牌认证，通道为 api，不校验 Origin，忽略 Cookie。
func TestBearerCall(t *testing.T) {
	reg := &fakeReg{res: &contract.Result{Value: map[string]any{"ok": true}}}
	tok := &fakeTokens{}
	h := newBearerServer(t, reg, tok)
	resp, _, raw := do(t, h, http.MethodPost, "/api/call/crm.customer.query", `{}`, bearer("good"), func(r *http.Request) { r.Header.Del("Origin") })
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, raw)
	}
	p := reg.calls[0].p
	if p.Channel != contract.ChannelAPI || p.ClientID != "pat:abc" || p.Scopes[0] != "app:crm:read" {
		t.Fatalf("Principal: %+v", p)
	}
	if tok.resource != site+"/api" {
		t.Fatalf("资源标识: %s", tok.resource)
	}
	if tok.ip != "10.1.2.3" {
		t.Fatalf("校验令牌时可取得客户端 IP: %q", tok.ip)
	}
	// 跨站 Origin 也不拒绝（Bearer 不受 CSRF 影响）
	resp, _, _ = do(t, h, http.MethodPost, "/api/call/crm.customer.query", `{}`, bearer("good"), withOrigin("https://evil.example.com"))
	if resp.StatusCode != 200 {
		t.Fatalf("Bearer 不校验 Origin: %d", resp.StatusCode)
	}
	// 测试环境请求头照常生效
	_, _, _ = do(t, h, http.MethodPost, "/api/call/crm.customer.query", `{}`, bearer("good"), func(r *http.Request) { r.Header.Set(HeaderEnv, "test") })
	if reg.calls[len(reg.calls)-1].p.Env != contract.EnvTest {
		t.Fatal("ZeoKeel-Env")
	}
}

func TestBearerInvalid(t *testing.T) {
	reg := &fakeReg{res: &contract.Result{Value: 1}}
	h := newBearerServer(t, reg, &fakeTokens{})
	// 无效令牌：即使带有效 Cookie 也返回 401
	for _, path := range []string{"/api/call/x.y", "/api/capabilities", "/api/openapi.json"} {
		method, body := http.MethodGet, ""
		if strings.HasPrefix(path, "/api/call") {
			method, body = http.MethodPost, "{}"
		}
		resp, m, _ := do(t, h, method, path, body, bearer("bad"))
		if resp.StatusCode != 401 || m["code"] != "unauthenticated" {
			t.Errorf("%s: %d", path, resp.StatusCode)
		}
		wa := resp.Header.Get("WWW-Authenticate")
		if !strings.Contains(wa, `Bearer error="invalid_token"`) || !strings.Contains(wa, site+"/.well-known/oauth-protected-resource/api") {
			t.Errorf("WWW-Authenticate: %q", wa)
		}
	}
	if len(reg.calls) != 0 {
		t.Fatal("认证失败不调用")
	}
	// 未配置令牌校验：Bearer 一律 401
	resp, _, _ := do(t, newServer(t, reg, nil), http.MethodGet, "/api/capabilities", "", bearer("good"))
	if resp.StatusCode != 401 {
		t.Fatalf("未配置 Tokens: %d", resp.StatusCode)
	}
	// 空令牌
	resp, _, _ = do(t, h, http.MethodGet, "/api/capabilities", "", bearer(""))
	if resp.StatusCode != 401 {
		t.Fatalf("空令牌: %d", resp.StatusCode)
	}
	// 校验依赖不可用：不是 401
	resp, m, _ := do(t, newBearerServer(t, reg, &fakeTokens{err: contract.Errorf(contract.CodeUnavailable, "校验用户状态失败")}), http.MethodGet, "/api/capabilities", "", bearer("good"))
	if resp.StatusCode != 503 || m["code"] != "unavailable" {
		t.Fatalf("依赖不可用: %d %v", resp.StatusCode, m)
	}
	resp, m, raw := do(t, newBearerServer(t, reg, &fakeTokens{err: errors.New("pg down")}), http.MethodGet, "/api/capabilities", "", bearer("good"))
	if resp.StatusCode != 500 || m["code"] != "internal" || strings.Contains(raw, "pg down") {
		t.Fatalf("内部错误: %d %s", resp.StatusCode, raw)
	}
}

// 其他认证方案（如 Basic）不当作令牌，仍按会话处理。
func TestNonBearerAuthorizationIgnored(t *testing.T) {
	reg := &fakeReg{res: &contract.Result{Value: 1}}
	h := newBearerServer(t, reg, &fakeTokens{})
	resp, _, _ := do(t, h, http.MethodGet, "/api/capabilities", "", func(r *http.Request) { r.Header.Set("Authorization", "Basic eDp5") })
	if resp.StatusCode != 200 || reg.listP.Channel != contract.ChannelUI {
		t.Fatalf("%d", resp.StatusCode)
	}
}

// OpenAPI 文档声明 session、bearer、oauth2 三种认证，每个操作写 security 与 x-zeokeel-scopes。
func TestOpenAPISecuritySchemes(t *testing.T) {
	reg := &fakeReg{caps: []*registry.Capability{mustCap(t, "crm.opportunity.query", "crm", contract.KindQuery)}}
	h := newBearerServer(t, reg, &fakeTokens{})
	resp, m, raw := do(t, h, http.MethodGet, "/api/openapi.json", "", bearer("good"))
	if resp.StatusCode != 200 {
		t.Fatal(raw)
	}
	if reg.listP.Channel != contract.ChannelAPI {
		t.Fatal("以 Bearer 请求时按 API 通道列出能力")
	}
	ss := m["components"].(map[string]any)["securitySchemes"].(map[string]any)
	if ss["bearer"].(map[string]any)["scheme"] != "bearer" || ss["session"] == nil {
		t.Fatalf("securitySchemes: %v", ss)
	}
	flows := ss["oauth2"].(map[string]any)["flows"].(map[string]any)["clientCredentials"].(map[string]any)
	if flows["tokenUrl"] != site+"/oauth/token" {
		t.Fatalf("oauth2: %v", flows)
	}
	op := m["paths"].(map[string]any)["/api/call/crm.opportunity.query"].(map[string]any)["post"].(map[string]any)
	scopes := op["x-zeokeel-scopes"].([]any)
	if len(scopes) == 0 || scopes[0] != "app:crm:read" {
		t.Fatalf("x-zeokeel-scopes: %v", scopes)
	}
	sec := op["security"].([]any)
	if len(sec) != 3 {
		t.Fatalf("security: %v", sec)
	}
	if _, ok := op["responses"].(map[string]any)["401"]; !ok {
		t.Fatal("401 响应")
	}
}
