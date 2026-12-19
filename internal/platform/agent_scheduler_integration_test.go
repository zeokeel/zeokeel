package platform

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/run"
)

// clearAgentTasks 清空共享测试部署中的任务（storetest 共用部署；调度器全局扫描，测试需隔离）。
func clearAgentTasks(t *testing.T, e *testEnv) {
	t.Helper()
	// 黑板 created_by_task_id 不级联（子任务结论写在主任务黑板上），先删黑板。
	e.exec(t, `DELETE FROM platform.agent_blackboard`)
	e.exec(t, `DELETE FROM platform.agent_task`)
	t.Cleanup(func() {
		e.exec(t, `DELETE FROM platform.agent_blackboard`)
		e.exec(t, `DELETE FROM platform.agent_task`)
	})
}

// 调度器领取（第 20.3.6 节）：priority 高的先取（用户对话 100 优先），同会话串行。
func TestAgentSchedulerClaimPriorityAndSessionSerialization(t *testing.T) {
	fixed := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return fixed } })
	ctx := context.Background()
	user := e.seedUser(t, uniq("sched_prio_u"))
	clearAgentTasks(t, e)
	conv := e.seedAgentConversation(t, user)

	low := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.Priority = 0 })
	high := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.Priority = 100; in.SessionID = uuid.Must(uuid.NewV7()) })
	// 保证 high 的创建时间晚于 low，验证不是按创建顺序，而是 priority 优先。
	claimed, err := e.svc.ClaimTasks(ctx, ClaimTasksInput{Limit: 5})
	if err != nil {
		t.Fatalf("ClaimTasks: %v", err)
	}
	if len(claimed) != 2 || claimed[0].ID != high.ID || claimed[1].ID != low.ID {
		t.Fatalf("领取顺序 = %v，want high(%s) 然后 low(%s)", taskIDs(claimed), high.ID, low.ID)
	}
	for _, task := range claimed {
		if task.State != TaskRunning || task.LeaseUntil == nil || task.HeartbeatAt == nil {
			t.Fatalf("领取后任务状态错误: %+v", task)
		}
	}
	// queued → running 写 state_change（trigger=claim）。
	evs, _ := e.svc.ListTaskEvents(ctx, low.ID, 0, 10)
	if len(evs) != 1 || evs[0].Type != TaskEventStateChange {
		t.Fatalf("queued→running 事件 = %+v", evs)
	}
	var payload map[string]any
	_ = json.Unmarshal(evs[0].Payload, &payload)
	if payload["trigger"] != "claim" || payload["to"] != "running" {
		t.Fatalf("claim 事件负载 = %v", payload)
	}

	// 同会话串行：同会话两个 queued 任务只领取一个；取消后第二个才可领取。
	u2 := e.seedUser(t, uniq("sched_sess_u"))
	conv2 := e.seedAgentConversation(t, u2)
	sess := uuid.Must(uuid.NewV7())
	t1 := e.createAgentTask(t, u2, conv2, func(in *CreateTaskInput) { in.SessionID = sess })
	t2 := e.createAgentTask(t, u2, conv2, func(in *CreateTaskInput) { in.SessionID = sess })
	got, err := e.svc.ClaimTasks(ctx, ClaimTasksInput{Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	var claimedSess []*Task
	for _, task := range got {
		if task.ID == t1.ID || task.ID == t2.ID {
			claimedSess = append(claimedSess, task)
		}
	}
	if len(claimedSess) != 1 || claimedSess[0].ID != t1.ID {
		t.Fatalf("同会话并发领取 = %v，应只领取 t1", taskIDs(claimedSess))
	}
	if cur, _ := e.svc.GetTask(ctx, t2.ID); cur.State != TaskQueued || cur.LeaseUntil != nil {
		t.Fatalf("同会话第二个任务应保持 queued: %+v", cur)
	}
	if _, err := e.svc.CancelTask(ctx, t1.ID, &u2); err != nil {
		t.Fatal(err)
	}
	got, err = e.svc.ClaimTasks(ctx, ClaimTasksInput{Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, task := range got {
		if task.ID == t2.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("取消 t1 后 t2 应可领取，实际 %v", taskIDs(got))
	}
}

// 每用户并行上限 3：第 4 个任务不可领取；取消一个后可领取。
func TestAgentSchedulerPerUserCap(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := e.seedUser(t, uniq("sched_cap_u"))
	clearAgentTasks(t, e)
	conv := e.seedAgentConversation(t, user)
	var tasks []*Task
	for i := 0; i < 4; i++ {
		tasks = append(tasks, e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.SessionID = uuid.Must(uuid.NewV7()) }))
	}
	claimed, err := e.svc.ClaimTasks(ctx, ClaimTasksInput{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != MaxActiveTasksPerUser {
		t.Fatalf("每用户上限应领取 %d 个，实际 %d", MaxActiveTasksPerUser, len(claimed))
	}
	var fourth *Task
	for _, task := range tasks {
		if cur, _ := e.svc.GetTask(ctx, task.ID); cur.State == TaskQueued && cur.LeaseUntil == nil {
			fourth = cur
		}
	}
	if fourth == nil {
		t.Fatal("应有一个 queued 任务未被领取")
	}
	// 取消一个已领取任务后，第 4 个可领取。
	if _, err := e.svc.CancelTask(ctx, claimed[0].ID, &user); err != nil {
		t.Fatal(err)
	}
	claimed2, err := e.svc.ClaimTasks(ctx, ClaimTasksInput{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed2) != 1 || claimed2[0].ID != fourth.ID {
		t.Fatalf("取消一个后应领取第 4 个: %v", taskIDs(claimed2))
	}
}

// resume/恢复后 running 且 lease_until IS NULL 的任务应被 ClaimTasks 重新领取（不改 state，写 claimed 事件）。
func TestAgentSchedulerClaimResumedTask(t *testing.T) {
	fixed := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return fixed } })
	ctx := context.Background()
	clearAgentTasks(t, e)
	user := e.seedUser(t, uniq("sched_resume_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	// 先跑一个带检查点的回合，再 blocked → resume，得到 running + lease_until NULL。
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CompleteTurn(ctx, CompleteTurnInput{
		TaskID: task.ID, Seq: 1, Response: json.RawMessage(`{}`),
		CheckpointMessages: json.RawMessage(`[{"role":"user","content":"x"}]`),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: task.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled},
	}); err != nil {
		t.Fatal(err)
	}
	rs, err := e.svc.ResumeTask(ctx, task.ID, &user)
	if err != nil {
		t.Fatal(err)
	}
	if rs.Task.State != TaskRunning || rs.Task.LeaseUntil != nil {
		t.Fatalf("有检查点 resume 后应为 running+lease NULL: %+v", rs.Task)
	}
	claimed, err := e.svc.ClaimTasks(ctx, ClaimTasksInput{Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 1 || claimed[0].ID != task.ID || claimed[0].LeaseUntil == nil || claimed[0].State != TaskRunning {
		t.Fatalf("待继续任务应被领取: %v", taskIDs(claimed))
	}
	evs, _ := e.svc.ListTaskEvents(ctx, task.ID, 0, 100)
	claimedEvents := 0
	for _, ev := range evs {
		if ev.Type == TaskEventClaimed {
			claimedEvents++
		}
	}
	if claimedEvents != 1 {
		t.Fatalf("claimed 事件数 = %d，want 1", claimedEvents)
	}
}

// 并发 ClaimTasks：同一任务只会被一个 worker 领取。
func TestAgentSchedulerConcurrentClaim(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := e.seedUser(t, uniq("sched_conc_u"))
	clearAgentTasks(t, e)
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	g, _ := run.WithContext(ctx)
	resCh := make(chan []*Task, 2)
	for i := 0; i < 2; i++ {
		g.Go("claim", func(ctx context.Context) error {
			got, err := e.svc.ClaimTasks(ctx, ClaimTasksInput{Limit: 1})
			if err != nil {
				return err
			}
			resCh <- got
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		t.Fatalf("并发 ClaimTasks: %v", err)
	}
	close(resCh)
	count := 0
	for got := range resCh {
		for _, x := range got {
			if x.ID == task.ID {
				count++
			}
		}
	}
	if count != 1 {
		t.Fatalf("同一任务被领取 %d 次，want 1", count)
	}
	if cur, _ := e.svc.GetTask(ctx, task.ID); cur.State != TaskRunning || cur.LeaseUntil == nil {
		t.Fatalf("领取后任务 = %+v", cur)
	}
}

// 心跳续租；心跳超时 2 分钟 → blocked(stalled)；waiting 到期 → blocked(timeout)。
func TestAgentSchedulerHeartbeatStalledAndWaitingExpiry(t *testing.T) {
	fixed := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	now := fixed
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	ctx := context.Background()
	user := e.seedUser(t, uniq("sched_hb_u"))
	clearAgentTasks(t, e)
	conv := e.seedAgentConversation(t, user)

	task := e.createAgentTask(t, user, conv)
	claimed, err := e.svc.ClaimTasks(ctx, ClaimTasksInput{Limit: 1})
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim: %v %v", claimed, err)
	}
	// 心跳续租：lease 延长、heartbeat_at 更新。
	now = fixed.Add(20 * time.Second)
	hb, err := e.svc.HeartbeatTask(ctx, task.ID, 3*time.Minute)
	if err != nil {
		t.Fatalf("HeartbeatTask: %v", err)
	}
	if hb.HeartbeatAt == nil || !hb.HeartbeatAt.Equal(now) || hb.LeaseUntil == nil || !hb.LeaseUntil.Equal(now.Add(3*time.Minute)) {
		t.Fatalf("心跳后任务 = %+v", hb)
	}
	// 心跳超 2 分钟但租约尚未过期（手工把 lease 设为未来）→ MarkStalledTasks 转 blocked(stalled)。
	now = fixed.Add(5 * time.Minute)
	e.exec(t, `UPDATE platform.agent_task SET heartbeat_at = $2, lease_until = $3 WHERE id = $1`, task.ID, now.Add(-3*time.Minute), now.Add(time.Minute))
	ids, err := e.svc.MarkStalledTasks(ctx, 10)
	if err != nil || len(ids) != 1 || ids[0] != task.ID {
		t.Fatalf("MarkStalledTasks = %v, %v", ids, err)
	}
	cur, _ := e.svc.GetTask(ctx, task.ID)
	if cur.State != TaskBlocked || cur.Error == nil || cur.Error.Reason != ReasonStalled || cur.LeaseUntil != nil {
		t.Fatalf("心跳超时任务 = %+v", cur)
	}
	// 已 blocked 后不能续约。
	if _, err := e.svc.HeartbeatTask(ctx, task.ID, 3*time.Minute); err == nil || contract.AsError(err).Code != contract.CodeConflict {
		t.Fatalf("blocked 任务续约应 conflict: %v", err)
	}

	// waiting 到期 → blocked(timeout)。
	user2 := e.seedUser(t, uniq("sched_wait_u"))
	conv2 := e.seedAgentConversation(t, user2)
	tWait := e.createAgentTask(t, user2, conv2)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tWait.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	now = fixed.Add(6 * time.Minute)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: tWait.ID, To: TaskWaitingUser, Trigger: TriggerAskUser,
		Waiting: &WaitingFor{Type: WaitingUser, ID: "q1"}, // waiting_user 默认 TTL 8 小时（ADR-244）
	}); err != nil {
		t.Fatal(err)
	}
	now = fixed.Add(8*time.Hour + 10*time.Minute)
	expired, err := e.svc.ExpireWaitingTasks(ctx, 10)
	if err != nil || len(expired) != 1 || expired[0] != tWait.ID {
		t.Fatalf("ExpireWaitingTasks = %v, %v", expired, err)
	}
	cur, _ = e.svc.GetTask(ctx, tWait.ID)
	if cur.State != TaskBlocked || cur.Error == nil || cur.Error.Reason != ReasonTimeout {
		t.Fatalf("waiting 到期任务 = %+v", cur)
	}
}

// 批量恢复孤儿任务：租约过期的 running 任务交给 RecoverOrphanTasks。
func TestAgentSchedulerRecoverOrphanTasks(t *testing.T) {
	fixed := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return fixed } })
	ctx := context.Background()
	user := e.seedUser(t, uniq("sched_orphan_u"))
	clearAgentTasks(t, e)
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.ClaimTasks(ctx, ClaimTasksInput{Limit: 1}); err != nil {
		t.Fatal(err)
	}
	e.exec(t, `UPDATE platform.agent_task SET lease_until = $2, heartbeat_at = $2 WHERE id = $1`, task.ID, fixed.Add(-time.Minute))
	recs, err := e.svc.RecoverOrphanTasks(ctx, 10)
	if err != nil {
		t.Fatalf("RecoverOrphanTasks: %v", err)
	}
	if len(recs) != 1 || recs[0].Task.ID != task.ID || recs[0].Plan.Action != OrphanRecoverToQueued {
		t.Fatalf("恢复结果 = %+v", recs)
	}
	if cur, _ := e.svc.GetTask(ctx, task.ID); cur.State != TaskQueued || cur.LeaseUntil != nil {
		t.Fatalf("无回合孤儿恢复后 = %+v", cur)
	}
}

func taskIDs(ts []*Task) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(ts))
	for _, t := range ts {
		out = append(out, t.ID)
	}
	return out
}

// 同会话两个 queued 任务被并发领取：唯一冲突必须用保存点隔离，worker 不报错、恰好一个 running。
func TestAgentSchedulerConcurrentClaimSameSession(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	clearAgentTasks(t, e)
	for round := 0; round < 8; round++ {
		user := e.seedUser(t, uniq("sched_same_u"))
		conv := e.seedAgentConversation(t, user)
		sess := uuid.Must(uuid.NewV7())
		t1 := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.SessionID = sess })
		t2 := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.SessionID = sess })
		g, _ := run.WithContext(ctx)
		resCh := make(chan []*Task, 2)
		errCh := make(chan error, 2)
		for i := 0; i < 2; i++ {
			g.Go("claim", func(ctx context.Context) error {
				got, err := e.svc.ClaimTasks(ctx, ClaimTasksInput{Limit: 1})
				if err != nil {
					errCh <- err
					return nil
				}
				resCh <- got
				return nil
			})
		}
		if err := g.Wait(); err != nil {
			t.Fatalf("第 %d 轮并发 ClaimTasks: %v", round, err)
		}
		close(resCh)
		close(errCh)
		for err := range errCh {
			t.Fatalf("第 %d 轮并发领取不应报错（保存点回滚唯一冲突）: %v", round, err)
		}
		n := 0
		for got := range resCh {
			for _, x := range got {
				if x.ID == t1.ID || x.ID == t2.ID {
					n++
				}
			}
		}
		if n != 1 {
			t.Fatalf("第 %d 轮应恰好领取 1 个同会话任务，实际 %d", round, n)
		}
		r1, _ := e.svc.GetTask(ctx, t1.ID)
		r2, _ := e.svc.GetTask(ctx, t2.ID)
		running, queued := 0, 0
		for _, r := range []*Task{r1, r2} {
			switch r.State {
			case TaskRunning:
				running++
			case TaskQueued:
				queued++
			}
		}
		if running != 1 || queued != 1 {
			t.Fatalf("第 %d 轮状态应 1 running + 1 queued，实际 running=%d queued=%d", round, running, queued)
		}
		e.exec(t, `DELETE FROM platform.agent_task WHERE id = ANY($1)`, []uuid.UUID{t1.ID, t2.ID})
	}
}

// blocked → running 的恢复也受每用户 3 并行上限约束；blocked → queued（无检查点重头）不占运行槽位。
func TestAgentSchedulerResumePerUserCap(t *testing.T) {
	fixed := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return fixed } })
	ctx := context.Background()
	clearAgentTasks(t, e)
	user := e.seedUser(t, uniq("sched_rcap_u"))
	conv := e.seedAgentConversation(t, user)
	// 3 个 running 占满并行槽位。
	var runningIDs []uuid.UUID
	for i := 0; i < MaxActiveTasksPerUser; i++ {
		tk := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.SessionID = uuid.Must(uuid.NewV7()) })
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: tk.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
			t.Fatal(err)
		}
		runningIDs = append(runningIDs, tk.ID)
	}
	// 第 4 个：先自行进入 running（绕过 ClaimTasks 领取上限），跑一回合写检查点后 blocked。
	blocked := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.SessionID = uuid.Must(uuid.NewV7()) })
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: blocked.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: blocked.ID, Request: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CompleteTurn(ctx, CompleteTurnInput{TaskID: blocked.ID, Seq: 1, Response: json.RawMessage(`{}`),
		CheckpointMessages: json.RawMessage(`[{"role":"user","content":"x"}]`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: blocked.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled}}); err != nil {
		t.Fatal(err)
	}
	// 3 个 running 仍占满：resume（有检查点 → running）应 conflict。
	if _, err := e.svc.ResumeTask(ctx, blocked.ID, &user); err == nil || contract.AsError(err).Code != contract.CodeConflict {
		t.Fatalf("已达每用户 3 并行时 resume 应 conflict: %v", err)
	}
	if cur, _ := e.svc.GetTask(ctx, blocked.ID); cur.State != TaskBlocked {
		t.Fatalf("resume 失败后任务应保持 blocked: %+v", cur)
	}
	// 取消一个 running 后 resume 成功并进入 running+lease NULL，可被 ClaimTasks 领取。
	if _, err := e.svc.CancelTask(ctx, runningIDs[0], &user); err != nil {
		t.Fatal(err)
	}
	rs, err := e.svc.ResumeTask(ctx, blocked.ID, &user)
	if err != nil || rs.Task.State != TaskRunning || rs.Task.LeaseUntil != nil {
		t.Fatalf("释放槽位后 resume: %+v %v", rs, err)
	}
	claimed, err := e.svc.ClaimTasks(ctx, ClaimTasksInput{Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range claimed {
		if c.ID == blocked.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("resume 后应可被领取: %v", taskIDs(claimed))
	}
}

// 租约已过期的任务留给孤儿恢复（不按 stalled 处理）；心跳已刷新的任务不被误判。
func TestAgentSchedulerMarkStalledBoundaries(t *testing.T) {
	fixed := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	now := fixed
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
	ctx := context.Background()
	clearAgentTasks(t, e)
	user := e.seedUser(t, uniq("sched_stall_u"))
	conv := e.seedAgentConversation(t, user)

	// 租约过期：即使心跳很旧，也不应由 MarkStalledTasks 处理。
	expired := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.SessionID = uuid.Must(uuid.NewV7()) })
	if _, err := e.svc.ClaimTasks(ctx, ClaimTasksInput{Limit: 1}); err != nil {
		t.Fatal(err)
	}
	now = fixed.Add(10 * time.Minute)
	e.exec(t, `UPDATE platform.agent_task SET lease_until = $2, heartbeat_at = $3 WHERE id = $1`, expired.ID, now.Add(-time.Minute), now.Add(-5*time.Minute))
	marked, err := e.svc.MarkStalledTasks(ctx, 10)
	if err != nil || len(marked) != 0 {
		t.Fatalf("租约已过期的任务不应被 MarkStalled 标记: %v %v", marked, err)
	}
	if cur, _ := e.svc.GetTask(ctx, expired.ID); cur.State != TaskRunning {
		t.Fatalf("租约过期任务应保持 running 交给孤儿恢复: %+v", cur)
	}
	// 心跳已刷新（未超 2 分钟）的 running 任务不应被标记。
	e.exec(t, `UPDATE platform.agent_task SET lease_until = $2, heartbeat_at = $3 WHERE id = $1`, expired.ID, now.Add(3*time.Minute), now.Add(-time.Minute))
	marked, err = e.svc.MarkStalledTasks(ctx, 10)
	if err != nil || len(marked) != 0 {
		t.Fatalf("心跳未超时的任务不应被标记: %v %v", marked, err)
	}
	// 心跳超时且租约未过期 → 标记 stalled。
	e.exec(t, `UPDATE platform.agent_task SET heartbeat_at = $2 WHERE id = $1`, expired.ID, now.Add(-3*time.Minute))
	marked, err = e.svc.MarkStalledTasks(ctx, 10)
	if err != nil || len(marked) != 1 || marked[0] != expired.ID {
		t.Fatalf("心跳超时应标记: %v %v", marked, err)
	}
}

// 多用户交叉优先级 + 并发 ClaimTasks：候选批次覆盖相同用户、顺序相反，不得因 advisory lock 顺序反转死锁。
func TestAgentSchedulerConcurrentClaimMultiUser(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	clearAgentTasks(t, e)
	for round := 0; round < 10; round++ {
		u1 := e.seedUser(t, uniq("sched_mu1"))
		u2 := e.seedUser(t, uniq("sched_mu2"))
		c1 := e.seedAgentConversation(t, u1)
		c2 := e.seedAgentConversation(t, u2)
		mk := func(user, conv uuid.UUID, prio int) uuid.UUID {
			return e.createAgentTask(t, user, conv, func(in *CreateTaskInput) {
				in.SessionID = uuid.Must(uuid.NewV7())
				in.Priority = prio
			}).ID
		}
		// 排序：u1(p10), u2(p9), u2(p8), u1(p7)；Limit=2 时两个 worker 的候选批次顺序相反。
		ids := []uuid.UUID{
			mk(u1, c1, 10), mk(u2, c2, 9), mk(u2, c2, 8), mk(u1, c1, 7),
		}
		g, _ := run.WithContext(ctx)
		var mu sync.Mutex
		claimed := []*Task{}
		errs := []error{}
		for w := 0; w < 2; w++ {
			g.Go("claim-mu", func(ctx context.Context) error {
				got, err := e.svc.ClaimTasks(ctx, ClaimTasksInput{Limit: 2, MaxPerUser: MaxActiveTasksPerUser})
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					errs = append(errs, err)
				}
				claimed = append(claimed, got...)
				return nil
			})
		}
		if err := g.Wait(); err != nil {
			t.Fatalf("第 %d 轮: %v", round, err)
		}
		if len(errs) > 0 {
			t.Fatalf("第 %d 轮并发领取不应报错/死锁: %v", round, errs)
		}
		if len(claimed) != 4 {
			t.Fatalf("第 %d 轮应领取全部 4 个任务，实际 %d", round, len(claimed))
		}
		if got := e.count(t, `SELECT count(*) FROM platform.agent_task WHERE user_id = $1 AND state = 'running'`, u1); got > MaxActiveTasksPerUser {
			t.Fatalf("第 %d 轮 u1 running=%d 超过上限", round, got)
		}
		if got := e.count(t, `SELECT count(*) FROM platform.agent_task WHERE user_id = $1 AND state = 'running'`, u2); got > MaxActiveTasksPerUser {
			t.Fatalf("第 %d 轮 u2 running=%d 超过上限", round, got)
		}
		e.exec(t, `DELETE FROM platform.agent_task WHERE id = ANY($1)`, ids)
	}
}

// ADR-201：同会话任务彼此可并行，只有「正在执行回合」（running 且持有租约）串行。
// blocked / waiting_* 任务不阻塞同会话新任务；同会话已有执行中的任务时新任务（含恢复后待领取的任务）等待。
func TestAgentSchedulerSessionOnlyExecutingSerial(t *testing.T) {
	fixed := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return fixed } })
	ctx := context.Background()
	clearAgentTasks(t, e)
	claimOne := func(t *testing.T) []*Task {
		t.Helper()
		got, err := e.svc.ClaimTasks(ctx, ClaimTasksInput{Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	hold := map[string]func(t *testing.T, task *Task){
		"blocked": func(t *testing.T, task *Task) {
			if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskBlocked, Trigger: TriggerStalled, Err: &TaskError{Reason: ReasonStalled}}); err != nil {
				t.Fatal(err)
			}
		},
		"waiting_user": func(t *testing.T, task *Task) {
			if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskWaitingUser, Trigger: TriggerAskUser, Waiting: &WaitingFor{Type: WaitingUser, ID: "q"}}); err != nil {
				t.Fatal(err)
			}
		},
		"waiting_approval": func(t *testing.T, task *Task) {
			if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval, Waiting: &WaitingFor{Type: WaitingApproval, ID: "c"}}); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, park := range hold {
		t.Run(name+"_不阻塞同会话", func(t *testing.T) {
			user := e.seedUser(t, uniq("sched_par_u"))
			conv := e.seedAgentConversation(t, user)
			sess := uuid.Must(uuid.NewV7())
			first := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.SessionID = sess })
			if got := claimOne(t); len(got) != 1 || got[0].ID != first.ID {
				t.Fatalf("应领取 first: %v", taskIDs(got))
			}
			park(t, first)
			second := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.SessionID = sess })
			if got := claimOne(t); len(got) != 1 || got[0].ID != second.ID {
				t.Fatalf("同会话 %s 任务不应阻塞新任务，领取结果 %v", name, taskIDs(got))
			}
		})
	}

	t.Run("执行中串行_恢复任务等待", func(t *testing.T) {
		user := e.seedUser(t, uniq("sched_ser_u"))
		conv := e.seedAgentConversation(t, user)
		sess := uuid.Must(uuid.NewV7())
		a := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.SessionID = sess })
		if got := claimOne(t); len(got) != 1 || got[0].ID != a.ID {
			t.Fatalf("应领取 a: %v", taskIDs(got))
		}
		hold["waiting_user"](t, a)
		b := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.SessionID = sess })
		if got := claimOne(t); len(got) != 1 || got[0].ID != b.ID {
			t.Fatalf("应领取 b: %v", taskIDs(got))
		}
		// a 收到回答回到 running（lease NULL，待领取）：允许（不再被唯一索引拒绝），但 b 正在执行 → 不领取 a。
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: a.ID, To: TaskRunning, Trigger: TriggerWaitResolved}); err != nil {
			t.Fatalf("等待中的任务恢复为 running 不应因同会话执行中任务失败: %v", err)
		}
		c := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.SessionID = sess })
		if got := claimOne(t); len(got) != 0 {
			t.Fatalf("同会话已有执行中任务，不应再领取: %v", taskIDs(got))
		}
		// b 结束后：a（恢复任务）与 c 只领取一个，且 a 优先（创建更早）。
		if _, err := e.svc.CancelTask(ctx, b.ID, &user); err != nil {
			t.Fatal(err)
		}
		got := claimOne(t)
		if len(got) != 1 || got[0].ID != a.ID {
			t.Fatalf("b 结束后应只领取 a，实际 %v", taskIDs(got))
		}
		if cur, _ := e.svc.GetTask(ctx, c.ID); cur.State != TaskQueued {
			t.Fatalf("c 应继续排队: %s", cur.State)
		}
	})
}
