package authz

import (
	"reflect"
	"strings"
	"testing"
)

// 组织内多公司（ADR-095）：rows.scope: company 按对象的公司字段与用户所属公司（含下属公司）过滤。

const (
	roleStaff = "rol_01JF8Z6X3T8ZK4MNT9Q2W7E450"
	companyA  = "0193b2c4-0000-7000-8000-0000000000c1"
)

func boolp(b bool) *bool { return &b }

// companyApp 在 crmApp 上增加 contract 对象（corp 为公司字段）与 staff 角色（本公司及下属公司可读、本公司可改）。
func companyApp() AppInput {
	a := crmApp("crm")
	a.Objects = append(a.Objects, ObjectInput{Name: "contract", ID: "obj_01JF8Z6X3T8ZK4MNT9Q2W7E421", CompanyField: "corp",
		Fields: []FieldInput{{Name: "title", Type: "text", MaxLength: 100}, {Name: "corp", Type: "department"}}})
	a.Roles = append(a.Roles, RoleInput{Name: "staff", ID: roleStaff, Permissions: []PermissionInput{
		{Objects: []string{"contract"}, Actions: []string{"read"}, Rows: []RowInput{{Scope: "company"}}},
		{Objects: []string{"contract"}, Actions: []string{"update"}, Rows: []RowInput{{Scope: "company", IncludeSubsidiaries: boolp(false)}}},
	}})
	return a
}

func TestCompileCompanyScope(t *testing.T) {
	p, err := Compile(CompileInput{App: companyApp(), Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	o, _ := p.Object("contract")
	var rows []Row
	for _, g := range o.Grants {
		if g.RoleID == roleStaff {
			rows = append(rows, g.Rows...)
		}
	}
	want := []Row{{Scope: ScopeCompany, Field: "corp", IncludeChildren: true}, {Scope: ScopeCompany, Field: "corp"}}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("rows = %+v", rows)
	}
	// 对象没有声明公司字段：明确列出时报错；"*" 时该项不授予任何记录
	a := companyApp()
	a.role("staff").Permissions[0].Objects = []string{"customer"}
	if _, err := Compile(CompileInput{App: a, Engine: testEngine}); err == nil || !strings.Contains(err.Error(), "company") {
		t.Fatalf("err = %v", err)
	}
	a = companyApp()
	a.role("staff").Permissions[0].Objects = []string{"*"}
	p, err = Compile(CompileInput{App: a, Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	cust, _ := p.Object("customer")
	sub := Subject{UserID: userA, RoleIDs: []string{roleStaff}, DeptIDs: []string{deptA}, CompanyIDs: []string{companyA}}
	f, err := p.ReadPredicate(sub, "customer", "t", 0)
	if err != nil {
		t.Fatal(err)
	}
	_ = cust
	if !strings.HasPrefix(f.SQL, "((false) OR EXISTS") { // 只剩共享项
		t.Fatalf("未声明公司字段的对象只能经共享可见：%s", f.SQL)
	}
	// includeSubsidiaries 只能用于 company
	a = companyApp()
	a.role("staff").Permissions[0].Rows = []RowInput{{Scope: "owner", IncludeSubsidiaries: boolp(true)}}
	if _, err := Compile(CompileInput{App: a, Engine: testEngine}); err == nil || !strings.Contains(err.Error(), "includeSubsidiaries") {
		t.Fatalf("err = %v", err)
	}
}

func TestRowSQLCompany(t *testing.T) {
	p, err := Compile(CompileInput{App: companyApp(), Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	o, _ := p.Object("contract")
	sub := Subject{UserID: userA, DeptIDs: []string{deptA}, CompanyIDs: []string{companyA}}
	cases := []struct {
		name, bind, rls string
		row             Row
	}{
		{"含下属公司", `t."corp" IN (SELECT dc.descendant_id FROM platform.department_closure dc WHERE dc.ancestor_id = ANY($1::uuid[]))`,
			`"corp" IN (SELECT dc.descendant_id FROM platform.department_closure dc WHERE dc.ancestor_id = ANY(` + sqlCompanies + `))`,
			Row{Scope: ScopeCompany, Field: "corp", IncludeChildren: true}},
		{"不含下属公司", `t."corp" = ANY($1::uuid[])`, `"corp" = ANY(` + sqlCompanies + `)`, Row{Scope: ScopeCompany, Field: "corp"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := p.binder("t", 0, &sub)
			got, err := b.row(o, c.row)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.bind || !reflect.DeepEqual(b.args, []any{[]string{companyA}}) {
				t.Errorf("bind:\n got %s %v\nwant %s", got, b.args, c.bind)
			}
			r := p.binder("", 0, nil)
			if got, _ = r.row(o, c.row); got != c.rls {
				t.Errorf("rls:\n got %s\nwant %s", got, c.rls)
			}
		})
	}
	// 没有公司的用户：空数组，不匹配任何记录
	b := p.binder("t", 0, &Subject{UserID: userA})
	if _, err := b.row(o, Row{Scope: ScopeCompany, Field: "corp"}); err != nil || !reflect.DeepEqual(b.args, []any{[]string{}}) {
		t.Fatalf("args = %v err = %v", b.args, err)
	}
}

// RLS 中用户所属公司的子查询：每个所属部门向上最近的公司部门（与 Subjects 预取一致）。
var sqlCompanies = `ARRAY(SELECT DISTINCT ON (ud.dept_id) dc.ancestor_id FROM platform.user_department ud` +
	` JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id JOIN platform.department d ON d.id = dc.ancestor_id AND d.is_company` +
	` WHERE ud.user_id = ` + SessionUserID + ` ORDER BY ud.dept_id, dc.depth)`
