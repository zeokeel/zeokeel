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
	return provisionAt(t, time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
}

// provisionAt 以指定时间建立应用系统表；需要按真实当前时间验证升级预建分区的用例使用 provisionAt。
func provisionAt(t *testing.T, now time.Time) (*storetest.Env, store.AppNames) {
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
			return sysdb.CreateSystemTables(ctx, tx, key, now)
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
	if err != nil || n != len(sysdb.Tables) || len(sysdb.Tables) != 29 {
		t.Fatalf("系统表 %d / %d: %v", n, len(sysdb.Tables), err)
	}
	for _, p := range []string{"audit_202612", "audit_202703", "record_history_202612", "record_history_202703", "audit_default", "record_history_default"} {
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

// 草稿按资源双写（ADR-511）：整份 sources 照旧写，另把每个资源写进 dsl_resource；读取时两者一致才用逐资源行，
// 旧版本程序只改了 sources（回退场景）时自动回到整份 sources。旧应用经 UpgradeSystemTables 补表与列（可重复执行）。
func TestDraftResourceRows(t *testing.T) {
	env, names := provision(t)
	ctx := context.Background()
	if !slices.Contains(sysdb.Tables, "dsl_resource") {
		t.Fatal("Tables 应包含 dsl_resource")
	}
	actor := uuid.Must(uuid.NewV7())
	now := time.Now().UTC().Truncate(time.Microsecond)
	rows := func(tx pgx.Tx) map[string]string {
		t.Helper()
		r, err := tx.Query(ctx, `SELECT resource_id, source FROM `+names.SysSchema+`.dsl_resource`)
		if err != nil {
			t.Fatal(err)
		}
		m, err := pgx.CollectRows(r, func(row pgx.CollectableRow) (kv [2]string, err error) {
			err = row.Scan(&kv[0], &kv[1])
			return kv, err
		})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, kv := range m {
			out[kv[0]] = kv[1]
		}
		return out
	}
	run := func() {
		t.Helper()
		err := rwTx(t, env, names, func(ctx context.Context, tx pgx.Tx) error {
			v := &sysdb.Version{Content: json.RawMessage(`{}`), Sources: map[string]string{"app_1": "a: 1\n", "obj_1": "o: 1\n", "obj_2": "o: 2\n"},
				ContentHash: "h1", UpdatedBy: actor, UpdatedAt: now}
			if err := sysdb.SaveDraft(ctx, tx, names, v); err != nil {
				return err
			}
			v.Sources = map[string]string{"app_1": "a: 1\n", "obj_1": "o: 1 # 改\n", "obj_3": "o: 3\n"}
			if err := sysdb.SaveDraft(ctx, tx, names, v); err != nil {
				return err
			}
			if got := rows(tx); fmt.Sprint(got) != fmt.Sprint(v.Sources) {
				t.Errorf("dsl_resource = %v，应为 %v", got, v.Sources)
			}
			src, err := sysdb.GetDraftResource(ctx, tx, names, "obj_1")
			if err != nil || src != "o: 1 # 改\n" {
				t.Errorf("GetDraftResource = %q, %v", src, err)
			}
			if _, err := sysdb.GetDraftResource(ctx, tx, names, "obj_2"); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("已删除的资源应返回 ErrNotFound: %v", err)
			}
			// 逐资源行与整份 sources 一致时读逐资源行：改行内容（模拟）应被读到。
			if _, err := tx.Exec(ctx, `UPDATE `+names.SysSchema+`.dsl_resource SET source = E'o: 1 # 行\n' WHERE resource_id = 'obj_1'`); err != nil {
				return err
			}
			d, err := sysdb.GetDraft(ctx, tx, names)
			if err != nil {
				return err
			}
			if d.Sources["obj_1"] != "o: 1 # 行\n" || len(d.Sources) != 3 {
				t.Errorf("一致时应读逐资源行: %v", d.Sources)
			}
			// 回退场景：旧程序只改整份 sources，逐资源行过期，读取回到整份 sources。
			if _, err := tx.Exec(ctx, `UPDATE `+names.SysSchema+`.dsl_version SET sources = '{"app_1":"old\n"}' WHERE status = 'draft'`); err != nil {
				return err
			}
			d, err = sysdb.GetDraft(ctx, tx, names)
			if err != nil {
				return err
			}
			if fmt.Sprint(d.Sources) != "map[app_1:old\n]" {
				t.Errorf("逐资源行过期时应读整份 sources: %v", d.Sources)
			}
			if _, err := sysdb.GetDraftResource(ctx, tx, names, "obj_1"); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("过期时单个资源也应按整份 sources 读: %v", err)
			}
			return sysdb.DiscardDraft(ctx, tx, names, actor, now)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	run()
	// 模拟旧应用：删表与列后升级两次，再跑一遍。
	err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DROP TABLE `+names.SysSchema+`.dsl_resource; ALTER TABLE `+names.SysSchema+`.dsl_version DROP COLUMN resources_hash`)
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
	run()
}
