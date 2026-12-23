package sysdb_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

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

// TestInboundLogPartitioned：inbound_log 按月分区（ADR-532）。新建应用直接是分区表；旧应用的普通表经 UpgradeSystemTables
// 改名为 inbound_log_legacy 挂成历史分区（不复制数据），可重复执行；之后的行进按月分区。
func TestInboundLogPartitioned(t *testing.T) {
	env, names := provision(t)
	ctx := context.Background()
	qualified := names.SysSchema + ".inbound_log"
	partitioned := func() bool {
		t.Helper()
		var ok bool
		err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
			var err error
			ok, err = store.IsPartitioned(ctx, tx, qualified)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !partitioned() {
		t.Fatal("新建应用的 inbound_log 应为分区表")
	}
	// 模拟旧应用：换成普通表并写入数据
	now := time.Now().UTC()
	err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DROP TABLE `+qualified+`;
CREATE TABLE `+qualified+` (id uuid PRIMARY KEY, kind text NOT NULL, inbound_id text NOT NULL, name text NOT NULL, at timestamptz NOT NULL,
  status int NOT NULL, outcome text NOT NULL, remote_ip text, dedupe_key text, event_id uuid, record_id uuid, error text, duration_ms int NOT NULL DEFAULT 0);
CREATE INDEX ix_inbound_log_at ON `+qualified+` (at DESC);
CREATE INDEX ix_inbound_log_name ON `+qualified+` (kind, name, at DESC);
GRANT SELECT, INSERT, DELETE ON `+qualified+` TO `+pgx.Identifier{names.RWRole}.Sanitize()); err != nil {
			return err
		}
		for _, at := range []time.Time{now.AddDate(0, -2, 0), now} {
			if _, err := tx.Exec(ctx, `INSERT INTO `+qualified+` (id, kind, inbound_id, name, at, status, outcome) VALUES ($1, 'inbound', 'inb_1', 'n', $2, 202, 'accepted')`,
				uuid.Must(uuid.NewV7()), at); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: store.RoleMigrator}, func(ctx context.Context, tx pgx.Tx) error {
			return sysdb.UpgradeSystemTables(ctx, tx, names.Ref)
		}); err != nil {
			t.Fatalf("第 %d 次升级: %v", i+1, err)
		}
	}
	if !partitioned() {
		t.Fatal("升级后 inbound_log 应为分区表")
	}
	nextMonth := time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	err = store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		var legacy, next int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+qualified+`_legacy`).Scan(&legacy); err != nil {
			return err
		}
		if legacy != 2 {
			t.Errorf("旧数据应原样留在历史分区: %d", legacy)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO `+qualified+` (id, kind, inbound_id, name, at, status, outcome) VALUES ($1, 'inbound', 'inb_1', 'n', $2, 202, 'accepted')`,
			uuid.Must(uuid.NewV7()), nextMonth.Add(time.Hour)); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM `+qualified+`_`+nextMonth.Format("200601")).Scan(&next)
	})
	if err != nil {
		t.Fatal(err)
	}
}
