package platform

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/contract/contracttest"
	"github.com/zeokeel/zeokeel/internal/store"
)

// platform.group.get：应用负责人 / 业务管理员只得到组名与人数，成员隐藏（ADR-229）；
// 平台管理员与范围内的分级管理员得到成员明细。
func TestGroupGetHidesMembersForAppManagers(t *testing.T) {
	f := newOrgFixture(t)
	e := f.e
	app := e.newAppWithSysTables(t)
	owner := e.seedUser(t, uniq("gowner"))
	biz := e.seedUser(t, uniq("gbiz"))
	dev := e.seedUser(t, uniq("gdev"))
	e.bindAppRole(t, app, store.RoleAdminID, "user", owner, false)
	e.bindAppRole(t, app, store.RoleBizAdminID, "user", biz, false)
	e.bindAppRole(t, app, store.RoleDeveloperID, "user", dev, false)
	gid := e.mustInvoke(t, e.admin, "platform.group.create", map[string]any{"name": uniq("成员隐藏组"), "ownerDeptId": f.a1s})["id"].(string)
	e.mustInvoke(t, e.admin, "platform.group.add_member", map[string]any{"id": gid, "userIds": []string{f.uA1.String()}})

	for _, u := range []struct {
		name string
		p    *contract.Principal
	}{{"负责人", principal(owner)}, {"业务管理员", principal(biz)}} {
		g := e.mustInvoke(t, u.p, "platform.group.get", map[string]any{"id": gid})
		if g["membersHidden"] != true || len(g["members"].([]any)) != 0 || g["memberCount"] != float64(1) || g["name"] == "" {
			t.Fatalf("%s 应只看到组名与人数: %v", u.name, g)
		}
		if _, ok := g["ownerDeptId"]; ok {
			t.Fatalf("%s 不应看到归属部门: %v", u.name, g)
		}
		list := e.mustInvoke(t, u.p, "platform.group.list", map[string]any{})
		if len(list["items"].([]any)) == 0 {
			t.Fatalf("%s 应能列出用户组", u.name)
		}
	}
	// 开发者不能读取用户组（能力级已拒绝；handler 兜底）
	_, err := e.invoke(t, principal(dev), "platform.group.get", map[string]any{"id": gid})
	wantCode(t, err, contract.CodeForbidden)
	// 平台管理员、范围内分级管理员：成员明细
	for _, p := range []*contract.Principal{e.admin, f.pOrgA} {
		g := e.mustInvoke(t, p, "platform.group.get", map[string]any{"id": gid})
		if g["membersHidden"] == true || len(g["members"].([]any)) != 1 {
			t.Fatalf("应看到成员明细: %v", g)
		}
	}
}

// fakeRoleAdmin 是测试用的 AppRoleAdmin：有效角色取 sqlAppRoles（直接绑定为来源 user，其余为 group），
// AssignOwner 直接写 rol_admin 绑定，OwnerCount 统计直接绑定的负责人。
type fakeRoleAdmin struct {
	roles    sqlAppRoles
	db       store.Beginner
	assigned []string // app/userId/actor/reason
}

var builtinRoleMeta = map[string][3]string{
	store.RoleAdminID:     {"admin", "应用负责人", "owner"},
	store.RoleDeveloperID: {"developer", "应用开发者", "developer"},
	store.RoleBizAdminID:  {"biz_admin", "业务管理员", "biz_admin"},
}

func (f *fakeRoleAdmin) Explain(ctx context.Context, app string, user uuid.UUID) (AppRoleExplanation, error) {
	ids, err := f.roles.AppRoleIDs(ctx, app, user)
	if err != nil {
		return AppRoleExplanation{}, err
	}
	out := AppRoleExplanation{Roles: []ExplainedAppRole{}}
	for _, id := range ids {
		m, ok := builtinRoleMeta[id]
		if !ok {
			m = [3]string{strings.TrimPrefix(id, "rol_"), strings.TrimPrefix(id, "rol_"), "business"}
		}
		out.Roles = append(out.Roles, ExplainedAppRole{ID: id, Name: m[0], Title: m[1], Level: m[2],
			Sources: []AppRoleSource{{Type: "user", ID: user.String()}}})
	}
	return out, nil
}

func (f *fakeRoleAdmin) AssignOwner(ctx context.Context, app string, user, actor uuid.UUID, reason, _ string) (bool, error) {
	names, _ := store.AppNamesFor(app)
	created := false
	err := store.InTx(ctx, f.db, store.TxOptions{Role: names.RWRole, Session: store.SystemSession("t")}, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO `+pgx.Identifier{names.SysSchema}.Sanitize()+`.role_binding
(role_id, subject_type, subject_id, include_sub_departments, created_by, created_at) VALUES ('rol_admin', 'user', $1, false, $2, now())
ON CONFLICT DO NOTHING`, user, actor)
		created = err == nil && tag.RowsAffected() == 1
		return err
	})
	f.assigned = append(f.assigned, app+"/"+user.String()+"/"+actor.String()+"/"+reason)
	return created, err
}

func (f *fakeRoleAdmin) OwnerCount(ctx context.Context, app string) (int, error) {
	names, _ := store.AppNamesFor(app)
	var n int
	err := store.InTx(ctx, f.db, store.TxOptions{Role: names.RWRole, ReadOnly: true, Session: store.SystemSession("t")}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{names.SysSchema}.Sanitize()+`.role_binding WHERE role_id = 'rol_admin'`).Scan(&n)
	})
	return n, err
}

func newPermEnv(t *testing.T) (*testEnv, *fakeRoleAdmin) {
	t.Helper()
	ra := &fakeRoleAdmin{}
	e := newTestEnv(t, func(d *Deps) {
		ra.roles = sqlAppRoles{d.DB}
		ra.db = d.DB
		d.RoleAdmin = ra
	})
	return e, ra
}

// myAccess：owner / develop / manage；测试版访问来自负责人或开发者；ownerCount 仅平台管理员 / 审计员（ADR-232、ADR-235）。
func TestAppMyAccessBuiltinRoles(t *testing.T) {
	e, _ := newPermEnv(t)
	app := e.newAppWithSysTables(t)
	e.exec(t, `UPDATE platform.app SET test_env_status = 'ready', launched_at = now() WHERE key = $1`, app)
	owner, dev, biz := e.seedUser(t, uniq("mo")), e.seedUser(t, uniq("md")), e.seedUser(t, uniq("mb"))
	e.bindAppRole(t, app, store.RoleAdminID, "user", owner, false)
	e.bindAppRole(t, app, store.RoleDeveloperID, "user", dev, false)
	e.bindAppRole(t, app, store.RoleBizAdminID, "user", biz, false)
	cases := []struct {
		u    uuid.UUID
		want map[string]bool
	}{
		{owner, map[string]bool{"prod": true, "test": true, "admin": true, "owner": true, "develop": true, "manage": true}},
		{dev, map[string]bool{"prod": true, "test": true, "admin": false, "owner": false, "develop": true, "manage": false}},
		{biz, map[string]bool{"prod": true, "test": false, "admin": false, "owner": false, "develop": false, "manage": true}},
	}
	for _, c := range cases {
		got := e.mustInvoke(t, principal(c.u), "platform.app.get", map[string]any{"key": app})
		acc := got["myAccess"].(map[string]any)
		for k, v := range c.want {
			if acc[k] != v {
				t.Errorf("%s myAccess.%s = %v, want %v（%v）", c.u, k, acc[k], v, acc)
			}
		}
		if _, ok := got["ownerCount"]; ok {
			t.Errorf("非平台管理员不应看到 ownerCount: %v", got)
		}
	}
	got := e.mustInvoke(t, e.admin, "platform.app.get", map[string]any{"key": app})
	if got["ownerCount"] != float64(1) {
		t.Fatalf("平台管理员应看到负责人数 1: %v", got)
	}
	list := e.mustInvoke(t, e.admin, "platform.app.list", map[string]any{})
	for _, it := range list["items"].([]any) {
		if m := it.(map[string]any); m["key"] == app && m["ownerCount"] != float64(1) {
			t.Fatalf("列表 ownerCount: %v", m)
		}
	}
}

// 个人令牌的 app:<key>:admin：负责人、开发者、业务管理员都可以申请；业务角色不可以（第 8.11 节）。
func TestPersonalTokenAppAdminScopeBuiltinRoles(t *testing.T) {
	e := newTestEnv(t)
	e.isolateSettings(t, settingAPITokenMaxDays, settingAPITokenEnabled)
	app := e.newAppWithSysTables(t)
	for _, c := range []struct {
		role string
		ok   bool
	}{{store.RoleAdminID, true}, {store.RoleDeveloperID, true}, {store.RoleBizAdminID, true}, {"rol_sales", false}} {
		u := e.seedUser(t, uniq("tkb"))
		e.bindAppRole(t, app, c.role, "user", u, false)
		_, err := e.invoke(t, principal(u), "platform.token.create", map[string]any{"name": "脚本", "scopes": []string{"app:" + app + ":admin"}, "expiresInDays": 1})
		if c.ok && err != nil {
			t.Errorf("%s 应能申请 admin scope: %v", c.role, err)
		}
		if !c.ok {
			wantCode(t, err, contract.CodeValidationFailed)
		}
	}
}

// 审计员对计费只读全部范围（ADR-237）。
func TestBillingAuditorReadsAll(t *testing.T) {
	e := newTestEnv(t)
	aud := e.seedUser(t, uniq("baud"))
	e.exec(t, `INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('auditor', 'user', $1)`, aud)
	other := e.seedUser(t, uniq("bother"))
	dept := e.seedBillingDept(t, uniq("bdept"))
	acc := e.mustInvoke(t, e.admin, "platform.billing.account.set_budget", map[string]any{"ownerType": "user", "ownerId": other.String(), "period": "2026-12", "budget": 10})
	e.mustInvoke(t, e.admin, "platform.billing.account.set_budget", map[string]any{"ownerType": "department", "ownerId": dept.String(), "period": "2026-12", "budget": 10})
	pa := principal(aud)
	list := e.mustInvoke(t, pa, "platform.billing.account.list", map[string]any{"period": "2026-12"})
	var sawUser, sawDept bool
	for _, it := range list["items"].([]any) {
		m := it.(map[string]any)
		sawUser = sawUser || m["ownerId"] == other.String()
		sawDept = sawDept || m["ownerId"] == dept.String()
	}
	if !sawUser || !sawDept {
		t.Fatalf("审计员应看到全部账户: %v", list)
	}
	if got := e.mustInvoke(t, pa, "platform.billing.account.get", map[string]any{"accountId": acc["id"]}); got["id"] != acc["id"] {
		t.Fatalf("审计员读取他人账户: %v", got)
	}
	e.mustInvoke(t, pa, "platform.billing.usage.query", map[string]any{"userId": other.String(), "from": "2026-12-01T00:00:00Z", "to": "2026-12-31T00:00:00Z"})
	e.mustInvoke(t, pa, "platform.billing.usage.query", map[string]any{"departmentId": dept.String(), "from": "2026-12-01T00:00:00Z", "to": "2026-12-31T00:00:00Z"})
	e.mustInvoke(t, pa, "platform.billing.usage.summary", map[string]any{"groupBy": "user", "userId": other.String(), "from": "2026-12-01T00:00:00Z", "to": "2026-12-31T00:00:00Z"})
}

// platform.me.permissions（ADR-232）：平台权限集、计费与 MCP 视图、应用访问与角色摘要。
func TestMePermissions(t *testing.T) {
	f := newOrgFixture(t)
	e := f.e
	ra := &fakeRoleAdmin{roles: sqlAppRoles{e.env.Runtime}, db: e.env.Runtime}
	e.svc.d.RoleAdmin = ra
	app := e.newAppWithSysTables(t)
	e.exec(t, `UPDATE platform.app SET name = '固定资产', launched_at = now() WHERE key = $1`, app)
	biz := e.seedUser(t, uniq("pbiz"))
	e.bindAppRole(t, app, store.RoleBizAdminID, "user", biz, false)
	e.bindAppRole(t, app, "rol_keeper", "user", biz, false)

	// 普通员工（业务管理员）：只有个人设置入口；应用 manage / allData
	p := e.mustInvoke(t, principal(biz), "platform.me.permissions", map[string]any{})
	if p["billing"] != "self" || p["mcpAccess"] != "none" || len(p["platformRoles"].([]any)) != 0 || len(p["orgScope"].([]any)) != 0 {
		t.Fatalf("员工权限集: %v", p)
	}
	ab := abilitySet(p)
	for _, want := range []string{"me.mcp", "me.browser", "me.skills", "me.usage", "me.connections", "me.tokens"} {
		if !ab[want] {
			t.Errorf("员工应有 %s: %v", want, p["abilities"])
		}
	}
	for _, no := range []string{"build", "app.create", "admin.users", "admin.billing", "admin.overview"} {
		if ab[no] {
			t.Errorf("员工不应有 %s", no)
		}
	}
	apps := p["apps"].([]any)
	if len(apps) != 1 {
		t.Fatalf("apps: %v", apps)
	}
	a := apps[0].(map[string]any)
	if a["key"] != app || a["name"] != "固定资产" || a["use"] != true || a["test"] != false || a["owner"] != false ||
		a["develop"] != false || a["manage"] != true || a["allData"] != true {
		t.Fatalf("应用访问: %v", a)
	}
	roles := a["roles"].([]any)
	if len(roles) != 2 {
		t.Fatalf("角色摘要: %v", roles)
	}
	r0 := roles[0].(map[string]any)
	if r0["id"] != store.RoleBizAdminID || r0["title"] != "业务管理员" || r0["level"] != "biz_admin" || r0["sources"] != nil {
		t.Fatalf("内置角色在前、不含来源: %v", roles)
	}

	// 分级管理员：组织管理入口、计费 dept、MCP ext、管理范围
	o := e.mustInvoke(t, f.pOrgA, "platform.me.permissions", map[string]any{})
	ab = abilitySet(o)
	if o["billing"] != "dept" || o["mcpAccess"] != "ext" || !ab["admin.users"] || !ab["admin.mcp"] || !ab["admin.audit"] || ab["admin.settings"] || ab["build"] {
		t.Fatalf("分级管理员权限集: %v", o)
	}
	sc := o["orgScope"].([]any)
	if len(sc) != 1 || sc[0].(map[string]any)["id"] != f.a || sc[0].(map[string]any)["name"] == "" {
		t.Fatalf("管理范围: %v", sc)
	}
	// 平台管理员：全部入口
	ad := e.mustInvoke(t, e.admin, "platform.me.permissions", map[string]any{})
	ab = abilitySet(ad)
	if ad["billing"] != "full" || ad["mcpAccess"] != "all" || !ab["build"] || !ab["admin.app.takeover"] || !ab["admin.runtime"] {
		t.Fatalf("平台管理员权限集: %v", ad)
	}
	// 审计员：计费只读、审计
	aud := e.seedUser(t, uniq("paud"))
	e.exec(t, `INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('auditor', 'user', $1)`, aud)
	au := e.mustInvoke(t, principal(aud), "platform.me.permissions", map[string]any{})
	ab = abilitySet(au)
	if au["billing"] != "readonly" || !ab["admin.billing"] || !ab["admin.audit"] || ab["admin.usage"] || ab["admin.users"] {
		t.Fatalf("审计员权限集: %v", au)
	}
}

func abilitySet(p map[string]any) map[string]bool {
	out := map[string]bool{}
	for _, a := range p["abilities"].([]any) {
		out[a.(string)] = true
	}
	return out
}

// platform.user.app_access（ADR-239）：平台管理员看任何人；分级管理员只看范围内可见的人。
func TestUserAppAccess(t *testing.T) {
	f := newOrgFixture(t)
	e := f.e
	e.svc.d.RoleAdmin = &fakeRoleAdmin{roles: sqlAppRoles{e.env.Runtime}, db: e.env.Runtime}
	app := e.newAppWithSysTables(t)
	other := e.newAppWithSysTables(t)
	e.bindAppRole(t, app, store.RoleDeveloperID, "user", f.uA1, false)
	_ = other
	out := e.mustInvoke(t, e.admin, "platform.user.app_access", map[string]any{"userId": f.uA1.String()})
	apps := out["apps"].([]any)
	if len(apps) != 1 {
		t.Fatalf("只列出有角色的应用: %v", out)
	}
	a := apps[0].(map[string]any)
	r := a["roles"].([]any)[0].(map[string]any)
	if a["key"] != app || r["id"] != store.RoleDeveloperID || len(r["sources"].([]any)) != 1 {
		t.Fatalf("角色与来源: %v", a)
	}
	// 范围内：允许；范围外：forbidden；不存在：not_found
	e.mustInvoke(t, f.pOrgA, "platform.user.app_access", map[string]any{"userId": f.uA1.String()})
	_, err := e.invoke(t, f.pOrgA, "platform.user.app_access", map[string]any{"userId": f.uB.String()})
	wantCode(t, err, contract.CodeForbidden)
	_, err = e.invoke(t, e.admin, "platform.user.app_access", map[string]any{"userId": uuid.NewString()})
	wantCode(t, err, contract.CodeNotFound)
	_, err = e.invoke(t, principal(f.uA1), "platform.user.app_access", map[string]any{"userId": f.uA1.String()})
	wantCode(t, err, contract.CodeForbidden)
}

// platform.app.assign_owner（ADR-235）：critical + human，reason 必填，DryRun 摘要含当前负责人数，平台审计一条。
func TestAppAssignOwner(t *testing.T) {
	e, ra := newPermEnv(t)
	app := e.newAppWithSysTables(t)
	e.exec(t, `UPDATE platform.app SET name = '固定资产' WHERE key = $1`, app)
	u := e.mustInvoke(t, e.admin, "platform.user.create", map[string]any{"username": uniq("own"), "displayName": "张三"})["id"].(string)
	spec, ok := e.svc.Spec("platform.app.assign_owner")
	if !ok {
		t.Fatal("缺少 platform.app.assign_owner")
	}
	if spec.Risk != contract.RiskCritical || spec.Confirm != contract.ConfirmHuman || !spec.Reauth || spec.DryRun == nil {
		t.Fatalf("风险与确认: %+v", spec)
	}
	args := map[string]any{"app": app, "userId": u, "reason": "原负责人离职"}
	summary, err := spec.DryRun(t.Context(), contracttest.NormalizedCall(e.admin, spec.ID, mustRaw(t, args)))
	if err != nil {
		t.Fatal(err)
	}
	want := "把 张三 设为「固定资产」的应用负责人：他将能修改应用结构、管理全部成员、查看和修改全部数据。该应用当前有 0 位负责人。"
	if !strings.HasPrefix(summary, want) {
		t.Fatalf("DryRun 摘要 = %q", summary)
	}
	out := e.mustInvoke(t, e.admin, "platform.app.assign_owner", args)
	if out["app"] != app || out["userId"] != u || out["created"] != true {
		t.Fatalf("结果: %v", out)
	}
	if len(ra.assigned) != 1 || !strings.HasSuffix(ra.assigned[0], "/"+e.admin.UserID.String()+"/原负责人离职") {
		t.Fatalf("应交给 AssignOwner（actor、reason）: %v", ra.assigned)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.app.assign_owner' AND args->>'app' = $1`, app); n != 1 {
		t.Fatalf("平台审计 %d 条", n)
	}
	// 幂等：已是负责人 created=false
	if out := e.mustInvoke(t, e.admin, "platform.app.assign_owner", args); out["created"] != false {
		t.Fatalf("重复接管: %v", out)
	}
	summary, _ = spec.DryRun(t.Context(), contracttest.NormalizedCall(e.admin, spec.ID, mustRaw(t, args)))
	if !strings.Contains(summary, "当前有 1 位负责人") {
		t.Fatalf("DryRun 负责人数: %q", summary)
	}
	// reason 必填、1–200 字；用户与应用必须存在；非平台管理员 forbidden（handler 兜底）
	for _, bad := range []map[string]any{
		{"app": app, "userId": u},
		{"app": app, "userId": u, "reason": "   "},
		{"app": app, "userId": u, "reason": strings.Repeat("长", 201)},
	} {
		_, err := e.invoke(t, e.admin, "platform.app.assign_owner", bad)
		if ce := contract.AsError(err); ce == nil || (ce.Code != contract.CodeValidationFailed && ce.Code != contract.CodeInvalidInput) {
			t.Errorf("reason 校验 %v: %v", bad, err)
		}
	}
	_, err = e.invoke(t, e.admin, "platform.app.assign_owner", map[string]any{"app": app, "userId": uuid.NewString(), "reason": "x"})
	wantCode(t, err, contract.CodeValidationFailed)
	_, err = e.invoke(t, e.admin, "platform.app.assign_owner", map[string]any{"app": "nosuchapp", "userId": u, "reason": "x"})
	wantCode(t, err, contract.CodeNotFound)
	_, err = e.invoke(t, principal(uuid.MustParse(u)), "platform.app.assign_owner", args)
	wantCode(t, err, contract.CodeForbidden)
}

func mustRaw(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
