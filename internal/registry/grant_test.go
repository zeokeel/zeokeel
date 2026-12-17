package registry

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 第 8.11.1 节、第 20.4.1 节：MCP 按人授权接入第 ② 步（仅外部通道）。

func TestGrantTarget(t *testing.T) {
	cases := []struct {
		c    *Capability
		want string
	}{
		{&Capability{ID: "crm.opportunity.query", App: "crm"}, "crm"},
		{&Capability{ID: "crm.opportunity.query", App: "crm", Env: contract.EnvTest}, "crm"},
		{&Capability{ID: "platform.ext.fake.echo"}, "ext:fake"},
		{&Capability{ID: "platform.ext.erp.get_issue"}, "ext:erp"},
		{&Capability{ID: "platform.user.me"}, ""},
		{&Capability{ID: "platform.extension.x"}, ""},
		{&Capability{ID: "platform.ext.fake"}, ""},
		{nil, ""},
	}
	for _, c := range cases {
		if got := GrantTarget(c.c); got != c.want {
			t.Errorf("GrantTarget(%+v) = %q，want %q", c.c, got, c.want)
		}
	}
}

// 三层生效 stage = min(应用 stage, 客户端策略 stage, grant 取最严)；grant 只约束外部通道。
func TestStep2GrantStage(t *testing.T) {
	e := stdEnv(t)
	p := mcpP("app:crm:write", "platform:admin")
	set := func(s MCPStage) { e.apps.grants[grantKey(userA, "crm")] = GrantLimit{Stage: s} }

	// 显式 off 授权：即使应用 stage 与客户端策略都是 write，MCP 也 forbidden（第 8.11.1 节）。
	e.apps.defaultGrant = &GrantLimit{Stage: StageOff}
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.query", nil)), contract.CodeForbidden)
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`))), contract.CodeForbidden)
	// 仅界面 / 流程不受按人授权约束（授权是 MCP 对外接入闸门）。
	if _, err := e.reg.Invoke(ctx, uiP(), "crm.opportunity.create", json.RawMessage(`{"name":"x"}`)); isCode(err, contract.CodeForbidden) {
		t.Fatalf("界面通道不应受 grant 约束：%v", err)
	}
	if _, err := e.reg.Invoke(ctx, wfP(userA, "crm"), "crm.opportunity.create", json.RawMessage(`{"name":"x"}`)); err != nil {
		t.Fatalf("流程通道：%v", err)
	}
	// 平台能力没有 grant 目标，不受影响。
	if _, err := e.reg.Invoke(ctx, p, "platform.user.me", nil); err != nil {
		t.Fatalf("平台能力不应受 grant 约束：%v", err)
	}

	// 显式授予 readonly：query 可调、mutation forbidden。
	set(StageReadonly)
	if _, err := e.reg.Invoke(ctx, p, "crm.opportunity.query", nil); err != nil {
		t.Fatalf("grant readonly 查询：%v", err)
	}
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`))), contract.CodeForbidden)

	// 客户端策略仍取较严者：应用 write + 客户端 write + grant readonly => readonly。
	set(StageWrite)
	e.apps.limit[p.ClientID] = StageReadonly
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`))), contract.CodeForbidden)
	e.apps.limit[p.ClientID] = StageWrite

	// grant write_confirm：mutation 需要人工确认。
	set(StageWriteConfirm)
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`))), contract.CodeConfirmationRequired)
	// grant write：mutation 直接执行。
	set(StageWrite)
	if _, err := e.reg.Invoke(ctx, p, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`)); err != nil {
		t.Fatalf("grant write：%v", err)
	}
	// 应用 stage 仍取较严者：应用 readonly + grant write => create forbidden。
	e.apps.states["crm"] = AppState{Status: AppStatusActive, MCPStage: StageReadonly}
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`))), contract.CodeForbidden)
	// 应用 off + grant write => forbidden。
	e.apps.states["crm"] = AppState{Status: AppStatusActive, MCPStage: StageOff}
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.query", nil)), contract.CodeForbidden)
	e.apps.states["crm"] = AppState{Status: AppStatusActive, MCPStage: StageWrite}

	// 开放 API 通道（ChannelAPI）同属外部通道，同样受 grant 约束（ADR-080）。
	api := apiP("app:crm:write")
	e.apps.grants[grantKey(userA, "crm")] = GrantLimit{Stage: StageReadonly}
	wantCode(t, err2(e.reg.Invoke(ctx, api, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`))), contract.CodeForbidden)
	if _, err := e.reg.Invoke(ctx, api, "crm.opportunity.query", nil); err != nil {
		t.Fatalf("API 渠道 grant readonly：%v", err)
	}
	e.apps.grants[grantKey(userA, "crm")] = GrantLimit{Stage: StageWrite}
	if _, err := e.reg.Invoke(ctx, api, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`)); err != nil {
		t.Fatalf("API 渠道 grant write：%v", err)
	}

	// 读取授权失败：不继续执行 handler，错误为 internal（不暴露细节）。
	e.apps.grantErr = errors.New("grants db down")
	ce := wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.query", nil)), contract.CodeInternal)
	if strings.Contains(ce.Message, "grants db down") || ce.TraceID == "" {
		t.Fatalf("内部错误不暴露细节且带 traceId：%+v", ce)
	}
}

// tool_filter 是 stage 之后的后置过滤：只能收窄，不能放宽 stage。
func TestStep2GrantToolFilter(t *testing.T) {
	e := stdEnv(t)
	p := mcpP("app:crm:write")
	set := func(g GrantLimit) { e.apps.grants[grantKey(userA, "crm")] = g }

	// deny 命中能力 ID：只禁止该能力。
	set(GrantLimit{Stage: StageWrite, Deny: []string{"crm.opportunity.create"}})
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`))), contract.CodeForbidden)
	if _, err := e.reg.Invoke(ctx, p, "crm.opportunity.query", nil); err != nil {
		t.Fatalf("deny 未命中的能力应可调用：%v", err)
	}
	// deny 命中 MCP 工具名（未在 DSL 改名的默认工具名）。
	set(GrantLimit{Stage: StageWrite, Deny: []string{"opportunity_query"}})
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.query", nil)), contract.CodeForbidden)
	if _, err := e.reg.Invoke(ctx, p, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`)); err != nil {
		t.Fatalf("未命中 deny 的写能力应可调用：%v", err)
	}
	// allow 白名单：只允许列出的能力；未列出者 forbidden。
	set(GrantLimit{Stage: StageWrite, Allow: []string{"crm.opportunity.query"}})
	if _, err := e.reg.Invoke(ctx, p, "crm.opportunity.query", nil); err != nil {
		t.Fatalf("allow 命中的能力应可调用：%v", err)
	}
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`))), contract.CodeForbidden)
	// allow 空列表（非 nil）表示全部不允许。
	set(GrantLimit{Stage: StageWrite, Allow: []string{}})
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.query", nil)), contract.CodeForbidden)
	// tool_filter 不能放宽 stage：readonly + allow 写能力仍 forbidden。
	set(GrantLimit{Stage: StageReadonly, Allow: []string{"crm.opportunity.create"}})
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`))), contract.CodeForbidden)
}

// ext:<prefix> 的 grant：对所有面向用户通道（MCP/API/UI/助手/流程）生效，防止 UI/助手绕过三层控制。
func TestStep2GrantExtService(t *testing.T) {
	echo := platformSpec("platform.ext.fake.echo", contract.KindQuery, 0)
	ping := platformSpec("platform.ext.fake.ping", contract.KindMutation, contract.RiskMedium)
	e := newEnv(t, []contract.CapabilitySpec{echo, ping},
		AppCapabilities{App: "crm", SnapshotNo: 1, Specs: []contract.CapabilitySpec{querySpec("crm", "crm.opportunity.query")}})
	p := mcpP("platform:admin")

	// 显式 off 授权 => MCP/API/UI 全部 forbidden（UI/助手不能绕过 ext 门禁）。
	e.apps.defaultGrant = &GrantLimit{Stage: StageOff}
	wantCode(t, err2(e.reg.Invoke(ctx, p, "platform.ext.fake.echo", nil)), contract.CodeForbidden)
	wantCode(t, err2(e.reg.Invoke(ctx, uiP(), "platform.ext.fake.echo", nil)), contract.CodeForbidden)
	wantCode(t, err2(e.reg.Invoke(ctx, apiP("platform:admin"), "platform.ext.fake.echo", nil)), contract.CodeForbidden)
	// 目标为 ext:fake（不是 fake），按前缀独立授权；授权后 UI 与 MCP 都可用。
	e.apps.grants[grantKey(userA, "ext:fake")] = GrantLimit{Stage: StageReadonly}
	if _, err := e.reg.Invoke(ctx, p, "platform.ext.fake.echo", nil); err != nil {
		t.Fatalf("ext grant readonly：%v", err)
	}
	if _, err := e.reg.Invoke(ctx, uiP(), "platform.ext.fake.echo", nil); err != nil {
		t.Fatalf("UI 授权后调用外部服务：%v", err)
	}
	wantCode(t, err2(e.reg.Invoke(ctx, p, "platform.ext.fake.ping", json.RawMessage(`{"name":"x"}`))), contract.CodeForbidden)
	// 其他外部服务（不同前缀）不共享授权。
	echo2 := platformSpec("platform.ext.other.echo", contract.KindQuery, 0)
	if err := e.reg.SetPlatform([]contract.CapabilitySpec{echo, ping, echo2}); err != nil {
		t.Fatal(err)
	}
	wantCode(t, err2(e.reg.Invoke(ctx, p, "platform.ext.other.echo", nil)), contract.CodeForbidden)

	// grant write + tool_filter（外部工具键 / MCP 工具名 / 能力 ID 均可匹配）。
	e.apps.grants[grantKey(userA, "ext:fake")] = GrantLimit{Stage: StageWrite, Deny: []string{"echo"}}
	wantCode(t, err2(e.reg.Invoke(ctx, p, "platform.ext.fake.echo", nil)), contract.CodeForbidden)
	if _, err := e.reg.Invoke(ctx, p, "platform.ext.fake.ping", json.RawMessage(`{"name":"x"}`)); err != nil {
		t.Fatalf("deny 未命中的外部工具应可调用：%v", err)
	}
	e.apps.grants[grantKey(userA, "ext:fake")] = GrantLimit{Stage: StageWrite, Deny: []string{"ext_fake_echo"}}
	wantCode(t, err2(e.reg.Invoke(ctx, p, "platform.ext.fake.echo", nil)), contract.CodeForbidden)
	e.apps.grants[grantKey(userA, "ext:fake")] = GrantLimit{Stage: StageWrite, Deny: []string{"platform.ext.fake.echo"}}
	wantCode(t, err2(e.reg.Invoke(ctx, p, "platform.ext.fake.echo", nil)), contract.CodeForbidden)

	// API 通道同样受 ext grant 约束。
	api := apiP("platform:admin")
	wantCode(t, err2(e.reg.Invoke(ctx, api, "platform.ext.fake.echo", nil)), contract.CodeForbidden)
}

// tool_filter 的条目也匹配 DSL mcp.names 改名的 MCP 工具名（快照 toolName → 能力 ID 映射，不靠字符串拆分）。
func TestStep2GrantToolFilterCustomToolName(t *testing.T) {
	e := newEnv(t, nil, AppCapabilities{App: "crm", SnapshotNo: 1,
		Specs:     []contract.CapabilitySpec{querySpec("crm", "crm.opportunity.query"), mutationSpec("crm", "crm.opportunity.create", contract.VerbCreate)},
		ToolNames: map[string]string{"crm.opportunity.create": "create_it"}})
	p := mcpP("app:crm:write")
	set := func(g GrantLimit) { e.apps.grants[grantKey(userA, "crm")] = g }

	set(GrantLimit{Stage: StageWrite, Deny: []string{"create_it"}})
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`))), contract.CodeForbidden)
	if _, err := e.reg.Invoke(ctx, p, "crm.opportunity.query", nil); err != nil {
		t.Fatalf("deny 未命中的查询：%v", err)
	}
	set(GrantLimit{Stage: StageWrite, Allow: []string{"create_it"}})
	if _, err := e.reg.Invoke(ctx, p, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`)); err != nil {
		t.Fatalf("allow 命中改名后的工具名：%v", err)
	}
	wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.query", nil)), contract.CodeForbidden)
}

// 授权只收紧（决策 P2、ADR-198）：没有匹配授权（平台返回 write）时，MCP/API/Agent 的生效阶段就是应用 stage；
// 外部服务工具无授权时默认可用（所有通道）。
func TestStep2NoGrantFollowsAppStage(t *testing.T) {
	echo := platformSpec("platform.ext.fake.echo", contract.KindQuery, 0)
	e := newEnv(t, []contract.CapabilitySpec{echo},
		AppCapabilities{App: "crm", SnapshotNo: 1, Specs: []contract.CapabilitySpec{
			querySpec("crm", "crm.opportunity.query"), mutationSpec("crm", "crm.opportunity.create", contract.VerbCreate),
		}})
	e.apps.states["crm"] = AppState{Status: AppStatusActive, MCPStage: StageReadonly}
	for _, p := range []*contract.Principal{mcpP("app:crm:write", "platform:admin"), apiP("app:crm:write", "platform:admin")} {
		if _, err := e.reg.Invoke(ctx, p, "crm.opportunity.query", nil); err != nil {
			t.Fatalf("%s 无授权应按应用只读可查询：%v", p.Channel, err)
		}
		wantCode(t, err2(e.reg.Invoke(ctx, p, "crm.opportunity.create", json.RawMessage(`{"name":"x"}`))), contract.CodeForbidden)
		if _, err := e.reg.Invoke(ctx, p, "platform.ext.fake.echo", nil); err != nil {
			t.Fatalf("%s 无授权时外部服务工具应默认可用：%v", p.Channel, err)
		}
	}
	if _, err := e.reg.Invoke(ctx, uiP(), "platform.ext.fake.echo", nil); err != nil {
		t.Fatalf("界面无授权时外部服务工具应默认可用：%v", err)
	}
}
