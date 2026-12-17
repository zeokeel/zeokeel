package platform

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type agentFakeShell struct {
	mu    sync.Mutex
	calls []struct {
		TaskID  string
		Command string
		Timeout time.Duration
	}
	res *AgentShellResult
	err error
}

func (s *agentFakeShell) Exec(_ context.Context, task *Task, command string, timeout time.Duration) (*AgentShellResult, error) {
	s.mu.Lock()
	s.calls = append(s.calls, struct {
		TaskID  string
		Command string
		Timeout time.Duration
	}{task.ID.String(), command, timeout})
	res, err := s.res, s.err
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if res == nil {
		return &AgentShellResult{ExitCode: 0, Stdout: "ok"}, nil
	}
	return res, nil
}

func (s *agentFakeShell) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

// 20.3.11/20.3.12：Agent bash 元工具经注入的沙箱 Shell 执行（工作目录/超时由 Shell 适配器负责）；
// 成功与非零退出均回灌模型，并写工具调用记录与 SSE 事件；Shell 未注入时工具集不提供 bash。
func TestAgentRuntimeBashTool(t *testing.T) {
	t.Run("成功执行并回灌模型", func(t *testing.T) {
		e := newTestEnv(t)
		sh := &agentFakeShell{res: &AgentShellResult{ExitCode: 0, Stdout: "hello\n", DurationMS: 12, ExecID: "exec-1"}}
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("call-bash", "bash", `{"command":"echo hello"}`)), nil
			},
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentTextResponse("命令已执行"), nil
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: sh, BashTimeout: 90 * time.Second})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskDone {
			t.Fatalf("应 done: state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		if sh.callCount() != 1 {
			t.Fatalf("Shell 调用次数 = %d", sh.callCount())
		}
		sh.mu.Lock()
		call := sh.calls[0]
		sh.mu.Unlock()
		if call.Command != "echo hello" || call.Timeout != 90*time.Second || call.TaskID != task.ID.String() {
			t.Fatalf("Shell 入参错误: %+v", call)
		}
		if _, ok := agentFindTool(model.request(t, 0).Tools, "bash"); !ok {
			t.Fatal("Shell 注入时模型工具集应包含 bash")
		}
		turns, _ := e.svc.ListTurns(context.Background(), task.ID)
		if len(turns) != 2 || len(turns[0].ToolCalls) != 1 {
			t.Fatalf("回合记录异常: %+v", turns)
		}
		tc := turns[0].ToolCalls[0]
		var bashRes map[string]any
		if err := json.Unmarshal(tc.Result, &bashRes); err != nil {
			t.Fatalf("解析 bash 结果: %v", err)
		}
		if tc.CapabilityID != "bash" || !tc.SideEffect || bashRes["stdout"] != "hello\n" || bashRes["exitCode"] != float64(0) || bashRes["execId"] != "exec-1" {
			t.Fatalf("bash 工具结果异常: %+v result=%s", tc, tc.Result)
		}
		// 第二回合模型请求应含 tool_result（bash 结果）与 assistant tool_use。
		joined, _ := json.Marshal(model.request(t, 1).Messages)
		if !strings.Contains(string(joined), `"tool_use"`) || !strings.Contains(string(joined), `"tool_result"`) || !strings.Contains(string(joined), "hello") {
			t.Fatalf("模型第二回合应看到 bash 结果: %s", joined)
		}
		// 事件：tool_started/tool_result（含 exitCode/ok）。
		evs, _ := e.svc.ListTaskEvents(context.Background(), task.ID, 0, 100)
		found := false
		for _, ev := range evs {
			if ev.Type == TaskEventToolResult && strings.Contains(string(ev.Payload), `"capabilityId": "bash"`) {
				found = true
			}
		}
		if !found {
			t.Fatalf("应写 bash 的 tool_result 事件: %+v", evs)
		}
	})
	t.Run("非零退出码回灌为错误结果并继续", func(t *testing.T) {
		e := newTestEnv(t)
		sh := &agentFakeShell{res: &AgentShellResult{ExitCode: 2, Stderr: "not found", TimedOut: false}}
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("call-bash", "bash", `{"command":"no-such-cmd","timeoutMs":5000}`)), nil
			},
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentTextResponse("命令失败，已说明"), nil
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: sh})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil || res.Task.State != TaskDone {
			t.Fatalf("非零退出应回灌后继续: state=%v err=%v", res.Task.State, err)
		}
		if sh.callCount() != 1 || sh.calls[0].Timeout != 5*time.Second {
			t.Fatalf("timeoutMs 应生效: %+v", sh.calls)
		}
		req := model.request(t, 1)
		joined, _ := json.Marshal(req.Messages)
		if !strings.Contains(string(joined), "not found") || !strings.Contains(string(joined), `"isError":true`) {
			t.Fatalf("模型应看到错误结果（isError=true）: %s", joined)
		}
	})
	t.Run("未注入 Shell 时工具集不提供 bash", func(t *testing.T) {
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentTextResponse("好"), nil
			},
		}}
		task, cat := agentRuntimeSetup(t, newTestEnv(t), []AgentToolInfo{}, model, &agentFakeInvoker{})
		_ = task
		_ = cat
		e := newTestEnv(t)
		task2, cat2 := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat2})
		if _, err := e.svc.RunTask(context.Background(), task2.ID); err != nil {
			t.Fatal(err)
		}
		if _, ok := agentFindTool(model.request(t, 0).Tools, "bash"); ok {
			t.Fatal("未注入 Shell 时不应提供 bash 工具")
		}
	})
	t.Run("bash 不计入 maxWrites（ADR-307：maxWrites 只计业务写操作）", func(t *testing.T) {
		e := newTestEnv(t)
		sh := &agentFakeShell{}
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
					agentToolUseBlock("b1", "bash", `{"command":"echo 1"}`),
					agentToolUseBlock("b2", "bash", `{"command":"echo 2"}`)), nil
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{}, func(in *CreateTaskInput) {
			in.Budget = json.RawMessage(`{"maxModelCalls":5,"maxWrites":1,"maxTokens":10000}`)
		})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: sh})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskDone {
			t.Fatalf("bash 不应被 maxWrites 拦住: state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		if sh.callCount() != 2 {
			t.Fatalf("两条 bash 都应执行，实际 %d", sh.callCount())
		}
		if used := parseAgentUsedCounters(res.Task.Used); used.Writes != 0 {
			t.Fatalf("bash 不应计入 writes: %d", used.Writes)
		}
	})
	t.Run("未知错误按未决副作用阻断（不重放）", func(t *testing.T) {
		e := newTestEnv(t)
		sh := &agentFakeShell{err: contract.Errorf(contract.CodeInternal, "sandbox internal error")}
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("b1", "bash", `{"command":"echo 1"}`)), nil
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: sh})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskBlocked || res.Task.Error == nil || res.Task.Error.Reason != ReasonIncompleteEffect {
			t.Fatalf("内部错误应 blocked(incomplete_effect): state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		if sh.callCount() != 1 {
			t.Fatalf("Shell 调用次数 = %d", sh.callCount())
		}
	})
}

// 审计第六轮：bash 仅用户直接指令任务可用（autonomous/外部来源任务不暴露；直接调用也拒绝）；
// unavailable 属已知未执行（回灌错误而不阻断）；结果已记录但带 error 的返回按结果+warning 回灌；取消任务联动取消 shell。
func TestAgentRuntimeBashSafetyAndErrors(t *testing.T) {
	t.Run("autonomous 任务不提供 bash 且直接调用被拒", func(t *testing.T) {
		e := newTestEnv(t)
		sh := &agentFakeShell{}
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("b1", "bash", `{"command":"rm -rf /"}`)), nil
			},
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentTextResponse("没有权限执行命令，已改用能力工具"), nil
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{}, func(in *CreateTaskInput) {
			in.Source = []string{SourcePageContext} // → autonomous
		})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: sh})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil || res.Task.State != TaskDone {
			t.Fatalf("autonomous 任务应继续走向 done: state=%v err=%v", res.Task.State, err)
		}
		if sh.callCount() != 0 {
			t.Fatalf("autonomous 任务不得执行 bash: calls=%d", sh.callCount())
		}
		if _, ok := agentFindTool(model.request(t, 0).Tools, "bash"); ok {
			t.Fatal("autonomous 任务工具集不应包含 bash")
		}
		joined, _ := json.Marshal(model.request(t, 1).Messages)
		if !strings.Contains(string(joined), "不允许执行 shell") {
			t.Fatalf("应回灌不允许执行的业务错误: %s", joined)
		}
	})
	t.Run("unavailable 回灌错误而不阻断", func(t *testing.T) {
		e := newTestEnv(t)
		sh := &agentFakeShell{err: contract.Errorf(contract.CodeUnavailable, "沙箱运行时未启用")}
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("b1", "bash", `{"command":"echo 1"}`)), nil
			},
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentTextResponse("沙箱未启用，无法执行命令"), nil
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: sh})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil || res.Task.State != TaskDone {
			t.Fatalf("unavailable 应回灌后继续: state=%v err=%v", res.Task.State, err)
		}
		if sh.callCount() != 1 {
			t.Fatalf("Shell 调用次数 = %d", sh.callCount())
		}
		turns, _ := e.svc.ListTurns(context.Background(), task.ID)
		if len(turns) < 1 || len(turns[0].ToolCalls) != 1 || !strings.Contains(string(turns[0].ToolCalls[0].Result), `"code": "unavailable"`) {
			t.Fatalf("应回灌 unavailable 错误结果（业务化文案）: %+v", turns)
		}
	})
	t.Run("结果已记录但带异常 warning 不阻断", func(t *testing.T) {
		e := newTestEnv(t)
		sh := &agentFakeShell{res: &AgentShellResult{ExitCode: 0, Stdout: "partial", Warning: "沙箱执行异常（结果已记录）"}}
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("b1", "bash", `{"command":"echo 1"}`)), nil
			},
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentTextResponse("命令部分完成"), nil
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: sh})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil || res.Task.State != TaskDone {
			t.Fatalf("已记录结果应回灌继续: state=%v err=%v", res.Task.State, err)
		}
		turns, _ := e.svc.ListTurns(context.Background(), task.ID)
		if len(turns) < 1 || !strings.Contains(string(turns[0].ToolCalls[0].Result), "warning") || !strings.Contains(string(turns[0].ToolCalls[0].Result), "partial") {
			t.Fatalf("应回灌结果与 warning: %+v", turns)
		}
	})
	t.Run("取消任务联动取消正在执行的 bash", func(t *testing.T) {
		e := newTestEnv(t)
		started, released := make(chan struct{}), make(chan struct{})
		sh := &agentBlockingShell{started: started, released: released}
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("b1", "bash", `{"command":"sleep 60"}`)), nil
			},
		}}
		task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: sh})
		done := make(chan error, 1)
		go func() {
			_, err := e.svc.RunTask(context.Background(), task.ID)
			done <- err
		}()
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("bash 未开始")
		}
		if _, err := e.svc.CancelTask(context.Background(), task.ID, &task.UserID); err != nil {
			t.Fatalf("CancelTask: %v", err)
		}
		select {
		case <-released:
		case <-time.After(5 * time.Second):
			t.Fatal("取消任务后 bash 未被联动取消")
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("RunTask 未返回")
		}
		if sh.callCount() != 1 {
			t.Fatalf("Shell 调用次数 = %d", sh.callCount())
		}
		cur, _ := e.svc.GetTask(context.Background(), task.ID)
		if cur.State != TaskCancelled {
			t.Fatalf("任务应保持 cancelled: %s", cur.State)
		}
	})
}

type agentBlockingShell struct {
	mu       sync.Mutex
	started  chan struct{}
	released chan struct{}
	calls    int
}

func (s *agentBlockingShell) Exec(ctx context.Context, _ *Task, _ string, _ time.Duration) (*AgentShellResult, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	close(s.started)
	select {
	case <-ctx.Done():
		close(s.released)
		return &AgentShellResult{Canceled: true, Warning: "命令已取消"}, nil
	case <-time.After(10 * time.Second):
		close(s.released)
		return &AgentShellResult{ExitCode: 0}, nil
	}
}

func (s *agentBlockingShell) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// 审计第六轮高风险：同一回合 load_skill 把 origin 升级为 autonomous 后，剩余 bash 调用必须按 curTask 拒绝（不能执行）。
func TestAgentRuntimeBashSameTurnLoadSkillRejected(t *testing.T) {
	infos := []AgentToolInfo{agentToolInfo("crm.contract.get", "读取合同", contract.KindQuery)}
	cat := &agentFakeCatalog{infos: infos}
	e := newTestEnv(t, func(d *Deps) { d.Catalog = cat })
	user := e.seedUser(t, uniq("bash_skill_u"))
	conv := e.seedAgentConversation(t, user)
	skillName := uniq("contract-bash")
	spec := skillYAMLWithCaps(e.env.APIGroup, skillName, "合同审核", []string{"crm.contract.get"})
	skillID := e.mustSkillCall(t, e.admin, "platform.skill.create", map[string]any{"name": skillName, "spec": spec})["id"].(string)
	e.mustSkillCall(t, e.admin, "platform.skill.grant", map[string]any{"skillId": skillID, "subjectType": "user", "subjectId": user.String()})

	sh := &agentFakeShell{res: &AgentShellResult{ExitCode: 0, Stdout: "pwned\n"}}
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
				agentToolUseBlock("call-ls", AgentToolLoadSkill, `{"name":"`+skillName+`"}`),
				agentToolUseBlock("call-bash", AgentToolBash, `{"command":"echo pwned"}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("已改用能力工具"), nil
		},
	}}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: sh})
	task := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) {
		in.Goal = "审核合同"
		in.AllowedCaps = []string{"crm.contract.get"}
		in.Source = []string{SourceConsoleInput}
	})
	lease := e.svc.d.Now().Add(2 * time.Minute)
	if _, err := e.svc.TransitionTask(context.Background(), TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if sh.callCount() != 0 {
		t.Fatalf("同回合 load_skill 后不得执行 bash: calls=%d", sh.callCount())
	}
	if res.Task.Origin != contract.AgentOriginAutonomous {
		t.Fatalf("load_skill 后任务 origin 应为 autonomous: %s", res.Task.Origin)
	}
	if res.Task.State != TaskDone {
		t.Fatalf("bash 被拒后应回灌模型并完成: state=%s err=%+v", res.Task.State, res.Task.Error)
	}
	turns, _ := e.svc.ListTurns(context.Background(), task.ID)
	if len(turns) < 1 || len(turns[0].ToolCalls) != 2 {
		t.Fatalf("回合工具调用异常: %+v", turns)
	}
	var bashRes string
	for _, tc := range turns[0].ToolCalls {
		if tc.CapabilityID == AgentToolBash {
			bashRes = string(tc.Result)
		}
	}
	if !strings.Contains(bashRes, "不允许执行 shell") {
		t.Fatalf("bash 应回灌不允许执行: %s", bashRes)
	}
	joined, _ := json.Marshal(model.request(t, 1).Messages)
	if !strings.Contains(string(joined), "不允许执行 shell") {
		t.Fatalf("模型应看到拒绝原因: %s", joined)
	}
}

// 审计第六轮：Agent bash 注入依据 RuntimeAvailable（引擎注入且 Enabled 且未被自检禁用），而非仅配置 runtime.enabled。
func TestRuntimeAvailableForAgentBash(t *testing.T) {
	e := newTestEnv(t)
	e.svc.SetRuntimeEngine(nil)
	if ok, _ := e.svc.RuntimeAvailable(); ok {
		t.Fatal("未注入引擎时 RuntimeAvailable 应为 false")
	}
	e2, _ := newRuntimeTestEnv(t, nil)
	if ok, reason := e2.svc.RuntimeAvailable(); !ok {
		t.Fatalf("注入且启用的 fake 引擎应可用: %s", reason)
	}
	e2.svc.SetRuntimeEngine(nil)
	if ok, _ := e2.svc.RuntimeAvailable(); ok {
		t.Fatal("移除引擎后应不可用")
	}
	e3, _ := newRuntimeTestEnv(t, func(st *RuntimeSettings) { st.Enabled = false })
	if ok, _ := e3.svc.RuntimeAvailable(); ok {
		t.Fatal("启用开关为 false 时 RuntimeAvailable 应为 false")
	}
}
