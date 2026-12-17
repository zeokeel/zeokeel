package authz

import (
	"slices"
	"strings"
	"testing"
)

const (
	roleSales   = "rol_01JF8Z6X3T8ZK4MNT9Q2W7E430"
	roleManager = "rol_01JF8Z6X3T8ZK4MNT9Q2W7E431"
	roleViewer  = "rol_01JF8Z6X3T8ZK4MNT9Q2W7E432"
	roleBig     = "rol_01JF8Z6X3T8ZK4MNT9Q2W7E433"
)

func compileFixture(t testing.TB) *Policy {
	t.Helper()
	p, err := Compile(CompileInput{App: crmApp("crm"), Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCompileRoles(t *testing.T) {
	p := compileFixture(t)
	if p.AppKey != "crm" || p.TimeZone != "Asia/Shanghai" {
		t.Fatalf("%q %q", p.AppKey, p.TimeZone)
	}
	admin, ok := p.Role(AdminRoleID)
	if !ok || !admin.Admin || admin.Name != "admin" || !admin.AllAppActions {
		t.Fatalf("内置 admin：%+v", admin)
	}
	cases := []struct {
		id, name   string
		appActions []string
		all        bool
	}{
		{roleSales, "sales", []string{"calc_forecast"}, false},
		{roleManager, "sales_manager", nil, false},
		{roleViewer, "viewer", nil, true},
		{roleBig, "big_deals", nil, false},
	}
	for _, c := range cases {
		r, ok := p.Role(c.id)
		if !ok || r.Name != c.name || r.Admin || r.AllAppActions != c.all || !slices.Equal(r.AppActions, c.appActions) {
			t.Errorf("%s：%+v", c.id, r)
		}
		if id, ok := p.RoleIDByName(c.name); !ok || id != c.id {
			t.Errorf("RoleIDByName(%s) = %s", c.name, id)
		}
	}
	if _, ok := p.Role("rol_nope"); ok {
		t.Fatal("未知角色")
	}
	if id, ok := p.RoleIDByName("admin"); !ok || id != AdminRoleID {
		t.Fatal("admin 名称")
	}
}

func TestCompileGrants(t *testing.T) {
	p := compileFixture(t)
	type want struct {
		role     string
		entry    int
		actions  []string // 授予的动作（抽样）
		denied   []string // 不授予的动作（抽样）
		scopes   []string
		deny     []string
		readOnly []string
		when     bool
	}
	cases := []struct {
		object string
		grants []want
	}{
		{"customer", []want{
			{AdminRoleID, -1, []string{"read", "delete", "anything"}, nil, []string{ScopeAll}, nil, nil, false},
			{BizAdminRoleID, -2, []string{"read", "export", "history", "print"}, []string{"update", "delete"}, []string{ScopeAll}, nil, nil, false},
			{roleSales, 0, []string{"read", "create", "update"}, []string{"delete", "assign"}, []string{ScopeOwner}, []string{"phone"}, nil, false},
			{roleSales, 2, []string{"read", "assign"}, []string{"update"}, []string{ScopeFilter}, nil, nil, false},
			{roleManager, 1, []string{"read"}, []string{"update"}, []string{ScopeDepartment}, nil, nil, false},
			{roleViewer, 0, []string{"read"}, []string{"create"}, []string{ScopeAll}, nil, nil, false},
		}},
		{"opportunity", []want{
			{AdminRoleID, -1, []string{"read", "win"}, nil, []string{ScopeAll}, nil, nil, false},
			{BizAdminRoleID, -2, []string{"read", "export"}, []string{"win", "update"}, []string{ScopeAll}, nil, nil, false},
			{roleSales, 1, []string{"read", "create", "update"}, []string{"win"}, []string{ScopeOwner}, nil, []string{"amount"}, false},
			{roleSales, 3, []string{"win", "lose"}, []string{"read"}, []string{ScopeOwner}, nil, nil, true},
			{roleManager, 0, []string{"read", "update", "delete"}, []string{"create"},
				[]string{ScopeSubordinates, ScopeCreatedByMe, ScopeField, ScopeField}, nil, nil, false},
			{roleViewer, 0, []string{"read"}, []string{"update"}, []string{ScopeAll}, nil, nil, false},
			{roleBig, 0, []string{"read", "update", "win", "share"}, nil, []string{ScopeFilter}, nil, nil, false},
		}},
	}
	for _, c := range cases {
		o, ok := p.Object(c.object)
		if !ok {
			t.Fatalf("对象 %s", c.object)
		}
		if len(o.Grants) != len(c.grants) {
			t.Fatalf("%s：%d 个条目，期望 %d", c.object, len(o.Grants), len(c.grants))
		}
		for i, w := range c.grants {
			g := o.Grants[i]
			if g.RoleID != w.role || g.Entry != w.entry {
				t.Errorf("%s[%d] = %s/%d", c.object, i, g.RoleID, g.Entry)
			}
			for _, a := range w.actions {
				if !g.Allows(a) {
					t.Errorf("%s[%d] 应授予 %s", c.object, i, a)
				}
			}
			for _, a := range w.denied {
				if g.Allows(a) {
					t.Errorf("%s[%d] 不应授予 %s", c.object, i, a)
				}
			}
			var scopes []string
			for _, r := range g.Rows {
				scopes = append(scopes, r.Scope)
			}
			if !slices.Equal(scopes, w.scopes) {
				t.Errorf("%s[%d] scopes = %v", c.object, i, scopes)
			}
			if !slices.Equal(sortedKeys(g.Deny), w.deny) || !slices.Equal(sortedKeys(g.ReadOnly), w.readOnly) {
				t.Errorf("%s[%d] deny=%v readOnly=%v", c.object, i, g.Deny, g.ReadOnly)
			}
			if (g.When != nil) != w.when {
				t.Errorf("%s[%d] when", c.object, i)
			}
		}
	}
}

func TestCompileObjectInfo(t *testing.T) {
	p := compileFixture(t)
	o, _ := p.Object("opportunity")
	if o.ID != "obj_01JF8Z6X3T8ZK4MNT9Q2W7E410" || o.Table != `"app_crm"."opportunity"` {
		t.Fatalf("%s %s", o.ID, o.Table)
	}
	if !slices.Equal(o.Fields, []string{"name", "amount", "discount", "sales", "members", "stage", "code"}) {
		t.Fatalf("Fields = %v", o.Fields)
	}
	// 永不可写：自动编号、状态机字段（第 8.8 节）
	for f, want := range map[string]bool{"code": true, "stage": true, "name": false, "amount": false} {
		if o.AlwaysReadOnly(f) != want {
			t.Errorf("AlwaysReadOnly(%s) != %v", f, want)
		}
	}
	if !slices.Equal(o.TransitionRoles("lose"), []string{"sales_manager"}) || o.TransitionRoles("win") != nil {
		t.Fatal("流转 roles")
	}
	if !o.IsTransition("win") || o.IsTransition("read") {
		t.Fatal("IsTransition")
	}
	if _, ok := p.Object("nope"); ok {
		t.Fatal("未知对象")
	}
	if !slices.Equal(p.ObjectNames(), []string{"customer", "opportunity"}) {
		t.Fatal(p.ObjectNames())
	}
	if !p.IsAppAction("calc_forecast") || p.IsAppAction("query") {
		t.Fatal("IsAppAction")
	}
}

// 字段级规则与范围的编译错误（DSL 校验之外的防御）。
func TestCompileErrors(t *testing.T) {
	cases := []struct {
		name string
		edit func(r *RoleInput)
		msg  string
	}{
		{"未知 scope", func(r *RoleInput) { r.Permissions[0].Rows = []RowInput{{Scope: "team"}} }, "team"},
		{"field 非人员字段", func(r *RoleInput) {
			r.Permissions[2].Rows = []RowInput{{Scope: "field", Field: "name"}}
		}, "user 或 multiuser"},
		{"filter 不可翻译", func(r *RoleInput) {
			r.Permissions[0].Rows = []RowInput{{Filter: "self.name.matches('^a')"}}
		}, "customer"},
		{"filter 语法错误", func(r *RoleInput) { r.Permissions[0].Rows = []RowInput{{Filter: "self.name =="}} }, "filter"},
		{"when 错误", func(r *RoleInput) { r.Permissions[3].When = "self.nope > 1" }, "when"},
		{"read 上的 when", func(r *RoleInput) { r.Permissions[0].When = "true" }, "read"},
		{"未知对象", func(r *RoleInput) { r.Permissions[0].Objects = []string{"ghost"} }, "ghost"},
		{"保留角色名", func(r *RoleInput) { r.Name = "admin" }, "admin"},
		{"保留角色 ID", func(r *RoleInput) { r.ID = AdminRoleID }, "rol_admin"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := crmApp("crm")
			c.edit(a.role("sales"))
			_, err := Compile(CompileInput{App: a, Engine: testEngine})
			if err == nil || !strings.Contains(err.Error(), c.msg) {
				t.Fatalf("err = %v，期望包含 %q", err, c.msg)
			}
		})
	}
	if _, err := Compile(CompileInput{App: crmApp("crm")}); err == nil {
		t.Fatal("缺少 Engine 应报错")
	}
	if _, err := Compile(CompileInput{App: crmApp("Bad-Key"), Engine: testEngine}); err == nil {
		t.Fatal("非法应用 key 应报错")
	}
}

// 省略 rows 表示 [{scope: all}]；"*" 对象展开到全部对象，字段名按对象过滤。
func TestCompileDefaultsAndWildcard(t *testing.T) {
	a := crmApp("crm")
	a.role("viewer").Permissions[0].Deny = []string{"phone"}
	p, err := Compile(CompileInput{App: a, Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := p.Object("customer")
	o, _ := p.Object("opportunity")
	gc, go_ := c.Grants[len(c.Grants)-1], o.Grants[5]
	if gc.RoleID != roleViewer || go_.RoleID != roleViewer {
		t.Fatal("顺序")
	}
	if !gc.Deny["phone"] || len(go_.Deny) != 0 {
		t.Fatalf("customer deny=%v opportunity deny=%v", gc.Deny, go_.Deny)
	}
	if len(gc.Rows) != 1 || gc.Rows[0].Scope != ScopeAll {
		t.Fatal("默认 rows")
	}
}

func TestObjectRecord(t *testing.T) {
	p := compileFixture(t)
	o, _ := p.Object("opportunity")
	r := o.Record()
	if r.Name != "opportunity" || len(r.Fields) != len(o.Fields)+9 {
		t.Fatalf("%+v", r)
	}
	if !o.HasField("members") || o.HasField("owner_id") || !o.IsAction("recalc") || o.IsAction("win") {
		t.Fatal("HasField / IsAction")
	}
}

func TestCompileObjectErrors(t *testing.T) {
	cases := []struct {
		name string
		edit func(a *AppInput)
		msg  string
	}{
		{"稳定 ID 不合法", func(a *AppInput) { a.Objects[0].ID = "obj_short" }, "obj_short"},
		{"对象重复", func(a *AppInput) { a.Objects[1].Name = "customer" }, "重复"},
		{"时区不合法", func(a *AppInput) { a.TimeZone = "Mars/Base" }, "Mars/Base"},
		{"角色 ID 重复", func(a *AppInput) { a.Roles[1].ID = a.Roles[0].ID }, "重复"},
		{"角色缺少 ID", func(a *AppInput) { a.Roles[1].ID = "" }, "稳定 ID"},
		{"scope 与 filter 同时出现", func(a *AppInput) { a.Roles[0].Permissions[0].Rows = []RowInput{{Scope: "owner", Filter: "true"}} }, "二选一"},
		{"缺少 scope", func(a *AppInput) { a.Roles[0].Permissions[0].Rows = []RowInput{{}} }, "缺少"},
		{"字段权限引用不存在的字段", func(a *AppInput) { a.Roles[0].Permissions[0].Deny = []string{"ghost"} }, "ghost"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := crmApp("crm")
			c.edit(&a)
			_, err := Compile(CompileInput{App: a, Engine: testEngine})
			if err == nil || !strings.Contains(err.Error(), c.msg) {
				t.Fatalf("err = %v，期望包含 %q", err, c.msg)
			}
		})
	}
	// 空时区为 UTC
	a := crmApp("crm")
	a.TimeZone = ""
	p, err := Compile(CompileInput{App: a, Engine: testEngine})
	if err != nil || p.TimeZone != "UTC" {
		t.Fatal(p, err)
	}
}
