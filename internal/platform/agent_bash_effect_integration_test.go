package platform

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// bash 写前记录（review-agent-billing 第 3 项、ADR-199）：bash 与能力调用一样先落库再执行；
// 执行中断（优雅停机/崩溃）后不自动重跑，任务 blocked 并提供「重新执行 / 跳过 / 查看输出」。

// agentHookShell 在 Exec 中回调 hook（可阻塞直到 ctx 取消）。
type agentHookShell struct {
	mu    sync.Mutex
	n     int
	hook  func(ctx context.Context, task *Task) (*AgentShellResult, error)
	cmds  []string
	start chan struct{}
}

func (s *agentHookShell) Exec(ctx context.Context, task *Task, command string, _ time.Duration) (*AgentShellResult, error) {
	s.mu.Lock()
	s.n++
	s.cmds = append(s.cmds, command)
	s.mu.Unlock()
	if s.hook != nil {
		return s.hook(ctx, task)
	}
	return &AgentShellResult{ExitCode: 0, Stdout: "ok"}, nil
}

func (s *agentHookShell) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n
}

func bashTaskSetup(t *testing.T, e *testEnv, model *agentFakeModel, sh AgentShell) *Task {
	t.Helper()
	task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{}, func(in *CreateTaskInput) {
		in.Source = []string{SourceConsoleInput}
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: sh})
	return task
}

func TestAgentBashWriteAheadRecord(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("b1", "bash", `{"command":"touch x"}`)), nil
		},
	}}
	var taskID uuid.UUID
	var sawPending bool
	sh := &agentHookShell{}
	sh.hook = func(ctx context.Context, task *Task) (*AgentShellResult, error) {
		turns, err := e.svc.ListTurns(context.WithoutCancel(ctx), taskID)
		if err == nil {
			for _, tr := range turns {
				for _, c := range tr.ToolCalls {
					if c.ID == "b1" && c.SideEffect && !c.HasResult() {
						sawPending = true
					}
				}
			}
		}
		return &AgentShellResult{ExitCode: 0, Stdout: "ok"}, nil
	}
	task := bashTaskSetup(t, e, model, sh)
	taskID = task.ID
	if _, err := e.svc.RunTask(context.Background(), task.ID); err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if !sawPending {
		t.Fatal("bash 执行前应已写入「有副作用、无结果」的调用记录")
	}
}

func TestAgentBashInterruptedNotRerun(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
				agentToolUseBlock("b1", "bash", `{"command":"./deploy.sh"}`),
				agentToolUseBlock("b2", "bash", `{"command":"echo after"}`)), nil
		},
	}}
	started := make(chan struct{})
	sh := &agentHookShell{}
	sh.hook = func(ctx context.Context, _ *Task) (*AgentShellResult, error) {
		close(started)
		<-ctx.Done() // 模拟长命令执行中进程优雅停机
		return nil, ctx.Err()
	}
	task := bashTaskSetup(t, e, model, sh)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := e.svc.RunTask(ctx, task.ID); done <- err }()
	<-started
	cancel()
	<-done

	// 新进程重新领取并推进：不得自动重跑 bash，任务转 blocked。
	sh.hook = nil
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("重新推进: %v", err)
	}
	if res.Task.State != TaskBlocked {
		t.Fatalf("中断的 bash 不得自动重跑，应 blocked：%s", res.Task.State)
	}
	if sh.count() != 1 {
		t.Fatalf("bash 被重复执行：%d 次", sh.count())
	}

	// 查看输出：任务详情列出待处理的副作用（命令原文），供员工选择。
	pend, err := e.svc.PendingTaskEffects(context.Background(), task.ID)
	if err != nil || len(pend) != 1 || pend[0].CallID != "b1" || pend[0].Kind != "command" || pend[0].Command != "./deploy.sh" {
		t.Fatalf("待处理副作用 = %+v（%v）", pend, err)
	}

	// 员工选择「跳过」：写入结果并继续；模型下一回合看到「用户选择跳过」。
	model.steps = append(model.steps, func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
		last := req.Messages[len(req.Messages)-1]
		var got []string
		for _, b := range last.Content {
			got = append(got, b.ToolUseID+":"+b.Content)
		}
		joined := strings.Join(got, "|")
		if !strings.Contains(joined, "b1:") || !strings.Contains(joined, "skipped_by_user") || !strings.Contains(joined, "b2:") {
			t.Errorf("恢复后上下文应包含两个调用的结果：%s", joined)
		}
		return agentTextResponse("好的，已跳过部署"), nil
	})
	me := task.UserID
	if _, err := e.svc.ResolveTaskEffects(context.Background(), task.ID, EffectActionSkip, &me); err != nil {
		t.Fatalf("ResolveTaskEffects: %v", err)
	}
	res, err = e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("继续推进: %v", err)
	}
	if res.Task.State != TaskDone || sh.count() != 1 {
		t.Fatalf("跳过后应完成且不再执行命令：state=%s shell=%d", res.Task.State, sh.count())
	}
}

func TestAgentResolveEffectsRerunAndGuards(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("b1", "bash", `{"command":"./sync.sh"}`)), nil
		},
	}}
	sh := &agentHookShell{}
	sh.hook = func(context.Context, *Task) (*AgentShellResult, error) {
		return nil, contract.Errorf(contract.CodeInternal, "沙箱连接中断")
	}
	task := bashTaskSetup(t, e, model, sh)
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if res.Task.State != TaskBlocked {
		t.Fatalf("结果未知应 blocked：%s", res.Task.State)
	}
	evs, _ := e.svc.ListTaskEvents(context.Background(), task.ID, 0, 200)
	if len(agentEventsOfType(evs, TaskEventEffectPending)) == 0 {
		t.Fatalf("应写 effect_pending 事件：%v", taskEventTypes(evs))
	}
	me := task.UserID
	if _, err := e.svc.ResolveTaskEffects(context.Background(), task.ID, "bogus", &me); err == nil {
		t.Fatal("非法 action 应拒绝")
	}
	model.steps = append(model.steps, func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
		last := req.Messages[len(req.Messages)-1]
		if len(last.Content) == 0 || !strings.Contains(last.Content[0].Content, "rerun_requested") {
			t.Errorf("重新执行应把用户决定写入结果：%+v", last.Content)
		}
		return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("b2", "bash", `{"command":"./sync.sh"}`)), nil
	}, func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
		return agentTextResponse("已重新同步"), nil
	})
	sh.hook = nil
	if _, err := e.svc.ResolveTaskEffects(context.Background(), task.ID, EffectActionRerun, &me); err != nil {
		t.Fatalf("rerun: %v", err)
	}
	res, err = e.svc.RunTask(context.Background(), task.ID)
	if err != nil || res.Task.State != TaskDone {
		t.Fatalf("重新执行后应完成：%v %+v", err, res.Task)
	}
	if sh.count() != 2 {
		t.Fatalf("重新执行应再次执行命令一次：%d", sh.count())
	}
	// 非 blocked 任务不可处理。
	if _, err := e.svc.ResolveTaskEffects(context.Background(), task.ID, EffectActionSkip, &me); err == nil {
		t.Fatal("已完成任务不应能处理副作用")
	}
}
