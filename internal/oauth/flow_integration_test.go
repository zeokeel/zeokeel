package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

// 集成测试共用一个 Keyring：signing_key 是平台全局表，各测试写入的密钥都要能解密。
var (
	sharedKROnce sync.Once
	sharedKR     *crypto.Keyring
	seq          atomic.Int64
)

func sharedKeyring(t testing.TB) *crypto.Keyring {
	sharedKROnce.Do(func() { sharedKR = testKeyring(t) })
	return sharedKR
}

// fakeSessions 以 Cookie sid 映射到会话用户。
type fakeSessions struct {
	mu    sync.Mutex
	users map[string]*contract.Principal
}

func (f *fakeSessions) VerifySession(r *http.Request) (*contract.Principal, error) {
	c, err := r.Cookie("sid")
	if err != nil {
		return nil, contract.Errorf(contract.CodeUnauthenticated, "未登录")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.users[c.Value]
	if !ok {
		return nil, contract.Errorf(contract.CodeUnauthenticated, "未登录")
	}
	return p, nil
}

type testEnv struct {
	t        *testing.T
	env      *storetest.Env
	srv      *Server
	ts       *httptest.Server
	http     *http.Client
	sessions *fakeSessions
	now      atomic.Pointer[time.Time]
	userID   uuid.UUID
	authTime time.Time
	clientID string
	redirect string
	issuer   string
	resource string
}

func (e *testEnv) clock() time.Time { return *e.now.Load() }
func (e *testEnv) advance(d time.Duration) {
	n := e.clock().Add(d)
	e.now.Store(&n)
}

func (e *testEnv) tx(fn func(ctx context.Context, tx pgx.Tx) error) {
	e.t.Helper()
	if err := store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, fn); err != nil {
		e.t.Fatal(err)
	}
}

func (e *testEnv) exec(sql string, args ...any) {
	e.t.Helper()
	e.tx(func(ctx context.Context, tx pgx.Tx) error { _, err := tx.Exec(ctx, sql, args...); return err })
}

func (e *testEnv) newUser() uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	e.exec(`INSERT INTO platform.users (id, username, display_name, status, created_at, updated_at) VALUES ($1, $2, $2, 'active', now(), now())`,
		id, fmt.Sprintf("oauthuser%d", seq.Add(1)))
	return id
}

func newEnv(t *testing.T, mod ...func(*Options)) *testEnv {
	t.Helper()
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := &testEnv{t: t, env: storetest.New(t), sessions: &fakeSessions{users: map[string]*contract.Principal{}}}
	n := time.Now().UTC().Truncate(time.Second)
	e.now.Store(&n)
	kr := sharedKeyring(t)
	key, err := GenerateSigningKey(kr, testDEK)
	if err != nil {
		t.Fatal(err)
	}
	e.exec(`INSERT INTO platform.signing_key (kid, alg, private_key, public_jwk, status, created_at) VALUES ($1, $2, $3, $4, $5, now())`,
		key.KID, key.Alg, key.PrivateKey, []byte(key.PublicJWK), key.Status)

	e.userID = e.newUser()
	e.authTime = n.Add(-30 * time.Minute)
	e.sessions.users["s1"] = &contract.Principal{UserID: e.userID, ClientID: "web-console", Channel: contract.ChannelUI, AuthTime: e.authTime}
	e.clientID = fmt.Sprintf("test-client-%d", seq.Add(1))
	e.redirect = "https://client.example.com/cb"
	e.exec(`INSERT INTO platform.oauth_client (id, kind, name, redirect_uris, status, created_at) VALUES ($1, 'registered', '测试客户端', $2, 'active', now())`,
		e.clientID, []string{e.redirect, "http://127.0.0.1:7777/cb"})

	mux := http.NewServeMux()
	e.ts = httptest.NewServer(mux)
	t.Cleanup(e.ts.Close)
	e.issuer = e.ts.URL
	e.resource = e.ts.URL + "/mcp/platform"
	opts := Options{DB: e.env.Runtime, Keyring: kr, PublicURL: e.ts.URL, Sessions: e.sessions, Now: e.clock}
	for _, m := range mod {
		m(&opts)
	}
	e.srv, err = New(opts)
	if err != nil {
		t.Fatal(err)
	}
	e.srv.Register(mux)
	e.http = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return e
}

func pkcePair() (verifier, challenge string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	verifier = base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

type authParams map[string]string

func (e *testEnv) authorizeURL(p authParams) string {
	q := url.Values{}
	for k, v := range p {
		if v != "" {
			q.Set(k, v)
		}
	}
	return e.ts.URL + "/oauth/authorize?" + q.Encode()
}

func (e *testEnv) defaultAuth(challenge string) authParams {
	return authParams{
		"response_type": "code", "client_id": e.clientID, "redirect_uri": e.redirect,
		"scope": "platform:read offline_access", "resource": e.resource, "state": "st-1",
		"code_challenge": challenge, "code_challenge_method": "S256",
	}
}

func (e *testEnv) get(rawURL string, sid string) *http.Response {
	e.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, rawURL, nil)
	if sid != "" {
		req.AddCookie(&http.Cookie{Name: "sid", Value: sid})
	}
	resp, err := e.http.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func (e *testEnv) location(resp *http.Response) *url.URL {
	e.t.Helper()
	if resp.StatusCode != http.StatusFound {
		e.t.Fatalf("期望 302，实际 %d", resp.StatusCode)
	}
	u, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		e.t.Fatal(err)
	}
	return u
}

func (e *testEnv) principal() *contract.Principal { return e.sessions.users["s1"] }

// authorizeAndConsent 走完授权与同意，返回授权码。
func (e *testEnv) authorizeAndConsent(challenge string) string {
	e.t.Helper()
	loc := e.location(e.get(e.authorizeURL(e.defaultAuth(challenge)), "s1"))
	if strings.HasPrefix(loc.Path, "/consent/") {
		id := strings.TrimPrefix(loc.Path, "/consent/")
		red, err := e.srv.DecideConsent(context.Background(), e.principal(), id, true)
		if err != nil {
			e.t.Fatal(err)
		}
		loc, _ = url.Parse(red)
	}
	code := loc.Query().Get("code")
	if code == "" {
		e.t.Fatalf("未得到授权码: %s", loc)
	}
	return code
}

type tokenResp struct {
	Status       int
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope"`
	Error        string `json:"error"`
}

func (e *testEnv) postForm(path string, form url.Values, basic ...string) tokenResp {
	e.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, e.ts.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if len(basic) == 2 {
		req.SetBasicAuth(basic[0], basic[1])
	}
	resp, err := e.http.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var out tokenResp
	_ = json.Unmarshal(b, &out)
	out.Status = resp.StatusCode
	return out
}

func (e *testEnv) exchange(code, verifier string, extra url.Values) tokenResp {
	f := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {e.redirect},
		"client_id": {e.clientID}, "code_verifier": {verifier}, "resource": {e.resource}}
	for k, v := range extra {
		if v[0] == "" {
			f.Del(k)
		} else {
			f[k] = v
		}
	}
	return e.postForm("/oauth/token", f)
}

func (e *testEnv) refresh(rt string) tokenResp {
	return e.postForm("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt}, "client_id": {e.clientID}, "resource": {e.resource}})
}

func TestAuthorizationCodeFlow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	verifier, challenge := pkcePair()

	loc := e.location(e.get(e.authorizeURL(e.defaultAuth(challenge)), "s1"))
	if !strings.HasPrefix(loc.Path, "/consent/") {
		t.Fatalf("首次授权应跳转到确认页: %s", loc)
	}
	id := strings.TrimPrefix(loc.Path, "/consent/")

	// 确认页数据：只有本人可读
	v, err := e.srv.ConsentRequest(ctx, e.principal(), id)
	if err != nil {
		t.Fatal(err)
	}
	if v.ClientID != e.clientID || v.ClientName != "测试客户端" || v.RedirectHost != "client.example.com" || v.Resource != e.resource ||
		!slices.Equal(v.Scopes, []string{"platform:read", "offline_access"}) || v.LocalhostWarning {
		t.Fatalf("确认页数据错误: %+v", v)
	}
	other := &contract.Principal{UserID: e.newUser(), AuthTime: e.clock()}
	if _, err := e.srv.ConsentRequest(ctx, other, id); !isCode(err, contract.CodeNotFound) {
		t.Fatalf("他人不能读取授权请求: %v", err)
	}
	if _, err := e.srv.DecideConsent(ctx, other, id, true); !isCode(err, contract.CodeNotFound) {
		t.Fatalf("他人不能同意授权请求: %v", err)
	}

	red, err := e.srv.DecideConsent(ctx, e.principal(), id, true)
	if err != nil {
		t.Fatal(err)
	}
	cb, _ := url.Parse(red)
	if cb.Host != "client.example.com" || cb.Query().Get("state") != "st-1" || cb.Query().Get("iss") != e.issuer || cb.Query().Get("code") == "" {
		t.Fatalf("授权响应错误（需含 code、state、iss）: %s", red)
	}
	if _, err := e.srv.ConsentRequest(ctx, e.principal(), id); !isCode(err, contract.CodeNotFound) {
		t.Fatal("签发授权码后授权请求应删除")
	}

	tr := e.exchange(cb.Query().Get("code"), verifier, nil)
	if tr.Status != 200 || tr.TokenType != "Bearer" || tr.ExpiresIn != 600 || tr.AccessToken == "" || tr.RefreshToken == "" {
		t.Fatalf("令牌响应错误: %+v", tr)
	}
	p, err := e.srv.VerifyBearer(ctx, tr.AccessToken, e.resource+"/")
	if err != nil {
		t.Fatal(err)
	}
	if p.UserID != e.userID || p.ClientID != e.clientID || !slices.Contains(p.Scopes, "platform:read") || p.Channel != contract.ChannelMCP ||
		!p.AuthTime.Equal(e.authTime) {
		t.Fatalf("Principal 错误: %+v", p)
	}
	// aud 精确绑定
	if _, err := e.srv.VerifyBearer(ctx, tr.AccessToken, e.ts.URL+"/mcp/apps/crm"); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatalf("aud 不符应拒绝: %v", err)
	}
	// 过期
	e.advance(11 * time.Minute)
	if _, err := e.srv.VerifyBearer(ctx, tr.AccessToken, e.resource); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatalf("过期令牌应拒绝: %v", err)
	}

	// 已同意且 scope 不扩大：直接签发授权码
	loc = e.location(e.get(e.authorizeURL(e.defaultAuth(challenge)), "s1"))
	if loc.Host != "client.example.com" || loc.Query().Get("code") == "" || loc.Query().Get("iss") != e.issuer {
		t.Fatalf("已同意的客户端应直接回调: %s", loc)
	}
	// scope 扩大：重新询问
	p2 := e.defaultAuth(challenge)
	p2["scope"] = "platform:write"
	if loc := e.location(e.get(e.authorizeURL(p2), "s1")); !strings.HasPrefix(loc.Path, "/consent/") {
		t.Fatalf("scope 扩大应重新询问: %s", loc)
	}
}

func isCode(err error, c contract.Code) bool {
	var ce *contract.Error
	return errors.As(err, &ce) && ce.Code == c
}

func TestAuthorizeErrors(t *testing.T) {
	e := newEnv(t)
	_, challenge := pkcePair()
	redirected := []struct {
		name string
		mod  authParams
		want string
	}{
		{"缺少 PKCE", authParams{"code_challenge": "", "code_challenge_method": ""}, "invalid_request"},
		{"缺省 method", authParams{"code_challenge_method": ""}, "invalid_request"},
		{"plain", authParams{"code_challenge_method": "plain"}, "invalid_request"},
		{"缺少 resource", authParams{"resource": ""}, "invalid_target"},
		{"外部 resource", authParams{"resource": "https://evil.example.com/mcp/platform"}, "invalid_target"},
		{"不存在的应用", authParams{"resource": e.ts.URL + "/mcp/apps/nosuchapp"}, "invalid_target"},
		{"其他端点的 scope", authParams{"scope": "app:crm:read"}, "invalid_scope"},
		{"未知 scope", authParams{"scope": "platform:read admin"}, "invalid_scope"},
		{"response_type", authParams{"response_type": "token"}, "unauthorized_client"}, // op 先按客户端登记的 response_types 拒绝
	}
	for _, c := range redirected {
		t.Run(c.name, func(t *testing.T) {
			p := e.defaultAuth(challenge)
			for k, v := range c.mod {
				p[k] = v
			}
			loc := e.location(e.get(e.authorizeURL(p), "s1"))
			if loc.Host != "client.example.com" || loc.Query().Get("error") != c.want || loc.Query().Get("state") != "st-1" || loc.Query().Get("iss") != e.issuer {
				t.Fatalf("期望错误回调 %s（含 state、iss），实际 %s", c.want, loc)
			}
		})
	}
	rendered := []struct {
		name string
		mod  authParams
	}{
		{"未登记的 redirect_uri", authParams{"redirect_uri": "https://client.example.com/other"}},
		{"本机回调端口不同", authParams{"redirect_uri": "http://127.0.0.1:7778/cb"}},
		{"未知客户端", authParams{"client_id": "no-such-client"}},
	}
	for _, c := range rendered {
		t.Run(c.name, func(t *testing.T) {
			p := e.defaultAuth(challenge)
			for k, v := range c.mod {
				p[k] = v
			}
			if resp := e.get(e.authorizeURL(p), "s1"); resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("不得重定向，期望 400，实际 %d %s", resp.StatusCode, resp.Header.Get("Location"))
			}
		})
	}
	// 本机回调（精确匹配）可用
	p := e.defaultAuth(challenge)
	p["redirect_uri"] = "http://127.0.0.1:7777/cb"
	if loc := e.location(e.get(e.authorizeURL(p), "s1")); !strings.HasPrefix(loc.Path, "/consent/") {
		t.Fatalf("精确匹配的本机回调应接受: %s", loc)
	}
}

func TestLoginRedirectAndResume(t *testing.T) {
	e := newEnv(t)
	_, challenge := pkcePair()
	loc := e.location(e.get(e.authorizeURL(e.defaultAuth(challenge)), ""))
	if loc.Path != "/login" {
		t.Fatalf("未登录应跳转登录页: %s", loc)
	}
	ret := loc.Query().Get("return_to")
	if !strings.HasPrefix(ret, "/oauth/authorize?") {
		t.Fatalf("return_to 应为站内授权恢复地址: %s", ret)
	}
	// 未登录访问恢复地址：仍跳转登录
	if l := e.location(e.get(e.ts.URL+ret, "")); l.Path != "/login" {
		t.Fatalf("未登录恢复应跳转登录: %s", l)
	}
	l := e.location(e.get(e.ts.URL+ret, "s1"))
	if !strings.HasPrefix(l.Path, "/consent/") {
		t.Fatalf("登录后应跳转确认页: %s", l)
	}
	id := strings.TrimPrefix(l.Path, "/consent/")
	if _, err := e.srv.ConsentRequest(context.Background(), e.principal(), id); err != nil {
		t.Fatalf("登录后授权请求应属于当前用户: %v", err)
	}
	// 另一个用户不能接管
	e.sessions.users["s2"] = &contract.Principal{UserID: e.newUser(), AuthTime: e.clock()}
	if resp := e.get(e.ts.URL+ret, "s2"); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("他人恢复授权请求应 400，实际 %d", resp.StatusCode)
	}
	// 过期
	e.advance(11 * time.Minute)
	if resp := e.get(e.ts.URL+ret, "s1"); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("过期授权请求应 400，实际 %d", resp.StatusCode)
	}
}

func TestDenyConsent(t *testing.T) {
	e := newEnv(t)
	_, challenge := pkcePair()
	loc := e.location(e.get(e.authorizeURL(e.defaultAuth(challenge)), "s1"))
	red, err := e.srv.DecideConsent(context.Background(), e.principal(), strings.TrimPrefix(loc.Path, "/consent/"), false)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(red)
	if u.Query().Get("error") != "access_denied" || u.Query().Get("state") != "st-1" || u.Query().Get("iss") != e.issuer {
		t.Fatalf("拒绝应回调 access_denied: %s", red)
	}
}

func TestTokenErrors(t *testing.T) {
	e := newEnv(t)
	verifier, challenge := pkcePair()
	// 错误的 verifier 必须与正确值不同：32 字节的 base64url 末位只有 16 种取值，固定改成 "A" 时约 1/16 的概率与原值相同。
	last := byte('A')
	if verifier[len(verifier)-1] == last {
		last = 'B'
	}
	wrongVerifier := verifier[:len(verifier)-1] + string(last)
	cases := []struct {
		name  string
		extra url.Values
		want  string
	}{
		{"verifier 错误", url.Values{"code_verifier": {wrongVerifier}}, "invalid_grant"},
		{"缺少 verifier", url.Values{"code_verifier": {""}}, "invalid_grant"},
		{"redirect_uri 不同", url.Values{"redirect_uri": {"http://127.0.0.1:7777/cb"}}, "invalid_grant"},
		{"resource 不符", url.Values{"resource": {e.ts.URL + "/mcp/apps/crm"}}, "invalid_target"},
		{"其他客户端", url.Values{"client_id": {"no-such-client"}}, "invalid_client"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code := e.authorizeAndConsent(challenge)
			if tr := e.exchange(code, verifier, c.extra); tr.Error != c.want {
				t.Fatalf("期望 %s，实际 %+v", c.want, tr)
			}
		})
	}
	t.Run("授权码过期", func(t *testing.T) {
		code := e.authorizeAndConsent(challenge)
		e.advance(61 * time.Second)
		if tr := e.exchange(code, verifier, nil); tr.Error != "invalid_grant" {
			t.Fatalf("过期授权码应失败: %+v", tr)
		}
	})
	t.Run("省略 resource 时使用授权时绑定的资源", func(t *testing.T) {
		code := e.authorizeAndConsent(challenge)
		tr := e.exchange(code, verifier, url.Values{"resource": {""}})
		if tr.Status != 200 {
			t.Fatalf("%+v", tr)
		}
		if _, err := e.srv.VerifyBearer(context.Background(), tr.AccessToken, e.resource); err != nil {
			t.Fatal(err)
		}
	})
}

func TestCodeReplayRevokesFamily(t *testing.T) {
	e := newEnv(t)
	verifier, challenge := pkcePair()
	code := e.authorizeAndConsent(challenge)
	tr := e.exchange(code, verifier, nil)
	if tr.Status != 200 {
		t.Fatalf("%+v", tr)
	}
	if again := e.exchange(code, verifier, nil); again.Error != "invalid_grant" {
		t.Fatalf("重放授权码应失败: %+v", again)
	}
	if r := e.refresh(tr.RefreshToken); r.Error != "invalid_grant" {
		t.Fatalf("重放授权码后该族的刷新令牌应被吊销: %+v", r)
	}
}

func TestRefreshRotationAndReuse(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	verifier, challenge := pkcePair()
	tr := e.exchange(e.authorizeAndConsent(challenge), verifier, nil)
	e.advance(5 * time.Minute)
	r1 := e.refresh(tr.RefreshToken)
	if r1.Status != 200 || r1.RefreshToken == "" || r1.RefreshToken == tr.RefreshToken || r1.AccessToken == "" {
		t.Fatalf("刷新应轮换: %+v", r1)
	}
	p, err := e.srv.VerifyBearer(ctx, r1.AccessToken, e.resource)
	if err != nil {
		t.Fatal(err)
	}
	if !p.AuthTime.Equal(e.authTime) {
		t.Fatalf("刷新后 auth_time 应沿用: %v", p.AuthTime)
	}
	// 缩小 scope 可以；扩大不行
	r2 := e.postForm("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {r1.RefreshToken}, "client_id": {e.clientID}, "scope": {"platform:write"}})
	if r2.Error != "invalid_scope" {
		t.Fatalf("刷新时扩大 scope 应失败: %+v", r2)
	}
	r3 := e.postForm("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {r1.RefreshToken}, "client_id": {e.clientID}, "resource": {e.ts.URL + "/mcp/apps/crm"}})
	if r3.Error != "invalid_target" {
		t.Fatalf("刷新时 resource 不符应失败: %+v", r3)
	}
	// 重用旧令牌：整族吊销
	if r := e.refresh(tr.RefreshToken); r.Error != "invalid_grant" {
		t.Fatalf("重用旧刷新令牌应失败: %+v", r)
	}
	if r := e.refresh(r1.RefreshToken); r.Error != "invalid_grant" {
		t.Fatalf("检测到重用后整族应吊销: %+v", r)
	}
}

func TestRefreshIdleAndAbsoluteExpiry(t *testing.T) {
	e := newEnv(t)
	verifier, challenge := pkcePair()
	tr := e.exchange(e.authorizeAndConsent(challenge), verifier, nil)
	e.advance(6 * 24 * time.Hour)
	r1 := e.refresh(tr.RefreshToken)
	if r1.Status != 200 {
		t.Fatalf("闲置 6 天仍可刷新: %+v", r1)
	}
	e.advance(7*24*time.Hour + time.Minute)
	if r := e.refresh(r1.RefreshToken); r.Error != "invalid_grant" {
		t.Fatalf("闲置超过 7 天应失效: %+v", r)
	}

	tr = e.exchange(e.authorizeAndConsent(challenge), verifier, nil)
	rt := tr.RefreshToken
	for _, d := range []int{6, 6, 6, 6, 5} { // 第 29 天
		e.advance(time.Duration(d) * 24 * time.Hour)
		r := e.refresh(rt)
		if r.Status != 200 {
			t.Fatalf("第 %d 天刷新: %+v", d, r)
		}
		rt = r.RefreshToken
	}
	e.advance(2 * 24 * time.Hour) // 共 31 天，闲置只有 2 天
	if r := e.refresh(rt); r.Error != "invalid_grant" {
		t.Fatalf("超过 30 天绝对有效期应失效: %+v", r)
	}
}

func TestNoRefreshWithoutOfflineAccess(t *testing.T) {
	e := newEnv(t)
	verifier, challenge := pkcePair()
	p := e.defaultAuth(challenge)
	p["scope"] = "platform:read"
	loc := e.location(e.get(e.authorizeURL(p), "s1"))
	red, err := e.srv.DecideConsent(context.Background(), e.principal(), strings.TrimPrefix(loc.Path, "/consent/"), true)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(red)
	tr := e.exchange(u.Query().Get("code"), verifier, nil)
	if tr.Status != 200 || tr.RefreshToken != "" {
		t.Fatalf("没有 offline_access 不签发刷新令牌: %+v", tr)
	}
}

func TestRevocationEndpoint(t *testing.T) {
	e := newEnv(t)
	verifier, challenge := pkcePair()
	tr := e.exchange(e.authorizeAndConsent(challenge), verifier, nil)
	if r := e.postForm("/oauth/revoke", url.Values{"token": {tr.RefreshToken}, "client_id": {e.clientID}}); r.Status != 200 {
		t.Fatalf("吊销应返回 200: %+v", r)
	}
	if r := e.refresh(tr.RefreshToken); r.Error != "invalid_grant" {
		t.Fatalf("吊销后刷新应失败: %+v", r)
	}
	// 未知令牌也返回 200（RFC 7009）
	if r := e.postForm("/oauth/revoke", url.Values{"token": {"nope"}, "client_id": {e.clientID}}); r.Status != 200 {
		t.Fatalf("%+v", r)
	}
}

func TestVerifierUserAndClientStatus(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	verifier, challenge := pkcePair()
	tr := e.exchange(e.authorizeAndConsent(challenge), verifier, nil)
	if _, err := e.srv.VerifyBearer(ctx, tr.AccessToken, e.resource); err != nil {
		t.Fatal(err)
	}
	// 停用用户：缓存期内仍通过，缓存过期（≤ 60 秒）后拒绝
	e.exec(`UPDATE platform.users SET status = 'disabled' WHERE id = $1`, e.userID)
	if _, err := e.srv.VerifyBearer(ctx, tr.AccessToken, e.resource); err != nil {
		t.Fatalf("缓存期内应仍通过: %v", err)
	}
	e.advance(61 * time.Second)
	if _, err := e.srv.VerifyBearer(ctx, tr.AccessToken, e.resource); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatalf("用户停用后应拒绝: %v", err)
	}
	e.exec(`UPDATE platform.users SET status = 'active' WHERE id = $1`, e.userID)
	e.srv.HandleEvent(store.Event{Type: store.EventAuthRevoked, User: e.userID.String()})
	if _, err := e.srv.VerifyBearer(ctx, tr.AccessToken, e.resource); err != nil {
		t.Fatalf("auth_revoked 事件应清除用户缓存: %v", err)
	}

	// 吊销客户端：刷新令牌吊销，事件使缓存失效后 access token 被拒绝
	e.tx(func(ctx context.Context, tx pgx.Tx) error { return RevokeClient(ctx, tx, e.clientID, e.clock()) })
	e.srv.HandleEvent(store.Event{Type: store.EventAuthRevoked, Client: e.clientID})
	if _, err := e.srv.VerifyBearer(ctx, tr.AccessToken, e.resource); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatalf("客户端吊销后应拒绝: %v", err)
	}
	if r := e.refresh(tr.RefreshToken); r.Error == "" {
		t.Fatalf("客户端吊销后刷新应失败: %+v", r)
	}
}

func TestRevokeConsentAndUser(t *testing.T) {
	e := newEnv(t)
	verifier, challenge := pkcePair()
	tr := e.exchange(e.authorizeAndConsent(challenge), verifier, nil)
	e.tx(func(ctx context.Context, tx pgx.Tx) error {
		return RevokeConsent(ctx, tx, e.userID.String(), e.clientID, e.resource, e.clock())
	})
	if r := e.refresh(tr.RefreshToken); r.Error != "invalid_grant" {
		t.Fatalf("撤销授权后刷新令牌应失效: %+v", r)
	}
	if loc := e.location(e.get(e.authorizeURL(e.defaultAuth(challenge)), "s1")); !strings.HasPrefix(loc.Path, "/consent/") {
		t.Fatalf("撤销授权后应重新询问: %s", loc)
	}

	tr = e.exchange(e.authorizeAndConsent(challenge), verifier, nil)
	e.tx(func(ctx context.Context, tx pgx.Tx) error {
		return RevokeUserGrants(ctx, tx, e.userID.String(), e.clock())
	})
	if r := e.refresh(tr.RefreshToken); r.Error != "invalid_grant" {
		t.Fatalf("停用用户后刷新令牌应失效: %+v", r)
	}
}

func TestMetadataEndpoints(t *testing.T) {
	e := newEnv(t)
	getJSON := func(path string) (int, map[string]any) {
		resp, err := http.Get(e.ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var m map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&m)
		return resp.StatusCode, m
	}
	for _, path := range []string{"/.well-known/oauth-authorization-server", "/.well-known/openid-configuration"} {
		st, m := getJSON(path)
		if st != 200 || m["issuer"] != e.issuer || m["authorization_endpoint"] != e.issuer+"/oauth/authorize" ||
			m["token_endpoint"] != e.issuer+"/oauth/token" || m["jwks_uri"] != e.issuer+"/oauth/jwks" || m["revocation_endpoint"] != e.issuer+"/oauth/revoke" {
			t.Fatalf("%s: %v", path, m)
		}
		if fmt.Sprint(m["code_challenge_methods_supported"]) != "[S256]" || m["client_id_metadata_document_supported"] != true ||
			m["authorization_response_iss_parameter_supported"] != true {
			t.Fatalf("%s 缺少必需字段: %v", path, m)
		}
		if _, ok := m["registration_endpoint"]; ok {
			t.Fatal("DCR 默认关闭，不应声明 registration_endpoint")
		}
	}
	st, m := getJSON("/.well-known/oauth-protected-resource/mcp/platform")
	if st != 200 || m["resource"] != e.resource || fmt.Sprint(m["authorization_servers"]) != "["+e.issuer+"]" ||
		fmt.Sprint(m["scopes_supported"]) != "[platform:read platform:write platform:admin offline_access]" {
		t.Fatalf("平台 PRM: %v", m)
	}
	app := e.env.NewApp(t)
	st, m = getJSON("/.well-known/oauth-protected-resource/mcp/apps/" + app)
	if st != 200 || m["resource"] != e.ts.URL+"/mcp/apps/"+app || fmt.Sprint(m["scopes_supported"]) != fmt.Sprintf("[app:%s:read app:%s:write app:%s:admin offline_access]", app, app, app) {
		t.Fatalf("应用 PRM: %v", m)
	}
	if st, _ := getJSON("/.well-known/oauth-protected-resource/mcp/apps/nosuchapp"); st != 404 {
		t.Fatalf("不存在的应用应 404，实际 %d", st)
	}
	st, m = getJSON("/oauth/jwks")
	keys, _ := m["keys"].([]any)
	if st != 200 || len(keys) == 0 {
		t.Fatalf("JWKS: %v", m)
	}
	for _, k := range keys {
		if km := k.(map[string]any); km["d"] != nil {
			t.Fatal("JWKS 不得包含私钥")
		}
	}

	// 应用端点：授权 + 令牌
	verifier, challenge := pkcePair()
	p := e.defaultAuth(challenge)
	p["resource"] = e.ts.URL + "/mcp/apps/" + app
	p["scope"] = "app:" + app + ":write"
	loc := e.location(e.get(e.authorizeURL(p), "s1"))
	red, err := e.srv.DecideConsent(context.Background(), e.principal(), strings.TrimPrefix(loc.Path, "/consent/"), true)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(red)
	tr := e.exchange(u.Query().Get("code"), verifier, url.Values{"resource": {p["resource"]}})
	pr, err := e.srv.VerifyBearer(context.Background(), tr.AccessToken, p["resource"])
	if err != nil || !slices.Equal(pr.Scopes, []string{"app:" + app + ":write"}) {
		t.Fatalf("应用端点令牌: %v %+v", err, pr)
	}
}

func TestCIMDClient(t *testing.T) {
	var doc atomic.Value
	var hits atomic.Int64
	cimd := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "max-age=300")
		_, _ = io.WriteString(w, doc.Load().(string))
	}))
	defer cimd.Close()
	pool := cimd.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	ob, err := outbound.New(outbound.Options{TLSConfig: cimd.Client().Transport.(*http.Transport).TLSClientConfig.Clone()})
	if err != nil {
		t.Fatal(err)
	}
	_ = pool
	e := newEnv(t, func(o *Options) { o.Outbound = ob })
	clientID := cimd.URL + fmt.Sprintf("/clients/%d.json", seq.Add(1))
	doc.Store(fmt.Sprintf(`{"client_id":%q,"client_name":"本机工具","redirect_uris":["http://127.0.0.1:9999/callback"],"token_endpoint_auth_method":"none"}`, clientID))

	verifier, challenge := pkcePair()
	p := e.defaultAuth(challenge)
	p["client_id"] = clientID
	p["redirect_uri"] = "http://127.0.0.1:9999/callback"
	loc := e.location(e.get(e.authorizeURL(p), "s1"))
	if !strings.HasPrefix(loc.Path, "/consent/") {
		t.Fatalf("CIMD 客户端应进入确认页: %s", loc)
	}
	v, err := e.srv.ConsentRequest(context.Background(), e.principal(), strings.TrimPrefix(loc.Path, "/consent/"))
	if err != nil {
		t.Fatal(err)
	}
	if v.ClientName != "本机工具" || v.ClientDomain != "127.0.0.1" || v.RedirectHost != "127.0.0.1" || !v.LocalhostWarning {
		t.Fatalf("CIMD 确认页数据: %+v", v)
	}
	red, err := e.srv.DecideConsent(context.Background(), e.principal(), v.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(red)
	tr := e.postForm("/oauth/token", url.Values{"grant_type": {"authorization_code"}, "code": {u.Query().Get("code")},
		"redirect_uri": {p["redirect_uri"]}, "client_id": {clientID}, "code_verifier": {verifier}, "resource": {e.resource}})
	if tr.Status != 200 {
		t.Fatalf("CIMD 客户端兑换令牌: %+v", tr)
	}
	// 缓存未过期：不再拉取
	before := hits.Load()
	e.get(e.authorizeURL(p), "s1")
	if hits.Load() != before {
		t.Fatal("缓存未过期时不应重新拉取")
	}

	// 文档 client_id 不一致：拒绝
	bad := cimd.URL + fmt.Sprintf("/clients/%d.json", seq.Add(1))
	doc.Store(fmt.Sprintf(`{"client_id":%q,"redirect_uris":["http://127.0.0.1:9999/callback"]}`, bad+"x"))
	p["client_id"] = bad
	if resp := e.get(e.authorizeURL(p), "s1"); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("client_id 不一致应拒绝，实际 %d", resp.StatusCode)
	}

	// 白名单
	e.tx(func(ctx context.Context, tx pgx.Tx) error {
		return store.PutSetting(ctx, tx, SettingCIMDAllowedDomains, []string{"example.com"}, "", time.Now())
	})
	t.Cleanup(func() { e.exec(`DELETE FROM platform.setting WHERE key = $1`, SettingCIMDAllowedDomains) })
	p["client_id"] = clientID
	if resp := e.get(e.authorizeURL(p), "s1"); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("不在白名单中的 CIMD 客户端应拒绝，实际 %d", resp.StatusCode)
	}
}

func TestClientCredentials(t *testing.T) {
	e := newEnv(t)
	svcUser := e.newUser()
	e.exec(`UPDATE platform.users SET is_service = true WHERE id = $1`, svcUser)
	secret := "svc-secret-0123456789"
	id := fmt.Sprintf("svc-%d", seq.Add(1))
	e.exec(`INSERT INTO platform.oauth_client (id, kind, name, secret_hash, service_user_id, status, created_at) VALUES ($1, 'service', 'svc', $2, $3, 'active', now())`,
		id, HashClientSecret(secret), svcUser)
	form := url.Values{"grant_type": {"client_credentials"}, "scope": {"platform:read"}, "resource": {e.resource}}
	tr := e.postForm("/oauth/token", form, id, secret)
	if tr.Status != 200 || tr.RefreshToken != "" {
		t.Fatalf("client_credentials: %+v", tr)
	}
	p, err := e.srv.VerifyBearer(context.Background(), tr.AccessToken, e.resource)
	if err != nil || p.UserID != svcUser || p.ClientID != id {
		t.Fatalf("服务账号令牌: %v %+v", err, p)
	}
	if r := e.postForm("/oauth/token", form, id, "wrong"); r.Status != 401 || r.Error != "invalid_client" {
		t.Fatalf("错误密钥应 401 invalid_client: %+v", r)
	}
	// 非 service 客户端不能使用 client_credentials
	if r := e.postForm("/oauth/token", url.Values{"grant_type": {"client_credentials"}, "client_id": {e.clientID}, "scope": {"platform:read"}, "resource": {e.resource}}); r.Status == 200 {
		t.Fatalf("公共客户端不能使用 client_credentials: %+v", r)
	}
	// service 客户端不能走授权码
	_, challenge := pkcePair()
	pa := e.defaultAuth(challenge)
	pa["client_id"] = id
	resp := e.get(e.authorizeURL(pa), "s1")
	if resp.StatusCode == http.StatusFound && strings.HasPrefix(resp.Header.Get("Location"), "/consent/") {
		t.Fatal("service 客户端不能走授权码流程")
	}
}

func TestRotateSigningKeys(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	verifier, challenge := pkcePair()
	tr := e.exchange(e.authorizeAndConsent(challenge), verifier, nil)

	// 新密钥：旧的 active 变为 retiring，仍可校验
	if err := e.srv.RotateSigningKey(ctx, testDEK); err != nil {
		t.Fatal(err)
	}
	if _, err := e.srv.VerifyBearer(ctx, tr.AccessToken, e.resource); err != nil {
		t.Fatalf("retiring 密钥签发的令牌应仍可校验: %v", err)
	}
	tr2 := e.exchange(e.authorizeAndConsent(challenge), verifier, nil)
	if kidOf(tr2.AccessToken) == kidOf(tr.AccessToken) {
		t.Fatal("轮换后应使用新密钥签名")
	}
	var active int
	e.tx(func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.signing_key WHERE status = 'active'`).Scan(&active)
	})
	if active != 1 {
		t.Fatalf("轮换后只应有一个 active 密钥，实际 %d", active)
	}
}

func kidOf(tok string) string {
	h, _ := base64.RawURLEncoding.DecodeString(strings.Split(tok, ".")[0])
	var m map[string]string
	_ = json.Unmarshal(h, &m)
	return m["kid"]
}

func TestMaintainSigningKeys(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	count := func(status string) (n int) {
		e.tx(func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM platform.signing_key WHERE status = $1`, status).Scan(&n)
		})
		return n
	}
	if err := e.srv.RotateSigningKey(ctx, testDEK); err != nil {
		t.Fatal(err)
	}
	if count(KeyRetiring) == 0 {
		t.Fatal("轮换后应有 retiring 密钥")
	}
	// 未满 24 小时：retiring 保留
	if err := e.srv.MaintainSigningKeys(ctx, testDEK); err != nil {
		t.Fatal(err)
	}
	if count(KeyRetiring) == 0 {
		t.Fatal("24 小时内 retiring 密钥应保留")
	}
	e.advance(25 * time.Hour)
	if err := e.srv.MaintainSigningKeys(ctx, testDEK); err != nil {
		t.Fatal(err)
	}
	if count(KeyRetiring) != 0 || count(KeyActive) != 1 {
		t.Fatalf("满 24 小时后 retiring 应转为 retired: retiring=%d active=%d", count(KeyRetiring), count(KeyActive))
	}
	e.advance(SigningKeyMaxAge)
	if err := e.srv.MaintainSigningKeys(ctx, testDEK); err != nil {
		t.Fatal(err)
	}
	var newest time.Time
	e.tx(func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT max(created_at) FROM platform.signing_key WHERE status = 'active'`).Scan(&newest)
	})
	if !newest.Equal(e.clock()) || count(KeyRetiring) != 1 {
		t.Fatalf("满 90 天应轮换: newest=%v retiring=%d", newest, count(KeyRetiring))
	}
	e.srv.InvalidateAll()
	if _, err := e.srv.currentKey(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestSeedFirstPartyClient(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 2; i++ { // 幂等
		e.tx(func(ctx context.Context, tx pgx.Tx) error { return SeedFirstPartyClient(ctx, tx) })
	}
	var kind, status string
	e.tx(func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT kind, status FROM platform.oauth_client WHERE id = $1`, FirstPartyClientID).Scan(&kind, &status)
	})
	if kind != KindFirstParty || status != "active" {
		t.Fatalf("第一方客户端: %s %s", kind, status)
	}
	// 第一方客户端不能走授权码流程
	_, challenge := pkcePair()
	p := e.defaultAuth(challenge)
	p["client_id"] = FirstPartyClientID
	if resp := e.get(e.authorizeURL(p), "s1"); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("web-console 不能走授权码流程，实际 %d", resp.StatusCode)
	}
}
