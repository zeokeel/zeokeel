package platform

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 审计 M3：ask_user 问题正文/选项随 tool_result 事件下发；超长/重复 ID 在回合完成前回灌为参数错误。
func TestAgentRuntimeAskUserQuestionsAndValidation(t *testing.T) {
	t.Run("问题正文与选项随事件下发", func(t *testing.T) {
		e := newTestEnv(t)
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("call-1", "ask_user",
					`{"questions":[{"id":"q1","text":"要处理哪个季度？","options":["Q3","Q4"],"multiple":false},{"id":"q2","text":"是否需要法务复核？","options":["是","否"]}]}`)), nil
			},
		}}
		inv := &agentFakeInvoker{}
		tools := []AgentToolInfo{}
		task, _ := agentRuntimeSetup(t, e, tools, model, inv)
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskWaitingUser || res.Task.WaitingFor == nil || res.Task.WaitingFor.ID != "q1" {
			t.Fatalf("应 waiting_user(q1): state=%s waiting=%+v err=%+v", res.Task.State, res.Task.WaitingFor, res.Task.Error)
		}
		evs, err := e.svc.ListTaskEvents(context.Background(), task.ID, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		var payload map[string]any
		found := false
		for _, ev := range evs {
			if ev.Type == TaskEventToolResult {
				var m map[string]any
				if err := json.Unmarshal(ev.Payload, &m); err != nil {
					continue
				}
				if m["capabilityId"] == "ask_user" {
					found = true
					payload = m
				}
			}
		}
		if !found {
			t.Fatalf("未找到 ask_user 的 tool_result 事件: %+v", evs)
		}
		qs, ok := payload["questions"].([]any)
		if !ok || len(qs) != 2 {
			t.Fatalf("tool_result 应含 questions 数组: %+v", payload)
		}
		q0, _ := qs[0].(map[string]any)
		if q0["id"] != "q1" || q0["text"] != "要处理哪个季度？" {
			t.Fatalf("问题 0 内容错误: %+v", q0)
		}
		opts, _ := q0["options"].([]any)
		if len(opts) != 2 || opts[0] != "Q3" {
			t.Fatalf("问题 0 选项错误: %+v", q0)
		}
	})
	t.Run("超长ID与重复ID在回合完成前校验", func(t *testing.T) {
		e := newTestEnv(t)
		longID := strings.Repeat("q", 300)
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
					agentToolUseBlock("call-1", "ask_user", `{"questions":[{"id":"`+longID+`","text":"问题"}]}`),
					agentToolUseBlock("call-2", "ask_user", `{"questions":[{"id":"q1","text":"A"},{"id":"q1","text":"B"}]}`)), nil
			},
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentTextResponse("参数错误已修正"), nil
			},
		}}
		inv := &agentFakeInvoker{}
		task, _ := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, inv)
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskDone {
			t.Fatalf("参数错误应回灌模型后继续: state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		if model.callCount() != 2 {
			t.Fatalf("模型调用次数 = %d，want 2", model.callCount())
		}
		turns, err := e.svc.ListTurns(context.Background(), task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(turns) != 2 || turns[0].State != TurnDone || len(turns[0].ToolCalls) != 2 {
			t.Fatalf("回合记录异常: %+v", turns)
		}
		for _, tc := range turns[0].ToolCalls {
			if !strings.Contains(string(tc.Result), "不得") && !strings.Contains(string(tc.Result), "重复") {
				t.Fatalf("ask_user 参数错误应回灌: %s", tc.Result)
			}
		}
		_ = contract.CodeValidationFailed
	})
}
