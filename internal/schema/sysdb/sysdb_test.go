package sysdb_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

func provision(t *testing.T) (*storetest.Env, store.AppNames) {
	t.Helper()
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	key := env.NewApp(t)
	names, _ := store.AppNamesFor(key)
	ctx := context.Background()
	for i := 0; i < 2; i++ { // 第二次执行应跳过（可续跑）
		err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
			return sysdb.CreateSystemTables(ctx, tx, key, time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
		})
		if err != nil {
			t.Fatalf("第 %d 次建系统表: %v", i+1, err)
		}
	}
	return env, names
}

func rwTx(t *testing.T, env *storetest.Env, names store.AppNames, fn func(ctx context.Context, tx pgx.Tx) error) error {
	t.Helper()
	return store.InTx(context.Background(), env.Runtime, store.TxOptions{Role: names.RWRole, Session: store.SystemSession("t")}, fn)
}

func TestCreateSystemTables(t *testing.T) {
	env, names := provision(t)
	ctx := context.Background()
	// 第 4.6 节的全部表都存在；分区表有当前与未来 3 个月的分区。
	var n int
	err := env.Migrator.QueryRow(ctx, `SELECT count(*) FROM pg_class c JOIN pg_namespace s ON s.oid = c.relnamespace
		WHERE s.nspname = $1 AND c.relkind IN ('r','p') AND c.relname = ANY ($2)`, names.SysSchema, sysdb.Tables).Scan(&n)
	if err != nil || n != len(sysdb.Tables) || len(sysdb.Tables) != 28 {
		t.Fatalf("系统表 %d / %d: %v", n, len(sysdb.Tables), err)
	}
	for _, p := range []string{"audit_202612", "audit_202703", "record_history_202612", "record_history_202703"} {
		var ok bool
		if err := env.Migrator.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace s ON s.oid = c.relnamespace
			WHERE s.nspname = $1 AND c.relname = $2)`, names.SysSchema, p).Scan(&ok); err != nil || !ok {
			t.Errorf("缺少分区 %s", p)
		}
	}
	// 初始状态：快照 0（空模型）与 current_state。
	err = rwTx(t, env, names, func(ctx context.Context, tx pgx.Tx) error {
		st, err := sysdb.GetState(ctx, tx, names)
		if err != nil {
			return err
		}
		if st.SnapshotNo != 0 || st.PublishedVersionNo != nil || st.OpenMigrationID != nil {
			t.Errorf("初始状态 = %+v", st)
		}
		snap, err := sysdb.GetSnapshot(ctx, tx, names, 0)
		if err != nil {
			return err
		}
		if snap.Reason != "provision" || !json.Valid(snap.Model) {
			t.Errorf("快照 0 = %+v", snap)
		}
		var r string
		if err := tx.QueryRow(ctx, `SELECT `+names.SysSchema+`.round_half_even(2.5, 0)::text`).Scan(&r); err != nil || r != "2" {
			t.Errorf("round_half_even = %s %v", r, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// rw 只有第 4.6 节的权限：migration_step 只读。
	err = rwTx(t, env, names, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM `+names.SysSchema+`.migration_step`)
		return err
	})
	if err == nil {
		t.Fatal("rw 不应能写 migration_step")
	}
}

func TestDraftAndVersions(t *testing.T) {
	env, names := provision(t)
	actor := uuid.Must(uuid.NewV7())
	now := time.Now().UTC().Truncate(time.Microsecond)
	var draftID uuid.UUID
	err := rwTx(t, env, names, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := sysdb.GetDraft(ctx, tx, names); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("没有草稿时应返回 ErrNotFound: %v", err)
		}
		v := &sysdb.Version{Content: json.RawMessage(`{"resources":[]}`), Sources: map[string]string{"app_1": "a: 1\n"}, ContentHash: "h1", UpdatedBy: actor, UpdatedAt: now}
		if err := sysdb.SaveDraft(ctx, tx, names, v); err != nil {
			return err
		}
		draftID = v.ID
		v2 := &sysdb.Version{Content: json.RawMessage(`{"resources":[{"kind":"Application"}]}`), Sources: map[string]string{"app_1": "b: 2\n"}, ContentHash: "h2", UpdatedBy: actor, UpdatedAt: now}
		if err := sysdb.SaveDraft(ctx, tx, names, v2); err != nil {
			return err
		}
		if v2.ID != draftID {
			t.Errorf("同一应用只有一个草稿：应更新已有草稿")
		}
		d, err := sysdb.GetDraft(ctx, tx, names)
		if err != nil {
			return err
		}
		if d.ContentHash != "h2" || d.Sources["app_1"] != "b: 2\n" || d.Status != "draft" || d.CreatedBy != actor || d.ParentNo != nil {
			t.Errorf("草稿 = %+v", d)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestMigrationRows(t *testing.T) {
	env, names := provision(t)
	actor := uuid.Must(uuid.NewV7())
	now := time.Now().UTC().Truncate(time.Microsecond)
	m := &sysdb.Migration{ID: "mig_01JG2K8M4N6P8R0T2V4X6Z8B1C", Kind: "publish", Status: "approved", FromSnapshotNo: 0,
		Plan: json.RawMessage(`{"steps":[]}`), PlanText: "计划", Risk: "low", Options: json.RawMessage(`{}`), CreatedBy: actor, CreatedAt: now}
	err := rwTx(t, env, names, func(ctx context.Context, tx pgx.Tx) error {
		return sysdb.InsertMigration(ctx, tx, names, m)
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	err = store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.MigratorRole}, func(ctx context.Context, tx pgx.Tx) error {
		g := 1
		steps := []sysdb.Step{
			{MigrationID: m.ID, Seq: 1, Phase: "expand", TxnGroup: &g, Kind: "create_table", Statements: []string{"SELECT 1"}, DoneCheck: json.RawMessage(`{"type":"txn"}`), Status: "pending"},
			{MigrationID: m.ID, Seq: 2, Phase: "switch", Kind: "publish", Statements: []string{}, DoneCheck: json.RawMessage(`{"type":"txn"}`), Status: "pending"},
		}
		if err := sysdb.InsertSteps(ctx, tx, names, steps); err != nil {
			return err
		}
		if err := sysdb.SetStepStatus(ctx, tx, names, m.ID, 1, "done", "", now); err != nil {
			return err
		}
		if err := sysdb.SetStepStatus(ctx, tx, names, m.ID, 2, "failed", "boom", now); err != nil {
			return err
		}
		got, err := sysdb.ListSteps(ctx, tx, names, m.ID)
		if err != nil {
			return err
		}
		if len(got) != 2 || got[0].Status != "done" || got[1].Status != "failed" || got[1].Attempts != 1 || got[1].LastError == nil ||
			*got[1].LastError != "boom" || *got[0].TxnGroup != 1 || got[1].TxnGroup != nil {
			t.Errorf("步骤 = %+v", got)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	err = rwTx(t, env, names, func(ctx context.Context, tx pgx.Tx) error {
		got, err := sysdb.GetMigration(ctx, tx, names, m.ID)
		if err != nil {
			return err
		}
		if got.Status != "approved" || got.PlanText != "计划" || got.CreatedBy != actor {
			t.Errorf("迁移 = %+v", got)
		}
		list, err := sysdb.ListMigrations(ctx, tx, names, 10)
		if err != nil || len(list) != 1 || list[0].ID != m.ID {
			t.Errorf("列表 = %+v %v", list, err)
		}
		if _, err := sysdb.GetMigration(ctx, tx, names, "mig_nope"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("不存在的迁移: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestPostingEntry：过账台账 posting_entry（第 4.6 节、第 7.14 节，ADR-065）——rw 可读写不可删；
// 同一（过账, 源单, 源行, 目标）未冲销的条目唯一，冲销后可再次过账；旧应用经 UpgradeSystemTables 补表（可重复执行）。
func TestPostingEntry(t *testing.T) {
	env, names := provision(t)
	ctx := context.Background()
	if !slices.Contains(sysdb.Tables, "posting_entry") {
		t.Fatal("Tables 应包含 posting_entry")
	}
	want := []string{"id uuid not null", "posting_id text not null", "kind text not null", "source_object text not null",
		"source_id uuid not null", "source_line_id uuid", "target_object text not null", "target_id uuid not null",
		"deltas jsonb not null", "generation integer not null", "at timestamp with time zone not null", "actor uuid not null",
		"reversed_at timestamp with time zone", "reversed_by uuid"}
	src, line, target := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	insert := func(ctx context.Context, tx pgx.Tx, lineID *uuid.UUID) error {
		_, err := tx.Exec(ctx, `INSERT INTO `+names.SysSchema+`.posting_entry
			(id, posting_id, kind, source_object, source_id, source_line_id, target_object, target_id, deltas, at, actor)
			VALUES ($1, 'pst_1', 'posting', 'obj_in', $2, $3, 'obj_bal', $4, '{"qty":"1"}', now(), $5)`,
			uuid.Must(uuid.NewV7()), src, lineID, target, contract.SystemUserID)
		return err
	}
	check := func() {
		t.Helper()
		var got []string
		err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
			got = cols(t, tx, names.SysSchema+".posting_entry")
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("posting_entry 列 = %v", got)
		}
		for _, ix := range []string{"ux_posting_entry_active", "ix_posting_entry_source", "ix_posting_entry_target"} {
			var ok bool
			if err := env.Migrator.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_indexes WHERE schemaname = $1 AND indexname = $2)`,
				names.SysSchema, ix).Scan(&ok); err != nil || !ok {
				t.Fatalf("缺少索引 %s: %v", ix, err)
			}
		}
		err = rwTx(t, env, names, func(ctx context.Context, tx pgx.Tx) error {
			if err := insert(ctx, tx, &line); err != nil {
				return fmt.Errorf("首次过账: %w", err)
			}
			if err := insert(ctx, tx, nil); err != nil { // 表头级过账（无源行）与明细行互不冲突
				return fmt.Errorf("表头过账: %w", err)
			}
			_, err := tx.Exec(ctx, "SAVEPOINT s")
			if err != nil {
				return err
			}
			if err := insert(ctx, tx, &line); err == nil {
				t.Error("同一源行未冲销时不应能再次过账")
			}
			if _, err := tx.Exec(ctx, "ROLLBACK TO SAVEPOINT s"); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE `+names.SysSchema+`.posting_entry SET reversed_at = now(), reversed_by = $1 WHERE source_line_id = $2`,
				contract.SystemUserID, line); err != nil {
				return fmt.Errorf("冲销: %w", err)
			}
			if err := insert(ctx, tx, &line); err != nil {
				return fmt.Errorf("冲销后再次过账: %w", err)
			}
			return fmt.Errorf("回滚")
		})
		if err == nil || err.Error() != "回滚" {
			t.Fatalf("rw 读写 posting_entry: %v", err)
		}
	}
	check()
	err := rwTx(t, env, names, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM `+names.SysSchema+`.posting_entry`)
		return err
	})
	if err == nil {
		t.Fatal("rw 不应能删除 posting_entry")
	}
	// 模拟旧应用：删表后升级两次。
	err = store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DROP TABLE `+names.SysSchema+`.posting_entry`)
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
