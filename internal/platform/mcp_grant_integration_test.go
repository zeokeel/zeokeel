package platform

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// grantFixture 是 MCP 按人授权（8.11.1、20.4.1）测试用的组织与用户：
//
//	root
//	├─ sales ── east
//	└─ rd
//
// uSales 属 sales；uEast 属 east；uRD 属 rd；uMulti 兼属 sales 与 rd。
type grantFixture struct {
	e                          *testEnv
	root, sales, east, rd      uuid.UUID
	uSales, uEast, uRD, uMulti uuid.UUID
	appA, appB                 string
}

func newGrantFixture(t *testing.T) *grantFixture {
	t.Helper()
	e := newTestEnv(t)
	f := &grantFixture{e: e}
	f.root = e.seedDept(t, uniq("根部门"), nil)
	f.sales = e.seedDept(t, uniq("销售部"), &f.root)
	f.east = e.seedDept(t, uniq("华东销售"), &f.sales)
	f.rd = e.seedDept(t, uniq("研发部"), &f.root)
	f.uSales = e.seedUser(t, uniq("sales"))
	f.uEast = e.seedUser(t, uniq("east"))
	f.uRD = e.seedUser(t, uniq("rd"))
	f.uMulti = e.seedUser(t, uniq("multi"))
	e.exec(t, `INSERT INTO platform.user_department (user_id, dept_id, is_primary) VALUES
 ($1, $2, true), ($3, $4, true), ($5, $6, true), ($7, $2, true), ($7, $6, false)`,
		f.uSales, f.sales, f.uEast, f.east, f.uRD, f.rd, f.uMulti)
	f.appA = e.newAppWithSysTables(t)
	f.appB = e.newAppWithSysTables(t)
	return f
}

func (f *grantFixture) addGroup(t *testing.T, name string, owner *uuid.UUID, members ...uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	f.e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO platform.groups (id, name, owner_dept_id) VALUES ($1, $2, $3)`, id, name, owner); err != nil {
			return err
		}
		for _, m := range members {
			if _, err := tx.Exec(ctx, `INSERT INTO platform.group_member (group_id, user_id) VALUES ($1, $2)`, id, m); err != nil {
				return err
			}
		}
		return nil
	})
	return id
}

func grantItems(t *testing.T, res map[string]any) []map[string]any {
	t.Helper()
	raw, ok := res["items"].([]any)
	if !ok {
		t.Fatalf("缺少 items：%v", res)
	}
	out := make([]map[string]any, 0, len(raw))
	for _, it := range raw {
		out = append(out, it.(map[string]any))
	}
	return out
}

func findGrant(items []map[string]any, id string) map[string]any {
	for _, it := range items {
		if it["id"] == id {
			return it
		}
	}
	return nil
}

// 测试 TDD 分步：
// 1) 能力 CRUD、校验、审计、示例契约（本文件）
// 2) 生效 stage 合并与 tool_filter 取最严（TestMCPGrantEffectiveStage）
// 3) org_admin 范围与越权（本文件 TestMCPGrantOrgAdminScope）
func TestMCPGrantCRUD(t *testing.T) {
	f := newGrantFixture(t)
	e := f.e
	ctx := context.Background()

	// 1) set 创建：user + app + toolFilter
	out := e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": f.uSales.String(), "app": f.appA, "maxStage": "readonly",
		"toolFilter": map[string]any{"allow": []string{"crm.opportunity.query"}, "deny": []string{"crm.opportunity.delete"}},
	})
	id, _ := out["id"].(string)
	if id == "" {
		t.Fatalf("缺少 id：%v", out)
	}
	if out["subjectType"] != "user" || out["subjectId"] != f.uSales.String() || out["subjectName"] == "" || out["app"] != f.appA ||
		out["maxStage"] != "readonly" || out["includeSubDepartments"] != false || out["createdBy"] != e.admin.UserID.String() || out["createdAt"] == nil {
		t.Fatalf("set 输出不对：%v", out)
	}
	tf, ok := out["toolFilter"].(map[string]any)
	if !ok {
		t.Fatalf("toolFilter：%v", out["toolFilter"])
	}
	if allow, _ := tf["allow"].([]any); len(allow) != 1 || allow[0] != "crm.opportunity.query" {
		t.Fatalf("toolFilter.allow：%v", tf)
	}
	if deny, _ := tf["deny"].([]any); len(deny) != 1 || deny[0] != "crm.opportunity.delete" {
		t.Fatalf("toolFilter.deny：%v", tf)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.mcp_grant WHERE id = $1`, id); n != 1 {
		t.Fatalf("grant 行数 = %d", n)
	}
	// 审计：写能力在 platform.audit 记一条（含结果摘要）
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.mcp.grant.set' AND result_summary->>'id' = $1`, id); n != 1 {
		t.Fatalf("set 审计行数 = %d", n)
	}

	// 2) get
	got := e.mustInvoke(t, e.admin, "platform.mcp.grant.get", map[string]any{"id": id})
	if got["id"] != id || got["app"] != f.appA || got["maxStage"] != "readonly" || got["subjectName"] != out["subjectName"] {
		t.Fatalf("get：%v", got)
	}

	// 3) list 过滤（subjectType + subjectId + app 精确匹配）
	list := e.mustInvoke(t, e.admin, "platform.mcp.grant.list", map[string]any{
		"subjectType": "user", "subjectId": f.uSales.String(), "app": f.appA,
	})
	items := grantItems(t, list)
	found := findGrant(items, id)
	if found == nil || len(items) != 1 {
		t.Fatalf("list 过滤：%v", items)
	}
	// 不按 app 的列表应包含该 grant；按其他 app 过滤则不包含
	if findGrant(grantItems(t, e.mustInvoke(t, e.admin, "platform.mcp.grant.list", map[string]any{"subjectId": f.uSales.String()})), id) == nil {
		t.Fatal("list 未按 subjectId 返回 grant")
	}
	if findGrant(grantItems(t, e.mustInvoke(t, e.admin, "platform.mcp.grant.list", map[string]any{"app": f.appB})), id) != nil {
		t.Fatal("list 按 app 精确过滤不应返回其他应用的 grant")
	}

	// 4) 同一主体+应用再次 set 是显式 upsert 替换：允许放宽、清空/替换 toolFilter、保留 id/createdBy/createdAt
	before := e.mustInvoke(t, e.admin, "platform.mcp.grant.get", map[string]any{"id": id})
	out2 := e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": f.uSales.String(), "app": f.appA, "maxStage": "write",
	})
	if out2["id"] != id || out2["maxStage"] != "write" || out2["toolFilter"] != nil {
		t.Fatalf("显式替换（放宽并清空 toolFilter）：%v", out2)
	}
	if out2["createdBy"] != before["createdBy"] || out2["createdAt"] != before["createdAt"] {
		t.Fatalf("upsert 应保留 id/createdBy/createdAt：before=%v after=%v", before, out2)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.mcp_grant WHERE subject_type = 'user' AND subject_id = $1 AND coalesce(app, '') = $2`, f.uSales, f.appA); n != 1 {
		t.Fatalf("同一主体+应用应只有一行：%d", n)
	}
	// 显式替换 toolFilter（不同 allow/deny）
	out3 := e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": f.uSales.String(), "app": f.appA, "maxStage": "write_confirm",
		"toolFilter": map[string]any{"deny": []string{"crm.opportunity.create"}},
	})
	tf3, _ := out3["toolFilter"].(map[string]any)
	if out3["maxStage"] != "write_confirm" || tf3 == nil || tf3["allow"] != nil || len(tf3["deny"].([]any)) != 1 {
		t.Fatalf("toolFilter 应被输入值替换：%v", out3)
	}
	// toolFilter 显式 null 清空
	out4 := e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": f.uSales.String(), "app": f.appA, "maxStage": "readonly", "toolFilter": nil,
	})
	if out4["toolFilter"] != nil || out4["maxStage"] != "readonly" {
		t.Fatalf("显式 null 应清空 toolFilter：%v", out4)
	}

	// 5) group / department 主体、subjectName、includeSubDepartments
	groupName := uniq("项目组")
	grp := f.addGroup(t, groupName, nil, f.uEast)
	gout := e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "group", "subjectId": grp.String(), "app": f.appA, "maxStage": "write",
	})
	if gout["subjectName"] != groupName || gout["includeSubDepartments"] != false || gout["subjectType"] != "group" {
		t.Fatalf("group grant：%v", gout)
	}
	// 同一用户+全局（app 省略）应独立于按应用的 grant（唯一键 coalesce(app,'')）
	gout2 := e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "group", "subjectId": grp.String(), "app": nil, "maxStage": "readonly",
	})
	if gout2["id"] == gout["id"] || gout2["app"] != nil {
		t.Fatalf("app 显式 null 即全局 grant，且应与按应用 grant 区分：%v", gout2)
	}
	deptName := "销售部-" + uniq("x")
	e.exec(t, `UPDATE platform.department SET name = $2 WHERE id = $1`, f.sales, deptName)
	dout := e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "department", "subjectId": f.sales.String(), "app": f.appA, "maxStage": "write_confirm", "includeSubDepartments": true,
	})
	if dout["subjectName"] != deptName || dout["includeSubDepartments"] != true {
		t.Fatalf("department grant：%v", dout)
	}
	// 显式 upsert 替换：includeSubDepartments 省略即按 false 保存（不是与旧值取与）；maxStage 亦按输入替换。
	dout2 := e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "department", "subjectId": f.sales.String(), "app": f.appA, "maxStage": "write",
	})
	if dout2["id"] != dout["id"] || dout2["includeSubDepartments"] != false || dout2["maxStage"] != "write" {
		t.Fatalf("department grant 显式替换：%v", dout2)
	}

	// 6) 校验
	for _, c := range []struct {
		name string
		args map[string]any
		code contract.Code
	}{
		{"subjectType 非法", map[string]any{"subjectType": "bogus", "subjectId": f.uSales.String(), "maxStage": "readonly"}, contract.CodeInvalidInput},
		{"subjectId 不存在", map[string]any{"subjectType": "user", "subjectId": uuid.NewString(), "maxStage": "readonly"}, contract.CodeValidationFailed},
		{"group 不存在", map[string]any{"subjectType": "group", "subjectId": uuid.NewString(), "maxStage": "readonly"}, contract.CodeValidationFailed},
		{"department 不存在", map[string]any{"subjectType": "department", "subjectId": uuid.NewString(), "maxStage": "readonly"}, contract.CodeValidationFailed},
		{"maxStage 非法", map[string]any{"subjectType": "user", "subjectId": f.uSales.String(), "maxStage": "bogus"}, contract.CodeInvalidInput},
		{"app 不存在", map[string]any{"subjectType": "user", "subjectId": f.uSales.String(), "app": "nosuchapp", "maxStage": "readonly"}, contract.CodeValidationFailed},
		{"app 格式非法", map[string]any{"subjectType": "user", "subjectId": f.uSales.String(), "app": "Bad-App", "maxStage": "readonly"}, contract.CodeInvalidInput},
		{"ext 服务不存在", map[string]any{"subjectType": "user", "subjectId": f.uSales.String(), "app": "ext:nosuch", "maxStage": "readonly"}, contract.CodeValidationFailed},
		{"非部门不能 includeSubDepartments", map[string]any{"subjectType": "user", "subjectId": f.uSales.String(), "maxStage": "readonly", "includeSubDepartments": true}, contract.CodeValidationFailed},
		{"toolFilter 条目非法", map[string]any{"subjectType": "user", "subjectId": f.uSales.String(), "maxStage": "readonly", "toolFilter": map[string]any{"allow": []string{"bad name"}}}, contract.CodeValidationFailed},
	} {
		if _, err := e.invoke(t, e.admin, "platform.mcp.grant.set", c.args); err == nil {
			t.Errorf("%s：应失败", c.name)
		} else if ce := asErr(t, err); ce.Code != c.code {
			t.Errorf("%s：错误码 %s（%s），want %s", c.name, ce.Code, ce.Message, c.code)
		}
	}
	// 未注册的 ext:<prefix> 不应被接受；登记后可以设置
	if _, err := e.invoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": f.uSales.String(), "app": "ext:erp", "maxStage": "readonly",
	}); contract.AsError(err).Code != contract.CodeValidationFailed {
		t.Fatalf("未登记 ext 服务：%v", err)
	}
	e.exec(t, `INSERT INTO platform.fed_server (id, prefix, kind, title, url, auth, status, created_by, created_at, updated_at)
VALUES ($1, 'erp', 'mcp', 'ERP', 'https://erp.example.com/mcp', '{}'::jsonb, 'active', $2, now(), now())`, uuid.New(), e.admin.UserID)
	extOut := e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": f.uSales.String(), "app": "ext:erp", "maxStage": "write",
	})
	if extOut["app"] != "ext:erp" {
		t.Fatalf("ext grant：%v", extOut)
	}
	// 清理 ext 服务，以免影响同包其他用例（共享部署）
	e.exec(t, `DELETE FROM platform.mcp_grant WHERE app = 'ext:erp'`)
	e.exec(t, `DELETE FROM platform.fed_server WHERE prefix = 'erp'`)

	// 7) get 不存在 -> not_found
	if _, err := e.invoke(t, e.admin, "platform.mcp.grant.get", map[string]any{"id": uuid.NewString()}); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("get 不存在：%v", err)
	}

	// 8) delete：返回被删除的项、审计、再删 not_found
	deleted := e.mustInvoke(t, e.admin, "platform.mcp.grant.delete", map[string]any{"id": id})
	if deleted["id"] != id || deleted["subjectId"] != f.uSales.String() || deleted["maxStage"] != "readonly" {
		t.Fatalf("delete 返回：%v", deleted)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.mcp_grant WHERE id = $1`, id); n != 0 {
		t.Fatal("delete 后行仍存在")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.mcp.grant.delete' AND result_summary->>'id' = $1`, id); n != 1 {
		t.Fatalf("delete 审计行数 = %d", n)
	}
	if _, err := e.invoke(t, e.admin, "platform.mcp.grant.delete", map[string]any{"id": id}); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("重复 delete：%v", err)
	}
	_ = ctx
}

// org_admin 只能管理范围内主体的 grant（ADR-096 范围规则）：用户（全部部门在范围内）、
// 用户组（归属部门在范围内且未被平台角色绑定）、部门（在范围内）。platform_admin 不受限。
func TestMCPGrantOrgAdminScope(t *testing.T) {
	f := newOrgFixture(t)
	e := f.e
	ctx := context.Background()
	// org_admin 仅管理 ext:<server> 的按人授权；应用与全局授权由 platform_admin 管理。
	app := "ext:grantorg"
	e.exec(t, `INSERT INTO platform.fed_server (id, prefix, kind, title, url, auth, status, created_by, created_at, updated_at)
VALUES ($1, 'grantorg', 'mcp', 'GrantOrg', 'https://grantorg.example.com/mcp', '{}'::jsonb, 'active', $2, now(), now())`, uuid.New(), e.admin.UserID)
	t.Cleanup(func() {
		e.exec(t, `DELETE FROM platform.mcp_grant WHERE app = 'ext:grantorg'`)
		e.exec(t, `DELETE FROM platform.fed_server WHERE prefix = 'grantorg'`)
	})
	realApp := e.newAppWithSysTables(t)

	// uA1 在范围内（A1 销售部）；uB 在范围外（B）；multi 部分越界
	// 准备范围内的组（归属 A1 销售部）与范围外的组（归属 B 公司），以及无归属组的组
	// 用 admin 能力创建用户组，确保 owner_dept_id 等校验通过
	inGroup := e.mustInvoke(t, e.admin, "platform.group.create", map[string]any{"name": uniq("范围内组"), "ownerDeptId": f.a1s})["id"].(string)
	e.mustInvoke(t, e.admin, "platform.group.add_member", map[string]any{"id": inGroup, "userIds": []string{f.uA1.String()}})
	outGroup := e.mustInvoke(t, e.admin, "platform.group.create", map[string]any{"name": uniq("范围外组"), "ownerDeptId": f.b})["id"].(string)
	noOwnerGroup := e.mustInvoke(t, e.admin, "platform.group.create", map[string]any{"name": uniq("无归属组")})["id"].(string)
	// 范围内的部门（A1 与 A1 销售部）、范围外的部门（B）
	p := f.pOrgA

	// org_admin 允许：范围内用户、范围内组、范围内部门
	inUserGrant := e.mustInvoke(t, p, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": f.uA1.String(), "app": app, "maxStage": "readonly",
	})
	if inUserGrant["createdBy"] != f.orgA.String() {
		t.Fatalf("createdBy 应为 org_admin：%v", inUserGrant)
	}
	e.mustInvoke(t, p, "platform.mcp.grant.set", map[string]any{
		"subjectType": "group", "subjectId": inGroup, "app": app, "maxStage": "readonly",
	})
	e.mustInvoke(t, p, "platform.mcp.grant.set", map[string]any{
		"subjectType": "department", "subjectId": f.a1s, "app": app, "maxStage": "write", "includeSubDepartments": true,
	})
	// 混合组：归属在范围内但包含范围外成员 → 不可授权（防止借组提权）
	e.mustInvoke(t, e.admin, "platform.group.add_member", map[string]any{"id": inGroup, "userIds": []string{f.uB.String()}})
	if _, err := e.invoke(t, p, "platform.mcp.grant.set", map[string]any{
		"subjectType": "group", "subjectId": inGroup, "app": app, "maxStage": "write",
	}); contract.AsError(err).Code != contract.CodeForbidden {
		t.Fatalf("混合组成员越界应 forbidden: %v", err)
	}
	// ADR-233：可以限制自己（只收紧不提权）：直接用户、含自己的部门、含自己的用户组都允许，且对本人生效。
	selfGrant := e.mustInvoke(t, p, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": f.orgA.String(), "app": app, "maxStage": "readonly",
	})
	if g, err := e.svc.GrantLimit(ctx, f.orgA, app); err != nil || g.Stage != "readonly" {
		t.Fatalf("org_admin 给自己设的限制应对本人生效: %+v %v", g, err)
	}
	e.mustInvoke(t, p, "platform.mcp.grant.delete", map[string]any{"id": selfGrant["id"]})
	e.mustInvoke(t, p, "platform.mcp.grant.set", map[string]any{
		"subjectType": "department", "subjectId": f.a, "app": app, "maxStage": "readonly", "includeSubDepartments": true,
	})
	selfGroup := e.mustInvoke(t, e.admin, "platform.group.create", map[string]any{"name": uniq("含自己组"), "ownerDeptId": f.a1s})["id"].(string)
	e.mustInvoke(t, e.admin, "platform.group.add_member", map[string]any{"id": selfGroup, "userIds": []string{f.orgA.String()}})
	e.mustInvoke(t, p, "platform.mcp.grant.set", map[string]any{
		"subjectType": "group", "subjectId": selfGroup, "app": app, "maxStage": "readonly",
	})
	// 先给不含自己的受管组设限制、再把自己加入该组：限制同样对本人生效（不再忽略本人创建的限制）。
	targetGroup := e.mustInvoke(t, e.admin, "platform.group.create", map[string]any{"name": uniq("目标组"), "ownerDeptId": f.a1s})["id"].(string)
	uTarget := uuid.MustParse(e.mustInvoke(t, e.admin, "platform.user.create", map[string]any{
		"username": uniq("gtarget"), "displayName": "目标用户", "password": "Passw0rd!123",
		"departments": []map[string]any{{"id": f.a1s}},
	})["id"].(string))
	e.mustInvoke(t, e.admin, "platform.group.add_member", map[string]any{"id": targetGroup, "userIds": []string{uTarget.String()}})
	e.mustInvoke(t, p, "platform.mcp.grant.set", map[string]any{
		"subjectType": "group", "subjectId": targetGroup, "app": app, "maxStage": "off",
	})
	if g, err := e.svc.GrantLimit(ctx, uTarget, app); err != nil || g.Stage != "off" {
		t.Fatalf("目标用户经目标组应收紧为 off: %+v %v", g, err)
	}
	// 分级管理员不能把自己加入用户组（ADR-523），由平台管理员加入
	if _, err := e.invoke(t, p, "platform.group.add_member", map[string]any{"id": targetGroup, "userIds": []string{f.orgA.String()}}); contract.AsError(err) == nil || contract.AsError(err).Code != contract.CodeForbidden {
		t.Fatalf("org_admin 不能把自己加入用户组: %v", err)
	}
	e.mustInvoke(t, e.admin, "platform.group.add_member", map[string]any{"id": targetGroup, "userIds": []string{f.orgA.String()}})
	if g, err := e.svc.GrantLimit(ctx, f.orgA, app); err != nil || g.Stage != "off" {
		t.Fatalf("org_admin 自己创建的限制应同样约束本人: %+v %v", g, err)
	}
	// platform_admin 自己创建的限制对本人同样生效。
	adminGroup := e.mustInvoke(t, e.admin, "platform.group.create", map[string]any{"name": uniq("管理员组"), "ownerDeptId": f.a1s})["id"].(string)
	e.mustInvoke(t, e.admin, "platform.group.add_member", map[string]any{"id": adminGroup, "userIds": []string{e.admin.UserID.String()}})
	e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "group", "subjectId": adminGroup, "app": app, "maxStage": "readonly",
	})
	if g, err := e.svc.GrantLimit(ctx, e.admin.UserID, app); err != nil || g.Stage != "readonly" {
		t.Fatalf("platform_admin 自己创建的限制应适用于本人: %+v %v", g, err)
	}
	// ADR-233：org_admin 不能修改或删除平台管理员设置的限制（即使主体在其范围内）。
	uLim := e.mustInvoke(t, e.admin, "platform.user.create", map[string]any{
		"username": uniq("glim"), "displayName": "受限用户", "departments": []map[string]any{{"id": f.a1s}},
	})["id"].(string)
	adminLimit := e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": uLim, "app": app, "maxStage": "off",
	})
	for name, call := range map[string]func() error{
		"修改": func() error {
			_, err := e.invoke(t, p, "platform.mcp.grant.set", map[string]any{"subjectType": "user", "subjectId": uLim, "app": app, "maxStage": "write"})
			return err
		},
		"删除": func() error {
			_, err := e.invoke(t, p, "platform.mcp.grant.delete", map[string]any{"id": adminLimit["id"]})
			return err
		},
	} {
		err := call()
		ce := contract.AsError(err)
		if ce == nil || ce.Code != contract.CodeForbidden || ce.Message != "这条限制由平台管理员设置，你不能修改" {
			t.Fatalf("org_admin %s平台管理员的限制应 forbidden: %v", name, err)
		}
	}
	if got := e.mustInvoke(t, e.admin, "platform.mcp.grant.get", map[string]any{"id": adminLimit["id"]}); got["maxStage"] != "off" {
		t.Fatalf("平台管理员的限制不应被改动: %v", got)
	}
	e.mustInvoke(t, e.admin, "platform.mcp.grant.delete", map[string]any{"id": adminLimit["id"]})
	// 应用与全局授权不由 org_admin 管理
	if _, err := e.invoke(t, p, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": f.uA1.String(), "app": realApp, "maxStage": "readonly",
	}); contract.AsError(err).Code != contract.CodeForbidden {
		t.Fatalf("org_admin 管理应用授权应 forbidden: %v", err)
	}
	if _, err := e.invoke(t, p, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": f.uA1.String(), "maxStage": "readonly",
	}); contract.AsError(err).Code != contract.CodeForbidden {
		t.Fatalf("org_admin 管理全局授权应 forbidden: %v", err)
	}
	// 范围外 / 部分越界 / 越界组 / 越界部门：forbidden
	for _, c := range []struct {
		name string
		args map[string]any
	}{
		{"范围外用户", map[string]any{"subjectType": "user", "subjectId": f.uB.String(), "app": app, "maxStage": "readonly"}},
		{"部分越界用户", map[string]any{"subjectType": "user", "subjectId": f.multi.String(), "app": app, "maxStage": "readonly"}},
		{"范围外组", map[string]any{"subjectType": "group", "subjectId": outGroup, "app": app, "maxStage": "readonly"}},
		{"无归属组", map[string]any{"subjectType": "group", "subjectId": noOwnerGroup, "app": app, "maxStage": "readonly"}},
		{"范围外部门", map[string]any{"subjectType": "department", "subjectId": f.b, "app": app, "maxStage": "readonly"}},
		{"范围根之上", map[string]any{"subjectType": "department", "subjectId": f.g, "app": app, "maxStage": "readonly"}},
		{"平台管理员", map[string]any{"subjectType": "user", "subjectId": e.admin.UserID.String(), "app": app, "maxStage": "readonly"}},
	} {
		_, err := e.invoke(t, p, "platform.mcp.grant.set", c.args)
		if ce := asErr(t, err); ce.Code != contract.CodeForbidden {
			t.Errorf("%s：错误码 %s（%s），应为 forbidden", c.name, ce.Code, ce.Message)
		}
	}
	// 范围外主体不能通过 get/delete 越权（用 platform_admin 先建好）
	outUserGrant := e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": f.uB.String(), "app": app, "maxStage": "readonly",
	})
	outID := outUserGrant["id"].(string)
	if _, err := e.invoke(t, p, "platform.mcp.grant.get", map[string]any{"id": outID}); contract.AsError(err).Code != contract.CodeForbidden {
		t.Fatalf("get 范围外：%v", err)
	}
	if _, err := e.invoke(t, p, "platform.mcp.grant.delete", map[string]any{"id": outID}); contract.AsError(err).Code != contract.CodeForbidden {
		t.Fatalf("delete 范围外：%v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.mcp_grant WHERE id = $1`, outID); n != 1 {
		t.Fatal("越界 delete 不应删除行")
	}
	// 范围内 get/delete 允许
	if got := e.mustInvoke(t, p, "platform.mcp.grant.get", map[string]any{"id": inUserGrant["id"].(string)}); got["id"] != inUserGrant["id"] {
		t.Fatalf("get 范围内：%v", got)
	}
	// 列表只含范围内主体
	items := grantItems(t, e.mustInvoke(t, p, "platform.mcp.grant.list", map[string]any{}))
	for _, it := range items {
		switch it["subjectType"] {
		case "user":
			if it["subjectId"] == f.uB.String() || it["subjectId"] == f.multi.String() || it["subjectId"] == e.admin.UserID.String() {
				t.Fatalf("列表不应含范围外用户：%v", it)
			}
		case "group":
			if it["subjectId"] == outGroup || it["subjectId"] == noOwnerGroup {
				t.Fatalf("列表不应含范围外/无归属组：%v", it)
			}
			if it["subjectId"] == inGroup {
				t.Fatalf("列表不应含含范围外成员的混合组：%v", it)
			}
		case "department":
			if it["subjectId"] == f.b || it["subjectId"] == f.g {
				t.Fatalf("列表不应含范围外部门：%v", it)
			}
		}
	}
	if findGrant(items, inUserGrant["id"].(string)) == nil {
		t.Fatal("列表应含范围内 grant")
	}
	if findGrant(items, outID) != nil {
		t.Fatal("列表不应含范围外 user grant")
	}
	// 列表按范围外主体过滤 -> 空
	if got := grantItems(t, e.mustInvoke(t, p, "platform.mcp.grant.list", map[string]any{"subjectId": f.uB.String()})); len(got) != 0 {
		t.Fatalf("按范围外 subjectId 过滤应为空：%v", got)
	}
	// 范围内 delete
	e.mustInvoke(t, p, "platform.mcp.grant.delete", map[string]any{"id": inUserGrant["id"].(string)})
}

func TestMCPGrantRequirements(t *testing.T) {
	for _, id := range []string{"platform.mcp.grant.list", "platform.mcp.grant.get", "platform.mcp.grant.set", "platform.mcp.grant.delete"} {
		if got := RequirementFor(id); got != RequireAdminOrOrgAdmin {
			t.Errorf("RequirementFor(%s) = %v，want RequireAdminOrOrgAdmin", id, got)
		}
	}
	uOrg := uuid.MustParse("01930000-0000-7000-8000-00000000a007")
	a := NewAuthorizer(&fakeSubjects{
		subjects: map[uuid.UUID]Subject{
			uAdmin: {Active: true, PlatformRoles: []string{RolePlatformAdmin}},
			uOrg:   {Active: true, PlatformRoles: []string{RoleOrgAdmin}},
			uUser:  {Active: true},
		},
	})
	for _, c := range []struct {
		user  uuid.UUID
		id    string
		allow bool
	}{
		{uAdmin, "platform.mcp.grant.list", true},
		{uAdmin, "platform.mcp.grant.set", true},
		{uOrg, "platform.mcp.grant.list", true},
		{uOrg, "platform.mcp.grant.set", true},
		{uOrg, "platform.mcp.grant.delete", true},
		{uUser, "platform.mcp.grant.list", false},
		{uUser, "platform.mcp.grant.set", false},
		{uAuditor, "platform.mcp.grant.list", false},
	} {
		p := &contract.Principal{UserID: c.user, ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI}
		got, err := a.CanInvoke(context.Background(), p, c.id)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.allow {
			t.Errorf("CanInvoke(%s, %s) = %v，want %v", c.user, c.id, got, c.allow)
		}
	}
}

// seedMCPGrantExamples 为 platform.mcp.grant.* 的示例准备固定数据：
// exMCPGrant（张三 / crm / readonly，get/list 示例读取）与 exMCPGrantDel（赵六 / oa / readonly，delete 示例删除）。
// 每次重置示例主体的授权，使契约测试在共享部署中可重复运行（-count>1）。
func (e *testEnv) seedMCPGrantExamples(t *testing.T) {
	t.Helper()
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM platform.mcp_grant
WHERE id = ANY($1::uuid[]) OR (subject_type = 'user' AND subject_id = ANY($2::uuid[]))`,
			[]string{exMCPGrant, exMCPGrantDel}, []string{exUserZhang, exUserZhao}); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO platform.mcp_grant
(id, subject_type, subject_id, include_sub_departments, app, max_stage, tool_filter, created_by, created_at)
VALUES ($1, 'user', $2, false, 'crm', 'readonly', NULL, $4, '2026-12-14T08:00:00Z'),
       ($3, 'user', $5, false, 'oa', 'readonly', NULL, $4, '2026-12-14T08:00:00Z')`,
			exMCPGrant, exUserZhang, exMCPGrantDel, exAdminUser, exUserZhao)
		return err
	})
}

// 生效值合并（第 8.11.1 节）：实际 stage = min(应用 stage, 客户端策略 stage, 所有匹配 grant 的 max_stage)；
// 授权只收紧（决策 P2、ADR-198）：没有匹配 grant 时不收紧（Stage=write，生效值即应用 stage）；多条匹配取最严；
// tool_filter 的 allow 取交集、deny 取并集；app IS NULL 的全局 grant 是对全部目标（含之后新建的应用/外部服务）的收紧。
func TestMCPGrantEffectiveStage(t *testing.T) {
	f := newGrantFixture(t)
	e := f.e
	ctx := context.Background()
	st := NewAppStates(e.svc)
	limit := func(user uuid.UUID, target string) GrantLimitInfo {
		t.Helper()
		g, err := st.GrantLimit(ctx, user, target)
		if err != nil {
			t.Fatalf("GrantLimit(%s, %s): %v", user, target, err)
		}
		return g
	}

	// 1) 无匹配 grant => 不收紧（write，Allow/Deny 为 nil）。
	if g := limit(f.uSales, f.appA); g.Stage != StageWrite || g.Allow != nil || g.Deny != nil {
		t.Fatalf("无匹配 grant 应不收紧（write）：%+v", g)
	}

	// 2) 用户 + 用户组 + 部门多条匹配：stage 取最小值；tool_filter 取交集式最严。
	grp := f.addGroup(t, uniq("授权组"), nil, f.uSales)
	e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": f.uSales.String(), "app": f.appA, "maxStage": "write",
		"toolFilter": map[string]any{"allow": []string{"crm.opportunity.query", "crm.opportunity.create"}, "deny": []string{"crm.opportunity.delete"}},
	})
	e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "group", "subjectId": grp.String(), "app": f.appA, "maxStage": "write_confirm",
		"toolFilter": map[string]any{"allow": []string{"crm.opportunity.create", "crm.opportunity.update"}, "deny": []string{"crm.opportunity.export"}},
	})
	g := limit(f.uSales, f.appA)
	if g.Stage != StageWriteConfirm {
		t.Fatalf("多条匹配取最严 stage：%s", g.Stage)
	}
	if len(g.Allow) != 1 || g.Allow[0] != "crm.opportunity.create" {
		t.Fatalf("allow 取交集：%v", g.Allow)
	}
	if len(g.Deny) != 2 || g.Deny[0] != "crm.opportunity.delete" || g.Deny[1] != "crm.opportunity.export" {
		t.Fatalf("deny 取并集：%v", g.Deny)
	}
	// 无 filter 的 grant 不限制 allow；deny 仍取并集。
	grp2 := f.addGroup(t, uniq("无过滤组"), nil, f.uSales)
	e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "group", "subjectId": grp2.String(), "app": f.appA, "maxStage": "write",
	})
	g = limit(f.uSales, f.appA)
	if g.Stage != StageWriteConfirm || len(g.Allow) != 1 || len(g.Deny) != 2 {
		t.Fatalf("无 filter 的 grant 不应放宽/清空合并结果：%+v", g)
	}
	// deny 与 allow 同时命中时 deny 优先（调用方使用 GrantToolAllowed 判定）。
	if GrantToolAllowed([]string{"crm.opportunity.delete"}, []string{"crm.opportunity.delete"}, "crm.opportunity.delete") {
		t.Fatal("deny 应优先于 allow")
	}
	if !GrantToolAllowed([]string{"crm.opportunity.create"}, []string{"crm.opportunity.delete"}, "crm.opportunity.create") {
		t.Fatal("allow 命中且未被 deny 应允许")
	}
	if GrantToolAllowed(nil, []string{"crm.opportunity.delete"}, "crm.opportunity.delete") || !GrantToolAllowed(nil, nil, "anything") {
		t.Fatal("Allow 为 nil 表示不限；deny 命中一律拒绝")
	}
	if GrantToolAllowed([]string{}, nil, "anything") {
		t.Fatal("Allow 为非 nil 空切片表示全部不允许")
	}
	// allow 交集为空：两条 grant 的 allow 互不相交 => 全部不允许（不能退化为「不限」）。
	e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": f.uMulti.String(), "app": f.appA, "maxStage": "write",
		"toolFilter": map[string]any{"allow": []string{"tool.a"}},
	})
	grp3 := f.addGroup(t, uniq("交集空组"), nil, f.uMulti)
	e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "group", "subjectId": grp3.String(), "app": f.appA, "maxStage": "write",
		"toolFilter": map[string]any{"allow": []string{"tool.b"}},
	})
	g = limit(f.uMulti, f.appA)
	if g.Stage != StageWrite || g.Allow == nil || len(g.Allow) != 0 {
		t.Fatalf("allow 交集为空应保持非 nil 空切片：%+v", g)
	}
	if GrantToolAllowed(g.Allow, g.Deny, "tool.a") {
		t.Fatal("allow 交集为空时任何工具都不应允许")
	}

	// 3) 部门主体：include_sub_departments 决定是否匹配下级部门的用户；用户兼属多部门时每条 grant 独立匹配后取最严。
	for _, args := range []map[string]any{
		{"subjectType": "department", "subjectId": f.sales.String(), "app": f.appB, "maxStage": "readonly"},
	} {
		e.mustInvoke(t, e.admin, "platform.mcp.grant.set", args)
	}
	if g := limit(f.uSales, f.appB); g.Stage != StageReadonly {
		t.Fatalf("部门直属成员应匹配：%+v", g)
	}
	if g := limit(f.uEast, f.appB); g.Stage != StageWrite {
		t.Fatalf("includeSubDepartments=false 时下级部门用户不应匹配：%+v", g)
	}
	// 改为包含下级部门：sales 与其子部门 east 的成员匹配，rd 不匹配。
	e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "department", "subjectId": f.sales.String(), "app": f.appB, "maxStage": "readonly", "includeSubDepartments": true,
	})
	if g := limit(f.uEast, f.appB); g.Stage != StageReadonly {
		t.Fatalf("includeSubDepartments=true 时下级部门用户应匹配：%+v", g)
	}
	if g := limit(f.uRD, f.appB); g.Stage != StageWrite {
		t.Fatalf("兄弟部门用户不应匹配：%+v", g)
	}
	// 兼属 sales 与 rd 的用户：rd 授 write、sales 授 readonly => min = readonly；再对 rd 授 off => off。
	e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "department", "subjectId": f.rd.String(), "app": f.appB, "maxStage": "write",
	})
	if g := limit(f.uMulti, f.appB); g.Stage != StageReadonly {
		t.Fatalf("多部门匹配取最严：%+v", g)
	}
	e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "department", "subjectId": f.rd.String(), "app": f.appB, "maxStage": "off",
	})
	if g := limit(f.uMulti, f.appB); g.Stage != StageOff {
		t.Fatalf("任一匹配 grant 为 off 即 off：%+v", g)
	}

	// 4) app IS NULL（全部应用）是收紧规则：覆盖全部应用，包括之后新建的应用（只收紧不放宽，无需按创建时间截止）。
	oldApp := e.newAppWithSysTables(t) // 早于全局 grant 创建
	newApp := e.newAppWithSysTables(t) // 晚于全局 grant 创建
	e.exec(t, `UPDATE platform.app SET created_at = '2025-12-01T00:00:00Z' WHERE key = $1`, oldApp)
	e.exec(t, `UPDATE platform.app SET created_at = '2026-06-01T00:00:00Z' WHERE key = $1`, newApp)
	e.exec(t, `INSERT INTO platform.mcp_grant (id, subject_type, subject_id, include_sub_departments, app, max_stage, tool_filter, created_by, created_at)
VALUES ($1, 'user', $2, false, NULL, 'readonly', NULL, $3, '2026-01-01T00:00:00Z')`, uuid.New(), f.uEast, e.admin.UserID)
	if g := limit(f.uEast, oldApp); g.Stage != StageReadonly {
		t.Fatalf("全局 grant 应覆盖创建早于它的应用：%+v", g)
	}
	if g := limit(f.uEast, newApp); g.Stage != StageReadonly {
		t.Fatalf("全局收紧 grant 也应覆盖之后新建的应用：%+v", g)
	}
	// 对该应用单独 set 精确 grant 后生效；全局 grant 创建时间晚于应用时覆盖。
	e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": f.uEast.String(), "app": newApp, "maxStage": "readonly",
	})
	if g := limit(f.uEast, newApp); g.Stage != StageReadonly {
		t.Fatalf("按应用精确授权应生效：%+v", g)
	}
	e.exec(t, `INSERT INTO platform.mcp_grant (id, subject_type, subject_id, include_sub_departments, app, max_stage, tool_filter, created_by, created_at)
VALUES ($1, 'user', $2, false, NULL, 'write', NULL, $3, '2026-12-01T00:00:00Z')`, uuid.New(), f.uRD, e.admin.UserID)
	if g := limit(f.uRD, newApp); g.Stage != StageWrite {
		t.Fatalf("全局 grant 创建晚于应用创建时应覆盖：%+v", g)
	}
	if g := limit(f.uRD, oldApp); g.Stage != StageWrite {
		t.Fatalf("全局 grant 应覆盖全部既有应用：%+v", g)
	}

	// 5) ext:<prefix>：精确授权生效；未授权的外部服务不收紧；全局 NULL grant 同样覆盖全部外部服务。
	prefixOld := uniq("erp")
	prefixNew := uniq("ext")
	e.exec(t, `INSERT INTO platform.fed_server (id, prefix, kind, title, url, auth, status, created_by, created_at, updated_at)
VALUES ($1, $2, 'mcp', 'ERP', 'https://erp.example.com/mcp', '{}'::jsonb, 'active', $3, '2025-12-01T00:00:00Z', now()),
       ($4, $5, 'mcp', 'EXT', 'https://ext.example.com/mcp', '{}'::jsonb, 'active', $3, '2026-06-01T00:00:00Z', now())`,
		uuid.New(), prefixOld, e.admin.UserID, uuid.New(), prefixNew)
	e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": f.uSales.String(), "app": "ext:" + prefixOld, "maxStage": "write_confirm",
	})
	if g := limit(f.uSales, "ext:"+prefixOld); g.Stage != StageWriteConfirm {
		t.Fatalf("ext 精确授权：%+v", g)
	}
	if g := limit(f.uSales, "ext:"+prefixNew); g.Stage != StageWrite {
		t.Fatalf("未授权的 ext 服务应不收紧：%+v", g)
	}
	// uEast 的全局 readonly grant 覆盖全部外部服务（含之后登记的）。
	if g := limit(f.uEast, "ext:"+prefixOld); g.Stage != StageReadonly {
		t.Fatalf("全局 grant 应覆盖创建早于它的外部服务：%+v", g)
	}
	if g := limit(f.uEast, "ext:"+prefixNew); g.Stage != StageReadonly {
		t.Fatalf("全局收紧 grant 也应覆盖之后登记的外部服务：%+v", g)
	}
	// 清理 ext 服务以免干扰其他用例；app 全局 grant 也应清理（共享部署但按随机 subject/app 隔离）。
	e.exec(t, `DELETE FROM platform.mcp_grant WHERE app = $1 OR subject_id = ANY($2::uuid[]) AND app IS NULL`,
		"ext:"+prefixOld, []uuid.UUID{f.uEast, f.uRD})
	e.exec(t, `DELETE FROM platform.fed_server WHERE prefix = ANY($1::text[])`, []string{prefixOld, prefixNew})

	// 6) 不缓存：授权变更立即生效（AppStates 直接读库，无需等待事件失效）。
	fresh := e.newAppWithSysTables(t)
	e.mustInvoke(t, e.admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": f.uSales.String(), "app": fresh, "maxStage": "readonly",
	})
	if g := limit(f.uSales, fresh); g.Stage != StageReadonly {
		t.Fatalf("新增授权应立即生效：%+v", g)
	}
	gList := grantItems(t, e.mustInvoke(t, e.admin, "platform.mcp.grant.list", map[string]any{
		"subjectType": "user", "subjectId": f.uSales.String(), "app": fresh,
	}))
	if len(gList) != 1 {
		t.Fatalf("grant list：%v", gList)
	}
	e.mustInvoke(t, e.admin, "platform.mcp.grant.delete", map[string]any{"id": gList[0]["id"].(string)})
	if g := limit(f.uSales, fresh); g.Stage != StageWrite {
		t.Fatalf("删除授权应立即生效（无缓存陈旧，恢复为不收紧）：%+v", g)
	}
	// 清理本用例授权，避免共享部署中残留。
	e.exec(t, `DELETE FROM platform.mcp_grant WHERE subject_id = ANY($1::uuid[]) OR subject_id = ANY($2::uuid[])`,
		[]uuid.UUID{f.uSales, f.uEast, f.uRD, f.uMulti}, []uuid.UUID{grp, grp2, grp3})
}
