package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// ---- 测试替身（fake model / fake invoker / fake catalog）----

type agentFakeModel struct {
	mu       sync.Mutex
	steps    []func(ctx context.Context, req AgentModelRequest) (*AgentModelResponse, error)
	requests []AgentModelRequest
	calls    int
	onCall   func(call int, req AgentModelRequest)
}

func (m *agentFakeModel) Stream(ctx context.Context, req AgentModelRequest, onText func(string)) (*AgentModelResponse, error) {
	m.mu.Lock()
	idx := m.calls
	m.calls++
	m.requests = append(m.requests, req)
	m.mu.Unlock()
	if m.onCall != nil {
		m.onCall(idx, req)
	}
	if idx < len(m.steps) {
		return m.steps[idx](ctx, req)
	}
	return agentTextResponse("任务已完成"), nil
}

func (m *agentFakeModel) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

func (m *agentFakeModel) request(t *testing.T, i int) AgentModelRequest {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if i < 0 || i >= len(m.requests) {
		t.Fatalf("模型请求 %d 不存在（共 %d 次）", i, len(m.requests))
	}
	return m.requests[i]
}

func agentTextResponse(text string) *AgentModelResponse {
	return &AgentModelResponse{
		Content:    []AgentContentBlock{{Type: AgentBlockText, Text: text}},
		StopReason: "end_turn",
		Usage:      AgentUsage{InputTokens: 10, OutputTokens: 5},
	}
}

func agentToolUseBlock(id, name, args string) AgentContentBlock {
	return AgentContentBlock{Type: AgentBlockToolUse, ID: id, Name: name, Input: json.RawMessage(args)}
}

func agentToolResponse(usage AgentUsage, calls ...AgentContentBlock) *AgentModelResponse {
	return &AgentModelResponse{Content: calls, StopReason: "tool_use", Usage: usage}
}

type agentInvokerCall struct {
	Principal    *contract.Principal
	CapabilityID string
	Args         json.RawMessage
}

type agentFakeInvoker struct {
	mu    sync.Mutex
	calls []agentInvokerCall
	fn    func(ctx context.Context, p *contract.Principal, capID string, args json.RawMessage) (*contract.Result, error)
}

func (f *agentFakeInvoker) Invoke(ctx context.Context, p *contract.Principal, capID string, args json.RawMessage) (*contract.Result, error) {
	cp := *p
	f.mu.Lock()
	f.calls = append(f.calls, agentInvokerCall{Principal: &cp, CapabilityID: capID, Args: append(json.RawMessage(nil), args...)})
	f.mu.Unlock()
	if f.fn != nil {
		return f.fn(ctx, p, capID, args)
	}
	return &contract.Result{Value: map[string]any{"ok": true, "cap": capID}}, nil
}

func (f *agentFakeInvoker) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *agentFakeInvoker) call(t *testing.T, i int) agentInvokerCall {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if i < 0 || i >= len(f.calls) {
		t.Fatalf("工具调用 %d 不存在（共 %d 次）", i, len(f.calls))
	}
	return f.calls[i]
}

// agentFakeCatalog 同时实现 CapabilityCatalog、SkillCapabilityCatalog 与 AgentToolCatalog。
type agentFakeCatalog struct {
	mu            sync.Mutex
	infos         []AgentToolInfo
	callableCalls int
	lastPrincipal *contract.Principal
}

func (c *agentFakeCatalog) AgentTools(_ context.Context, p *contract.Principal) ([]AgentToolInfo, error) {
	c.mu.Lock()
	c.lastPrincipal = p
	c.mu.Unlock()
	return c.infos, nil
}

func (c *agentFakeCatalog) CallableCapabilities(_ context.Context, p *contract.Principal) ([]string, error) {
	c.mu.Lock()
	c.callableCalls++
	c.lastPrincipal = p
	c.mu.Unlock()
	out := make([]string, 0, len(c.infos))
	for _, info := range c.infos {
		out = append(out, info.ID)
	}
	return out, nil
}

func (c *agentFakeCatalog) CapabilityInfo(id string) (CapabilityInfo, bool) {
	for _, info := range c.infos {
		if info.ID == id {
			return CapabilityInfo{Title: info.Title, Input: info.Input}, true
		}
	}
	return CapabilityInfo{}, false
}

func agentToolInfo(id, title string, kind contract.Kind) AgentToolInfo {
	return AgentToolInfo{ID: id, Title: title, Kind: kind, Input: json.RawMessage(`{"type":"object"}`)}
}

func agentFindTool(tools []AgentToolDef, name string) (AgentToolDef, bool) {
	for _, t := range tools {
		if t.Name == name {
			return t, true
		}
	}
	return AgentToolDef{}, false
}

// agentToolNames 返回工具集中的能力 ID（能力工具）与元工具名；模型侧工具名的合法性由 agent_tool_names_test 覆盖。
func agentToolNames(tools []AgentToolDef) []string {
	out := make([]string, 0, len(tools))
	for _, t := range tools {
		if t.CapabilityID != "" {
			out = append(out, t.CapabilityID)
			continue
		}
		out = append(out, t.Name)
	}
	return out
}

func agentEventsOfType(evs []TaskEvent, typ string) []TaskEvent {
	out := []TaskEvent{}
	for _, ev := range evs {
		if ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out
}

// agentRuntimeSetup 准备任务与运行时替身；返回已领取（running、含租约）的任务。
func agentRuntimeSetup(t *testing.T, e *testEnv, tools []AgentToolInfo, model *agentFakeModel, inv *agentFakeInvoker, opts ...func(*CreateTaskInput)) (*Task, *agentFakeCatalog) {
	t.Helper()
	cat := &agentFakeCatalog{infos: tools}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat})
	user := e.seedUser(t, uniq("agent_rt_u"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv, opts...)
	lease := e.svc.d.Now().Add(2 * time.Minute)
	if _, err := e.svc.TransitionTask(context.Background(), TransitionTaskInput{
		TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease,
	}); err != nil {
		t.Fatalf("claim task: %v", err)
	}
	return task, cat
}

// ---- 纯文本收敛 done ----

func TestAgentRuntimeTextDone(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("已整理 12 份合同并发给法务"), nil
		},
	}}
	inv := &agentFakeInvoker{}
	tools := []AgentToolInfo{
		agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery),
		agentToolInfo("crm.customer.update", "更新客户", contract.KindMutation),
	}
	task, _ := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
		in.Goal = "整理上季度合同并发给法务"
		in.AllowedCaps = []string{"crm.customer.query"}
	})
	ctx := context.Background()
	res, err := e.svc.RunTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if res.Task == nil || res.Task.State != TaskDone || res.Turns != 1 {
		t.Fatalf("RunTask 结果 = %+v / turns=%d", res.Task, res.Turns)
	}
	if res.Task.Error != nil {
		t.Fatalf("done 任务不应有 error: %+v", res.Task.Error)
	}
	agentRawEqual(t, res.Task.Result, `{"summary":"已整理 12 份合同并发给法务"}`)
	if inv.callCount() != 0 {
		t.Fatalf("纯文本不应调用工具: %d", inv.callCount())
	}
	// 回合记录：1 个 done 回合；检查点在回合 1（messages = user + assistant）。
	turns, _ := e.svc.ListTurns(ctx, task.ID)
	if len(turns) != 1 || turns[0].State != TurnDone || turns[0].Seq != 1 {
		t.Fatalf("turns = %+v", turns)
	}
	cp, _ := e.svc.LatestCheckpoint(ctx, task.ID)
	if cp == nil || cp.TurnSeq != 1 {
		t.Fatalf("检查点 = %+v", cp)
	}
	var msgs []AgentMessage
	if err := json.Unmarshal(cp.Messages, &msgs); err != nil || len(msgs) != 2 || msgs[0].Role != AgentRoleUser || msgs[1].Role != AgentRoleAssistant {
		t.Fatalf("检查点 messages = %s（%v）", cp.Messages, err)
	}
	if msgs[1].Content[0].Text != "已整理 12 份合同并发给法务" {
		t.Fatalf("assistant 消息 = %+v", msgs[1].Content)
	}
	// 模型请求：系统提示含目标；消息为首个用户目标；工具 = allowedCaps∩callable + 元工具（不含未授权的 update）。
	req := model.request(t, 0)
	if !strings.Contains(req.System, "整理上季度合同并发给法务") || !strings.Contains(req.System, "个人助理") {
		t.Fatalf("系统提示 = %s", req.System)
	}
	if len(req.Messages) != 1 || req.Messages[0].Role != AgentRoleUser || req.Messages[0].Content[0].Text != "整理上季度合同并发给法务" {
		t.Fatalf("请求消息 = %+v", req.Messages)
	}
	names := agentToolNames(req.Tools)
	if !slices.Contains(names, "crm.customer.query") || slices.Contains(names, "crm.customer.update") {
		t.Fatalf("工具列表 = %v（crm.customer.query 应在，crm.customer.update 未授权不应在）", names)
	}
	for _, meta := range []string{AgentToolLoadSkill, AgentToolFinish, AgentToolAskUser} {
		if !slices.Contains(names, meta) {
			t.Fatalf("工具列表缺少元工具 %s: %v", meta, names)
		}
	}
	// 事件：state_change(claim) + turn_started + assistant_message + turn_completed + state_change(done)。
	evs, _ := e.svc.ListTaskEvents(ctx, task.ID, 0, 100)
	for _, typ := range []string{TaskEventTurnStarted, TaskEventAssistantMessage, TaskEventTurnCompleted, TaskEventStateChange} {
		if len(agentEventsOfType(evs, typ)) == 0 {
			t.Errorf("缺少事件类型 %s；现有 %v", typ, taskEventTypes(evs))
		}
	}
	if pl := mustEventPayload(t, evs[len(evs)-1]); pl["to"] != "done" {
		t.Errorf("最后一个事件应为 done 迁移: %v", pl)
	}
	// used 计数 + done 通知。
	used := parseAgentUsedCounters(res.Task.Used)
	if used.ModelCalls != 1 || used.InputTokens != 10 || used.OutputTokens != 5 || used.Failures != 0 {
		t.Fatalf("used = %+v", used)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id = $1 AND kind = 'agent_task' AND title = '任务已完成'`, res.Task.UserID); n != 1 {
		t.Fatalf("done 通知数 = %d，want 1", n)
	}
	// RunTask 幂等：已完成任务再跑不再调用模型。
	if _, err := e.svc.RunTask(ctx, task.ID); err != nil {
		t.Fatalf("已完成任务再跑: %v", err)
	}
	if model.callCount() != 1 {
		t.Fatalf("已完成任务不应再调用模型: %d", model.callCount())
	}
}

func taskEventTypes(evs []TaskEvent) []string {
	out := make([]string, 0, len(evs))
	for _, ev := range evs {
		out = append(out, ev.Type)
	}
	return out
}

// ---- 单工具 / 多工具分发：ChannelAgent Principal、写前记录、回合/检查点/事件 ----

func TestAgentRuntimeToolsDispatch(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 20, OutputTokens: 8},
				agentToolUseBlock("call-q", "crm.customer.query", `{"keyword":"华东"}`),
				agentToolUseBlock("call-u", "crm.customer.update", `{"id":"c1","name":"新名称"}`),
			), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("已查询并更新客户"), nil
		},
	}}
	inv := &agentFakeInvoker{fn: func(_ context.Context, _ *contract.Principal, capID string, _ json.RawMessage) (*contract.Result, error) {
		switch capID {
		case "crm.customer.query":
			return &contract.Result{Value: map[string]any{"rows": []any{map[string]any{"id": "c1"}}}}, nil
		case "crm.customer.update":
			return &contract.Result{Value: map[string]any{"id": "c1", "rowVersion": 2}}, nil
		}
		return &contract.Result{Value: map[string]any{}}, nil
	}}
	tools := []AgentToolInfo{
		agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery),
		agentToolInfo("crm.customer.update", "更新客户", contract.KindMutation),
	}
	task, _ := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
		in.Goal = "更新客户名称"
		in.AllowedCaps = []string{"crm.customer.query", "crm.customer.update"}
	})
	ctx := context.Background()
	res, err := e.svc.RunTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if res.Task.State != TaskDone || res.Turns != 2 {
		t.Fatalf("RunTask = state %s turns %d", res.Task.State, res.Turns)
	}
	agentRawEqual(t, res.Task.Result, `{"summary":"已查询并更新客户"}`)

	// 工具分发：2 次，顺序与参数一致，Principal 为 ChannelAgent（client_id=agent:<task>、AllowedCaps、AgentOrigin、Env=prod）。
	if inv.callCount() != 2 {
		t.Fatalf("工具调用数 = %d，want 2", inv.callCount())
	}
	for i, wantID := range []string{"crm.customer.query", "crm.customer.update"} {
		c := inv.call(t, i)
		if c.CapabilityID != wantID {
			t.Fatalf("工具调用 %d = %s，want %s", i, c.CapabilityID, wantID)
		}
		p := c.Principal
		if p.Channel != contract.ChannelAgent || p.ClientID != "agent:"+task.ID.String() || p.UserID != task.UserID {
			t.Fatalf("工具 Principal = %+v", p)
		}
		if p.AgentOrigin != contract.AgentOriginUserDirective || p.Env != contract.EnvProd {
			t.Fatalf("工具 Principal 来源/环境 = %q/%q", p.AgentOrigin, p.Env)
		}
		if !slices.Equal(p.AllowedCaps, []string{"crm.customer.query", "crm.customer.update"}) {
			t.Fatalf("工具 Principal AllowedCaps = %v", p.AllowedCaps)
		}
	}
	agentRawEqual(t, inv.call(t, 0).Args, `{"keyword":"华东"}`)
	agentRawEqual(t, inv.call(t, 1).Args, `{"id":"c1","name":"新名称"}`)

	// 回合 1：done、ToolCalls 2 个（query SideEffect=false，update SideEffect=true），结果已落库；回合 2 无工具调用。
	turns, _ := e.svc.ListTurns(ctx, task.ID)
	if len(turns) != 2 || turns[0].State != TurnDone || turns[1].State != TurnDone {
		t.Fatalf("turns = %+v", turns)
	}
	if len(turns[0].ToolCalls) != 2 {
		t.Fatalf("回合 1 tool_calls = %+v", turns[0].ToolCalls)
	}
	if turns[0].ToolCalls[0].ID != "call-q" || turns[0].ToolCalls[0].SideEffect || turns[0].ToolCalls[0].CapabilityID != "crm.customer.query" {
		t.Fatalf("tool_calls[0] = %+v", turns[0].ToolCalls[0])
	}
	if turns[0].ToolCalls[1].ID != "call-u" || !turns[0].ToolCalls[1].SideEffect {
		t.Fatalf("tool_calls[1] = %+v", turns[0].ToolCalls[1])
	}
	agentRawEqual(t, turns[0].ToolCalls[0].Result, `{"rows":[{"id":"c1"}]}`)
	agentRawEqual(t, turns[0].ToolCalls[1].Result, `{"id":"c1","rowVersion":2}`)

	// 第二次模型请求：历史 = user 目标 + assistant(tool_use×2) + user(tool_result×2)；工具集不变。
	req2 := model.request(t, 1)
	if len(req2.Messages) != 3 {
		t.Fatalf("第二次请求消息数 = %d: %+v", len(req2.Messages), req2.Messages)
	}
	if req2.Messages[1].Role != AgentRoleAssistant || len(req2.Messages[1].Content) != 2 || req2.Messages[1].Content[0].Type != AgentBlockToolUse {
		t.Fatalf("assistant 历史 = %+v", req2.Messages[1])
	}
	if req2.Messages[2].Role != AgentRoleUser || len(req2.Messages[2].Content) != 2 {
		t.Fatalf("tool_result 历史 = %+v", req2.Messages[2])
	}
	tr0, tr1 := req2.Messages[2].Content[0], req2.Messages[2].Content[1]
	if tr0.Type != AgentBlockToolResult || tr0.ToolUseID != "call-q" || tr0.IsError || !strings.Contains(tr0.Content, `"rows"`) {
		t.Fatalf("tool_result[0] = %+v", tr0)
	}
	if tr1.ToolUseID != "call-u" || tr1.IsError || !strings.Contains(tr1.Content, `"rowVersion":2`) {
		t.Fatalf("tool_result[1] = %+v", tr1)
	}
	// 检查点：回合 1 在工具结果落库之后（messages 含 assistant + tool_result）。
	cp1, err := e.svc.LatestCheckpoint(ctx, task.ID)
	if err != nil || cp1 == nil || cp1.TurnSeq != 2 {
		t.Fatalf("最新检查点 = %+v, %v", cp1, err)
	}
	allCps, _ := e.svc.ListCheckpoints(ctx, task.ID)
	if len(allCps) != 2 || allCps[0].TurnSeq != 1 {
		t.Fatalf("检查点 = %+v", allCps)
	}
	var cpMsgs []AgentMessage
	if err := json.Unmarshal(allCps[0].Messages, &cpMsgs); err != nil || len(cpMsgs) != 3 {
		t.Fatalf("回合 1 检查点 messages = %d: %s (%v)", len(cpMsgs), allCps[0].Messages, err)
	}
	// 事件：tool_started×2、tool_result×2、turn_completed×2、assistant_message×2；tool_result 负载不含完整结果。
	evs, _ := e.svc.ListTaskEvents(ctx, task.ID, 0, 200)
	if n := len(agentEventsOfType(evs, TaskEventToolStarted)); n != 2 {
		t.Errorf("tool_started 事件数 = %d，want 2", n)
	}
	if n := len(agentEventsOfType(evs, TaskEventToolResult)); n != 2 {
		t.Errorf("tool_result 事件数 = %d，want 2", n)
	}
	if n := len(agentEventsOfType(evs, TaskEventTurnCompleted)); n != 2 {
		t.Errorf("turn_completed 事件数 = %d，want 2", n)
	}
	used := parseAgentUsedCounters(res.Task.Used)
	if used.ModelCalls != 2 || used.Writes != 1 || used.InputTokens != 30 || used.OutputTokens != 13 {
		t.Fatalf("used = %+v", used)
	}
	// 写前记录验证：crm.customer.update 的 tool_started 事件 seq 早于 tool_result 事件 seq（同回合），且回合记录最终含结果。
	startU, resU := int64(-1), int64(-1)
	for _, ev := range evs {
		pl := mustEventPayload(t, ev)
		if pl["capabilityId"] == "crm.customer.update" {
			if ev.Type == TaskEventToolStarted {
				startU = ev.Seq
			}
			if ev.Type == TaskEventToolResult {
				resU = ev.Seq
			}
		}
	}
	if startU <= 0 || resU <= startU {
		t.Fatalf("写前记录顺序异常: tool_started=%d tool_result=%d", startU, resU)
	}
}

// ---- 工具失败 / 未知工具：错误作为工具结果回灌模型，不自动重试/重放副作用调用 ----

func TestAgentRuntimeToolErrors(t *testing.T) {
	e := newTestEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
				agentToolUseBlock("call-1", "mail.send", `{"to":"a@example.com"}`),
				agentToolUseBlock("call-2", "no.such.tool", `{}`),
				agentToolUseBlock("call-3", "crm.customer.query", `not-json`),
			), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("邮件发送失败：没有权限"), nil
		},
	}}
	inv := &agentFakeInvoker{fn: func(context.Context, *contract.Principal, string, json.RawMessage) (*contract.Result, error) {
		return nil, contract.Errorf(contract.CodeForbidden, "无权限执行该操作")
	}}
	tools := []AgentToolInfo{
		agentToolInfo("mail.send", "发送邮件", contract.KindMutation),
		agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery),
	}
	task, _ := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
		in.AllowedCaps = []string{"mail.send", "crm.customer.query"}
	})
	ctx := context.Background()
	res, err := e.svc.RunTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if res.Task.State != TaskDone || res.Task.Error != nil {
		t.Fatalf("工具失败不应使任务失败（应回灌模型）: state=%s err=%+v", res.Task.State, res.Task.Error)
	}
	agentRawEqual(t, res.Task.Result, `{"summary":"邮件发送失败：没有权限"}`)
	// 只有 mail.send 真正分发了；未知工具与非法参数不调 registry；副作用调用不自动重试（invoker 仅 1 次）。
	if inv.callCount() != 1 {
		t.Fatalf("registry 调用数 = %d，want 1（不自动重试、未知工具/非法参数不调用）", inv.callCount())
	}
	if inv.call(t, 0).CapabilityID != "mail.send" {
		t.Fatalf("调用能力 = %s", inv.call(t, 0).CapabilityID)
	}
	// 第二次模型请求的 tool_result：全部 IsError，含业务化错误消息；副作用调用失败已记录结果（不会被视为「无结果」）。
	req2 := model.request(t, 1)
	if len(req2.Messages) != 3 || len(req2.Messages[2].Content) != 3 {
		t.Fatalf("第二次请求 = %+v", req2.Messages)
	}
	results := req2.Messages[2].Content
	for i, r := range results {
		if r.Type != AgentBlockToolResult || !r.IsError {
			t.Fatalf("tool_result[%d] 应为错误结果: %+v", i, r)
		}
	}
	if strings.Contains(results[0].Content, "mail.send") || strings.Contains(results[0].Content, "internal") {
		t.Fatalf("错误结果不应暴露能力 ID/内部栈: %s", results[0].Content)
	}
	if !strings.Contains(results[0].Content, "没有权限") {
		t.Fatalf("mail.send 错误结果 = %s", results[0].Content)
	}
	if !strings.Contains(results[1].Content, "工具") {
		t.Fatalf("未知工具错误结果 = %s", results[1].Content)
	}
	if !strings.Contains(results[2].Content, "参数") {
		t.Fatalf("非法参数错误结果 = %s", results[2].Content)
	}
	// 回合 1 的 tool_calls：mail.send 有 SideEffect=true 且有错误结果（非未决）；未知/非法参数 SideEffect=false。
	turns, _ := e.svc.ListTurns(ctx, task.ID)
	if len(turns) != 2 || len(turns[0].ToolCalls) != 3 {
		t.Fatalf("turns = %+v", turns)
	}
	if !turns[0].ToolCalls[0].SideEffect || !turns[0].ToolCalls[0].HasResult() {
		t.Fatalf("mail.send 记录 = %+v（应有副作用且结果已记录）", turns[0].ToolCalls[0])
	}
	if turns[0].ToolCalls[1].SideEffect || turns[0].ToolCalls[2].SideEffect {
		t.Fatalf("未知工具/非法参数不应标记副作用: %+v / %+v", turns[0].ToolCalls[1], turns[0].ToolCalls[2])
	}
}

// ---- 显式预算（ADR-307）：到达上限时优雅收尾（ADR-308）——不带工具的收尾调用 + blocked(budget_exhausted) + 继续 ----

// agentWrapUpAware 在收尾调用（不带工具）时返回阶段性结论，否则执行 step。
func agentWrapUpAware(step func(context.Context, AgentModelRequest) (*AgentModelResponse, error)) func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
	return func(ctx context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
		if len(req.Tools) == 0 {
			return agentTextResponse("目前查到 2 位客户，还没核对联系方式。"), nil
		}
		return step(ctx, req)
	}
}

func agentLastUserText(req AgentModelRequest) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		m := req.Messages[i]
		if m.Role != AgentRoleUser {
			continue
		}
		var b strings.Builder
		for _, c := range m.Content {
			b.WriteString(c.Text)
			b.WriteString(c.Content)
		}
		return b.String()
	}
	return ""
}

func TestAgentRuntimeBudget(t *testing.T) {
	t.Run("maxModelCalls：将尽提示 → 收尾调用 → blocked → 继续追加一份后完成", func(t *testing.T) {
		e := newTestEnv(t)
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 5, OutputTokens: 2}, agentToolUseBlock("c1", "crm.customer.query", `{"p":1}`)), nil
			},
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 5, OutputTokens: 2}, agentToolUseBlock("c2", "crm.customer.query", `{"p":2}`)), nil
			},
			func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
				if len(req.Tools) != 0 || req.MaxTokens > agentWrapUpMaxTokens {
					t.Errorf("收尾调用应不带工具且输出受限: tools=%d max=%d", len(req.Tools), req.MaxTokens)
				}
				if !strings.Contains(agentLastUserText(req), "不要再调用工具") {
					t.Errorf("收尾提示缺失: %q", agentLastUserText(req))
				}
				return agentTextResponse("目前查到 2 位客户，还没核对联系方式。"), nil
			},
			func(_ context.Context, req AgentModelRequest) (*AgentModelResponse, error) {
				if !strings.Contains(agentLastUserText(req), "员工选择继续") {
					t.Errorf("继续后应追加继续提示: %q", agentLastUserText(req))
				}
				return agentTextResponse("联系方式也核对完了。"), nil
			},
		}}
		inv := &agentFakeInvoker{}
		tools := []AgentToolInfo{agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery)}
		task, _ := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
			in.AllowedCaps = []string{"crm.customer.query"}
			in.Budget = json.RawMessage(`{"maxModelCalls":2}`)
		})
		ctx := context.Background()
		res, err := e.svc.RunTask(ctx, task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskBlocked || res.Task.Error == nil || res.Task.Error.Reason != ReasonBudgetExhausted {
			t.Fatalf("应收尾后 blocked(budget_exhausted): state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		if !strings.Contains(res.Task.Error.Message, "上面是目前的进展") || strings.Contains(strings.ToLower(res.Task.Error.Message), "token") {
			t.Fatalf("员工可见文案 = %q", res.Task.Error.Message)
		}
		if model.callCount() != 3 || inv.callCount() != 2 {
			t.Fatalf("模型调用 %d / 工具调用 %d，want 3 / 2（第 3 次为收尾）", model.callCount(), inv.callCount())
		}
		// 第 2 次请求（只剩本次）末尾带 "即将用完" 提示，且提示不进系统提示。
		req2 := model.request(t, 1)
		if !strings.Contains(agentLastUserText(req2), "即将用完") || strings.Contains(req2.System, "即将用完") {
			t.Fatalf("将尽提示应在消息末尾: %q", agentLastUserText(req2))
		}
		if !strings.Contains(model.request(t, 2).System, model.request(t, 0).System[:20]) {
			t.Fatal("收尾调用应沿用同一系统提示前缀")
		}
		evs := mustEvents(t, e, task.ID)
		stops := agentEventsOfType(evs, "budget_stop")
		if len(stops) != 1 || !strings.Contains(string(stops[0].Payload), "model_calls") {
			t.Fatalf("budget_stop 事件 = %+v", stops)
		}
		if n := e.count(t, `SELECT count(*) FROM platform.assistant_message WHERE conversation_id=$1 AND role='assistant' AND content::text LIKE '%还没核对联系方式%'`, task.ConversationID); n != 1 {
			t.Fatalf("收尾回复应写入对话: %d", n)
		}
		// 继续：追加一份预算。
		if _, err := e.svc.ResumeTask(ctx, task.ID, &task.UserID); err != nil {
			t.Fatalf("ResumeTask: %v", err)
		}
		res, err = e.svc.RunTask(ctx, task.ID)
		if err != nil {
			t.Fatalf("RunTask 2: %v", err)
		}
		if res.Task.State != TaskDone {
			t.Fatalf("继续后应完成: state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		if model.callCount() != 4 {
			t.Fatalf("模型调用 = %d，want 4", model.callCount())
		}
		if len(agentEventsOfType(mustEvents(t, e, task.ID), "budget_extended")) != 1 {
			t.Fatal("继续应写 budget_extended 事件")
		}
		if g := agentUsedBudgetGrants(res.Task.Used); g != 1 {
			t.Fatalf("used.budgetGrants = %d", g)
		}
	})

	t.Run("maxTokens：按新增 token 累计；超出后收尾 blocked", func(t *testing.T) {
		e := newTestEnv(t)
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			agentWrapUpAware(func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return &AgentModelResponse{
					Content:    []AgentContentBlock{agentToolUseBlock("c1", "crm.customer.query", `{}`)},
					StopReason: "tool_use", Usage: AgentUsage{InputTokens: 60, OutputTokens: 60},
				}, nil
			}),
		}}
		inv := &agentFakeInvoker{}
		tools := []AgentToolInfo{agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery)}
		task, _ := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
			in.AllowedCaps = []string{"crm.customer.query"}
			in.Budget = json.RawMessage(`{"maxModelCalls":10,"maxTokens":100}`)
		})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskBlocked || res.Task.Error == nil || res.Task.Error.Reason != ReasonBudgetExhausted {
			t.Fatalf("token 超限应收尾 blocked: state=%s err=%+v", res.Task.State, res.Task.Error)
		}
		if strings.Contains(strings.ToLower(res.Task.Error.Message), "token") {
			t.Fatalf("员工文案不应出现 token: %q", res.Task.Error.Message)
		}
		if model.callCount() != 2 {
			t.Fatalf("模型调用 = %d，want 2（第 2 次为收尾）", model.callCount())
		}
	})

	t.Run("maxWrites：超限调用记 skipped，下一回合收尾 blocked", func(t *testing.T) {
		e := newTestEnv(t)
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
					agentToolUseBlock("c1", "crm.customer.update", `{"id":"c1"}`),
					agentToolUseBlock("c2", "crm.customer.update", `{"id":"c2"}`),
				), nil
			},
		}}
		inv := &agentFakeInvoker{}
		tools := []AgentToolInfo{agentToolInfo("crm.customer.update", "更新客户", contract.KindMutation)}
		task, _ := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
			in.AllowedCaps = []string{"crm.customer.update"}
			in.Budget = json.RawMessage(`{"maxModelCalls":5,"maxWrites":1}`)
		})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskBlocked || res.Task.Error == nil || res.Task.Error.Reason != ReasonBudgetExhausted {
			t.Fatalf("写操作超限 = state=%s error=%+v", res.Task.State, res.Task.Error)
		}
		if inv.callCount() != 1 || model.callCount() != 2 {
			t.Fatalf("写 %d 次 / 模型 %d 次，want 1 / 2", inv.callCount(), model.callCount())
		}
		turns, _ := e.svc.ListTurns(context.Background(), task.ID)
		if len(turns) != 2 || len(turns[0].ToolCalls) != 2 {
			t.Fatalf("turns = %+v", turns)
		}
		if !strings.Contains(string(turns[0].ToolCalls[1].Result), "skipped") {
			t.Fatalf("超限调用应记录 skipped 结果: %s", turns[0].ToolCalls[1].Result)
		}
		if used := parseAgentUsedCounters(res.Task.Used); used.Writes != 1 {
			t.Fatalf("used.writes = %d", used.Writes)
		}
	})

	t.Run("deadlineAt 已过：只做一次收尾调用后 blocked", func(t *testing.T) {
		e := newTestEnv(t)
		model := &agentFakeModel{}
		inv := &agentFakeInvoker{}
		tools := []AgentToolInfo{agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery)}
		task, _ := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
			in.AllowedCaps = []string{"crm.customer.query"}
			in.Budget = json.RawMessage(`{"maxModelCalls":5,"deadlineAt":"2020-01-01T00:00:00Z"}`)
		})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskBlocked || res.Task.Error == nil || res.Task.Error.Reason != ReasonBudgetExhausted {
			t.Fatalf("截止时间超限 = state=%s error=%+v", res.Task.State, res.Task.Error)
		}
		if model.callCount() != 1 || inv.callCount() != 0 || len(model.request(t, 0).Tools) != 0 {
			t.Fatalf("截止后只应有一次不带工具的收尾调用: %d/%d", model.callCount(), inv.callCount())
		}
	})
}

func mustEvents(t *testing.T, e *testEnv, taskID uuid.UUID) []TaskEvent {
	t.Helper()
	evs, err := e.svc.ListTaskEvents(context.Background(), taskID, 0, 1000)
	if err != nil {
		t.Fatalf("ListTaskEvents: %v", err)
	}
	return evs
}

// ---- 模型错误：不可重试立即 failed(model_unavailable)；可重试累计 3 次后 failed(model_error) ----

func TestAgentRuntimeModelErrors(t *testing.T) {
	tools := []AgentToolInfo{agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery)}
	allowed := func(in *CreateTaskInput) { in.AllowedCaps = []string{"crm.customer.query"} }

	t.Run("模型未配置/不可用（不可重试）：立即 failed，业务语言，不暴露内部细节", func(t *testing.T) {
		e := newTestEnv(t)
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return nil, contract.Errorf(contract.CodeUnavailable, "助手未配置：缺少 assistant.provider")
			},
		}}
		inv := &agentFakeInvoker{}
		task, _ := agentRuntimeSetup(t, e, tools, model, inv, allowed)
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskFailed || res.Task.Error == nil || res.Task.Error.Reason != ReasonModelUnavailable {
			t.Fatalf("任务 = %+v error=%+v", res.Task, res.Task.Error)
		}
		if !strings.Contains(res.Task.Error.Message, "AI 模型") || strings.Contains(res.Task.Error.Message, "assistant.provider") {
			t.Fatalf("error.message 应为业务语言且不泄露内部配置键: %q", res.Task.Error.Message)
		}
		if model.callCount() != 1 {
			t.Fatalf("不可重试错误应只尝试 1 次，实际 %d", model.callCount())
		}
		turns, _ := e.svc.ListTurns(context.Background(), task.ID)
		if len(turns) != 1 || turns[0].State != TurnFailed {
			t.Fatalf("turns = %+v", turns)
		}
		if used := parseAgentUsedCounters(res.Task.Used); used.ModelCalls != 1 || used.Failures != 1 {
			t.Fatalf("used = %+v", used)
		}
	})

	t.Run("可重试错误：第一次失败后重试成功 → done；失败回合保留、失败计数清零", func(t *testing.T) {
		e := newTestEnv(t)
		retryable := contract.Errorf(contract.CodeUnavailable, "模型服务暂时不可用")
		retryable.Retryable = true
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) { return nil, retryable },
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentTextResponse("重试后完成"), nil
			},
		}}
		inv := &agentFakeInvoker{}
		task, _ := agentRuntimeSetup(t, e, tools, model, inv, allowed)
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskDone || res.Turns != 2 {
			t.Fatalf("RunTask = state %s turns %d", res.Task.State, res.Turns)
		}
		turns, _ := e.svc.ListTurns(context.Background(), task.ID)
		if len(turns) != 2 || turns[0].State != TurnFailed || turns[1].State != TurnDone || turns[0].Seq != 1 || turns[1].Seq != 2 {
			t.Fatalf("turns = %+v", turns)
		}
		if used := parseAgentUsedCounters(res.Task.Used); used.ModelCalls != 2 || used.Failures != 0 {
			t.Fatalf("used = %+v（成功应清零 failures）", used)
		}
		evs := mustEvents(t, e, task.ID)
		if len(agentEventsOfType(evs, TaskEventTurnFailed)) != 1 || len(agentEventsOfType(evs, TaskEventTurnCompleted)) != 1 {
			t.Fatalf("事件 = %v", taskEventTypes(evs))
		}
	})

	t.Run("可重试错误连续 3 次：failed(model_error)，不再重试", func(t *testing.T) {
		e := newTestEnv(t)
		retryable := contract.Errorf(contract.CodeUnavailable, "模型服务暂时不可用")
		retryable.Retryable = true
		failStep := func(context.Context, AgentModelRequest) (*AgentModelResponse, error) { return nil, retryable }
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){failStep, failStep, failStep, failStep}}
		inv := &agentFakeInvoker{}
		task, _ := agentRuntimeSetup(t, e, tools, model, inv, allowed)
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskFailed || res.Task.Error == nil || res.Task.Error.Reason != ReasonModelError {
			t.Fatalf("任务 = %+v error=%+v", res.Task, res.Task.Error)
		}
		if !strings.Contains(res.Task.Error.Message, "模型") || !strings.Contains(res.Task.Error.Message, "3") {
			t.Fatalf("error.message = %q", res.Task.Error.Message)
		}
		if model.callCount() != 3 {
			t.Fatalf("模型调用次数 = %d，want 3", model.callCount())
		}
		turns, _ := e.svc.ListTurns(context.Background(), task.ID)
		if len(turns) != 3 {
			t.Fatalf("失败回合数 = %d，want 3", len(turns))
		}
		for i, tr := range turns {
			if tr.State != TurnFailed || tr.Seq != i+1 {
				t.Fatalf("回合 %d = %+v", i, tr)
			}
		}
		if used := parseAgentUsedCounters(res.Task.Used); used.ModelCalls != 3 || used.Failures != 3 {
			t.Fatalf("used = %+v", used)
		}
	})
}

// ---- 确认/审批等待：running→waiting_approval，不写 done/failed，turn 保持 streaming ----

func TestAgentRuntimeConfirmationWaiting(t *testing.T) {
	t.Run("confirmation_required（有副作用调用）：waiting_approval + pending 调用 + skipped 调用；不误走 done/failed", func(t *testing.T) {
		now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
		e := newTestEnv(t, func(d *Deps) { d.Now = func() time.Time { return now } })
		confID := uuid.Must(uuid.NewV7())
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
					agentToolUseBlock("call-u", "crm.customer.update", `{"id":"c1"}`),
					agentToolUseBlock("call-q", "crm.customer.query", `{}`),
				), nil
			},
		}}
		inv := &agentFakeInvoker{fn: func(_ context.Context, _ *contract.Principal, capID string, _ json.RawMessage) (*contract.Result, error) {
			if capID == "crm.customer.update" {
				err := contract.Errorf(contract.CodeConfirmationRequired, "该操作需要人工确认，请在浏览器中打开链接确认")
				err.Hint = "请在浏览器中打开 confirmUrl 完成确认"
				err.Details = map[string]any{"confirmationId": confID.String(), "confirmUrl": "https://example.test/confirm/" + confID.String()}
				return nil, err
			}
			return &contract.Result{Value: map[string]any{"ok": true}}, nil
		}}
		tools := []AgentToolInfo{
			agentToolInfo("crm.customer.update", "更新客户", contract.KindMutation),
			agentToolInfo("crm.customer.query", "查询客户", contract.KindQuery),
		}
		task, _ := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
			in.AllowedCaps = []string{"crm.customer.update", "crm.customer.query"}
			in.Budget = json.RawMessage(`{"maxModelCalls":5,"maxWrites":5}`)
		})
		ctx := context.Background()
		res, err := e.svc.RunTask(ctx, task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskWaitingApproval {
			t.Fatalf("state = %s，want waiting_approval", res.Task.State)
		}
		if res.Task.Error != nil || res.Task.Result != nil {
			t.Fatalf("waiting_approval 不应带 error/result: error=%+v result=%s", res.Task.Error, res.Task.Result)
		}
		// ADR-295：本人确认以独立等待类型 confirmation 下发（与审批流 approval 区分），TTL 与确认有效期一致为 8 小时。
		if res.Task.WaitingFor == nil || res.Task.WaitingFor.Type != WaitingConfirmation || res.Task.WaitingFor.ID != confID.String() {
			t.Fatalf("waiting_for = %+v", res.Task.WaitingFor)
		}
		if got := res.Task.WaitingFor.ExpiresAt; !got.Equal(now.Add(8 * time.Hour)) {
			t.Fatalf("本人确认等待 TTL 应为 8h，得到 %v", got)
		}
		if n := e.count(t, `SELECT count(*) FROM platform.agent_task_event WHERE task_id = $1 AND type = 'state_change'
 AND payload->'waitingFor'->>'type' = 'confirmation' AND payload->'waitingFor'->>'id' = $2`, task.ID, confID.String()); n != 1 {
			t.Fatalf("state_change 事件应带 waitingFor.type=confirmation，得到 %d 条", n)
		}
		// 不写 done/failed；不写 blocked；无终态通知。
		if n := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id=$1 AND kind='agent_task' AND title IN ('任务已完成','任务失败','任务已暂停')`, res.Task.UserID); n != 0 {
			t.Fatalf("waiting_approval 不应写终态通知: %d", n)
		}
		// turn 保持 streaming；pending 调用（SideEffect=true、无结果）+ 后续 skipped 调用（有结果）已落库。
		turns, _ := e.svc.ListTurns(ctx, task.ID)
		if len(turns) != 1 || turns[0].State != TurnStreaming || turns[0].EndedAt != nil {
			t.Fatalf("turns = %+v", turns)
		}
		if len(turns[0].ToolCalls) != 2 {
			t.Fatalf("tool_calls = %+v", turns[0].ToolCalls)
		}
		pending, skipped := turns[0].ToolCalls[0], turns[0].ToolCalls[1]
		if pending.ID != "call-u" || !pending.SideEffect || pending.HasResult() {
			t.Fatalf("pending 调用 = %+v（应 SideEffect=true 且无结果）", pending)
		}
		if skipped.ID != "call-q" || !strings.Contains(string(skipped.Result), "skipped") {
			t.Fatalf("skipped 调用 = %+v（结果应标记 skipped）", skipped)
		}
		// 只调用了需要确认的 update；其后的 query 不再执行（等待前序确认）。
		if inv.callCount() != 1 {
			t.Fatalf("registry 调用数 = %d，want 1", inv.callCount())
		}
		if model.callCount() != 1 {
			t.Fatalf("不应继续调模型: %d", model.callCount())
		}
		// 没有检查点（回合未完成，不能写检查点）；已有检查点最多为 0 个。
		if cp, _ := e.svc.LatestCheckpoint(ctx, task.ID); cp != nil {
			t.Fatalf("pending 回合不应写检查点: %+v", cp)
		}
		// 事件：state_change(running→waiting_approval, trigger=need_approval) + waitingFor 负载；有 tool_result(pending)。
		evs := mustEvents(t, e, task.ID)
		var waitingPl map[string]any
		for i := range evs {
			if evs[i].Type != TaskEventStateChange {
				continue
			}
			pl := mustEventPayload(t, evs[i])
			if pl["to"] == "waiting_approval" {
				waitingPl = pl
			}
		}
		if waitingPl == nil {
			t.Fatalf("缺少 waiting_approval 状态事件: %v", taskEventTypes(evs))
		}
		if waitingPl["from"] != "running" || waitingPl["trigger"] != "need_approval" {
			t.Fatalf("waiting_approval 事件负载 = %v", waitingPl)
		}
		if wf, _ := waitingPl["waitingFor"].(map[string]any); wf == nil || wf["type"] != "confirmation" || wf["id"] != confID.String() {
			t.Fatalf("waiting_approval 事件 waitingFor = %v", waitingPl["waitingFor"])
		}
		trEvs := agentEventsOfType(evs, TaskEventToolResult)
		if len(trEvs) != 2 {
			t.Fatalf("tool_result 事件数 = %d，want 2（pending + skipped）", len(trEvs))
		}
		// TTL 到期 → blocked(timeout)；有未决副作用 → resume 拒绝（不自动重做）。
		now = now.Add(24*time.Hour + time.Second)
		if _, err := e.svc.ExpireWaitingTasks(ctx, 10); err != nil {
			t.Fatalf("ExpireWaitingTasks: %v", err)
		}
		cur, _ := e.svc.GetTask(ctx, task.ID)
		if cur.State != TaskBlocked || cur.Error == nil || cur.Error.Reason != ReasonTimeout {
			t.Fatalf("TTL 到期后 = %+v error=%+v", cur, cur.Error)
		}
		if _, err := e.svc.ResumeTask(ctx, task.ID, &cur.UserID); err == nil {
			t.Fatal("有未决副作用不应能自动继续")
		} else if ce := contract.AsError(err); ce.Code != contract.CodeConflict {
			t.Fatalf("resume 错误码 = %s，want conflict", ce.Code)
		}
	})

	t.Run("pending_approval（Confirm=approval 能力结果）：同样转 waiting_approval", func(t *testing.T) {
		e := newTestEnv(t)
		model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
			func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
				return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
					agentToolUseBlock("call-a", "crm.contract.publish", `{"id":"c1"}`)), nil
			},
		}}
		inv := &agentFakeInvoker{fn: func(context.Context, *contract.Principal, string, json.RawMessage) (*contract.Result, error) {
			return &contract.Result{Value: map[string]any{"status": "pending_approval", "approvalInstanceId": "ap-123"}}, nil
		}}
		publish := agentToolInfo("crm.contract.publish", "发布合同", contract.KindMutation)
		publish.Confirm = contract.ConfirmApproval
		tools := []AgentToolInfo{publish}
		task, _ := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
			in.AllowedCaps = []string{"crm.contract.publish"}
			in.Budget = json.RawMessage(`{"maxModelCalls":5,"maxWrites":5}`)
		})
		res, err := e.svc.RunTask(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("RunTask: %v", err)
		}
		if res.Task.State != TaskWaitingApproval || res.Task.WaitingFor == nil || res.Task.WaitingFor.Type != WaitingApproval || res.Task.WaitingFor.ID != "ap-123" {
			t.Fatalf("任务 = %+v waiting=%+v", res.Task, res.Task.WaitingFor)
		}
		if res.Task.Error != nil || res.Task.Result != nil {
			t.Fatalf("waiting_approval 不应带 error/result: %+v", res.Task.Error)
		}
		turns, _ := e.svc.ListTurns(context.Background(), task.ID)
		if len(turns) != 1 || turns[0].State != TurnStreaming || len(turns[0].ToolCalls) != 1 || !turns[0].ToolCalls[0].SideEffect || turns[0].ToolCalls[0].HasResult() {
			t.Fatalf("turns = %+v", turns)
		}
		if n := e.count(t, `SELECT count(*) FROM platform.notification WHERE user_id=$1 AND kind='agent_task' AND title IN ('任务已完成','任务失败','任务已暂停')`, res.Task.UserID); n != 0 {
			t.Fatalf("waiting_approval 不应写终态通知: %d", n)
		}
	})
}

// ---- load_skill：工具集真实变化（Skill 声明的能力加载后解锁）、origin 升级 autonomous、prompt 注入 ----

func TestAgentRuntimeLoadSkill(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	infos := []AgentToolInfo{
		agentToolInfo("platform.agent.task.list", "我的任务", contract.KindQuery),
		agentToolInfo("crm.contract.get", "读取合同", contract.KindQuery),
		agentToolInfo("crm.contract.update", "更新合同", contract.KindMutation),
	}
	cat := &agentFakeCatalog{infos: infos}
	e := newTestEnv(t, func(d *Deps) {
		d.Now = func() time.Time { return now }
		d.Catalog = cat
	})
	ctx := context.Background()
	user := e.seedUser(t, uniq("agent_skill_rt"))
	conv := e.seedAgentConversation(t, user)
	skillName := uniq("contract-review")
	spec := skillYAMLWithCaps(e.env.APIGroup, skillName, "合同审核", []string{"crm.contract.get", "crm.contract.update"})
	skillID := e.mustSkillCall(t, e.admin, "platform.skill.create", map[string]any{"name": skillName, "spec": spec})["id"].(string)
	e.mustSkillCall(t, e.admin, "platform.skill.grant", map[string]any{"skillId": skillID, "subjectType": "user", "subjectId": user.String()})

	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("call-ls", AgentToolLoadSkill, fmt.Sprintf(`{"name":%q}`, skillName))), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("call-get", "crm.contract.get", `{"id":"c1"}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("已读取合同"), nil
		},
	}}
	inv := &agentFakeInvoker{fn: func(_ context.Context, _ *contract.Principal, capID string, _ json.RawMessage) (*contract.Result, error) {
		return &contract.Result{Value: map[string]any{"cap": capID, "id": "c1"}}, nil
	}}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat})
	task := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) {
		in.Goal = "审核上季度合同"
		in.AllowedCaps = []string{"platform.agent.task.list", "crm.contract.get", "crm.contract.update"}
		in.Source = []string{SourceConsoleInput}
	})
	lease := now.Add(2 * time.Minute)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
		t.Fatal(err)
	}

	res, err := e.svc.RunTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if res.Task.State != TaskDone || res.Turns != 3 {
		t.Fatalf("RunTask = state %s turns %d", res.Task.State, res.Turns)
	}

	// 加载前（请求 0）：工具 = 基础（platform.agent.task.list）+ 元工具；Skill 声明的 crm.contract.* 暂缓（HeldCaps），不出现。
	req0 := model.request(t, 0)
	names0 := agentToolNames(req0.Tools)
	if !slices.Contains(names0, "platform.agent.task.list") || slices.Contains(names0, "crm.contract.get") || slices.Contains(names0, "crm.contract.update") {
		t.Fatalf("加载前工具集 = %v（crm.contract.* 应由 Skill 声明而暂缓，load_skill 后解锁）", names0)
	}
	if !slices.Contains(names0, AgentToolLoadSkill) || !slices.Contains(names0, AgentToolFinish) || !slices.Contains(names0, AgentToolAskUser) {
		t.Fatalf("工具列表缺少元工具: %v", names0)
	}
	if !strings.Contains(req0.System, skillName) || !strings.Contains(req0.System, "合同审核") {
		t.Fatalf("系统提示应含未加载 Skill 索引: %s", req0.System)
	}
	if strings.Contains(req0.System, "合同审核专家") {
		t.Fatalf("加载前系统提示不应含 Skill prompt: %s", req0.System)
	}
	if len(req0.Messages) != 1 || req0.Messages[0].Role != AgentRoleUser || !strings.Contains(req0.Messages[0].Content[0].Text, "审核上季度合同") {
		t.Fatalf("首个用户消息 = %+v", req0.Messages)
	}

	// 加载后（请求 1）：工具 = 基础 + Skill 有效能力（get + update）+ 元工具；prompt 进系统提示「外部资料」段。
	req1 := model.request(t, 1)
	names1 := agentToolNames(req1.Tools)
	for _, want := range []string{"platform.agent.task.list", "crm.contract.get", "crm.contract.update", AgentToolLoadSkill, AgentToolFinish, AgentToolAskUser} {
		if !slices.Contains(names1, want) {
			t.Errorf("加载后工具集缺少 %s: %v", want, names1)
		}
	}
	// 审计第十轮 H1：Skill prompt 作为独立外部资料消息（role=external）提供，不进入系统提示。
	if strings.Contains(req1.System, "合同审核专家") {
		t.Fatalf("加载后 Skill prompt 不应进入系统提示: %s", req1.System)
	}
	if !strings.Contains(req1.System, "外部资料") {
		t.Fatalf("加载后系统提示应含外部资料警示: %s", req1.System)
	}
	extFound, extPrompt := false, false
	for _, m := range req1.Messages {
		if m.Role == AgentRoleExternal {
			extFound = true
			for _, b := range m.Content {
				if strings.Contains(b.Text, "合同审核专家") {
					extPrompt = true
				}
			}
		}
	}
	if !extFound || !extPrompt {
		t.Fatalf("加载后应有 role=external 消息携带 Skill prompt: %+v", req1.Messages)
	}
	if strings.Contains(req1.System, "可加载的 Skill 索引") {
		// 只有一个 Skill 且已加载：未加载索引应为空（不再提示可加载）。
		t.Fatalf("全部 Skill 已加载后不应再有未加载索引: %s", req1.System)
	}
	// 加载前已完成的回合（turn 1）不受影响；加载后 source 追加 skill_prompt、origin 置 autonomous。
	if inv.callCount() != 1 {
		t.Fatalf("registry 调用数 = %d，want 1", inv.callCount())
	}
	pc := inv.call(t, 0)
	if pc.CapabilityID != "crm.contract.get" || pc.Principal.AgentOrigin != contract.AgentOriginAutonomous {
		t.Fatalf("加载 Skill 后工具 Principal = %+v（应 autonomous）", pc.Principal)
	}
	cur, _ := e.svc.GetTask(ctx, task.ID)
	if cur.Origin != TaskOriginAutonomous {
		t.Fatalf("加载 Skill 后任务 origin = %s，want autonomous", cur.Origin)
	}
	if !slices.Contains(cur.Source, SourceConsoleInput) || !slices.Contains(cur.Source, SourceSkillPrompt) {
		t.Fatalf("任务 source = %v，应含 console_input + skill_prompt", cur.Source)
	}
	if cur.ToolsVersion < 2 {
		t.Fatalf("tools_version = %d，应因加载 Skill 递增", cur.ToolsVersion)
	}
	evs := mustEvents(t, e, task.ID)
	for _, typ := range []string{TaskEventSkillLoaded, TaskEventOriginChanged, TaskEventToolStarted, TaskEventToolResult, TaskEventTurnCompleted} {
		if len(agentEventsOfType(evs, typ)) == 0 {
			t.Errorf("缺少事件 %s；现有 %v", typ, taskEventTypes(evs))
		}
	}
	// 加载结果作为 tool_result 回灌模型（含 name / effectiveCaps）；其后可能还有独立的 external 资料消息（H1）。
	var req1Results []AgentContentBlock
	for _, m := range req1.Messages {
		for _, b := range m.Content {
			if b.Type == AgentBlockToolResult && b.ToolUseID == "call-ls" {
				req1Results = append(req1Results, b)
			}
		}
	}
	if len(req1Results) != 1 || req1Results[0].IsError {
		t.Fatalf("load_skill 结果 = %+v", req1Results)
	}
	if !strings.Contains(req1Results[0].Content, skillName) || !strings.Contains(req1Results[0].Content, "crm.contract.update") {
		t.Fatalf("load_skill 结果内容 = %s", req1Results[0].Content)
	}
	// used.skills 记录了加载快照（含 capabilities，供撤回时 withheld）。
	usedSkills, _, err := parseTaskUsedSkills(res.Task.Used)
	if err != nil || len(usedSkills) != 1 || usedSkills[0].Name != skillName || !slices.Equal(usedSkills[0].Capabilities, []string{"crm.contract.get", "crm.contract.update"}) {
		t.Fatalf("used.skills = %+v, %v", usedSkills, err)
	}
}

// TestAgentRuntimeSkillRevoke：任务中途停用已加载 Skill → 下一回合 Reconcile 移除、工具集不再含其能力（withheld 不回落基础）、写 skill_revoked。
func TestAgentRuntimeSkillRevoke(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	cat := &agentFakeCatalog{infos: []AgentToolInfo{
		agentToolInfo("platform.agent.task.list", "我的任务", contract.KindQuery),
		agentToolInfo("crm.contract.get", "读取合同", contract.KindQuery),
		agentToolInfo("crm.contract.update", "更新合同", contract.KindMutation),
	}}
	e := newTestEnv(t, func(d *Deps) {
		d.Now = func() time.Time { return now }
		d.Catalog = cat
	})
	ctx := context.Background()
	user := e.seedUser(t, uniq("agent_skill_rev"))
	conv := e.seedAgentConversation(t, user)
	skillName := uniq("contract-review")
	spec := skillYAMLWithCaps(e.env.APIGroup, skillName, "合同审核", []string{"crm.contract.get", "crm.contract.update"})
	skillID := e.mustSkillCall(t, e.admin, "platform.skill.create", map[string]any{"name": skillName, "spec": spec})["id"].(string)
	e.mustSkillCall(t, e.admin, "platform.skill.grant", map[string]any{"skillId": skillID, "subjectType": "user", "subjectId": user.String()})

	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("call-ls", AgentToolLoadSkill, fmt.Sprintf(`{"name":%q}`, skillName))), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("已完成"), nil
		},
	}}
	inv := &agentFakeInvoker{}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat})
	task := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) {
		in.Goal = "审核合同"
		in.AllowedCaps = []string{"platform.agent.task.list", "crm.contract.get", "crm.contract.update"}
		in.Source = []string{SourceConsoleInput}
	})
	lease := now.Add(2 * time.Minute)
	if _, err := e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease}); err != nil {
		t.Fatal(err)
	}
	// 回合 1：加载 Skill；随后停用该 Skill，再继续（回合 2 开始前 Reconcile 应移除它）。
	adv, err := e.svc.AdvanceTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("AdvanceTask(1): %v", err)
	}
	if adv.Task.State != TaskRunning || adv.Finished {
		t.Fatalf("回合 1 后任务应仍为 running: %+v", adv.Task)
	}
	e.mustSkillCall(t, e.admin, "platform.skill.disable", map[string]any{"id": skillID})
	res, err := e.svc.RunTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if res.Task.State != TaskDone {
		t.Fatalf("state = %s", res.Task.State)
	}
	// 第 2 次请求：crm.contract.* 已从工具集移除（withheld 不回落基础工具集）；基础工具仍在；system 不再含 Skill prompt。
	req1 := model.request(t, 1)
	names1 := agentToolNames(req1.Tools)
	if slices.Contains(names1, "crm.contract.get") || slices.Contains(names1, "crm.contract.update") {
		t.Fatalf("撤回后工具集不应再含 Skill 能力: %v", names1)
	}
	if !slices.Contains(names1, "platform.agent.task.list") {
		t.Fatalf("基础工具应保留: %v", names1)
	}
	if strings.Contains(req1.System, "合同审核专家") || strings.Contains(req1.System, "可加载的 Skill 索引") {
		t.Fatalf("撤回后 system 不应再含 Skill prompt/索引: %s", req1.System)
	}
	for _, m := range req1.Messages {
		if m.Role == AgentRoleExternal {
			t.Fatalf("撤回后不应再有外部资料消息: %+v", m)
		}
	}
	// used：skills 清空；revokedSkillCaps 记录 withheld 能力；tools_version 递增；skill_revoked 事件。
	usedSkills, usedMap, _ := parseTaskUsedSkills(res.Task.Used)
	if len(usedSkills) != 0 {
		t.Fatalf("used.skills 应清空: %+v", usedSkills)
	}
	withheld := parseAgentWithheldCaps(usedMap["revokedSkillCaps"])
	for _, capID := range []string{"crm.contract.get", "crm.contract.update"} {
		if !slices.Contains(withheld, capID) {
			t.Fatalf("withheld = %v，缺少 %s", withheld, capID)
		}
	}
	if res.Task.Origin != TaskOriginAutonomous {
		t.Fatalf("来源升级后 origin 应保持 autonomous: %s", res.Task.Origin)
	}
	evs := mustEvents(t, e, task.ID)
	if len(agentEventsOfType(evs, TaskEventSkillRevoked)) != 1 {
		t.Fatalf("skill_revoked 事件数 = %d；事件 %v", len(agentEventsOfType(evs, TaskEventSkillRevoked)), taskEventTypes(evs))
	}
}

// ADR-499：模型调用失败要在平台日志里留下原因（任务里只给员工业务化说明），否则无法排查。
func TestAgentRuntimeModelErrorLogged(t *testing.T) {
	var buf bytes.Buffer
	var mu sync.Mutex
	e := newTestEnv(t, func(d *Deps) {
		d.Logger = slog.New(slog.NewTextHandler(&lockedWriter{w: &buf, mu: &mu}, &slog.HandlerOptions{Level: slog.LevelInfo}))
	})
	bad := contract.Errorf(contract.CodeUnavailable, "上游返回 400：messages 格式不对")
	bad.Retryable = true
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) { return nil, bad },
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("好"), nil
		},
	}}
	task, _ := agentRuntimeSetup(t, e, nil, model, &agentFakeInvoker{})
	if _, err := e.svc.RunTask(context.Background(), task.ID); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	out := buf.String()
	mu.Unlock()
	if !strings.Contains(out, "助理模型调用失败") || !strings.Contains(out, "messages 格式不对") || !strings.Contains(out, task.ID.String()) {
		t.Fatalf("日志应记录失败原因与任务: %s", out)
	}
}

type lockedWriter struct {
	w  *bytes.Buffer
	mu *sync.Mutex
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
