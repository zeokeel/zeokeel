package platform

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/contract/contracttest"
)

// 20.3.4 追问卡：ask_user → waiting_user；提交回答写入检查点并恢复 running，模型下一回合看到【用户回答】。
func TestAgentAskUserAnswerResumesTask(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("call-1", "ask_user",
				`{"questions":[{"id":"q1","text":"要处理哪个季度？","options":["Q3","Q4"]}]}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("已按 Q4 处理"), nil
		},
	}}
	inv := &agentFakeInvoker{}
	task, _ := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, inv)
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("RunTask(1): %v", err)
	}
	if res.Task.State != TaskWaitingUser || res.Task.WaitingFor == nil || res.Task.WaitingFor.ID != "q1" {
		t.Fatalf("应 waiting_user(q1): state=%s waiting=%+v err=%+v", res.Task.State, res.Task.WaitingFor, res.Task.Error)
	}
	// AI/自动化通道不能代答（审计 ask_user 高风险：授权/通道隔离）。
	for _, ch := range []contract.Channel{contract.ChannelAgent, contract.ChannelAssistant, contract.ChannelWorkflow} {
		cp := principal(task.UserID)
		cp.Channel = ch
		if _, err := e.invoke(t, cp, "platform.agent.task.answer", map[string]any{
			"taskId": task.ID.String(), "answers": map[string]any{"q1": "Q4"},
		}); err == nil {
			t.Fatalf("%s 通道回答应 forbidden", ch)
		} else if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeForbidden {
			t.Fatalf("%s 应 forbidden: %v", ch, err)
		}
	}
	// 提交回答（能力层：owner + 幂等/审计）；用同一幂等键重放验证只迁移一次。
	rawCall := json.RawMessage(`{"taskId":"` + task.ID.String() + `","answers":{"q1":"Q4"},"idempotency_key":"k-answer-replay"}`)
	call1 := contracttest.NormalizedCall(principal(task.UserID), "platform.agent.task.answer", rawCall)
	call2 := contracttest.NormalizedCall(principal(task.UserID), "platform.agent.task.answer", rawCall)
	first, err := e.svc.agentTaskAnswer(context.Background(), call1)
	if err != nil {
		t.Fatalf("首次带幂等键回答: %v", err)
	}
	out := mustJSON(t, first.Value)
	replay, err := e.svc.agentTaskAnswer(context.Background(), call2)
	if err != nil {
		t.Fatalf("幂等重放: %v", err)
	}
	if !replay.Replayed {
		t.Fatal("同 key 同参数应返回幂等重放结果")
	}
	// 审计只记摘要：不得包含回答正文 Q4；应记录 answerKeys/answerBytes。
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.agent.task.answer' AND args::text LIKE '%Q4%'`); n != 0 {
		t.Fatalf("审计不得包含回答正文: %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.agent.task.answer' AND args ? 'answerKeys' AND args ? 'answerBytes' AND args->>'taskId' = $1`, task.ID.String()); n != 1 {
		t.Fatalf("审计应记录回答摘要: %d", n)
	}
	if out["state"] != "running" {
		t.Fatalf("回答后应 running: %v", out)
	}
	cur, _ := e.svc.GetTask(context.Background(), task.ID)
	if cur.State != TaskRunning || cur.WaitingFor != nil {
		t.Fatalf("任务应 running 且清空 waiting: state=%s waiting=%+v", cur.State, cur.WaitingFor)
	}
	res2, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("RunTask(2): %v", err)
	}
	if res2.Task.State != TaskDone {
		t.Fatalf("继续后应 done: state=%s err=%+v", res2.Task.State, res2.Task.Error)
	}
	req := model.request(t, 1)
	joinedBytes, _ := json.Marshal(req.Messages)
	joined := string(joinedBytes)
	if !strings.Contains(joined, "用户回答") || !strings.Contains(joined, `q1`) || !strings.Contains(joined, `Q4`) {
		t.Fatalf("模型第二回合应看到用户回答: %s", joined)
	}
	if !strings.Contains(joined, `"tool_use"`) || !strings.Contains(joined, `"tool_result"`) {
		t.Fatalf("ask_user 的工具调用/结果配对应保留: %s", joined)
	}
	// 非 waiting_user 再提交回答 → conflict；幂等重放同 key 返回首次结果（不重复迁移）。
	if _, err := e.invoke(t, principal(task.UserID), "platform.agent.task.answer", map[string]any{
		"taskId": task.ID.String(), "answers": map[string]any{"q1": "Q3"},
	}); err == nil {
		t.Fatal("非 waiting_user 提交回答应 conflict")
	} else if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeConflict {
		t.Fatalf("应 conflict: %v", err)
	}
}

// ask_user 回答的等待 TTL 与状态校验：等待超时后不得提交回答（维护扫描尚未转 blocked 时也 fail-closed）。
func TestAgentAskUserAnswerExpiredWaitingRejected(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("call-1", "ask_user",
				`{"questions":[{"id":"q1","text":"要处理哪个季度？"}]}`)), nil
		},
	}}
	task, _ := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil || res.Task.State != TaskWaitingUser {
		t.Fatalf("应 waiting_user: state=%v err=%v", res.Task.State, err)
	}
	e.exec(t, `UPDATE platform.agent_task SET waiting_for = jsonb_set(waiting_for, '{expiresAt}', '"2020-01-01T00:00:00Z"') WHERE id = $1`, task.ID)
	if _, err := e.invoke(t, principal(task.UserID), "platform.agent.task.answer", map[string]any{
		"taskId": task.ID.String(), "answers": map[string]any{"q1": "Q4"},
	}); err == nil {
		t.Fatal("等待超时后回答应 conflict")
	} else if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeConflict {
		t.Fatalf("应 conflict: %v", err)
	}
	cur, _ := e.svc.GetTask(context.Background(), task.ID)
	if cur.State != TaskWaitingUser {
		t.Fatalf("超时回答不应改变状态: %s", cur.State)
	}
}
