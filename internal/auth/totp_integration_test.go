package auth

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
)

// enrollTOTP 走完 TOTP 注册：setup → enable，返回种子与恢复码。
func (e *env) enrollTOTP(c *http.Cookie) (string, []string) {
	e.t.Helper()
	r := e.do(http.MethodPost, "/auth/totp/setup", nil, c)
	if r.status != 200 {
		e.t.Fatalf("setup: %+v", r)
	}
	secret, _ := r.body["secret"].(string)
	token, _ := r.body["enrollToken"].(string)
	code, _ := totp.GenerateCode(secret, e.clock())
	r = e.do(http.MethodPost, "/auth/totp/enable", map[string]string{"enrollToken": token, "code": code}, c)
	if r.status != 200 {
		e.t.Fatalf("enable: %+v", r)
	}
	var codes []string
	for _, v := range r.body["recoveryCodes"].([]any) {
		codes = append(codes, v.(string))
	}
	return secret, codes
}

func TestTOTPEnrollment(t *testing.T) {
	e := newEnv(t)
	u := e.newUser()
	c := e.login(u, u.password).cookie(CookieName)

	// 未登录
	if r := e.do(http.MethodPost, "/auth/totp/setup", nil); r.status != 401 {
		t.Fatalf("未登录应 401: %+v", r)
	}
	r := e.do(http.MethodPost, "/auth/totp/setup", nil, c)
	if r.status != 200 || r.body["secret"] == nil || r.body["enrollToken"] == nil ||
		!strings.HasPrefix(r.body["otpauthUrl"].(string), "otpauth://totp/") || !strings.Contains(r.body["otpauthUrl"].(string), u.username) {
		t.Fatalf("setup: %+v", r)
	}
	secret, token := r.body["secret"].(string), r.body["enrollToken"].(string)
	// 错误验证码不启用
	if r := e.do(http.MethodPost, "/auth/totp/enable", map[string]string{"enrollToken": token, "code": "000000"}, c); r.status != 422 {
		t.Fatalf("错误验证码应 422: %+v", r)
	}
	// 篡改的注册令牌
	code, _ := totp.GenerateCode(secret, e.clock())
	if r := e.do(http.MethodPost, "/auth/totp/enable", map[string]string{"enrollToken": token + "x", "code": code}, c); r.status != 400 {
		t.Fatalf("篡改的注册令牌应 400: %+v", r)
	}
	// 其他用户不能使用该令牌
	u2 := e.newUser()
	c2 := e.login(u2, u2.password).cookie(CookieName)
	if r := e.do(http.MethodPost, "/auth/totp/enable", map[string]string{"enrollToken": token, "code": code}, c2); r.status != 400 {
		t.Fatalf("其他用户的注册令牌应 400: %+v", r)
	}
	r = e.do(http.MethodPost, "/auth/totp/enable", map[string]string{"enrollToken": token, "code": code}, c)
	codes, _ := r.body["recoveryCodes"].([]any)
	if r.status != 200 || len(codes) != RecoveryCodeCount {
		t.Fatalf("enable: %+v", r)
	}
	if r := e.do(http.MethodGet, "/auth/session", nil, c); r.body["totpEnabled"] != true {
		t.Fatalf("会话应显示 TOTP 已启用: %+v", r)
	}
	// 已启用时再次 setup：冲突
	if r := e.do(http.MethodPost, "/auth/totp/setup", nil, c); r.status != 409 {
		t.Fatalf("已启用应 409: %+v", r)
	}
	// 注册令牌过期
	r = e.do(http.MethodPost, "/auth/totp/setup", nil, c2)
	e.advance(11 * time.Minute)
	code, _ = totp.GenerateCode(r.body["secret"].(string), e.clock())
	c2 = e.login(u2, u2.password).cookie(CookieName)
	if r := e.do(http.MethodPost, "/auth/totp/enable", map[string]string{"enrollToken": r.body["enrollToken"].(string), "code": code}, c2); r.status != 400 {
		t.Fatalf("过期的注册令牌应 400: %+v", r)
	}

	// 登录需要第二步
	res := e.login(u, u.password)
	if res.body["status"] != "mfa_required" {
		t.Fatalf("%+v", res)
	}
	code, _ = totp.GenerateCode(secret, e.clock())
	if r := e.do(http.MethodPost, "/auth/mfa", map[string]string{"code": code}, res.cookie(mfaCookieName)); r.status != 200 {
		t.Fatalf("mfa: %+v", r)
	}
}

func TestTOTPRequiresRecentAuth(t *testing.T) {
	e := newEnv(t)
	u := e.newUser()
	c := e.login(u, u.password).cookie(CookieName)
	e.advance(6 * time.Minute)
	for _, path := range []string{"/auth/totp/setup", "/auth/totp/disable", "/auth/totp/recovery-codes"} {
		r := e.do(http.MethodPost, path, nil, c)
		details, _ := r.body["details"].(map[string]any)
		if r.status != 403 || details["reauthRequired"] != true {
			t.Fatalf("%s 超出重新认证窗口应 403 reauthRequired: %+v", path, r)
		}
	}
	if r := e.do(http.MethodPost, "/auth/reauth", map[string]string{"password": u.password}, c); r.status != 200 {
		t.Fatal(r)
	}
	if r := e.do(http.MethodPost, "/auth/totp/setup", nil, c); r.status != 200 {
		t.Fatalf("重新认证后可以注册: %+v", r)
	}
}

func TestRecoveryCodes(t *testing.T) {
	e := newEnv(t)
	u := e.newUser()
	c := e.login(u, u.password).cookie(CookieName)
	_, codes := e.enrollTOTP(c)

	// 恢复码代替 TOTP 完成登录，且只能使用一次
	res := e.login(u, u.password)
	r := e.do(http.MethodPost, "/auth/mfa", map[string]string{"recoveryCode": strings.ToUpper(codes[0])}, res.cookie(mfaCookieName))
	if r.status != 200 || r.cookie(CookieName) == nil {
		t.Fatalf("恢复码登录: %+v", r)
	}
	if n := e.queryInt(`SELECT count(*) FROM platform.web_session WHERE id_hash = $1 AND auth_methods = '{pwd,totp}'`, hashID(r.cookie(CookieName).Value)); n != 1 {
		t.Fatal("恢复码登录的 auth_methods 应为 [pwd, totp]")
	}
	res = e.login(u, u.password)
	if r := e.do(http.MethodPost, "/auth/mfa", map[string]string{"recoveryCode": codes[0]}, res.cookie(mfaCookieName)); r.status != 401 {
		t.Fatalf("已使用的恢复码应拒绝: %+v", r)
	}
	if n := e.queryInt(`SELECT count FROM platform.login_failure WHERE key = $1`, "user:"+u.username); n != 1 {
		t.Fatal("错误恢复码计入失败计数")
	}
	if r := e.do(http.MethodGet, "/auth/session", nil, c); r.body["recoveryCodesRemaining"] != float64(RecoveryCodeCount-1) {
		t.Fatalf("剩余恢复码: %+v", r.body)
	}
	// 重新认证也可以用恢复码
	e.advance(6 * time.Minute)
	if r := e.do(http.MethodPost, "/auth/reauth", map[string]string{"password": u.password, "recoveryCode": codes[1]}, c); r.status != 200 {
		t.Fatalf("恢复码重新认证: %+v", r)
	}
	// 重新生成：旧码全部失效
	r = e.do(http.MethodPost, "/auth/totp/recovery-codes", nil, c)
	fresh, _ := r.body["recoveryCodes"].([]any)
	if r.status != 200 || len(fresh) != RecoveryCodeCount {
		t.Fatalf("重新生成: %+v", r)
	}
	res = e.login(u, u.password)
	if r := e.do(http.MethodPost, "/auth/mfa", map[string]string{"recoveryCode": codes[2]}, res.cookie(mfaCookieName)); r.status != 401 {
		t.Fatalf("重新生成后旧恢复码失效: %+v", r)
	}
	if r := e.do(http.MethodPost, "/auth/mfa", map[string]string{"recoveryCode": fresh[0].(string)}, res.cookie(mfaCookieName)); r.status != 200 {
		t.Fatalf("新恢复码: %+v", r)
	}
}

func TestDisableTOTP(t *testing.T) {
	e := newEnv(t)
	u := e.newUser()
	c := e.login(u, u.password).cookie(CookieName)
	e.enrollTOTP(c)
	if r := e.do(http.MethodPost, "/auth/totp/disable", nil, c); r.status != 200 {
		t.Fatalf("disable: %+v", r)
	}
	if res := e.login(u, u.password); res.body["status"] != "ok" {
		t.Fatalf("停用 TOTP 后直接登录: %+v", res)
	}
	if r := e.do(http.MethodPost, "/auth/totp/recovery-codes", nil, c); r.status != 409 {
		t.Fatalf("未启用 TOTP 时生成恢复码应 409: %+v", r)
	}
}

func TestLegacyTOTPSecretFormat(t *testing.T) {
	// 早期写入的 totp_secret 只含 Base32 种子（无恢复码），仍可登录。
	e := newEnv(t)
	u := e.newUser()
	secret := e.enableTOTP(u)
	res := e.login(u, u.password)
	code, _ := totp.GenerateCode(secret, e.clock())
	if r := e.do(http.MethodPost, "/auth/mfa", map[string]string{"code": code}, res.cookie(mfaCookieName)); r.status != 200 {
		t.Fatalf("%+v", r)
	}
	if r := e.do(http.MethodPost, "/auth/mfa", map[string]string{"recoveryCode": "aaaaa-bbbbb"}, e.login(u, u.password).cookie(mfaCookieName)); r.status != 401 {
		t.Fatalf("%+v", r)
	}
}
