package workflow

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

// autovacuum 不分析分区表的父表：每天的分区维护以 ANALYZE ONLY 补上父表统计（ADR-538）。
func TestPartitionMaintenanceAnalyzesParents(t *testing.T) {
	te := newTestEnv(t)
	ctx := context.Background()
	owner := func(fn func(ctx context.Context, tx pgx.Tx) error) {
		t.Helper()
		if err := store.MigratorTx(ctx, te.env.Migrator, store.MigratorTxOptions{Role: store.RolePlatformOwner}, fn); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_ = store.MigratorTx(context.Background(), te.env.Migrator, store.MigratorTxOptions{Role: store.RolePlatformOwner}, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DROP TABLE IF EXISTS platform.zz_analyze_probe`)
			return err
		})
	})
	owner(func(ctx context.Context, tx pgx.Tx) error {
		for _, s := range []string{
			`CREATE TABLE platform.zz_analyze_probe (id int NOT NULL, v text) PARTITION BY HASH (id)`,
			`CREATE TABLE platform.zz_analyze_probe_p0 PARTITION OF platform.zz_analyze_probe FOR VALUES WITH (MODULUS 2, REMAINDER 0)`,
			`CREATE TABLE platform.zz_analyze_probe_p1 PARTITION OF platform.zz_analyze_probe FOR VALUES WITH (MODULUS 2, REMAINDER 1)`,
			`INSERT INTO platform.zz_analyze_probe SELECT g, 'v' || (g % 7) FROM generate_series(1, 500) g`,
		} {
			if _, err := tx.Exec(ctx, s); err != nil {
				return err
			}
		}
		return nil
	})
	inherited := func() int {
		var n int
		owner(func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM pg_stats WHERE schemaname = 'platform' AND tablename = 'zz_analyze_probe' AND inherited`).Scan(&n)
		})
		return n
	}
	if n := inherited(); n != 0 {
		t.Fatalf("维护前父表不应有统计：%d", n)
	}
	if err := te.e.RunSystemTask(ctx, "partition_maintenance"); err != nil {
		t.Fatal(err)
	}
	if n := inherited(); n == 0 {
		t.Fatal("分区维护后父表应有统计（inherited）")
	}
}
