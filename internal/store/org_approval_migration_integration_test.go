package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

// 迁移 0008_org_approval（M3，第 4.5.2 节，ADR-070、075、076）：岗位、用户岗位、分管领导、职级、离职时间、
// 审批委托、离职交接。
func TestOrgApprovalMigration(t *testing.T) {
	c := newCluster(t)
	ctx := context.Background()
	admin := mustConnect(t, c.adminDSN)
	defer admin.Close(ctx)
	all, err := PlatformMigrations()
	if err != nil {
		t.Fatal(err)
	}
	idx := slices.IndexFunc(all, func(m Migration) bool { return m.Name == "org_approval" })
	if idx < 0 {
		t.Fatal("缺少迁移 0008_org_approval")
	}
	if all[idx].Version != 8 {
		t.Fatalf("org_approval 的版本号 = %d", all[idx].Version)
	}
	opts := testBootstrapOptions()
	opts.Migrations = all[:idx]
	res, err := Bootstrap(ctx, admin, opts)
	if err != nil {
		t.Fatal(err)
	}
	sdb := mustConnect(t, withUser(t, c.superDSN, "postgres", "postgres", c.db))
	defer sdb.Close(ctx)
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
		"platform.users":      {"level integer not null default 0", "left_at timestamp with time zone"},
		"platform.department": {"supervisor_id uuid"},
		"platform.position": {"id uuid not null", "code text not null", "name text not null", "level integer not null default 0",
			"status text not null default 'active'::text", "created_at timestamp with time zone not null", "updated_at timestamp with time zone not null"},
		"platform.user_position": {"user_id uuid not null", "position_id uuid not null", "department_id uuid", "is_primary boolean not null default false"},
		"platform.approval_delegate": {"id uuid not null", "user_id uuid not null", "delegate_id uuid not null",
			"starts_at timestamp with time zone not null", "ends_at timestamp with time zone not null", "apps text[]", "reason text",
			"created_by uuid not null", "created_at timestamp with time zone not null"},
		"platform.handover": {"id uuid not null", "from_user uuid not null", "to_user uuid not null", "scope jsonb not null",
			"status text not null", "job_id uuid", "report jsonb", "created_by uuid not null", "created_at timestamp with time zone not null",
			"finished_at timestamp with time zone"},
	}
	for tbl, ws := range want {
		got := cols(tbl)
		for _, w := range ws {
			if !slices.Contains(got, w) {
				t.Errorf("%s 缺少列 %q：%v", tbl, w, got)
			}
		}
	}
	// 平台运行角色可读写新表
	for _, tbl := range []string{"position", "user_position", "approval_delegate", "handover"} {
		var ok bool
		if err := sdb.QueryRow(ctx, `SELECT has_table_privilege('zeokeel_platform_rw', 'platform.'||$1, 'SELECT,INSERT,UPDATE,DELETE')`, tbl).Scan(&ok); err != nil || !ok {
			t.Errorf("zeokeel_platform_rw 对 platform.%s 缺少 DML 权限：%v", tbl, err)
		}
	}

	// 约束：岗位编码唯一；每人最多一个主岗位；同一岗位在同一部门（含无部门）只任一次；委托不能给自己、结束晚于开始。
	now := time.Now()
	u := res.AdminUserID
	p1, p2 := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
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
	mustExec(`INSERT INTO platform.position (id, code, name, level, created_at, updated_at) VALUES ($1, 'CFO', '财务总监', 8, $3, $3), ($2, 'MGR', '经理', 5, $3, $3)`, p1, p2, now)
	mustFail("重复岗位编码", `INSERT INTO platform.position (id, code, name, created_at, updated_at) VALUES ($1, 'CFO', 'x', now(), now())`, uuid.Must(uuid.NewV7()))
	mustExec(`INSERT INTO platform.user_position (user_id, position_id, is_primary) VALUES ($1, $2, true)`, u, p1)
	mustFail("同一岗位重复任职（无部门）", `INSERT INTO platform.user_position (user_id, position_id) VALUES ($1, $2)`, u, p1)
	mustFail("两个主岗位", `INSERT INTO platform.user_position (user_id, position_id, is_primary) VALUES ($1, $2, true)`, u, p2)
	mustExec(`INSERT INTO platform.user_position (user_id, position_id) VALUES ($1, $2)`, u, p2)
	mustFail("委托给自己", `INSERT INTO platform.approval_delegate (id, user_id, delegate_id, starts_at, ends_at, created_by, created_at)
VALUES ($1, $2, $2, now(), now() + interval '1 day', $2, now())`, uuid.Must(uuid.NewV7()), u)
}
