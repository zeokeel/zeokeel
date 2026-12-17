package platform

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
	platformmigrations "github.com/zeokeel/zeokeel/migrations/platform"
)

// ADR-295 迁移 0032：升级前以 type=approval 记录的本人确认改写为 confirmation（任务行与 state_change 事件），审批流不变。
func TestMigration0032RewritesLegacyConfirmationWaits(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	confID := uuid.Must(uuid.NewV7()).String()
	apprID := uuid.Must(uuid.NewV7()).String()
	conf := waitOnApproval(t, e, WaitingApproval, confID, "crm.customer.update") // 旧数据：本人确认也记为 approval
	appr := waitOnApproval(t, e, WaitingApproval, apprID, "crm.contract.publish")
	// 旧数据里本人确认的 tool_result 事件带 confirmationId（运行时写入），审批流带 approvalInstanceId。
	e.exec(t, `INSERT INTO platform.agent_task_event (task_id, seq, at, type, payload)
SELECT $1, COALESCE(max(seq), 0) + 1, now(), 'tool_result', jsonb_build_object('callId', 'call-1', 'pending', 'confirmation', 'confirmationId', $2::text)
FROM platform.agent_task_event WHERE task_id = $1`, conf.ID, confID)
	sqlText, err := platformmigrations.FS.ReadFile("0032_agent_waiting_confirmation.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MigratorTx(ctx, e.env.Migrator, store.MigratorTxOptions{Role: store.RolePlatformOwner}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, string(sqlText))
		return err
	}); err != nil {
		t.Fatalf("执行迁移 0032: %v", err)
	}
	typeOf := func(id uuid.UUID) string {
		var s string
		e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT waiting_for->>'type' FROM platform.agent_task WHERE id = $1`, id).Scan(&s)
		})
		return s
	}
	if typeOf(conf.ID) != "confirmation" || typeOf(appr.ID) != "approval" {
		t.Fatalf("任务行改写错误：确认=%s 审批=%s", typeOf(conf.ID), typeOf(appr.ID))
	}
	ev := func(id uuid.UUID, typ string) int {
		return e.count(t, `SELECT count(*) FROM platform.agent_task_event WHERE task_id = $1 AND type = 'state_change' AND payload->'waitingFor'->>'type' = $2`, id, typ)
	}
	if ev(conf.ID, "confirmation") != 1 || ev(conf.ID, "approval") != 0 || ev(appr.ID, "approval") != 1 {
		t.Fatalf("事件改写错误：确认 c=%d a=%d；审批 a=%d", ev(conf.ID, "confirmation"), ev(conf.ID, "approval"), ev(appr.ID, "approval"))
	}
}
