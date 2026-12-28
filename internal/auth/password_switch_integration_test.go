package auth

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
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
	// 保留管理员登录（ADR-551）：密码错误照常 401；普通账号密码正确也拒绝；平台管理员（直接或经用户组）仍可登录
	if r := e.login(u, "wrong-password"); r.status != http.StatusUnauthorized {
		t.Fatalf("关闭后密码错误应 401: %+v", r)
	}
	if r := e.login(u, u.password); r.status != http.StatusForbidden || !strings.Contains(fmt.Sprint(r.body["message"]), "平台管理员") {
		t.Fatalf("普通账号应 403 并说明只有平台管理员可用: %+v", r)
	}
	admin := e.newUser()
	e.exec(`INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('platform_admin', 'user', $1)`, admin.id)
	if r := e.login(admin, admin.password); r.status != http.StatusOK {
		t.Fatalf("账号密码关闭后平台管理员仍应能登录: %+v", r)
	}
	if r := e.login(admin, "wrong-password"); r.status != http.StatusUnauthorized {
		t.Fatalf("平台管理员密码错误应 401: %+v", r)
	}
	groupAdmin := e.newUser()
	gid := uuid.Must(uuid.NewV7())
	e.exec(`INSERT INTO platform.groups (id, name) VALUES ($1, $2)`, gid, "admins-"+groupAdmin.username)
	e.exec(`INSERT INTO platform.group_member (group_id, user_id) VALUES ($1, $2)`, gid, groupAdmin.id)
	e.exec(`INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('platform_admin', 'group', $1)`, gid)
	if r := e.login(groupAdmin, groupAdmin.password); r.status != http.StatusOK {
		t.Fatalf("经用户组的平台管理员也应能登录: %+v", r)
	}
	e.exec(`UPDATE platform.setting SET value = 'true' WHERE key = 'auth.password_login'`)
	if r := e.login(u, u.password); r.status != http.StatusOK {
		t.Fatalf("重新开启后应能登录: %+v", r)
	}
}
