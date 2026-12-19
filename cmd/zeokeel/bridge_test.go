package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/mcpserver"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/schema"
)

func TestConfirmationConversionRoundTrip(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	dec := now.Add(time.Minute)
	in := &registry.PendingConfirmation{
		ID: uuid.New(), UserID: uuid.New(), ClientID: "c", Scopes: []string{"app:crm:write"}, Channel: contract.ChannelMCP,
		CapabilityID: "crm.x.delete", Args: json.RawMessage(`{"id":"1"}`), ArgsHash: "h", SnapshotNo: 3, Preview: "p",
		Risk: contract.RiskHigh, Status: registry.ConfirmationApproved, RequiresReauth: true, CreatedAt: now,
		ExpiresAt: now.Add(10 * time.Minute), DecidedAt: &dec, Result: json.RawMessage(`{"ok":true}`),
	}
	p := toPlatformConfirmation(in)
	assert.Equal(t, platform.ConfirmationApproved, p.Status)
	assert.Equal(t, in, fromPlatformConfirmation(p))
	assert.Nil(t, fromPlatformConfirmation(nil))

	cid := uuid.New()
	row := registry.IdempotencyRow{
		IdempotencyKey: registry.IdempotencyKey{PrincipalID: uuid.New(), ClientID: "c", CapabilityID: "x", Key: "k"},
		ArgsHash:       "h", Status: registry.IdempotencyConfirming, ConfirmationID: &cid, Result: json.RawMessage(`1`),
	}
	pr := toPlatformIdem(row)
	assert.Equal(t, &row, fromPlatformIdem(&pr))
	assert.Nil(t, fromPlatformIdem(nil))
}

func TestCallLogConversion(t *testing.T) {
	e := registry.CallLogEntry{ID: uuid.New(), At: time.Now(), UserID: uuid.New(), ClientID: "c", Channel: contract.ChannelUI,
		AppKey: "crm", CapabilityID: "crm.a.query", Outcome: "error", ErrorCode: contract.CodeForbidden, DurationMs: 3, IP: "1.2.3.4", TraceID: "t",
		ErrorMessage: "无权调用", ErrorReason: "r"}
	p := toPlatformCallLog(e)
	assert.Equal(t, "无权调用", p.ErrorMessage)
	assert.Equal(t, "r", p.ErrorReason)
	assert.Equal(t, "forbidden", p.ErrorCode)
	assert.Equal(t, e.CapabilityID, p.CapabilityID)
	assert.Equal(t, e.IP, p.IP)
}

type fakeStates struct {
	st       platform.AppStateInfo
	err      error
	limit    string
	grant    platform.GrantLimitInfo
	grantErr error
}

func (f fakeStates) AppState(context.Context, string) (platform.AppStateInfo, error) {
	return f.st, f.err
}
func (f fakeStates) ClientStageLimit(context.Context, string, string) (string, error) {
	return f.limit, nil
}
func (f fakeStates) GrantLimit(context.Context, uuid.UUID, string) (platform.GrantLimitInfo, error) {
	return f.grant, f.grantErr
}

func TestRegistryAppStates(t *testing.T) {
	a := registryAppStates{src: fakeStates{st: platform.AppStateInfo{Status: "active", MCPStage: "write_confirm", ApprovalDecideConfirm: contract.ConfirmNone}, limit: "readonly"}}
	st, err := a.AppState(context.Background(), "crm")
	require.NoError(t, err)
	assert.Equal(t, registry.AppState{Status: "active", MCPStage: registry.StageWriteConfirm, ApprovalDecideConfirm: contract.ConfirmNone, TestMCPStage: registry.StageReadonly}, st)
	l, err := a.ClientStageLimit(context.Background(), "c", "crm")
	require.NoError(t, err)
	assert.Equal(t, registry.StageReadonly, l)

	// 空阶段按默认 readonly（第 10.9.3 节）。
	a = registryAppStates{src: fakeStates{st: platform.AppStateInfo{Status: "active"}, limit: ""}}
	st, err = a.AppState(context.Background(), "crm")
	require.NoError(t, err)
	assert.Equal(t, registry.StageReadonly, st.MCPStage)
	l, _ = a.ClientStageLimit(context.Background(), "c", "crm")
	assert.Equal(t, registry.StageWrite, l)

	a = registryAppStates{src: fakeStates{err: contract.Errorf(contract.CodeNotFound, "x")}}
	_, err = a.AppState(context.Background(), "crm")
	assert.Equal(t, contract.CodeNotFound, contract.AsError(err).Code)
}

// v2：测试环境状态与测试环境（草稿）的 MCP 阶段（第 10.5 节第 ② 步、第 6.20.3 节）。
func TestRegistryAppStatesTestEnv(t *testing.T) {
	a := registryAppStates{src: fakeStates{st: platform.AppStateInfo{Status: "active", MCPStage: "write", TestEnvStatus: "blocked"}},
		testStage: func(app string) string {
			if app == "crm" {
				return "readonly"
			}
			return ""
		}}
	st, err := a.AppState(context.Background(), "crm")
	require.NoError(t, err)
	assert.Equal(t, "blocked", st.TestEnvStatus)
	assert.Equal(t, registry.StageWrite, st.MCPStage)
	assert.Equal(t, registry.StageReadonly, st.TestMCPStage)
	st, _ = a.AppState(context.Background(), "hr")
	assert.Equal(t, registry.StageReadonly, st.TestMCPStage, "草稿未设置时默认 readonly")
}

func TestRequestStateSigner(t *testing.T) {
	s, err := crypto.NewSigner(make([]byte, 32))
	require.NoError(t, err)
	var ss mcpserver.StateSigner = requestStateSigner{s}
	sig := ss.Sign([]byte("x"))
	assert.True(t, ss.Verify([]byte("x"), sig))
	assert.False(t, ss.Verify([]byte("y"), sig))
	// 用途隔离：游标签名不能用于 requestState。
	assert.False(t, ss.Verify([]byte("x"), s.Sign(crypto.PurposeCursor, []byte("x"))))
}

func TestMCPConfirmationFromPlatform(t *testing.T) {
	id := uuid.New()
	c := &platform.PendingConfirmation{ID: id, UserID: uuid.New(), ClientID: "c", CapabilityID: "x", Status: platform.ConfirmationFailed,
		ExpiresAt: time.Now(), Result: json.RawMessage(`{"code":"conflict","message":"冲突"}`)}
	m := toMCPConfirmation(c, time.Now())
	assert.Equal(t, mcpserver.ConfirmationFailed, m.Status)
	require.NotNil(t, m.Error)
	assert.Equal(t, contract.CodeConflict, m.Error.Code)

	// pending 且已过期 → expired。
	c = &platform.PendingConfirmation{ID: id, Status: platform.ConfirmationPending, ExpiresAt: time.Now().Add(-time.Second)}
	assert.Equal(t, mcpserver.ConfirmationExpired, toMCPConfirmation(c, time.Now()).Status)
}

func TestToolSpecFromCapability(t *testing.T) {
	c, err := registry.Build(contract.CapabilitySpec{
		ID: "crm.customer.query", Scope: contract.ScopeApp, App: "crm", Kind: contract.KindQuery, Verb: contract.VerbQuery,
		Title: "查询客户", Description: "查询客户记录", Input: json.RawMessage(`{"type":"object"}`), Output: json.RawMessage(`{"type":"object"}`),
		Examples: []contract.Example{{Title: "全部", Input: json.RawMessage(`{}`)}},
		Tier:     contract.TierCore, Expose: contract.Exposure{MCP: true, UI: true},
		Handler: func(context.Context, *contract.Call) (*contract.Result, error) { return nil, nil },
	})
	require.NoError(t, err)
	ts := toolSpec(c, "customer_query")
	assert.Equal(t, "customer_query", ts.Name)
	assert.Equal(t, "crm.customer.query", ts.CapabilityID)
	assert.JSONEq(t, `{"type":"object"}`, string(ts.Input))
	assert.Equal(t, c.Scopes, ts.Scopes)
	assert.Equal(t, contract.TierCore, ts.Tier)
}

func TestMinMCPStage(t *testing.T) {
	assert.Equal(t, mcpserver.StageReadonly, mcpStage(registry.MinStage(registry.StageWrite, registry.StageReadonly)))
	assert.Equal(t, mcpserver.StageOff, mcpStage(registry.StageOff))
	assert.Equal(t, mcpserver.StageWriteConfirm, mcpStage(registry.StageWriteConfirm))
	assert.Equal(t, mcpserver.StageWrite, mcpStage(registry.StageWrite))
}

func TestFilterToolNames(t *testing.T) {
	names := map[string]string{"crm.customer.query": "customer_query", "crm.job.get": "job_get"}
	specs := []contract.CapabilitySpec{{ID: "crm.customer.query"}}
	assert.Equal(t, map[string]string{"crm.customer.query": "customer_query"}, filterToolNames(names, specs),
		"只保留已注册能力的工具名（未实现的固定能力不出现）")
}

func TestSchemaIsRiskReporter(t *testing.T) {
	var _ registry.RiskReporter = (*schema.Service)(nil)
}

func TestAuthzKey(t *testing.T) {
	assert.Equal(t, authzKey([]string{"rol_b", "rol_a"}), authzKey([]string{"rol_a", "rol_b"}), "与顺序无关")
	assert.NotEqual(t, authzKey([]string{"rol_a"}), authzKey([]string{"rol_a", "rol_b"}))
	assert.NotEmpty(t, authzKey(nil), "没有角色也是一个确定的授权范围")
}

func TestObjectOfCapability(t *testing.T) {
	objs := func(app string) map[string]bool {
		if app == "crm" {
			return map[string]bool{"customer": true}
		}
		return nil
	}
	assert.Equal(t, "customer", objectOf(objs, "crm", "crm.customer.query"))
	assert.Equal(t, "", objectOf(objs, "crm", "crm.dsl.get"), "应用级能力")
	assert.Equal(t, "", objectOf(objs, "", "platform.user.me"))
	assert.Equal(t, "", objectOf(nil, "crm", "crm.customer.query"))
}

// 第 8.11.1 节：按人授权适配器。空阶段防御性按 off 处理；Allow 区分 nil（不限）与非 nil 空切片（全部不允许）。
func TestRegistryAppStatesGrant(t *testing.T) {
	a := registryAppStates{src: fakeStates{grant: platform.GrantLimitInfo{Stage: "readonly", Allow: []string{"crm.opportunity.query"}, Deny: []string{"crm.opportunity.create"}}}}
	g, err := a.GrantLimit(context.Background(), uuid.New(), "crm")
	require.NoError(t, err)
	assert.Equal(t, registry.StageReadonly, g.Stage)
	assert.Equal(t, []string{"crm.opportunity.query"}, g.Allow)
	assert.Equal(t, []string{"crm.opportunity.create"}, g.Deny)

	// Allow 为 nil 表示不限；非 nil 空切片表示全部不允许：两者不能混同。
	a = registryAppStates{src: fakeStates{grant: platform.GrantLimitInfo{Stage: "write"}}}
	g, err = a.GrantLimit(context.Background(), uuid.New(), "crm")
	require.NoError(t, err)
	assert.Nil(t, g.Allow)
	a = registryAppStates{src: fakeStates{grant: platform.GrantLimitInfo{Stage: "write", Allow: []string{}}}}
	g, err = a.GrantLimit(context.Background(), uuid.New(), "crm")
	require.NoError(t, err)
	assert.NotNil(t, g.Allow)
	assert.Empty(t, g.Allow)

	// 空阶段/未知阶段不应被当作放行。
	a = registryAppStates{src: fakeStates{grant: platform.GrantLimitInfo{}}}
	g, err = a.GrantLimit(context.Background(), uuid.New(), "crm")
	require.NoError(t, err)
	assert.Equal(t, registry.StageOff, g.Stage)
	a = registryAppStates{src: fakeStates{grant: platform.GrantLimitInfo{Stage: "bogus"}}}
	if _, err := a.GrantLimit(context.Background(), uuid.New(), "crm"); err == nil {
		t.Fatal("未知 stage 应报错")
	}
	// 读取授权失败向上返回。
	a = registryAppStates{src: fakeStates{grantErr: contract.Errorf(contract.CodeUnavailable, "授权不可用")}}
	if _, err := a.GrantLimit(context.Background(), uuid.New(), "crm"); contract.AsError(err).Code != contract.CodeUnavailable {
		t.Fatalf("错误应透传：%v", err)
	}
}

// endpointStates 是可配置按人授权的 platformAppStates 假实现（供 Endpoint 测试使用）。
type endpointStates struct {
	st     platform.AppStateInfo
	limit  string
	grants map[string]platform.GrantLimitInfo // userID|target
}

func (e endpointStates) AppState(context.Context, string) (platform.AppStateInfo, error) {
	return e.st, nil
}
func (e endpointStates) ClientStageLimit(context.Context, string, string) (string, error) {
	return e.limit, nil
}
func (e endpointStates) GrantLimit(_ context.Context, userID uuid.UUID, target string) (platform.GrantLimitInfo, error) {
	if g, ok := e.grants[userID.String()+"|"+target]; ok {
		return g, nil
	}
	// 与平台实现一致：没有匹配授权时不收紧（ADR-198）。
	return platform.GrantLimitInfo{Stage: "write"}, nil
}

func bridgeCapSpec(id, app string, kind contract.Kind, verb contract.Verb) contract.CapabilitySpec {
	s := contract.CapabilitySpec{
		ID: id, Kind: kind, Verb: verb, Title: "标题", Description: "说明",
		Input:    json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"},"idempotency_key":{"type":"string"}}}`),
		Output:   json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}}}`),
		Examples: []contract.Example{{Title: "例", Input: json.RawMessage(`{"name":"x"}`)}},
		Risk:     contract.RiskLow, Expose: contract.Exposure{MCP: true, UI: true},
		Idempotent: kind != contract.KindQuery, Handler: func(context.Context, *contract.Call) (*contract.Result, error) { return nil, nil },
	}
	if app == "" {
		s.Scope = contract.ScopePlatform
		if kind != contract.KindQuery {
			s.Scopes = []string{"platform:admin"}
		}
	} else {
		s.Scope, s.App = contract.ScopeApp, app
	}
	return s
}

func newEndpointFixture(t *testing.T, st endpointStates, platformSpecs []contract.CapabilitySpec, appSpecs []contract.CapabilitySpec) (*registry.Registry, mcpRegistry) {
	t.Helper()
	if st.limit == "" {
		st.limit = "write"
	}
	if st.grants == nil {
		st.grants = map[string]platform.GrantLimitInfo{}
	}
	reg, err := registry.New(registry.Deps{Apps: registryAppStates{src: st}, Decider: allowAll{}, Confirmations: nilConfirm{}}, registry.Options{})
	require.NoError(t, err)
	if err := reg.SetPlatform(platformSpecs); err != nil {
		t.Fatal(err)
	}
	if appSpecs != nil {
		if err := reg.PutApp(registry.AppCapabilities{App: "crm", SnapshotNo: 7, Specs: appSpecs}); err != nil {
			t.Fatal(err)
		}
	}
	return reg, mcpRegistry{reg: reg, states: registryAppStates{src: st}}
}

// MCP 端点视图也取三层最严：grant off => 端点 404；readonly => view.Stage 只读；tool_filter 过滤 tools 列表；
// grant 变化必须改变 AuthzKey，避免 mcpserver 的 Server 缓存返回陈旧工具集（第 10.10.1 节）。
func TestMCPEndpointGrantApp(t *testing.T) {
	user := uuid.New()
	appSpecs := []contract.CapabilitySpec{
		bridgeCapSpec("crm.opportunity.query", "crm", contract.KindQuery, contract.VerbQuery),
		bridgeCapSpec("crm.opportunity.create", "crm", contract.KindMutation, contract.VerbCreate),
	}
	p := &contract.Principal{UserID: user, ClientID: "agent-1", Channel: contract.ChannelMCP}
	mk := func(g platform.GrantLimitInfo) (*registry.Registry, mcpRegistry) {
		return newEndpointFixture(t, endpointStates{
			st:     platform.AppStateInfo{Status: "active", MCPStage: "write", ApprovalDecideConfirm: contract.ConfirmHuman},
			grants: map[string]platform.GrantLimitInfo{user.String() + "|crm": g},
		}, nil, appSpecs)
	}

	// 显式 off 授权 => 端点 404（第 10.9.3 节；无匹配授权时平台返回 write，不收紧，ADR-198）。
	_, m := mk(platform.GrantLimitInfo{Stage: "off"})
	if _, err := m.Endpoint(context.Background(), p, "crm"); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("grant off 端点应 not_found：%v", err)
	}

	// 客户端策略 readonly + grant write => 仍只读；grant readonly 同理。
	st := endpointStates{st: platform.AppStateInfo{Status: "active", MCPStage: "write", ApprovalDecideConfirm: contract.ConfirmHuman}, limit: "readonly",
		grants: map[string]platform.GrantLimitInfo{user.String() + "|crm": {Stage: "write"}}}
	_, m = newEndpointFixture(t, st, nil, appSpecs)
	v, err := m.Endpoint(context.Background(), p, "crm")
	require.NoError(t, err)
	assert.Equal(t, mcpserver.StageReadonly, v.Stage, "客户端策略 readonly 与 grant write 取最严")

	// grant 本身只读 => view.Stage 只读。
	_, m = mk(platform.GrantLimitInfo{Stage: "readonly"})
	v, err = m.Endpoint(context.Background(), p, "crm")
	require.NoError(t, err)
	assert.Equal(t, mcpserver.StageReadonly, v.Stage)

	// tool_filter deny 按工具名过滤；allow 白名单只保留列出的能力。
	_, m = mk(platform.GrantLimitInfo{Stage: "write", Deny: []string{"opportunity_create"}})
	v, err = m.Endpoint(context.Background(), p, "crm")
	require.NoError(t, err)
	ids := map[string]bool{}
	for _, tool := range v.Tools {
		ids[tool.CapabilityID] = true
	}
	assert.True(t, ids["crm.opportunity.query"])
	assert.False(t, ids["crm.opportunity.create"], "deny 命中 MCP 工具名应过滤")
	_, m = mk(platform.GrantLimitInfo{Stage: "write", Allow: []string{"crm.opportunity.query"}})
	v, err = m.Endpoint(context.Background(), p, "crm")
	require.NoError(t, err)
	ids = map[string]bool{}
	for _, tool := range v.Tools {
		ids[tool.CapabilityID] = true
	}
	assert.True(t, ids["crm.opportunity.query"])
	assert.False(t, ids["crm.opportunity.create"], "allow 未列出应过滤")

	// AuthzKey 必须随 grant 变化：撤权/改过滤后不能命中旧缓存。
	_, mWrite := mk(platform.GrantLimitInfo{Stage: "write"})
	_, mRead := mk(platform.GrantLimitInfo{Stage: "readonly"})
	_, mFilter := mk(platform.GrantLimitInfo{Stage: "write", Deny: []string{"crm.opportunity.create"}})
	v1, err := mWrite.Endpoint(context.Background(), p, "crm")
	require.NoError(t, err)
	v2, err := mRead.Endpoint(context.Background(), p, "crm")
	require.NoError(t, err)
	v3, err := mFilter.Endpoint(context.Background(), p, "crm")
	require.NoError(t, err)
	assert.NotEqual(t, v1.AuthzKey, v2.AuthzKey)
	assert.NotEqual(t, v1.AuthzKey, v3.AuthzKey)
	assert.NotEmpty(t, v1.AuthzKey)
}

// 平台端点上的外部服务工具（platform.ext.<prefix>.*）：显式 off 授权不列出；只读隐藏写工具；tool_filter 生效；
// 非 ext 平台能力不受影响；授权变化进入 AuthzKey。
func TestMCPEndpointGrantExt(t *testing.T) {
	user := uuid.New()
	p := &contract.Principal{UserID: user, ClientID: "agent-1", Channel: contract.ChannelMCP}
	platformSpecs := []contract.CapabilitySpec{
		bridgeCapSpec("platform.user.me", "", contract.KindQuery, contract.VerbOther),
		bridgeCapSpec("platform.ext.fake.echo", "", contract.KindQuery, contract.VerbOther),
		bridgeCapSpec("platform.ext.fake.ping", "", contract.KindMutation, contract.VerbOther),
	}
	mk := func(g *platform.GrantLimitInfo) mcpRegistry {
		grants := map[string]platform.GrantLimitInfo{}
		if g != nil {
			grants[user.String()+"|ext:fake"] = *g
		}
		_, m := newEndpointFixture(t, endpointStates{
			st:     platform.AppStateInfo{Status: "active", MCPStage: "write"},
			grants: grants,
		}, platformSpecs, nil)
		return m
	}
	toolIDs := func(t *testing.T, m mcpRegistry) map[string]bool {
		t.Helper()
		v, err := m.Endpoint(context.Background(), p, "")
		require.NoError(t, err)
		ids := map[string]bool{}
		for _, tool := range v.Tools {
			ids[tool.CapabilityID] = true
		}
		return ids
	}
	// 显式 off 授权 => ext 工具不列出；平台自身能力不受影响。
	ids := toolIDs(t, mk(&platform.GrantLimitInfo{Stage: "off"}))
	assert.True(t, ids["platform.user.me"])
	assert.False(t, ids["platform.ext.fake.echo"])
	assert.False(t, ids["platform.ext.fake.ping"])

	// 无匹配授权 => 不收紧（ADR-198）：外部服务工具默认列出。
	ids = toolIDs(t, mk(nil))
	assert.True(t, ids["platform.ext.fake.echo"])
	assert.True(t, ids["platform.ext.fake.ping"])

	// readonly：只列出 query 类外部工具。
	ids = toolIDs(t, mk(&platform.GrantLimitInfo{Stage: "readonly"}))
	assert.True(t, ids["platform.ext.fake.echo"])
	assert.False(t, ids["platform.ext.fake.ping"])

	// write：都列出；deny 按工具键过滤。
	ids = toolIDs(t, mk(&platform.GrantLimitInfo{Stage: "write"}))
	assert.True(t, ids["platform.ext.fake.echo"])
	assert.True(t, ids["platform.ext.fake.ping"])
	ids = toolIDs(t, mk(&platform.GrantLimitInfo{Stage: "write", Deny: []string{"ping"}}))
	assert.True(t, ids["platform.ext.fake.echo"])
	assert.False(t, ids["platform.ext.fake.ping"])

	// AuthzKey 随 ext 授权变化。
	_, mWrite := newEndpointFixture(t, endpointStates{st: platform.AppStateInfo{Status: "active", MCPStage: "write"},
		grants: map[string]platform.GrantLimitInfo{user.String() + "|ext:fake": {Stage: "write"}}}, platformSpecs, nil)
	vNone, err := mk(&platform.GrantLimitInfo{Stage: "off"}).Endpoint(context.Background(), p, "")
	require.NoError(t, err)
	vWrite, err := mWrite.Endpoint(context.Background(), p, "")
	require.NoError(t, err)
	assert.NotEqual(t, vNone.AuthzKey, vWrite.AuthzKey)
}

// Skill 创建/更新时的能力子集校验（第 8.11.1 节、第 20.4.4 节）：Catalog 适配器实现 SkillCapabilityCatalog，
// 以 registry.ListFor(ctx, p, "") 返回调用者当前可调用的能力 ID；注册表尚未就绪时返回 unavailable。
func TestCapabilityCatalogCallableCapabilities(t *testing.T) {
	ctx := context.Background()
	p := &contract.Principal{UserID: uuid.New(), ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI}

	if _, err := (capabilityCatalog{reg: func() *registry.Registry { return nil }}).CallableCapabilities(ctx, p); contract.AsError(err).Code != contract.CodeUnavailable {
		t.Fatalf("注册表未就绪应 unavailable：%v", err)
	}

	reg, _ := newEndpointFixture(t, endpointStates{st: platform.AppStateInfo{Status: "active", MCPStage: "write"}},
		[]contract.CapabilitySpec{bridgeCapSpec("platform.user.me", "", contract.KindQuery, contract.VerbOther)},
		[]contract.CapabilitySpec{bridgeCapSpec("crm.opportunity.query", "crm", contract.KindQuery, contract.VerbQuery)})
	got, err := (capabilityCatalog{reg: func() *registry.Registry { return reg }}).CallableCapabilities(ctx, p)
	require.NoError(t, err)
	assert.Contains(t, got, "platform.user.me")
	assert.Contains(t, got, "crm.opportunity.query")
	// 未暴露给调用通道的能力不出现（只暴露 MCP 的能力对 UI 不可见）。
	assert.NotContains(t, got, "crm.opportunity.create")
}
