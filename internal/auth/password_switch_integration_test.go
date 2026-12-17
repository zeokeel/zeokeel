package auth

import (
	"net/http"
	"testing"
)

// 账号密码登录开关（第 9.1.3 节，ADR-423）：关闭后 /auth/idps 带 password=false，账号密码登录被拒绝。
func TestPasswordLoginSwitch(t *testing.T) {
	e := newEnv(t)
	u := e.newUser()
	if r := e.do(http.MethodGet, "/auth/idps", nil); r.body["password"] != true {
		t.Fatalf("默认开启账号密码登录: %v", r.body)
	}
	e.exec(`INSERT INTO platform.setting (key, value, updated_at) VALUES ('auth.password_login', 'false', now())
ON CONFLICT (key) DO UPDATE SET value = excluded.value`)
	if r := e.do(http.MethodGet, "/auth/idps", nil); r.body["password"] != false {
		t.Fatalf("关闭后登录页应不显示账号密码: %v", r.body)
	}
	r := e.login(u, u.password)
	if r.status != http.StatusForbidden {
		t.Fatalf("关闭后账号密码登录应 403: %+v", r)
	}
	e.exec(`UPDATE platform.setting SET value = 'true' WHERE key = 'auth.password_login'`)
	if r := e.login(u, u.password); r.status != http.StatusOK {
		t.Fatalf("重新开启后应能登录: %+v", r)
	}
}
