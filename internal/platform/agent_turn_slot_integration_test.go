package platform

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 用户对话独立领取名额（第 20.3.6 节硬规则 1，ADR-473）：后台任务占满每用户 3 个名额时，
// 新的用户对话任务（priority ≥ 100）仍在一个调度周期内被领取；对话名额同时至多 1 个。
func TestAgentSchedulerTurnReservedSlot(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	clearAgentTasks(t, e)
	user := e.seedUser(t, uniq("sched_turn_u"))
	conv := e.seedAgentConversation(t, user)
	for i := 0; i < MaxActiveTasksPerUser+1; i++ {
		e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.Priority = routineTaskPriority })
	}
	claimed, err := e.svc.ClaimTasks(ctx, ClaimTasksInput{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != MaxActiveTasksPerUser {
		t.Fatalf("后台任务应领取 %d 个，实际 %d", MaxActiveTasksPerUser, len(claimed))
	}
	turn1 := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.Priority = AgentTurnPriority })
	turn2 := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.Priority = AgentTurnPriority })
	got, err := e.svc.ClaimTasks(ctx, ClaimTasksInput{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != turn1.ID {
		t.Fatalf("后台任务占满时只应领取第一个对话任务 %s，实际 %v", turn1.ID, taskIDs(got))
	}
	// 后台任务不能占用对话名额：第 4 个后台任务仍在排队。
	var queuedBg int
	personalChatScan(t, e, `SELECT count(*) FROM platform.agent_task WHERE user_id = $1 AND priority < 100 AND state = 'queued'`,
		[]any{user}, &queuedBg)
	if queuedBg != 1 {
		t.Fatalf("第 4 个后台任务应仍排队，实际排队 %d", queuedBg)
	}
	// 对话任务结束后，下一条对话可领取。
	if _, err := e.svc.CancelTask(ctx, turn1.ID, &user); err != nil {
		t.Fatal(err)
	}
	got, err = e.svc.ClaimTasks(ctx, ClaimTasksInput{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != turn2.ID {
		t.Fatalf("应领取第二个对话任务 %s，实际 %v", turn2.ID, taskIDs(got))
	}
}

// 员工发起对话的入口（personal.chat）同样不被后台任务挡住；对话任务自身占满 3 个时仍 conflict。
func TestPersonalChatNotBlockedByBackgroundTasks(t *testing.T) {
	e, _, _ := personalChatTestEnv(t)
	ctx := context.Background()
	clearAgentTasks(t, e)
	u := e.seedUser(t, uniq("personal_bg"))
	conv := e.seedAgentConversation(t, u)
	for i := 0; i < MaxActiveTasksPerUser; i++ {
		tk := e.createAgentTask(t, u, conv, func(in *CreateTaskInput) { in.Priority = routineTaskPriority })
		lease := e.svc.d.Now().Add(10 * time.Minute)
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tk.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
			t.Fatal(err)
		}
	}
	out := e.mustPersonalChat(t, principal(u), map[string]any{"message": "后台占满也能对话"})
	if out["taskId"] == "" {
		t.Fatalf("应创建对话任务: %v", out)
	}
	// 再来一条：对话名额（1 个）已被上一条占用（queued 不算活跃，先领取它）。
	id, err := uuid.Parse(out["taskId"].(string))
	if err != nil {
		t.Fatal(err)
	}
	lease := e.svc.d.Now().Add(10 * time.Minute)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: id, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
		t.Fatal(err)
	}
	_, err = e.personalChat(t, principal(u), map[string]any{"message": "第二条"})
	if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeConflict {
		t.Fatalf("对话名额与后台名额都满时应 conflict，实际 %v", err)
	}
}
