package sysdb_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// TestFlowInstanceState：flow_instance 有 state jsonb NOT NULL DEFAULT '{}'（第 11.3 节）；
// UpgradeSystemTables 为缺这一列的旧应用补列（zeokeel upgrade 的应用系统表升级，第 15.4 节），可重复执行。
func TestFlowInstanceState(t *testing.T) {
	env, names := provision(t)
	ctx := context.Background()
	key := names.Schema[len("app_"):]
	column := func() (string, string, bool) {
		t.Helper()
		var typ, def string
		var notNull bool
		err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT format_type(a.atttypid, a.atttypmod), coalesce(pg_get_expr(d.adbin, d.adrelid), ''), a.attnotnull
			FROM pg_attribute a LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
			WHERE a.attrelid = ($1 || '.flow_instance')::regclass AND a.attname = 'state' AND NOT a.attisdropped`, names.SysSchema).Scan(&typ, &def, &notNull)
		})
		if err == pgx.ErrNoRows {
			return "", "", false
		}
		if err != nil {
			t.Fatal(err)
		}
		return typ, def, notNull
	}
	if typ, def, nn := column(); typ != "jsonb" || def != "'{}'::jsonb" || !nn {
		t.Fatalf("新建应用的 state = %s %s %v", typ, def, nn)
	}
	// 模拟旧应用：删掉这一列。
	err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `ALTER TABLE `+names.SysSchema+`.flow_instance DROP COLUMN state`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		err = store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: store.RoleMigrator}, func(ctx context.Context, tx pgx.Tx) error {
			return sysdb.UpgradeSystemTables(ctx, tx, key)
		})
		if err != nil {
			t.Fatalf("第 %d 次升级: %v", i+1, err)
		}
	}
	if typ, def, nn := column(); typ != "jsonb" || def != "'{}'::jsonb" || !nn {
		t.Fatalf("升级后的 state = %s %s %v", typ, def, nn)
	}
}

// TestCreateSystemTablesUpgradesExisting：系统表已存在时 CreateSystemTables 也执行可重复的升级语句（ADR-102）：
// 测试环境重建、同步续跑经 CreateSystemTables，旧结构的测试环境由此自愈（approval_task.kind 等新列）。
func TestCreateSystemTablesUpgradesExisting(t *testing.T) {
	env, names := provision(t)
	ctx := context.Background()
	key := names.Schema[len("app_"):]
	exec := func(q string) {
		t.Helper()
		err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, q)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	exec(`DROP INDEX ` + names.SysSchema + `.ix_approval_task_delegated`)
	exec(`ALTER TABLE ` + names.SysSchema + `.approval_task DROP COLUMN kind, DROP COLUMN delegated_from`)
	err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		return sysdb.CreateSystemTables(ctx, tx, key, time.Now())
	})
	if err != nil {
		t.Fatal(err)
	}
	var ok bool
	err = store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = ($1 || '.approval_task')::regclass
			AND attname = 'kind' AND NOT attisdropped)`, names.SysSchema).Scan(&ok)
	})
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("已存在的系统表未补齐 approval_task.kind")
	}
}

// zeokeel upgrade 补齐应用审计与变更历史的兜底分区和预建分区（ADR-525：升级不再只依赖每日维护任务）。
func TestUpgradeSystemTablesEnsuresPartitions(t *testing.T) {
	now := time.Now().UTC()
	// 用当前时间安装，预建分区与随后 UpgradeSystemTables 的 time.Now() 处于同一周期；
	// 否则安装固定时间（2026-12-10）与真实时间跨月后，要删除的“远期分区”根本不存在。
	env, names := provisionAt(t, now)
	ctx := context.Background()
	key := names.Schema[len("app_"):]
	// +2 个月留一个月余量，测试跨月运行时仍落在安装与升级两边的预建范围内。
	future := time.Date(now.Year(), now.Month()+2, 1, 0, 0, 0, 0, time.UTC).Format("200601")
	drop := []string{"audit_default", "record_history_default", "audit_" + future, "record_history_" + future}
	err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		for _, p := range drop {
			if _, err := tx.Exec(ctx, `DROP TABLE `+names.SysSchema+`.`+p); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: store.RoleMigrator}, func(ctx context.Context, tx pgx.Tx) error {
		return sysdb.UpgradeSystemTables(ctx, tx, key)
	}); err != nil {
		t.Fatal(err)
	}
	for _, p := range drop {
		var ok bool
		if err := env.Migrator.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace s ON s.oid = c.relnamespace
			WHERE s.nspname = $1 AND c.relname = $2)`, names.SysSchema, p).Scan(&ok); err != nil || !ok {
			t.Errorf("升级后应补齐分区 %s", p)
		}
	}
}
