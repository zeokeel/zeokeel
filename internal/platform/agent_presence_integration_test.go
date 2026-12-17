package platform

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 员工正在看这个对话时，任务完成 / 失败 / 暂停不写 agent_task 通知；离开页面、在场记录过期后照常通知；
// 需要处理的事（agent_waiting）不论在不在页面都通知（第 21.11 节，ADR-427）。
func TestAgentTaskNotifySkippedWhileViewing(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	ctx := context.Background()
	user := e.seedUser(t, uniq("pres_u"))
	other := e.seedUser(t, uniq("pres_o"))
	conv := e.seedAgentConversation(t, user)
	lease := now.Add(5 * time.Minute)
	finish := func(to TaskState) *Task {
		t.Helper()
		task := e.createAgentTask(t, user, conv)
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
			t.Fatal(err)
		}
		in := TransitionTaskInput{TaskID: task.ID, To: to, Trigger: TriggerComplete, Result: json.RawMessage(`{"summary":"ok"}`)}
		switch to {
		case TaskFailed:
			in.Trigger, in.Result, in.Err = TriggerFail, nil, &TaskError{Reason: ReasonBudgetExhausted}
		case TaskBlocked:
			in.Trigger, in.Result, in.Err = TriggerStalled, nil, &TaskError{Reason: "stalled"}
		}
		if _, err := e.svc.TransitionTask(ctx, in); err != nil {
			t.Fatal(err)
		}
		return task
	}
	taskNotices := func(task *Task) int {
		t.Helper()
		return e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id = $1 AND kind = 'agent_task' AND link->>'task' = $2`,
			user, task.ID.String())
	}

	// 别人（如管理员）在看这个对话不算
	otherStream := uuid.Must(uuid.NewV7())
	if err := e.svc.touchConversationPresence(ctx, otherStream, other, conv); err != nil {
		t.Fatal(err)
	}
	if n := taskNotices(finish(TaskDone)); n != 1 {
		t.Fatalf("他人在场不应影响本人通知：%d", n)
	}

	// 本人在看：完成、失败、暂停都不通知
	stream := uuid.Must(uuid.NewV7())
	if err := e.svc.touchConversationPresence(ctx, stream, user, conv); err != nil {
		t.Fatal(err)
	}
	for _, to := range []TaskState{TaskDone, TaskFailed, TaskBlocked} {
		if n := taskNotices(finish(to)); n != 0 {
			t.Fatalf("在对话页时 %s 不应通知，实际 %d 条", to, n)
		}
	}
	// 需要处理的事照常通知
	waitTask := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: waitTask.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: waitTask.ID, To: TaskWaitingUser, Trigger: TriggerAskUser,
		Waiting: &WaitingFor{Type: WaitingUser, ID: "q1"}}); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id = $1 AND kind = 'agent_waiting' AND link->>'task' = $2`,
		user, waitTask.ID.String()); n != 1 {
		t.Fatalf("在对话页时助理在等你仍应通知，实际 %d 条", n)
	}

	// 在场记录超过 60 秒没续期：视为已离开
	now = now.Add(61 * time.Second)
	if n := taskNotices(finish(TaskDone)); n != 1 {
		t.Fatalf("在场记录过期后应通知，实际 %d 条", n)
	}

	// 续期后再离开（流断开清除记录）：立即恢复通知
	if err := e.svc.touchConversationPresence(ctx, stream, user, conv); err != nil {
		t.Fatal(err)
	}
	if n := taskNotices(finish(TaskDone)); n != 0 {
		t.Fatalf("续期后在场不应通知，实际 %d 条", n)
	}
	e.svc.clearConversationPresence(ctx, stream)
	if n := taskNotices(finish(TaskDone)); n != 1 {
		t.Fatalf("离开后应通知，实际 %d 条", n)
	}
}

// 本人打开任务事件流（对话页的 SSE）即登记在场：流期间任务完成不通知；流结束后在场记录清除。
func TestAgentTaskEventsStreamMarksPresence(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := e.seedUser(t, uniq("pres_s"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	present := func() int {
		return e.count(t, `SELECT count(*) FROM platform.agent_conversation_presence WHERE user_id = $1 AND conversation_id = $2`, user, conv)
	}
	sink := &recEventSink{}
	call := &contract.Call{CapabilityID: "platform.agent.task.events", Principal: principal(user),
		Args: json.RawMessage(`{"taskId":"` + task.ID.String() + `"}`)}
	done := make(chan error, 1)
	go func() {
		_, err := e.svc.agentTaskEvents(contract.WithStreamSink(ctx, sink), call)
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for present() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("打开事件流后应登记在场")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskDone, Trigger: TriggerComplete,
		Result: json.RawMessage(`{"summary":"ok"}`)}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("事件流未在终态结束")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id = $1 AND kind = 'agent_task'`, user); n != 0 {
		t.Fatalf("在对话页看着任务完成不应通知，实际 %d 条", n)
	}
	if n := present(); n != 0 {
		t.Fatalf("事件流结束后应清除在场记录，剩 %d 条", n)
	}
}
