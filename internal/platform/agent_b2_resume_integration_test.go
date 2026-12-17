package platform

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 审计 B2 继续入口：检查点之后未完成但副作用结果已记录的回合，用户确认（acknowledgeEffects=true）后写入检查点继续；
// 默认 resume 仍 conflict；仍有未决副作用时即使确认也 conflict。
func TestAgentBlockedRecordedEffectAcknowledgeResume(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := e.seedUser(t, uniq("b2ack_u"))
	conv := e.seedAgentConversation(t, user)
	mk := func() *Task {
		task := e.createAgentTask(t, user, conv)
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"更新客户 c1"}]}]}`)}); err != nil {
			t.Fatal(err)
		}
		recordWaitingToolUse(t, e, task.ID, "call-1", "crm.customer.update", `{"id":"c1"}`)
		if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{{ID: "call-1", CapabilityID: "crm.customer.update", SideEffect: true, Result: json.RawMessage(`{"ok":true,"id":"c1"}`)}}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.FailTurn(ctx, FailTurnInput{TaskID: task.ID, Seq: 1}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
			TaskID: task.ID, To: TaskBlocked, Trigger: TriggerIncompleteEffect,
			Err: &TaskError{Reason: ReasonIncompleteEffect},
		}); err != nil {
			t.Fatal(err)
		}
		return task
	}
	t.Run("默认 resume 仍 conflict；确认后写入检查点并继续", func(t *testing.T) {
		task := mk()
		if _, err := e.svc.ResumeTask(ctx, task.ID, &user); err == nil {
			t.Fatal("默认 resume 应 conflict")
		} else if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeConflict {
			t.Fatalf("应 conflict: %v", err)
		}
		res, err := e.svc.ResumeTaskWithOptions(ctx, task.ID, &user, true)
		if err != nil {
			t.Fatalf("确认继续: %v", err)
		}
		if res.Task.State != TaskRunning || res.Plan.ResumeFromTurn != 2 {
			t.Fatalf("应 running 从第 2 回合继续: state=%s plan=%+v", res.Task.State, res.Plan)
		}
		cp, err := e.svc.LatestCheckpoint(ctx, task.ID)
		if err != nil || cp == nil || cp.TurnSeq != 1 {
			t.Fatalf("应写检查点: %+v %v", cp, err)
		}
		turns, _ := e.svc.ListTurns(ctx, task.ID)
		if len(turns) != 1 || turns[0].State != TurnDone {
			t.Fatalf("待确认回合应置 done: %+v", turns)
		}
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentTextResponse("已确认并继续"), nil
			},
		}}
		e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{infos: []AgentToolInfo{}}})
		out, err := e.svc.RunTask(ctx, task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if out.Task.State != TaskDone {
			t.Fatalf("继续后应 done: %s err=%+v", out.Task.State, out.Task.Error)
		}
		req := model.request(t, 0)
		joinedBytes, _ := json.Marshal(req.Messages)
		joined := string(joinedBytes)
		if !strings.Contains(joined, `"tool_use"`) || !strings.Contains(joined, `"tool_result"`) || !strings.Contains(joined, `\"ok\": true`) {
			t.Fatalf("模型应看到已确认的 tool_use/tool_result: %s", joined)
		}
		if strings.Index(joined, `"tool_use"`) > strings.Index(joined, `"tool_result"`) {
			t.Fatalf("tool_use 应在 tool_result 之前: %s", joined)
		}
	})
	t.Run("缺少配对 tool_use 的响应不能确认继续", func(t *testing.T) {
		task := mk()
		e.exec(t, `UPDATE platform.agent_turn_record SET response = '{"content":[{"type":"text","text":"仅文本"}],"stopReason":"tool_use"}'::jsonb WHERE task_id = $1 AND seq = 1`, task.ID)
		if _, err := e.svc.ResumeTaskWithOptions(ctx, task.ID, &user, true); err == nil {
			t.Fatal("缺少 assistant tool_use 配对时 ack 应 conflict")
		} else if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeConflict || !strings.Contains(ce.Message, "tool_use") {
			t.Fatalf("应 conflict 且提示配对: %v", err)
		}
	})
	t.Run("多余 assistant tool_use 不能确认继续", func(t *testing.T) {
		task := mk()
		e.exec(t, `UPDATE platform.agent_turn_record SET response = '{"content":[{"type":"tool_use","id":"call-1","name":"crm.customer.update","input":{}},{"type":"tool_use","id":"call-extra","name":"crm.customer.update","input":{}}],"stopReason":"tool_use"}'::jsonb WHERE task_id = $1 AND seq = 1`, task.ID)
		if _, err := e.svc.ResumeTaskWithOptions(ctx, task.ID, &user, true); err == nil {
			t.Fatal("存在未记录调用的 tool_use 时 ack 应 conflict")
		} else if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeConflict || !strings.Contains(ce.Message, "call-extra") {
			t.Fatalf("应 conflict 且提示多余 tool_use: %v", err)
		}
	})
	t.Run("未决副作用不能确认继续", func(t *testing.T) {
		e2 := newTestEnv(t)
		u2 := e2.seedUser(t, uniq("b2unres_u"))
		c2 := e2.seedAgentConversation(t, u2)
		task := e2.createAgentTask(t, u2, c2)
		if _, err := e2.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
			t.Fatal(err)
		}
		if _, err := e2.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"更新客户 c1"}]}]}`)}); err != nil {
			t.Fatal(err)
		}
		recordWaitingToolUse(t, e2, task.ID, "call-1", "crm.customer.update", `{"id":"c1"}`)
		if _, err := e2.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{{ID: "call-1", CapabilityID: "crm.customer.update", SideEffect: true}}); err != nil {
			t.Fatal(err)
		}
		if _, err := e2.svc.FailTurn(ctx, FailTurnInput{TaskID: task.ID, Seq: 1}); err != nil {
			t.Fatal(err)
		}
		if _, err := e2.svc.TransitionTask(ctx, TransitionTaskInput{
			TaskID: task.ID, To: TaskBlocked, Trigger: TriggerIncompleteEffect,
			Err: &TaskError{Reason: ReasonIncompleteEffect},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e2.svc.ResumeTaskWithOptions(ctx, task.ID, &u2, true); err == nil {
			t.Fatal("未决副作用即使 acknowledge 也应 conflict")
		} else if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeConflict {
			t.Fatalf("应 conflict: %v", err)
		}
	})
}
