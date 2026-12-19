package platform

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 任务工具（第 21.8.1 节，ADR-473）：spawn_task 派出独立后台任务、task_status 查进度、wait_until 定时唤醒；
// 后台命令（第 20.3.8 节 E3）：shell_exec / shell_output / shell_kill。

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Add(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

var reTaskIDInText = regexp.MustCompile(`"(?:taskId|execId)":"([0-9a-f-]{36})"`)

// lastToolID 从请求最后一条消息里取工具结果中的 taskId / execId。
func lastToolID(t *testing.T, req AgentModelRequest) string {
	t.Helper()
	m := reTaskIDInText.FindAllStringSubmatch(subtaskReqText(req), -1)
	if len(m) == 0 {
		t.Fatalf("请求中没有 taskId/execId：%s", subtaskReqText(req))
	}
	return m[len(m)-1][1]
}

func lastMessageText(req AgentModelRequest) string {
	if len(req.Messages) == 0 {
		return ""
	}
	var b strings.Builder
	for _, c := range req.Messages[len(req.Messages)-1].Content {
		b.WriteString(c.Text)
		b.WriteString(c.Content)
	}
	return b.String()
}

func TestAgentSpawnTaskAndStatus(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	clearAgentTasks(t, e)
	var spawnedID string
	model := &agentFakeModel{}
	model.steps = []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("st1", AgentToolSpawnTask,
				`{"title":"整理回款","goal":"整理上周回款并写成表格"}`)), nil
		},
		func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
			spawnedID = lastToolID(t, req)
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("ts1", AgentToolTaskStatus,
				`{"taskId":"`+spawnedID+`"}`)), nil
		},
		func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("已安排后台整理"), nil
		},
		// 被派出的后台任务自己跑：没有 spawn_task（只派一层）
		func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
			if subtaskToolNames(req)[AgentToolSpawnTask] {
				t.Error("后台任务不应再有 spawn_task")
			}
			return agentTextResponse("回款表已整理"), nil
		},
	}
	tools := []AgentToolInfo{agentToolInfo("crm.payment.query", "查询回款", contract.KindQuery)}
	task, cat := agentRuntimeSetup(t, e, tools, model, &agentFakeInvoker{}, func(in *CreateTaskInput) {
		in.Priority = AgentTurnPriority
		in.AllowedCaps = []string{"crm.payment.query"}
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat})
	res, err := e.svc.RunTask(ctx, task.ID)
	if err != nil || res.Task.State != TaskDone {
		t.Fatalf("主任务应完成: %v %+v", err, res.Task)
	}
	if tn := subtaskToolNames(model.request(t, 0)); !tn[AgentToolSpawnTask] || !tn[AgentToolTaskStatus] || !tn[AgentToolWaitUntil] {
		t.Fatalf("主任务应有任务工具: %v", tn)
	}
	sid := uuid.MustParse(spawnedID)
	sp, err := e.svc.GetTask(ctx, sid)
	if err != nil {
		t.Fatal(err)
	}
	if sp.State != TaskQueued || sp.ParentTaskID != nil || sp.Priority != routineTaskPriority || sp.Origin != TaskOriginAutonomous ||
		sp.ConversationID != task.ConversationID || sp.SessionID == task.SessionID || !strings.Contains(sp.Goal, "整理上周回款") {
		t.Fatalf("后台任务字段不对: %+v", sp)
	}
	var by *uuid.UUID
	personalChatScan(t, e, `SELECT spawned_by_task_id FROM platform.agent_task WHERE id = $1`, []any{sid}, &by)
	if by == nil || *by != task.ID {
		t.Fatalf("spawned_by_task_id = %v，want %s", by, task.ID)
	}
	// task_status 的结果回灌给了模型
	if txt := lastMessageText(model.request(t, 2)); !strings.Contains(txt, `"state":"queued"`) || !strings.Contains(txt, "整理回款") {
		t.Fatalf("task_status 结果: %s", txt)
	}
	// 任务详情显示派出关系
	got := e.mustInvokeAgent(t, principal(task.UserID), "platform.agent.task.get", map[string]any{"taskId": task.ID.String()})
	if b, _ := json.Marshal(got); !strings.Contains(string(b), `"spawnedTasks"`) || !strings.Contains(string(b), spawnedID) {
		t.Fatalf("主任务详情应列出派出的后台任务: %s", b)
	}
	got = e.mustInvokeAgent(t, principal(task.UserID), "platform.agent.task.get", map[string]any{"taskId": spawnedID})
	if got["spawnedBy"] != task.ID.String() {
		t.Fatalf("后台任务详情应有 spawnedBy: %v", got["spawnedBy"])
	}
	// 后台任务按普通任务被领取执行
	if done := e.runClaimed(t, sid); done.State != TaskDone {
		t.Fatalf("后台任务应完成: %s", done.State)
	}
	// 他人的任务 / 与本任务无关的任务：task_status 返回 not_found
	other := e.createAgentTask(t, task.UserID, task.ConversationID)
	if _, err := e.svc.agentTaskStatus(ctx, task, other.ID.String()); contract.AsError(err) == nil || contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("无关任务应 not_found: %v", err)
	}
}

func TestAgentWaitUntilWakesTask(t *testing.T) {
	clock := &testClock{now: time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)}
	e := newTestEnv(t, func(d *Deps) { d.Now = clock.Now })
	ctx := context.Background()
	clearAgentTasks(t, e)
	model := &agentFakeModel{}
	model.steps = []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("w0", AgentToolWaitUntil, `{"delaySeconds":691200}`)), nil
		},
		func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
			if txt := lastMessageText(req); !strings.Contains(txt, "7 天") {
				t.Errorf("超过 7 天应回灌校验错误: %s", txt)
			}
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("w1", AgentToolWaitUntil, `{"delaySeconds":60,"reason":"等对方回复邮件"}`)), nil
		},
		func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
			if txt := lastMessageText(req); !strings.Contains(txt, "【定时唤醒】") {
				t.Errorf("唤醒后应收到【定时唤醒】: %s", txt)
			}
			return agentTextResponse("对方已回复"), nil
		},
	}
	task, cat := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat})
	res, err := e.svc.RunTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	cur := res.Task
	if cur.State != TaskWaitingExternal || cur.WaitingFor == nil || cur.WaitingFor.ID != agentTimerWaitID ||
		!cur.WaitingFor.ExpiresAt.Equal(clock.Now().Add(time.Minute)) {
		t.Fatalf("应进入定时等待: %s %+v", cur.State, cur.WaitingFor)
	}
	// 定时等待不占员工的并行名额
	var all, turns int
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, schedQ("user_active_counts"), task.UserID, uuid.Nil, AgentTurnPriority).Scan(&all, &turns)
	})
	if all != 0 {
		t.Fatalf("定时等待不应占名额，实际 %d", all)
	}
	// 未到点：不唤醒
	if _, err := e.svc.ExpireWaitingTasks(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if cur, _ = e.svc.GetTask(ctx, task.ID); cur.State != TaskWaitingExternal {
		t.Fatalf("未到点不应唤醒: %s", cur.State)
	}
	clock.Add(61 * time.Second)
	if _, err := e.svc.ExpireWaitingTasks(ctx, 10); err != nil {
		t.Fatal(err)
	}
	cur, _ = e.svc.GetTask(ctx, task.ID)
	if cur.State != TaskRunning || cur.LeaseUntil != nil || cur.WaitingFor != nil {
		t.Fatalf("到点应回到待领取（running 无租约）: %s lease=%v", cur.State, cur.LeaseUntil)
	}
	claimed, err := e.svc.ClaimTasks(ctx, ClaimTasksInput{Limit: 5})
	if err != nil || len(claimed) != 1 || claimed[0].ID != task.ID {
		t.Fatalf("唤醒后应可被领取: %v %v", taskIDs(claimed), err)
	}
	res, err = e.svc.RunTask(ctx, task.ID)
	if err != nil || res.Task.State != TaskDone {
		t.Fatalf("唤醒后应继续完成: %v %+v", err, res.Task)
	}
}

// agentJobShell 阻塞到 release 或 ctx 取消，模拟长命令。
type agentJobShell struct {
	mu       sync.Mutex
	release  chan struct{}
	started  chan string
	canceled bool
}

func newAgentJobShell() *agentJobShell {
	return &agentJobShell{release: make(chan struct{}), started: make(chan string, 4)}
}

func (s *agentJobShell) Exec(ctx context.Context, task *Task, command string, _ time.Duration) (*AgentShellResult, error) {
	s.started <- command
	select {
	case <-s.release:
		return &AgentShellResult{ExitCode: 0, Stdout: "build ok: " + command, DurationMS: 1500, ExecID: uuid.NewString()}, nil
	case <-ctx.Done():
		s.mu.Lock()
		s.canceled = true
		s.mu.Unlock()
		return &AgentShellResult{ExitCode: -1, Canceled: true, Warning: "命令已取消"}, context.Canceled
	}
}

func (s *agentJobShell) wasCanceled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.canceled
}

func shellJobStatus(t *testing.T, e *testEnv, id string) string {
	t.Helper()
	var st string
	personalChatScan(t, e, `SELECT status FROM platform.agent_shell_job WHERE id = $1`, []any{uuid.MustParse(id)}, &st)
	return st
}

func TestAgentShellExecWaitsWithoutWorker(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	clearAgentTasks(t, e)
	sh := newAgentJobShell()
	var jobID string
	model := &agentFakeModel{}
	model.steps = []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("s1", AgentToolShellExec,
				`{"command":"make all","description":"编译项目"}`)), nil
		},
		func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
			if txt := lastMessageText(req); !strings.Contains(txt, "【命令结束】") || !strings.Contains(txt, "build ok") {
				t.Errorf("唤醒后应收到命令结果: %s", txt)
			}
			jobID = lastToolID(t, req)
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("s2", AgentToolShellOutput,
				`{"execId":"`+jobID+`","offset":6}`)), nil
		},
		func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
			if txt := lastMessageText(req); !strings.Contains(txt, `"status":"done"`) || !strings.Contains(txt, `ok: make all`) {
				t.Errorf("shell_output 应返回从 offset 起的输出: %s", txt)
			}
			return agentTextResponse("编译完成"), nil
		},
	}
	task, cat := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: sh})
	res, err := e.svc.RunTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if tn := subtaskToolNames(model.request(t, 0)); !tn[AgentToolShellExec] || !tn[AgentToolShellOutput] || !tn[AgentToolShellKill] {
		t.Fatalf("应有后台命令工具: %v", tn)
	}
	// RunTask 立即返回（不占 worker），任务等待命令结束
	if res.Task.State != TaskWaitingExternal || res.Task.WaitingFor == nil || !strings.HasPrefix(res.Task.WaitingFor.ID, agentShellWaitPrefix) {
		t.Fatalf("应等待后台命令: %s %+v", res.Task.State, res.Task.WaitingFor)
	}
	if cmd := <-sh.started; cmd != "make all" {
		t.Fatalf("命令 = %q", cmd)
	}
	id := strings.TrimPrefix(res.Task.WaitingFor.ID, agentShellWaitPrefix)
	if st := shellJobStatus(t, e, id); st != "running" {
		t.Fatalf("命令状态 = %s", st)
	}
	close(sh.release)
	waitFor(t, "命令结束后任务回到待领取", 5*time.Second, func() bool {
		cur, _ := e.svc.GetTask(ctx, task.ID)
		return cur.State == TaskRunning && cur.LeaseUntil == nil
	})
	if st := shellJobStatus(t, e, id); st != "done" {
		t.Fatalf("命令状态 = %s", st)
	}
	if final := e.runClaimed(t, task.ID); final.State != TaskDone {
		t.Fatalf("任务应完成: %s %+v", final.State, final.Error)
	}
	if jobID != id {
		t.Fatalf("模型拿到的 execId = %s，want %s", jobID, id)
	}
}

func TestAgentShellExecNoWaitAndKill(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	clearAgentTasks(t, e)
	sh := newAgentJobShell()
	model := &agentFakeModel{}
	var jobID string
	model.steps = []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("s1", AgentToolShellExec,
				`{"command":"python serve.py","wait":false}`)), nil
		},
		func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
			jobID = lastToolID(t, req)
			<-sh.started
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("s2", AgentToolShellOutput, `{"execId":"`+jobID+`"}`)), nil
		},
		func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
			if txt := lastMessageText(req); !strings.Contains(txt, `"status":"running"`) {
				t.Errorf("运行中应返回 running: %s", txt)
			}
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("s3", AgentToolShellKill, `{"execId":"`+jobID+`"}`)), nil
		},
		func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
			if txt := lastMessageText(req); !strings.Contains(txt, `"status":"killed"`) {
				t.Errorf("终止后应返回 killed: %s", txt)
			}
			return agentTextResponse("已停止"), nil
		},
	}
	task, cat := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: sh})
	res, err := e.svc.RunTask(ctx, task.ID)
	if err != nil || res.Task.State != TaskDone {
		t.Fatalf("任务应完成: %v %+v", err, res.Task)
	}
	waitFor(t, "命令被终止", 5*time.Second, sh.wasCanceled)
	if st := shellJobStatus(t, e, jobID); st != "killed" {
		t.Fatalf("命令状态 = %s", st)
	}
}

// 等待后台命令超过 TTL（命令超时 + 宽限）：任务转 blocked(timeout)，命令被终止。
func TestAgentShellExecWaitTTLExpires(t *testing.T) {
	clock := &testClock{now: time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)}
	e := newTestEnv(t, func(d *Deps) { d.Now = clock.Now })
	ctx := context.Background()
	clearAgentTasks(t, e)
	sh := newAgentJobShell()
	model := &agentFakeModel{}
	model.steps = []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("s1", AgentToolShellExec,
				`{"command":"sleep 9999","timeoutMs":60000}`)), nil
		},
	}
	task, cat := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: sh})
	res, err := e.svc.RunTask(ctx, task.ID)
	if err != nil || res.Task.State != TaskWaitingExternal {
		t.Fatalf("应等待后台命令: %v %+v", err, res.Task)
	}
	<-sh.started
	if want := clock.Now().Add(time.Minute + agentShellWaitGrace); !res.Task.WaitingFor.ExpiresAt.Equal(want) {
		t.Fatalf("等待到期 = %s，want %s", res.Task.WaitingFor.ExpiresAt, want)
	}
	clock.Add(time.Minute + agentShellWaitGrace + time.Second)
	if _, err := e.svc.ExpireWaitingTasks(ctx, 10); err != nil {
		t.Fatal(err)
	}
	cur, _ := e.svc.GetTask(ctx, task.ID)
	if cur.State != TaskBlocked || cur.Error == nil || cur.Error.Reason != ReasonTimeout {
		t.Fatalf("TTL 到期应 blocked(timeout): %s %+v", cur.State, cur.Error)
	}
	waitFor(t, "到期后命令被终止", 5*time.Second, sh.wasCanceled)
	id := strings.TrimPrefix(res.Task.WaitingFor.ID, agentShellWaitPrefix)
	waitFor(t, "命令记为 killed", 5*time.Second, func() bool { return shellJobStatus(t, e, id) == "killed" })
}

// spawn_task 幂等（ADR-481）：崩溃恢复后同一位置（同一检查点）重新生成同一个派出调用时，
// 返回已派出的后台任务，不重复派出；不同位置或不同目标照常派出。
func TestAgentSpawnTaskIdempotent(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	clearAgentTasks(t, e)
	model := &agentFakeModel{}
	task, cat := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{}, func(in *CreateTaskInput) {
		in.Priority = AgentTurnPriority
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat})
	sp := agentSpawnSpec{Title: "整理回款", Goal: "整理上周回款并写成表格"}
	a, err := e.svc.agentSpawnTask(ctx, task, sp, agentSpawnKey(3, sp))
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.svc.agentSpawnTask(ctx, task, sp, agentSpawnKey(3, sp))
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != b.ID {
		t.Fatalf("同一位置的同一派出应返回同一后台任务: %s / %s", a.ID, b.ID)
	}
	var n int
	personalChatScan(t, e, `SELECT count(*)::int FROM platform.agent_task WHERE spawned_by_task_id = $1`, []any{task.ID}, &n)
	if n != 1 {
		t.Fatalf("派出 %d 个后台任务，want 1", n)
	}
	// 已派出的后台任务结束后重放同一调用：仍返回它，不新建
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.agent_task SET state = 'done' WHERE id = $1`, a.ID)
		return err
	})
	if c, err := e.svc.agentSpawnTask(ctx, task, sp, agentSpawnKey(3, sp)); err != nil || c.ID != a.ID {
		t.Fatalf("重放应返回已结束的同一任务: %v %v", c, err)
	}
	// 下一个检查点位置、或目标不同：新派出
	c, err := e.svc.agentSpawnTask(ctx, task, sp, agentSpawnKey(5, sp))
	if err != nil || c.ID == a.ID {
		t.Fatalf("不同位置应新派出: %v %v", c, err)
	}
	sp2 := agentSpawnSpec{Title: "整理回款", Goal: "整理本月回款"}
	d, err := e.svc.agentSpawnTask(ctx, task, sp2, agentSpawnKey(3, sp2))
	if err != nil || d.ID == a.ID || d.ID == c.ID {
		t.Fatalf("不同目标应新派出: %v %v", d, err)
	}
}
