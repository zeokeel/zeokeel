package authz

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/contract/contracttest"
	"github.com/zeokeel/zeokeel/internal/store"
)

// fixedPolicies 是只有一个应用的 PolicySource。
type fixedPolicies struct{ p *Policy }

func (f fixedPolicies) Policy(app string) (*Policy, bool) {
	if f.p != nil && f.p.AppKey == app {
		return f.p, true
	}
	return nil, false
}

// roleEnv 在 itEnv 之上补充 audit、idempotency 表与 Roles 服务。
func newRoleEnv(t *testing.T) (*itEnv, *Roles) {
	t.Helper()
	e := newITEnv(t)
	sys := pgx.Identifier{e.names.SysSchema}.Sanitize()
	rw := pgx.Identifier{e.names.RWRole}.Sanitize()
	e.owner(t,
		`CREATE TABLE `+sys+`.audit (id uuid NOT NULL, at timestamptz NOT NULL, user_id uuid, client_id text, channel text,
  capability_id text NOT NULL, outcome text NOT NULL, args jsonb, result_summary jsonb, trace_id text, duration_ms int,
  object_id text, record_ids uuid[], field_reads text[], PRIMARY KEY (id, at))`,
		`GRANT SELECT, INSERT ON `+sys+`.audit TO `+rw,
		strings.Join(appChainDDL(t, e.key), ";\n"), // 应用审计哈希链（第 10.8.1 节；正式环境由 sysdb 执行）
		`CREATE TABLE `+sys+`.idempotency (principal_id uuid NOT NULL, client_id text NOT NULL, capability_id text NOT NULL,
  key text NOT NULL, args_hash text NOT NULL, status text NOT NULL, confirmation_id uuid, result jsonb, created_at timestamptz NOT NULL,
  PRIMARY KEY (principal_id, client_id, capability_id, key))`,
		`GRANT SELECT, INSERT, UPDATE, DELETE ON `+sys+`.idempotency TO `+rw,
	)
	// 示例引用的固定用户与部门（同一测试进程共用部署，已存在时跳过）
	e.superuser(t, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO platform.users (id, username, display_name, status, created_at, updated_at)
VALUES ($1, 'authz_example_zhang', '张三', 'active', now(), now()) ON CONFLICT DO NOTHING`, exampleRoleUserID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO platform.department (id, parent_id, name, status) VALUES ($1, NULL, '销售部', 'active')
ON CONFLICT DO NOTHING`, exampleRoleDeptID)
		return err
	})
	r := NewRoles(RolesOptions{DB: e.env.Runtime, Policies: fixedPolicies{e.pol}, Subjects: e.subs})
	return e, r
}

func (e *itEnv) adminPrincipal() *contract.Principal {
	return &contract.Principal{UserID: e.users["D"], ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI}
}

func roleSpec(t *testing.T, r *Roles, app, verb string) contract.CapabilitySpec {
	t.Helper()
	for _, s := range r.Specs(app) {
		if s.ID == app+".role."+verb {
			return s
		}
	}
	t.Fatalf("没有能力 %s.role.%s", app, verb)
	return contract.CapabilitySpec{}
}

func invokeSpec(t *testing.T, s contract.CapabilitySpec, p *contract.Principal, args string, key string) (*contract.Result, error) {
	t.Helper()
	c := contracttest.NormalizedCall(p, s.ID, json.RawMessage(args))
	c.IdempotencyKey = key
	return s.Handler(context.Background(), c)
}

func asMap(t *testing.T, v any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// 契约测试：示例输入通过 inputSchema、handler 成功、输出符合 outputSchema（第 17.1 节）。
func TestIntegrationRoleCapsContract(t *testing.T) {
	e, r := newRoleEnv(t)
	for _, s := range r.Specs(e.key) {
		t.Run(s.ID, func(t *testing.T) {
			contracttest.CheckExamples(t, s, contracttest.WithPrincipal(e.adminPrincipal()))
		})
	}
}

func TestIntegrationRoleListAndMembers(t *testing.T) {
	e, r := newRoleEnv(t)
	res, err := invokeSpec(t, roleSpec(t, r, e.key, "list"), e.adminPrincipal(), `{}`, "")
	if err != nil {
		t.Fatal(err)
	}
	roles := asMap(t, res.Value)["roles"].([]any)
	var got []string
	for _, x := range roles {
		m := x.(map[string]any)
		got = append(got, m["name"].(string)+":"+string(rune('0'+int(m["memberCount"].(float64)))))
	}
	// fixture：admin←D；sales←A；sales_manager←组 g；viewer←d3；big_deals←d1（含下级）
	if !slices.Equal(got, []string{"admin:1", "developer:0", "biz_admin:0", "sales:1", "sales_manager:1", "viewer:1", "big_deals:1"}) {
		t.Fatalf("%v", got)
	}
	if m := roles[0].(map[string]any); m["id"] != AdminRoleID || m["builtin"] != true || m["title"] != "应用负责人" {
		t.Fatalf("%v", m)
	}

	res, err = invokeSpec(t, roleSpec(t, r, e.key, "members"), e.adminPrincipal(), `{"role":"big_deals"}`, "")
	if err != nil {
		t.Fatal(err)
	}
	out := asMap(t, res.Value)
	ms := out["members"].([]any)
	if out["role"].(map[string]any)["id"] != roleBig || len(ms) != 1 {
		t.Fatalf("%v", out)
	}
	m := ms[0].(map[string]any)
	if m["subjectType"] != "department" || m["subjectId"] != e.depts["d1"].String() || m["displayName"] != "d1" ||
		m["includeSubDepartments"] != true {
		t.Fatalf("%v", m)
	}
	// 用户、用户组成员的显示名
	res, err = invokeSpec(t, roleSpec(t, r, e.key, "members"), e.adminPrincipal(), `{"role":"sales_manager"}`, "")
	if err != nil {
		t.Fatal(err)
	}
	if m := asMap(t, res.Value)["members"].([]any)[0].(map[string]any); m["subjectType"] != "group" || m["displayName"] != "sales-managers" {
		t.Fatalf("%v", m)
	}
	// 也接受角色稳定 ID；未知角色 → validation_failed
	if _, err := invokeSpec(t, roleSpec(t, r, e.key, "members"), e.adminPrincipal(), `{"role":"`+roleSales+`"}`, ""); err != nil {
		t.Fatal(err)
	}
	_, err = invokeSpec(t, roleSpec(t, r, e.key, "members"), e.adminPrincipal(), `{"role":"ghost"}`, "")
	if ce := contract.AsError(err); ce.Code != contract.CodeValidationFailed || ce.FieldErrors[0].Field != "role" {
		t.Fatalf("%v", err)
	}
}

// bind / unbind：写 role_binding、同事务审计、NOTIFY roles_changed（带应用 key）、本实例缓存失效、幂等重放。
func TestIntegrationRoleBindUnbind(t *testing.T) {
	e, r := newRoleEnv(t)
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, e.env.SuperuserDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, "LISTEN "+store.ChannelEvents); err != nil {
		t.Fatal(err)
	}
	v := e.users["V"]
	if s := e.subject(t, "V"); s.HasRole(roleSales) {
		t.Fatal("前提：V 没有 sales")
	}
	bind := roleSpec(t, r, e.key, "bind")
	args := `{"role":"sales","subjectType":"user","subjectId":"` + v.String() + `"}`
	res, err := invokeSpec(t, bind, e.adminPrincipal(), args, "k1")
	if err != nil {
		t.Fatal(err)
	}
	out := asMap(t, res.Value)
	if out["roleId"] != roleSales || out["created"] != true || out["includeSubDepartments"] != false || res.Replayed {
		t.Fatalf("%v", out)
	}
	// 本实例缓存立即失效（第 8.3 节）
	if s := e.subject(t, "V"); !s.HasRole(roleSales) {
		t.Fatalf("绑定后 V 的角色：%v", s.RoleIDs)
	}
	waitRolesChanged(t, conn, e.key)
	// 审计与业务同事务
	var n int
	var user uuid.UUID
	var summary []byte
	err = e.rwTx(t, store.SystemSession("it"), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) OVER (), user_id, result_summary FROM `+pgx.Identifier{e.names.SysSchema}.Sanitize()+
			`.audit WHERE capability_id = $1 AND chain_seq IS NOT NULL AND hash IS NOT NULL`, e.key+".role.bind").Scan(&n, &user, &summary)
	})
	if err != nil || n != 1 || user != e.users["D"] {
		t.Fatalf("审计：%d %v %v", n, user, err)
	}
	// 同一幂等键重放：返回保存的结果，不再写审计
	res, err = invokeSpec(t, bind, e.adminPrincipal(), args, "k1")
	if err != nil || !res.Replayed {
		t.Fatalf("重放：%+v %v", res, err)
	}
	// 同一幂等键、不同参数
	_, err = invokeSpec(t, bind, e.adminPrincipal(), `{"role":"viewer","subjectType":"user","subjectId":"`+v.String()+`"}`, "k1")
	if contract.AsError(err).Code != contract.CodeInvalidInput {
		t.Fatalf("%v", err)
	}
	// 再次绑定（无幂等键）：不重复，created = false
	res, err = invokeSpec(t, bind, e.adminPrincipal(), args, "")
	if err != nil || asMap(t, res.Value)["created"] != false {
		t.Fatalf("%v %v", res, err)
	}
	// 部门绑定可含下级部门；重新绑定可修改该标志
	dargs := `{"role":"viewer","subjectType":"department","subjectId":"` + e.depts["d1"].String() + `","includeSubDepartments":true}`
	if res, err := invokeSpec(t, bind, e.adminPrincipal(), dargs, ""); err != nil || asMap(t, res.Value)["includeSubDepartments"] != true {
		t.Fatalf("%v %v", res, err)
	}
	if s := e.subject(t, "A"); !s.HasRole(roleViewer) { // A 在 d2（d1 的下级）
		t.Fatalf("A：%v", s.RoleIDs)
	}

	unbind := roleSpec(t, r, e.key, "unbind")
	res, err = invokeSpec(t, unbind, e.adminPrincipal(), args, "")
	if err != nil || asMap(t, res.Value)["removed"] != true {
		t.Fatalf("%v %v", res, err)
	}
	if s := e.subject(t, "V"); s.HasRole(roleSales) {
		t.Fatal("解除后 V 仍有 sales")
	}
	waitRolesChanged(t, conn, e.key)
	res, err = invokeSpec(t, unbind, e.adminPrincipal(), args, "")
	if err != nil || asMap(t, res.Value)["removed"] != false {
		t.Fatalf("%v %v", res, err)
	}
}

func TestIntegrationRoleBindValidation(t *testing.T) {
	e, r := newRoleEnv(t)
	bind := roleSpec(t, r, e.key, "bind")
	cases := []struct {
		args, field string
	}{
		{`{"role":"ghost","subjectType":"user","subjectId":"` + e.users["V"].String() + `"}`, "role"},
		{`{"role":"sales","subjectType":"user","subjectId":"` + uuid.NewString() + `"}`, "subjectId"},
		{`{"role":"sales","subjectType":"group","subjectId":"` + e.users["V"].String() + `"}`, "subjectId"},
		{`{"role":"sales","subjectType":"department","subjectId":"` + uuid.NewString() + `"}`, "subjectId"},
		{`{"role":"sales","subjectType":"user","subjectId":"` + e.users["V"].String() + `","includeSubDepartments":true}`, "includeSubDepartments"},
	}
	for _, c := range cases {
		_, err := invokeSpec(t, bind, e.adminPrincipal(), c.args, "")
		ce := contract.AsError(err)
		if ce.Code != contract.CodeValidationFailed || len(ce.FieldErrors) != 1 || ce.FieldErrors[0].Field != c.field {
			t.Errorf("%s：%v", c.args, err)
		}
	}
	// 未知应用
	other := roleSpec(t, r, "nosuchapp", "bind")
	_, err := invokeSpec(t, other, e.adminPrincipal(), cases[0].args, "")
	if contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("%v", err)
	}
}

func waitRolesChanged(t *testing.T, conn *pgx.Conn, app string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			t.Fatal(errors.Join(errors.New("未收到 roles_changed"), err))
		}
		ev, err := store.DecodeEvent(n.Payload)
		if err != nil {
			t.Fatal(err)
		}
		if ev.Type == store.EventRolesChanged && ev.App == app {
			return
		}
	}
}

// 解除 rol_admin 绑定后应用不再有任何人具有 rol_admin 时拒绝（conflict，第 8.3 节）。
func TestIntegrationRoleUnbindLastAdmin(t *testing.T) {
	e, r := newRoleEnv(t)
	bind, unbind := roleSpec(t, r, e.key, "bind"), roleSpec(t, r, e.key, "unbind")
	p := e.adminPrincipal()
	dArgs := `{"role":"admin","subjectType":"user","subjectId":"` + e.users["D"].String() + `"}`
	// 唯一的 admin 绑定（用户 D）
	_, err := invokeSpec(t, unbind, p, dArgs, "")
	if ce := contract.AsError(err); err == nil || ce.Code != contract.CodeConflict || ce.Message == "" {
		t.Fatalf("%v", err)
	}
	// 没有成员的用户组绑定不算：仍拒绝
	empty := uuid.Must(uuid.NewV7())
	e.superuser(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.groups (id, name) VALUES ($1, 'empty')`, empty)
		return err
	})
	if _, err := invokeSpec(t, bind, p, `{"role":"admin","subjectType":"group","subjectId":"`+empty.String()+`"}`, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := invokeSpec(t, unbind, p, dArgs, ""); codeOf(err) != contract.CodeConflict {
		t.Fatalf("空用户组：%v", err)
	}
	// 经部门（含下级）仍有人具有 rol_admin：允许解除 D
	if _, err := invokeSpec(t, bind, p, `{"role":"admin","subjectType":"department","subjectId":"`+e.depts["d1"].String()+`","includeSubDepartments":true}`, ""); err != nil {
		t.Fatal(err)
	}
	if res, err := invokeSpec(t, unbind, p, dArgs, ""); err != nil || asMap(t, res.Value)["removed"] != true {
		t.Fatalf("%v %v", res, err)
	}
	// 现在部门绑定是唯一有效的：解除它被拒绝（D 已不是负责人，由经部门成为负责人的 M 操作）
	if _, err := invokeSpec(t, unbind, principalOf(e.users["M"]), `{"role":"admin","subjectType":"department","subjectId":"`+e.depts["d1"].String()+`"}`, ""); codeOf(err) != contract.CodeConflict {
		t.Fatalf("部门：%v", err)
	}
	// 解除非 admin 角色不受影响；解除不存在的 admin 绑定也不受影响
	if _, err := invokeSpec(t, unbind, principalOf(e.users["M"]), `{"role":"admin","subjectType":"user","subjectId":"`+e.users["V"].String()+`"}`, ""); err != nil {
		t.Fatal(err)
	}
}

func codeOf(err error) contract.Code {
	if err == nil {
		return ""
	}
	return contract.AsError(err).Code
}

func appChainDDL(t *testing.T, key string) []string {
	t.Helper()
	c, err := store.AppAuditChain(key)
	if err != nil {
		t.Fatal(err)
	}
	return c.DDL()
}

// 按部门授予的角色（ADR-071）：bind 须带 scopeDepartment；同一成员可在多个部门各绑定一次；members 返回部门与名称；
// unbind 按 scopeDepartment 区分；普通角色不接受 scopeDepartment；role.list 标出 scopedByDepartment。
func TestIntegrationRoleBindScoped(t *testing.T) {
	e, _ := newRoleEnv(t)
	a := deptApp()
	a.Key = e.key
	pol, err := Compile(CompileInput{App: a, Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	r := NewRoles(RolesOptions{DB: e.env.Runtime, Policies: fixedPolicies{pol}, Subjects: e.subs})
	bind, unbind := roleSpec(t, r, e.key, "bind"), roleSpec(t, r, e.key, "unbind")
	v, d1, d3 := e.users["V"].String(), e.depts["d1"].String(), e.depts["d3"].String()
	p := e.adminPrincipal()

	_, err = invokeSpec(t, bind, p, `{"role":"dept_mgr","subjectType":"user","subjectId":"`+v+`"}`, "")
	if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeValidationFailed || ce.FieldErrors[0].Field != "scopeDepartment" {
		t.Fatalf("缺少部门应报 scopeDepartment：%v", err)
	}
	_, err = invokeSpec(t, bind, p, `{"role":"sales","subjectType":"user","subjectId":"`+v+`","scopeDepartment":"`+d1+`"}`, "")
	if ce := contract.AsError(err); ce == nil || ce.FieldErrors[0].Field != "scopeDepartment" {
		t.Fatalf("普通角色不接受部门：%v", err)
	}
	_, err = invokeSpec(t, bind, p, `{"role":"dept_mgr","subjectType":"user","subjectId":"`+v+`","scopeDepartment":"`+uuid.NewString()+`"}`, "")
	if ce := contract.AsError(err); ce == nil || ce.FieldErrors[0].Field != "scopeDepartment" {
		t.Fatalf("部门不存在：%v", err)
	}
	res, err := invokeSpec(t, bind, p, `{"role":"dept_mgr","subjectType":"user","subjectId":"`+v+`","scopeDepartment":"`+d1+`","scopeIncludeChildren":true}`, "")
	if err != nil {
		t.Fatal(err)
	}
	if out := asMap(t, res.Value); out["created"] != true || out["scopeDepartment"] != d1 || out["scopeIncludeChildren"] != true {
		t.Fatalf("%v", out)
	}
	// 同一部门再次绑定只更新“含下级”；另一个部门新建
	res, err = invokeSpec(t, bind, p, `{"role":"dept_mgr","subjectType":"user","subjectId":"`+v+`","scopeDepartment":"`+d1+`"}`, "")
	if err != nil || asMap(t, res.Value)["created"] != false {
		t.Fatalf("%v %v", res, err)
	}
	if res, err = invokeSpec(t, bind, p, `{"role":"dept_mgr","subjectType":"user","subjectId":"`+v+`","scopeDepartment":"`+d3+`"}`, ""); err != nil ||
		asMap(t, res.Value)["created"] != true {
		t.Fatalf("%v %v", res, err)
	}
	s := e.subject(t, "V")
	got := slices.Clone(s.RoleDepts[roleDeptMgr])
	slices.Sort(got)
	want := []string{d1, d3}
	slices.Sort(want)
	if !s.HasRole(roleDeptMgr) || !slices.Equal(got, want) {
		t.Fatalf("V：%v %v", s.RoleIDs, s.RoleDepts)
	}
	res, err = invokeSpec(t, roleSpec(t, r, e.key, "members"), p, `{"role":"dept_mgr"}`, "")
	if err != nil {
		t.Fatal(err)
	}
	ms := asMap(t, res.Value)["members"].([]any)
	if len(ms) != 2 {
		t.Fatalf("members = %v", ms)
	}
	names := map[string]string{}
	for _, m := range ms {
		mm := m.(map[string]any)
		names[mm["scopeDepartmentId"].(string)] = mm["scopeDepartmentName"].(string)
		if mm["scopeDepartmentId"] == d1 && mm["scopeIncludeChildren"] != false {
			t.Fatalf("重新绑定应更新含下级：%v", mm)
		}
	}
	if names[d1] != "d1" || names[d3] != "d3" {
		t.Fatalf("部门名称：%v", names)
	}
	res, err = invokeSpec(t, roleSpec(t, r, e.key, "list"), p, `{}`, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range asMap(t, res.Value)["roles"].([]any) {
		m := it.(map[string]any)
		if (m["name"] == "dept_mgr") != (m["scopedByDepartment"] == true) {
			t.Fatalf("scopedByDepartment：%v", m)
		}
	}
	// 解除：不带部门时不会删到按部门的绑定
	if res, err = invokeSpec(t, unbind, p, `{"role":"dept_mgr","subjectType":"user","subjectId":"`+v+`"}`, ""); err != nil ||
		asMap(t, res.Value)["removed"] != false {
		t.Fatalf("%v %v", res, err)
	}
	if res, err = invokeSpec(t, unbind, p, `{"role":"dept_mgr","subjectType":"user","subjectId":"`+v+`","scopeDepartment":"`+d1+`"}`, ""); err != nil ||
		asMap(t, res.Value)["removed"] != true {
		t.Fatalf("%v %v", res, err)
	}
	if s := e.subject(t, "V"); !slices.Equal(s.RoleDepts[roleDeptMgr], []string{d3}) {
		t.Fatalf("解除 d1 后：%v", s.RoleDepts)
	}
}
