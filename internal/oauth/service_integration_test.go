package oauth

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/time/rate"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/store"
)

// ---- 测试辅助：客户端密钥与断言 ----

type clientKey struct {
	priv jose.JSONWebKey
	jwks json.RawMessage // 只含公钥的 JWKS
}

func newClientKey(t *testing.T, kid string) clientKey {
	t.Helper()
	raw, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	priv := jose.JSONWebKey{Key: raw, KeyID: kid, Algorithm: string(jose.ES256), Use: "sig"}
	b, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{priv.Public()}})
	if err != nil {
		t.Fatal(err)
	}
	return clientKey{priv: priv, jwks: b}
}

type assertionClaims struct {
	iss, sub, jti string
	aud           []string
	exp, iat      time.Time
	noExp         bool
}

func (k clientKey) sign(t *testing.T, c assertionClaims) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: k.priv}, (&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		t.Fatal(err)
	}
	cl := jwt.Claims{Issuer: c.iss, Subject: c.sub, Audience: c.aud, IssuedAt: jwt.NewNumericDate(c.iat), ID: c.jti}
	if !c.noExp {
		cl.Expiry = jwt.NewNumericDate(c.exp)
	}
	s, err := jwt.Signed(signer).Claims(cl).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (e *testEnv) assertion(k clientKey, clientID string) assertionClaims {
	now := e.clock()
	return assertionClaims{iss: clientID, sub: clientID, aud: []string{e.issuer}, jti: uuid.NewString(), iat: now, exp: now.Add(2 * time.Minute)}
}

func (e *testEnv) createService(in ServiceClientInput) *ServiceClient {
	e.t.Helper()
	var out *ServiceClient
	e.tx(func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = CreateServiceClient(ctx, tx, in, e.clock())
		return err
	})
	return out
}

func ccForm(e *testEnv) url.Values {
	return url.Values{"grant_type": {"client_credentials"}, "scope": {"platform:read"}, "resource": {e.resource}}
}

func withAssertion(f url.Values, a string) url.Values {
	out := url.Values{}
	for k, v := range f {
		out[k] = v
	}
	out.Set("client_assertion_type", "urn:ietf:params:oauth:client-assertion-type:jwt-bearer")
	out.Set("client_assertion", a)
	return out
}

// ---- 服务账号（第 9.3.2、9.5 节） ----

func TestCreateServiceClientWithSecret(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	sc := e.createService(ServiceClientInput{Name: "报表同步", CreatedBy: &e.userID})
	if !strings.HasPrefix(sc.ClientID, "svc-") || sc.ClientSecret == "" || sc.ServiceUserID == uuid.Nil {
		t.Fatalf("创建结果: %+v", sc)
	}
	var kind, status string
	var svcUser uuid.UUID
	var hash string
	e.tx(func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT kind, status, service_user_id, secret_hash FROM platform.oauth_client WHERE id = $1`, sc.ClientID).Scan(&kind, &status, &svcUser, &hash)
	})
	if kind != KindService || status != "active" || svcUser != sc.ServiceUserID || hash != HashClientSecret(sc.ClientSecret) {
		t.Fatalf("oauth_client 行: %s %s %s", kind, status, svcUser)
	}
	var isService bool
	var pw *string
	var uname string
	e.tx(func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT is_service, password_hash, username FROM platform.users WHERE id = $1`, sc.ServiceUserID).Scan(&isService, &pw, &uname)
	})
	if !isService || pw != nil || uname != sc.ClientID {
		t.Fatalf("服务用户: service=%v pw=%v username=%s", isService, pw, uname)
	}

	tr := e.postForm("/oauth/token", ccForm(e), sc.ClientID, sc.ClientSecret)
	if tr.Status != 200 || tr.RefreshToken != "" || tr.AccessToken == "" {
		t.Fatalf("client_credentials: %+v", tr)
	}
	p, err := e.srv.VerifyBearer(ctx, tr.AccessToken, e.resource)
	if err != nil || p.UserID != sc.ServiceUserID || p.ClientID != sc.ClientID {
		t.Fatalf("令牌主体应为服务用户: %v %+v", err, p)
	}
	// 请求刷新令牌被拒绝
	f := ccForm(e)
	f.Set("scope", "platform:read offline_access")
	if r := e.postForm("/oauth/token", f, sc.ClientID, sc.ClientSecret); r.Status != 400 || r.Error != "invalid_scope" {
		t.Fatalf("client_credentials 不签发刷新令牌: %+v", r)
	}
	// 不存在的资源
	f = ccForm(e)
	f.Set("resource", e.issuer+"/mcp/apps/nosuchapp")
	if r := e.postForm("/oauth/token", f, sc.ClientID, sc.ClientSecret); r.Status != 400 || r.Error != "invalid_target" {
		t.Fatalf("不存在的资源: %+v", r)
	}
	// 服务用户停用：拒绝签发
	e.exec(`UPDATE platform.users SET status = 'disabled' WHERE id = $1`, sc.ServiceUserID)
	if r := e.postForm("/oauth/token", ccForm(e), sc.ClientID, sc.ClientSecret); r.Status != 400 || r.Error != "invalid_grant" {
		t.Fatalf("服务用户停用后应拒绝: %+v", r)
	}
	e.exec(`UPDATE platform.users SET status = 'active' WHERE id = $1`, sc.ServiceUserID)

	// 吊销客户端：令牌端点拒绝；状态缓存经事件失效后 RS 拒绝
	e.tx(func(ctx context.Context, tx pgx.Tx) error { return RevokeClient(ctx, tx, sc.ClientID, e.clock()) })
	if r := e.postForm("/oauth/token", ccForm(e), sc.ClientID, sc.ClientSecret); r.Status != 401 || r.Error != "invalid_client" {
		t.Fatalf("吊销后应 invalid_client: %+v", r)
	}
	e.srv.HandleEvent(store.Event{Type: store.EventAuthRevoked, Client: sc.ClientID})
	if _, err := e.srv.VerifyBearer(ctx, tr.AccessToken, e.resource); err == nil {
		t.Fatal("吊销客户端后 access token 应被拒绝")
	}
}

func TestCreateServiceClientValidation(t *testing.T) {
	e := newEnv(t)
	k := newClientKey(t, "k1")
	cases := map[string]ServiceClientInput{
		"空名称":                  {Name: " "},
		"未知认证方式":               {Name: "x", AuthMethod: "client_secret_jwt"},
		"pkjwt 缺少密钥":           {Name: "x", AuthMethod: AuthPrivateKeyJWT},
		"pkjwt 同时给 jwks 与 uri": {Name: "x", AuthMethod: AuthPrivateKeyJWT, JWKS: k.jwks, JWKSURI: "https://keys.example.com/jwks"},
		"jwks 含私钥":             {Name: "x", AuthMethod: AuthPrivateKeyJWT, JWKS: privateJWKS(t, k)},
		"jwks 含对称密钥":           {Name: "x", AuthMethod: AuthPrivateKeyJWT, JWKS: json.RawMessage(`{"keys":[{"kty":"oct","k":"c2VjcmV0c2VjcmV0c2VjcmV0c2VjcmV0"}]}`)},
		"jwks_uri 不是 https":    {Name: "x", AuthMethod: AuthPrivateKeyJWT, JWKSURI: "http://keys.example.com/jwks"},
		"secret 方式带 jwks":      {Name: "x", JWKS: k.jwks},
	}
	for name, in := range cases {
		err := store.InTx(context.Background(), e.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
			_, err := CreateServiceClient(ctx, tx, in, e.clock())
			return err
		})
		if err == nil {
			t.Errorf("%s: 应拒绝", name)
		}
	}
}

func privateJWKS(t *testing.T, k clientKey) json.RawMessage {
	b, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{k.priv}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// ---- private_key_jwt（RFC 7523，第 9.3.2 节） ----

func TestPrivateKeyJWTServiceClient(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	k := newClientKey(t, "k1")
	sc := e.createService(ServiceClientInput{Name: "签名客户端", AuthMethod: AuthPrivateKeyJWT, JWKS: k.jwks})
	if sc.ClientSecret != "" {
		t.Fatal("private_key_jwt 客户端不应生成密钥")
	}
	good := e.assertion(k, sc.ClientID)
	a := k.sign(t, good)
	// 不带 client_id（从断言的 sub 取得）
	tr := e.postForm("/oauth/token", withAssertion(ccForm(e), a))
	if tr.Status != 200 {
		t.Fatalf("private_key_jwt: %+v", tr)
	}
	p, err := e.srv.VerifyBearer(ctx, tr.AccessToken, e.resource)
	if err != nil || p.UserID != sc.ServiceUserID || p.ClientID != sc.ClientID {
		t.Fatalf("%v %+v", err, p)
	}
	// 重放同一 jti
	if r := e.postForm("/oauth/token", withAssertion(ccForm(e), a)); r.Status != 401 || r.Error != "invalid_client" {
		t.Fatalf("重放断言应拒绝: %+v", r)
	}
	// 带一致的 client_id 也可以
	f := withAssertion(ccForm(e), k.sign(t, e.assertion(k, sc.ClientID)))
	f.Set("client_id", sc.ClientID)
	if r := e.postForm("/oauth/token", f); r.Status != 200 {
		t.Fatalf("带 client_id: %+v", r)
	}

	other := newClientKey(t, "k1")
	bad := map[string]func(c *assertionClaims) (clientKey, string){
		"aud 为令牌端点": func(c *assertionClaims) (clientKey, string) {
			c.aud = []string{e.issuer + "/oauth/token"}
			return k, ""
		},
		"已过期":           func(c *assertionClaims) (clientKey, string) { c.exp = e.clock().Add(-time.Minute); return k, "" },
		"有效期过长":         func(c *assertionClaims) (clientKey, string) { c.exp = e.clock().Add(time.Hour); return k, "" },
		"缺少 exp":        func(c *assertionClaims) (clientKey, string) { c.noExp = true; return k, "" },
		"缺少 jti":        func(c *assertionClaims) (clientKey, string) { c.jti = ""; return k, "" },
		"iss 与 sub 不同":  func(c *assertionClaims) (clientKey, string) { c.iss = "someone"; return k, "" },
		"其他密钥签名":        func(c *assertionClaims) (clientKey, string) { return other, "" },
		"client_id 不一致": func(c *assertionClaims) (clientKey, string) { return k, "svc-other" },
		"未知客户端": func(c *assertionClaims) (clientKey, string) {
			c.iss, c.sub = "svc-nosuch", "svc-nosuch"
			return k, ""
		},
	}
	for name, mod := range bad {
		c := e.assertion(k, sc.ClientID)
		key, cid := mod(&c)
		f := withAssertion(ccForm(e), key.sign(t, c))
		if cid != "" {
			f.Set("client_id", cid)
		}
		if r := e.postForm("/oauth/token", f); r.Status != 401 || r.Error != "invalid_client" {
			t.Errorf("%s: 应 401 invalid_client: %+v", name, r)
		}
	}
	// 不是 JWT
	if r := e.postForm("/oauth/token", withAssertion(ccForm(e), "not-a-jwt")); r.Status != 401 || r.Error != "invalid_client" {
		t.Fatalf("非法断言: %+v", r)
	}
	// private_key_jwt 客户端不能用密钥认证
	if r := e.postForm("/oauth/token", ccForm(e), sc.ClientID, "whatever"); r.Status != 401 || r.Error != "invalid_client" {
		t.Fatalf("pkjwt 客户端用密钥: %+v", r)
	}
	// 密钥客户端不能用断言
	sec := e.createService(ServiceClientInput{Name: "密钥客户端"})
	if r := e.postForm("/oauth/token", withAssertion(ccForm(e), k.sign(t, e.assertion(k, sec.ClientID)))); r.Status != 401 || r.Error != "invalid_client" {
		t.Fatalf("密钥客户端用断言: %+v", r)
	}
}

func TestPrivateKeyJWTWithJWKSURI(t *testing.T) {
	k := newClientKey(t, "rot-1")
	var jwks atomic.Value
	jwks.Store(string(k.jwks))
	var hits atomic.Int64
	keys := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, jwks.Load().(string))
	}))
	defer keys.Close()
	ob, err := outbound.New(outbound.Options{TLSConfig: keys.Client().Transport.(*http.Transport).TLSClientConfig.Clone()})
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(o *Options) { o.Outbound = ob })
	sc := e.createService(ServiceClientInput{Name: "远程密钥", AuthMethod: AuthPrivateKeyJWT, JWKSURI: keys.URL + "/jwks.json"})
	if r := e.postForm("/oauth/token", withAssertion(ccForm(e), k.sign(t, e.assertion(k, sc.ClientID)))); r.Status != 200 {
		t.Fatalf("jwks_uri: %+v", r)
	}
	before := hits.Load()
	if r := e.postForm("/oauth/token", withAssertion(ccForm(e), k.sign(t, e.assertion(k, sc.ClientID)))); r.Status != 200 {
		t.Fatalf("第二次: %+v", r)
	}
	if hits.Load() != before {
		t.Fatal("JWKS 应缓存")
	}
	// 密钥轮换：未知 kid 时重新拉取（距上次拉取至少 10 秒，防止以随机 kid 触发频繁拉取）
	k2 := newClientKey(t, "rot-2")
	jwks.Store(string(k2.jwks))
	if r := e.postForm("/oauth/token", withAssertion(ccForm(e), k2.sign(t, e.assertion(k2, sc.ClientID)))); r.Status != 401 {
		t.Fatalf("冷却期内不重新拉取: %+v", r)
	}
	e.advance(11 * time.Second)
	if r := e.postForm("/oauth/token", withAssertion(ccForm(e), k2.sign(t, e.assertion(k2, sc.ClientID)))); r.Status != 200 {
		t.Fatalf("轮换后的新密钥: %+v", r)
	}
}

func TestPrivateKeyJWTCIMDClient(t *testing.T) {
	k := newClientKey(t, "cimd-1")
	var doc atomic.Value
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, doc.Load().(string))
	}))
	defer srv.Close()
	ob, err := outbound.New(outbound.Options{TLSConfig: srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()})
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(o *Options) { o.Outbound = ob })
	clientID := srv.URL + fmt.Sprintf("/clients/pk%d.json", seq.Add(1))
	doc.Store(fmt.Sprintf(`{"client_id":%q,"client_name":"签名 CIMD","redirect_uris":["http://127.0.0.1:9999/callback"],"token_endpoint_auth_method":"private_key_jwt","jwks":%s}`, clientID, k.jwks))

	verifier, challenge := pkcePair()
	p := e.defaultAuth(challenge)
	p["client_id"] = clientID
	p["redirect_uri"] = "http://127.0.0.1:9999/callback"
	loc := e.location(e.get(e.authorizeURL(p), "s1"))
	red, err := e.srv.DecideConsent(context.Background(), e.principal(), strings.TrimPrefix(loc.Path, "/consent/"), true)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(red)
	form := url.Values{"grant_type": {"authorization_code"}, "code": {u.Query().Get("code")}, "redirect_uri": {p["redirect_uri"]},
		"client_id": {clientID}, "code_verifier": {verifier}, "resource": {e.resource}}
	// 缺少断言：拒绝
	if r := e.postForm("/oauth/token", form); r.Status != 401 || r.Error != "invalid_client" {
		t.Fatalf("pkjwt CIMD 客户端缺少断言: %+v", r)
	}
	tr := e.postForm("/oauth/token", withAssertion(form, k.sign(t, e.assertion(k, clientID))))
	if tr.Status != 200 || tr.RefreshToken == "" {
		t.Fatalf("pkjwt CIMD 客户端兑换: %+v", tr)
	}
	// 刷新同样需要断言
	rf := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tr.RefreshToken}, "client_id": {clientID}}
	if r := e.postForm("/oauth/token", withAssertion(rf, k.sign(t, e.assertion(k, clientID)))); r.Status != 200 {
		t.Fatalf("pkjwt 刷新: %+v", r)
	}
}

// ---- 元数据 ----

func TestMetadataAuthMethods(t *testing.T) {
	e := newEnv(t)
	resp, err := http.Get(e.ts.URL + "/.well-known/oauth-authorization-server")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&m)
	if !strings.Contains(fmt.Sprint(m["token_endpoint_auth_methods_supported"]), "private_key_jwt") {
		t.Fatalf("应声明 private_key_jwt: %v", m["token_endpoint_auth_methods_supported"])
	}
	if !strings.Contains(fmt.Sprint(m["token_endpoint_auth_signing_alg_values_supported"]), "ES256") {
		t.Fatalf("应声明断言签名算法: %v", m)
	}
}

// ---- 动态客户端注册（RFC 7591，P1，默认关闭） ----

func (e *testEnv) register(body string) (int, map[string]any) {
	e.t.Helper()
	resp, err := http.Post(e.ts.URL+"/oauth/register", "application/json", bytes.NewBufferString(body))
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&m)
	return resp.StatusCode, m
}

func TestDynamicClientRegistration(t *testing.T) {
	e := newEnv(t)
	if st, _ := e.register(`{"redirect_uris":["https://app.example.com/cb"]}`); st != 404 {
		t.Fatalf("DCR 默认关闭应 404，实际 %d", st)
	}
	e.tx(func(ctx context.Context, tx pgx.Tx) error {
		return store.PutSetting(ctx, tx, SettingDCREnabled, true, "", time.Now())
	})
	t.Cleanup(func() { e.exec(`DELETE FROM platform.setting WHERE key = $1`, SettingDCREnabled) })

	resp, err := http.Get(e.ts.URL + "/.well-known/oauth-authorization-server")
	if err != nil {
		t.Fatal(err)
	}
	var md map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&md)
	resp.Body.Close()
	if md["registration_endpoint"] != e.issuer+"/oauth/register" {
		t.Fatalf("开启 DCR 后应声明 registration_endpoint: %v", md)
	}

	// 公共客户端：完整授权码流程
	st, m := e.register(`{"client_name":"旧版客户端","redirect_uris":["http://127.0.0.1:8765/cb"],"token_endpoint_auth_method":"none","grant_types":["authorization_code","refresh_token"]}`)
	if st != 201 || m["client_id"] == nil || m["client_secret"] != nil || m["token_endpoint_auth_method"] != "none" {
		t.Fatalf("注册公共客户端: %d %v", st, m)
	}
	pub := m["client_id"].(string)
	var kind string
	e.tx(func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT kind FROM platform.oauth_client WHERE id = $1`, pub).Scan(&kind)
	})
	if kind != KindRegistered {
		t.Fatalf("DCR 客户端 kind 应为 registered: %s", kind)
	}
	e.clientID, e.redirect = pub, "http://127.0.0.1:8765/cb"
	verifier, challenge := pkcePair()
	code := e.authorizeAndConsent(challenge)
	if tr := e.exchange(code, verifier, nil); tr.Status != 200 || tr.AccessToken == "" {
		t.Fatalf("DCR 公共客户端兑换: %+v", tr)
	}

	// 机密客户端：默认 client_secret_basic
	st, m = e.register(`{"redirect_uris":["https://app.example.com/cb"]}`)
	if st != 201 || m["client_secret"] == nil || m["token_endpoint_auth_method"] != "client_secret_basic" || m["client_secret_expires_at"] != float64(0) {
		t.Fatalf("注册机密客户端: %d %v", st, m)
	}
	conf, secret := m["client_id"].(string), m["client_secret"].(string)
	e.clientID, e.redirect = conf, "https://app.example.com/cb"
	verifier, challenge = pkcePair()
	code = e.authorizeAndConsent(challenge)
	f := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {e.redirect}, "code_verifier": {verifier}, "resource": {e.resource}}
	if tr := e.postForm("/oauth/token", f, conf, "wrong"); tr.Status != 401 {
		t.Fatalf("错误密钥: %+v", tr)
	}
	if tr := e.postForm("/oauth/token", f, conf, secret); tr.Status != 200 {
		t.Fatalf("DCR 机密客户端兑换: %+v", tr)
	}

	bad := map[string]struct {
		body, err string
	}{
		"缺少 redirect_uris":      {`{"client_name":"x"}`, "invalid_redirect_uri"},
		"http 非本机":              {`{"redirect_uris":["http://app.example.com/cb"]}`, "invalid_redirect_uri"},
		"带 fragment":            {`{"redirect_uris":["https://app.example.com/cb#x"]}`, "invalid_redirect_uri"},
		"相对地址":                  {`{"redirect_uris":["/cb"]}`, "invalid_redirect_uri"},
		"不支持的认证方式":              {`{"redirect_uris":["https://a.example.com/cb"],"token_endpoint_auth_method":"client_secret_jwt"}`, "invalid_client_metadata"},
		"client_credentials":    {`{"redirect_uris":["https://a.example.com/cb"],"grant_types":["client_credentials"]}`, "invalid_client_metadata"},
		"response_types 非 code": {`{"redirect_uris":["https://a.example.com/cb"],"response_types":["token"]}`, "invalid_client_metadata"},
		"pkjwt 缺少 jwks":         {`{"redirect_uris":["https://a.example.com/cb"],"token_endpoint_auth_method":"private_key_jwt"}`, "invalid_client_metadata"},
		"不是 JSON":               {`not json`, "invalid_client_metadata"},
	}
	for name, c := range bad {
		st, m := e.register(c.body)
		if st != 400 || m["error"] != c.err {
			t.Errorf("%s: 应 400 %s，实际 %d %v", name, c.err, st, m)
		}
	}

	// private_key_jwt 注册
	k := newClientKey(t, "dcr-1")
	st, m = e.register(fmt.Sprintf(`{"redirect_uris":["https://app.example.com/cb"],"token_endpoint_auth_method":"private_key_jwt","jwks":%s}`, k.jwks))
	if st != 201 || m["client_secret"] != nil {
		t.Fatalf("注册 pkjwt 客户端: %d %v", st, m)
	}
}

func TestDynamicClientRegistrationRateLimit(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.RegisterRate = rate.Every(time.Minute); o.RegisterBurst = 2 })
	e.tx(func(ctx context.Context, tx pgx.Tx) error {
		return store.PutSetting(ctx, tx, SettingDCREnabled, true, "", time.Now())
	})
	t.Cleanup(func() { e.exec(`DELETE FROM platform.setting WHERE key = $1`, SettingDCREnabled) })
	body := `{"redirect_uris":["https://app.example.com/cb"],"token_endpoint_auth_method":"none"}`
	for i := range 2 {
		if st, m := e.register(body); st != 201 {
			t.Fatalf("第 %d 次: %d %v", i, st, m)
		}
	}
	resp, err := http.Post(e.ts.URL+"/oauth/register", "application/json", bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("超出频率应 429 并带 Retry-After: %d %v", resp.StatusCode, resp.Header)
	}
	e.advance(time.Minute)
	if st, _ := e.register(body); st != 201 {
		t.Fatalf("恢复后应允许注册: %d", st)
	}
}

// 聚合端点：签发受众为 <base>/mcp 的令牌，并提供其 PRM。
func TestAggregateEndpointToken(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	svc := e.createService(ServiceClientInput{Name: "聚合", AuthMethod: AuthClientSecretBasic})
	agg := e.ts.URL + "/mcp"
	form := url.Values{"grant_type": {"client_credentials"}, "scope": {"platform:read app:crm:read"}, "resource": {agg}}
	tr := e.postForm("/oauth/token", form, svc.ClientID, svc.ClientSecret)
	if tr.Status != 200 {
		t.Fatalf("聚合端点令牌: %+v", tr)
	}
	p, err := e.srv.VerifyBearer(ctx, tr.AccessToken, agg+"/")
	if err != nil || !slices.Contains(p.Scopes, "app:crm:read") || !slices.Contains(p.Scopes, "platform:read") {
		t.Fatalf("聚合端点令牌校验: %v %+v", err, p)
	}
	if _, err := e.srv.VerifyBearer(ctx, tr.AccessToken, e.resource); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatalf("聚合端点令牌不能用于平台端点: %v", err)
	}
	form.Set("scope", "app:CRM:read")
	if r := e.postForm("/oauth/token", form, svc.ClientID, svc.ClientSecret); r.Error != "invalid_scope" {
		t.Fatalf("非法 scope 应 invalid_scope: %+v", r)
	}

	resp, err := http.Get(e.ts.URL + "/.well-known/oauth-protected-resource/mcp")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m prm
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil || resp.StatusCode != 200 {
		t.Fatalf("聚合 PRM: %d %v", resp.StatusCode, err)
	}
	if m.Resource != agg || !slices.Equal(m.AuthorizationServers, []string{e.issuer}) ||
		!slices.Equal(m.ScopesSupported, []string{"platform:read", "platform:write", "platform:admin", "offline_access"}) {
		t.Fatalf("聚合 PRM 内容: %+v", m)
	}
}
