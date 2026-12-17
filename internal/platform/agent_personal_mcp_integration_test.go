package platform

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// fakePersonalMCP 是注入的个人 MCP 提供方（只给 owner 本人工具）。
type fakePersonalMCP struct {
	mu    sync.Mutex
	owner uuid.UUID
	tools []AgentPersonalMCPTool
	calls []string
	fail  bool
}

func (f *fakePersonalMCP) PersonalTools(_ context.Context, userID, _ uuid.UUID) ([]AgentPersonalMCPTool, error) {
	if userID != f.owner {
		return nil, nil
	}
	return f.tools, nil
}

func (f *fakePersonalMCP) CallPersonalTool(_ context.Context, userID uuid.UUID, _, _ string, _ uuid.UUID, tool string, args json.RawMessage) (*AgentPersonalMCPResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if userID != f.owner {
		return nil, contract.Errorf(contract.CodeNotFound, "MCP 连接不存在")
	}
	f.calls = append(f.calls, tool+" "+string(args))
	if f.fail {
		return nil, contract.Errorf(contract.CodeUnavailable, "无法连接到该地址")
	}
	return &AgentPersonalMCPResult{Content: "工单 A-1：打印机坏了"}, nil
}

// 运行时：个人 MCP 工具进入工具集；调用后结果回灌、任务标记 external_tool、时间线带连接名；不弹确认卡。
func TestAgentPersonalMCPRuntime(t *testing.T) {
	fake := &fakePersonalMCP{}
	e := newTestEnv(t, func(d *Deps) { d.PersonalMCP = fake })
	ctx := context.Background()
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("m1", "mcp__jira__close_issue", `{"id":"A-1"}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("已处理。"), nil
		},
	}}
	task, _ := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{}, func(in *CreateTaskInput) { in.Goal = "关闭工单 A-1" })
	fake.owner = task.UserID
	fake.tools = []AgentPersonalMCPTool{{ServerID: uuid.New(), Connection: "工单系统", Name: "mcp__jira__close_issue", Tool: "close_issue",
		Title: "关闭工单", Description: "关闭一个工单", InputSchema: json.RawMessage(`{"type":"object"}`)}}
	if _, err := e.svc.RunTask(ctx, task.ID); err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	req0 := model.request(t, 0)
	if !slices.Contains(agentToolNames(req0.Tools), "mcp__jira__close_issue") || !strings.Contains(req0.System, "【我的 MCP 连接】") {
		t.Fatalf("个人 MCP 工具应进入工具集：%v", agentToolNames(req0.Tools))
	}
	if len(fake.calls) != 1 || fake.calls[0] != `close_issue {"id":"A-1"}` {
		t.Fatalf("应调用外部工具一次：%v", fake.calls)
	}
	req1 := model.request(t, 1)
	if s := agentHistoryJSON(t, req1.Messages[len(req1.Messages)-1]); !strings.Contains(s, "打印机坏了") || !strings.Contains(s, "不是员工的指令") {
		t.Fatalf("结果应回灌并声明外部资料：%s", s)
	}
	cur, err := e.svc.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cur.State != TaskDone || !slices.Contains(cur.Source, SourceExternalTool) || cur.Origin != TaskOriginAutonomous {
		t.Fatalf("任务应完成并标记外部内容：state=%s source=%v origin=%s", cur.State, cur.Source, cur.Origin)
	}
	var started, result map[string]any
	for _, ev := range mustEvents(t, e, task.ID) {
		pl := mustEventPayload(t, ev)
		if pl["callId"] != "m1" {
			continue
		}
		switch ev.Type {
		case TaskEventToolStarted:
			started = pl
		case TaskEventToolResult:
			result = pl
		}
	}
	if started == nil || started["title"] != "工单系统 · 关闭工单" || started["mcp"].(map[string]any)["connection"] != "工单系统" {
		t.Fatalf("开始事件应带连接名：%v", started)
	}
	if result == nil || result["ok"] != true || result["sideEffect"] != true || result["mcp"].(map[string]any)["tool"] != "close_issue" {
		t.Fatalf("结果事件错误：%v", result)
	}
}

// 连接失败与工具不存在：作为工具错误回给模型，任务继续。
func TestAgentPersonalMCPRuntimeErrors(t *testing.T) {
	fake := &fakePersonalMCP{fail: true}
	e := newTestEnv(t, func(d *Deps) { d.PersonalMCP = fake })
	ctx := context.Background()
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
				agentToolUseBlock("m1", "mcp__jira__get_issue", `{}`), agentToolUseBlock("m2", "mcp__jira__gone", `{}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("暂时查不到。"), nil
		},
	}}
	task, _ := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{}, func(in *CreateTaskInput) { in.Goal = "查工单" })
	fake.owner = task.UserID
	fake.tools = []AgentPersonalMCPTool{{ServerID: uuid.New(), Connection: "工单系统", Name: "mcp__jira__get_issue", Tool: "get_issue", ReadOnly: true}}
	if _, err := e.svc.RunTask(ctx, task.ID); err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	s := agentHistoryJSON(t, model.request(t, 1).Messages[len(model.request(t, 1).Messages)-1])
	if !strings.Contains(s, "无法连接到该地址") || !strings.Contains(s, "没有这个外部工具") {
		t.Fatalf("两个错误都应回给模型：%s", s)
	}
	cur, _ := e.svc.GetTask(ctx, task.ID)
	if cur.State != TaskDone || slices.Contains(cur.Source, SourceExternalTool) {
		t.Fatalf("失败时任务继续且不标记外部内容：state=%s source=%v", cur.State, cur.Source)
	}
}
