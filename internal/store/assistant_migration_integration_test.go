package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// 迁移 0002：AI 助手会话表（第 4.5.8 节、第 14.5 节）。
func TestAssistantTablesMigration(t *testing.T) {
	d := newDeployment(t)
	ctx := context.Background()
	sdb := mustConnect(t, withUser(t, d.superDSN, "postgres", "postgres", d.db))
	defer sdb.Close(ctx)

	if d.res.SchemaVersion < 2 {
		t.Fatalf("平台库结构版本 = %d，应包含 0002", d.res.SchemaVersion)
	}
	cols := queryStrings(t, sdb, `SELECT attname::text || ' ' || format_type(atttypid, atttypmod) || CASE WHEN attnotnull THEN ' not null' ELSE '' END
FROM pg_attribute WHERE attrelid = 'platform.assistant_conversation'::regclass AND attnum > 0 AND NOT attisdropped ORDER BY attnum`)
	want := []string{"id uuid not null", "app text", "user_id uuid not null", "title text not null",
		"clarify_rounds integer not null", "created_at timestamp with time zone not null", "updated_at timestamp with time zone not null",
		"kind text not null", "command_rule jsonb", // 0021：会话级命令允许规则（ADR-242）
		"title_source text not null", // 0041：标题来源（ADR-333）
		"batch_rules jsonb"}          // 0052：会话内批量免确认规则（ADR-388）
	if !slices.Equal(cols, want) {
		t.Fatalf("assistant_conversation 列 = %v", cols)
	}
	cols = queryStrings(t, sdb, `SELECT attname::text || ' ' || format_type(atttypid, atttypmod) || CASE WHEN attnotnull THEN ' not null' ELSE '' END
FROM pg_attribute WHERE attrelid = 'platform.assistant_message'::regclass AND attnum > 0 AND NOT attisdropped ORDER BY attnum`)
	want = []string{"conversation_id uuid not null", "seq integer not null", "role text not null", "content jsonb not null",
		"idempotency_key text", "result jsonb", "created_at timestamp with time zone not null",
		"superseded_at timestamp with time zone"} // 0041：编辑重发后被替换（ADR-332）
	if !slices.Equal(cols, want) {
		t.Fatalf("assistant_message 列 = %v", cols)
	}
	idx := queryStrings(t, sdb, `SELECT indexname::text FROM pg_indexes WHERE schemaname = 'platform' AND tablename LIKE 'assistant\_%'
  AND tablename !~ '_p[0-9]{2}$' ORDER BY 1`) // 不含哈希分区上的索引（ADR-531）
	if !slices.Equal(idx, []string{"assistant_conversation_pkey", "assistant_feedback_pkey", "assistant_message_pkey", "ix_assistant_conversation_user",
		"ix_assistant_feedback_conversation", "ix_assistant_feedback_updated", "ux_assistant_message_idem"}) {
		t.Fatalf("索引 = %v", idx)
	}

	// 平台运行时角色可读写；外键级联删除；同一会话的幂等键唯一
	rt := newPool(t, d.runtimeDSN)
	conv := uuid.Must(uuid.NewV7())
	now := time.Now()
	err := InTx(ctx, rt, TxOptions{Role: RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO platform.assistant_conversation (id, app, user_id, title, clarify_rounds, created_at, updated_at)
VALUES ($1, 'crm', $2, 't', 0, $3, $3)`, conv, d.res.AdminUserID, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO platform.assistant_message (conversation_id, seq, role, content, idempotency_key, result, created_at)
VALUES ($1, 1, 'user', '[]', NULL, NULL, $2), ($1, 2, 'assistant', '[]', NULL, NULL, $2), ($1, 3, 'assistant', '[]', 'k1', '{}', $2)`, conv, now); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE platform.assistant_conversation SET clarify_rounds = 1 WHERE id = $1`, conv)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	err = InTx(ctx, rt, TxOptions{Role: RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.assistant_message (conversation_id, seq, role, content, idempotency_key, created_at) VALUES ($1, 4, 'user', '[]', 'k1', now())`, conv)
		return err
	})
	var pe *pgconn.PgError
	if !errors.As(err, &pe) || pe.Code != "23505" {
		t.Fatalf("重复幂等键应违反唯一约束: %v", err)
	}
	err = InTx(ctx, rt, TxOptions{Role: RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM platform.assistant_conversation WHERE id = $1`, conv); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.assistant_message WHERE conversation_id = $1`, conv).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			t.Errorf("删除会话后消息应级联删除，剩余 %d", n)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
