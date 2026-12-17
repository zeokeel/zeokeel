package sysdb_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// TestSLAClock：服务时限计时表 sla_clock（第 4.6 节，ADR-091）——rw 可读写，旧应用经 UpgradeSystemTables 补表（可重复执行）。
func TestSLAClock(t *testing.T) {
	env, names := provision(t)
	ctx := context.Background()
	if !slices.Contains(sysdb.Tables, "sla_clock") {
		t.Fatal("Tables 应包含 sla_clock")
	}
	check := func() {
		t.Helper()
		err := rwTx(t, env, names, func(ctx context.Context, tx pgx.Tx) error {
			id := uuid.Must(uuid.NewV7())
			if _, err := tx.Exec(ctx, `INSERT INTO `+names.SysSchema+`.sla_clock (object_id, record_id, sla, calendar, status, started_at, segment_from,
				target_s, due_at, warn_at, row_version, updated_at) VALUES ('obj_1', $1, 'resolve', 'default', 'running', now(), now(), 3600, now(), now(), 1, now())`, id); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE `+names.SysSchema+`.sla_clock SET status = 'breached', breached_at = now() WHERE record_id = $1`, id); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM `+names.SysSchema+`.sla_clock WHERE record_id = $1`, id); err != nil {
				return err
			}
			return fmt.Errorf("回滚")
		})
		if err == nil || err.Error() != "回滚" {
			t.Fatalf("rw 读写 sla_clock: %v", err)
		}
	}
	check()
	err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DROP TABLE `+names.SysSchema+`.sla_clock`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		err = store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: store.RoleMigrator}, func(ctx context.Context, tx pgx.Tx) error {
			return sysdb.UpgradeSystemTables(ctx, tx, names.Ref)
		})
		if err != nil {
			t.Fatalf("第 %d 次升级: %v", i+1, err)
		}
	}
	check()
}
