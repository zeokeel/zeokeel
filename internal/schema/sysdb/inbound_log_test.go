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

// TestInboundLog：入站与公开表单的投递日志 inbound_log（第 4.6 节、第 11.10 节，ADR-081）——rw 可写可删（保留期清理），
// 旧应用经 UpgradeSystemTables 补表（可重复执行）。
func TestInboundLog(t *testing.T) {
	env, names := provision(t)
	ctx := context.Background()
	if !slices.Contains(sysdb.Tables, "inbound_log") {
		t.Fatal("Tables 应包含 inbound_log")
	}
	check := func() {
		t.Helper()
		err := rwTx(t, env, names, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `INSERT INTO `+names.SysSchema+`.inbound_log (id, kind, inbound_id, name, at, status, outcome)
				VALUES ($1, 'inbound', 'inb_1', 'mail_in', now(), 202, 'accepted')`, uuid.Must(uuid.NewV7())); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM `+names.SysSchema+`.inbound_log WHERE at < now() - interval '30 days'`); err != nil {
				return err
			}
			return fmt.Errorf("回滚")
		})
		if err == nil || err.Error() != "回滚" {
			t.Fatalf("rw 读写 inbound_log: %v", err)
		}
	}
	check()
	err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DROP TABLE `+names.SysSchema+`.inbound_log`)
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
