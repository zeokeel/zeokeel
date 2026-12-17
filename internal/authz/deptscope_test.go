package authz

import (
	"reflect"
	"strings"
	"testing"
)

// M3：按部门授予的角色（ADR-071）与 departmentField 数据范围（ADR-077）。

const (
	roleDeptMgr = "rol_01JF8Z6X3T8ZK4MNT9Q2W7E440"
	roleCostVw  = "rol_01JF8Z6X3T8ZK4MNT9Q2W7E441"
	deptB       = "0193b2c4-0000-7000-8000-0000000000d2"
	deptC       = "0193b2c4-0000-7000-8000-0000000000d3"
)

// deptApp 在 crmApp 上增加 expense 对象（cost_department 为 department 字段）与两个角色：
// dept_mgr 按部门授予（departmentField 含下级 + department），cost_viewer 普通角色（departmentField 不含下级）。
func deptApp() AppInput {
	a := crmApp("crm")
	a.Objects = append(a.Objects, ObjectInput{Name: "expense", ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7E420", Fields: []FieldInput{
		{Name: "title", Type: "text", MaxLength: 100},
		{Name: "cost_department", Type: "department"},
		{Name: "applicant", Type: "user"},
	}})
	a.Roles = append(a.Roles,
		RoleInput{Name: "dept_mgr", ID: roleDeptMgr, ScopedByDept: true, Permissions: []PermissionInput{
			{Objects: []string{"expense"}, Actions: []string{"read", "update"},
				Rows: []RowInput{{Scope: "departmentField", Field: "cost_department", IncludeChildren: true}, {Scope: "department"}}},
		}},
		RoleInput{Name: "cost_viewer", ID: roleCostVw, Permissions: []PermissionInput{
			{Objects: []string{"expense"}, Actions: []string{"read"},
				Rows: []RowInput{{Scope: "departmentField", Field: "cost_department"}}},
		}},
	)
	return a
}

func compileDept(t *testing.T) *Policy {
	t.Helper()
	p, err := Compile(CompileInput{App: deptApp(), Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCompileDepartmentField(t *testing.T) {
	p := compileDept(t)
	r, ok := p.Role(roleDeptMgr)
	if !ok || !r.ScopedByDept {
		t.Fatalf("dept_mgr 应为按部门授予：%+v", r)
	}
	if r, _ := p.Role(roleCostVw); r.ScopedByDept {
		t.Fatal("cost_viewer 不是按部门授予")
	}
	o, _ := p.Object("expense")
	var rows []Row
	for _, g := range o.Grants {
		if g.RoleID == roleDeptMgr {
			rows = g.Rows
		}
	}
	if len(rows) != 2 || rows[0] != (Row{Scope: ScopeDepartmentField, Field: "cost_department", IncludeChildren: true}) {
		t.Fatalf("rows = %+v", rows)
	}
	// 错误：字段不是 department 类型、includeChildren 用在其他范围
	bad := []struct {
		row  RowInput
		want string
	}{
		{RowInput{Scope: "departmentField", Field: "applicant"}, "department 字段"},
		{RowInput{Scope: "departmentField"}, "department 字段"},
		{RowInput{Scope: "owner", IncludeChildren: true}, "includeChildren"},
	}
	for _, b := range bad {
		a := deptApp()
		a.role("cost_viewer").Permissions[0].Rows = []RowInput{b.row}
		_, err := Compile(CompileInput{App: a, Engine: testEngine})
		if err == nil || !strings.Contains(err.Error(), b.want) {
			t.Errorf("%+v: err = %v，应含 %q", b.row, err, b.want)
		}
	}
}

func TestRowSQLDepartmentField(t *testing.T) {
	p := compileDept(t)
	exp, _ := p.Object("expense")
	sub := Subject{UserID: userA, DeptIDs: []string{deptA}}
	cases := []struct {
		name, bind, rls string
		row             Row
	}{
		{"含下级", `t."cost_department" IN (SELECT dc.descendant_id FROM platform.department_closure dc WHERE dc.ancestor_id = ANY($1::uuid[]))`,
			`"cost_department" IN (SELECT dc.descendant_id FROM platform.department_closure dc WHERE dc.ancestor_id = ANY(` + sqlD + `))`,
			Row{Scope: ScopeDepartmentField, Field: "cost_department", IncludeChildren: true}},
		{"不含下级", `t."cost_department" = ANY($1::uuid[])`, `"cost_department" = ANY(` + sqlD + `)`,
			Row{Scope: ScopeDepartmentField, Field: "cost_department"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := p.binder("t", 0, &sub)
			got, err := b.row(exp, c.row)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.bind || !reflect.DeepEqual(b.args, []any{[]string{deptA}}) {
				t.Errorf("bind:\n got %s %v\nwant %s", got, b.args, c.bind)
			}
			r := p.binder("", 0, nil)
			if got, _ = r.row(exp, c.row); got != c.rls {
				t.Errorf("rls:\n got %s\nwant %s", got, c.rls)
			}
		})
	}
}

// 按部门授予的角色：部门范围用 RoleDepts[角色]，普通角色仍用 DeptIDs；共享谓词始终用用户自己的部门。
func TestReadPredicateRoleDepts(t *testing.T) {
	p := compileDept(t)
	sub := Subject{UserID: userA, DeptIDs: []string{deptA}, RoleIDs: []string{roleDeptMgr, roleCostVw},
		RoleDepts: map[string][]string{roleDeptMgr: {deptB, deptC}}}
	f, err := p.ReadPredicate(sub, "expense", "t", 0)
	if err != nil {
		t.Fatal(err)
	}
	want := `((t."cost_department" IN (SELECT dc.descendant_id FROM platform.department_closure dc WHERE dc.ancestor_id = ANY($1::uuid[]))` +
		` OR t."owner_id" IN (SELECT ud.user_id FROM platform.user_department ud JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id WHERE dc.ancestor_id = ANY($1::uuid[])))` +
		` OR (t."cost_department" = ANY($2::uuid[])) OR `
	if !strings.HasPrefix(f.SQL, want) {
		t.Fatalf("\n got %s\nwant %s…", f.SQL, want)
	}
	if !reflect.DeepEqual(f.Args[:2], []any{[]string{deptB, deptC}, []string{deptA}}) {
		t.Fatalf("args = %v", f.Args)
	}
	if !strings.Contains(f.SQL, "s.subject_id = ANY($2::uuid[])") {
		t.Fatalf("共享谓词应使用用户自己的部门：%s", f.SQL)
	}
	// 没有按部门绑定（RoleDepts 无该角色）时退回用户自己的部门
	sub.RoleDepts = nil
	f, _ = p.ReadPredicate(sub, "expense", "t", 0)
	if len(f.Args) != 2 || !reflect.DeepEqual(f.Args[0], []string{deptA}) {
		t.Fatalf("args = %v / %s", f.Args, f.SQL)
	}
	// 角色未声明按部门授予时忽略 RoleDepts（与 RLS 一致）
	sub.RoleDepts = map[string][]string{roleCostVw: {deptB}}
	sub.RoleIDs = []string{roleCostVw}
	f, _ = p.ReadPredicate(sub, "expense", "t", 0)
	if !reflect.DeepEqual(f.Args[0], []string{deptA}) {
		t.Fatalf("args = %v", f.Args)
	}
}

// RLS：按部门授予的角色的部门集合由 role_binding 子查询给出（与 Subjects 的展开一致）。
func TestTablePolicyRoleDepts(t *testing.T) {
	p := compileDept(t)
	tp, err := p.TablePolicy("expense")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tp.Using, `"app_crm_sys".role_binding rb`) || !strings.Contains(tp.Using, "rb.scope_include_children") ||
		!strings.Contains(tp.Using, "rb.role_id = '"+roleDeptMgr+"'") {
		t.Fatalf("dept_mgr 的 RLS 应读取按部门绑定：\n%s", tp.Using)
	}
	if strings.Contains(tp.Using, "rb.role_id = '"+roleCostVw+"'") {
		t.Fatalf("普通角色不应读取 role_binding：\n%s", tp.Using)
	}
}

// CEL user.level 取自 Subject.Level（ADR-070）。
func TestCelUserLevel(t *testing.T) {
	p := compileDept(t)
	if u := p.celUser(Subject{UserID: userA, Level: 6}); u.Level != 6 {
		t.Fatalf("%+v", u)
	}
}
