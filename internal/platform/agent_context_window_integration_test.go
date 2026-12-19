package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// agentWindowModel 是带上下文长度的假模型（实现 AgentContextModel，ADR-465）。
type agentWindowModel struct {
	*agentFakeModel
	window int
}

func (m agentWindowModel) ContextWindow(context.Context, string) int { return m.window }

func agentIsCompactRequest(req AgentModelRequest) bool {
	return len(req.Tools) == 0 && strings.Contains(req.System, "摘要")
}

// 压缩阈值按本次所用模型的上下文长度计算（ADR-465）：全局设置仍是默认 128000，模型只有 8000 时也会压缩。
func TestAgentContextUsesModelWindow(t *testing.T) {
	e := newTestEnv(t)
	huge := strings.Repeat("abcdefghij", 900) // ≈ 2250 token
	sh := &agentFakeShell{res: &AgentShellResult{ExitCode: 0, Stdout: huge}}
	compactCalls := 0
	steps := make([]func(context.Context, AgentModelRequest) (*AgentModelResponse, error), 12)
	for i := range steps {
		steps[i] = func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
			if agentIsCompactRequest(req) {
				compactCalls++
				return agentTextResponse("已读完前几段。"), nil
			}
			if i >= 6 {
				return agentTextResponse("分析完成"), nil
			}
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock(fmt.Sprintf("b%d", i), "bash", fmt.Sprintf(`{"command":"cat p%d"}`, i))), nil
		}
	}
	model := agentWindowModel{agentFakeModel: &agentFakeModel{steps: steps}, window: 8000}
	task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model.agentFakeModel, &agentFakeInvoker{}, func(in *CreateTaskInput) {
		in.Budget = json.RawMessage(`{}`)
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: sh})
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if res.Task.State != TaskDone {
		t.Fatalf("state=%s err=%+v", res.Task.State, res.Task.Error)
	}
	if compactCalls == 0 {
		t.Fatal("模型上下文长度 8000 时应摘要压缩")
	}
}

// 模型返回上下文超长时：先摘要压缩较早的消息再继续，任务不失败（ADR-465）。
func TestAgentContextOverflowRecovers(t *testing.T) {
	e := newTestEnv(t)
	big := strings.Repeat("0123456789", 600)
	sh := &agentFakeShell{res: &AgentShellResult{ExitCode: 0, Stdout: big}}
	tools, overflowed, compactCalls := 0, false, 0
	steps := make([]func(context.Context, AgentModelRequest) (*AgentModelResponse, error), 12)
	for i := range steps {
		steps[i] = func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
			switch {
			case agentIsCompactRequest(req):
				compactCalls++
				return agentTextResponse("前面查过 4 个文件。"), nil
			case tools < 4:
				tools++
				return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock(fmt.Sprintf("b%d", i), "bash", fmt.Sprintf(`{"command":"cat p%d"}`, i))), nil
			case !overflowed:
				overflowed = true
				ce := contract.Errorf(contract.CodeUnavailable, "对话内容超过了模型能处理的长度")
				ce.Details = map[string]any{contract.DetailContextOverflow: true}
				return nil, ce
			default:
				return agentTextResponse("完成"), nil
			}
		}
	}
	model := &agentFakeModel{steps: steps}
	task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{}, func(in *CreateTaskInput) {
		in.Budget = json.RawMessage(`{}`)
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: sh})
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if res.Task.State != TaskDone {
		t.Fatalf("超长后应压缩并完成：state=%s err=%+v", res.Task.State, res.Task.Error)
	}
	if !overflowed || compactCalls != 1 {
		t.Fatalf("overflowed=%v compactCalls=%d", overflowed, compactCalls)
	}
	found := false
	for _, ev := range agentEventsOfType(mustEvents(t, e, task.ID), "context_compacted") {
		var p struct {
			Trigger string `json:"trigger"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		if p.Trigger == "overflow" {
			found = true
		}
	}
	if !found {
		t.Fatal("应写 trigger=overflow 的 context_compacted 事件")
	}
}

// 已无法再压缩（只有当前一条消息）仍超长时：任务失败，并提示调整上下文长度，而不是反复重试。
func TestAgentContextOverflowGivesUp(t *testing.T) {
	e := newTestEnv(t)
	steps := make([]func(context.Context, AgentModelRequest) (*AgentModelResponse, error), 6)
	for i := range steps {
		steps[i] = func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			ce := contract.Errorf(contract.CodeUnavailable, "对话内容超过了模型能处理的长度")
			ce.Details = map[string]any{contract.DetailContextOverflow: true}
			return nil, ce
		}
	}
	model := &agentFakeModel{steps: steps}
	task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat})
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if res.Task.State != TaskFailed || res.Task.Error == nil || !strings.Contains(res.Task.Error.Message, "上下文长度") {
		t.Fatalf("应失败并提示上下文长度：state=%s err=%+v", res.Task.State, res.Task.Error)
	}
	if model.callCount() != 1 {
		t.Fatalf("无法压缩时不应反复调用模型：%d 次", model.callCount())
	}
}
