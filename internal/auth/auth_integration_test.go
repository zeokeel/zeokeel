package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/pquerna/otp/totp"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

const (
	site    = "https://zeokeel.example.com"
	testDEK = "dek_platform_secrets"
)

var seq atomic.Int64

type env struct {
	t   *testing.T
	db  *storetest.Env
	svc *Service
	h   http.Handler
	now atomic.Pointer[time.Time]
	kr  *crypto.Keyring
}

func (e *env) clock() time.Time { return *e.now.Load() }
func (e *env) advance(d time.Duration) {
	n := e.clock().Add(d)
	e.now.Store(&n)
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	err := store.InTx(context.Background(), e.db.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sql, args...)
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) queryInt(sql string, args ...any) (n int) {
	e.t.Helper()
	err := store.InTx(context.Background(), e.db.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, sql, args...).Scan(&n)
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

func newEnv(t *testing.T, mod ...func(*Options)) *env {
	t.Helper()
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := &env{t: t, db: storetest.New(t), kr: crypto.NewKeyring()}
	n := time.Now().UTC().Truncate(time.Second)
	e.now.Store(&n)
	dek := make([]byte, 32)
	_, _ = rand.Read(dek)
	if err := e.kr.Add(testDEK, dek); err != nil {
		t.Fatal(err)
	}
	signer, _ := crypto.NewSigner(dek)
	var err error
	opts := Options{DB: e.db.Runtime, Keyring: e.kr, Signer: signer, PublicURL: site + "/", Now: e.clock, TOTPKeyID: testDEK}
	for _, m := range mod {
		m(&opts)
	}
	e.svc, err = New(opts)
	if err != nil {
		t.Fatal(err)
	}
	e.h = e.svc.Handler()
	return e
}

type user struct {
	id       uuid.UUID
	username string
	password string
}

func (e *env) newUser(mod ...string) user {
	u := user{id: uuid.Must(uuid.NewV7()), username: fmt.Sprintf("authuser%d", seq.Add(1)), password: "correct-horse-battery"}
	h, err := crypto.HashPassword(u.password)
	if err != nil {
		e.t.Fatal(err)
	}
	status, service := "active", false
	for _, m := range mod {
		switch m {
		case "disabled":
			status = "disabled"
		case "service":
			service = true
		}
	}
	e.exec(`INSERT INTO platform.users (id, username, display_name, status, password_hash, is_service, created_at, updated_at)
VALUES ($1, $2, $2, $3, $4, $5, now(), now())`, u.id, u.username, status, h, service)
	return u
}

type result struct {
	status  int
	body    map[string]any
	cookies []*http.Cookie
	header  http.Header
}

func (e *env) do(method, path string, body any, cookies ...*http.Cookie) result {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	r := httptest.NewRequest(method, site+path, rd)
	r.Header.Set("Content-Type", "application/json")
	if method != http.MethodGet {
		r.Header.Set("Origin", site)
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	res := result{status: w.Code, cookies: w.Result().Cookies(), header: w.Header()}
	_ = json.Unmarshal(w.Body.Bytes(), &res.body)
	return res
}

func (res result) cookie(name string) *http.Cookie {
	for _, c := range res.cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func (e *env) login(u user, password string) result {
	return e.do(http.MethodPost, "/auth/login", map[string]string{"username": u.username, "password": password})
}

func (e *env) verify(c *http.Cookie, method string) (*contract.Principal, error) {
	r := httptest.NewRequest(method, site+"/api/call/x", nil)
	if method != http.MethodGet {
		r.Header.Set("Origin", site)
	}
	r.AddCookie(c)
	return e.svc.VerifySession(r)
}

func isCode(err error, c contract.Code) bool {
	var ce *contract.Error
	return errors.As(err, &ce) && ce.Code == c
}

func TestLoginAndVerifySession(t *testing.T) {
	e := newEnv(t)
	u := e.newUser()
	res := e.login(u, u.password)
	if res.status != 200 || res.body["status"] != "ok" {
		t.Fatalf("登录失败: %+v", res)
	}
	c := res.cookie(CookieName)
	if c == nil || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || len(c.Value) != 43 {
		t.Fatalf("会话 Cookie 错误: %+v", c)
	}
	// 只存 SHA-256
	if n := e.queryInt(`SELECT count(*) FROM platform.web_session WHERE id_hash = $1 AND auth_methods = '{pwd}'`, hashID(c.Value)); n != 1 {
		t.Fatal("会话行应以 ID 的 SHA-256 存储")
	}
	if n := e.queryInt(`SELECT count(*) FROM platform.users WHERE id = $1 AND last_login_at IS NOT NULL`, u.id); n != 1 {
		t.Fatal("应更新 last_login_at")
	}
	p, err := e.verify(c, http.MethodGet)
	if err != nil {
		t.Fatal(err)
	}
	if p.UserID != u.id || p.Channel != contract.ChannelUI || p.ClientID != "web-console" || !p.AuthTime.Equal(e.clock()) {
		t.Fatalf("Principal 错误: %+v", p)
	}
	// /auth/session
	if s := e.do(http.MethodGet, "/auth/session", nil, c); s.status != 200 || s.body["userId"] != u.id.String() {
		t.Fatalf("/auth/session: %+v", s)
	}
	// 非 GET 请求校验 Origin
	r := httptest.NewRequest(http.MethodPost, site+"/api/call/x", nil)
	r.AddCookie(c)
	if _, err := e.svc.VerifySession(r); !isCode(err, contract.CodeForbidden) {
		t.Fatalf("缺少 Origin 的 POST 应 forbidden: %v", err)
	}
	r.Header.Set("Origin", "https://evil.example.com")
	if _, err := e.svc.VerifySession(r); !isCode(err, contract.CodeForbidden) {
		t.Fatalf("跨站 Origin 应 forbidden: %v", err)
	}
	if _, err := e.verify(c, http.MethodPost); err != nil {
		t.Fatal(err)
	}
	// 没有 Cookie / 伪造 Cookie
	if _, err := e.svc.VerifySession(httptest.NewRequest(http.MethodGet, site+"/", nil)); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatal(err)
	}
	if _, err := e.verify(&http.Cookie{Name: CookieName, Value: "forged"}, http.MethodGet); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatal(err)
	}
	// 登出
	if out := e.do(http.MethodPost, "/auth/logout", nil, c); out.status != http.StatusNoContent || out.cookie(CookieName) == nil || out.cookie(CookieName).MaxAge >= 0 {
		t.Fatalf("登出: %+v", out)
	}
	if _, err := e.verify(c, http.MethodGet); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatal("登出后会话应失效")
	}
}

func TestLoginRejections(t *testing.T) {
	e := newEnv(t)
	u := e.newUser()
	wrong := e.login(u, "wrong-password")
	if wrong.status != 401 || wrong.cookie(CookieName) != nil {
		t.Fatalf("错误密码应 401: %+v", wrong)
	}
	same := func(r result) bool {
		return r.status == wrong.status && r.body["code"] == wrong.body["code"] && r.body["message"] == wrong.body["message"]
	}
	if r := e.do(http.MethodPost, "/auth/login", map[string]string{"username": "nosuchuser", "password": "x"}); !same(r) {
		t.Fatalf("不存在的用户应与密码错误相同: %+v", r)
	}
	d := e.newUser("disabled")
	if r := e.login(d, d.password); !same(r) {
		t.Fatalf("停用用户应与密码错误相同: %+v", r)
	}
	s := e.newUser("service")
	if r := e.login(s, s.password); !same(r) {
		t.Fatalf("服务账号应与密码错误相同: %+v", r)
	}
	// 用户名大小写不敏感
	if r := e.do(http.MethodPost, "/auth/login", map[string]string{"username": strings.ToUpper(u.username), "password": u.password}); r.status != 200 {
		t.Fatalf("用户名应按小写匹配: %+v", r)
	}
	// 跨站登录请求
	r := httptest.NewRequest(http.MethodPost, site+"/auth/login", strings.NewReader(`{"username":"a","password":"b"}`))
	r.Header.Set("Origin", "https://evil.example.com")
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("跨站 POST 应 403，实际 %d", w.Code)
	}
}

func TestLoginLockout(t *testing.T) {
	e := newEnv(t)
	u := e.newUser()
	for i := 0; i < 5; i++ {
		if r := e.login(u, "bad"); r.status != 401 {
			t.Fatalf("第 %d 次: %+v", i, r)
		}
		e.advance(time.Minute)
	}
	// 锁定期间正确密码也返回相同的失败响应
	if r := e.login(u, u.password); r.status != 401 || r.cookie(CookieName) != nil {
		t.Fatalf("锁定期间应拒绝: %+v", r)
	}
	if n := e.queryInt(`SELECT count(*) FROM platform.login_failure WHERE key = $1 AND locked_until IS NOT NULL`, "user:"+u.username); n != 1 {
		t.Fatal("锁定应记录在 login_failure（键 user:<小写用户名>）")
	}
	e.advance(15 * time.Minute)
	if r := e.login(u, u.password); r.status != 200 {
		t.Fatalf("锁定 15 分钟后应可登录: %+v", r)
	}
	if n := e.queryInt(`SELECT count(*) FROM platform.login_failure WHERE key = $1`, "user:"+u.username); n != 0 {
		t.Fatal("登录成功应清除失败计数")
	}

	// 窗口：失败分散在 15 分钟以外时计数重新开始
	for i := 0; i < 4; i++ {
		e.login(u, "bad")
	}
	e.advance(16 * time.Minute)
	e.login(u, "bad") // 新窗口第 1 次
	if r := e.login(u, u.password); r.status != 200 {
		t.Fatalf("窗口过期后计数应重新开始: %+v", r)
	}

	// 不存在的用户名也计数
	ghost := user{username: fmt.Sprintf("ghost%d", seq.Add(1))}
	for i := 0; i < 5; i++ {
		e.login(ghost, "x")
	}
	if n := e.queryInt(`SELECT count(*) FROM platform.login_failure WHERE key = $1 AND locked_until IS NOT NULL`, "user:"+ghost.username); n != 1 {
		t.Fatal("不存在的用户名同样计数锁定")
	}
}

func TestSessionTimeouts(t *testing.T) {
	e := newEnv(t)
	u := e.newUser()
	c := e.login(u, u.password).cookie(CookieName)
	// 活跃使用：每 7 小时访问一次，直到绝对有效期
	for i := 0; i < 23; i++ { // 161 小时
		e.advance(7 * time.Hour)
		if _, err := e.verify(c, http.MethodGet); err != nil {
			t.Fatalf("第 %d 次访问（%v）: %v", i, time.Duration(i+1)*7*time.Hour, err)
		}
	}
	e.advance(7 * time.Hour) // 168 小时
	if _, err := e.verify(c, http.MethodGet); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatal("超过绝对有效期 7 天应失效")
	}
	// 闲置 8 小时
	c = e.login(u, u.password).cookie(CookieName)
	e.advance(8*time.Hour + time.Second)
	if _, err := e.verify(c, http.MethodGet); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatal("闲置 8 小时应失效")
	}
	// platform.setting 覆盖闲置时长
	e.exec(`INSERT INTO platform.setting (key, value, updated_at) VALUES ($1, '"1h"', now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, SettingSessionIdleTimeout)
	t.Cleanup(func() { e.exec(`DELETE FROM platform.setting WHERE key = $1`, SettingSessionIdleTimeout) })
	e.svc.HandleEvent(store.Event{Type: store.EventSettingsChanged, Key: SettingSessionIdleTimeout})
	c = e.login(u, u.password).cookie(CookieName)
	e.advance(61 * time.Minute)
	if _, err := e.verify(c, http.MethodGet); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatal("设置覆盖后闲置 1 小时应失效")
	}
}

func TestDisabledUserAndRevokeSessions(t *testing.T) {
	e := newEnv(t)
	u := e.newUser()
	c1 := e.login(u, u.password).cookie(CookieName)
	c2 := e.login(u, u.password).cookie(CookieName)
	e.exec(`UPDATE platform.users SET status = 'disabled' WHERE id = $1`, u.id)
	if _, err := e.verify(c1, http.MethodGet); !isCode(err, contract.CodeUnauthenticated) {
		t.Fatal("停用用户的会话应失效")
	}
	e.exec(`UPDATE platform.users SET status = 'active' WHERE id = $1`, u.id)
	err := store.InTx(context.Background(), e.db.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		return RevokeUserSessions(ctx, tx, u.id.String())
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []*http.Cookie{c1, c2} {
		if _, err := e.verify(c, http.MethodGet); !isCode(err, contract.CodeUnauthenticated) {
			t.Fatal("强制下线后全部会话应失效")
		}
	}
}

func (e *env) enableTOTP(u user) string {
	key, err := totp.Generate(totp.GenerateOpts{Issuer: "zeokeel", AccountName: u.username})
	if err != nil {
		e.t.Fatal(err)
	}
	enc, err := EncryptTOTPSecret(e.kr, testDEK, key.Secret())
	if err != nil {
		e.t.Fatal(err)
	}
	e.exec(`UPDATE platform.users SET totp_secret = $2 WHERE id = $1`, u.id, enc)
	return key.Secret()
}

func TestTOTPLogin(t *testing.T) {
	e := newEnv(t)
	u := e.newUser()
	secret := e.enableTOTP(u)
	res := e.login(u, u.password)
	if res.status != 200 || res.body["status"] != "mfa_required" || res.cookie(CookieName) != nil {
		t.Fatalf("启用 TOTP 应返回 mfa_required: %+v", res)
	}
	mfa := res.cookie(mfaCookieName)
	if mfa == nil {
		t.Fatal("缺少 MFA 临时 Cookie")
	}
	if r := e.do(http.MethodPost, "/auth/mfa", map[string]string{"code": "000000"}, mfa); r.status != 401 {
		t.Fatalf("错误验证码应 401: %+v", r)
	}
	if r := e.do(http.MethodPost, "/auth/mfa", map[string]string{"code": "123456"}); r.status != 401 {
		t.Fatalf("没有 MFA Cookie 应 401: %+v", r)
	}
	code, _ := totp.GenerateCode(secret, e.clock())
	r := e.do(http.MethodPost, "/auth/mfa", map[string]string{"code": code}, mfa)
	if r.status != 200 || r.cookie(CookieName) == nil {
		t.Fatalf("TOTP 验证: %+v", r)
	}
	if n := e.queryInt(`SELECT count(*) FROM platform.web_session WHERE id_hash = $1 AND auth_methods = '{pwd,totp}'`, hashID(r.cookie(CookieName).Value)); n != 1 {
		t.Fatal("auth_methods 应为 [pwd, totp]")
	}
	// MFA Cookie 过期
	res = e.login(u, u.password)
	e.advance(6 * time.Minute)
	code, _ = totp.GenerateCode(secret, e.clock())
	if r := e.do(http.MethodPost, "/auth/mfa", map[string]string{"code": code}, res.cookie(mfaCookieName)); r.status != 401 {
		t.Fatalf("过期的 MFA 状态应 401: %+v", r)
	}
}

func TestReauth(t *testing.T) {
	e := newEnv(t)
	u := e.newUser()
	c := e.login(u, u.password).cookie(CookieName)
	p, _ := e.verify(c, http.MethodGet)
	if e.svc.ReauthRequired(p) {
		t.Fatal("刚登录不需要重新认证")
	}
	e.advance(6 * time.Minute)
	p, _ = e.verify(c, http.MethodGet)
	if !e.svc.ReauthRequired(p) {
		t.Fatal("超过 5 分钟应要求重新认证")
	}
	if r := e.do(http.MethodPost, "/auth/reauth", map[string]string{"password": "bad"}, c); r.status != 401 {
		t.Fatalf("错误密码: %+v", r)
	}
	if n := e.queryInt(`SELECT count FROM platform.login_failure WHERE key = $1`, "user:"+u.username); n != 1 {
		t.Fatal("重新认证失败应计入失败计数")
	}
	r := e.do(http.MethodPost, "/auth/reauth", map[string]any{"password": u.password, "returnTo": "https://evil.com/"}, c)
	if r.status != 200 || r.body["returnTo"] != "/" {
		t.Fatalf("重新认证: %+v", r)
	}
	p, _ = e.verify(c, http.MethodGet)
	if !p.AuthTime.Equal(e.clock()) || e.svc.ReauthRequired(p) {
		t.Fatalf("重新认证应更新 auth_time: %v", p.AuthTime)
	}
	if n := e.queryInt(`SELECT count(*) FROM platform.web_session WHERE user_id = $1`, u.id); n != 1 {
		t.Fatal("重新认证不创建新会话")
	}
	// 未登录不能重新认证
	if r := e.do(http.MethodPost, "/auth/reauth", map[string]string{"password": u.password}); r.status != 401 {
		t.Fatalf("%+v", r)
	}
	// 启用 TOTP 的用户需要验证码
	secret := e.enableTOTP(u)
	if r := e.do(http.MethodPost, "/auth/reauth", map[string]string{"password": u.password}, c); r.status != 401 {
		t.Fatalf("缺少 TOTP 应失败: %+v", r)
	}
	code, _ := totp.GenerateCode(secret, e.clock())
	if r := e.do(http.MethodPost, "/auth/reauth", map[string]string{"password": u.password, "totp": code}, c); r.status != 200 {
		t.Fatalf("密码 + TOTP: %+v", r)
	}
	if n := e.queryInt(`SELECT count(*) FROM platform.web_session WHERE id_hash = $1 AND auth_methods = '{pwd,totp}'`, hashID(c.Value)); n != 1 {
		t.Fatal("重新认证应更新 auth_methods")
	}
}

func TestEncryptTOTPSecret(t *testing.T) {
	kr := crypto.NewKeyring()
	_ = kr.Add(testDEK, bytes.Repeat([]byte{3}, 32))
	enc, err := EncryptTOTPSecret(kr, testDEK, "JBSWY3DPEHPK3PXP")
	if err != nil || !strings.HasPrefix(enc, "v1:"+testDEK+":") {
		t.Fatalf("%s %v", enc, err)
	}
	b, err := kr.Decrypt(enc)
	if err != nil || string(b) != "JBSWY3DPEHPK3PXP" {
		t.Fatal("解密失败")
	}
}

// 越权修复（ADR-523）：同一个 TOTP 验证码（同一时间步）只能用一次；更早时间步的验证码也不再接受。
func TestTOTPCodeNotReusable(t *testing.T) {
	e := newEnv(t)
	u := e.newUser()
	secret := e.enableTOTP(u)
	mfa := func() *http.Cookie { return e.login(u, u.password).cookie(mfaCookieName) }
	code, _ := totp.GenerateCode(secret, e.clock())
	if r := e.do(http.MethodPost, "/auth/mfa", map[string]string{"code": code}, mfa()); r.status != 200 {
		t.Fatalf("首次使用: %+v", r)
	}
	if r := e.do(http.MethodPost, "/auth/mfa", map[string]string{"code": code}, mfa()); r.status != 401 {
		t.Fatalf("重复使用同一验证码应 401: %+v", r)
	}
	e.advance(30 * time.Second)
	if r := e.do(http.MethodPost, "/auth/mfa", map[string]string{"code": code}, mfa()); r.status != 401 {
		t.Fatalf("上一时间步已用过的验证码仍应 401: %+v", r)
	}
	next, _ := totp.GenerateCode(secret, e.clock())
	if r := e.do(http.MethodPost, "/auth/mfa", map[string]string{"code": next}, mfa()); r.status != 200 {
		t.Fatalf("新时间步的验证码: %+v", r)
	}
}
