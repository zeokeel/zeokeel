package authz

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/contract/contracttest"
	"github.com/zeokeel/zeokeel/internal/store"
)

// bindRole 以属主身份直接写入一条用户绑定（测试准备）。
func (e *itEnv) bindRole(t *testing.T, role, typ string, subject uuid.UUID) {
	t.Helper()
	e.owner(t, `INSERT INTO `+pgx.Identifier{e.names.SysSchema}.Sanitize()+`.role_binding
(role_id, subject_type, subject_id, include_sub_departments, created_by, created_at) VALUES ('`+role+`', '`+typ+`', '`+subject.String()+`', false, '`+
		contract.SystemUserID.String()+`', now())`)
	e.subs.Invalidate(e.key)
}

func principalOf(id uuid.UUID) *contract.Principal {
	return &contract.Principal{UserID: id, ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI}
}

// 升级兼容（ADR-227、ADR-240）：既有 rol_admin 绑定权限不变；业务管理员经 RLS 能读全部行、写入管道不给写条目；
// 开发者在正式版读不到数据。
func TestIntegrationBuiltinRolesRLS(t *testing.T) {
	e := newITEnv(t)
	n, x := e.users["N"], e.users["X"]
	e.bindRole(t, BizAdminRoleID, "user", n)
	e.bindRole(t, DeveloperRoleID, "user", x)

	// 负责人（既有 rol_admin 绑定）：全部行、全部能力，与升级前相同
	d := e.subject(t, "D")
	if got := e.viaRLS(t, d, "opportunity"); len(got) != 10 {
		t.Fatalf("负责人：%v", got)
	}
	for _, id := range []string{"dsl.publish", "role.bind", "opportunity.delete", "testenv.reset", "flow.cancel"} {
		if !e.pol.CapabilityAllowed(d, e.key+"."+id) {
			t.Errorf("负责人应能调用 %s", id)
		}
	}

	biz := e.subject(t, "N")
	if !biz.IsBizAdmin() {
		t.Fatalf("N：%v", biz.RoleIDs)
	}
	for _, obj := range []string{"customer", "opportunity"} {
		all := e.viaRLS(t, d, obj)
		if got := e.viaRLS(t, biz, obj); !slices.Equal(got, all) {
			t.Fatalf("业务管理员经 RLS 读 %s：%v，期望 %v", obj, got, all)
		}
		if got := e.viaCompiler(t, biz, obj); !slices.Equal(got, all) {
			t.Fatalf("业务管理员经查询编译器读 %s：%v", obj, got)
		}
	}
	// 写入管道：业务管理员没有 update / delete 条目，能力级同样拒绝
	for _, a := range []string{ActionUpdate, ActionDelete, ActionCreate} {
		c, err := e.pol.ActionCheck(biz, "opportunity", a, "t", 0)
		if err != nil || len(c.Grants) != 0 {
			t.Fatalf("业务管理员 %s：%+v %v", a, c, err)
		}
	}
	if e.pol.CapabilityAllowed(biz, e.key+".opportunity.update") || e.pol.CapabilityAllowed(biz, e.key+".dsl.publish") {
		t.Fatal("业务管理员不能写数据、不能改结构")
	}

	dev := e.subject(t, "X")
	for _, obj := range []string{"customer", "opportunity"} {
		// X 是若干记录的负责人，但没有业务角色：开发者在正式版读不到数据
		if got := e.viaRLS(t, dev, obj); len(got) != 0 {
			t.Fatalf("开发者经 RLS 读 %s：%v", obj, got)
		}
	}
	if !e.pol.CapabilityAllowed(dev, e.key+".dsl.publish") || e.pol.CapabilityAllowed(dev, e.key+".opportunity.query") {
		t.Fatal("开发者：能改结构、不能读数据")
	}
	// 测试版：正式版开发者隐式为 rol_admin
	ts := NewSubjects(e.env.Runtime, SubjectsOptions{})
	ts.load = func(ctx context.Context, app string, u uuid.UUID) (Subject, error) {
		if app == e.key {
			return ts.loadDB(ctx, app, u)
		}
		return Subject{UserID: u.String(), RoleIDs: []string{}, DeptIDs: []string{}}, nil
	}
	if s, err := ts.Subject(context.Background(), store.AppRef(e.key, contract.EnvTest), x); err != nil || !s.IsOwner() {
		t.Fatalf("测试版开发者：%v %v", s.RoleIDs, err)
	}
	if s, _ := ts.Subject(context.Background(), store.AppRef(e.key, contract.EnvTest), n); len(s.RoleIDs) != 0 {
		t.Fatalf("测试版业务管理员：%v", s.RoleIDs)
	}
}

// role.list：内置三角色在前（level、summary、builtin），DSL 默认角色带 default。
func TestIntegrationRoleListBuiltin(t *testing.T) {
	e, _ := newRoleEnv(t)
	app := crmApp(e.key)
	app.role("viewer").Default = true
	pol, err := Compile(CompileInput{App: app, Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	r := NewRoles(RolesOptions{DB: e.env.Runtime, Policies: fixedPolicies{pol}, Subjects: e.subs})
	res, err := invokeSpec(t, roleSpec(t, r, e.key, "list"), e.adminPrincipal(), `{}`, "")
	if err != nil {
		t.Fatal(err)
	}
	roles := asMap(t, res.Value)["roles"].([]any)
	var got []string
	for _, x := range roles {
		m := x.(map[string]any)
		def, _ := m["default"].(bool)
		got = append(got, m["id"].(string)+"/"+m["level"].(string)+"/"+map[bool]string{true: "default", false: "-"}[def])
		if m["summary"] == "" || m["summary"] == nil {
			t.Errorf("%v 缺少 summary", m)
		}
	}
	want := []string{AdminRoleID + "/owner/-", DeveloperRoleID + "/developer/-", BizAdminRoleID + "/biz_admin/-",
		roleSales + "/business/-", roleManager + "/business/-", roleViewer + "/business/default", roleBig + "/business/-"}
	if !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
	if m := roles[0].(map[string]any); m["title"] != "应用负责人" || m["builtin"] != true {
		t.Fatal(m)
	}
}

// 业务管理员只能授予 / 解除业务角色；内置角色只有负责人可以（ADR-230）。测试版不能邀请内置角色（ADR-231）。
func TestIntegrationRoleBindBuiltinGuards(t *testing.T) {
	e, r := newRoleEnv(t)
	n, v := e.users["N"], e.users["V"]
	e.bindRole(t, BizAdminRoleID, "user", n)
	bind, unbind := roleSpec(t, r, e.key, "bind"), roleSpec(t, r, e.key, "unbind")
	biz := principalOf(n)
	for _, role := range []string{"admin", "developer", "biz_admin", BizAdminRoleID} {
		_, err := invokeSpec(t, bind, biz, `{"role":"`+role+`","subjectType":"user","subjectId":"`+v.String()+`"}`, "")
		if ce := contract.AsError(err); err == nil || ce.Code != contract.CodeForbidden || !strings.Contains(ce.Message, "只有应用负责人") {
			t.Fatalf("业务管理员授予 %s：%v", role, err)
		}
	}
	if _, err := invokeSpec(t, unbind, biz, `{"role":"admin","subjectType":"user","subjectId":"`+e.users["D"].String()+`"}`, ""); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("业务管理员解除负责人：%v", err)
	}
	if res, err := invokeSpec(t, bind, biz, `{"role":"sales","subjectType":"user","subjectId":"`+v.String()+`"}`, ""); err != nil || asMap(t, res.Value)["created"] != true {
		t.Fatalf("业务管理员授予业务角色：%v %v", res, err)
	}
	if _, err := invokeSpec(t, unbind, biz, `{"role":"sales","subjectType":"user","subjectId":"`+v.String()+`"}`, ""); err != nil {
		t.Fatal(err)
	}
	// 负责人可以授予内置角色
	if res, err := invokeSpec(t, bind, e.adminPrincipal(), `{"role":"developer","subjectType":"user","subjectId":"`+v.String()+`"}`, ""); err != nil ||
		asMap(t, res.Value)["roleId"] != DeveloperRoleID {
		t.Fatalf("负责人授予开发者：%v %v", res, err)
	}
	if s := e.subject(t, "V"); !s.HasRole(DeveloperRoleID) {
		t.Fatal(s.RoleIDs)
	}
}

// mapPolicies 按应用引用返回权限编译产物。
type mapPolicies map[string]*Policy

func (m mapPolicies) Policy(app string) (*Policy, bool) {
	p, ok := m[app]
	return p, ok
}

func TestRoleBindTestEnvRejectsBuiltin(t *testing.T) {
	app := crmApp("crm")
	app.Env = contract.EnvTest
	pol, err := Compile(CompileInput{App: app, Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	r := NewRoles(RolesOptions{Policies: mapPolicies{"crm@test": pol}})
	var bind contract.CapabilitySpec
	for _, s := range r.Specs("crm@test") {
		if s.ID == "crm.role.bind" {
			bind = s
		}
	}
	p := &contract.Principal{UserID: uuid.New(), Env: contract.EnvTest}
	for _, role := range []string{"admin", "developer", "biz_admin"} {
		_, err := invokeSpec(t, bind, p, `{"role":"`+role+`","subjectType":"user","subjectId":"`+uuid.NewString()+`"}`, "")
		ce := contract.AsError(err)
		if err == nil || ce.Code != contract.CodeValidationFailed || !strings.Contains(ce.Message, "测试版的负责人与开发者来自正式版") {
			t.Fatalf("%s：%v", role, err)
		}
	}
}

// role.impact 与 role.bind 的 DryRun 同文（ADR-230）。
func TestIntegrationRoleImpact(t *testing.T) {
	e, r := newRoleEnv(t)
	impact := roleSpec(t, r, e.key, "impact")
	if impact.Kind != contract.KindQuery || impact.Annotations != (contract.Annotations{ReadOnly: true, Idempotent: true}) {
		t.Fatalf("%+v", impact)
	}
	a := e.users["A"]
	args := `{"role":"admin","subjectType":"user","subjectId":"` + a.String() + `"}`
	res, err := invokeSpec(t, impact, e.adminPrincipal(), args, "")
	if err != nil {
		t.Fatal(err)
	}
	out := asMap(t, res.Value)
	sum, _ := out["summary"].(string)
	if out["roleId"] != AdminRoleID || out["level"] != "owner" || out["high"] != true || out["affectedUsers"] != float64(1) ||
		!strings.HasPrefix(sum, "授予 authz_A_") || !strings.Contains(sum, "「应用负责人」") || !strings.Contains(sum, "修改应用结构") {
		t.Fatalf("%v", out)
	}
	bind := roleSpec(t, r, e.key, "bind")
	if bind.DryRun == nil {
		t.Fatal("bind 缺少 DryRun")
	}
	dry, err := bind.DryRun(context.Background(), contracttest.NormalizedCall(e.adminPrincipal(), bind.ID, []byte(args)))
	if err != nil || strings.SplitN(dry, "\n\n", 2)[0] != sum {
		t.Fatalf("DryRun 第一段应与 impact 相同：%q %v", dry, err)
	}
	// 部门含下级：影响人数按闭包展开（M 在 d1，A 在 d2），并提示将来调入的人
	res, err = invokeSpec(t, impact, e.adminPrincipal(), `{"role":"admin","subjectType":"department","subjectId":"`+e.depts["d1"].String()+`","includeSubDepartments":true}`, "")
	if err != nil {
		t.Fatal(err)
	}
	out = asMap(t, res.Value)
	sum = out["summary"].(string)
	ws := out["warnings"].([]any)
	if out["affectedUsers"] != float64(2) || !strings.Contains(sum, "d1（含下级部门，约 2 人）") || len(ws) == 0 ||
		!strings.Contains(ws[0].(string), "将来调入该部门的人") {
		t.Fatalf("%v", out)
	}
	// 业务角色：不是高权限
	res, err = invokeSpec(t, impact, e.adminPrincipal(), `{"role":"sales","subjectType":"group","subjectId":"`+e.depts["g"].String()+`"}`, "")
	if err != nil {
		t.Fatal(err)
	}
	out = asMap(t, res.Value)
	if out["high"] != false || out["level"] != "business" || out["affectedUsers"] != float64(1) || !strings.Contains(out["summary"].(string), "用户组 sales-managers") {
		t.Fatalf("%v", out)
	}
}

// role.explain / Explain：有效角色与来源（ADR-239）。
func TestIntegrationRoleExplain(t *testing.T) {
	e, r := newRoleEnv(t)
	ctx := context.Background()
	m := e.users["M"]
	ex, err := r.Explain(ctx, e.key, m)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, x := range ex.Roles {
		for _, s := range x.Sources {
			got = append(got, x.ID+"<"+s.Type+":"+s.Name+map[bool]string{true: "+", false: ""}[s.IncludeSubDepartments])
		}
	}
	// M：sales_manager 经用户组；big_deals 经部门 d1（含下级）
	if !slices.Equal(got, []string{roleManager + "<group:sales-managers", roleBig + "<department:d1+"}) || ex.Test != nil {
		t.Fatalf("%v %v", got, ex.Test)
	}
	if ex.Roles[0].Level != LevelBusiness || ex.Roles[0].Name != "sales_manager" {
		t.Fatalf("%+v", ex.Roles[0])
	}
	res, err := invokeSpec(t, roleSpec(t, r, e.key, "explain"), e.adminPrincipal(), `{"userId":"`+e.users["X"].String()+`"}`, "")
	if err != nil {
		t.Fatal(err)
	}
	out := asMap(t, res.Value)
	if out["canUse"] != false || out["reason"] != "他不在本应用的任何角色中" || out["user"].(map[string]any)["id"] != e.users["X"].String() {
		t.Fatalf("%v", out)
	}
	res, err = invokeSpec(t, roleSpec(t, r, e.key, "explain"), e.adminPrincipal(), `{"userId":"`+e.users["D"].String()+`"}`, "")
	if err != nil {
		t.Fatal(err)
	}
	out = asMap(t, res.Value)
	roles := out["roles"].([]any)
	if out["canUse"] != true || len(roles) != 1 || roles[0].(map[string]any)["level"] != "owner" {
		t.Fatalf("%v", out)
	}
}

// AssignOwner / OwnerCount（ADR-235）与 "最后一个应用负责人"。
func TestIntegrationAssignOwnerAndCount(t *testing.T) {
	e, r := newRoleEnv(t)
	ctx := context.Background()
	if n, err := r.OwnerCount(ctx, e.key); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	x := e.users["X"]
	actor := e.users["V"] // 平台管理员不必是应用成员
	created, err := r.AssignOwner(ctx, e.key, x, actor, "负责人离职，临时接管", "req-1")
	if err != nil || !created {
		t.Fatalf("%v %v", created, err)
	}
	if created, err := r.AssignOwner(ctx, e.key, x, actor, "再次", "req-2"); err != nil || created {
		t.Fatalf("幂等：%v %v", created, err)
	}
	if s := e.subject(t, "X"); !s.IsOwner() {
		t.Fatal("缓存应立即失效")
	}
	if n, err := r.OwnerCount(ctx, e.key); err != nil || n != 2 {
		t.Fatalf("%d %v", n, err)
	}
	// 用户组（M）与部门 d1 含下级（M、A）：去重计数
	e.bindRole(t, AdminRoleID, "group", e.depts["g"])
	e.owner(t, `INSERT INTO `+pgx.Identifier{e.names.SysSchema}.Sanitize()+`.role_binding
(role_id, subject_type, subject_id, include_sub_departments, created_by, created_at) VALUES ('rol_admin', 'department', '`+e.depts["d1"].String()+`', true, '`+
		contract.SystemUserID.String()+`', now())`)
	if n, err := r.OwnerCount(ctx, e.key); err != nil || n != 4 {
		t.Fatalf("D、X、M、A：%d %v", n, err)
	}
	if st, err := r.OwnerStats(ctx, e.key); err != nil || st.Count != 4 || st.Indirect != 2 {
		t.Fatalf("%+v %v", st, err)
	}
	var cnt int
	var args []byte
	err = e.rwTx(t, store.SystemSession("it"), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) OVER (), args FROM `+pgx.Identifier{e.names.SysSchema}.Sanitize()+
			`.audit WHERE capability_id = 'platform.app.assign_owner' AND user_id = $1 ORDER BY at LIMIT 1`, actor).Scan(&cnt, &args)
	})
	if err != nil || cnt != 2 || !strings.Contains(string(args), "负责人离职") {
		t.Fatalf("审计：%d %s %v", cnt, args, err)
	}
	if _, err := r.AssignOwner(ctx, e.key, uuid.New(), actor, "x", ""); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("用户不存在：%v", err)
	}
	if _, err := r.AssignOwner(ctx, "nosuchapp", x, actor, "x", ""); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("应用不存在：%v", err)
	}
}

func TestIntegrationLastOwnerMessage(t *testing.T) {
	e, r := newRoleEnv(t)
	_, err := invokeSpec(t, roleSpec(t, r, e.key, "unbind"), e.adminPrincipal(),
		`{"role":"admin","subjectType":"user","subjectId":"`+e.users["D"].String()+`"}`, "")
	if ce := contract.AsError(err); err == nil || ce.Code != contract.CodeConflict || !strings.Contains(ce.Message, "应用负责人") {
		t.Fatalf("%v", err)
	}
}

// role.bind 的 DryRun：业务管理员授予内置角色在确认前即被拒绝。
func TestIntegrationBindDryRunRejectsBizAdminBuiltin(t *testing.T) {
	e, r := newRoleEnv(t)
	n := e.users["N"]
	e.bindRole(t, BizAdminRoleID, "user", n)
	bind := roleSpec(t, r, e.key, "bind")
	_, err := bind.DryRun(context.Background(), contracttest.NormalizedCall(principalOf(n), bind.ID,
		[]byte(`{"role":"admin","subjectType":"user","subjectId":"`+e.users["V"].String()+`"}`)))
	if codeOf(err) != contract.CodeForbidden {
		t.Fatalf("%v", err)
	}
	if s, err := bind.DryRun(context.Background(), contracttest.NormalizedCall(principalOf(n), bind.ID,
		[]byte(`{"role":"sales","subjectType":"user","subjectId":"`+e.users["V"].String()+`"}`))); err != nil || !strings.Contains(s, "「sales」") {
		t.Fatalf("%q %v", s, err)
	}
}
