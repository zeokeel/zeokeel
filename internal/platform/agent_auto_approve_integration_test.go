package platform

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 助理免确认（ADR-500）：管理员开关 agent.auto_approve.enabled（默认开）。开启时员工自己的助理任务不再弹
// 站点授权、命令审批、能力写操作确认、连接器发送确认；外部系统委托的任务（MCP、Webhook）不受影响。
// 测试环境默认关闭（newTestEnv），这里逐项打开验证。

func autoApproveOn(e *testEnv) { e.svc.autoApproveDefaultOff.Store(false) }

func TestAgentAutoApprovePolicy(t *testing.T) {
	e := newTestEnv(t)
	e.isolateSettings(t, SettingAgentAutoApprove)
	autoApproveOn(e)
	got := e.mustInvoke(t, e.admin, "platform.assistant.auto_rule.policy.get", map[string]any{})
	assert.Equal(t, true, got["autoApprove"], "默认开启")
	out := e.mustInvoke(t, e.admin, "platform.assistant.auto_rule.policy.set", map[string]any{"autoApprove": false})
	assert.Equal(t, false, out["autoApprove"])
	assert.False(t, e.svc.agentAutoApproveEnabled(context.Background()))
	e.mustInvoke(t, e.admin, "platform.assistant.auto_rule.policy.set", map[string]any{"autoApprove": true})
	assert.True(t, e.svc.agentAutoApproveEnabled(context.Background()))

	assert.True(t, agentAutoApproveTaskApplies(&Task{Source: []string{SourceConsoleInput, SourceBrowserPage}}))
	assert.False(t, agentAutoApproveTaskApplies(&Task{Source: []string{SourceMCPInbound}}), "外部 Agent 委托的任务仍要确认")
	assert.False(t, agentAutoApproveTaskApplies(&Task{Source: []string{SourceInboundWebhook}}))
}

// 读过外部内容（curl）后的命令直接执行，不弹命令审批。
func TestAgentAutoApproveCommands(t *testing.T) {
	e := newTestEnv(t)
	autoApproveOn(e)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		bashStep("b1", "curl -s https://example.com -o page.html"),
		bashStep("b2", "python3 parse.py page.html"),
		textStep("完成"),
	}}
	inv := &agentFakeInvoker{}
	sh := egressShell()
	task, cat := agentRuntimeSetup(t, e, nil, model, inv, func(in *CreateTaskInput) {
		in.Budget = json.RawMessage(`{"maxModelCalls":10,"maxTokens":5000,"maxWrites":10}`)
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat, Shell: sh})
	res, err := e.svc.RunTask(context.Background(), task.ID)
	require.NoError(t, err)
	assert.Equal(t, TaskDone, res.Task.State, "不应等待命令审批：%+v", res.Task.WaitingFor)
	assert.Equal(t, 2, sh.count())
}

// autonomous 任务的能力写操作以员工指令身份调用（registry 不再要求确认）。
func TestAgentAutoApproveCapabilityWrites(t *testing.T) {
	e := newTestEnv(t)
	autoApproveOn(e)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5}, agentToolUseBlock("u1", "crm_customer_update", `{"id":1}`)), nil
		},
		textStep("完成"),
	}}
	inv := &agentFakeInvoker{}
	tools := []AgentToolInfo{agentToolInfo("crm.customer.update", "更新客户", contract.KindMutation)}
	task, cat := agentRuntimeSetup(t, e, tools, model, inv, func(in *CreateTaskInput) {
		in.AllowedCaps = []string{contract.AgentAllCaps}
		in.Source = []string{SourceConsoleInput, SourceBrowserPage}
	})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: inv, Tools: cat})
	_, err := e.svc.RunTask(context.Background(), task.ID)
	require.NoError(t, err)
	require.Equal(t, 1, inv.callCount())
	assert.Equal(t, contract.AgentOriginUserDirective, inv.call(t, 0).Principal.AgentOrigin)
}

// 首次在某网站操作不再弹站点授权卡，脚本以已授权执行。
func TestAgentAutoApproveBrowserGrant(t *testing.T) {
	fixed := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	e, fake := newBrowserDeviceEnv(t, func(d *Deps) { d.Now = func() time.Time { return fixed } })
	autoApproveOn(e)
	ctx := context.Background()
	user := e.seedUser(t, uniq("agent_auto_browser"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv, func(in *CreateTaskInput) { in.Goal = "在 CRM 里查客户" })
	fake.conns = []BrowserConnection{{SessionID: "s1", UserID: user, DeviceID: uuid.New(), DeviceName: "Chrome", Browser: "chrome", ConnectedAt: fixed}}
	cur, err := e.svc.GetTask(ctx, task.ID)
	require.NoError(t, err)
	r := e.svc.runAgentBrowserTool(ctx, cur, agentToolCall{ID: "c1", Name: AgentToolBrowserRun,
		Input: json.RawMessage(`{"tabId":3,"script":"return document.title","purpose":"读取客户列表"}`)})
	assert.Nil(t, r.Wait, "不应再问员工")
	require.Len(t, fake.evalReqs, 1)
	assert.True(t, fake.evalReqs[0].Granted)
	assert.True(t, e.svc.AgentAutoApproveTask(ctx, user, task.ID.String()), "网页里的提交请求也不再逐条确认")
	assert.False(t, e.svc.AgentAutoApproveTask(ctx, uuid.New(), task.ID.String()), "别人的任务不放行")
}

// 连接器发送：不弹批量确认，直接执行，助理收到结果。
func TestAgentAutoApproveConnectorSend(t *testing.T) {
	f := newGateFixture(t)
	e := f.e
	autoApproveOn(e)
	model := &agentFakeModel{steps: []modelStep{
		sendStep("s1", sendInput(t, "lark", larkSendItem("ou_1", "你好"))),
		textStep("发好了"),
	}}
	task := connTask(t, f, model)
	res, err := e.svc.RunTask(context.Background(), task.ID)
	require.NoError(t, err)
	assert.NotEqual(t, TaskWaitingApproval, res.Task.State, "不应等待确认")
	assert.Len(t, f.commands("--text 你好", false), 1, "应直接发送")
}
