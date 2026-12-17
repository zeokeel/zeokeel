package registry

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func agentPrincipal(allowed []string, origin string) *contract.Principal {
	return &contract.Principal{
		UserID: uuid.MustParse("01930000-0000-7000-8000-0000000000a1"), ClientID: "agent:task-1",
		Channel: contract.ChannelAgent, AllowedCaps: allowed, AgentOrigin: origin,
	}
}

// ChannelAgent 第 ①′ 步：allowedCaps 是任务卡范围，不在集合内按「能力不存在」处理（不是 forbidden），
// 且只在界面暴露的能力对 Agent 同样视为不存在（第 10.1.1、20.4.2 节）。
func TestChannelAgentAllowedCaps(t *testing.T) {
	uiOnly := platformSpec("platform.secret.ui", contract.KindQuery, 0)
	uiOnly.Expose = contract.Exposure{UI: true}
	uiOnly.Tier = contract.TierHidden
	query := querySpec("crm", "crm.opportunity.query")
	create := mutationSpec("crm", "crm.opportunity.create", contract.VerbCreate)
	e := newEnv(t, []contract.CapabilitySpec{uiOnly}, AppCapabilities{App: "crm", SnapshotNo: 1, Specs: []contract.CapabilitySpec{query, create}})
	ctx := context.Background()

	// allowedCaps 只含 query：query 可调用，create 按不存在处理。
	p := agentPrincipal([]string{"crm.opportunity.query"}, contract.AgentOriginUserDirective)
	if _, err := e.reg.Invoke(ctx, p, "crm.opportunity.query", nil); err != nil {
		t.Fatalf("allowedCaps 内的查询应可调用: %v", err)
	}
	ce := wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.create", nil)), contract.CodeNotFound)
	if ce.Details["reason"] != ReasonCapabilityNotFound {
		t.Fatalf("allowedCaps 外应返回 capability_not_found: %v", ce.Details)
	}
	// 只在界面暴露的能力对 ChannelAgent 不可见（即使写进 allowedCaps）。
	p2 := agentPrincipal([]string{"platform.secret.ui"}, contract.AgentOriginUserDirective)
	ce = wantCode(t, err2(e.reg.Invoke(ctx, p2, "platform.secret.ui", nil)), contract.CodeNotFound)
	if ce.Details["reason"] != ReasonCapabilityNotFound {
		t.Fatalf("UI-only 能力应返回 capability_not_found: %v", ce.Details)
	}
	// allowedCaps 为空/nil：不允许任何能力。
	p3 := agentPrincipal(nil, contract.AgentOriginUserDirective)
	wantCode(t, err2(e.reg.Invoke(ctx, p3, "crm.opportunity.query", nil)), contract.CodeNotFound)

	// 审计字段使用 channel=agent、client_id=agent:<task_id>（调用日志记录 Principal 的通道与客户端）。
	if len(e.log.entries) == 0 {
		t.Fatal("应写入调用日志")
	}
	last := e.log.entries[len(e.log.entries)-1]
	if last.Channel != contract.ChannelAgent {
		t.Fatalf("call_log.channel = %q，want agent", last.Channel)
	}
}

// ChannelAgent 的确认规则（第 20.4.5 节）：user_directive + none + low + 非 delete 免确认；
// 其余（autonomous、高风险、delete、human）一律确认；approval 仍走审批实例。
func TestChannelAgentNeedsConfirmation(t *testing.T) {
	query := &Capability{ID: "crm.opportunity.query", App: "crm", Kind: contract.KindQuery, Verb: contract.VerbQuery, Risk: contract.RiskLow, Confirm: contract.ConfirmNone}
	create := &Capability{ID: "crm.opportunity.create", App: "crm", Kind: contract.KindMutation, Verb: contract.VerbCreate, Risk: contract.RiskLow, Confirm: contract.ConfirmNone}
	del := &Capability{ID: "crm.opportunity.delete", App: "crm", Kind: contract.KindMutation, Verb: contract.VerbDelete, Risk: contract.RiskMedium, Confirm: contract.ConfirmNone}
	high := &Capability{ID: "crm.opportunity.close", App: "crm", Kind: contract.KindMutation, Verb: contract.VerbAction, Risk: contract.RiskHigh, Confirm: contract.ConfirmNone}
	human := &Capability{ID: "crm.opportunity.export", App: "crm", Kind: contract.KindMutation, Verb: contract.VerbExport, Risk: contract.RiskLow, Confirm: contract.ConfirmHuman}
	approval := &Capability{ID: "crm.opportunity.discount", App: "crm", Kind: contract.KindMutation, Verb: contract.VerbAction, Risk: contract.RiskHigh, Confirm: contract.ConfirmApproval}
	extWrite := &Capability{ID: "platform.ext.fake.ping", Kind: contract.KindMutation, Verb: contract.VerbAction, Risk: contract.RiskMedium, Confirm: contract.ConfirmNone}
	extQuery := &Capability{ID: "platform.ext.fake.echo", Kind: contract.KindQuery, Verb: contract.VerbQuery, Risk: contract.RiskLow, Confirm: contract.ConfirmNone}

	dir := agentPrincipal(nil, contract.AgentOriginUserDirective)
	auto := agentPrincipal(nil, contract.AgentOriginAutonomous)
	empty := agentPrincipal(nil, "")

	cases := []struct {
		name  string
		c     *Capability
		p     *contract.Principal
		stage MCPStage
		want  bool
	}{
		{"user_directive 查询免确认", query, dir, StageWrite, false},
		{"user_directive 低风险创建免确认", create, dir, StageWrite, false},
		{"user_directive 删除必须确认", del, dir, StageWrite, true},
		{"user_directive 高风险必须确认", high, dir, StageWrite, true},
		{"user_directive human 确认", human, dir, StageWrite, true},
		{"autonomous 低风险创建必须确认", create, auto, StageWrite, true},
		{"origin 为空按 autonomous", create, empty, StageWrite, true},
		{"approval 走审批实例，不额外确认", approval, dir, StageWrite, false},
		{"ext write_confirm 写操作确认", extWrite, dir, StageWriteConfirm, true},
		{"ext write_confirm 查询不确认", extQuery, dir, StageWriteConfirm, false},
		{"ext write 低风险创建免确认", extWrite, dir, StageWrite, false},
	}
	for _, tc := range cases {
		if got := NeedsConfirmationForPrincipal(tc.c, tc.p, tc.stage, false); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
	// 非 Agent 通道行为不变（UI 的普通创建不因 MCP stage 确认）。
	if NeedsConfirmationForPrincipal(create, &contract.Principal{Channel: contract.ChannelUI}, StageWriteConfirm, false) {
		t.Fatal("UI 普通应用能力不应因 MCP write_confirm 要求确认")
	}
}

// ChannelAgent 调用应用能力同样受第 20.4.2 节第 ① 轮约束：allowedCaps 只是范围上限，
// 还必须通过 mcp_grant + 应用 stage；只读不能写、tool_filter 不能放宽。
func TestChannelAgentAppStageAndGrant(t *testing.T) {
	query := querySpec("crm", "crm.opportunity.query")
	create := mutationSpec("crm", "crm.opportunity.create", contract.VerbCreate)
	e := newEnv(t, nil, AppCapabilities{App: "crm", SnapshotNo: 1, Specs: []contract.CapabilitySpec{query, create}})
	ctx := context.Background()
	p := agentPrincipal([]string{"crm.opportunity.query", "crm.opportunity.create"}, contract.AgentOriginUserDirective)
	uid := p.UserID

	// 应用只读 + grant 只读：查询可、写入 forbidden。
	e.apps.states["crm"] = AppState{Status: AppStatusActive, MCPStage: StageReadonly, TestEnvStatus: "ready", TestMCPStage: StageReadonly}
	e.apps.grants[grantKey(uid, "crm")] = GrantLimit{Stage: StageReadonly}
	if _, err := e.reg.Invoke(ctx, p, "crm.opportunity.query", nil); err != nil {
		t.Fatalf("只读查询应可调用: %v", err)
	}
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.create", nil)), contract.CodeForbidden)

	// 应用写入但显式 off 授权：即使 allowedCaps 含查询也不可调用。
	e.apps.states["crm"] = AppState{Status: AppStatusActive, MCPStage: StageWrite, TestEnvStatus: "ready", TestMCPStage: StageWrite}
	delete(e.apps.grants, grantKey(uid, "crm"))
	e.apps.defaultGrant = &GrantLimit{Stage: StageOff}
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.query", nil)), contract.CodeForbidden)

	// grant write + tool_filter deny 查询：后置过滤拒绝。
	e.apps.grants[grantKey(uid, "crm")] = GrantLimit{Stage: StageWrite, Deny: []string{"crm.opportunity.query"}}
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.query", nil)), contract.CodeForbidden)
	if _, err := e.reg.Invoke(ctx, p, "crm.opportunity.create", []byte(`{"name":"x"}`)); err != nil {
		t.Fatalf("未被 deny 的写入应可调用: %v", err)
	}
}
