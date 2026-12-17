package platform

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func fastHash(t *testing.T) func(*Deps) {
	return func(d *Deps) { d.HashPassword = func(p string) (string, error) { return "hash:" + p, nil } }
}

func TestUserCreateGetListUpdate(t *testing.T) {
	e := newTestEnv(t, fastHash(t))
	dept := e.seedDept(t, uniq("部门"), nil)
	dept2 := e.seedDept(t, uniq("部门"), nil)
	mgr := e.seedUser(t, uniq("mgr"))
	name := uniq("zhang")

	u := e.mustInvoke(t, e.admin, "platform.user.create", map[string]any{
		"username": name, "displayName": "张三", "email": name + "@example.com", "password": "correct-horse-1",
		"managerId": mgr.String(), "departments": []any{map[string]any{"id": dept.String(), "title": "经理"}},
	})
	id := uuid.MustParse(u["id"].(string))
	if u["status"] != "active" || u["managerId"] != mgr.String() {
		t.Fatalf("create: %v", u)
	}
	ds := u["departments"].([]any)
	if len(ds) != 1 || ds[0].(map[string]any)["isPrimary"] != true || ds[0].(map[string]any)["title"] != "经理" {
		t.Fatalf("部门: %v", ds)
	}
	if _, ok := u["password"]; ok {
		t.Fatal("输出不应包含密码")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.users WHERE id = $1 AND password_hash = 'hash:correct-horse-1'`, id); n != 1 {
		t.Fatal("密码应以哈希保存")
	}
	// 汇报关系闭包：自身 0，上级 1
	if n := e.count(t, `SELECT count(*) FROM platform.user_closure WHERE descendant_id = $1 AND ((ancestor_id = $1 AND depth = 0) OR (ancestor_id = $2 AND depth = 1))`, id, mgr); n != 2 {
		t.Fatalf("user_closure 行数 = %d", n)
	}

	got := e.mustInvoke(t, e.admin, "platform.user.get", map[string]any{"id": id.String()})
	if got["username"] != name || got["email"] != name+"@example.com" {
		t.Fatalf("get: %v", got)
	}
	_, err := e.invoke(t, e.admin, "platform.user.get", map[string]any{"id": uuid.NewString()})
	wantCode(t, err, contract.CodeNotFound)

	list := e.mustInvoke(t, e.admin, "platform.user.list", map[string]any{"query": name})
	if items := list["items"].([]any); len(items) != 1 {
		t.Fatalf("list: %v", list)
	}
	list = e.mustInvoke(t, e.admin, "platform.user.list", map[string]any{"departmentId": dept.String()})
	if items := list["items"].([]any); len(items) != 1 {
		t.Fatalf("按部门: %v", list)
	}

	// update：清空 email、修改部门（第二个为主部门）、清空上级
	up := e.mustInvoke(t, e.admin, "platform.user.update", map[string]any{
		"id": id.String(), "displayName": "张三丰", "email": nil, "managerId": nil,
		"departments": []any{map[string]any{"id": dept.String()}, map[string]any{"id": dept2.String(), "isPrimary": true}},
	})
	if up["displayName"] != "张三丰" || up["email"] != nil || up["managerId"] != nil {
		t.Fatalf("update: %v", up)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.user_department WHERE user_id = $1 AND dept_id = $2 AND is_primary`, id, dept2); n != 1 {
		t.Fatal("主部门未更新")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.user_closure WHERE descendant_id = $1 AND depth > 0`, id); n != 0 {
		t.Fatal("清空上级后闭包应只剩自身")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.user.update' AND args->>'id' = $1`, id.String()); n != 1 {
		t.Fatal("update 应写审计")
	}
}

func TestUserListPagination(t *testing.T) {
	e := newTestEnv(t)
	prefix := uniq("page") + "x"
	for i := 0; i < 5; i++ {
		e.seedUser(t, prefix+string(rune('a'+i)))
	}
	var seen []string
	cursor := ""
	for range 5 {
		args := map[string]any{"query": prefix, "limit": 2}
		if cursor != "" {
			args["cursor"] = cursor
		}
		res := e.mustInvoke(t, e.admin, "platform.user.list", args)
		for _, it := range res["items"].([]any) {
			seen = append(seen, it.(map[string]any)["username"].(string))
		}
		c, _ := res["nextCursor"].(string)
		if c == "" {
			break
		}
		cursor = c
	}
	if len(seen) != 5 || seen[0] != prefix+"a" || seen[4] != prefix+"e" {
		t.Fatalf("分页结果 = %v", seen)
	}
}

func TestUserCreateValidation(t *testing.T) {
	e := newTestEnv(t, fastHash(t))
	name := uniq("dup")
	e.mustInvoke(t, e.admin, "platform.user.create", map[string]any{"username": name, "displayName": "甲", "email": name + "@x.com"})
	cases := []struct {
		args  map[string]any
		code  contract.Code
		field string
	}{
		{map[string]any{"username": name, "displayName": "乙"}, contract.CodeValidationFailed, "username"},
		{map[string]any{"username": uniq("e"), "displayName": "乙", "email": strings.ToUpper(name) + "@X.COM"}, contract.CodeValidationFailed, "email"},
		{map[string]any{"username": "system", "displayName": "乙"}, contract.CodeValidationFailed, "username"},
		{map[string]any{"username": "Upper", "displayName": "乙"}, contract.CodeInvalidInput, ""},
		{map[string]any{"username": uniq("p"), "displayName": "乙", "password": "short"}, contract.CodeInvalidInput, ""},
		{map[string]any{"username": "samepass1234", "displayName": "乙", "password": "samepass1234"}, contract.CodeValidationFailed, "password"},
		{map[string]any{"username": uniq("m"), "displayName": "乙", "managerId": uuid.NewString()}, contract.CodeValidationFailed, "managerId"},
		{map[string]any{"username": uniq("d"), "displayName": "乙", "departments": []any{map[string]any{"id": uuid.NewString()}}}, contract.CodeValidationFailed, "departments"},
	}
	for i, c := range cases {
		_, err := e.invoke(t, e.admin, "platform.user.create", c.args)
		ce := asErr(t, err)
		if ce.Code != c.code {
			t.Errorf("case %d: code = %s（%s）, want %s", i, ce.Code, ce.Message, c.code)
			continue
		}
		if c.field != "" && (len(ce.FieldErrors) == 0 || ce.FieldErrors[0].Field != c.field) {
			t.Errorf("case %d: fieldErrors = %+v, want %s", i, ce.FieldErrors, c.field)
		}
	}
	// 两个主部门
	d1, d2 := e.seedDept(t, uniq("d"), nil), e.seedDept(t, uniq("d"), nil)
	_, err := e.invoke(t, e.admin, "platform.user.create", map[string]any{"username": uniq("pp"), "displayName": "乙",
		"departments": []any{map[string]any{"id": d1.String(), "isPrimary": true}, map[string]any{"id": d2.String(), "isPrimary": true}}})
	wantCode(t, err, contract.CodeValidationFailed)
}

func TestUserManagerCycleRejected(t *testing.T) {
	e := newTestEnv(t, fastHash(t))
	a := e.mustInvoke(t, e.admin, "platform.user.create", map[string]any{"username": uniq("ca"), "displayName": "A"})
	b := e.mustInvoke(t, e.admin, "platform.user.create", map[string]any{"username": uniq("cb"), "displayName": "B", "managerId": a["id"]})
	c := e.mustInvoke(t, e.admin, "platform.user.create", map[string]any{"username": uniq("cc"), "displayName": "C", "managerId": b["id"]})
	// A 的下级（间接）C：depth 2
	if n := e.count(t, `SELECT count(*) FROM platform.user_closure WHERE ancestor_id = $1 AND descendant_id = $2 AND depth = 2`, a["id"], c["id"]); n != 1 {
		t.Fatal("间接下级闭包缺失")
	}
	_, err := e.invoke(t, e.admin, "platform.user.update", map[string]any{"id": a["id"], "managerId": c["id"]})
	wantCode(t, err, contract.CodeValidationFailed)
	_, err = e.invoke(t, e.admin, "platform.user.update", map[string]any{"id": a["id"], "managerId": a["id"]})
	wantCode(t, err, contract.CodeValidationFailed)
	// 把 B（带下级 C）移到新上级 D 下：C 的祖先变为 B、D
	d := e.mustInvoke(t, e.admin, "platform.user.create", map[string]any{"username": uniq("cd"), "displayName": "D"})
	e.mustInvoke(t, e.admin, "platform.user.update", map[string]any{"id": b["id"], "managerId": d["id"]})
	if n := e.count(t, `SELECT count(*) FROM platform.user_closure WHERE ancestor_id = $1 AND descendant_id = $2`, a["id"], c["id"]); n != 0 {
		t.Fatal("旧上级的闭包行应删除")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.user_closure WHERE ancestor_id = $1 AND descendant_id = $2 AND depth = 2`, d["id"], c["id"]); n != 1 {
		t.Fatal("新上级的闭包行缺失")
	}
}

func TestUserDisableEnableResetRevoke(t *testing.T) {
	e := newTestEnv(t, fastHash(t))
	u := e.mustInvoke(t, e.admin, "platform.user.create", map[string]any{"username": uniq("dis"), "displayName": "甲", "password": "pass-word-123"})
	id := uuid.MustParse(u["id"].(string))
	e.exec(t, `INSERT INTO platform.web_session (id_hash, user_id, auth_time, auth_methods, created_at, last_seen, expires_at)
VALUES ($1, $2, now(), '{pwd}', now(), now(), now() + interval '1 hour')`, uniq("sess"), id)
	e.exec(t, `INSERT INTO platform.oauth_grant (id, kind, user_id, client_id, resource, scopes, family_id, expires_at)
VALUES ($1, 'refresh', $2, 'c1', 'r', '{}', $3, now() + interval '1 day')`, uniq("g"), id, uuid.New())

	res := e.mustInvoke(t, e.admin, "platform.user.disable", map[string]any{"id": id.String()})
	if res["status"] != "disabled" {
		t.Fatalf("disable: %v", res)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.web_session WHERE user_id = $1`, id); n != 0 {
		t.Fatal("停用应删除会话")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.oauth_grant WHERE user_id = $1 AND revoked_at IS NULL`, id); n != 0 {
		t.Fatal("停用应吊销刷新令牌")
	}
	if res := e.mustInvoke(t, e.admin, "platform.user.enable", map[string]any{"id": id.String()}); res["status"] != "active" {
		t.Fatalf("enable: %v", res)
	}

	e.mustInvoke(t, e.admin, "platform.user.reset_password", map[string]any{"id": id.String(), "password": "new-pass-word-9"})
	if n := e.count(t, `SELECT count(*) FROM platform.users WHERE id = $1 AND password_hash = 'hash:new-pass-word-9'`, id); n != 1 {
		t.Fatal("密码未重置")
	}
	var args string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT args::text FROM platform.audit WHERE capability_id = 'platform.user.reset_password' AND args->>'id' = $1`, id.String()).Scan(&args)
	})
	if strings.Contains(args, "new-pass-word-9") {
		t.Fatalf("审计中出现明文密码: %s", args)
	}

	e.exec(t, `INSERT INTO platform.web_session (id_hash, user_id, auth_time, auth_methods, created_at, last_seen, expires_at)
VALUES ($1, $2, now(), '{pwd}', now(), now(), now() + interval '1 hour')`, uniq("sess"), id)
	res = e.mustInvoke(t, e.admin, "platform.user.revoke_sessions", map[string]any{"id": id.String()})
	if res["revokedSessions"] != float64(1) {
		t.Fatalf("revoke_sessions: %v", res)
	}

	// system 用户不能修改或停用；服务账号不能重置密码
	for _, cap := range []string{"platform.user.disable", "platform.user.update"} {
		_, err := e.invoke(t, e.admin, cap, map[string]any{"id": contract.SystemUserID.String(), "displayName": "x"})
		if cap == "platform.user.disable" {
			_, err = e.invoke(t, e.admin, cap, map[string]any{"id": contract.SystemUserID.String()})
		}
		wantCode(t, err, contract.CodeInvalidInput)
	}
	svc := e.seedUser(t, uniq("svc"))
	e.exec(t, `UPDATE platform.users SET is_service = true WHERE id = $1`, svc)
	_, err := e.invoke(t, e.admin, "platform.user.reset_password", map[string]any{"id": svc.String(), "password": "whatever-123"})
	wantCode(t, err, contract.CodeInvalidInput)
	_, err = e.invoke(t, e.admin, "platform.user.disable", map[string]any{"id": uuid.NewString()})
	wantCode(t, err, contract.CodeNotFound)
	// 不能停用自己的账号（会立即失去访问且只能由其他管理员恢复）；system 用户也不能退出会话
	_, err = e.invoke(t, e.admin, "platform.user.disable", map[string]any{"id": e.admin.UserID.String()})
	wantCode(t, err, contract.CodeInvalidInput)
	_, err = e.invoke(t, e.admin, "platform.user.revoke_sessions", map[string]any{"id": contract.SystemUserID.String()})
	wantCode(t, err, contract.CodeInvalidInput)
}

func TestUserMe(t *testing.T) {
	e := newTestEnv(t)
	me := e.mustInvoke(t, e.admin, "platform.user.me", nil)
	if me["id"] != e.admin.UserID.String() {
		t.Fatalf("me: %v", me)
	}
	roles := me["platformRoles"].([]any)
	if len(roles) != 1 || roles[0] != RolePlatformAdmin {
		t.Fatalf("platformRoles: %v", roles)
	}
	_, err := e.invoke(t, principal(uuid.New()), "platform.user.me", nil)
	wantCode(t, err, contract.CodeNotFound)
}

// 停用用户与强制下线通过注入的 AuthRevoker（auth / oauth）删除会话、吊销令牌；未注入时返回 unavailable。
func TestUserRevocationUsesInjectedRevoker(t *testing.T) {
	rv := &testRevoker{}
	e := newTestEnv(t, func(d *Deps) { d.Revoker = rv })
	u := e.seedUser(t, uniq("rv"))
	e.mustInvoke(t, e.admin, "platform.user.revoke_sessions", map[string]any{"id": u})
	if !rv.has("sessions:"+u.String()) || !rv.has("grants:"+u.String()) {
		t.Fatalf("revoke_sessions 应调用 RevokeUserSessions 与 RevokeUserGrants: %v", rv.calls)
	}
	v := e.seedUser(t, uniq("rv"))
	e.mustInvoke(t, e.admin, "platform.user.disable", map[string]any{"id": v})
	if !rv.has("sessions:"+v.String()) || !rv.has("grants:"+v.String()) {
		t.Fatalf("disable 应吊销会话与令牌: %v", rv.calls)
	}

	none := newTestEnv(t, func(d *Deps) { d.Revoker = nil })
	_, err := none.invoke(t, none.admin, "platform.user.disable", map[string]any{"id": e.seedUser(t, uniq("rv"))})
	wantCode(t, err, contract.CodeUnavailable)
}
