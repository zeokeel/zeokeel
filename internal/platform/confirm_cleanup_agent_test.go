package platform

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// 审计第十轮高 1：生产清理（CleanupConfirmations）对 approved 超时的 Agent 确认按幂等表恢复 executed 并写 agent_result；
// 关联任务仍持有新鲜执行占位时跳过（不抢先判失败），释放后再恢复。
func TestCleanupConfirmationsAgentResultAndFreshGuard(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := e.seedUser(t, uniq("cleanup_agent_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	capID := "platform.user.update"
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"更新用户 u1"}]}]}`)}); err != nil {
		t.Fatal(err)
	}
	recordWaitingToolUse(t, e, task.ID, "call-1", capID, `{"id":"u1"}`)
	if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{{ID: "call-1", CapabilityID: capID, SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	c := newConfirmation(user, "agent:"+task.ID.String(), capID, `{"idempotency_key":"kk-agent","id":"u1"}`)
	if err := e.svc.CreateConfirmation(ctx, c); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
		Waiting: &WaitingFor{Type: WaitingApproval, ID: c.ID.String()},
	}); err != nil {
		t.Fatal(err)
	}
	// 确认已 approved 超 5 分钟；幂等表已 done（副作用已执行、回写前崩溃）。
	e.exec(t, `UPDATE platform.pending_confirmation SET status = 'approved', decided_at = now() - interval '6 minutes', expires_at = now() + interval '1 hour' WHERE id = $1`, c.ID)
	e.exec(t, `INSERT INTO platform.idempotency (principal_id, client_id, capability_id, key, args_hash, status, result, created_at)
VALUES ($1, $2, $3, $4, 'h', 'done', '{"id":"u1","updated":true}', now())`,
		user, "agent:"+task.ID.String(), capID, "kk-agent")

	// 任务仍持有新鲜执行占位（回灌/执行中）：清理不得把确认置 failed。
	fresh := newAgentExecutionToken("confirmation", c.ID.String(), time.Now())
	e.exec(t, `UPDATE platform.agent_task SET used = jsonb_set(COALESCE(used,'{}'::jsonb), '{executing}', to_jsonb($2::text)) WHERE id = $1`, task.ID, fresh)
	st, err := e.svc.CleanupConfirmations(ctx)
	if err != nil {
		t.Fatalf("CleanupConfirmations: %v", err)
	}
	if st.Failed != 0 || st.Recovered != 0 {
		t.Fatalf("新鲜占位期间不应恢复/判失败: %+v", st)
	}
	var status string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT status FROM platform.pending_confirmation WHERE id = $1`, c.ID).Scan(&status)
	})
	if status != "approved" {
		t.Fatalf("新鲜占位期间确认应保持 approved，实际 %s", status)
	}

	// 释放占位后再次清理：按幂等表恢复 executed，并写 agent_result（供 Agent 回灌/补偿）。
	e.exec(t, `UPDATE platform.agent_task SET used = COALESCE(used,'{}'::jsonb) - 'executing' WHERE id = $1`, task.ID)
	st, err = e.svc.CleanupConfirmations(ctx)
	if err != nil {
		t.Fatalf("CleanupConfirmations 2: %v", err)
	}
	if st.Recovered < 1 {
		t.Fatalf("应恢复至少 1 条 executed: %+v", st)
	}
	var gotStatus, agentResult, result string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT status, result::text, COALESCE(agent_result::text, '') FROM platform.pending_confirmation WHERE id = $1`, c.ID).
			Scan(&gotStatus, &result, &agentResult)
	})
	if gotStatus != "executed" || !strings.Contains(agentResult, `"updated": true`) || !strings.Contains(result, `"id"`) {
		t.Fatalf("恢复结果异常: status=%s result=%s agent_result=%s", gotStatus, result, agentResult)
	}
	// 确认已 executed 且任务仍 waiting_approval：ResumeStaleAgentConfirmations 应能按 agent_result 回灌完整结果（含 updated）。
	if n := e.svc.ResumeStaleAgentConfirmations(ctx, 10); n < 1 {
		t.Fatalf("应补偿回灌至少 1 条，实际 %d", n)
	}
	cur, _ := e.svc.GetTask(ctx, task.ID)
	if cur.State != TaskRunning {
		t.Fatalf("补偿后任务应 running: %s", cur.State)
	}
	turns, _ := e.svc.ListTurns(ctx, task.ID)
	if len(turns) == 0 || len(turns[0].ToolCalls) == 0 || !strings.Contains(string(turns[0].ToolCalls[0].Result), `"updated": true`) {
		t.Fatalf("回灌应保留完整结果（agent_result）: %+v", turns)
	}
}
