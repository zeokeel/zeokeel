package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

// 迁移 0081_partition_entities（ADR-534）：被外键引用的实体表改为 32 个哈希分区，引用它们的外键指向新表并照常级联；
// 不含分区键的唯一约束移到辅助表，约束名不变。
func TestEntityPartitionMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	all, err := PlatformMigrations()
	if err != nil {
		t.Fatal(err)
	}
	idx := slices.IndexFunc(all, func(m Migration) bool { return m.Name == "partition_entities" })
	if idx < 0 || all[idx].Version != 81 {
		t.Fatal("缺少迁移 0081_partition_entities")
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

	now := time.Now()
	conv := uuid.Must(uuid.NewV7())
	if _, err := sdb.Exec(ctx, `INSERT INTO platform.assistant_conversation (id, app, user_id, title, clarify_rounds, created_at, updated_at)
VALUES ($1, 'crm', $2, 't', 0, $3, $3)`, conv, res.AdminUserID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := sdb.Exec(ctx, `INSERT INTO platform.assistant_message (conversation_id, seq, role, content, created_at) VALUES ($1, 1, 'user', '[]', $2)`, conv, now); err != nil {
		t.Fatal(err)
	}

	if _, err := UpgradePlatform(ctx, admin, all); err != nil {
		t.Fatalf("升级: %v", err)
	}

	for _, tb := range []struct{ table, key string }{
		{"assistant_conversation", "id"}, {"agent_task", "id"}, {"bot_conversation", "id"}, {"bot_message", "conversation_id"},
	} {
		var strategy string
		var parts int
		if err := sdb.QueryRow(ctx, `SELECT pt.partstrat, (SELECT count(*) FROM pg_inherits WHERE inhparent = pt.partrelid)
FROM pg_partitioned_table pt WHERE pt.partrelid = to_regclass($1)`, "platform."+tb.table).Scan(&strategy, &parts); err != nil || strategy != "h" || parts != HashPartitions {
			t.Fatalf("%s 应为 %d 个哈希分区: %s %d %v", tb.table, HashPartitions, strategy, parts, err)
		}
		if k, err := partitionKey(ctx, sdb, PartitionTable{Schema: PlatformSchema, Table: tb.table}); err != nil || k != tb.key {
			t.Fatalf("%s 的分区列应为 %s：%s %v", tb.table, tb.key, k, err)
		}
		var priv bool
		if err := sdb.QueryRow(ctx, `SELECT has_table_privilege($1, $2, 'SELECT, INSERT, UPDATE, DELETE')`, RolePlatformRW, "platform."+tb.table).Scan(&priv); err != nil || !priv {
			t.Fatalf("%s：运行时角色应能读写: %v", tb.table, err)
		}
	}
	// 辅助表沿用原约束名
	for _, con := range []string{"ux_task_session_executing", "ux_task_spawn_key", "ux_bot_conversation_peer", "ux_bot_message_external"} {
		var n int
		if err := sdb.QueryRow(ctx, `SELECT count(*) FROM pg_constraint c JOIN pg_namespace n ON n.oid = c.connamespace
WHERE n.nspname = 'platform' AND c.conname = $1 AND c.contype = 'p'`, con).Scan(&n); err != nil || n != 1 {
			t.Fatalf("应有辅助表主键 %s: %d %v", con, n, err)
		}
	}
	// 引用实体表的外键都指向新的分区表（没有指向已删原表的外键）
	var dangling int
	if err := sdb.QueryRow(ctx, `SELECT count(*) FROM pg_constraint WHERE contype = 'f' AND confrelid::regclass::text LIKE '%\_old'`).Scan(&dangling); err != nil || dangling != 0 {
		t.Fatalf("不应有指向原表的外键: %d %v", dangling, err)
	}
	var perPartition int
	if err := sdb.QueryRow(ctx, `SELECT count(*) FROM pg_constraint WHERE contype = 'f' AND conparentid = 0
AND confrelid::regclass::text ~ '_p[0-9]{2}$'`).Scan(&perPartition); err != nil || perPartition != 0 {
		t.Fatalf("不应有直接指向单个分区的外键: %d %v", perPartition, err)
	}
	var fks int
	if err := sdb.QueryRow(ctx, `SELECT count(*) FROM pg_constraint WHERE contype = 'f' AND conparentid = 0 AND confrelid = 'platform.agent_task'::regclass`).Scan(&fks); err != nil || fks < 8 {
		t.Fatalf("引用 agent_task 的外键应重建: %d %v", fks, err)
	}
	// 数据保留；删除对话时消息照常级联删除
	var n int
	if err := sdb.QueryRow(ctx, `SELECT count(*) FROM platform.assistant_message WHERE conversation_id = $1`, conv).Scan(&n); err != nil || n != 1 {
		t.Fatalf("消息应保留: %d %v", n, err)
	}
	if _, err := sdb.Exec(ctx, `DELETE FROM platform.assistant_conversation WHERE id = $1`, conv); err != nil {
		t.Fatal(err)
	}
	if err := sdb.QueryRow(ctx, `SELECT count(*) FROM platform.assistant_message WHERE conversation_id = $1`, conv).Scan(&n); err != nil || n != 0 {
		t.Fatalf("删除对话应级联删除消息: %d %v", n, err)
	}
}
