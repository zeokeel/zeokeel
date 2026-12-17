package sysdb_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

func cols(t *testing.T, q store.DBTX, table string) []string {
	t.Helper()
	rows, err := q.Query(context.Background(), `SELECT attname::text || ' ' || format_type(atttypid, atttypmod) || CASE WHEN attnotnull THEN ' not null' ELSE '' END
FROM pg_attribute WHERE attrelid = $1::regclass AND attnum > 0 AND NOT attisdropped ORDER BY attnum`, table)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// v2：intercepted_effect（第 4.6.1 节）与 approval_task.substituted_for（第 11.5.1 节）；
// 已有应用经 UpgradeSystemTables 补列补表（可重复执行）。
func TestV2SystemTables(t *testing.T) {
	env, names := provision(t)
	ctx := context.Background()
	if !slices.Contains(sysdb.Tables, "intercepted_effect") {
		t.Fatal("Tables 应包含 intercepted_effect")
	}
	wantIE := []string{"id uuid not null", "at timestamp with time zone not null", "kind text not null", "source text not null",
		"target text not null", "summary jsonb not null", "record_ids uuid[]", "flow_instance_id uuid"}
	check := func() {
		t.Helper()
		var ie, at []string
		err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
			ie, at = cols(t, tx, names.SysSchema+".intercepted_effect"), cols(t, tx, names.SysSchema+".approval_task")
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(ie, wantIE) {
			t.Fatalf("intercepted_effect 列 = %v", ie)
		}
		if !slices.Contains(at, "substituted_for uuid") {
			t.Fatalf("approval_task 缺少 substituted_for：%v", at)
		}
		var idx bool
		if err := env.Migrator.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_indexes WHERE schemaname = $1 AND indexname = 'ix_intercepted_effect_at')`,
			names.SysSchema).Scan(&idx); err != nil || !idx {
			t.Fatalf("缺少索引 ix_intercepted_effect_at: %v", err)
		}
		// rw 只有 SELECT, INSERT（第 4.6 节）
		err = rwTx(t, env, names, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO `+names.SysSchema+`.intercepted_effect (id, at, kind, source, target, summary) VALUES ($1, now(), 'webhook', 'erp', 'https://erp.example.com/hook', '{}')`,
				uuid.Must(uuid.NewV7()))
			return err
		})
		if err != nil {
			t.Fatalf("rw 插入 intercepted_effect: %v", err)
		}
		err = rwTx(t, env, names, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM `+names.SysSchema+`.intercepted_effect`)
			return err
		})
		if err == nil {
			t.Fatal("rw 不应能删除 intercepted_effect")
		}
	}
	check()
	// 模拟旧应用：删掉新表与新列后升级。
	err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DROP TABLE `+names.SysSchema+`.intercepted_effect`); err != nil {
			return fmt.Errorf("drop table: %w", err)
		}
		if _, err := tx.Exec(ctx, `ALTER TABLE `+names.SysSchema+`.approval_task DROP COLUMN substituted_for`); err != nil {
			return fmt.Errorf("drop column: %w", err)
		}
		return nil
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

// 测试环境的系统表与正式版同一 DDL（第 4.6 节），以 <sk> 代入。
func TestSystemTablesTestEnv(t *testing.T) {
	env, prod := provision(t)
	ctx := context.Background()
	ref := store.AppRef(prod.Key, contract.EnvTest)
	tn, _ := store.AppNamesFor(ref)
	for _, f := range []func(context.Context, store.DBTX, string) error{store.CreateAppRoles, store.CreateAppSchemas} {
		if err := f(ctx, env.Migrator, ref); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.GrantAppPrivileges(ctx, env.Migrator, ref); err != nil {
		t.Fatal(err)
	}
	err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: tn.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		return sysdb.CreateSystemTables(ctx, tx, ref, time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
	})
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := env.Migrator.QueryRow(ctx, `SELECT count(*) FROM pg_class c JOIN pg_namespace s ON s.oid = c.relnamespace
		WHERE s.nspname = $1 AND c.relkind IN ('r','p') AND c.relname = ANY ($2)`, tn.SysSchema, sysdb.Tables).Scan(&n); err != nil || n != len(sysdb.Tables) {
		t.Fatalf("测试环境系统表 %d / %d: %v", n, len(sysdb.Tables), err)
	}
	var r string
	err = rwTx(t, env, tn, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT `+tn.SysSchema+`.round_half_even(2.5, 0)::text`).Scan(&r)
	})
	if err != nil || r != "2" {
		t.Fatalf("测试环境 round_half_even = %s %v", r, err)
	}
}
