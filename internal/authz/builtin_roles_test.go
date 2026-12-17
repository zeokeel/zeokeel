package authz

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 第 8.3.1 节（ADR-227）：每个应用编译出三个内置角色，依次为负责人、开发者、业务管理员，其后按 DSL 顺序。
func TestCompileBuiltinRoles(t *testing.T) {
	p := compileFixture(t)
	var got []string
	for _, r := range p.Roles() {
		got = append(got, r.ID+"/"+r.Name+"/"+r.Title+"/"+r.Level)
	}
	want := []string{
		"rol_admin/admin/应用负责人/owner",
		"rol_developer/developer/应用开发者/developer",
		"rol_biz_admin/biz_admin/业务管理员/biz_admin",
		roleSales + "/sales//business",
	}
	if len(got) < 4 || !slices.Equal(got[:4], want) {
		t.Fatalf("%v", got)
	}
	for _, id := range []string{AdminRoleID, DeveloperRoleID, BizAdminRoleID} {
		r, ok := p.Role(id)
		if !ok || !r.Builtin {
			t.Fatalf("%s 应为内置角色：%+v", id, r)
		}
	}
	if r, _ := p.Role(roleSales); r.Builtin {
		t.Fatal("DSL 角色不是内置角色")
	}
	for name, id := range map[string]string{"admin": AdminRoleID, "developer": DeveloperRoleID, "biz_admin": BizAdminRoleID} {
		if got, ok := p.RoleIDByName(name); !ok || got != id {
			t.Fatalf("%s → %s %v", name, got, ok)
		}
	}
}

// ADR-228：DSL 中同名角色 developer / biz_admin 按名称引用时优先解析为 DSL 角色；内置角色仍按 ID 存在。
func TestCompileReservedNameDSLWins(t *testing.T) {
	app := crmApp("crm")
	app.Roles = append(app.Roles, RoleInput{Name: "developer", ID: "rol_01JF8Z6X3T8ZK4MNT9Q2W7E4D1", Title: "研发"})
	p, err := Compile(CompileInput{App: app, Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	if id, _ := p.RoleIDByName("developer"); id != "rol_01JF8Z6X3T8ZK4MNT9Q2W7E4D1" {
		t.Fatalf("名称应解析为 DSL 角色：%s", id)
	}
	if _, ok := p.Role(DeveloperRoleID); !ok {
		t.Fatal("内置开发者仍存在")
	}
	// CEL user.roles：被 DSL 同名角色遮蔽的内置角色不贡献名称（hasRole('developer') 指 DSL 角色）
	names := p.RoleNames([]string{DeveloperRoleID, BizAdminRoleID})
	if !slices.Equal(names, []string{"biz_admin"}) {
		t.Fatalf("%v", names)
	}
	names = p.RoleNames([]string{"rol_01JF8Z6X3T8ZK4MNT9Q2W7E4D1", AdminRoleID})
	if !slices.Equal(names, []string{"developer", "admin"}) {
		t.Fatalf("%v", names)
	}
}

// 保留 ID 不能被 DSL 使用。
func TestCompileReservedBuiltinIDs(t *testing.T) {
	for _, id := range []string{DeveloperRoleID, BizAdminRoleID} {
		app := crmApp("crm")
		app.Roles = append(app.Roles, RoleInput{Name: "x", ID: id})
		if _, err := Compile(CompileInput{App: app, Engine: testEngine}); err == nil || !strings.Contains(err.Error(), id) {
			t.Fatalf("%s：%v", id, err)
		}
	}
}

// 业务管理员：每个对象一条内置只读条目（Entry = -2；read、export、history、print，rows: all），开发者没有条目。
func TestBizAdminGrants(t *testing.T) {
	p := compileFixture(t)
	for _, name := range p.ObjectNames() {
		o, _ := p.Object(name)
		var biz []*Grant
		for _, g := range o.Grants {
			if g.RoleID == BizAdminRoleID {
				biz = append(biz, g)
			}
			if g.RoleID == DeveloperRoleID {
				t.Fatalf("%s：开发者不应有条目", name)
			}
		}
		if len(biz) != 1 || biz[0].Entry != -2 || len(biz[0].Rows) != 1 || biz[0].Rows[0].Scope != ScopeAll {
			t.Fatalf("%s：%+v", name, biz)
		}
		g := biz[0]
		for _, a := range []string{ActionRead, ActionExport, ActionHistory, "print"} {
			if !g.Allows(a) {
				t.Errorf("%s 应允许 %s", name, a)
			}
		}
		for _, a := range []string{ActionCreate, ActionUpdate, ActionDelete, ActionRestore, ActionAssign, ActionShare, "win", "recalc"} {
			if g.Allows(a) {
				t.Errorf("%s 不应允许 %s", name, a)
			}
		}
	}
	biz := Subject{UserID: userA, RoleIDs: []string{BizAdminRoleID}}
	rp, err := p.ReadPlan(biz, "customer", "t", 0)
	if err != nil || rp.Where != "true" || rp.Fields["phone"].Mode != FieldPlain {
		t.Fatalf("业务管理员读全部行、全部字段：%+v %v", rp, err)
	}
	for _, a := range []string{ActionUpdate, ActionDelete, ActionCreate, "win"} {
		if p.Allowed(biz, "opportunity", a) {
			t.Errorf("业务管理员不能 %s", a)
		}
	}
	// 写按业务角色：业务管理员 + sales 可以 update 本人负责的
	c, err := p.ActionCheck(Subject{UserID: userA, RoleIDs: []string{BizAdminRoleID, roleSales}}, "opportunity", ActionUpdate, "t", 0)
	if err != nil || len(c.Grants) != 1 || c.Grants[0].RoleID != roleSales {
		t.Fatalf("%+v %v", c, err)
	}
	dev := Subject{UserID: userA, RoleIDs: []string{DeveloperRoleID}}
	if rp, err := p.ReadPlan(dev, "customer", "t", 0); err != nil || rp.Where != "false" {
		t.Fatalf("开发者没有正式版数据：%+v %v", rp, err)
	}
}

// 组成明细的条目由父对象派生（ADR-060）：业务管理员在明细上同样只读。
func TestBizAdminCompositionChild(t *testing.T) {
	p := compileOrder(t, orderApp())
	biz := Subject{UserID: userA, RoleIDs: []string{BizAdminRoleID}}
	if !p.Allowed(biz, "order_line", ActionRead) || p.Allowed(biz, "order_line", ActionCreate) || p.Allowed(biz, "order_line", ActionUpdate) {
		t.Fatal("明细：业务管理员只读")
	}
	f, err := p.ReadPredicate(biz, "order_line", "t", 0)
	if err != nil || !strings.Contains(f.SQL, "AND true)") {
		t.Fatalf("%s %v", f.SQL, err)
	}
}

// 物理编译不变（ADR-240）：RLS 策略中不出现 rol_biz_admin / rol_developer。
func TestBuiltinRolesNotInRLS(t *testing.T) {
	for _, p := range []*Policy{compileFixture(t), compileOrder(t, orderApp())} {
		all, err := p.TablePolicies()
		if err != nil {
			t.Fatal(err)
		}
		for _, tp := range all {
			if strings.Contains(tp.Using, BizAdminRoleID) || strings.Contains(tp.Using, DeveloperRoleID) {
				t.Fatalf("%s：%s", tp.Object, tp.Using)
			}
		}
	}
}

// 第 8.3.1 节能力矩阵。
func TestCapabilityAllowedBuiltinMatrix(t *testing.T) {
	p := compileFixture(t)
	owner, dev, biz := []string{AdminRoleID}, []string{DeveloperRoleID}, []string{BizAdminRoleID}
	sales := []string{roleSales}
	type c struct {
		id                     string
		owner, dev, biz, sales bool
	}
	for _, tc := range []c{
		{"crm.dsl.get", true, true, false, false},
		{"crm.dsl.publish", true, true, false, false},
		{"crm.dsl.adopt", true, true, false, false},
		{"crm.migration.list", true, true, false, false},
		{"crm.trash.list", true, true, false, false},
		{"crm.secret.list", true, true, false, false},
		{"crm.sql.query", true, true, false, false},
		{"crm.inbound.list", true, true, false, false},
		{"crm.testenv.get", true, true, false, false},
		{"crm.testenv.reset", true, true, false, false},
		{"crm.role.list", true, true, true, false},
		{"crm.role.members", true, true, true, false},
		{"crm.role.explain", true, true, true, false},
		{"crm.role.impact", true, true, true, false},
		{"crm.role.bind", true, false, true, false},
		{"crm.role.unbind", true, false, true, false},
		{"crm.flow.list", true, true, true, false},
		{"crm.flow.get", true, true, true, false},
		{"crm.flow.cancel", true, false, true, false},
		{"crm.approval.reassign", true, false, true, false},
		{"crm.approval.list_instances", true, true, true, true},
		{"crm.bi.credentials.reset", true, false, true, false},
		{"crm.job.get", true, true, true, true},
		{"crm.comment.delete", true, true, true, true},
		{"crm.customer.query", true, false, true, true},
		{"crm.customer.export", true, false, true, false},
		{"crm.customer.history", true, false, true, false},
		{"crm.customer.print", true, false, true, true},
		{"crm.customer.update", true, false, false, true},
		{"crm.opportunity.win", true, false, false, true},
		{"crm.calc_forecast", true, false, false, true},
		{"crm.ui.manifest", true, true, true, true},
		{"crm.unknown.thing", true, false, false, false},
	} {
		for _, x := range []struct {
			roles []string
			want  bool
		}{{owner, tc.owner}, {dev, tc.dev}, {biz, tc.biz}, {sales, tc.sales}} {
			if got := p.CapabilityAllowed(Subject{UserID: userA, RoleIDs: x.roles}, tc.id); got != x.want {
				t.Errorf("%s %v = %v，期望 %v", tc.id, x.roles, got, x.want)
			}
		}
	}
}

// 流转 roles 只对负责人豁免（8.3.1）。
func TestTransitionRolesOnlyOwnerExempt(t *testing.T) {
	p := compileFixture(t)
	o, _ := p.Object("opportunity")
	if !p.transitionRolesOK(o, "lose", Subject{RoleIDs: []string{AdminRoleID}}) {
		t.Fatal("负责人不受限")
	}
	for _, id := range []string{BizAdminRoleID, DeveloperRoleID} {
		if p.transitionRolesOK(o, "lose", Subject{RoleIDs: []string{id}}) {
			t.Fatalf("%s 不应豁免", id)
		}
	}
}

// Subject 的内置角色判断与会话变量映射（ADR-240）。
func TestSubjectBuiltinHelpersAndSession(t *testing.T) {
	owner := Subject{UserID: userA, RoleIDs: []string{AdminRoleID}}
	dev := Subject{UserID: userA, RoleIDs: []string{DeveloperRoleID}}
	biz := Subject{UserID: userA, RoleIDs: []string{roleSales, BizAdminRoleID}}
	if !owner.IsOwner() || !owner.CanDevelop() || !owner.CanManage() || owner.IsBizAdmin() {
		t.Fatal("owner")
	}
	if dev.IsOwner() || !dev.CanDevelop() || dev.CanManage() || dev.IsBizAdmin() {
		t.Fatal("developer")
	}
	if biz.IsOwner() || biz.CanDevelop() || !biz.CanManage() || !biz.IsBizAdmin() {
		t.Fatal("biz_admin")
	}
	if s := SessionFor(biz, "r"); !slices.Equal(s.RoleIDs, []string{roleSales, BizAdminRoleID, AdminRoleID}) {
		t.Fatalf("业务管理员的会话角色额外含 rol_admin：%v", s.RoleIDs)
	}
	if !slices.Equal(biz.RoleIDs, []string{roleSales, BizAdminRoleID}) {
		t.Fatal("SessionFor 不能修改 Subject")
	}
	if s := SessionFor(dev, "r"); !slices.Equal(s.RoleIDs, []string{DeveloperRoleID}) {
		t.Fatalf("开发者不影响会话角色：%v", s.RoleIDs)
	}
	if s := SessionFor(Subject{UserID: userA, RoleIDs: []string{AdminRoleID, BizAdminRoleID}}, ""); !slices.Equal(s.RoleIDs, []string{AdminRoleID, BizAdminRoleID}) {
		t.Fatalf("已有 rol_admin 时不重复：%v", s.RoleIDs)
	}
	if got := store.SessionRoleIDs([]string{BizAdminRoleID}); !slices.Equal(got, []string{BizAdminRoleID, AdminRoleID}) {
		t.Fatal(got)
	}
}

// 第 6.20.6 节：正式版开发者在测试环境中隐式为 rol_admin；业务管理员不带入。
func TestSubjectsTestEnvImplicitAdminFromDeveloper(t *testing.T) {
	ctx := context.Background()
	dev, biz := uuid.New(), uuid.New()
	s := NewSubjects(nil, SubjectsOptions{Now: func() time.Time { return time.Unix(1000, 0) }})
	s.load = func(_ context.Context, app string, u uuid.UUID) (Subject, error) {
		sub := Subject{UserID: u.String(), RoleIDs: []string{}, DeptIDs: []string{}}
		if app == "crm" && u == dev {
			sub.RoleIDs = []string{DeveloperRoleID}
		}
		if app == "crm" && u == biz {
			sub.RoleIDs = []string{BizAdminRoleID}
		}
		return sub, nil
	}
	if got, _ := s.Subject(ctx, "crm@test", dev); !slices.Equal(got.RoleIDs, []string{AdminRoleID}) {
		t.Fatalf("开发者在测试版隐式为负责人：%v", got.RoleIDs)
	}
	if got, _ := s.Subject(ctx, "crm@test", biz); len(got.RoleIDs) != 0 {
		t.Fatalf("业务管理员不带入测试版：%v", got.RoleIDs)
	}
	// 以角色视角试用同样对开发者开放（测试版中隐式 rol_admin）
	sub, _ := s.Subject(ctx, "crm@test", dev)
	pol := compileFixture(t)
	if _, err := ActAs(sub, &contract.Principal{UserID: dev, Env: contract.EnvTest, ActAs: "sales"}, pol); err != nil {
		t.Fatal(err)
	}
}

// role.list 的 summary：内置角色固定文案，业务角色按条目概括。
func TestRoleSummary(t *testing.T) {
	app := crmApp("crm")
	app.Objects[0].Title = "客户"
	app.Objects[1].Title = "商机"
	p, err := Compile(CompileInput{App: app, Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	sum := func(id string) string {
		r, _ := p.Role(id)
		return p.RoleSummary(r)
	}
	if s := sum(AdminRoleID); !strings.Contains(s, "修改应用结构") || !strings.Contains(s, "全部数据") {
		t.Fatal(s)
	}
	if s := sum(DeveloperRoleID); !strings.Contains(s, "应用结构") || !strings.Contains(s, "不含正式版业务数据") {
		t.Fatal(s)
	}
	if s := sum(BizAdminRoleID); !strings.Contains(s, "成员") || !strings.Contains(s, "只读") {
		t.Fatal(s)
	}
	if s := sum(roleSales); !strings.HasPrefix(s, "可查看、新建、修改本人负责的客户") {
		t.Fatal(s)
	}
	if s := sum(roleViewer); s != "可查看全部客户、商机" {
		t.Fatal(s)
	}
	app.Roles = append(app.Roles, RoleInput{Name: "empty", ID: "rol_01JF8Z6X3T8ZK4MNT9Q2W7E4E1"})
	p, _ = Compile(CompileInput{App: app, Engine: testEngine})
	r, _ := p.Role("rol_01JF8Z6X3T8ZK4MNT9Q2W7E4E1")
	if s := p.RoleSummary(r); s != "没有数据权限" {
		t.Fatal(s)
	}
}

// Default：DSL 默认业务角色（ADR-231）。
func TestCompileDefaultRole(t *testing.T) {
	app := crmApp("crm")
	app.role("viewer").Default = true
	p, err := Compile(CompileInput{App: app, Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := p.Role(roleViewer); !r.Default {
		t.Fatal("viewer 应为默认角色")
	}
	if r, _ := p.Role(roleSales); r.Default {
		t.Fatal("sales 不是默认角色")
	}
}
