package sysdb_test

import (
	"context"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// M3（ADR-072～075）：approval_task 的分支、种类、委托、填写字段、抄送已读与作废列；已有应用经升级补列（可重复执行）。
func TestApprovalTaskM3Columns(t *testing.T) {
	env, names := provision(t)
	ctx := context.Background()
	want := []string{"branch text", "kind text not null", "delegated_from uuid", "field_values jsonb", "read_at timestamp with time zone",
		"superseded_at timestamp with time zone"}
	check := func() {
		t.Helper()
		var at []string
		if err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
			at = cols(t, tx, names.SysSchema+".approval_task")
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		for _, w := range want {
			if !slices.Contains(at, w) {
				t.Fatalf("approval_task 缺少 %s：%v", w, at)
			}
		}
	}
	check()
	if err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `ALTER TABLE `+names.SysSchema+`.approval_task DROP COLUMN branch, DROP COLUMN kind, DROP COLUMN delegated_from,
 DROP COLUMN field_values, DROP COLUMN read_at, DROP COLUMN superseded_at`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: store.RoleMigrator}, func(ctx context.Context, tx pgx.Tx) error {
			return sysdb.UpgradeSystemTables(ctx, tx, names.Ref)
		}); err != nil {
			t.Fatalf("第 %d 次升级: %v", i+1, err)
		}
	}
	check()
}
