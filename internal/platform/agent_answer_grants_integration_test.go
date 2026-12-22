package platform

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// ADR-499：界面经 platform.agent.task.answer 回答时，命令许可（approve_bash_*）与网站授权（approve_browser_*）
// 必须与 AnswerAgentUserQuestion 一样记入任务；否则员工点了 "允许" 助理重做时仍再问一遍，动作永远不执行。
func TestAgentTaskAnswerCapabilityRecordsCommandApproval(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		bashStep("b1", "curl -s https://example.com -o page.html"),
		bashStep("b2", "python3 parse.py page.html"),
		bashStep("b3", "python3 parse.py page.html"),
		textStep("完成"),
	}}
	inv := &agentFakeInvoker{}
	sh := egressShell()
	task, cat := agentRuntimeSetup(t, e, nil, model, inv, func(in *CreateTaskInput) {
		in.Budget = json.RawMessage(`{"maxModelCalls":10,"maxTokens":5000,"maxWrites":10}`)
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat, Shell: sh})
	ctx := context.Background()
	res, err := e.svc.RunTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if res.Task.State != TaskWaitingUser || !strings.HasPrefix(res.Task.WaitingFor.ID, agentBashApprovePrefix) {
		t.Fatalf("应等待命令审批：state=%s waiting=%+v", res.Task.State, res.Task.WaitingFor)
	}
	e.mustInvoke(t, principal(task.UserID), "platform.agent.task.answer", map[string]any{
		"taskId": task.ID.String(), "answers": map[string]any{res.Task.WaitingFor.ID: agentBashApproveYes},
	})
	cur, _ := e.svc.GetTask(ctx, task.ID)
	if !strings.Contains(string(cur.Used), strings.TrimPrefix(res.Task.WaitingFor.ID, agentBashApprovePrefix)) {
		t.Fatalf("经能力回答 \"允许执行\" 后应记入命令许可：%s", cur.Used)
	}
	res, err = e.svc.RunTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("RunTask(2): %v", err)
	}
	if res.Task.State != TaskDone || sh.count() != 2 {
		t.Fatalf("允许后重做的命令应直接执行：state=%s 执行 %d 条 waiting=%+v", res.Task.State, sh.count(), res.Task.WaitingFor)
	}
}

func TestAgentTaskAnswerCapabilityRecordsBrowserGrant(t *testing.T) {
	fixed := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	e, fake := newBrowserDeviceEnv(t, func(d *Deps) { d.Now = func() time.Time { return fixed } })
	ctx := context.Background()
	user := e.seedUser(t, uniq("agent_bgrant_ans"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.Goal = "在 CRM 里查客户" })
	fake.conns = []BrowserConnection{{SessionID: "s1", UserID: user, DeviceID: uuid.New(), DeviceName: "Chrome", Browser: "chrome", ConnectedAt: fixed}}
	run := func(id string) agentBrowserOutcome {
		cur, err := e.svc.GetTask(ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		return e.svc.runAgentBrowserTool(ctx, cur, agentToolCall{ID: id, Name: AgentToolBrowserRun,
			Input: json.RawMessage(`{"tabId":3,"script":"return document.title","purpose":"读取客户列表"}`)})
	}
	r := run("c1")
	if r.Wait == nil {
		t.Fatalf("未授权的站点应先问员工: %+v", r)
	}
	lease := fixed.Add(5 * time.Minute)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
		t.Fatal(err)
	}
	e.exec(t, `INSERT INTO platform.agent_turn_record (id, task_id, seq, state, request, response, tool_calls, usage, started_at, ended_at)
VALUES ($1, $2, 1, 'done', '{"messages":[]}'::jsonb, '{"content":[]}'::jsonb, '[]'::jsonb, '{}'::jsonb, $3, $3)`, uuid.New(), task.ID, fixed)
	if _, err := e.svc.SaveCheckpoint(ctx, SaveCheckpointInput{TaskID: task.ID, TurnSeq: 1,
		Messages: encodeAgentMessages([]AgentMessage{{Role: AgentRoleUser, Content: []AgentContentBlock{{Type: AgentBlockText, Text: "查客户"}}}})}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AppendTaskEvent(ctx, task.ID, TaskEventToolResult, map[string]any{"questions": r.Wait.Questions}); err != nil {
		t.Fatal(err)
	}
	w := WaitingFor{Type: WaitingUser, ID: r.Wait.QuestionID}
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskWaitingUser, Trigger: TriggerAskUser, Waiting: &w}); err != nil {
		t.Fatal(err)
	}
	e.mustInvoke(t, principal(user), "platform.agent.task.answer", map[string]any{
		"taskId": task.ID.String(), "answers": map[string]any{r.Wait.QuestionID: agentBrowserGrantYes},
	})
	cur, _ := e.svc.GetTask(ctx, task.ID)
	if !taskBrowserGranted(cur, "https://crm.example.com") {
		t.Fatalf("经能力回答 \"允许在这个网站操作\" 后应记入站点授权：%s", cur.Used)
	}
	if r = run("c2"); r.Wait != nil || len(fake.evalReqs) != 1 {
		t.Fatalf("授权后重做应直接执行: %+v", r)
	}
}
