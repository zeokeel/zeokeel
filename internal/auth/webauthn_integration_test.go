package auth

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/google/uuid"
	"github.com/pquerna/otp/totp"
)

// authenticator 是测试内的虚拟 WebAuthn 认证器（ES256，attestation "none"）。
type authenticator struct {
	t      *testing.T
	key    *ecdsa.PrivateKey
	credID []byte
	userID []byte
	count  uint32
	uv     bool // 是否执行了用户验证
	be     bool // 备份资格（BE）
	aaguid []byte
}

func newAuthenticator(t *testing.T) *authenticator {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return &authenticator{t: t, key: key, credID: id, uv: true}
}

var b64 = base64.RawURLEncoding

func rpIDHash() []byte {
	h := sha256.Sum256([]byte("zeokeel.example.com"))
	return h[:]
}

func (a *authenticator) flags(attested bool) byte {
	f := byte(0x01) // UP
	if a.uv {
		f |= 0x04
	}
	if a.be {
		f |= 0x08
	}
	if attested {
		f |= 0x40
	}
	return f
}

func clientData(typ string, options map[string]any, origin string) []byte {
	pk := options["publicKey"].(map[string]any)
	b, _ := json.Marshal(map[string]any{"type": typ, "challenge": pk["challenge"], "origin": origin, "crossOrigin": false})
	return b
}

// create 响应注册选项，返回 PublicKeyCredential JSON。
func (a *authenticator) create(options map[string]any, origin string) map[string]any {
	a.t.Helper()
	user := options["publicKey"].(map[string]any)["user"].(map[string]any)
	a.userID, _ = b64.DecodeString(user["id"].(string))
	raw, _ := a.key.PublicKey.Bytes()
	cose, err := webauthncbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: raw[1:33], -3: raw[33:65]})
	if err != nil {
		a.t.Fatal(err)
	}
	auth := append([]byte{}, rpIDHash()...)
	auth = append(auth, a.flags(true))
	auth = binary.BigEndian.AppendUint32(auth, a.count)
	aaguid := a.aaguid
	if aaguid == nil {
		aaguid = make([]byte, 16)
	}
	auth = append(auth, aaguid...) // AAGUID
	auth = binary.BigEndian.AppendUint16(auth, uint16(len(a.credID)))
	auth = append(auth, a.credID...)
	auth = append(auth, cose...)
	att, err := webauthncbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": auth})
	if err != nil {
		a.t.Fatal(err)
	}
	return map[string]any{
		"id": b64.EncodeToString(a.credID), "rawId": b64.EncodeToString(a.credID), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON":    b64.EncodeToString(clientData("webauthn.create", options, origin)),
			"attestationObject": b64.EncodeToString(att),
		},
	}
}

// get 响应断言选项。
func (a *authenticator) get(options map[string]any, origin string) map[string]any {
	a.t.Helper()
	a.count++
	auth := append([]byte{}, rpIDHash()...)
	auth = append(auth, a.flags(false))
	auth = binary.BigEndian.AppendUint32(auth, a.count)
	cd := clientData("webauthn.get", options, origin)
	h := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, auth...), h[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, a.key, digest[:])
	if err != nil {
		a.t.Fatal(err)
	}
	return map[string]any{
		"id": b64.EncodeToString(a.credID), "rawId": b64.EncodeToString(a.credID), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON": b64.EncodeToString(cd), "authenticatorData": b64.EncodeToString(auth),
			"signature": b64.EncodeToString(sig), "userHandle": b64.EncodeToString(a.userID),
		},
	}
}

// ceremony 执行 begin → 认证器 → finish，返回 finish 的结果。
func (e *env) ceremony(kind string, a *authenticator, extra map[string]any, cookies ...*http.Cookie) result {
	e.t.Helper()
	r := e.do(http.MethodPost, "/auth/webauthn/"+kind+"/begin", nil, cookies...)
	if r.status != 200 {
		return r
	}
	state := r.cookie(webauthnCookieName)
	if state == nil {
		e.t.Fatalf("%s begin 缺少状态 Cookie: %+v", kind, r)
	}
	var cred map[string]any
	if kind == "register" {
		cred = a.create(r.body, site)
	} else {
		cred = a.get(r.body, site)
	}
	body := map[string]any{"credential": cred}
	for k, v := range extra {
		body[k] = v
	}
	return e.do(http.MethodPost, "/auth/webauthn/"+kind+"/finish", body, append(cookies, state)...)
}

func TestWebAuthnRegisterAndPasswordlessLogin(t *testing.T) {
	e := newEnv(t)
	u := e.newUser()
	c := e.login(u, u.password).cookie(CookieName)
	a := newAuthenticator(t)

	// 未登录不能注册
	if r := e.do(http.MethodPost, "/auth/webauthn/register/begin", nil); r.status != 401 {
		t.Fatalf("%+v", r)
	}
	begin := e.do(http.MethodPost, "/auth/webauthn/register/begin", nil, c)
	pk, _ := begin.body["publicKey"].(map[string]any)
	if begin.status != 200 || pk["rp"].(map[string]any)["id"] != "zeokeel.example.com" {
		t.Fatalf("注册选项: %+v", begin)
	}
	r := e.ceremony("register", a, map[string]any{"name": "我的密钥"}, c)
	if r.status != 200 {
		t.Fatalf("注册: %+v", r)
	}
	creds, err := e.svc.ListWebAuthnCredentials(t.Context(), u.id)
	if err != nil || len(creds) != 1 || creds[0].Name != "我的密钥" {
		t.Fatalf("凭据列表: %v %+v", err, creds)
	}
	// 同一凭据不能重复注册
	if r := e.ceremony("register", a, nil, c); r.status == 200 {
		t.Fatalf("重复注册应失败: %+v", r)
	}

	// 免密登录（可发现凭据）
	r = e.ceremony("login", a, nil)
	if r.status != 200 || r.body["status"] != "ok" || r.cookie(CookieName) == nil {
		t.Fatalf("免密登录: %+v", r)
	}
	if n := e.queryInt(`SELECT count(*) FROM platform.web_session WHERE id_hash = $1 AND auth_methods = '{webauthn}'`, hashID(r.cookie(CookieName).Value)); n != 1 {
		t.Fatal("auth_methods 应为 [webauthn]")
	}
	if n := e.queryInt(`SELECT sign_count FROM platform.webauthn_credential WHERE id = $1`, a.credID); n != int(a.count) {
		t.Fatalf("应更新签名计数: %d", n)
	}
	// 免密登录要求用户验证
	a.uv = false
	if r := e.ceremony("login", a, nil); r.status != 401 {
		t.Fatalf("缺少用户验证应拒绝: %+v", r)
	}
	a.uv = true
	// 计数回退（疑似克隆）：拒绝
	a.count = 0
	if r := e.ceremony("login", a, nil); r.status != 401 {
		t.Fatalf("签名计数回退应拒绝: %+v", r)
	}
	a.count = 100
	// 其他密钥冒充同一凭据：拒绝
	fake := newAuthenticator(t)
	fake.credID, fake.userID, fake.count = a.credID, a.userID, 200
	if r := e.ceremony("login", fake, nil); r.status != 401 {
		t.Fatalf("签名无效应拒绝: %+v", r)
	}
	// 缺少状态 Cookie / 状态与仪式不符
	begin = e.do(http.MethodPost, "/auth/webauthn/login/begin", nil)
	if r := e.do(http.MethodPost, "/auth/webauthn/login/finish", map[string]any{"credential": a.get(begin.body, site)}); r.status != 401 {
		t.Fatalf("缺少状态 Cookie: %+v", r)
	}
	reg := e.do(http.MethodPost, "/auth/webauthn/register/begin", nil, c)
	if r := e.do(http.MethodPost, "/auth/webauthn/login/finish", map[string]any{"credential": a.get(reg.body, site)}, reg.cookie(webauthnCookieName)); r.status != 401 {
		t.Fatalf("注册状态不能用于登录: %+v", r)
	}
	// 错误的 origin
	begin = e.do(http.MethodPost, "/auth/webauthn/login/begin", nil)
	if r := e.do(http.MethodPost, "/auth/webauthn/login/finish", map[string]any{"credential": a.get(begin.body, "https://evil.example.com")}, begin.cookie(webauthnCookieName)); r.status != 401 {
		t.Fatalf("错误 origin: %+v", r)
	}
	// 用户停用
	e.exec(`UPDATE platform.users SET status = 'disabled' WHERE id = $1`, u.id)
	if r := e.ceremony("login", a, nil); r.status != 401 {
		t.Fatalf("停用用户: %+v", r)
	}
	e.exec(`UPDATE platform.users SET status = 'active' WHERE id = $1`, u.id)

	// 删除凭据后不能再登录
	if err := e.svc.DeleteWebAuthnCredential(t.Context(), u.id, a.credID); err != nil {
		t.Fatal(err)
	}
	if r := e.ceremony("login", a, nil); r.status != 401 {
		t.Fatalf("删除后应拒绝: %+v", r)
	}
	if err := e.svc.DeleteWebAuthnCredential(t.Context(), uuid.Must(uuid.NewV7()), a.credID); err == nil {
		t.Fatal("删除不存在的凭据应报错")
	}
}

func TestWebAuthnRegisterRequiresRecentAuth(t *testing.T) {
	e := newEnv(t)
	u := e.newUser()
	c := e.login(u, u.password).cookie(CookieName)
	e.advance(6 * time.Minute)
	r := e.do(http.MethodPost, "/auth/webauthn/register/begin", nil, c)
	if d, _ := r.body["details"].(map[string]any); r.status != 403 || d["reauthRequired"] != true {
		t.Fatalf("超出重新认证窗口: %+v", r)
	}
}

func TestWebAuthnSecondFactor(t *testing.T) {
	e := newEnv(t)
	u := e.newUser()
	c := e.login(u, u.password).cookie(CookieName)
	a := newAuthenticator(t)
	if r := e.ceremony("register", a, nil, c); r.status != 200 {
		t.Fatal(r)
	}
	res := e.login(u, u.password)
	methods, _ := res.body["methods"].([]any)
	if res.body["status"] != "mfa_required" || len(methods) != 1 || methods[0] != "webauthn" {
		t.Fatalf("有 WebAuthn 凭据时密码登录需要第二步: %+v", res)
	}
	mfa := res.cookie(mfaCookieName)
	// 第二因素不要求用户验证（已验证密码）
	a.uv = false
	r := e.ceremony("mfa", a, nil, mfa)
	if r.status != 200 || r.cookie(CookieName) == nil {
		t.Fatalf("WebAuthn 第二步: %+v", r)
	}
	if n := e.queryInt(`SELECT count(*) FROM platform.web_session WHERE id_hash = $1 AND auth_methods = '{pwd,webauthn}'`, hashID(r.cookie(CookieName).Value)); n != 1 {
		t.Fatal("auth_methods 应为 [pwd, webauthn]")
	}
	// 没有 MFA Cookie
	if r := e.do(http.MethodPost, "/auth/webauthn/mfa/begin", nil); r.status != 401 {
		t.Fatalf("%+v", r)
	}
	// 另一用户的凭据不能完成该用户的第二步
	u2 := e.newUser()
	c2 := e.login(u2, u2.password).cookie(CookieName)
	b := newAuthenticator(t)
	e.ceremony("register", b, nil, c2)
	res = e.login(u, u.password)
	b.uv = false
	if r := e.ceremony("mfa", b, nil, res.cookie(mfaCookieName)); r.status != 401 {
		t.Fatalf("其他用户的凭据: %+v", r)
	}
}

func TestWebAuthnReauth(t *testing.T) {
	e := newEnv(t)
	u := e.newUser()
	c := e.login(u, u.password).cookie(CookieName)
	reauthWebAuthn := func() any {
		r := e.do(http.MethodGet, "/auth/session", nil, c)
		opts, _ := r.body["reauth"].(map[string]any)
		return opts["webauthn"]
	}
	// 会话的重新认证方式列出通行密钥（单点登录用户可以用它重新验证，ADR-550）
	if got := reauthWebAuthn(); got != false {
		t.Fatalf("没有通行密钥时 reauth.webauthn 应为 false: %v", got)
	}
	a := newAuthenticator(t)
	e.ceremony("register", a, nil, c)
	if got := reauthWebAuthn(); got != true {
		t.Fatalf("有通行密钥时 reauth.webauthn 应为 true: %v", got)
	}
	e.advance(10 * time.Minute)
	p, _ := e.verify(c, http.MethodGet)
	if !e.svc.ReauthRequired(p) {
		t.Fatal("应需要重新认证")
	}
	// 重新认证要求用户验证
	a.uv = false
	if r := e.ceremony("reauth", a, nil, c); r.status != 401 {
		t.Fatalf("缺少 UV: %+v", r)
	}
	a.uv = true
	r := e.ceremony("reauth", a, map[string]any{"returnTo": "/confirm/x"}, c)
	if r.status != 200 || r.body["returnTo"] != "/confirm/x" || r.cookie(CookieName) != nil {
		t.Fatalf("WebAuthn 重新认证: %+v", r)
	}
	p, _ = e.verify(c, http.MethodGet)
	if e.svc.ReauthRequired(p) {
		t.Fatal("应更新 auth_time")
	}
	if n := e.queryInt(`SELECT count(*) FROM platform.web_session WHERE id_hash = $1 AND auth_methods = '{webauthn}'`, hashID(c.Value)); n != 1 {
		t.Fatal("auth_methods 应为 [webauthn]")
	}
	// 其他用户的凭据不能为该会话重新认证
	u2 := e.newUser()
	b := newAuthenticator(t)
	e.ceremony("register", b, nil, e.login(u2, u2.password).cookie(CookieName))
	if r := e.ceremony("reauth", b, nil, c); r.status != 401 {
		t.Fatalf("其他用户的凭据: %+v", r)
	}
	// 未登录
	if r := e.do(http.MethodPost, "/auth/webauthn/reauth/begin", nil); r.status != 401 {
		t.Fatalf("%+v", r)
	}
}

func TestSecondFactorMethods(t *testing.T) {
	// 同时启用 TOTP 与 WebAuthn 的用户：mfa_required 列出两种方式，TOTP 仍可完成第二步。
	e := newEnv(t)
	u := e.newUser()
	c := e.login(u, u.password).cookie(CookieName)
	a := newAuthenticator(t)
	e.ceremony("register", a, nil, c)
	secret := e.enableTOTP(u)
	res := e.login(u, u.password)
	if m, _ := res.body["methods"].([]any); len(m) != 2 || m[0] != "totp" || m[1] != "webauthn" {
		t.Fatalf("%+v", res)
	}
	code, _ := totp.GenerateCode(secret, e.clock())
	if r := e.do(http.MethodPost, "/auth/mfa", map[string]string{"code": code}, res.cookie(mfaCookieName)); r.status != 200 {
		t.Fatalf("%+v", r)
	}
	// 只有 WebAuthn 时 /auth/mfa（TOTP）不可用
	u2 := e.newUser()
	e.ceremony("register", newAuthenticator(t), nil, e.login(u2, u2.password).cookie(CookieName))
	res = e.login(u2, u2.password)
	if r := e.do(http.MethodPost, "/auth/mfa", map[string]string{"code": "123456"}, res.cookie(mfaCookieName)); r.status != 401 {
		t.Fatalf("%+v", r)
	}
}

// 凭据的 flags、AAGUID、transports 持久化（迁移 0005），BE 一致性检查生效。
func TestWebAuthnPersistedFlags(t *testing.T) {
	e := newEnv(t)
	u := e.newUser()
	c := e.login(u, u.password).cookie(CookieName)
	a := newAuthenticator(t)
	a.be = true
	a.aaguid = []byte("0123456789abcdef")
	begin := e.do(http.MethodPost, "/auth/webauthn/register/begin", nil, c)
	cred := a.create(begin.body, site)
	cred["response"].(map[string]any)["transports"] = []string{"usb", "nfc"}
	if r := e.do(http.MethodPost, "/auth/webauthn/register/finish", map[string]any{"credential": cred}, c, begin.cookie(webauthnCookieName)); r.status != 200 {
		t.Fatalf("注册: %+v", r)
	}
	if n := e.queryInt(`SELECT count(*) FROM platform.webauthn_credential WHERE id = $1 AND aaguid = $2 AND transports = '{usb,nfc}' AND (flags & 8) = 8`, a.credID, a.aaguid); n != 1 {
		t.Fatal("应保存 flags（含 BE）、aaguid、transports")
	}
	if r := e.ceremony("login", a, nil); r.status != 200 {
		t.Fatalf("BE 一致时登录: %+v", r)
	}
	// 断言中的 BE 与注册时不一致：拒绝
	a.be = false
	if r := e.ceremony("login", a, nil); r.status != 401 {
		t.Fatalf("BE 不一致应拒绝: %+v", r)
	}
	// 迁移前写入的凭据（flags 为 NULL）以本次断言为准
	e.exec(`UPDATE platform.webauthn_credential SET flags = NULL WHERE id = $1`, a.credID)
	if r := e.ceremony("login", a, nil); r.status != 200 {
		t.Fatalf("flags 未知的旧凭据: %+v", r)
	}
	if n := e.queryInt(`SELECT count(*) FROM platform.webauthn_credential WHERE id = $1 AND flags IS NOT NULL`, a.credID); n != 1 {
		t.Fatal("登录后应补写 flags")
	}
}
