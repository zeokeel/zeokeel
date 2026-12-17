package auth

import (
	"net/http"
	"testing"
	"time"
)

// 修改本人密码（POST /auth/password，ADR-120）：校验当前密码与密码策略，成功后其他会话失效、当前会话保留。
func TestChangeOwnPassword(t *testing.T) {
	e := newEnv(t)
	u := e.newUser()
	c := e.login(u, u.password).cookie(CookieName)
	other := e.login(u, u.password).cookie(CookieName)
	if c == nil || other == nil {
		t.Fatal("登录失败")
	}

	// 当前密码错误：422，计入失败计数
	r := e.do(http.MethodPost, "/auth/password", map[string]string{"currentPassword": "wrong-password", "newPassword": "brand-new-secret-1"}, c)
	if r.status != http.StatusUnprocessableEntity {
		t.Fatalf("当前密码错误应返回 422: %+v", r)
	}
	if n := e.queryInt(`SELECT count(*) FROM platform.login_failure WHERE key = $1`, failureKey(u.username)); n != 1 {
		t.Fatal("当前密码错误应计入失败计数")
	}
	// 新密码不符合策略
	r = e.do(http.MethodPost, "/auth/password", map[string]string{"currentPassword": u.password, "newPassword": "short"}, c)
	if r.status != http.StatusUnprocessableEntity {
		t.Fatalf("新密码过短应返回 422: %+v", r)
	}
	r = e.do(http.MethodPost, "/auth/password", map[string]string{"currentPassword": u.password, "newPassword": u.username}, c)
	if r.status != http.StatusUnprocessableEntity {
		t.Fatalf("新密码与用户名相同应返回 422: %+v", r)
	}
	// 平台设置提高了最短长度
	e.exec(`INSERT INTO platform.setting (key, value, updated_at) VALUES ('security.password_policy', '{"minLength":20}', now())
ON CONFLICT (key) DO UPDATE SET value = excluded.value`)
	r = e.do(http.MethodPost, "/auth/password", map[string]string{"currentPassword": u.password, "newPassword": "brand-new-secret-1"}, c)
	if r.status != http.StatusUnprocessableEntity {
		t.Fatalf("新密码短于平台策略应返回 422: %+v", r)
	}

	// 成功
	r = e.do(http.MethodPost, "/auth/password", map[string]string{"currentPassword": u.password, "newPassword": "brand-new-secret-long-1"}, c)
	if r.status != http.StatusOK || r.body["status"] != "ok" {
		t.Fatalf("修改密码失败: %+v", r)
	}
	if _, err := e.verify(c, http.MethodGet); err != nil {
		t.Fatalf("当前会话应保留: %v", err)
	}
	if _, err := e.verify(other, http.MethodGet); err == nil {
		t.Fatal("其他会话应失效")
	}
	if e.login(u, u.password).status == http.StatusOK {
		t.Fatal("旧密码不应再能登录")
	}
	if res := e.login(u, "brand-new-secret-long-1"); res.status != http.StatusOK {
		t.Fatalf("新密码应能登录: %+v", res)
	}
}

func TestChangeOwnPasswordRequiresSessionAndLocalPassword(t *testing.T) {
	e := newEnv(t)
	// 未登录
	r := e.do(http.MethodPost, "/auth/password", map[string]string{"currentPassword": "x", "newPassword": "brand-new-secret-1"})
	if r.status != http.StatusUnauthorized {
		t.Fatalf("未登录应返回 401: %+v", r)
	}
	// 没有本地密码的账号（单点登录、目录账号）：409
	u := e.newUser()
	c := e.login(u, u.password).cookie(CookieName)
	e.exec(`UPDATE platform.users SET password_hash = NULL WHERE id = $1`, u.id)
	r = e.do(http.MethodPost, "/auth/password", map[string]string{"currentPassword": u.password, "newPassword": "brand-new-secret-1"}, c)
	if r.status != http.StatusConflict {
		t.Fatalf("没有本地密码应返回 409: %+v", r)
	}
	// /auth/session 告知能否修改密码
	s := e.do(http.MethodGet, "/auth/session", nil, c)
	if s.body["localPassword"] != false {
		t.Fatalf("localPassword 应为 false: %+v", s.body)
	}
	u2 := e.newUser()
	c2 := e.login(u2, u2.password).cookie(CookieName)
	if s := e.do(http.MethodGet, "/auth/session", nil, c2); s.body["localPassword"] != true {
		t.Fatalf("localPassword 应为 true: %+v", s.body)
	}
	// 会话过期后不可修改
	e.advance(30 * 24 * time.Hour)
	if r := e.do(http.MethodPost, "/auth/password", map[string]string{"currentPassword": u2.password, "newPassword": "brand-new-secret-1"}, c2); r.status != http.StatusUnauthorized {
		t.Fatalf("会话过期应返回 401: %+v", r)
	}
}
