package platform

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// 任务进入 done / failed / blocked 时写站内通知（kind = 'agent_task'，第 20.3.4 节）。
func TestAgentTaskStateNotifications(t *testing.T) {
	fixed := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return fixed } })
	ctx := context.Background()
	user := e.seedUser(t, uniq("agent_ntf_u"))
	conv := e.seedAgentConversation(t, user)
	lease := fixed.Add(5 * time.Minute)

	mkTask := func(opts ...func(*CreateTaskInput)) *Task {
		return e.createAgentTask(t, user, conv, opts...)
	}
	claim := func(task *Task) {
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
			TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// done
	doneTask := mkTask()
	claim(doneTask)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: doneTask.ID, To: TaskDone, Trigger: TriggerComplete,
		Result: json.RawMessage(`{"summary":"ok"}`),
	}); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id=$1 AND kind='agent_task' AND title='任务已完成'`, user); n != 1 {
		t.Fatalf("done 通知数量 = %d，want 1", n)
	}

	// failed（带错误信息）
	failedTask := mkTask()
	claim(failedTask)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: failedTask.ID, To: TaskFailed, Trigger: TriggerFail,
		Err: &TaskError{Reason: ReasonBudgetExhausted},
	}); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id=$1 AND kind='agent_task' AND title='任务失败' AND body LIKE '%上限%'`, user); n != 1 {
		t.Fatalf("failed 通知数量 = %d，want 1", n)
	}

	// blocked
	blockedTask := mkTask()
	claim(blockedTask)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: blockedTask.ID, To: TaskBlocked, Trigger: TriggerStalled,
		Err: &TaskError{Reason: "stalled"},
	}); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id=$1 AND kind='agent_task' AND title='任务已暂停'`, user); n != 1 {
		t.Fatalf("blocked 通知数量 = %d，want 1", n)
	}

	// 通知列表可按 kind=agent_task 过滤（能力枚举已支持）
	p := principal(user)
	out := e.mustInvoke(t, p, "platform.notification.list", map[string]any{"kind": "agent_task"})
	if items, _ := out["items"].([]any); len(items) != 3 {
		t.Fatalf("按 agent_task 过滤的通知项 = %d，want 3", len(items))
	}

	// 通知偏好可以设置 agent_task（迁移 0015 放宽了 notify_pref 的 CHECK）
	e.mustInvoke(t, p, "platform.notification.preferences.set", map[string]any{
		"items": []map[string]any{{"kind": "agent_task", "channels": []string{"email"}}},
	})
	prefs := e.mustInvoke(t, p, "platform.notification.preferences.get", map[string]any{})
	found := false
	for _, raw := range prefs["items"].([]any) {
		it := raw.(map[string]any)
		if it["kind"] == "agent_task" && it["custom"] == true {
			found = true
		}
	}
	if !found {
		t.Fatalf("通知偏好应包含自定义的 agent_task: %v", prefs)
	}
}
