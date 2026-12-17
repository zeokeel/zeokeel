package platform

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 审计修复回归：cancel/resume 幂等重放、检查点/恢复不跳过未记录副作用、恢复点序号一致、
// 孤儿恢复通知、非 waiting 目标不得携带 waiting_for（第 20.3.4、20.3.9 节）。

func TestAgentTaskCancelResumeIdempotentReplay(t *testing.T) {
	fixed := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return fixed } })
	ctx := context.Background()
	user := e.seedUser(t, uniq("agent_replay_u"))
	conv := e.seedAgentConversation(t, user)
	p := principal(user)

	// cancel：同 key 重放返回首次 {taskId,state}，副作用只执行一次
	cancelTask := e.createAgentTask(t, user, conv)
	args := map[string]any{"taskId": cancelTask.ID.String(), "idempotency_key": "cancel-replay-1"}
	r1, err := e.invoke(t, p, "platform.agent.task.cancel", args)
	if err != nil {
		t.Fatalf("首次 cancel: %v", err)
	}
	if r1.Replayed {
		t.Fatal("首次 cancel 不应标记 Replayed")
	}
	r2, err := e.invoke(t, p, "platform.agent.task.cancel", args)
	if err != nil {
		t.Fatalf("重放 cancel: %v", err)
	}
	if !r2.Replayed {
		t.Fatal("重放 cancel 应标记 Replayed")
	}
	if !jsonEqual(t, r1.Value, r2.Value) {
		t.Fatalf("cancel 重放值不一致: %#v vs %#v", r1.Value, r2.Value)
	}
	if got := e.count(t, `SELECT count(*) FROM platform.agent_task_event WHERE task_id=$1 AND type='state_change'`, cancelTask.ID); got != 1 {
		t.Fatalf("cancel 重放产生了重复事件: %d", got)
	}

	// resume：同 key 重放返回首次 {taskId,state}
	resumeTask := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: resumeTask.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: resumeTask.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled},
	}); err != nil {
		t.Fatal(err)
	}
	rargs := map[string]any{"taskId": resumeTask.ID.String(), "idempotency_key": "resume-replay-1"}
	rr1, err := e.invoke(t, p, "platform.agent.task.resume", rargs)
	if err != nil {
		t.Fatalf("首次 resume: %v", err)
	}
	if rr1.Replayed {
		t.Fatal("首次 resume 不应标记 Replayed")
	}
	rr2, err := e.invoke(t, p, "platform.agent.task.resume", rargs)
	if err != nil {
		t.Fatalf("重放 resume: %v", err)
	}
	if !rr2.Replayed {
		t.Fatal("重放 resume 应标记 Replayed")
	}
	if !jsonEqual(t, rr1.Value, rr2.Value) {
		t.Fatalf("resume 重放值不一致: %#v vs %#v", rr1.Value, rr2.Value)
	}
	if got := e.count(t, `SELECT count(*) FROM platform.agent_task_event WHERE task_id=$1 AND type='state_change'`, resumeTask.ID); got != 3 {
		t.Fatalf("resume 重放产生了重复事件: %d（期望 claim/blocked/continue 共 3 条）", got)
	}
}

func TestAgentTaskResumeSequenceMatchesCheckpoint(t *testing.T) {
	fixed := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return fixed } })
	ctx := context.Background()
	user := e.seedUser(t, uniq("agent_seq_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"turn":1}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CompleteTurn(ctx, CompleteTurnInput{
		TaskID: task.ID, Seq: 1, Response: json.RawMessage(`{"ok":1}`),
		CheckpointMessages: json.RawMessage(`[{"role":"user","content":"hi"}]`),
	}); err != nil {
		t.Fatalf("完成回合 1 并写检查点: %v", err)
	}
	// 检查点之后又开始了第 2 回合但失败；恢复应从检查点后（第 2 回合）继续，而不是第 3 回合。
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"turn":2}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.FailTurn(ctx, FailTurnInput{TaskID: task.ID, Seq: 2, Response: json.RawMessage(`{"error":"x"}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: task.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled},
	}); err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.ResumeTask(ctx, task.ID, &user)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if res.Plan.ResumeFromTurn != 2 || res.Plan.CheckpointTurnSeq != 1 {
		t.Fatalf("恢复计划 = %+v，want from=2 cp=1", res.Plan)
	}
	// 旧的 failed 回合 2 已被清理；下一次 BeginTurn 得到 seq=2。
	tr, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"turn":2,"retry":true}`)})
	if err != nil {
		t.Fatalf("恢复后 BeginTurn: %v", err)
	}
	if tr.Seq != res.Plan.ResumeFromTurn {
		t.Fatalf("恢复后 BeginTurn seq=%d，计划 resumeFromTurn=%d", tr.Seq, res.Plan.ResumeFromTurn)
	}
	// 恢复事件记录的 resumeFromTurn 与实际回合一致
	evs, err := e.svc.ListTaskEvents(ctx, task.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var sawContinue bool
	for _, ev := range evs {
		if ev.Type == TaskEventStateChange {
			var payload map[string]any
			_ = json.Unmarshal(ev.Payload, &payload)
			if payload["trigger"] == string(TriggerContinue) {
				sawContinue = true
				if got, _ := payload["resumeFromTurn"].(float64); int(got) != tr.Seq {
					t.Fatalf("恢复事件 resumeFromTurn=%v，实际下一回合 %d", payload["resumeFromTurn"], tr.Seq)
				}
			}
		}
	}
	if !sawContinue {
		t.Fatal("未找到 continue 状态变更事件")
	}
}

func TestAgentTaskCheckpointRejectsUnresolvedSideEffect(t *testing.T) {
	fixed := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return fixed } })
	ctx := context.Background()
	user := e.seedUser(t, uniq("agent_cp_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	writeCall := TurnToolCall{ID: "w1", CapabilityID: "crm.customer.create", SideEffect: true}
	if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{writeCall}); err != nil {
		t.Fatal(err)
	}
	// 有副作用无结果时，即使回合可标记 done，也不能在同一事务写检查点。
	_, err := e.svc.CompleteTurn(ctx, CompleteTurnInput{
		TaskID: task.ID, Seq: 1, Response: json.RawMessage(`{}`),
		CheckpointMessages: json.RawMessage(`[{"role":"user","content":"x"}]`),
	})
	wantCode(t, err, contract.CodeConflict)
	if cp, err := e.svc.LatestCheckpoint(ctx, task.ID); err != nil || cp != nil {
		t.Fatalf("冲突后不应存在检查点: %+v %v", cp, err)
	}

	// 不写检查点可以完成回合；之后 blocked → resume 仍因未记录副作用被拒绝。
	if _, err := e.svc.CompleteTurn(ctx, CompleteTurnInput{TaskID: task.ID, Seq: 1, Response: json.RawMessage(`{}`)}); err != nil {
		t.Fatalf("CompleteTurn 无检查点: %v", err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: task.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled},
	}); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.ResumeTask(ctx, task.ID, &user)
	wantCode(t, err, contract.CodeConflict)

	// 回合 done 且带未记录副作用也不能被孤儿恢复当成 running。
	orphan := e.createAgentTask(t, user, conv)
	past := fixed.Add(-time.Minute)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: orphan.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &past}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: orphan.ID, Request: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, orphan.ID, 1, []TurnToolCall{writeCall}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CompleteTurn(ctx, CompleteTurnInput{TaskID: orphan.ID, Seq: 1, Response: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	notifBefore := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id=$1 AND kind='agent_task' AND title='任务已暂停'`, user)
	rec, err := e.svc.RecoverOrphanTask(ctx, orphan.ID, nil)
	if err != nil {
		t.Fatalf("孤儿恢复: %v", err)
	}
	if rec.Plan.Action != OrphanRecoverToBlocked || rec.Task.State != TaskBlocked {
		t.Fatalf("done 回合带未记录副作用应恢复为 blocked: %+v", rec.Plan)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id=$1 AND kind='agent_task' AND title='任务已暂停'`, user); n != notifBefore+1 {
		t.Fatalf("孤儿恢复 blocked 应新增 1 条通知，之前 %d 之后 %d", notifBefore, n)
	}
}

func TestAgentTaskOrphanRecoveryMultipleUnresolvedEffects(t *testing.T) {
	fixed := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return fixed } })
	ctx := context.Background()
	user := e.seedUser(t, uniq("agent_multi_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	past := fixed.Add(-time.Minute)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &past}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{
		{ID: "w1", CapabilityID: "crm.customer.create", SideEffect: true},
		{ID: "w2", CapabilityID: "mail.send", SideEffect: true},
	}); err != nil {
		t.Fatal(err)
	}
	// 只补一条结果仍不安全：第二条副作用无结果 → blocked，不能 running。
	rec, err := e.svc.RecoverOrphanTask(ctx, task.ID, json.RawMessage(`{"ok":true}`))
	if err != nil {
		t.Fatalf("孤儿恢复: %v", err)
	}
	if rec.Plan.Action != OrphanRecoverToBlocked || rec.Task.State != TaskBlocked {
		t.Fatalf("多条未决副作用应 blocked: %+v", rec.Plan)
	}
}

func TestAgentTaskWaitingOnlyOnWaitingStates(t *testing.T) {
	fixed := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return fixed } })
	ctx := context.Background()
	user := e.seedUser(t, uniq("agent_wait_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	_, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: task.ID, To: TaskDone, Trigger: TriggerComplete,
		Waiting: &WaitingFor{Type: WaitingUser, ID: "q"},
	})
	var ce *contract.Error
	if !errors.As(err, &ce) || ce.Code != contract.CodeConflict {
		t.Fatalf("非 waiting 目标携带 waiting_for 应 conflict: %v", err)
	}
	// 畸形/过期 waiting_for 配非 waiting 目标也应按非法迁移返回 conflict，而不是 validation_failed。
	_, err = e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: task.ID, To: TaskDone, Trigger: TriggerComplete,
		Waiting: &WaitingFor{Type: "bogus"},
	})
	if !errors.As(err, &ce) || ce.Code != contract.CodeConflict {
		t.Fatalf("非 waiting 目标携带畸形 waiting_for 应 conflict: %v", err)
	}

	// 终态任务不得再改回合/检查点
	term := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: term.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: term.ID, Request: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CancelTask(ctx, term.ID, &user); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.CompleteTurn(ctx, CompleteTurnInput{TaskID: term.ID, Seq: 1, Response: json.RawMessage(`{}`)})
	wantCode(t, err, contract.CodeConflict)
	_, err = e.svc.RecordTurnToolCalls(ctx, term.ID, 1, []TurnToolCall{{ID: "x"}})
	wantCode(t, err, contract.CodeConflict)
	_, err = e.svc.SaveCheckpoint(ctx, SaveCheckpointInput{TaskID: term.ID, TurnSeq: 1, Messages: json.RawMessage(`[]`)})
	wantCode(t, err, contract.CodeConflict)
}

var _ = uuid.Nil

func jsonEqual(t *testing.T, a, b any) bool {
	t.Helper()
	ab, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	bb, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	var av, bv any
	if err := json.Unmarshal(ab, &av); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(bb, &bv); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(av, bv)
}

// 无检查点 + 已有 failed 回合：restart 清理全部回合，下一回合从 seq=1 开始（与 resumeFromTurn 一致）。
func TestAgentTaskResumeRestartSequence(t *testing.T) {
	fixed := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return fixed } })
	ctx := context.Background()
	user := e.seedUser(t, uniq("agent_restart_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.FailTurn(ctx, FailTurnInput{TaskID: task.ID, Seq: 1, Response: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: task.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled},
	}); err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.ResumeTask(ctx, task.ID, &user)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if !res.Plan.Restarted || res.Plan.ResumeFromTurn != 1 || res.Task.State != TaskQueued {
		t.Fatalf("restart 计划 = %+v，任务状态 %s", res.Plan, res.Task.State)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_turn_record WHERE task_id=$1`, task.ID); n != 0 {
		t.Fatalf("restart 应清理旧回合，仍有 %d", n)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	tr, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{}`)})
	if err != nil || tr.Seq != 1 {
		t.Fatalf("restart 后首个回合 = %+v, %v", tr, err)
	}
}
