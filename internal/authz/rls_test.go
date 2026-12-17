package authz

import (
	"strings"
	"testing"
)

func TestTablePolicyCustomer(t *testing.T) {
	p := compileFixture(t)
	tp, err := p.TablePolicy("customer")
	if err != nil {
		t.Fatal(err)
	}
	if tp.Name != "rls_t9q2w7e401" || tp.Table != `"app_crm"."customer"` || tp.Role != "zeokeel_app_crm_rw" ||
		tp.Object != "customer" || tp.ObjectID != "obj_01JF8Z6X3T8ZK4MNT9Q2W7E401" {
		t.Fatalf("%+v", tp)
	}
	r := func(id string) string { return "'" + id + "' = ANY (" + sqlR + ")" }
	want := strings.Join([]string{
		r(AdminRoleID),
		"(" + r(roleSales) + ` AND (("owner_id" = ` + sqlU + `) OR ((owner_id IS NULL))))`,
		"(" + r(roleManager) + ` AND ("owner_id" IN (SELECT ud.user_id FROM platform.user_department ud JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id WHERE dc.ancestor_id = ANY(` + sqlD + `))))`,
		r(roleViewer),
		// 共享项只对 "有授予 read 的条目" 的角色生效（第 8.9 节，与查询编译器一致）；rol_admin 已在首项放行
		`(` + sqlR + ` && ARRAY['` + roleSales + `', '` + roleManager + `', '` + roleViewer + `']::text[] AND ` +
			`EXISTS (SELECT 1 FROM "app_crm_sys".record_share s WHERE s.object_id = 'obj_01JF8Z6X3T8ZK4MNT9Q2W7E401' AND s.record_id = "id"` +
			` AND (s.expires_at IS NULL OR s.expires_at > now()) AND ((s.subject_type = 'user' AND s.subject_id = ` + sqlU + `)` +
			` OR (s.subject_type = 'group' AND s.subject_id IN (SELECT gm.group_id FROM platform.group_member gm WHERE gm.user_id = ` + sqlU + `))` +
			` OR (s.subject_type = 'department' AND s.subject_id = ANY(` + sqlD + `)))))`,
		`("updated_by" = ` + sqlU + ` AND "updated_at" = transaction_timestamp())`,
	}, "\n   OR ")
	if tp.Using != want {
		t.Fatalf("USING:\n%s\n---- want ----\n%s", tp.Using, want)
	}
	create := tp.CreateSQL()
	if len(create) != 3 ||
		create[0] != `ALTER TABLE "app_crm"."customer" ENABLE ROW LEVEL SECURITY` ||
		create[1] != `ALTER TABLE "app_crm"."customer" FORCE ROW LEVEL SECURITY` ||
		create[2] != `CREATE POLICY "rls_t9q2w7e401" ON "app_crm"."customer" AS PERMISSIVE FOR ALL TO "zeokeel_app_crm_rw"`+
			"\n  USING (\n      "+want+"\n  )\n  WITH CHECK (true)" {
		t.Fatalf("%q", create)
	}
	if got := tp.AlterSQL(); got != `ALTER POLICY "rls_t9q2w7e401" ON "app_crm"."customer" TO "zeokeel_app_crm_rw"`+
		"\n  USING (\n      "+want+"\n  )\n  WITH CHECK (true)" {
		t.Fatal(got)
	}
}

// 只有非 read 条目的角色不出现在策略中；filter 使用内联字面量与会话变量。
func TestTablePolicyOpportunity(t *testing.T) {
	p := compileFixture(t)
	tp, err := p.TablePolicy("opportunity")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`'` + roleBig + `' = ANY (` + sqlR + `) AND (((amount >= '100000'::numeric) AND (` + sqlU + ` = ANY(members)))))`,
		`"owner_id" IN (SELECT uc.descendant_id FROM platform.user_closure uc WHERE uc.ancestor_id = ` + sqlU + ` AND uc.depth > 0)`,
		sqlU + ` = ANY("members")`,
	} {
		if !strings.Contains(tp.Using, s) {
			t.Errorf("缺少 %s\n%s", s, tp.Using)
		}
	}
	// sales 出现两次：自身的行谓词项与共享项的角色列表
	if strings.Count(tp.Using, roleSales) != 2 || strings.Contains(tp.Using, "$") {
		t.Fatal(tp.Using)
	}
	all, err := p.TablePolicies()
	if err != nil || len(all) != 2 || all[0].Object != "customer" || all[1].Object != "opportunity" {
		t.Fatal(all, err)
	}
	if _, err := p.TablePolicy("ghost"); err == nil {
		t.Fatal("未知对象")
	}
}

// 只有内置 admin 授予 read 时不生成共享项（admin 已放行全部行，其他用户没有 read 条目，共享不生效）。
func TestTablePolicyNoReadRolesNoShare(t *testing.T) {
	app := crmApp("crm")
	app.Roles = []RoleInput{{Name: "creator", ID: roleSales, Permissions: []PermissionInput{
		{Objects: []string{"customer"}, Actions: []string{"create"}}}}}
	p, err := Compile(CompileInput{App: app, Engine: testEngine})
	if err != nil {
		t.Fatal(err)
	}
	tp, err := p.TablePolicy("customer")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(tp.Using, "record_share") || strings.Contains(tp.Using, roleSales) {
		t.Fatal(tp.Using)
	}
}
