package authz

import (
	"reflect"
	"strings"
	"testing"
)

const (
	userA = "0193b2c4-0000-7000-8000-00000000000a"
	deptA = "0193b2c4-0000-7000-8000-0000000000d1"
)

const (
	sqlU = "nullif(current_setting('zeokeel.user_id', true), '')::uuid"
	sqlD = "coalesce(nullif(current_setting('zeokeel.dept_ids', true), ''), '{}')::uuid[]"
	sqlR = "coalesce(nullif(current_setting('zeokeel.role_ids', true), ''), '{}')::text[]"
)

// 每种数据范围的 SQL：查询编译器（绑定参数，别名 t）与 RLS（会话变量，无别名）。
func TestRowSQLPerScope(t *testing.T) {
	p := compileFixture(t)
	opp, _ := p.Object("opportunity")
	cust, _ := p.Object("customer")
	sub := Subject{UserID: userA, DeptIDs: []string{deptA}}
	filterBig, _ := p.Object("opportunity")
	big := filterBig.Grants[len(filterBig.Grants)-1].Rows[0]
	public := cust.Grants[3].Rows[0]
	cases := []struct {
		name     string
		o        *Object
		row      Row
		bind     string
		bindArgs []any
		rls      string
	}{
		{"all", opp, Row{Scope: ScopeAll}, "true", nil, "true"},
		{"owner", opp, Row{Scope: ScopeOwner}, `t."owner_id" = $1::uuid`, []any{userA}, `"owner_id" = ` + sqlU},
		{"subordinates", opp, Row{Scope: ScopeSubordinates},
			`t."owner_id" IN (SELECT uc.descendant_id FROM platform.user_closure uc WHERE uc.ancestor_id = $1::uuid AND uc.depth > 0)`, []any{userA},
			`"owner_id" IN (SELECT uc.descendant_id FROM platform.user_closure uc WHERE uc.ancestor_id = ` + sqlU + ` AND uc.depth > 0)`},
		{"department", opp, Row{Scope: ScopeDepartment},
			`t."owner_id" IN (SELECT ud.user_id FROM platform.user_department ud JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id WHERE dc.ancestor_id = ANY($1::uuid[]))`,
			[]any{[]string{deptA}},
			`"owner_id" IN (SELECT ud.user_id FROM platform.user_department ud JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id WHERE dc.ancestor_id = ANY(` + sqlD + `))`},
		{"created_by_me", opp, Row{Scope: ScopeCreatedByMe}, `t."created_by" = $1::uuid`, []any{userA}, `"created_by" = ` + sqlU},
		{"field user", opp, Row{Scope: ScopeField, Field: "sales"}, `t."sales" = $1::uuid`, []any{userA}, `"sales" = ` + sqlU},
		{"field multiuser", opp, Row{Scope: ScopeField, Field: "members", Multi: true}, `$1::uuid = ANY(t."members")`, []any{userA},
			sqlU + ` = ANY("members")`},
		{"filter 公海", cust, public, `(t.owner_id IS NULL)`, nil, `(owner_id IS NULL)`},
		{"filter 用户与金额", opp, big, `((t.amount >= $1::numeric) AND ($2::uuid = ANY(t.members)))`, []any{"100000", userA},
			`((amount >= '100000'::numeric) AND (` + sqlU + ` = ANY(members)))`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := p.binder("t", 0, &sub)
			got, err := b.row(c.o, c.row)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.bind || !reflect.DeepEqual(b.args, c.bindArgs) {
				t.Errorf("bind:\n got %s %v\nwant %s %v", got, b.args, c.bind, c.bindArgs)
			}
			r := p.binder("", 0, nil)
			got, err = r.row(c.o, c.row)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.rls || len(r.args) != 0 {
				t.Errorf("rls:\n got %s %v\nwant %s", got, r.args, c.rls)
			}
		})
	}
}

// 参数偏移与重复使用：同一谓词中 user_id 只占一个参数。
func TestBinderReusesParams(t *testing.T) {
	p := compileFixture(t)
	opp, _ := p.Object("opportunity")
	b := p.binder("t", 3, &Subject{UserID: userA, DeptIDs: []string{deptA}})
	got, err := b.rows(opp, []Row{{Scope: ScopeOwner}, {Scope: ScopeCreatedByMe}, {Scope: ScopeDepartment}})
	if err != nil {
		t.Fatal(err)
	}
	want := `(t."owner_id" = $4::uuid OR t."created_by" = $4::uuid OR t."owner_id" IN (SELECT ud.user_id FROM platform.user_department ud JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id WHERE dc.ancestor_id = ANY($5::uuid[])))`
	if got != want || len(b.args) != 2 {
		t.Fatalf("got %s %v", got, b.args)
	}
}

func shareBind(uid, dept int) string {
	return `EXISTS (SELECT 1 FROM "app_crm_sys".record_share s WHERE s.object_id = 'obj_01JF8Z6X3T8ZK4MNT9Q2W7E410' AND s.record_id = t."id"` +
		` AND (s.expires_at IS NULL OR s.expires_at > now()) AND ((s.subject_type = 'user' AND s.subject_id = $` + itoa(uid) + `::uuid)` +
		` OR (s.subject_type = 'group' AND s.subject_id IN (SELECT gm.group_id FROM platform.group_member gm WHERE gm.user_id = $` + itoa(uid) + `::uuid))` +
		` OR (s.subject_type = 'department' AND s.subject_id = ANY($` + itoa(dept) + `::uuid[]))))`
}

// 读行谓词的组合（第 8.8 节读规则第 1 条、第 7.3 节）。
func TestReadPredicate(t *testing.T) {
	p := compileFixture(t)
	cases := []struct {
		name  string
		roles []string
		obj   string
		sql   string
		nargs int
	}{
		{"admin 见全部", []string{AdminRoleID}, "opportunity", "true", 0},
		{"admin 与其他角色", []string{roleSales, AdminRoleID}, "opportunity", "true", 0},
		{"无角色为空集", nil, "opportunity", "false", 0},
		{"无 read 条目为空集", []string{"rol_unknown"}, "customer", "false", 0},
		{"销售只见自己的 + 共享", []string{roleSales}, "opportunity",
			`((t."owner_id" = $1::uuid) OR ` + shareBind(1, 2) + `)`, 2},
		{"viewer 的 all", []string{roleViewer, roleSales}, "opportunity", "true", 0},
		{"多个条目与多个角色之间为或", []string{roleSales, roleManager}, "opportunity",
			`((t."owner_id" = $1::uuid) OR (t."owner_id" IN (SELECT uc.descendant_id FROM platform.user_closure uc WHERE uc.ancestor_id = $1::uuid AND uc.depth > 0)` +
				` OR t."created_by" = $1::uuid OR $1::uuid = ANY(t."members") OR t."sales" = $1::uuid) OR ` + shareBind(1, 2) + `)`, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, err := p.ReadPredicate(Subject{UserID: userA, RoleIDs: c.roles, DeptIDs: []string{deptA}}, c.obj, "t", 0)
			if err != nil {
				t.Fatal(err)
			}
			if f.SQL != c.sql || len(f.Args) != c.nargs {
				t.Fatalf("\n got %s %v\nwant %s", f.SQL, f.Args, c.sql)
			}
		})
	}
	// 只有非 read 条目（win/lose）的角色不贡献行
	f, err := p.ReadPredicate(Subject{UserID: userA, RoleIDs: []string{roleSales}}, "customer", "c", 2)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(f.SQL, `((c."owner_id" = $3::uuid) OR ((c.owner_id IS NULL)) OR EXISTS`) {
		t.Fatal(f.SQL)
	}
}

func TestReadPredicateErrors(t *testing.T) {
	p := compileFixture(t)
	if _, err := p.ReadPredicate(Subject{UserID: userA}, "ghost", "t", 0); err == nil {
		t.Fatal("未知对象")
	}
	if _, err := p.ReadPredicate(Subject{UserID: "not-a-uuid", RoleIDs: []string{roleSales}}, "opportunity", "t", 0); err == nil {
		t.Fatal("非法用户 ID")
	}
	if _, err := p.ReadPredicate(Subject{UserID: userA, DeptIDs: []string{"x"}, RoleIDs: []string{roleSales}}, "opportunity", "t", 0); err == nil {
		t.Fatal("非法部门 ID")
	}
	if _, err := p.ReadPredicate(Subject{UserID: userA}, "opportunity", "T;", 0); err == nil {
		t.Fatal("非法别名")
	}
}

func TestSystemSubject(t *testing.T) {
	s := SystemSubject()
	if s.UserID != "00000000-0000-7000-8000-000000000001" || !reflect.DeepEqual(s.RoleIDs, []string{AdminRoleID}) || len(s.DeptIDs) != 0 {
		t.Fatalf("%+v", s)
	}
	p := compileFixture(t)
	f, err := p.ReadPredicate(s, "customer", "t", 0)
	if err != nil || f.SQL != "true" {
		t.Fatal(f, err)
	}
}
