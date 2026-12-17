package platform

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// 步骤时间线与计划清单（ADR-327～329）集成测试：update_plan 下发与事件、bash 命令与输出摘要、查找关键词。

func taskEventPayloads(t *testing.T, e *testEnv, taskID uuid.UUID, typ string) []map[string]any {
	t.Helper()
	evs, err := e.svc.ListTaskEvents(context.Background(), taskID, 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	out := []map[string]any{}
	for _, ev := range evs {
		if ev.Type != typ {
			continue
		}
		var m map[string]any
		if json.Unmarshal(ev.Payload, &m) == nil {
			out = append(out, m)
		}
	}
	return out
}

func TestAgentRuntimePlanAndStepDetails(t *testing.T) {
	e := newTestEnv(t)
	sh := &agentFakeShell{res: &AgentShellResult{ExitCode: 0, Stdout: "Mem: 100\n", DurationMS: 30}}
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
				agentToolUseBlock("call-plan", AgentToolUpdatePlan, `{"items":[{"title":"查看内存","status":"in_progress"},{"title":"整理结论","status":"pending"}]}`),
				agentToolUseBlock("call-bash", AgentToolBash, `{"command":"free -m"}`),
				agentToolUseBlock("call-search", AgentToolSearchCaps, `{"query":"客户 查询"}`),
			), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("内存充足"), nil
		},
	}}
	task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: sh, BashTimeout: 30 * time.Second})
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil || res.Task.State != TaskDone {
		t.Fatalf("RunTask: %v %+v", err, res)
	}
	req := model.request(t, 0)
	if _, ok := agentFindTool(req.Tools, AgentToolUpdatePlan); !ok {
		t.Fatal("模型工具集应包含 update_plan")
	}
	if !strings.Contains(req.System, "update_plan") {
		t.Fatal("系统提示应说明何时列计划")
	}
	started := map[string]map[string]any{}
	for _, p := range taskEventPayloads(t, e, task.ID, TaskEventToolStarted) {
		started[p["callId"].(string)] = p
	}
	results := map[string]map[string]any{}
	for _, p := range taskEventPayloads(t, e, task.ID, TaskEventToolResult) {
		results[p["callId"].(string)] = p
	}
	if started["call-bash"]["command"] != "free -m" {
		t.Fatalf("bash 的 tool_started 应带命令: %+v", started["call-bash"])
	}
	if started["call-search"]["query"] != "客户 查询" {
		t.Fatalf("查找操作应带关键词: %+v", started["call-search"])
	}
	out, _ := results["call-bash"]["output"].(map[string]any)
	if out == nil || out["stdout"] != "Mem: 100\n" || out["exitCode"] != float64(0) {
		t.Fatalf("bash 的 tool_result 应带输出摘要: %+v", results["call-bash"])
	}
	plan, _ := results["call-plan"]["plan"].(map[string]any)
	items, _ := plan["items"].([]any)
	if results["call-plan"]["ok"] != true || len(items) != 2 {
		t.Fatalf("update_plan 的 tool_result 应带计划: %+v", results["call-plan"])
	}
	// 给模型的结果是 {ok, done, total}，不计写操作
	joined, _ := json.Marshal(model.request(t, 1).Messages)
	if !strings.Contains(string(joined), `\"total\":2`) {
		t.Fatalf("模型应看到计划结果: %s", joined)
	}
}
