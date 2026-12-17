package store

import (
	"context"
	"slices"
	"testing"
	"time"
)

// 迁移 0027_usage_web_search（ADR-274）：usage_record.purpose 新增 web_search，保留 0022 加入的 routine；0026 为预留空迁移。
func TestWebSearchUsageMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	all, err := PlatformMigrations()
	if err != nil {
		t.Fatal(err)
	}
	idx := slices.IndexFunc(all, func(m Migration) bool { return m.Name == "usage_web_search" })
	if idx < 0 || all[idx].Version != 27 {
		t.Fatal("缺少迁移 0027_usage_web_search")
	}
	c := newCluster(t)
	ctx := context.Background()
	admin := mustConnect(t, c.adminDSN)
	defer admin.Close(ctx)
	res, err := Bootstrap(ctx, admin, testBootstrapOptions())
	if err != nil {
		t.Fatal(err)
	}
	sdb := mustConnect(t, withUser(t, c.superDSN, "postgres", "postgres", c.db))
	defer sdb.Close(ctx)
	ins := `INSERT INTO platform.usage_record (at, user_id, purpose, model_id, currency, price_snapshot) VALUES ($1, $2, $3, 'm', 'CNY', '{}')`
	for _, p := range []string{"build", "data", "personal", "skill", "routine", "web_search"} {
		if _, err := sdb.Exec(ctx, ins, time.Now(), res.AdminUserID, p); err != nil {
			t.Fatalf("purpose %s 应合法: %v", p, err)
		}
	}
	if _, err := sdb.Exec(ctx, ins, time.Now(), res.AdminUserID, "other"); err == nil {
		t.Fatal("未知 purpose 应被拒绝")
	}
}
