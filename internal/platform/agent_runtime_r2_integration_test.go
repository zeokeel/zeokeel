package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 第二轮修复（review-agent-billing 第 1、7、10 项）：工具名映射、目录工具、取消后停止分发。

func TestAgentRuntimeModelToolNamesMapped(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
			for _, d := range req.Tools {
				if !agentModelToolNamePattern.MatchString(d.Name) {
					return nil, fmt.Errorf("工具名 %q 不满足提供方约束", d.Name)
				}
			}
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("c1", "crm_customer_query", `{"q":"华东"}`)), nil
		},
	}}
	inv := &agentFakeInvoker{}
	tools := []AgentToolInfo{agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery)}
	task, _ := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) { in.AllowedCaps = []string{contract.AgentAllCaps} })
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if res.Task.State != TaskDone {
		t.Fatalf("state = %s（%+v）", res.Task.State, res.Task.Error)
	}
	if inv.callCount() != 1 || inv.call(t, 0).CapabilityID != "crm.customer.query" {
		t.Fatalf("模型工具名应还原为能力 ID：%d 次", inv.callCount())
	}
	turns, _ := e.svc.ListTurns(context.Background(), task.ID)
	if len(turns) == 0 || len(turns[0].ToolCalls) != 1 || turns[0].ToolCalls[0].CapabilityID != "crm.customer.query" {
		t.Fatalf("回合记录应保存能力 ID：%+v", turns)
	}
}

func TestAgentRuntimeCatalogTools(t *testing.T) {
	e := newTestEnv(t)
	var tools []AgentToolInfo
	for i := 0; i < agentDirectToolLimit+10; i++ {
		tools = append(tools, agentToolInfo(fmt.Sprintf("app%d.obj.query", i), fmt.Sprintf("查询对象%d", i), contract.KindQuery))
	}
	tools = append(tools, agentToolInfo("hr.leave.create", "提交请假", contract.KindMutation))
	var searchResult string
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
			if len(req.Tools) > agentDirectToolLimit {
				return nil, fmt.Errorf("目录模式不应下发 %d 个工具", len(req.Tools))
			}
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("s1", AgentToolSearchCaps, `{"query":"请假"}`)), nil
		},
		func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
			last := req.Messages[len(req.Messages)-1]
			searchResult = last.Content[0].Content
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
				agentToolUseBlock("d1", AgentToolDescribeCap, `{"tool":"hr_leave_create"}`),
				agentToolUseBlock("i1", AgentToolInvokeCap, `{"tool":"hr_leave_create","input":{"days":2}}`)), nil
		},
	}}
	inv := &agentFakeInvoker{}
	task, _ := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) { in.AllowedCaps = []string{contract.AgentAllCaps} })
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if res.Task.State != TaskDone {
		t.Fatalf("state = %s（%+v）", res.Task.State, res.Task.Error)
	}
	var sr struct {
		Results []map[string]any `json:"results"`
	}
	if err := json.Unmarshal([]byte(searchResult), &sr); err != nil || len(sr.Results) != 1 || sr.Results[0]["tool"] != "hr_leave_create" {
		t.Fatalf("搜索结果 = %s（%v）", searchResult, err)
	}
	if inv.callCount() != 1 {
		t.Fatalf("invoke_capability 应调用一次能力：%d", inv.callCount())
	}
	c := inv.call(t, 0)
	if c.CapabilityID != "hr.leave.create" || string(c.Args) != `{"days":2}` {
		t.Fatalf("调用 = %s %s", c.CapabilityID, c.Args)
	}
	turns, _ := e.svc.ListTurns(context.Background(), task.ID)
	var rec *TurnToolCall
	for i := range turns {
		for j := range turns[i].ToolCalls {
			if turns[i].ToolCalls[j].ID == "i1" {
				rec = &turns[i].ToolCalls[j]
			}
		}
	}
	if rec == nil || rec.CapabilityID != "hr.leave.create" || !rec.SideEffect {
		t.Fatalf("invoke_capability 应按目标能力记录（含副作用）：%+v", rec)
	}
}

// 任务在工具执行中被取消：后续工具调用不得继续分发（ended 变量遮蔽缺陷）。
func TestAgentRuntimeStopsDispatchAfterCancel(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
				agentToolUseBlock("c1", "crm_customer_query", `{}`),
				agentToolUseBlock("c2", "crm_customer_query", `{}`),
				agentToolUseBlock("c3", "crm_customer_query", `{}`)), nil
		},
	}}
	var taskID = new(string)
	inv := &agentFakeInvoker{}
	tools := []AgentToolInfo{agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery)}
	task, _ := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) { in.AllowedCaps = []string{"crm.customer.query"} })
	*taskID = task.ID.String()
	inv.fn = func(ctx context.Context, p *contract.Principal, capID string, args json.RawMessage) (*contract.Result, error) {
		if _, err := e.svc.TransitionTask(context.WithoutCancel(ctx), TransitionTaskInput{TaskID: task.ID, To: TaskCancelled, Trigger: TriggerCancel}); err != nil {
			t.Errorf("取消任务: %v", err)
		}
		return &contract.Result{Value: map[string]any{"ok": true}}, nil
	}
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if res.Task.State != TaskCancelled {
		t.Fatalf("state = %s", res.Task.State)
	}
	if n := inv.callCount(); n != 1 {
		t.Fatalf("取消后不应继续调用工具：调用了 %d 次", n)
	}
	_ = taskID
}

// 默认墙钟以开始执行为锚：排队 20 分钟后才被领取的任务不应一上来就「超过截止时间」。
func TestAgentRuntimeDeadlineAnchoredAtStart(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{}
	task, _ := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{}, func(in *CreateTaskInput) {
		in.Budget = json.RawMessage(`{"maxModelCalls":5,"maxTokens":1000,"maxWrites":2}`)
	})
	e.exec(t, `UPDATE platform.agent_task SET created_at = created_at - interval '20 minutes' WHERE id = $1`, task.ID)
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil || res.Task.State != TaskDone {
		t.Fatalf("排队时间不应计入墙钟：%v %+v", err, res.Task)
	}
}

type agentStreamingModel struct{ chunks []string }

func (m *agentStreamingModel) Stream(_ context.Context, _ AgentModelRequest, onText func(string)) (*AgentModelResponse, error) {
	full := ""
	for _, c := range m.chunks {
		full += c
		if onText != nil {
			onText(c)
		}
	}
	return agentTextResponse(full), nil
}

// 模型流式增量经任务事件（assistant_delta）推送，前端可逐字显示。
func TestAgentRuntimeStreamsTextDeltas(t *testing.T) {
	e := newTestEnv(t)
	task, cat := agentRuntimeSetup(t, e, nil, &agentFakeModel{}, &agentFakeInvoker{})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: &agentStreamingModel{chunks: []string{"你好", "，", "世界"}}, Invoker: &agentFakeInvoker{}, Tools: cat})
	if _, err := e.svc.RunTask(context.Background(), task.ID); err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	evs, _ := e.svc.ListTaskEvents(context.Background(), task.ID, 0, 100)
	deltas := agentEventsOfType(evs, TaskEventAssistantDelta)
	if len(deltas) == 0 {
		t.Fatalf("应有 assistant_delta 事件：%v", taskEventTypes(evs))
	}
	got := ""
	for _, ev := range deltas {
		got += mustEventPayload(t, ev)["text"].(string)
	}
	if got != "你好，世界" {
		t.Fatalf("增量拼接 = %q", got)
	}
}

// 读到外部内容（联网命令的输出，ADR-241）后：任务转 autonomous，后续写操作按审批卡规则；再执行命令需员工允许。
func TestAgentRuntimeTaintAfterExternalContent(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("b1", "bash", `{"command":"curl -s http://example.com"}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
				agentToolUseBlock("u1", "crm_customer_update", `{"id":1}`),
				agentToolUseBlock("b2", "bash", `{"command":"rm -f out.txt"}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("b3", "bash", `{"command":"rm -f out.txt"}`)), nil
		},
	}}
	inv := &agentFakeInvoker{}
	sh := egressShell()
	tools := []AgentToolInfo{agentToolInfo("crm.customer.update", "更新客户", contract.KindMutation)}
	task, cat := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
		in.AllowedCaps = []string{contract.AgentAllCaps}
		in.Budget = json.RawMessage(`{"maxModelCalls":10,"maxTokens":5000,"maxWrites":10}`)
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat, Shell: sh})
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if inv.callCount() != 1 || inv.call(t, 0).Principal.AgentOrigin != contract.AgentOriginAutonomous {
		t.Fatalf("读过命令输出后的写操作应以 autonomous 调用（走审批卡）")
	}
	if res.Task.Origin != TaskOriginAutonomous || !slices.Contains(res.Task.Source, SourceSandboxOutput) {
		t.Fatalf("任务应被标记：origin=%s source=%v", res.Task.Origin, res.Task.Source)
	}
	if res.Task.State != TaskWaitingUser || res.Task.WaitingFor == nil {
		t.Fatalf("再次执行命令应等待员工允许：%s", res.Task.State)
	}
	approveID := res.Task.WaitingFor.ID
	if sh.count() != 1 {
		t.Fatalf("未经允许不得执行命令：%d", sh.count())
	}
	me := task.UserID
	if _, err := e.svc.AnswerAgentUserQuestion(context.Background(), task.ID, json.RawMessage(`{"`+approveID+`":"允许执行"}`), &me); err != nil {
		t.Fatalf("answer: %v", err)
	}
	res, err = e.svc.RunTask(context.Background(), task.ID)
	if err != nil || res.Task.State != TaskDone {
		t.Fatalf("允许后应执行并完成：%v %+v", err, res.Task)
	}
	if sh.count() != 2 || sh.cmds[1] != "rm -f out.txt" {
		t.Fatalf("允许后的命令应执行一次：%v", sh.cmds)
	}
	evs, _ := e.svc.ListTaskEvents(context.Background(), task.ID, 0, 300)
	if len(agentEventsOfType(evs, TaskEventOriginChanged)) == 0 {
		t.Fatal("应写 origin_changed 事件")
	}
}
