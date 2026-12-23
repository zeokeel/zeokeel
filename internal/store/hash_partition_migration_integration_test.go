package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// hashPartitionTables 是迁移 0080_partition_hash_owner（ADR-531）改为按所属对象哈希分区的表及其分区列。
var hashPartitionTables = []struct{ table, key string }{
	{"assistant_message", "conversation_id"},
	{"agent_task_event", "task_id"},
	{"agent_turn_record", "task_id"},
	{"agent_checkpoint", "task_id"},
	{"agent_shell_job", "task_id"},
	{"todo", "user_id"},
	{"kb_page_version", "page_id"},
}

// 迁移 0080：复制数据到 32 个哈希分区；约束、索引、外键、权限照旧；按唯一索引 upsert 照常。
func TestHashPartitionMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	all, err := PlatformMigrations()
	if err != nil {
		t.Fatal(err)
	}
	idx := slices.IndexFunc(all, func(m Migration) bool { return m.Name == "partition_hash_owner" })
	if idx < 0 || all[idx].Version != 80 {
		t.Fatal("缺少迁移 0080_partition_hash_owner")
	}
	c := newCluster(t)
	ctx := context.Background()
	admin := mustConnect(t, c.adminDSN)
	defer admin.Close(ctx)
	opts := testBootstrapOptions()
	opts.Migrations = all[:idx]
	res, err := Bootstrap(ctx, admin, opts)
	if err != nil {
		t.Fatal(err)
	}
	sdb := mustConnect(t, withUser(t, c.superDSN, "postgres", "postgres", c.db))
	defer sdb.Close(ctx)

	now := time.Now().UTC()
	const insertTodo = `INSERT INTO platform.todo AS t (id, user_id, source, system, env, ref_id, title, status, created_at, updated_at)
VALUES ($1, $2, 'external', 'sys', 'prod', $3, $4, 'open', $5, $5)
ON CONFLICT (source, (coalesce(app_key, system)), env, ref_id, user_id) DO UPDATE SET title = EXCLUDED.title`
	for i := range 50 {
		if _, err := sdb.Exec(ctx, insertTodo, uuid.New(), res.AdminUserID, "ref"+string(rune('a'+i%26))+string(rune('a'+i/26)), "t", now); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := UpgradePlatform(ctx, admin, all); err != nil {
		t.Fatalf("升级: %v", err)
	}

	for _, tb := range hashPartitionTables {
		var strategy string
		var parts int
		if err := sdb.QueryRow(ctx, `SELECT pt.partstrat, (SELECT count(*) FROM pg_inherits WHERE inhparent = pt.partrelid)
FROM pg_partitioned_table pt WHERE pt.partrelid = to_regclass($1)`, "platform."+tb.table).Scan(&strategy, &parts); err != nil {
			t.Fatalf("%s 应为分区表: %v", tb.table, err)
		}
		if strategy != "h" || parts != 32 {
			t.Fatalf("%s 应为 32 个哈希分区：%s %d", tb.table, strategy, parts)
		}
		if k, err := partitionKey(ctx, sdb, PartitionTable{Schema: PlatformSchema, Table: tb.table}); err != nil || k != tb.key {
			t.Fatalf("%s 的分区列应为 %s：%s %v", tb.table, tb.key, k, err)
		}
		var priv bool
		if err := sdb.QueryRow(ctx, `SELECT has_table_privilege($1, $2, 'SELECT, INSERT, UPDATE, DELETE')`, RolePlatformRW, "platform."+tb.table).Scan(&priv); err != nil || !priv {
			t.Fatalf("%s：运行时角色应能读写: %v", tb.table, err)
		}
		if regExistsOn(t, sdb, "platform."+tb.table+"_old") {
			t.Fatalf("%s：复制后应删掉原表", tb.table)
		}
	}
	var n int
	if err := sdb.QueryRow(ctx, `SELECT count(*) FROM platform.todo WHERE user_id = $1`, res.AdminUserID).Scan(&n); err != nil || n != 50 {
		t.Fatalf("待办应全部复制: %d %v", n, err)
	}

	// 以运行时角色：按唯一索引 upsert 待办；外键仍然生效
	err = pgx.BeginFunc(ctx, sdb, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL ROLE `+RolePlatformRW); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, insertTodo, uuid.New(), res.AdminUserID, "refaa", "改名", now); err != nil {
			return err
		}
		var title string
		if err := tx.QueryRow(ctx, `SELECT title FROM platform.todo WHERE user_id = $1 AND ref_id = 'refaa'`, res.AdminUserID).Scan(&title); err != nil || title != "改名" {
			t.Errorf("upsert 应更新原行: %q %v", title, err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("以运行时角色读写: %v", err)
	}
	if _, err := sdb.Exec(ctx, `INSERT INTO platform.assistant_message (conversation_id, seq, role, content, created_at) VALUES ($1, 1, 'user', '{}', now())`, uuid.New()); err == nil {
		t.Fatal("外键应仍然生效：不存在的对话不能写消息")
	}
}
