package authz

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func subj(roles ...string) Subject {
	return Subject{UserID: userA, RoleIDs: roles, DeptIDs: []string{deptA}}
}

// 能力级：存在授予该动作的条目（第 10.5 节第 ⑤ 步）。
func TestAllowed(t *testing.T) {
	p := compileFixture(t)
	cases := []struct {
		roles  []string
		object string
		action string
		want   bool
	}{
		{[]string{AdminRoleID}, "opportunity", "delete", true},
		{[]string{AdminRoleID}, "opportunity", "whatever", true},
		{[]string{roleSales}, "opportunity", "read", true},
		{[]string{roleSales}, "opportunity", "delete", false},
		{[]string{roleSales}, "opportunity", "win", true},
		{[]string{roleSales}, "customer", "assign", true},
		{[]string{roleSales}, "customer", "win", false},
		{[]string{roleViewer}, "customer", "read", true},
		{[]string{roleViewer}, "customer", "create", false},
		{[]string{roleBig}, "opportunity", "share", true},
		{[]string{roleBig}, "customer", "read", false},
		{nil, "customer", "read", false},
		{[]string{roleSales}, "ghost", "read", false},
	}
	for _, c := range cases {
		if got := p.Allowed(subj(c.roles...), c.object, c.action); got != c.want {
			t.Errorf("%v %s.%s = %v", c.roles, c.object, c.action, got)
		}
	}
}

// 应用级 Action 按 appActions 授权（第 8.4 节）。
func TestAppActionAllowed(t *testing.T) {
	p := compileFixture(t)
	cases := []struct {
		roles []string
		name  string
		want  bool
	}{
		{[]string{roleSales}, "calc_forecast", true},
		{[]string{roleManager}, "calc_forecast", false},
		{[]string{roleViewer}, "calc_forecast", true},
		{[]string{AdminRoleID}, "calc_forecast", true},
		{[]string{roleViewer}, "not_an_action", false},
		{nil, "calc_forecast", false},
	}
	for _, c := range cases {
		if got := p.AppActionAllowed(subj(c.roles...), c.name); got != c.want {
			t.Errorf("%v %s = %v", c.roles, c.name, got)
		}
	}
}

// 字段读规则（第 8.8 节读规则第 2–4 条）。
func TestReadPlanFields(t *testing.T) {
	p := compileFixture(t)
	rp, err := p.ReadPlan(subj(roleSales), "customer", "t", 0)
	if err != nil {
		t.Fatal(err)
	}
	if rp.Where != `((t."owner_id" = $1::uuid) OR ((t.owner_id IS NULL)) OR `+strings.ReplaceAll(shareBind(1, 2), "obj_01JF8Z6X3T8ZK4MNT9Q2W7E410", "obj_01JF8Z6X3T8ZK4MNT9Q2W7E401")+`)` || len(rp.Args) != 2 {
		t.Fatalf("Where = %s", rp.Where)
	}
	if rp.Fields["name"].Mode != FieldPlain || rp.Fields["level"].Mode != FieldPlain {
		t.Fatal("未 deny 的字段直接投影")
	}
	ph := rp.Fields["phone"]
	if ph.Mode != FieldConditional || !strings.HasPrefix(ph.Cond, `coalesce((((t.owner_id IS NULL)) OR EXISTS`) || !strings.HasSuffix(ph.Cond, `, false)`) {
		t.Fatalf("phone：%+v", ph)
	}
	if rp.Filterable("phone") || !rp.Filterable("name") || !rp.Filterable("owner_id") || rp.Filterable("ghost") {
		t.Fatal("Filterable")
	}
	// viewer 的条目不 deny phone：投影不受限，但过滤仍按 "所有条目都未 deny" 判定
	rp, _ = p.ReadPlan(subj(roleSales, roleViewer), "customer", "t", 0)
	if rp.Where != "true" || rp.Fields["phone"].Mode != FieldPlain || rp.Filterable("phone") {
		t.Fatalf("%+v", rp.Fields["phone"])
	}
	// 没有 read 条目：全部不可读
	rp, _ = p.ReadPlan(subj(roleBig), "customer", "t", 0)
	if rp.Where != "false" || rp.Fields["name"].Mode != FieldHidden || rp.Filterable("name") {
		t.Fatal("无条目")
	}
	// 所有条目都 deny：不可读（共享记录取 deny 的交集，同样不可读）
	a := crmApp("crm")
	a.role("sales").Permissions[2].Deny = []string{"phone"}
	p2, err := Compile(CompileInput{App: a, Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	rp, _ = p2.ReadPlan(subj(roleSales), "customer", "t", 0)
	if rp.Fields["phone"].Mode != FieldHidden {
		t.Fatalf("%+v", rp.Fields["phone"])
	}
	if _, err := p.ReadPlan(subj(roleSales), "ghost", "t", 0); err == nil {
		t.Fatal("未知对象")
	}
}

func TestActionCheckColumns(t *testing.T) {
	p := compileFixture(t)
	c, err := p.ActionCheck(subj(roleSales, roleManager), "opportunity", "update", "t", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Grants) != 2 || len(c.Columns) != 2 || c.Columns[0] != `coalesce((t."owner_id" = $3::uuid), false)` ||
		!strings.HasPrefix(c.Columns[1], `coalesce((t."owner_id" IN (SELECT uc.descendant_id`) || len(c.Args) != 1 {
		t.Fatalf("%+v", c)
	}
	c, _ = p.ActionCheck(subj(AdminRoleID), "opportunity", "lose", "t", 0)
	if len(c.Columns) != 1 || c.Columns[0] != "true" {
		t.Fatalf("%+v", c)
	}
	c, _ = p.ActionCheck(subj(roleViewer), "opportunity", "update", "t", 0)
	if len(c.Grants) != 0 {
		t.Fatal("viewer 无 update 条目")
	}
	if _, err := p.ActionCheck(subj(roleSales), "ghost", "update", "t", 0); err == nil {
		t.Fatal("未知对象")
	}
}

// 写规则（第 8.8 节写规则第 1–3 条、第 8.7 节 when 与 transitions[].roles）。
func TestDecideWrite(t *testing.T) {
	p := compileFixture(t)
	ctx := context.Background()
	rec := func(discount string) map[string]any {
		m := map[string]any{"name": "x", "owner_id": userA}
		if discount != "" {
			m["discount"] = discount
		}
		return m
	}
	cases := []struct {
		name     string
		roles    []string
		action   string
		flags    func(n int) []bool
		self     map[string]any
		shared   bool
		allowed  bool
		writable []string
	}{
		{"销售更新自己的", []string{roleSales}, "update", allTrue, rec(""), false, true, []string{"discount", "members", "name", "sales"}},
		{"不在行范围内", []string{roleSales}, "update", allFalse, rec(""), false, false, nil},
		{"无 update 条目", []string{roleViewer}, "update", allTrue, rec(""), false, false, nil},
		{"edit 共享", []string{roleSales}, "update", allFalse, rec(""), true, true, []string{"discount", "members", "name", "sales"}},
		{"edit 共享但没有 read 条目", []string{"rol_other"}, "update", allFalse, rec(""), true, false, nil},
		{"edit 共享不授予 delete", []string{roleSales}, "delete", allFalse, rec(""), true, false, nil},
		{"when 满足", []string{roleSales}, "win", allTrue, rec("0.1"), false, true, nil},
		{"when 无折扣", []string{roleSales}, "win", allTrue, rec(""), false, true, nil},
		{"when 不满足", []string{roleSales}, "win", allTrue, rec("0.5"), false, false, nil},
		{"when 借助 hasRole", []string{roleSales, roleManager}, "win", allTrue, rec("0.5"), false, true, nil},
		{"流转 roles 不满足", []string{roleSales}, "lose", allTrue, rec("0.1"), false, false, nil},
		{"流转 roles 满足", []string{roleSales, roleManager}, "lose", allTrue, rec("0.1"), false, true, nil},
		{"admin 不受 roles 限制", []string{AdminRoleID}, "lose", allTrue, rec("0.9"), false, true, nil},
		{"大单角色全部动作", []string{roleBig}, "update", allTrue, rec(""), false, true,
			[]string{"amount", "discount", "members", "name", "sales"}},
		{"多个条目取并集", []string{roleSales, roleManager}, "update", func(n int) []bool { return []bool{false, true} }, rec(""), false, true,
			[]string{"amount", "discount", "members", "name", "sales"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := subj(c.roles...)
			chk, err := p.ActionCheck(s, "opportunity", c.action, "t", 0)
			if err != nil {
				t.Fatal(err)
			}
			d, err := p.DecideWrite(ctx, chk, WriteInput{Subject: s, Flags: c.flags(len(chk.Grants)), Self: c.self, EditShared: c.shared})
			if err != nil {
				t.Fatal(err)
			}
			if d.Allowed != c.allowed {
				t.Fatalf("Allowed = %v", d.Allowed)
			}
			if c.writable != nil && !slices.Equal(sortedKeys(d.Writable), c.writable) {
				t.Fatalf("Writable = %v", sortedKeys(d.Writable))
			}
		})
	}
	chk, _ := p.ActionCheck(subj(roleSales), "opportunity", "update", "t", 0)
	if _, err := p.DecideWrite(ctx, chk, WriteInput{Subject: subj(roleSales), Flags: nil}); err == nil {
		t.Fatal("Flags 数量不符应报错")
	}
	// when 求值出错视为不满足（第 5.15.1 节）：discount 类型错误
	chk, _ = p.ActionCheck(subj(roleSales), "opportunity", "win", "t", 0)
	d, err := p.DecideWrite(ctx, chk, WriteInput{Subject: subj(roleSales), Flags: []bool{true}, Self: map[string]any{"discount": map[string]any{}}})
	if err != nil || d.Allowed {
		t.Fatal(d, err)
	}
}

func allTrue(n int) []bool {
	out := make([]bool, n)
	for i := range out {
		out[i] = true
	}
	return out
}

func allFalse(n int) []bool { return make([]bool, n) }

// create：存在授予 create 的条目且 when 为真；可写字段为并集（第 8.8 节写规则第 4 条）。
func TestDecideCreate(t *testing.T) {
	p := compileFixture(t)
	ctx := context.Background()
	d, err := p.DecideCreate(ctx, "opportunity", WriteInput{Subject: subj(roleSales), Self: map[string]any{"name": "n"}})
	if err != nil || !d.Allowed || !slices.Equal(sortedKeys(d.Writable), []string{"discount", "members", "name", "sales"}) {
		t.Fatal(d, err)
	}
	d, _ = p.DecideCreate(ctx, "opportunity", WriteInput{Subject: subj(roleViewer)})
	if d.Allowed || len(d.Writable) != 0 {
		t.Fatal("viewer 不能新建")
	}
	d, _ = p.DecideCreate(ctx, "customer", WriteInput{Subject: subj(AdminRoleID)})
	if !d.Allowed || !slices.Equal(sortedKeys(d.Writable), []string{"level", "name", "phone"}) {
		t.Fatal(d)
	}
	// create 条目带 when
	a := crmApp("crm")
	a.role("sales").Permissions[0].Actions = []string{"create"}
	a.role("sales").Permissions[0].When = "self.name.startsWith('VIP')"
	p2, err := Compile(CompileInput{App: a, Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"VIP 客户": true, "普通": false} {
		d, _ := p2.DecideCreate(ctx, "customer", WriteInput{Subject: subj(roleSales), Self: map[string]any{"name": name}})
		if d.Allowed != want {
			t.Errorf("%s：%v", name, d.Allowed)
		}
	}
	if _, err := p.DecideCreate(ctx, "ghost", WriteInput{Subject: subj(roleSales)}); err == nil {
		t.Fatal("未知对象")
	}
}

// edit 级共享谓词（第 8.9 节）：写入管道第 2 步投影，判定 update 是否可经共享执行。
func TestEditSharePredicate(t *testing.T) {
	p := compileFixture(t)
	f, err := p.EditSharePredicate(subj(roleSales), "opportunity", "t", 1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(f.SQL, `EXISTS (SELECT 1 FROM "app_crm_sys".record_share s WHERE s.object_id = 'obj_01JF8Z6X3T8ZK4MNT9Q2W7E410' AND s.record_id = t."id" AND s.level = 'edit' AND`) ||
		!strings.Contains(f.SQL, "$2::uuid") || len(f.Args) != 2 {
		t.Fatal(f)
	}
}
