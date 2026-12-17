package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

// 迁移 0007_app_building（v2，第 4.5.3 节）：platform.app 新列；job / pending_confirmation / call_log / notification 的 env 列；
// 已有应用的 launched_at 回填为 created_at。
func TestAppBuildingMigration(t *testing.T) {
	c := newCluster(t)
	ctx := context.Background()
	admin := mustConnect(t, c.adminDSN)
	defer admin.Close(ctx)
	all, err := PlatformMigrations()
	if err != nil {
		t.Fatal(err)
	}
	idx := slices.IndexFunc(all, func(m Migration) bool { return m.Name == "app_building" })
	if idx < 0 {
		t.Fatal("缺少迁移 0007_app_building")
	}
	if all[idx].Version != 7 {
		t.Fatalf("app_building 的版本号 = %d", all[idx].Version)
	}
	opts := testBootstrapOptions()
	opts.Migrations = all[:idx]
	res, err := Bootstrap(ctx, admin, opts)
	if err != nil {
		t.Fatal(err)
	}
	sdb := mustConnect(t, withUser(t, c.superDSN, "postgres", "postgres", c.db))
	defer sdb.Close(ctx)
	old := uuid.Must(uuid.NewV7())
	if _, err := sdb.Exec(ctx, `INSERT INTO platform.app (id, key, name, status, created_by, created_at)
VALUES ($1, 'oldapp', 'oldapp', 'active', $2, '2026-01-02T03:04:05Z')`, old, res.AdminUserID); err != nil {
		t.Fatal(err)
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
	app := cols("platform.app")
	for _, want := range []string{"description text", "origin text not null default 'blank'::text", "launched_at timestamp with time zone",
		"test_env_status text not null default 'none'::text"} {
		if !slices.Contains(app, want) {
			t.Errorf("platform.app 缺少列 %q：%v", want, app)
		}
	}
	for _, tbl := range []string{"platform.job", "platform.pending_confirmation", "platform.call_log", "platform.notification"} {
		if !slices.Contains(cols(tbl), "env text not null default 'prod'::text") {
			t.Errorf("%s 缺少 env 列：%v", tbl, cols(tbl))
		}
	}
	var launched, created *time.Time
	if err := sdb.QueryRow(ctx, `SELECT launched_at, created_at FROM platform.app WHERE id = $1`, old).Scan(&launched, &created); err != nil {
		t.Fatal(err)
	}
	if launched == nil || !launched.Equal(*created) {
		t.Fatalf("已有应用的 launched_at 应回填为 created_at：%v %v", launched, created)
	}
	// 新应用默认构建中（launched_at 为 NULL）、无测试环境
	var st, origin string
	if err := sdb.QueryRow(ctx, `INSERT INTO platform.app (id, key, name, status, created_by, created_at)
VALUES ($1, 'newapp', 'newapp', 'provisioning', $2, now()) RETURNING test_env_status, origin, launched_at`, uuid.Must(uuid.NewV7()), res.AdminUserID).
		Scan(&st, &origin, &launched); err != nil {
		t.Fatal(err)
	}
	if st != "none" || origin != "blank" || launched != nil {
		t.Fatalf("新应用默认值 = %s %s %v", st, origin, launched)
	}
}
