package platform

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 审计 B1：StopReason=max_tokens 且响应带 tool_use 时不得执行任何工具调用（截断参数可能产生副作用）。
func TestAgentRuntimeMaxTokensDoesNotExecuteTools(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return &AgentModelResponse{
				Content:    []AgentContentBlock{agentToolUseBlock("call-1", "crm.customer.update", `{"id":"c1"}`)},
				StopReason: "max_tokens", Usage: AgentUsage{InputTokens: 10, OutputTokens: 5},
			}, nil
		},
	}}
	inv := &agentFakeInvoker{}
	tools := []AgentToolInfo{agentToolInfo("crm.customer.update", "更新客户", contract.KindMutation)}
	task, _ := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
		in.AllowedCaps = []string{"crm.customer.update"}
	})
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if inv.callCount() != 0 {
		t.Fatalf("max_tokens 截断响应不得执行工具：invoker 调用数 = %d", inv.callCount())
	}
	if res.Task.State != TaskFailed || res.Task.Error == nil || res.Task.Error.Reason != ReasonModelError {
		t.Fatalf("截断应以 model_error failed: state=%s err=%+v", res.Task.State, res.Task.Error)
	}
	turns, err := e.svc.ListTurns(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 1 || turns[0].State != TurnFailed || len(turns[0].ToolCalls) != 0 {
		t.Fatalf("截断回合不应记录工具调用: %+v", turns)
	}
}

// 审计 H1：工具在超时后仍成功返回时，必须按成功处理，不能改判超时让模型重试写操作。
func TestAgentRuntimeToolTimeoutSuccessIsNotRetried(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("call-1", "crm.customer.update", `{"id":"c1"}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("已更新"), nil
		},
	}}
	inv := &agentFakeInvoker{fn: func(context.Context, *contract.Principal, string, json.RawMessage) (*contract.Result, error) {
		time.Sleep(40 * time.Millisecond) // 超过 ToolTimeout 但实际成功
		return &contract.Result{Value: map[string]any{"ok": true, "updated": true}}, nil
	}}
	tools := []AgentToolInfo{agentToolInfo("crm.customer.update", "更新客户", contract.KindMutation)}
	task, cat := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
		in.AllowedCaps = []string{"crm.customer.update"}
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat, ToolTimeout: 15 * time.Millisecond})
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if inv.callCount() != 1 {
		t.Fatalf("成功返回的写操作不得因超时被重试：invoker 调用数 = %d", inv.callCount())
	}
	if res.Task.State != TaskDone {
		t.Fatalf("任务应 done: state=%s err=%+v", res.Task.State, res.Task.Error)
	}
}

// 审计 H1：有副作用调用超时且无结果 → blocked(incomplete_effect)，不写可重试错误结果、不自动重放。
func TestAgentRuntimeSideEffectTimeoutBlocksWithoutReplay(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("call-1", "crm.customer.update", `{"id":"c1"}`)), nil
		},
	}}
	inv := &agentFakeInvoker{fn: func(ctx context.Context, _ *contract.Principal, _ string, _ json.RawMessage) (*contract.Result, error) {
		<-ctx.Done()
		return nil, contract.Errorf(contract.CodeUnavailable, "上游超时")
	}}
	tools := []AgentToolInfo{agentToolInfo("crm.customer.update", "更新客户", contract.KindMutation)}
	task, cat := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
		in.AllowedCaps = []string{"crm.customer.update"}
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat, ToolTimeout: 20 * time.Millisecond})
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if inv.callCount() != 1 {
		t.Fatalf("invoker 调用数 = %d，want 1", inv.callCount())
	}
	if res.Task.State != TaskBlocked || res.Task.Error == nil || res.Task.Error.Reason != ReasonIncompleteEffect {
		t.Fatalf("有副作用超时应 blocked(incomplete_effect): state=%s err=%+v", res.Task.State, res.Task.Error)
	}
	turns, _ := e.svc.ListTurns(context.Background(), task.ID)
	if len(turns) != 1 || turns[0].State != TurnFailed || len(turns[0].ToolCalls) != 1 || turns[0].ToolCalls[0].SideEffect != true || turns[0].ToolCalls[0].HasResult() {
		t.Fatalf("应记录未决副作用（无 Result）: %+v", turns)
	}
	// 再次 RunTask（模拟误重试）：blocked 不执行；即使手工置 running，也因检查点后未完成副作用被拦截，不会重复调用。
	if _, err := e.svc.ResumeTask(context.Background(), task.ID, nil); err == nil {
		t.Fatal("未决副作用 blocked 任务 resume 应 conflict")
	}
	if inv.callCount() != 1 {
		t.Fatalf("不得重放副作用：invoker 调用数 = %d", inv.callCount())
	}
}

// 审计 B2：副作用已成功但回合未完成（取消/失败）时，再次运行不得从旧检查点重放；应转 blocked 等人工确认。
func TestAgentRuntimeCancelAfterSideEffectNoReplay(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
				agentToolUseBlock("call-1", "crm.customer.update", `{"id":"c1"}`),
				agentToolUseBlock("call-2", "crm.customer.query", `{"id":"c1"}`),
			), nil
		},
	}}
	started := make(chan struct{})
	inv := &agentFakeInvoker{fn: func(ctx context.Context, _ *contract.Principal, capID string, _ json.RawMessage) (*contract.Result, error) {
		if capID == "crm.customer.query" {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return &contract.Result{Value: map[string]any{"ok": true}}, nil
	}}
	tools := []AgentToolInfo{
		agentToolInfo("crm.customer.update", "更新客户", contract.KindMutation),
		agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery),
	}
	task, _ := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
		in.AllowedCaps = []string{"crm.customer.update", "crm.customer.query"}
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := e.svc.RunTask(ctx, task.ID); done <- err }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("等待第二个工具调用超时")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("取消后 RunTask 未返回")
	}
	if inv.callCount() != 2 {
		t.Fatalf("首轮应调用 2 次（update 成功 + query 取消），实际 %d", inv.callCount())
	}
	// 再次 RunTask：不得重头重放 update；检查点后未完成且含副作用 → blocked。
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("再次 RunTask: %v", err)
	}
	if inv.callCount() != 2 {
		t.Fatalf("副作用不得被重放：invoker 调用数 = %d", inv.callCount())
	}
	if res.Task.State != TaskBlocked || res.Task.Error == nil || res.Task.Error.Reason != ReasonIncompleteEffect {
		t.Fatalf("应 blocked(incomplete_effect): state=%s err=%+v", res.Task.State, res.Task.Error)
	}
}

// 审计 M4：只有 Confirm=approval 的能力结果才按 pending_approval 进入 waiting_approval；普通业务结果形状相同不误判。
func TestAgentRuntimePendingApprovalShapeRequiresConfirmPolicy(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("call-1", "crm.customer.query", `{"id":"c1"}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("查询完成"), nil
		},
	}}
	inv := &agentFakeInvoker{fn: func(context.Context, *contract.Principal, string, json.RawMessage) (*contract.Result, error) {
		// 普通查询能力恰好返回与审批等待同形的结果。
		return &contract.Result{Value: map[string]any{"status": "pending_approval", "approvalInstanceId": "ap-x"}}, nil
	}}
	tools := []AgentToolInfo{agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery)}
	task, _ := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
		in.AllowedCaps = []string{"crm.customer.query"}
	})
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if res.Task.State != TaskDone {
		t.Fatalf("非 Confirm=approval 能力不应进入 waiting_approval: state=%s waiting=%+v err=%+v", res.Task.State, res.Task.WaitingFor, res.Task.Error)
	}
	if inv.callCount() != 1 || model.callCount() != 2 {
		t.Fatalf("应正常调用并回灌模型: inv=%d model=%d", inv.callCount(), model.callCount())
	}
}

// 审计 H4-2 真实等待流程：进入 waiting_approval 时持久化 assistant tool_use；审批回灌后检查点严格配对，
// 下一回合模型请求同时含 assistant(tool_use) 与 tool_result（真实 provider 不再 400）。
func TestAgentWaitingApprovalPersistsResponseAndResumesPaired(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("call-a", "crm.contract.publish", `{"id":"c1"}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("合同已发布"), nil
		},
	}}
	inv := &agentFakeInvoker{fn: func(context.Context, *contract.Principal, string, json.RawMessage) (*contract.Result, error) {
		return &contract.Result{Value: map[string]any{"status": "pending_approval", "approvalInstanceId": "ap-real-1"}}, nil
	}}
	publish := agentToolInfo("crm.contract.publish", "发布合同", contract.KindMutation)
	publish.Confirm = contract.ConfirmApproval
	task, _ := agentRuntimeSetup(t, e, []AgentToolInfo{publish}, model, inv, func(in *CreateTaskInput) {
		in.AllowedCaps = []string{"crm.contract.publish"}
		in.Budget = json.RawMessage(`{"maxModelCalls":5,"maxWrites":5}`)
	})
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("RunTask(1): %v", err)
	}
	if res.Task.State != TaskWaitingApproval || res.Task.WaitingFor == nil || res.Task.WaitingFor.ID != "ap-real-1" {
		t.Fatalf("应 waiting_approval(ap-real-1): state=%s waiting=%+v", res.Task.State, res.Task.WaitingFor)
	}
	turns, err := e.svc.ListTurns(context.Background(), task.ID)
	if err != nil || len(turns) != 1 {
		t.Fatalf("turns: %+v %v", turns, err)
	}
	if !strings.Contains(string(turns[0].Response), `"tool_use"`) || !strings.Contains(string(turns[0].Response), "call-a") {
		t.Fatalf("等待回合必须持久化 assistant tool_use 响应: %s", turns[0].Response)
	}
	// 审批通过并执行成功 → 回灌。
	if err := e.svc.ResumeAgentApprovalResult(context.Background(), "agent:"+task.ID.String(), "ap-real-1", json.RawMessage(`{"published":true,"id":"c1"}`)); err != nil {
		t.Fatalf("ResumeAgentApprovalResult: %v", err)
	}
	res2, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("RunTask(2): %v", err)
	}
	if res2.Task.State != TaskDone {
		t.Fatalf("审批恢复后应 done: state=%s err=%+v", res2.Task.State, res2.Task.Error)
	}
	req := model.request(t, 1)
	joinedBytes, _ := json.Marshal(req.Messages)
	joined := string(joinedBytes)
	ai := strings.Index(joined, `"tool_use"`)
	tr := strings.Index(joined, `"tool_result"`)
	if ai < 0 || tr < 0 || ai > tr {
		t.Fatalf("模型第二回合必须收到成对 assistant tool_use + tool_result: %s", joined)
	}
	if !strings.Contains(joined, `"id":"c1"`) || !strings.Contains(joined, `"toolUseId":"call-a"`) {
		t.Fatalf("tool_use 与 tool_result 的 ID/参数应一致: %s", joined)
	}
}
