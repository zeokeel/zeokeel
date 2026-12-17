package federation

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
)

// fakeAS 是本地 mock 授权服务器（MCP 授权规范 2025-11-25，ADR-377～380）：
// 元数据、动态注册、授权（模拟浏览器同意）、令牌（授权码 + PKCE、刷新）。
type fakeAS struct {
	t   *testing.T
	srv *httptest.Server
	mu  sync.Mutex
	// issuerPath 是签发者路径（如 /tenant1）；元数据按规范在 /.well-known/oauth-authorization-server<issuerPath> 提供。
	issuerPath string
	// metaPath 非空时元数据只在该路径提供（用于测试其他发现地址）。
	metaPath string
	// noRegistration 为 true 时元数据不带 registration_endpoint。
	noRegistration bool
	// noPKCE 为 true 时元数据不带 code_challenge_methods_supported。
	noPKCE bool
	// expiresIn 是签发访问令牌的有效秒数（0 为 3600）。
	expiresIn int
	// refreshInvalid 为 true 时刷新一律 invalid_grant。
	refreshInvalid bool

	clients  map[string]fakeASClient // client_id → 注册信息
	codes    map[string]fakeASCode
	access   map[string]bool
	refresh  map[string]bool
	n        int
	regs     []map[string]any // 收到的注册请求
	tokForms []url.Values     // 收到的令牌请求
}

type fakeASClient struct {
	RedirectURIs []string
	Secret       string
}

type fakeASCode struct {
	ClientID, Challenge, RedirectURI, Resource, Scope string
}

func newFakeAS(t *testing.T) *fakeAS {
	t.Helper()
	a := &fakeAS{t: t, clients: map[string]fakeASClient{}, codes: map[string]fakeASCode{}, access: map[string]bool{}, refresh: map[string]bool{}}
	a.srv = httptest.NewServer(http.HandlerFunc(a.serve))
	t.Cleanup(a.srv.Close)
	return a
}

func (a *fakeAS) issuer() string { return a.srv.URL + a.issuerPath }

func (a *fakeAS) metadata() map[string]any {
	m := map[string]any{
		"issuer":                   a.issuer(),
		"authorization_endpoint":   a.srv.URL + "/authorize",
		"token_endpoint":           a.srv.URL + "/token",
		"response_types_supported": []string{"code"},
	}
	if !a.noRegistration {
		m["registration_endpoint"] = a.srv.URL + "/register"
	}
	if !a.noPKCE {
		m["code_challenge_methods_supported"] = []string{"S256"}
	}
	return m
}

func (a *fakeAS) serve(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	metaPath := a.metaPath
	if metaPath == "" {
		metaPath = "/.well-known/oauth-authorization-server" + a.issuerPath
	}
	writeJSON := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	switch {
	case r.URL.Path == metaPath:
		writeJSON(200, a.metadata())
	case r.URL.Path == "/register" && !a.noRegistration:
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		a.regs = append(a.regs, in)
		a.n++
		id := fmt.Sprintf("dyn-client-%d", a.n)
		var uris []string
		for _, u := range in["redirect_uris"].([]any) {
			uris = append(uris, u.(string))
		}
		a.clients[id] = fakeASClient{RedirectURIs: uris}
		writeJSON(201, map[string]any{"client_id": id, "redirect_uris": uris, "token_endpoint_auth_method": "none"})
	case r.URL.Path == "/token":
		_ = r.ParseForm()
		f := r.PostForm
		a.tokForms = append(a.tokForms, f)
		switch f.Get("grant_type") {
		case "authorization_code":
			c, ok := a.codes[f.Get("code")]
			delete(a.codes, f.Get("code"))
			sum := sha256.Sum256([]byte(f.Get("code_verifier")))
			if !ok || c.ClientID != f.Get("client_id") || c.RedirectURI != f.Get("redirect_uri") ||
				c.Challenge != base64.RawURLEncoding.EncodeToString(sum[:]) || c.Resource != f.Get("resource") {
				writeJSON(400, map[string]any{"error": "invalid_grant"})
				return
			}
			writeJSON(200, a.issueLocked())
		case "refresh_token":
			if a.refreshInvalid || !a.refresh[f.Get("refresh_token")] {
				writeJSON(400, map[string]any{"error": "invalid_grant"})
				return
			}
			delete(a.refresh, f.Get("refresh_token")) // 刷新令牌轮换
			writeJSON(200, a.issueLocked())
		default:
			writeJSON(400, map[string]any{"error": "unsupported_grant_type"})
		}
	default:
		http.NotFound(w, r)
	}
}

func (a *fakeAS) issueLocked() map[string]any {
	a.n++
	at, rt := fmt.Sprintf("at-%d", a.n), fmt.Sprintf("rt-%d", a.n)
	a.access[at], a.refresh[rt] = true, true
	exp := a.expiresIn
	if exp == 0 {
		exp = 3600
	}
	return map[string]any{"access_token": at, "refresh_token": rt, "token_type": "Bearer", "expires_in": exp}
}

// approve 模拟员工在浏览器里同意授权：校验授权地址参数，返回回调里的 code 与 state。
func (a *fakeAS) approve(authorizeURL string) (code, state string) {
	a.t.Helper()
	u, err := url.Parse(authorizeURL)
	if err != nil {
		a.t.Fatal(err)
	}
	q := u.Query()
	if q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" ||
		q.Get("state") == "" || q.Get("resource") == "" || q.Get("client_id") == "" {
		a.t.Fatalf("授权地址缺少必需参数：%s", authorizeURL)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.n++
	code = fmt.Sprintf("code-%d", a.n)
	a.codes[code] = fakeASCode{ClientID: q.Get("client_id"), Challenge: q.Get("code_challenge"), RedirectURI: q.Get("redirect_uri"),
		Resource: q.Get("resource"), Scope: q.Get("scope")}
	return code, q.Get("state")
}

func (a *fakeAS) validAccess(tok string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.access[tok]
}

// revokeAccess 让已签发的访问令牌全部失效（模拟对方服务提前吊销）。
func (a *fakeAS) revokeAccess() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.access = map[string]bool{}
}

func (a *fakeAS) set(fn func(a *fakeAS)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	fn(a)
}

func (a *fakeAS) lastTokenForm() url.Values {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.tokForms) == 0 {
		return nil
	}
	return a.tokForms[len(a.tokForms)-1]
}

func (a *fakeAS) registrations() []map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]map[string]any(nil), a.regs...)
}

// protectedMCP 返回一个受 fakeAS 保护的 fake MCP：401 带 resource_metadata，元数据在带路径的 well-known 地址。
func protectedMCP(t *testing.T, as *fakeAS) *fakeMCP {
	t.Helper()
	m := newFakeMCP(t, objSchemaTool("get_issue", "读取工单", readOnlyAnn()))
	m.tokenOK = as.validAccess
	prm := m.origin() + "/.well-known/oauth-protected-resource/mcp"
	m.wwwAuth = `Bearer resource_metadata="` + prm + `", scope="issues:read"`
	m.jsonRoute("/.well-known/oauth-protected-resource/mcp", map[string]any{
		"resource": m.URL(), "authorization_servers": []string{as.issuer()}, "scopes_supported": []string{"issues:read", "issues:write"},
	})
	return m
}
