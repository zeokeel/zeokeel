package store

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// 迁移 0082_task_parent_index（ADR-541）：agent_task 按 parent_task_id 查子任务（计数、列表、认领，以及删除主任务时的
// 外键级联）走索引，不在 32 个分区里逐个全表扫描。
func TestTaskParentIndexMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	all, err := PlatformMigrations()
	if err != nil {
		t.Fatal(err)
	}
	idx := slices.IndexFunc(all, func(m Migration) bool { return m.Name == "task_parent_index" })
	if idx < 0 || all[idx].Version != 82 {
		t.Fatal("缺少迁移 0082_task_parent_index")
	}
	c := newCluster(t)
	ctx := context.Background()
	admin := mustConnect(t, c.adminDSN)
	defer admin.Close(ctx)
	opts := testBootstrapOptions()
	opts.Migrations = all
	if _, err := Bootstrap(ctx, admin, opts); err != nil {
		t.Fatal(err)
	}
	sdb := mustConnect(t, withUser(t, c.superDSN, "postgres", "postgres", c.db))
	defer sdb.Close(ctx)

	var def string
	if err := sdb.QueryRow(ctx, `SELECT indexdef FROM pg_indexes WHERE schemaname = 'platform' AND indexname = 'ix_task_parent'`).Scan(&def); err != nil {
		t.Fatalf("缺少索引 ix_task_parent: %v", err)
	}
	if !strings.Contains(def, "(parent_task_id, created_at)") || !strings.Contains(def, "WHERE (parent_task_id IS NOT NULL)") {
		t.Fatalf("索引定义 %s", def)
	}
	// 空表上规划器可能选顺序扫描：关掉顺序扫描后，子任务查询应落在 ix_task_parent 的各分区索引上
	for _, q := range []string{
		`SELECT count(*) FROM platform.agent_task WHERE parent_task_id = '01900000-0000-7000-8000-000000000001'::uuid AND state = 'running'`,
		`SELECT id FROM platform.agent_task WHERE parent_task_id = '01900000-0000-7000-8000-000000000001'::uuid
AND created_at = (SELECT max(created_at) FROM platform.agent_task WHERE parent_task_id = '01900000-0000-7000-8000-000000000001'::uuid) ORDER BY id`,
	} {
		tx, err := sdb.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `SET LOCAL enable_seqscan = off`); err != nil {
			t.Fatal(err)
		}
		rows, err := tx.Query(ctx, `EXPLAIN (COSTS OFF) `+q)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var l string
			if err := rows.Scan(&l); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, l)
		}
		rows.Close()
		_ = tx.Rollback(ctx)
		if p := strings.Join(plan, "\n"); !strings.Contains(p, "parent") || strings.Contains(p, "Seq Scan") {
			t.Errorf("子任务查询未走 ix_task_parent：\n%s", p)
		}
	}
}
