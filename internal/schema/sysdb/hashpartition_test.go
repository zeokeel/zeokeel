package sysdb_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// TestAppHashPartitions：flow_step、approval_task、posting_entry 按所属对象哈希分区（ADR-533）。新建应用直接是分区表，
// 升级可重复执行；旧应用的普通表在升级时复制到分区表（store.HashPartitionTable）。
func TestAppHashPartitions(t *testing.T) {
	env, names := provision(t)
	ctx := context.Background()
	check := func() {
		t.Helper()
		err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
			for _, h := range store.AppHashPartitions {
				var strategy string
				var parts int
				if err := tx.QueryRow(ctx, `SELECT pt.partstrat, (SELECT count(*) FROM pg_inherits WHERE inhparent = pt.partrelid)
FROM pg_partitioned_table pt WHERE pt.partrelid = to_regclass($1)`, names.SysSchema+"."+h.Table).Scan(&strategy, &parts); err != nil {
					t.Errorf("%s 应为分区表: %v", h.Table, err)
					continue
				}
				if strategy != "h" || parts != store.HashPartitions {
					t.Errorf("%s 应为 %d 个哈希分区: %s %d", h.Table, store.HashPartitions, strategy, parts)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	tables := map[string]bool{}
	for _, h := range store.AppHashPartitions {
		tables[h.Table] = true
	}
	for _, tb := range []string{"flow_step", "approval_task", "posting_entry"} {
		if !tables[tb] {
			t.Fatalf("AppHashPartitions 应包含 %s", tb)
		}
	}
	check()
	for i := 0; i < 2; i++ {
		if err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: store.RoleMigrator}, func(ctx context.Context, tx pgx.Tx) error {
			return sysdb.UpgradeSystemTables(ctx, tx, names.Ref)
		}); err != nil {
			t.Fatalf("第 %d 次升级: %v", i+1, err)
		}
	}
	check()
}
