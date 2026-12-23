package platform

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 组织内多公司与分级管理员（ADR-095、096）的越权测试。
//
// 组织：G（根）⊃ A（公司）⊃ A1（公司）⊃ A1 销售部；G ⊃ B（公司）。
// 人员：orgA 属 A，是 A 的分级管理员；uA1 属 A1 销售部；uB 属 B；multi 兼属 A1 销售部与 B（部分越界）。
type orgFixture struct {
	e                    *testEnv
	g, a, a1, a1s, b     string
	orgA, uA1, uB, multi uuid.UUID
	pOrgA                *contract.Principal
}

func newOrgFixture(t *testing.T) *orgFixture {
	t.Helper()
	e := newTestEnv(t)
	f := &orgFixture{e: e}
	dept := func(name, parent string) string {
		in := map[string]any{"name": uniq(name)}
		if parent != "" {
			in["parentId"] = parent
		}
		return e.mustInvoke(t, e.admin, "platform.department.create", in)["id"].(string)
	}
	f.g = dept("集团", "")
	f.a = dept("A公司", f.g)
	f.a1 = dept("A1公司", f.a)
	f.a1s = dept("A1销售部", f.a1)
	f.b = dept("B公司", f.g)
	for _, id := range []string{f.a, f.a1, f.b} {
		e.mustInvoke(t, e.admin, "platform.company.set", map[string]any{"departmentId": id, "isCompany": true})
	}
	user := func(name string, depts ...string) uuid.UUID {
		var ds []map[string]any
		for _, d := range depts {
			ds = append(ds, map[string]any{"id": d})
		}
		id := e.mustInvoke(t, e.admin, "platform.user.create", map[string]any{"username": uniq(name), "displayName": name, "departments": ds})["id"].(string)
		return uuid.MustParse(id)
	}
	f.orgA = user("orga", f.a)
	f.uA1 = user("ua1", f.a1s)
	f.uB = user("ub", f.b)
	f.multi = user("multi", f.a1s, f.b)
	e.mustInvoke(t, e.admin, "platform.role.bind", map[string]any{"role": "org_admin", "subjectType": "user", "subjectId": f.orgA.String(), "scopeDepartmentId": f.a})
	f.pOrgA = principal(f.orgA)
	return f
}

func userIDs(t *testing.T, list map[string]any) []string {
	t.Helper()
	var out []string
	for _, it := range list["items"].([]any) {
		out = append(out, it.(map[string]any)["id"].(string))
	}
	return out
}

func TestOrgAdminUsers(t *testing.T) {
	f := newOrgFixture(t)
	e, p := f.e, f.pOrgA
	// 列表只含范围内人员（全部部门在范围内）
	ids := userIDs(t, e.mustInvoke(t, p, "platform.user.list", map[string]any{"limit": 200}))
	if !slices.Contains(ids, f.orgA.String()) || !slices.Contains(ids, f.uA1.String()) {
		t.Fatalf("应看到范围内人员：%v", ids)
	}
	if slices.Contains(ids, f.uB.String()) || slices.Contains(ids, f.multi.String()) || slices.Contains(ids, e.admin.UserID.String()) {
		t.Fatalf("不应看到范围外人员：%v", ids)
	}
	// 范围外人员：读取、修改、停用、重置密码、强制下线均 forbidden
	for _, c := range []struct {
		id   string
		args map[string]any
	}{
		{"platform.user.get", map[string]any{"id": f.uB.String()}},
		{"platform.user.get", map[string]any{"id": f.multi.String()}},
		{"platform.user.update", map[string]any{"id": f.uB.String(), "displayName": "x"}},
		{"platform.user.update", map[string]any{"id": f.multi.String(), "displayName": "x"}},
		{"platform.user.disable", map[string]any{"id": f.uB.String()}},
		{"platform.user.enable", map[string]any{"id": f.uB.String()}},
		{"platform.user.reset_password", map[string]any{"id": f.uB.String(), "password": "Reset-pass-2026"}},
		{"platform.user.revoke_sessions", map[string]any{"id": f.uB.String()}},
		{"platform.user.disable", map[string]any{"id": e.admin.UserID.String()}},            // 平台管理员
		{"platform.user.update", map[string]any{"id": f.orgA.String(), "displayName": "我"}}, // 自己（同级分级管理员）
		// 不能把人员移出范围
		{"platform.user.update", map[string]any{"id": f.uA1.String(), "departments": []map[string]any{{"id": f.b}}}},
		{"platform.user.update", map[string]any{"id": f.uA1.String(), "departments": []map[string]any{{"id": f.a1s}, {"id": f.b}}}},
		// 新建人员必须落在范围内的部门
		{"platform.user.create", map[string]any{"username": uniq("nb"), "displayName": "新人", "departments": []map[string]any{{"id": f.b}}}},
		{"platform.user.create", map[string]any{"username": uniq("nn"), "displayName": "无部门"}},
	} {
		_, err := e.invoke(t, p, c.id, c.args)
		if ce := asErr(t, err); ce.Code != contract.CodeForbidden {
			t.Errorf("%s %v：错误码 %s（%s），应为 forbidden", c.id, c.args, ce.Code, ce.Message)
		}
	}
	// 范围内允许
	e.mustInvoke(t, p, "platform.user.get", map[string]any{"id": f.uA1.String()})
	e.mustInvoke(t, p, "platform.user.update", map[string]any{"id": f.uA1.String(), "displayName": "改名", "departments": []map[string]any{{"id": f.a1s}, {"id": f.a}}})
	e.mustInvoke(t, p, "platform.user.create", map[string]any{"username": uniq("na"), "displayName": "新人", "departments": []map[string]any{{"id": f.a1}}})
	e.mustInvoke(t, p, "platform.user.reset_password", map[string]any{"id": f.uA1.String(), "password": "Reset-pass-2026"})
	e.mustInvoke(t, p, "platform.user.disable", map[string]any{"id": f.uA1.String()})
	e.mustInvoke(t, p, "platform.user.enable", map[string]any{"id": f.uA1.String()})

	// me：管理范围、主公司与所属公司
	me := e.mustInvoke(t, p, "platform.user.me", nil)
	scope := me["adminScope"].([]any)
	if len(scope) != 1 || scope[0].(map[string]any)["id"] != f.a || me["company"] != f.a {
		t.Fatalf("me：%v", me)
	}
	if adm := e.mustInvoke(t, e.admin, "platform.user.me", nil); adm["adminScope"] != nil {
		t.Fatalf("平台管理员不应输出 adminScope：%v", adm["adminScope"])
	}
	multi := e.mustInvoke(t, principal(f.multi), "platform.user.me", nil)
	cs := multi["companies"].([]any)
	if len(cs) != 2 || multi["company"] != f.a1 {
		t.Fatalf("兼职人员的公司：%v %v", multi["company"], cs)
	}
}

func TestOrgAdminDepartments(t *testing.T) {
	f := newOrgFixture(t)
	e, p := f.e, f.pOrgA
	for _, c := range []struct {
		id   string
		args map[string]any
	}{
		{"platform.department.create", map[string]any{"name": "外部", "parentId": f.b}},
		{"platform.department.create", map[string]any{"name": "根"}},
		{"platform.department.update", map[string]any{"id": f.a, "name": "改范围根"}},
		{"platform.department.update", map[string]any{"id": f.b, "name": "改外部"}},
		{"platform.department.move", map[string]any{"id": f.a1, "parentId": f.b}},
		{"platform.department.move", map[string]any{"id": f.a1, "parentId": nil}},
		{"platform.department.move", map[string]any{"id": f.b, "parentId": f.a}},
		{"platform.department.archive", map[string]any{"id": f.a}},
	} {
		_, err := e.invoke(t, p, c.id, c.args)
		if ce := asErr(t, err); ce.Code != contract.CodeForbidden {
			t.Errorf("%s %v：错误码 %s（%s），应为 forbidden", c.id, c.args, ce.Code, ce.Message)
		}
	}
	nd := e.mustInvoke(t, p, "platform.department.create", map[string]any{"name": uniq("A新部门"), "parentId": f.a})["id"].(string)
	e.mustInvoke(t, p, "platform.department.update", map[string]any{"id": f.a1s, "name": uniq("A1销售一部")})
	e.mustInvoke(t, p, "platform.department.move", map[string]any{"id": nd, "parentId": f.a1})
	e.mustInvoke(t, p, "platform.department.archive", map[string]any{"id": nd})
	// 公司标记只限平台管理员
	if ok, _ := NewAuthorizer(e.svc).CanInvoke(context.Background(), p, "platform.company.set"); ok {
		t.Fatal("分级管理员不能设置公司")
	}
	// 公司列表：A1 的母公司是 A
	list := e.mustInvoke(t, p, "platform.company.list", nil)["items"].([]any)
	byID := map[string]map[string]any{}
	for _, it := range list {
		m := it.(map[string]any)
		byID[m["id"].(string)] = m
	}
	if byID[f.a1]["parentCompanyId"] != f.a || byID[f.a]["parentCompanyId"] != nil || byID[f.b] == nil {
		t.Fatalf("company.list：%v", list)
	}
	tree := e.mustInvoke(t, p, "platform.org.tree", map[string]any{"rootId": f.a})["departments"].([]any)
	if tree[0].(map[string]any)["isCompany"] != true {
		t.Fatalf("org.tree 应带 isCompany：%v", tree[0])
	}
}

func TestOrgAdminRolesAndDelegation(t *testing.T) {
	f := newOrgFixture(t)
	e, p := f.e, f.pOrgA
	bind := func(role, subject, scope string) map[string]any {
		in := map[string]any{"role": role, "subjectType": "user", "subjectId": subject}
		if scope != "" {
			in["scopeDepartmentId"] = scope
		}
		return in
	}
	for _, args := range []map[string]any{
		bind("platform_admin", f.uA1.String(), ""), // 不能授予平台管理员
		bind("auditor", f.uA1.String(), ""),
		bind("org_admin", f.uA1.String(), f.a), // 范围必须是严格下级
		bind("org_admin", f.uA1.String(), f.b), // 范围外
		bind("org_admin", f.uB.String(), f.a1), // 主体在范围外
		{"role": "org_admin", "subjectType": "group", "subjectId": uuid.NewString(), "scopeDepartmentId": f.a1},
	} {
		_, err := e.invoke(t, p, "platform.role.bind", args)
		if ce := asErr(t, err); ce.Code != contract.CodeForbidden {
			t.Errorf("bind %v：错误码 %s（%s），应为 forbidden", args, ce.Code, ce.Message)
		}
	}
	_, err := e.invoke(t, e.admin, "platform.role.bind", bind("org_admin", f.uA1.String(), ""))
	wantCode(t, err, contract.CodeValidationFailed) // org_admin 必须带范围
	_, err = e.invoke(t, e.admin, "platform.role.bind", bind("auditor", f.uA1.String(), f.a))
	wantCode(t, err, contract.CodeValidationFailed) // 其他角色不能带范围

	// 逐级授权：orgA 把 A1 的分级管理员授予 uA1
	e.mustInvoke(t, p, "platform.role.bind", bind("org_admin", f.uA1.String(), f.a1))
	pA1 := principal(f.uA1)
	// uA1 不能管理上级管理员与范围外部门
	_, err = e.invoke(t, pA1, "platform.user.update", map[string]any{"id": f.orgA.String(), "displayName": "x"})
	wantCode(t, err, contract.CodeForbidden)
	_, err = e.invoke(t, pA1, "platform.department.update", map[string]any{"id": f.a, "name": "x"})
	wantCode(t, err, contract.CodeForbidden)
	_, err = e.invoke(t, pA1, "platform.role.unbind", bind("org_admin", f.orgA.String(), f.a))
	wantCode(t, err, contract.CodeForbidden)
	// orgA 可以修改下级管理员
	e.mustInvoke(t, p, "platform.user.update", map[string]any{"id": f.uA1.String(), "displayName": "A1 管理员"})

	// role.list：分级管理员只看到范围内的分级管理员
	roles := e.mustInvoke(t, p, "platform.role.list", nil)["roles"].([]any)
	if len(roles) != 1 || roles[0].(map[string]any)["role"] != "org_admin" {
		t.Fatalf("role.list：%v", roles)
	}
	var subjects []string
	for _, m := range roles[0].(map[string]any)["members"].([]any) {
		mm := m.(map[string]any)
		subjects = append(subjects, mm["subjectId"].(string))
		if mm["scopeDepartmentId"] == nil || mm["scopeDepartmentName"] == "" {
			t.Fatalf("成员应带管理范围：%v", mm)
		}
	}
	if !slices.Contains(subjects, f.orgA.String()) || !slices.Contains(subjects, f.uA1.String()) || len(subjects) != 2 {
		t.Fatalf("role.list 成员：%v", subjects)
	}
	rolesA1 := e.mustInvoke(t, pA1, "platform.role.list", nil)["roles"].([]any)
	if ms := rolesA1[0].(map[string]any)["members"].([]any); len(ms) != 1 {
		t.Fatalf("A1 管理员只看到自己：%v", ms)
	}
	// 平台管理员看到全部角色
	if all := e.mustInvoke(t, e.admin, "platform.role.list", nil)["roles"].([]any); len(all) != 4 {
		t.Fatalf("平台管理员应看到 4 个平台角色：%v", all)
	}
	// 解除下级授权
	if r := e.mustInvoke(t, p, "platform.role.unbind", bind("org_admin", f.uA1.String(), f.a1)); r["removed"] != true {
		t.Fatalf("unbind：%v", r)
	}
	// 失去 org_admin 后不再能调用（Authorizer）
	if ok, _ := NewAuthorizer(e.svc).CanInvoke(context.Background(), pA1, "platform.user.list"); ok {
		t.Fatal("解除后不应再能调用 user.list")
	}
	if ok, _ := NewAuthorizer(e.svc).CanInvoke(context.Background(), p, "platform.idp.create"); ok {
		t.Fatal("分级管理员不能配置身份源")
	}
}

func TestOrgAdminGroupsAuditApps(t *testing.T) {
	f := newOrgFixture(t)
	e, p := f.e, f.pOrgA
	_, err := e.invoke(t, p, "platform.group.create", map[string]any{"name": uniq("无归属")})
	wantCode(t, err, contract.CodeForbidden)
	_, err = e.invoke(t, p, "platform.group.create", map[string]any{"name": uniq("外部组"), "ownerDeptId": f.b})
	wantCode(t, err, contract.CodeForbidden)
	g := e.mustInvoke(t, p, "platform.group.create", map[string]any{"name": uniq("A组"), "ownerDeptId": f.a1})
	gid := g["id"].(string)
	if g["ownerDeptId"] != f.a1 {
		t.Fatalf("group：%v", g)
	}
	_, err = e.invoke(t, p, "platform.group.add_member", map[string]any{"id": gid, "userIds": []string{f.uB.String()}})
	wantCode(t, err, contract.CodeForbidden)
	_, err = e.invoke(t, p, "platform.group.update", map[string]any{"id": gid, "ownerDeptId": f.b})
	wantCode(t, err, contract.CodeForbidden)
	e.mustInvoke(t, p, "platform.group.add_member", map[string]any{"id": gid, "userIds": []string{f.uA1.String()}})
	// 平台管理员的组（无归属）与 B 的组：不可见、不可改
	other := e.mustInvoke(t, e.admin, "platform.group.create", map[string]any{"name": uniq("B组"), "ownerDeptId": f.b})["id"].(string)
	plain := e.mustInvoke(t, e.admin, "platform.group.create", map[string]any{"name": uniq("全局组")})["id"].(string)
	for _, id := range []string{other, plain} {
		_, err = e.invoke(t, p, "platform.group.get", map[string]any{"id": id})
		wantCode(t, err, contract.CodeForbidden)
		_, err = e.invoke(t, p, "platform.group.delete", map[string]any{"id": id})
		wantCode(t, err, contract.CodeForbidden)
	}
	var listed []string
	for _, it := range e.mustInvoke(t, p, "platform.group.list", map[string]any{"limit": 200})["items"].([]any) {
		listed = append(listed, it.(map[string]any)["id"].(string))
	}
	if !slices.Contains(listed, gid) || slices.Contains(listed, other) || slices.Contains(listed, plain) {
		t.Fatalf("group.list：%v", listed)
	}
	// 绑定了平台角色的组：即使归属在范围内也不能管理（否则加人等于授予平台角色）
	e.exec(t, `INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('auditor', 'group', $1)`, gid)
	_, err = e.invoke(t, p, "platform.group.add_member", map[string]any{"id": gid, "userIds": []string{f.orgA.String()}})
	wantCode(t, err, contract.CodeForbidden)

	// 审计：只看到范围内人员的平台审计；不能查应用审计
	items := e.mustInvoke(t, p, "platform.audit.query", map[string]any{"limit": 200})["items"].([]any)
	if len(items) == 0 {
		t.Fatal("应看到本人的操作记录")
	}
	inScope := map[string]bool{f.orgA.String(): true, f.uA1.String(): true}
	for _, it := range items {
		if u, _ := it.(map[string]any)["userId"].(string); !inScope[u] {
			t.Fatalf("不应看到范围外人员的审计：%v", it)
		}
	}
	if all := e.mustInvoke(t, e.admin, "platform.audit.query", map[string]any{"userId": e.admin.UserID.String(), "limit": 5})["items"].([]any); len(all) == 0 {
		t.Fatal("平台管理员应看到全部审计")
	}
	_, err = e.invoke(t, p, "platform.audit.query", map[string]any{"app": "crm"})
	wantCode(t, err, contract.CodeForbidden)

	// 应用列表：分级管理员另看到归属其范围内公司的应用
	app := e.newAppWithSysTables(t)
	keys := func(pp *contract.Principal) []string {
		var out []string
		for _, it := range e.mustInvoke(t, pp, "platform.app.list", nil)["items"].([]any) {
			out = append(out, it.(map[string]any)["key"].(string))
		}
		return out
	}
	if slices.Contains(keys(p), app) {
		t.Fatal("归属公司前不应看到")
	}
	_, err = e.invoke(t, e.admin, "platform.app.set_company", map[string]any{"key": app, "companyId": f.g})
	wantCode(t, err, contract.CodeValidationFailed) // G 不是公司
	e.mustInvoke(t, e.admin, "platform.app.set_company", map[string]any{"key": app, "companyId": f.a1})
	if !slices.Contains(keys(p), app) {
		t.Fatal("应看到归属 A1 的应用")
	}
	if slices.Contains(keys(principal(f.uB)), app) {
		t.Fatal("B 的员工不应看到")
	}
}

// 新建应用归属创建者的主公司。
func TestAppCompanyDefault(t *testing.T) {
	f := newOrgFixture(t)
	e := f.e
	var got *uuid.UUID
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		a, err := e.svc.insertApp(ctx, tx, uniq("co"), "x", f.uA1)
		if err == nil {
			got = a.CompanyID
		}
		return err
	})
	if got == nil || got.String() != f.a1 {
		t.Fatalf("company_id = %v，应为 %s", got, f.a1)
	}
}

// seedCompanyExamples 准备公司能力示例引用的数据（契约测试）：华东销售部是公司。
func (e *testEnv) seedCompanyExamples(t *testing.T) {
	t.Helper()
	e.exec(t, `UPDATE platform.department SET is_company = true WHERE id = $1`, exDeptEast)
}

// 越权修复（ADR-523）：分级管理员加入用户组的人员必须可管理（不能把自己、平台管理员加入组，
// 否则经应用里绑定该组的角色给自己提权）；只能移除范围内的成员。
func TestOrgAdminGroupMembersManaged(t *testing.T) {
	f := newOrgFixture(t)
	e, p := f.e, f.pOrgA
	gid := e.mustInvoke(t, p, "platform.group.create", map[string]any{"name": uniq("A组"), "ownerDeptId": f.a1})["id"].(string)
	padmin := e.mustInvoke(t, e.admin, "platform.user.create", map[string]any{"username": uniq("pa"), "displayName": "pa",
		"departments": []map[string]any{{"id": f.a1s}}})["id"].(string)
	e.mustInvoke(t, e.admin, "platform.role.bind", map[string]any{"role": "platform_admin", "subjectType": "user", "subjectId": padmin})
	for _, u := range []string{f.orgA.String(), padmin} {
		_, err := e.invoke(t, p, "platform.group.add_member", map[string]any{"id": gid, "userIds": []string{u}})
		wantCode(t, err, contract.CodeForbidden)
	}
	e.mustInvoke(t, p, "platform.group.add_member", map[string]any{"id": gid, "userIds": []string{f.uA1.String()}})
	// 平台管理员把范围外的人加进组后，分级管理员不能移除他
	e.mustInvoke(t, e.admin, "platform.group.add_member", map[string]any{"id": gid, "userIds": []string{f.uB.String()}})
	_, err := e.invoke(t, p, "platform.group.remove_member", map[string]any{"id": gid, "userIds": []string{f.uB.String()}})
	wantCode(t, err, contract.CodeForbidden)
	e.mustInvoke(t, p, "platform.group.remove_member", map[string]any{"id": gid, "userIds": []string{f.uA1.String()}})
}
