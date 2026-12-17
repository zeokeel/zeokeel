package platform

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 对话卡片（ADR-275～278）集成测试：tool_result 事件带卡片、present_chart / present_form 的运行时行为、确认后补发事件。

func toolResultPayloads(t *testing.T, e *testEnv, taskID uuid.UUID) []map[string]any {
	t.Helper()
	evs, err := e.svc.ListTaskEvents(context.Background(), taskID, 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	out := []map[string]any{}
	for _, ev := range evs {
		if ev.Type != TaskEventToolResult {
			continue
		}
		var m map[string]any
		if json.Unmarshal(ev.Payload, &m) == nil {
			out = append(out, m)
		}
	}
	return out
}

func TestAgentRuntimeCardsFromCapabilityResults(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
				agentToolUseBlock("call-get", "crm.customer.get", `{"id":"r1"}`),
				agentToolUseBlock("call-q", "crm.customer.query", `{"filter":{"field":"level","op":"eq","value":"a"}}`),
				agentToolUseBlock("call-agg", "crm.order.aggregate", `{"groupBy":["region"],"metrics":[{"fn":"sum","field":"amount","as":"total"}]}`),
			), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("华东最多"), nil
		},
	}}
	inv := &agentFakeInvoker{fn: func(_ context.Context, _ *contract.Principal, capID string, _ json.RawMessage) (*contract.Result, error) {
		switch capID {
		case "crm.customer.get":
			return &contract.Result{Value: map[string]any{"id": "r1", "name": "华东建设", "row_version": 3}}, nil
		case "crm.customer.query":
			return &contract.Result{Value: map[string]any{"items": []any{map[string]any{"id": "r1"}, map[string]any{"id": "r2"}}, "hasMore": false}}, nil
		default:
			return &contract.Result{Value: map[string]any{"items": []any{map[string]any{"region": "east", "total": "1200"}}}}, nil
		}
	}}
	tools := []AgentToolInfo{
		agentToolInfo("crm.customer.get", "查看客户", contract.KindQuery),
		agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery),
		agentToolInfo("crm.order.aggregate", "统计订单", contract.KindQuery),
	}
	task, _ := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
		in.AllowedCaps = []string{"crm.customer.get", "crm.customer.query", "crm.order.aggregate"}
	})
	if _, err := e.svc.RunTask(context.Background(), task.ID); err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	cards := map[string]map[string]any{}
	for _, p := range toolResultPayloads(t, e, task.ID) {
		if c, ok := p["card"].(map[string]any); ok {
			cards[p["callId"].(string)] = c
		}
	}
	if c := cards["call-get"]; c == nil || c["type"] != "record" || c["recordId"] != "r1" || c["app"] != "crm" {
		t.Fatalf("get 应带记录卡片: %+v", cards)
	}
	if c := cards["call-q"]; c == nil || c["type"] != "list" || c["count"] != float64(2) {
		t.Fatalf("query 应带列表卡片: %+v", cards["call-q"])
	}
	if c := cards["call-agg"]; c == nil || c["type"] != "chart" || c["chart"] != "bar" {
		t.Fatalf("aggregate 应带图表卡片: %+v", cards["call-agg"])
	}
	// 给模型的工具结果不变（不含 card）
	req := model.request(t, 1)
	raw, _ := json.Marshal(req.Messages)
	if strings.Contains(string(raw), `"card"`) || !strings.Contains(string(raw), "华东建设") {
		t.Fatalf("模型看到的工具结果应为原始结果: %s", raw)
	}
}

func TestAgentRuntimePresentChart(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
				agentToolUseBlock("call-c", AgentToolPresentChart, `{"type":"pie","title":"销售占比","categories":["华东","华北"],"series":[{"name":"销售额","values":[60,40]}]}`),
				agentToolUseBlock("call-bad", AgentToolPresentChart, `{"type":"pie","title":"x","categories":["a","b"],"series":[{"name":"s","values":[1]}]}`),
			), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("已画图"), nil
		},
	}}
	task, _ := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{})
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil || res.Task.State != TaskDone {
		t.Fatalf("RunTask: %v %+v", err, res)
	}
	var ok, bad map[string]any
	for _, p := range toolResultPayloads(t, e, task.ID) {
		switch p["callId"] {
		case "call-c":
			ok = p
		case "call-bad":
			bad = p
		}
	}
	if c, _ := ok["card"].(map[string]any); ok["ok"] != true || c == nil || c["source"] != "model" || c["chart"] != "pie" {
		t.Fatalf("present_chart 应带图表卡片: %+v", ok)
	}
	if bad["ok"] != false || bad["card"] != nil {
		t.Fatalf("参数不合法不出卡片: %+v", bad)
	}
	// 第一回合的工具声明里有两个卡片元工具
	req := model.request(t, 0)
	names := []string{}
	for _, d := range req.Tools {
		names = append(names, d.Name)
	}
	if !strings.Contains(strings.Join(names, ","), AgentToolPresentChart) || !strings.Contains(strings.Join(names, ","), AgentToolPresentForm) {
		t.Fatalf("工具集应含卡片元工具: %v", names)
	}
	raw, _ := json.Marshal(model.request(t, 1).Messages)
	if !strings.Contains(string(raw), `{\"status\":\"shown\"}`) || !strings.Contains(string(raw), "个数") {
		t.Fatalf("模型应看到 shown 与参数错误: %s", raw)
	}
}

func TestAgentRuntimePresentFormWaitsAndAnswers(t *testing.T) {
	pusher := &recordingPusher{}
	e := newTestEnv(t, func(d *Deps) { d.Personal = pusher })
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
				agentToolUseBlock("call-f", AgentToolPresentForm, `{"title":"补充客户信息","capability":"crm_customer_create","fieldNames":["name","level"]}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("收到"), nil
		},
	}}
	info := agentToolInfo("crm.customer.create", "新建客户", contract.KindMutation)
	info.Input = json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","title":"名称"},"level":{"type":"string","enum":["a","b"]},"memo":{"type":"string"}},"required":["name"]}`)
	task, _ := agentRuntimeSetup(t, e, []AgentToolInfo{info}, model, &agentFakeInvoker{}, func(in *CreateTaskInput) {
		in.AllowedCaps = []string{"crm.customer.create"}
	})
	res, err := e.svc.RunTask(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Task.State != TaskWaitingUser || res.Task.WaitingFor == nil || res.Task.WaitingFor.ID != "form_1_1" {
		t.Fatalf("present_form 应进入 waiting_user(form_1_1): %+v %+v", res.Task.State, res.Task.WaitingFor)
	}
	var p map[string]any
	for _, x := range toolResultPayloads(t, e, task.ID) {
		if x["callId"] == "call-f" {
			p = x
		}
	}
	form, _ := p["form"].(map[string]any)
	if form == nil || form["id"] != "form_1_1" || form["capabilityTitle"] != "新建客户" || p["status"] != "waiting_user" {
		t.Fatalf("tool_result 应带表单: %+v", p)
	}
	props := form["schema"].(map[string]any)["properties"].(map[string]any)
	if len(props) != 2 || props["memo"] != nil {
		t.Fatalf("fieldNames 应收窄: %+v", props)
	}
	if qs, _ := p["questions"].([]any); len(qs) != 1 || qs[0].(map[string]any)["kind"] != "form" {
		t.Fatalf("应带 kind=form 的问题: %+v", p["questions"])
	}
	// 等待即通知员工（ADR-244），标题业务化
	got := e.taskNotifications(t, task.UserID, NotifyKindAgentWaiting)
	if len(got) != 1 || got[0].Title != "助理请你填写：补充客户信息" {
		t.Fatalf("表单等待通知 = %+v", got)
	}
	// 提交表单 = 回答
	if _, err := e.svc.AnswerAgentUserQuestion(context.Background(), task.ID, json.RawMessage(`{"form_1_1":{"name":"华东建设","level":"a"}}`), &task.UserID); err != nil {
		t.Fatalf("提交表单: %v", err)
	}
	if res, err = e.svc.RunTask(context.Background(), task.ID); err != nil || res.Task.State != TaskDone {
		t.Fatalf("回答后应继续完成: %v %+v", err, res)
	}
	raw, _ := json.Marshal(model.request(t, 1).Messages)
	if !strings.Contains(string(raw), "华东建设") {
		t.Fatalf("模型应看到表单回答: %s", raw)
	}
}

func TestAgentResumeEmitsToolResultWithCard(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := e.seedUser(t, uniq("cards_resume_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BeginTurn(ctx, BeginTurnInput{TaskID: task.ID, Request: json.RawMessage(`{"messages":[{"role":"user","content":[{"type":"text","text":"把客户 r9 改成重要"}]}]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RecordTurnToolCalls(ctx, task.ID, 1, []TurnToolCall{{ID: "call-u", CapabilityID: "crm.customer.update", SideEffect: true}}); err != nil {
		t.Fatal(err)
	}
	recordWaitingToolUse(t, e, task.ID, "call-u", "crm.customer.update", `{"id":"r9"}`)
	wid := uuid.Must(uuid.NewV7()).String()
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskWaitingApproval, Trigger: TriggerNeedApproval, Waiting: &WaitingFor{Type: WaitingApproval, ID: wid}}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ResumeAgentWaitingResult(ctx, "agent:"+task.ID.String(), wid, json.RawMessage(`{"id":"r9","row_version":4}`), false); err != nil {
		t.Fatal(err)
	}
	var p map[string]any
	for _, x := range toolResultPayloads(t, e, task.ID) {
		if x["callId"] == "call-u" {
			p = x
		}
	}
	c, _ := p["card"].(map[string]any)
	if p == nil || p["ok"] != true || p["resumed"] != true || c == nil || c["recordId"] != "r9" || c["verb"] != "update" || p["capabilityId"] != "crm.customer.update" {
		t.Fatalf("确认后执行成功应补发带卡片的 tool_result: %+v", p)
	}
}
