package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/store"
)

// fakeIdP 是测试内的上游 OIDC 提供方：发现文档、授权码 + PKCE 令牌端点、JWKS、UserInfo。
type fakeIdP struct {
	t            *testing.T
	srv          *httptest.Server
	key          *ecdsa.PrivateKey
	clientID     string
	clientSecret string
	discovery    bool
	now          func() time.Time

	mu       sync.Mutex
	codes    map[string]fakeCode
	userinfo map[string]any
	// tamper 在签发前修改 ID Token 的声明（模拟恶意或错误的 IdP）。
	tamper func(map[string]any)
	// signWith 非空时用另一把密钥签名（签名无效）。
	signWith *ecdsa.PrivateKey
}

type fakeCode struct {
	challenge, nonce, redirect string
	claims                     map[string]any
}

func newFakeIdP(t *testing.T, discovery bool) *fakeIdP {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeIdP{t: t, key: key, clientID: "zeokeel-client", clientSecret: "idp-client-secret", discovery: discovery, codes: map[string]fakeCode{}, now: time.Now}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		if !f.discovery {
			http.NotFound(w, r)
			return
		}
		writeTestJSON(w, map[string]any{
			"issuer": f.srv.URL, "authorization_endpoint": f.srv.URL + "/authorize", "token_endpoint": f.srv.URL + "/token",
			"jwks_uri": f.srv.URL + "/jwks", "userinfo_endpoint": f.srv.URL + "/userinfo",
			"id_token_signing_alg_values_supported": []string{"ES256"},
		})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, r *http.Request) {
		writeTestJSON(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &f.key.PublicKey, KeyID: "idp-1", Algorithm: "ES256", Use: "sig"}}})
	})
	mux.HandleFunc("POST /token", f.handleToken)
	mux.HandleFunc("GET /userinfo", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer idp-access-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		writeTestJSON(w, f.userinfo)
	})
	f.srv = httptest.NewTLSServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func writeTestJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeIdP) outbound() *outbound.Client {
	ob, err := outbound.New(outbound.Options{TLSConfig: f.srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()})
	if err != nil {
		f.t.Fatal(err)
	}
	return ob
}

// issue 模拟用户在 IdP 完成登录：按授权请求登记授权码。
func (f *fakeIdP) issue(authURL *url.URL, claims map[string]any) string {
	f.t.Helper()
	q := authURL.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("client_id") != f.clientID || q.Get("response_type") != "code" {
		f.t.Fatalf("授权请求缺少 PKCE S256 或参数错误: %v", q)
	}
	code := uuid.NewString()
	f.mu.Lock()
	f.codes[code] = fakeCode{challenge: q.Get("code_challenge"), nonce: q.Get("nonce"), redirect: q.Get("redirect_uri"), claims: claims}
	f.mu.Unlock()
	return code
}

func (f *fakeIdP) handleToken(w http.ResponseWriter, r *http.Request) {
	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.PostFormValue("client_id"), r.PostFormValue("client_secret")
	}
	if id != f.clientID || secret != f.clientSecret {
		w.WriteHeader(http.StatusUnauthorized)
		writeTestJSON(w, map[string]string{"error": "invalid_client"})
		return
	}
	f.mu.Lock()
	c, ok := f.codes[r.PostFormValue("code")]
	delete(f.codes, r.PostFormValue("code"))
	tamper, signWith := f.tamper, f.signWith
	f.mu.Unlock()
	sum := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
	if !ok || c.redirect != r.PostFormValue("redirect_uri") || base64.RawURLEncoding.EncodeToString(sum[:]) != c.challenge {
		w.WriteHeader(http.StatusBadRequest)
		writeTestJSON(w, map[string]string{"error": "invalid_grant"})
		return
	}
	now := f.now()
	claims := map[string]any{"iss": f.srv.URL, "aud": f.clientID, "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(), "nonce": c.nonce}
	maps.Copy(claims, c.claims)
	if tamper != nil {
		tamper(claims)
	}
	key := f.key
	if signWith != nil {
		key = signWith
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: jose.JSONWebKey{Key: key, KeyID: "idp-1"}}, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	payload, _ := json.Marshal(claims)
	jws, err := signer.Sign(payload)
	if err != nil {
		f.t.Fatal(err)
	}
	idt, _ := jws.CompactSerialize()
	writeTestJSON(w, map[string]any{"access_token": "idp-access-token", "token_type": "Bearer", "expires_in": 300, "id_token": idt})
}

// ---- 测试环境 ----

func (e *env) newIdP(kind string, cfg map[string]any, secret string) uuid.UUID {
	e.t.Helper()
	id := uuid.Must(uuid.NewV7())
	b, _ := json.Marshal(cfg)
	var enc *string
	if secret != "" {
		s, err := e.kr.Encrypt(testDEK, []byte(secret))
		if err != nil {
			e.t.Fatal(err)
		}
		enc = &s
	}
	e.exec(`INSERT INTO platform.idp (id, kind, name, config, secret, enabled) VALUES ($1, $2, $3, $4, $5, true)`, id, kind, "测试 "+kind, b, enc)
	return id
}

func (e *env) oidcIdP(f *fakeIdP, extra map[string]any) uuid.UUID {
	cfg := map[string]any{"issuer": f.srv.URL, "clientId": f.clientID}
	maps.Copy(cfg, extra)
	return e.newIdP("oidc", cfg, f.clientSecret)
}

type oidcStart struct {
	authURL *url.URL
	cookie  *http.Cookie
}

func (e *env) oidcStart(idp uuid.UUID, mode, returnTo string, cookies ...*http.Cookie) oidcStart {
	e.t.Helper()
	r := e.do(http.MethodGet, fmt.Sprintf("/auth/oidc/%s/%s?returnTo=%s", idp, mode, url.QueryEscape(returnTo)), nil, cookies...)
	if r.status != http.StatusFound {
		e.t.Fatalf("发起 OIDC %s 应 302: %+v", mode, r)
	}
	u, err := url.Parse(r.header.Get("Location"))
	if err != nil {
		e.t.Fatal(err)
	}
	c := r.cookie(oidcCookieName)
	if c == nil || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
		e.t.Fatalf("缺少或属性错误的 OIDC 状态 Cookie: %+v", c)
	}
	return oidcStart{authURL: u, cookie: c}
}

func (e *env) oidcCallback(idp uuid.UUID, query string, cookies ...*http.Cookie) result {
	e.t.Helper()
	return e.do(http.MethodGet, fmt.Sprintf("/auth/oidc/%s/callback?%s", idp, query), nil, cookies...)
}

// oidcLogin 走完一次完整的 OIDC 登录，返回回调结果。
func (e *env) oidcLogin(f *fakeIdP, idp uuid.UUID, claims map[string]any) result {
	e.t.Helper()
	st := e.oidcStart(idp, "login", "/apps/crm")
	code := f.issue(st.authURL, claims)
	return e.oidcCallback(idp, "code="+code+"&state="+st.authURL.Query().Get("state"), st.cookie)
}

func loginError(r result) string {
	if r.status != http.StatusFound {
		return fmt.Sprintf("status=%d", r.status)
	}
	u, _ := url.Parse(r.header.Get("Location"))
	if u.Path != "/login" {
		return "location=" + u.String()
	}
	return u.Query().Get("error")
}

func newOIDCEnv(t *testing.T, discovery bool) (*env, *fakeIdP) {
	f := newFakeIdP(t, discovery)
	e := newEnv(t, func(o *Options) { o.Outbound = f.outbound() })
	f.now = e.clock
	return e, f
}

func (e *env) identityUser(idp uuid.UUID, sub string) uuid.UUID {
	e.t.Helper()
	var id uuid.UUID
	err := store.InTx(context.Background(), e.db.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT user_id FROM platform.user_identity WHERE idp_id = $1 AND subject = $2`, idp, sub).Scan(&id)
	})
	if err != nil {
		e.t.Fatalf("未找到身份映射 %s: %v", sub, err)
	}
	return id
}

// ---- 用例 ----

func TestOIDCLoginCreatesUser(t *testing.T) {
	e, f := newOIDCEnv(t, true)
	idp := e.oidcIdP(f, nil)
	sub := "sub-" + uuid.NewString()
	uname := fmt.Sprintf("oidcuser%d", seq.Add(1))
	authTime := e.clock().Add(-2 * time.Minute).Unix()

	st := e.oidcStart(idp, "login", "/apps/crm?tab=1")
	q := st.authURL.Query()
	if !strings.HasPrefix(st.authURL.String(), f.srv.URL+"/authorize?") || q.Get("redirect_uri") != site+"/auth/oidc/"+idp.String()+"/callback" ||
		q.Get("state") == "" || q.Get("nonce") == "" || !strings.Contains(q.Get("scope"), "openid") {
		t.Fatalf("授权地址: %s", st.authURL)
	}
	code := f.issue(st.authURL, map[string]any{"sub": sub, "preferred_username": strings.ToUpper(uname), "name": "张三", "email": uname + "@corp.example.com", "email_verified": true, "auth_time": authTime})
	r := e.oidcCallback(idp, "code="+code+"&state="+q.Get("state"), st.cookie)
	if r.status != http.StatusFound || r.header.Get("Location") != "/apps/crm?tab=1" || r.cookie(CookieName) == nil {
		t.Fatalf("OIDC 回调: %+v", r)
	}
	if c := r.cookie(oidcCookieName); c == nil || c.MaxAge >= 0 {
		t.Fatal("回调后应清除状态 Cookie")
	}
	uid := e.identityUser(idp, sub)
	p, err := e.verify(r.cookie(CookieName), http.MethodGet)
	if err != nil || p.UserID != uid || p.AuthTime.Unix() != authTime {
		t.Fatalf("会话: %v %+v", err, p)
	}
	if n := e.queryInt(`SELECT count(*) FROM platform.web_session WHERE id_hash = $1 AND auth_methods = '{oidc}'`, hashID(r.cookie(CookieName).Value)); n != 1 {
		t.Fatal("auth_methods 应为 [oidc]")
	}
	if n := e.queryInt(`SELECT count(*) FROM platform.users WHERE id = $1 AND username = $2 AND display_name = '张三' AND lower(email) = $3 AND password_hash IS NULL AND NOT is_service AND status = 'active'`,
		uid, uname, uname+"@corp.example.com"); n != 1 {
		t.Fatal("自动创建的用户字段不正确")
	}

	// 再次登录：按 sub 映射到同一用户（即使 email 变化），并同步显示名
	r = e.oidcLogin(f, idp, map[string]any{"sub": sub, "preferred_username": "changed", "name": "张三丰", "email": "other@corp.example.com", "email_verified": true})
	if r.status != http.StatusFound || r.cookie(CookieName) == nil {
		t.Fatalf("再次登录: %+v", r)
	}
	p, _ = e.verify(r.cookie(CookieName), http.MethodGet)
	if p.UserID != uid || !p.AuthTime.Equal(e.clock()) {
		t.Fatalf("已关联的身份按 sub 映射；缺少 auth_time 时取当前时间: %+v", p)
	}
	if n := e.queryInt(`SELECT count(*) FROM platform.users WHERE id = $1 AND display_name = '张三丰'`, uid); n != 1 {
		t.Fatal("登录时同步显示名")
	}

	// 用户名冲突：生成不冲突的用户名
	r = e.oidcLogin(f, idp, map[string]any{"sub": "sub-" + uuid.NewString(), "preferred_username": uname})
	if r.status != http.StatusFound || r.cookie(CookieName) == nil {
		t.Fatalf("用户名冲突时仍应创建用户: %+v", r)
	}
	// 不安全的 returnTo
	st = e.oidcStart(idp, "login", "https://evil.example.com/")
	code = f.issue(st.authURL, map[string]any{"sub": sub})
	if r := e.oidcCallback(idp, "code="+code+"&state="+st.authURL.Query().Get("state"), st.cookie); r.header.Get("Location") != "/" {
		t.Fatalf("站外 returnTo 应回到 /: %s", r.header.Get("Location"))
	}
}

func TestOIDCLinkRules(t *testing.T) {
	e, f := newOIDCEnv(t, true)
	local := e.newUser()
	email := local.username + "@corp.example.com"
	e.exec(`UPDATE platform.users SET email = $2 WHERE id = $1`, local.id, email)

	// 未开启按 email 关联：新建用户（email 与已有用户冲突时不写 email）
	plain := e.oidcIdP(f, nil)
	r := e.oidcLogin(f, plain, map[string]any{"sub": "a1", "email": strings.ToUpper(email), "email_verified": true})
	if r.cookie(CookieName) == nil || e.identityUser(plain, "a1") == local.id {
		t.Fatalf("默认不按 email 关联: %+v", r)
	}

	byEmail := e.oidcIdP(f, map[string]any{"linkEmail": true})
	// email_verified 缺失或为 false：不关联
	r = e.oidcLogin(f, byEmail, map[string]any{"sub": "b1", "email": email})
	if r.cookie(CookieName) == nil || e.identityUser(byEmail, "b1") == local.id {
		t.Fatal("email_verified 缺失时不关联")
	}
	_ = e.oidcLogin(f, byEmail, map[string]any{"sub": "b2", "email": email, "email_verified": false})
	if e.identityUser(byEmail, "b2") == local.id {
		t.Fatal("email_verified = false 时不关联")
	}
	// email_verified = true（大小写不敏感）：关联到已有本地账号
	r = e.oidcLogin(f, byEmail, map[string]any{"sub": "b3", "email": strings.ToUpper(email), "email_verified": "true"})
	if r.cookie(CookieName) == nil || e.identityUser(byEmail, "b3") != local.id {
		t.Fatalf("按 email 关联: %+v", r)
	}
	// 同一 IdP 中已关联其他 sub 的账号不再按 email 关联第二个身份
	_ = e.oidcLogin(f, byEmail, map[string]any{"sub": "b4", "email": email, "email_verified": true})
	if e.identityUser(byEmail, "b4") == local.id {
		t.Fatal("同一 IdP 不应为一个账号关联两个 sub")
	}

	// 按 preferred_username 关联（显式开启）
	u2 := e.newUser()
	byName := e.oidcIdP(f, map[string]any{"linkUsername": true})
	if r := e.oidcLogin(f, byName, map[string]any{"sub": "c1", "preferred_username": u2.username}); r.cookie(CookieName) == nil || e.identityUser(byName, "c1") != u2.id {
		t.Fatalf("按用户名关联: %+v", r)
	}

	// 服务用户与 system 用户不能被关联
	svc := e.newUser("service")
	if r := e.oidcLogin(f, byName, map[string]any{"sub": "c2", "preferred_username": svc.username}); loginError(r) != "not_allowed" {
		t.Fatalf("服务用户不能被关联: %+v", r)
	}
	if r := e.oidcLogin(f, byName, map[string]any{"sub": "c3", "preferred_username": "system"}); loginError(r) != "not_allowed" {
		t.Fatalf("system 用户不能被关联: %+v", r)
	}

	// 仅允许已存在的用户
	only := e.oidcIdP(f, map[string]any{"existingUsersOnly": true, "linkEmail": true})
	if r := e.oidcLogin(f, only, map[string]any{"sub": "d1", "email": "nobody@corp.example.com", "email_verified": true}); loginError(r) != "not_allowed" {
		t.Fatalf("existing_users_only 应拒绝新用户: %+v", r)
	}
	u3 := e.newUser()
	e.exec(`UPDATE platform.users SET email = $2 WHERE id = $1`, u3.id, u3.username+"@corp.example.com")
	if r := e.oidcLogin(f, only, map[string]any{"sub": "d2", "email": u3.username + "@corp.example.com", "email_verified": true}); r.cookie(CookieName) == nil {
		t.Fatalf("existing_users_only 允许关联已有用户: %+v", r)
	}

	// 已停用用户：拒绝
	e.exec(`UPDATE platform.users SET status = 'disabled' WHERE id = $1`, u3.id)
	if r := e.oidcLogin(f, only, map[string]any{"sub": "d2"}); loginError(r) != "not_allowed" {
		t.Fatalf("停用用户应拒绝: %+v", r)
	}
}

func TestOIDCCallbackErrors(t *testing.T) {
	e, f := newOIDCEnv(t, true)
	idp := e.oidcIdP(f, nil)
	claims := map[string]any{"sub": "err-1"}

	// IdP 返回错误
	st := e.oidcStart(idp, "login", "/")
	if r := e.oidcCallback(idp, "error=access_denied&state="+st.authURL.Query().Get("state"), st.cookie); loginError(r) != "access_denied" {
		t.Fatalf("IdP 错误: %+v", r)
	}
	// state 不匹配
	st = e.oidcStart(idp, "login", "/")
	code := f.issue(st.authURL, claims)
	if r := e.oidcCallback(idp, "code="+code+"&state=wrong", st.cookie); loginError(r) != "oidc_failed" {
		t.Fatalf("state 不匹配: %+v", r)
	}
	// 缺少状态 Cookie
	if r := e.oidcCallback(idp, "code="+code+"&state="+st.authURL.Query().Get("state")); loginError(r) != "oidc_failed" {
		t.Fatalf("缺少 Cookie: %+v", r)
	}
	// 篡改的状态 Cookie
	bad := *st.cookie
	bad.Value += "x"
	if r := e.oidcCallback(idp, "code="+code+"&state="+st.authURL.Query().Get("state"), &bad); loginError(r) != "oidc_failed" {
		t.Fatalf("篡改的 Cookie: %+v", r)
	}
	// 状态 Cookie 属于另一个 IdP
	idp2 := e.oidcIdP(f, nil)
	if r := e.oidcCallback(idp2, "code="+code+"&state="+st.authURL.Query().Get("state"), st.cookie); loginError(r) != "oidc_failed" {
		t.Fatalf("其他 IdP 的状态: %+v", r)
	}
	// 状态过期（5 分钟）
	st = e.oidcStart(idp, "login", "/")
	code = f.issue(st.authURL, claims)
	e.advance(6 * time.Minute)
	if r := e.oidcCallback(idp, "code="+code+"&state="+st.authURL.Query().Get("state"), st.cookie); loginError(r) != "oidc_failed" {
		t.Fatalf("过期的状态: %+v", r)
	}
	e.advance(-6 * time.Minute)

	tampered := map[string]func(map[string]any){
		"nonce 不符": func(c map[string]any) { c["nonce"] = "other" },
		"aud 不符":   func(c map[string]any) { c["aud"] = "someone-else" },
		"iss 不符":   func(c map[string]any) { c["iss"] = "https://evil.example.com" },
		"已过期":      func(c map[string]any) { c["exp"] = time.Now().Add(-time.Hour).Unix() },
		"缺少 sub":   func(c map[string]any) { delete(c, "sub") },
	}
	for name, fn := range tampered {
		f.mu.Lock()
		f.tamper = fn
		f.mu.Unlock()
		if r := e.oidcLogin(f, idp, claims); loginError(r) != "oidc_failed" {
			t.Errorf("%s: 应拒绝: %+v", name, r)
		}
	}
	f.mu.Lock()
	f.tamper = nil
	f.signWith, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	f.mu.Unlock()
	if r := e.oidcLogin(f, idp, claims); loginError(r) != "oidc_failed" {
		t.Fatalf("签名无效应拒绝: %+v", r)
	}
	f.mu.Lock()
	f.signWith = nil
	f.mu.Unlock()
	// 令牌端点拒绝（客户端密钥错误）
	wrongSecret := e.newIdP("oidc", map[string]any{"issuer": f.srv.URL, "clientId": f.clientID}, "wrong-secret")
	if r := e.oidcLogin(f, wrongSecret, claims); loginError(r) != "oidc_failed" {
		t.Fatalf("令牌端点拒绝: %+v", r)
	}

	// 停用或不存在的 IdP、LDAP 类型的 IdP
	e.exec(`UPDATE platform.idp SET enabled = false WHERE id = $1`, idp2)
	if r := e.do(http.MethodGet, "/auth/oidc/"+idp2.String()+"/login", nil); r.status != 404 {
		t.Fatalf("停用的 IdP 应 404: %+v", r)
	}
	if r := e.do(http.MethodGet, "/auth/oidc/"+uuid.NewString()+"/login", nil); r.status != 404 {
		t.Fatalf("不存在的 IdP 应 404: %+v", r)
	}
	if r := e.do(http.MethodGet, "/auth/oidc/not-a-uuid/login", nil); r.status != 404 {
		t.Fatalf("非法 ID 应 404: %+v", r)
	}
	// 成功路径仍然可用
	if r := e.oidcLogin(f, idp, claims); r.cookie(CookieName) == nil {
		t.Fatalf("%+v", r)
	}
}

// 企业微信、钉钉、飞书等：不提供发现文档时手工配置端点，并映射非标准声明名（第 9.1 节）。
func TestOIDCManualEndpointsAndClaimMapping(t *testing.T) {
	e, f := newOIDCEnv(t, false)
	idp := e.oidcIdP(f, map[string]any{
		"endpoints": map[string]any{
			"authorizationEndpoint": f.srv.URL + "/authorize", "tokenEndpoint": f.srv.URL + "/token",
			"jwksUri": f.srv.URL + "/jwks", "userinfoEndpoint": f.srv.URL + "/userinfo",
		},
		"claims":          map[string]any{"username": "nick", "email": "mail", "emailVerified": "mail_verified", "name": "display"},
		"useUserInfo":     true,
		"tokenAuthMethod": "client_secret_post",
		"scopes":          []string{"openid", "contact"},
	})
	uname := fmt.Sprintf("dingtalk%d", seq.Add(1))
	f.mu.Lock()
	f.userinfo = map[string]any{"sub": "dt-1", "mail": uname + "@corp.example.com", "mail_verified": true, "display": "李四"}
	f.mu.Unlock()
	st := e.oidcStart(idp, "login", "/")
	if st.authURL.Query().Get("scope") != "openid contact" {
		t.Fatalf("scope: %s", st.authURL.Query().Get("scope"))
	}
	code := f.issue(st.authURL, map[string]any{"sub": "dt-1", "nick": uname})
	r := e.oidcCallback(idp, "code="+code+"&state="+st.authURL.Query().Get("state"), st.cookie)
	if r.cookie(CookieName) == nil {
		t.Fatalf("%+v", r)
	}
	uid := e.identityUser(idp, "dt-1")
	if n := e.queryInt(`SELECT count(*) FROM platform.users WHERE id = $1 AND username = $2 AND display_name = '李四' AND email = $3`, uid, uname, uname+"@corp.example.com"); n != 1 {
		t.Fatal("声明映射与 UserInfo 合并不正确")
	}
	// UserInfo 的 sub 与 ID Token 不一致：拒绝
	f.mu.Lock()
	f.userinfo = map[string]any{"sub": "someone-else"}
	f.mu.Unlock()
	if r := e.oidcLogin(f, idp, map[string]any{"sub": "dt-1"}); loginError(r) != "oidc_failed" {
		t.Fatalf("UserInfo sub 不一致应拒绝: %+v", r)
	}
}

func TestOIDCReauth(t *testing.T) {
	e, f := newOIDCEnv(t, true)
	idp := e.oidcIdP(f, nil)
	r := e.oidcLogin(f, idp, map[string]any{"sub": "re-1"})
	sess := r.cookie(CookieName)
	e.advance(10 * time.Minute)
	start := e.clock()

	// 未登录不能发起
	if r := e.do(http.MethodGet, "/auth/oidc/"+idp.String()+"/reauth?returnTo=/confirm/abc", nil); r.status != 401 {
		t.Fatalf("未登录发起重新认证应 401: %+v", r)
	}
	st := e.oidcStart(idp, "reauth", "/confirm/abc", sess)
	if q := st.authURL.Query(); q.Get("prompt") != "login" || q.Get("max_age") != "0" {
		t.Fatalf("重新认证应带 prompt=login&max_age=0: %v", q)
	}
	code := f.issue(st.authURL, map[string]any{"sub": "re-1", "auth_time": start.Unix()})
	r = e.oidcCallback(idp, "code="+code+"&state="+st.authURL.Query().Get("state"), st.cookie, sess)
	if r.status != http.StatusFound || r.header.Get("Location") != "/confirm/abc" || r.cookie(CookieName) != nil {
		t.Fatalf("重新认证: %+v", r)
	}
	p, _ := e.verify(sess, http.MethodGet)
	if !p.AuthTime.Equal(start) || e.svc.ReauthRequired(p) {
		t.Fatalf("应更新当前会话的 auth_time: %+v", p)
	}
	if n := e.queryInt(`SELECT count(*) FROM platform.web_session WHERE user_id = $1`, p.UserID); n != 1 {
		t.Fatal("重新认证不创建新会话")
	}

	reauthFail := func(claims map[string]any) string {
		st := e.oidcStart(idp, "reauth", "/confirm/abc", sess)
		code := f.issue(st.authURL, claims)
		r := e.oidcCallback(idp, "code="+code+"&state="+st.authURL.Query().Get("state"), st.cookie, sess)
		u, _ := url.Parse(r.header.Get("Location"))
		return u.Path + "?" + u.Query().Get("reauth_error")
	}
	e.advance(10 * time.Minute)
	// sub 与会话用户的身份不一致
	if got := reauthFail(map[string]any{"sub": "re-2", "auth_time": e.clock().Unix()}); got != "/confirm/abc?mismatch" {
		t.Fatalf("sub 不一致: %s", got)
	}
	// auth_time 早于发起时间
	if got := reauthFail(map[string]any{"sub": "re-1", "auth_time": e.clock().Add(-time.Minute).Unix()}); got != "/confirm/abc?stale" {
		t.Fatalf("auth_time 过早: %s", got)
	}
	// 缺少 auth_time：单独的原因，界面据此提示管理员让 IdP 返回 auth_time（ADR-550）
	if got := reauthFail(map[string]any{"sub": "re-1"}); got != "/confirm/abc?no_auth_time" {
		t.Fatalf("缺少 auth_time: %s", got)
	}
	p, _ = e.verify(sess, http.MethodGet)
	if !e.svc.ReauthRequired(p) {
		t.Fatal("失败的重新认证不应更新 auth_time")
	}
	// 本地用户没有该 IdP 的身份：不能发起
	u := e.newUser()
	c := e.login(u, u.password).cookie(CookieName)
	if r := e.do(http.MethodGet, "/auth/oidc/"+idp.String()+"/reauth?returnTo=/", nil, c); r.status != 403 {
		t.Fatalf("没有该 IdP 身份的用户: %+v", r)
	}
}

func TestListIdPs(t *testing.T) {
	e, f := newOIDCEnv(t, true)
	idp := e.oidcIdP(f, nil)
	r := e.do(http.MethodGet, "/auth/idps", nil)
	if r.status != 200 {
		t.Fatalf("%+v", r)
	}
	found := false
	for _, it := range r.body["items"].([]any) {
		m := it.(map[string]any)
		if m["id"] == idp.String() {
			found = m["kind"] == "oidc" && m["name"] == "测试 oidc" && m["loginUrl"] == "/auth/oidc/"+idp.String()+"/login"
		}
		if _, leak := m["config"]; leak {
			t.Fatal("不得返回 IdP 配置")
		}
	}
	if !found {
		t.Fatalf("应列出启用的 IdP: %+v", r.body)
	}
}
