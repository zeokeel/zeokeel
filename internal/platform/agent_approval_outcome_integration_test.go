package platform

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 审计 H4-2：审批被拒绝/撤回后，拒绝结果回灌等待中的 Agent 任务（而非等 24h blocked）；模型看到 approval_rejected 后可继续收尾。
func TestAgentApprovalRejectedOutcomeResumesTask(t *testing.T) {
	for _, status := range []string{"rejected", "withdrawn", "failed"} {
		t.Run(status, func(t *testing.T) {
			e := newTestEnv(t)
			ctx := context.Background()
			user := e.seedUser(t, uniq("appr_out_u"))
			conv := e.seedAgentConversation(t, user)
			task := e.createAgentTask(t, user, conv)
			if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
				t.Fatal(err)
			}
			if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"发布合同 c1"}]}]}`)}); err != nil {
				t.Fatal(err)
			}
			recordWaitingToolUse(t, e, task.ID, "call-1", "crm.contract.publish", `{"id":"c1"}`)
			if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{{ID: "call-1", CapabilityID: "crm.contract.publish", SideEffect: true}}); err != nil {
				t.Fatal(err)
			}
			apprID := uuid.Must(uuid.NewV7())
			if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
				TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
				Waiting: &WaitingFor{Type: WaitingApproval, ID: apprID.String()},
			}); err != nil {
				t.Fatal(err)
			}
			// 非结束状态 / 不存在的审批：no-op。
			if err := e.svc.ResumeAgentApprovalOutcome(ctx, apprID, "approved"); err != nil {
				t.Fatalf("approved 不应由此路径处理: %v", err)
			}
			if err := e.svc.ResumeAgentApprovalOutcome(ctx, uuid.Must(uuid.NewV7()), "rejected"); err != nil {
				t.Fatalf("找不到任务应 no-op: %v", err)
			}
			if err := e.svc.ResumeAgentApprovalOutcome(ctx, apprID, status); err != nil {
				t.Fatalf("ResumeAgentApprovalOutcome: %v", err)
			}
			cur, _ := e.svc.GetTask(ctx, task.ID)
			if cur.State != TaskRunning || cur.WaitingFor != nil {
				t.Fatalf("审批%s后应回 running: state=%s waiting=%+v err=%+v", status, cur.State, cur.WaitingFor, cur.Error)
			}
			turns, _ := e.svc.ListTurns(ctx, task.ID)
			if len(turns) != 1 || turns[0].State != TurnDone || len(turns[0].ToolCalls) != 1 || !strings.Contains(string(turns[0].ToolCalls[0].Result), "approval_"+status) {
				t.Fatalf("应回写拒绝结果: %+v", turns)
			}
			model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
				func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
					return agentTextResponse("已告知用户审批未通过"), nil
				},
			}}
			e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{infos: []AgentToolInfo{}}})
			out, err := e.svc.RunTask(ctx, task.ID)
			if err != nil {
				t.Fatalf("RunTask: %v", err)
			}
			if out.Task.State != TaskDone {
				t.Fatalf("模型收尾后应 done: %s err=%+v", out.Task.State, out.Task.Error)
			}
			req := model.request(t, 0)
			joinedBytes, _ := json.Marshal(req.Messages)
			if !strings.Contains(string(joinedBytes), "approval_"+status) {
				t.Fatalf("模型应看到拒绝结果: %s", joinedBytes)
			}
		})
	}
}

// 审计 H4-2 回灌失败补偿：确认已 executed/failed 但任务仍 waiting_approval（回灌失败/崩溃收敛）时，维护扫描重新回灌。
func TestResumeStaleAgentConfirmations(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      string
		result      string
		agentResult string
		want        string
		isErr       bool
	}{
		// agent_result 保存完整结果（deleted 保留）；result 仍只是 identProjection。
		{"executed", "executed", `{"id":"r1"}`, `{"id":"r1","deleted":true}`, `"deleted": true`, false},
		// agent_result 保存真实错误信息（不丢成通用错误）。
		{"failed", "failed", `{}`, `{"error":{"code":"internal","message":"boom"}}`, `"boom"`, true},
		// 无 agent_result 的旧数据/拒绝：回退通用错误。
		{"rejected", "rejected", `null`, ``, "confirmation_denied", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTestEnv(t)
			ctx := context.Background()
			user := e.seedUser(t, uniq("stale_conf_u"))
			conv := e.seedAgentConversation(t, user)
			task := e.createAgentTask(t, user, conv)
			if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
				t.Fatal(err)
			}
			if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"删除商机 r1"}]}]}`)}); err != nil {
				t.Fatal(err)
			}
			recordWaitingToolUse(t, e, task.ID, "call-1", "crm.opportunity.delete", `{"id":"r1"}`)
			if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{{ID: "call-1", CapabilityID: "crm.opportunity.delete", SideEffect: true}}); err != nil {
				t.Fatal(err)
			}
			c := newConfirmation(user, "agent:"+task.ID.String(), "crm.opportunity.delete", `{"id":"r1","idempotency_key":"k-stale"}`)
			c.Channel, c.AllowedCaps, c.AgentOrigin = contract.ChannelAgent, []string{"crm.opportunity.delete"}, contract.AgentOriginUserDirective
			if err := e.svc.CreateConfirmation(ctx, c); err != nil {
				t.Fatal(err)
			}
			if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
				TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
				Waiting: &WaitingFor{Type: WaitingApproval, ID: c.ID.String()},
			}); err != nil {
				t.Fatal(err)
			}
			// 模拟“确认已终态但回灌失败”：直接改 pending_confirmation 状态与结果，任务仍 waiting_approval。
			var agentArg any
			if tc.agentResult != "" {
				agentArg = tc.agentResult
			}
			e.exec(t, `UPDATE platform.pending_confirmation SET status = $2, decided_at = now(), result = $3::jsonb, agent_result = $4::jsonb WHERE id = $1`, c.ID, tc.status, tc.result, agentArg)
			if n := e.svc.ResumeStaleAgentConfirmations(ctx, 10); n < 1 {
				t.Fatalf("应补偿回灌至少 1 条，实际 %d", n)
			}
			cur, _ := e.svc.GetTask(ctx, task.ID)
			if cur.State != TaskRunning || cur.WaitingFor != nil {
				t.Fatalf("补偿后应 running: state=%s waiting=%+v err=%+v", cur.State, cur.WaitingFor, cur.Error)
			}
			turns, _ := e.svc.ListTurns(ctx, task.ID)
			if len(turns) != 1 || turns[0].State != TurnDone || len(turns[0].ToolCalls) != 1 {
				t.Fatalf("回合应完成并回写结果: %+v", turns)
			}
			res := string(turns[0].ToolCalls[0].Result)
			if !strings.Contains(res, tc.want) {
				t.Fatalf("回灌结果 = %s，want 含 %q", res, tc.want)
			}
			// 幂等：再次扫描不再重复回灌。
			if n := e.svc.ResumeStaleAgentConfirmations(ctx, 10); n != 0 {
				t.Fatalf("二次扫描应无待补偿: %d", n)
			}
		})
	}
}

// 审计第五轮补偿竞态：执行占位仍新鲜（confirmationDecide 正在执行/回灌中）时，维护补偿必须跳过，
// 避免抢在完整结果回灌前用 agent_result/ident 覆盖；占位释放后再补偿。
func TestResumeStaleAgentConfirmationsSkipsFreshExecuting(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := e.seedUser(t, uniq("stale_exec_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"删除商机 r1"}]}]}`)}); err != nil {
		t.Fatal(err)
	}
	recordWaitingToolUse(t, e, task.ID, "call-1", "crm.opportunity.delete", `{"id":"r1"}`)
	if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{{ID: "call-1", CapabilityID: "crm.opportunity.delete", SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	c := newConfirmation(user, "agent:"+task.ID.String(), "crm.opportunity.delete", `{"id":"r1","idempotency_key":"k-stale-exec"}`)
	c.Channel, c.AllowedCaps, c.AgentOrigin = contract.ChannelAgent, []string{"crm.opportunity.delete"}, contract.AgentOriginUserDirective
	if err := e.svc.CreateConfirmation(ctx, c); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
		TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
		Waiting: &WaitingFor{Type: WaitingApproval, ID: c.ID.String()},
	}); err != nil {
		t.Fatal(err)
	}
	e.exec(t, `UPDATE platform.pending_confirmation SET status = 'executed', decided_at = now(), result = '{"id":"r1"}'::jsonb, agent_result = '{"id":"r1","deleted":true}'::jsonb WHERE id = $1`, c.ID)
	// 模拟仍持有新鲜执行占位（confirmationDecide 执行/回灌中）。
	fresh := newAgentExecutionToken("confirmation", c.ID.String(), time.Now())
	e.exec(t, `UPDATE platform.agent_task SET used = jsonb_set(COALESCE(used,'{}'::jsonb), '{executing}', to_jsonb($2::text)) WHERE id = $1`, task.ID, fresh)
	if n := e.svc.ResumeStaleAgentConfirmations(ctx, 10); n != 0 {
		t.Fatalf("新鲜执行占位期间不得补偿: %d", n)
	}
	cur, _ := e.svc.GetTask(ctx, task.ID)
	if cur.State != TaskWaitingApproval {
		t.Fatalf("跳过补偿时任务应保持 waiting_approval: %s", cur.State)
	}
	// 释放占位后下一轮补偿：应使用 agent_result 完整结果。
	e.exec(t, `UPDATE platform.agent_task SET used = COALESCE(used,'{}'::jsonb) - 'executing' WHERE id = $1`, task.ID)
	if n := e.svc.ResumeStaleAgentConfirmations(ctx, 10); n != 1 {
		t.Fatalf("占位释放后应补偿 1 条: %d", n)
	}
	turns, _ := e.svc.ListTurns(ctx, task.ID)
	if len(turns) != 1 || !strings.Contains(string(turns[0].ToolCalls[0].Result), `"deleted": true`) {
		t.Fatalf("补偿应恢复完整结果（deleted）: %+v", turns)
	}
}

// 审计第五轮回调补偿：审批结束回调失败/进程中断时，任务带 approvalOutcome 标记（含 approvalId）；
// 维护扫描仅对匹配当前等待 ID 的标记重试回灌（旧/不匹配标记清理，不错误唤醒新等待），成功后清除标记。
func TestResumeStaleAgentApprovals(t *testing.T) {
	for _, status := range []string{"rejected", "withdrawn", "failed"} {
		t.Run(status, func(t *testing.T) {
			e := newTestEnv(t)
			ctx := context.Background()
			user := e.seedUser(t, uniq("appr_stale_u"))
			conv := e.seedAgentConversation(t, user)
			task := e.createAgentTask(t, user, conv)
			if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
				t.Fatal(err)
			}
			if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"发布合同 c1"}]}]}`)}); err != nil {
				t.Fatal(err)
			}
			recordWaitingToolUse(t, e, task.ID, "call-1", "crm.contract.publish", `{"id":"c1"}`)
			if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{{ID: "call-1", CapabilityID: "crm.contract.publish", SideEffect: true}}); err != nil {
				t.Fatal(err)
			}
			apprID := uuid.Must(uuid.NewV7())
			if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{
				TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval,
				Waiting: &WaitingFor{Type: WaitingApproval, ID: apprID.String()},
			}); err != nil {
				t.Fatal(err)
			}
			// 旧/不匹配标记（approvalId 指向别的审批）：扫描应清理并跳过，不能错误唤醒当前等待。
			staleMarker := `{"status":"rejected","approvalId":"` + uuid.Must(uuid.NewV7()).String() + `"}`
			e.exec(t, `UPDATE platform.agent_task SET used = jsonb_set(COALESCE(used,'{}'::jsonb), '{approvalOutcome}', $2::jsonb) WHERE id = $1`, task.ID, staleMarker)
			if n := e.svc.ResumeStaleAgentApprovals(ctx, 10); n != 0 {
				t.Fatalf("不匹配的旧标记不得唤醒任务: %d", n)
			}
			cur, _ := e.svc.GetTask(ctx, task.ID)
			if cur.State != TaskWaitingApproval {
				t.Fatalf("旧标记不应改变状态: %s", cur.State)
			}
			// 匹配当前等待的标记：补偿回灌 approval_<status>，成功后清标记。
			marker := `{"status":"` + status + `","approvalId":"` + apprID.String() + `"}`
			e.exec(t, `UPDATE platform.agent_task SET used = jsonb_set(COALESCE(used,'{}'::jsonb), '{approvalOutcome}', $2::jsonb) WHERE id = $1`, task.ID, marker)
			if n := e.svc.ResumeStaleAgentApprovals(ctx, 10); n != 1 {
				t.Fatalf("应补偿回灌 1 条，实际 %d", n)
			}
			cur, _ = e.svc.GetTask(ctx, task.ID)
			if cur.State != TaskRunning || cur.WaitingFor != nil {
				t.Fatalf("补偿后应 running: state=%s waiting=%+v err=%+v", cur.State, cur.WaitingFor, cur.Error)
			}
			used := string(mustTaskUsed(t, e, task.ID))
			if strings.Contains(used, "approvalOutcome") {
				t.Fatalf("成功后应清除待回灌标记: %s", used)
			}
			turns, _ := e.svc.ListTurns(ctx, task.ID)
			if len(turns) != 1 || !strings.Contains(string(turns[0].ToolCalls[0].Result), "approval_"+status) {
				t.Fatalf("应回灌 approval_%s: %+v", status, turns)
			}
			if n := e.svc.ResumeStaleAgentApprovals(ctx, 10); n != 0 {
				t.Fatalf("二次扫描应无待补偿: %d", n)
			}
		})
	}
}
