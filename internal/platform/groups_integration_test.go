package platform

import (
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

func TestGroupLifecycle(t *testing.T) {
	e := newTestEnv(t)
	u1, u2 := e.seedUser(t, uniq("gm")), e.seedUser(t, uniq("gm"))
	name := uniq("项目组")
	g := e.mustInvoke(t, e.admin, "platform.group.create", map[string]any{"name": name, "description": "跨部门项目"})
	gid := g["id"].(string)
	if g["memberCount"] != float64(0) {
		t.Fatalf("create: %v", g)
	}
	res := e.mustInvoke(t, e.admin, "platform.group.add_member", map[string]any{"id": gid, "userIds": []string{u1.String(), u2.String(), u1.String()}})
	if res["added"] != float64(2) {
		t.Fatalf("add_member: %v", res)
	}
	// 重复添加不报错
	if res := e.mustInvoke(t, e.admin, "platform.group.add_member", map[string]any{"id": gid, "userIds": []string{u1.String()}}); res["added"] != float64(0) {
		t.Fatalf("重复添加: %v", res)
	}
	_, err := e.invoke(t, e.admin, "platform.group.add_member", map[string]any{"id": gid, "userIds": []string{uuid.NewString()}})
	wantCode(t, err, contract.CodeValidationFailed)

	got := e.mustInvoke(t, e.admin, "platform.group.get", map[string]any{"id": gid})
	if len(got["members"].([]any)) != 2 || got["description"] != "跨部门项目" {
		t.Fatalf("get: %v", got)
	}
	list := e.mustInvoke(t, e.admin, "platform.group.list", map[string]any{"query": name})
	items := list["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["memberCount"] != float64(2) {
		t.Fatalf("list: %v", list)
	}
	up := e.mustInvoke(t, e.admin, "platform.group.update", map[string]any{"id": gid, "description": nil})
	if up["description"] != nil || up["name"] != name {
		t.Fatalf("update: %v", up)
	}
	if res := e.mustInvoke(t, e.admin, "platform.group.remove_member", map[string]any{"id": gid, "userIds": []string{u1.String()}}); res["removed"] != float64(1) {
		t.Fatalf("remove: %v", res)
	}
	// 删除用户组：成员与平台角色绑定一并删除
	e.exec(t, `INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('auditor', 'group', $1)`, gid)
	e.mustInvoke(t, e.admin, "platform.group.delete", map[string]any{"id": gid})
	if n := e.count(t, `SELECT count(*) FROM platform.group_member WHERE group_id = $1`, gid); n != 0 {
		t.Fatal("成员应删除")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.role_binding WHERE subject_id = $1`, gid); n != 0 {
		t.Fatal("平台角色绑定应删除")
	}
	_, err = e.invoke(t, e.admin, "platform.group.get", map[string]any{"id": gid})
	wantCode(t, err, contract.CodeNotFound)
}

func TestPlatformRoles(t *testing.T) {
	e := newTestEnv(t)
	u := e.seedUser(t, uniq("ru"))
	g := e.seedGroup(t, uniq("rg"))
	e.mustInvoke(t, e.admin, "platform.role.bind", map[string]any{"role": "auditor", "subjectType": "user", "subjectId": u.String()})
	// 重复绑定幂等
	e.mustInvoke(t, e.admin, "platform.role.bind", map[string]any{"role": "auditor", "subjectType": "user", "subjectId": u.String(), "idempotency_key": uniq("k")})
	e.mustInvoke(t, e.admin, "platform.role.bind", map[string]any{"role": "auditor", "subjectType": "group", "subjectId": g.String()})
	_, err := e.invoke(t, e.admin, "platform.role.bind", map[string]any{"role": "auditor", "subjectType": "user", "subjectId": uuid.NewString()})
	wantCode(t, err, contract.CodeValidationFailed)
	_, err = e.invoke(t, e.admin, "platform.role.bind", map[string]any{"role": "root", "subjectType": "user", "subjectId": u.String()})
	wantCode(t, err, contract.CodeInvalidInput)

	list := e.mustInvoke(t, e.admin, "platform.role.list", nil)
	var auditors []any
	for _, r := range list["roles"].([]any) {
		if r.(map[string]any)["role"] == "auditor" {
			auditors = r.(map[string]any)["members"].([]any)
		}
	}
	found := 0
	for _, m := range auditors {
		mm := m.(map[string]any)
		if mm["subjectId"] == u.String() || mm["subjectId"] == g.String() {
			found++
			if mm["displayName"] == "" {
				t.Fatal("成员应带显示名")
			}
		}
	}
	if found != 2 {
		t.Fatalf("role.list: %v", auditors)
	}
	res := e.mustInvoke(t, e.admin, "platform.role.unbind", map[string]any{"role": "auditor", "subjectType": "user", "subjectId": u.String()})
	if res["removed"] != true {
		t.Fatalf("unbind: %v", res)
	}
	if sub, _ := e.svc.Subject(t.Context(), u); len(sub.PlatformRoles) != 0 {
		t.Fatal("解绑后不应有平台角色")
	}
}

// 组织成员变化影响全部应用：发送不带 app 的 roles_changed（第 4.3 节）。
func TestRolesChangedForMembership(t *testing.T) {
	e := newTestEnv(t)
	g := e.seedGroup(t, uniq("rc"))
	u := e.seedUser(t, uniq("rcu"))
	l := e.listen(t)
	e.mustInvoke(t, e.admin, "platform.group.add_member", map[string]any{"id": g, "userIds": []uuid.UUID{u}})
	evs := eventsOf(l.drain(t), store.EventRolesChanged)
	if len(evs) != 1 || evs[0].App != "" {
		t.Fatalf("应发送一条不带 app 的 roles_changed: %+v", evs)
	}
}

// 删除用户组时各应用中的 role_binding 残留行保留（第 8.3 节），由应用管理员解除。
func TestGroupDeleteKeepsAppRoleBindings(t *testing.T) {
	e := newTestEnv(t)
	app := e.newAppWithSysTables(t)
	g := e.seedGroup(t, uniq("del"))
	e.bindAppRole(t, app, "rol_sales", "group", g, false)
	e.mustInvoke(t, e.admin, "platform.group.delete", map[string]any{"id": g})
	if n := e.countApp(t, app, `SELECT count(*) FROM %s.role_binding WHERE subject_type = 'group' AND subject_id = $1`, g); n != 1 {
		t.Fatalf("应用角色绑定应保留，剩 %d", n)
	}
}
