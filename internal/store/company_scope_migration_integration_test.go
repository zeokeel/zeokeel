package store

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
)

// 迁移 0013_company_scope（ADR-095、096）：公司标记与法人信息、org_admin 绑定的管理范围、用户组归属部门、应用归属公司；
// 已有应用 rw 角色补授 platform.department (id, is_company) 的列级 SELECT。
func TestCompanyScopeMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	c := newCluster(t)
	ctx := context.Background()
	admin := mustConnect(t, c.adminDSN)
	defer admin.Close(ctx)
	all, err := PlatformMigrations()
	if err != nil {
		t.Fatal(err)
	}
	idx := slices.IndexFunc(all, func(m Migration) bool { return m.Name == "company_scope" })
	if idx < 0 || all[idx].Version != 13 {
		t.Fatalf("缺少迁移 0013_company_scope：%v", idx)
	}
	opts := testBootstrapOptions()
	opts.Migrations = all[:idx]
	res, err := Bootstrap(ctx, admin, opts)
	if err != nil {
		t.Fatal(err)
	}
	sdb := mustConnect(t, withUser(t, c.superDSN, "postgres", "postgres", c.db))
	defer sdb.Close(ctx)
	// 升级前已有的应用 rw 角色（正式版与测试版）
	for _, r := range []string{"zeokeel_app_m5old_rw", "zeokeel_app_m5old_test_rw"} {
		if _, err := sdb.Exec(ctx, `CREATE ROLE `+r+` NOLOGIN`); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := UpgradePlatform(ctx, admin, all); err != nil {
		t.Fatal(err)
	}
	cols := func(table string) []string {
		return queryStrings(t, sdb, `SELECT attname::text || ' ' || format_type(atttypid, atttypmod) || CASE WHEN attnotnull THEN ' not null' ELSE '' END
		  || coalesce(' default ' || pg_get_expr(d.adbin, d.adrelid), '')
FROM pg_attribute a LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
WHERE a.attrelid = $1::regclass AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum`, table)
	}
	want := map[string][]string{
		"platform.department":   {"is_company boolean not null default false", "company_info jsonb"},
		"platform.role_binding": {"scope_dept_id uuid"},
		"platform.groups":       {"owner_dept_id uuid"},
		"platform.app":          {"company_id uuid"},
	}
	for tbl, ws := range want {
		got := cols(tbl)
		for _, w := range ws {
			if !slices.Contains(got, w) {
				t.Errorf("%s 缺少列 %q：%v", tbl, w, got)
			}
		}
	}
	for _, r := range []string{"zeokeel_app_m5old_rw", "zeokeel_app_m5old_test_rw"} {
		var okID, okFlag, okName bool
		if err := sdb.QueryRow(ctx, `SELECT has_column_privilege($1, 'platform.department', 'id', 'SELECT'),
  has_column_privilege($1, 'platform.department', 'is_company', 'SELECT'), has_column_privilege($1, 'platform.department', 'name', 'SELECT')`, r).
			Scan(&okID, &okFlag, &okName); err != nil {
			t.Fatal(err)
		}
		if !okID || !okFlag || okName {
			t.Errorf("%s 的列级授权：id=%v is_company=%v name=%v（只应有前两列）", r, okID, okFlag, okName)
		}
	}

	// 约束：org_admin 绑定必须带范围，其他角色不能带；同一主体在不同范围的 org_admin 绑定可以并存
	dept := uuid.Must(uuid.NewV7())
	dept2 := uuid.Must(uuid.NewV7())
	u := res.AdminUserID
	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := sdb.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	mustFail := func(what, sql string, args ...any) {
		t.Helper()
		if _, err := sdb.Exec(ctx, sql, args...); err == nil {
			t.Errorf("%s 应被约束拒绝", what)
		}
	}
	mustExec(`INSERT INTO platform.department (id, name, status, is_company) VALUES ($1, '集团', 'active', true), ($2, 'A 公司', 'active', true)`, dept, dept2)
	mustExec(`INSERT INTO platform.role_binding (role, subject_type, subject_id, scope_dept_id) VALUES ('org_admin', 'user', $1, $2), ('org_admin', 'user', $1, $3)`, u, dept, dept2)
	mustFail("重复的 org_admin 绑定", `INSERT INTO platform.role_binding (role, subject_type, subject_id, scope_dept_id) VALUES ('org_admin', 'user', $1, $2)`, u, dept)
	mustFail("org_admin 不带范围", `INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('org_admin', 'user', $1)`, u)
	mustFail("auditor 带范围", `INSERT INTO platform.role_binding (role, subject_type, subject_id, scope_dept_id) VALUES ('auditor', 'user', $1, $2)`, u, dept)
	mustFail("重复的 platform_admin 绑定", `INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('platform_admin', 'user', $1)`, u)
	var n int
	if err := sdb.QueryRow(ctx, `INSERT INTO platform.role_binding (role, subject_type, subject_id) VALUES ('platform_admin', 'user', $1) ON CONFLICT DO NOTHING RETURNING 1`, u).Scan(&n); err == nil {
		t.Error("ON CONFLICT DO NOTHING 应按唯一索引忽略重复绑定")
	}
}
