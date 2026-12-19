package main

// 本文件是模块之间的适配器（第 3.3 节注入边）：registry ↔ platform、mcpserver ↔ registry / platform、
// platform ↔ registry / snapshot / schema 等。只做类型转换与组合，不含业务规则。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/mcpserver"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/store"
)

// ---- registry.ConfirmStore ← platform.Service ----

type confirmStore struct{ s *platform.Service }

func toPlatformConfirmation(c *registry.PendingConfirmation) *platform.PendingConfirmation {
	return &platform.PendingConfirmation{
		ID: c.ID, UserID: c.UserID, ClientID: c.ClientID, Scopes: c.Scopes, Channel: c.Channel, Env: c.Env,
		AllowedCaps: c.AllowedCaps, AgentOrigin: c.AgentOrigin,
		CapabilityID: c.CapabilityID, Args: c.Args, ArgsHash: c.ArgsHash, SnapshotNo: c.SnapshotNo, Preview: c.Preview,
		Risk: c.Risk, Status: platform.ConfirmationStatus(c.Status), RequiresReauth: c.RequiresReauth,
		CreatedAt: c.CreatedAt, ExpiresAt: c.ExpiresAt, DecidedAt: c.DecidedAt, Result: c.Result,
	}
}

func fromPlatformConfirmation(c *platform.PendingConfirmation) *registry.PendingConfirmation {
	if c == nil {
		return nil
	}
	return &registry.PendingConfirmation{
		ID: c.ID, UserID: c.UserID, ClientID: c.ClientID, Scopes: c.Scopes, Channel: c.Channel, Env: c.Env,
		AllowedCaps: c.AllowedCaps, AgentOrigin: c.AgentOrigin,
		CapabilityID: c.CapabilityID, Args: c.Args, ArgsHash: c.ArgsHash, SnapshotNo: c.SnapshotNo, Preview: c.Preview,
		Risk: c.Risk, Status: registry.ConfirmationStatus(c.Status), RequiresReauth: c.RequiresReauth,
		CreatedAt: c.CreatedAt, ExpiresAt: c.ExpiresAt, DecidedAt: c.DecidedAt, Result: c.Result,
	}
}

func toPlatformIdemKey(k registry.IdempotencyKey) platform.IdempotencyKey {
	return platform.IdempotencyKey{PrincipalID: k.PrincipalID, ClientID: k.ClientID, CapabilityID: k.CapabilityID, Key: k.Key}
}

func toPlatformIdem(r registry.IdempotencyRow) platform.IdempotencyRow {
	return platform.IdempotencyRow{IdempotencyKey: toPlatformIdemKey(r.IdempotencyKey), ArgsHash: r.ArgsHash,
		Status: platform.IdempotencyStatus(r.Status), ConfirmationID: r.ConfirmationID, Result: r.Result}
}

func fromPlatformIdem(r *platform.IdempotencyRow) *registry.IdempotencyRow {
	if r == nil {
		return nil
	}
	k := r.IdempotencyKey
	return &registry.IdempotencyRow{
		IdempotencyKey: registry.IdempotencyKey{PrincipalID: k.PrincipalID, ClientID: k.ClientID, CapabilityID: k.CapabilityID, Key: k.Key},
		ArgsHash:       r.ArgsHash, Status: registry.IdempotencyStatus(r.Status), ConfirmationID: r.ConfirmationID, Result: r.Result,
	}
}

func (c confirmStore) CreateConfirmation(ctx context.Context, p *registry.PendingConfirmation) error {
	return c.s.CreateConfirmation(ctx, toPlatformConfirmation(p))
}

func (c confirmStore) GetConfirmation(ctx context.Context, id uuid.UUID) (*registry.PendingConfirmation, error) {
	p, err := c.s.GetConfirmation(ctx, id)
	if err != nil {
		return nil, err
	}
	return fromPlatformConfirmation(p), nil
}

func (c confirmStore) ExpireConfirmation(ctx context.Context, id uuid.UUID) error {
	return c.s.ExpireConfirmation(ctx, id)
}

func (c confirmStore) GetIdempotency(ctx context.Context, app string, k registry.IdempotencyKey) (*registry.IdempotencyRow, error) {
	r, err := c.s.GetIdempotency(ctx, app, toPlatformIdemKey(k))
	if err != nil {
		return nil, err
	}
	return fromPlatformIdem(r), nil
}

func (c confirmStore) InsertConfirmingIdempotency(ctx context.Context, app string, row registry.IdempotencyRow) (*registry.IdempotencyRow, error) {
	r, err := c.s.InsertConfirmingIdempotency(ctx, app, toPlatformIdem(row))
	if err != nil {
		return nil, err
	}
	return fromPlatformIdem(r), nil
}

func (c confirmStore) DeleteIdempotency(ctx context.Context, app string, k registry.IdempotencyKey, confirmationID uuid.UUID) error {
	return c.s.DeleteIdempotency(ctx, app, toPlatformIdemKey(k), confirmationID)
}

// ---- registry.CallLogSink ← platform.Service ----

type callLogSink struct{ s *platform.Service }

func toPlatformCallLog(e registry.CallLogEntry) platform.CallLogEntry {
	return platform.CallLogEntry{ID: e.ID, At: e.At, UserID: e.UserID, ClientID: e.ClientID, Channel: e.Channel, AppKey: e.AppKey, Env: e.Env,
		CapabilityID: e.CapabilityID, Outcome: e.Outcome, ErrorCode: string(e.ErrorCode),
		ErrorMessage: e.ErrorMessage, ErrorReason: e.ErrorReason, DurationMs: e.DurationMs, IP: e.IP, TraceID: e.TraceID}
}

func (c callLogSink) WriteCallLogs(ctx context.Context, entries []registry.CallLogEntry) error {
	out := make([]platform.CallLogEntry, len(entries))
	for i, e := range entries {
		out[i] = toPlatformCallLog(e)
	}
	return c.s.WriteCallLogs(ctx, out)
}

// ---- registry.AppStates ← platform.AppStates ----

type platformAppStates interface {
	AppState(ctx context.Context, app string) (platform.AppStateInfo, error)
	ClientStageLimit(ctx context.Context, clientID, app string) (string, error)
	GrantLimit(ctx context.Context, userID uuid.UUID, target string) (platform.GrantLimitInfo, error)
}

type registryAppStates struct {
	src platformAppStates
	// testStage 返回测试环境快照（草稿）中的 Application.spec.mcp.stage；为空或未加载时按默认 readonly（第 6.20.3 节）。
	testStage func(app string) string
	// loads 是能力加载记录（ADR-468，wire_loadstatus.go）；nil 时 not_found 不附 appLoadError。
	loads registry.AppLoadErrors
}

func parseStage(s string, def registry.MCPStage) (registry.MCPStage, error) {
	if s == "" {
		return def, nil
	}
	return registry.ParseMCPStage(s)
}

func (a registryAppStates) AppState(ctx context.Context, app string) (registry.AppState, error) {
	st, err := a.src.AppState(ctx, app)
	if err != nil {
		return registry.AppState{}, err
	}
	stage, err := parseStage(st.MCPStage, registry.StageReadonly)
	if err != nil {
		return registry.AppState{}, err
	}
	out := registry.AppState{Status: st.Status, MCPStage: stage, ApprovalDecideConfirm: st.ApprovalDecideConfirm, TestEnvStatus: st.TestEnvStatus}
	out.TestMCPStage = registry.StageReadonly
	if a.testStage != nil {
		if ts, err := parseStage(a.testStage(app), registry.StageReadonly); err == nil {
			out.TestMCPStage = ts
		}
	}
	return out, nil
}

func (a registryAppStates) ClientStageLimit(ctx context.Context, clientID, app string) (registry.MCPStage, error) {
	s, err := a.src.ClientStageLimit(ctx, clientID, app)
	if err != nil {
		return registry.StageOff, err
	}
	return parseStage(s, registry.StageWrite)
}

func (a registryAppStates) GrantLimit(ctx context.Context, userID uuid.UUID, target string) (registry.GrantLimit, error) {
	g, err := a.src.GrantLimit(ctx, userID, target)
	if err != nil {
		return registry.GrantLimit{}, err
	}
	// 空阶段不应出现（无匹配 grant 时 platform 返回 off）；防御性按默认 off 处理，避免隐式放行。
	stage, err := parseStage(g.Stage, registry.StageOff)
	if err != nil {
		return registry.GrantLimit{}, err
	}
	out := registry.GrantLimit{Stage: stage, Deny: g.Deny}
	if g.Allow != nil {
		// 保留非 nil 空切片（Allow 为空表示全部不允许），不能与「不限」（nil）混同。
		out.Allow = append([]string{}, g.Allow...)
	}
	return out, nil
}

// ---- mcpserver.StateSigner ← crypto.Signer（用途 request_state）----

type requestStateSigner struct{ s *crypto.Signer }

func (r requestStateSigner) Sign(payload []byte) []byte {
	return r.s.Sign(crypto.PurposeRequestState, payload)
}
func (r requestStateSigner) Verify(payload, sig []byte) bool {
	return r.s.Verify(crypto.PurposeRequestState, payload, sig)
}

// ---- mcpserver.ConfirmationStore ← platform.Service ----

type mcpConfirmations struct {
	s   *platform.Service
	now func() time.Time
}

func toMCPConfirmation(c *platform.PendingConfirmation, now time.Time) *mcpserver.Confirmation {
	m := &mcpserver.Confirmation{ID: c.ID, UserID: c.UserID, ClientID: c.ClientID, CapabilityID: c.CapabilityID,
		Status: mcpserver.ConfirmationStatus(c.EffectiveStatus(now)), ExpiresAt: c.ExpiresAt}
	m.Result, m.Error = platform.ConfirmationOutcome(c)
	return m
}

func (m mcpConfirmations) GetConfirmation(ctx context.Context, id uuid.UUID) (*mcpserver.Confirmation, error) {
	c, err := m.s.GetConfirmation(ctx, id)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, contract.Errorf(contract.CodeNotFound, "确认不存在")
	}
	return toMCPConfirmation(c, m.now()), nil
}

// ---- mcpserver.Registry ← registry.Registry ----

// mcpRegistry 把注册表快照映射为 MCP 端点视图（第 10.9.1、10.9.3 节）。
type mcpRegistry struct {
	reg    *registry.Registry
	states registry.AppStates
	// exposure 返回应用 Application.spec.mcp.exposure（快照未加载时为空）。
	exposure func(app string) string
	// roles 返回用户在应用中的有效角色 ID（AuthzKey）；为空时不填 AuthzKey（按用户缓存）。
	roles func(ctx context.Context, app string, user uuid.UUID) ([]string, error)
	// objects 返回应用数据模型中的对象名集合（ToolSpec.Object）。
	objects func(app string) map[string]bool
	// extras 为应用端点视图补充对象资源（Objects）与提示词（Prompts）；可空。
	extras func(ctx context.Context, p *contract.Principal, app string, v *mcpserver.EndpointView) error
}

// authzKey 是用户授权范围的指纹：有效角色集合（与快照号一起决定能力视图）。
func authzKey(roleIDs []string) string {
	ids := append([]string(nil), roleIDs...)
	sort.Strings(ids)
	return "roles:" + strings.Join(ids, ",")
}

// grantLimitKey 把一条按人授权限制编码为稳定字符串（用于视图指纹；allow 区分 nil 与空列表）。
func grantLimitKey(g registry.GrantLimit) string {
	allow := "nil"
	if g.Allow != nil {
		allow = "[" + strings.Join(g.Allow, ",") + "]"
	}
	return g.Stage.String() + ";allow=" + allow + ";deny=[" + strings.Join(g.Deny, ",") + "]"
}

// grantAuthzKey 把按人授权合并进视图指纹（AuthzKey）：grant 的 stage 与 tool_filter 直接改变能力集合，
// 不纳入指纹会让 mcpserver 的 Server 缓存（60 秒）在授权变更后继续返回旧工具集（第 10.10.1 节）。
func grantAuthzKey(base string, g registry.GrantLimit) string {
	return base + "|grant=" + grantLimitKey(g)
}

// objectOf 返回对象级能力（<app>.<object>.<verb>）所属的对象名；其他能力为空。
func objectOf(objects func(app string) map[string]bool, app, capID string) string {
	if objects == nil || app == "" {
		return ""
	}
	parts := strings.Split(capID, ".")
	if len(parts) == 3 && parts[0] == app && objects(app)[parts[1]] {
		return parts[1]
	}
	return ""
}

func mcpStage(s registry.MCPStage) mcpserver.Stage {
	switch s {
	case registry.StageReadonly:
		return mcpserver.StageReadonly
	case registry.StageWriteConfirm:
		return mcpserver.StageWriteConfirm
	case registry.StageWrite:
		return mcpserver.StageWrite
	}
	return mcpserver.StageOff
}

func toolSpec(c *registry.Capability, name string) mcpserver.ToolSpec {
	return mcpserver.ToolSpec{Name: name, CapabilityID: c.ID, Kind: c.Kind, Verb: c.Verb, Title: c.Title, Description: c.Description,
		Input: c.InputDoc, Output: c.OutputDoc, Annotations: c.Annotations, Risk: c.Risk, Confirm: c.Confirm, Tier: c.Tier, Scopes: c.Scopes}
}

func (m mcpRegistry) Endpoint(ctx context.Context, p *contract.Principal, app string) (*mcpserver.EndpointView, error) {
	snap := m.reg.Snapshot()
	view := &mcpserver.EndpointView{}
	ref := app // 端点在注册表中的分区：测试环境端点为 "<key>@test"（第 10.10.2 节）
	var appGrant registry.GrantLimit
	appGranted := false
	if app != "" {
		ref = store.AppRef(app, p.Env)
		no, ok := snap.AppSnapshotNoIn(app, p.Env)
		if !ok {
			return nil, contract.Errorf(contract.CodeNotFound, "应用不存在")
		}
		st, err := m.states.AppState(ctx, app)
		if err != nil {
			return nil, err
		}
		if st.Status != registry.AppStatusActive {
			return nil, contract.Errorf(contract.CodeNotFound, "应用不可用")
		}
		appStage := st.MCPStage
		if p.Env.IsTest() {
			if !registry.TestEnvCallable(st.TestEnvStatus) {
				return nil, contract.Errorf(contract.CodeNotFound, "应用没有测试环境")
			}
			appStage = st.TestMCPStage
		}
		limit, err := m.states.ClientStageLimit(ctx, p.ClientID, app)
		if err != nil {
			return nil, err
		}
		// 第 8.11.1 节：view 的 stage 也取三层最严（应用阶段、客户端策略、按人授权），
		// 否则 tools/list 会继续列出 grant 已禁止的写工具，或对无授权用户暴露端点。
		g, err := m.states.GrantLimit(ctx, p.UserID, app)
		if err != nil {
			return nil, err
		}
		appGrant, appGranted = g, true
		stage := registry.MinStage(registry.MinStage(appStage, limit), g.Stage)
		if stage == registry.StageOff {
			return nil, contract.Errorf(contract.CodeNotFound, "应用未开放 MCP 接入")
		}
		view.Stage, view.SnapshotNo = mcpStage(stage), no
		view.ApprovalDecideNoConfirm = st.ApprovalDecideConfirm == contract.ConfirmNone
		authz := "user:" + p.UserID.String()
		if m.roles != nil {
			ids, err := m.roles(ctx, ref, p.UserID)
			if err != nil {
				return nil, err
			}
			authz = authzKey(ids)
		}
		// grant 指纹进入 AuthzKey：撤权 / 改 tool_filter 后不复用旧 *mcp.Server 缓存。
		view.AuthzKey = grantAuthzKey(authz, g)
		if m.extras != nil {
			if err := m.extras(ctx, p, app, view); err != nil {
				return nil, err
			}
		}
		if m.exposure != nil {
			view.Exposure = mcpserver.Exposure(m.exposure(app))
		}
	}
	caps, err := m.reg.ListFor(ctx, p, ref)
	if err != nil {
		return nil, err
	}
	extGrants := map[string]registry.GrantLimit{}
	var extFP []string
	for _, c := range caps {
		if app == "" && c.Scope != contract.ScopePlatform {
			continue
		}
		if !c.Expose.MCP {
			continue
		}
		if c.App != "" {
			// 应用端点的 tool_filter 后置过滤（confirmation_get 等平台能力不受按人授权过滤）。
			if appGranted && !registry.GrantAllowsTool(appGrant, c, snap) {
				continue
			}
		} else if target := registry.GrantTarget(c); target != "" {
			// 平台端点上的外部服务工具（platform.ext.<prefix>.*）：按 ext:<prefix> 的按人授权过滤（第 20.4.3 节）。
			// 无匹配 grant 不收紧（ADR-198，默认列出）；显式 off 不列出；只读阶段隐藏写工具；tool_filter 命中 deny / 不在 allow 中则不列出。
			g, ok := extGrants[target]
			if !ok {
				g, err = m.states.GrantLimit(ctx, p.UserID, target)
				if err != nil {
					return nil, err
				}
				extGrants[target] = g
				extFP = append(extFP, target+"="+grantLimitKey(g))
			}
			if g.Stage == registry.StageOff || (g.Stage == registry.StageReadonly && c.Kind != contract.KindQuery) ||
				!registry.GrantAllowsTool(g, c, snap) {
				continue
			}
		}
		name, ok := snap.ToolName(ref, c.ID)
		if !ok {
			continue
		}
		ts := toolSpec(c, name)
		ts.Object = objectOf(m.objects, app, c.ID)
		view.Tools = append(view.Tools, ts)
	}
	if app == "" {
		// 平台端点的能力集合与用户平台角色有关（ListFor 按 Decider 过滤）：把最终工具名集合的摘要
		// 纳入 AuthzKey，角色变更（撤/授 platform_admin、org_admin 等）后不会复用旧 *mcp.Server 缓存；
		// 外部服务工具的授权状态也进入指纹，避免撤权 / 改工具过滤后返回陈旧 tools/list。
		sort.Strings(extFP)
		toolNames := make([]string, 0, len(view.Tools))
		for _, ts := range view.Tools {
			toolNames = append(toolNames, ts.Name)
		}
		sort.Strings(toolNames)
		sum := sha256.Sum256([]byte(strings.Join(toolNames, "\n")))
		view.AuthzKey = "user:" + p.UserID.String() + "|tools=" + hex.EncodeToString(sum[:8]) + "|extgrants=" + strings.Join(extFP, ",")
	}
	withConfirmationGet(view, snap, ref) // wire_confirmget.go
	return view, nil
}

func (m mcpRegistry) Invoke(ctx context.Context, p *contract.Principal, capabilityID string, args json.RawMessage) (*contract.Result, error) {
	snap := m.reg.Snapshot()
	if _, ok := snap.Capability(capabilityID); !ok {
		return nil, fmt.Errorf("%s: %w", capabilityID, mcpserver.ErrCapabilityNotFound)
	}
	res, err := m.reg.Invoke(ctx, p, capabilityID, args)
	if err != nil {
		var ce *contract.Error
		if errors.As(err, &ce) && ce.Code == contract.CodeNotFound && ce.Details == nil {
			if _, ok := m.reg.Snapshot().Capability(capabilityID); !ok {
				return nil, fmt.Errorf("%s: %w", capabilityID, mcpserver.ErrCapabilityNotFound)
			}
		}
		return nil, err
	}
	return res, nil
}

// ---- platform.CapabilityCatalog ← registry ----

type capabilityCatalog struct{ reg func() *registry.Registry }

var _ platform.SkillCapabilityCatalog = capabilityCatalog{}

func (c capabilityCatalog) CapabilityInfo(id string) (platform.CapabilityInfo, bool) {
	r := c.reg()
	if r == nil {
		return platform.CapabilityInfo{}, false
	}
	cp, ok := r.Snapshot().Capability(id)
	if !ok {
		return platform.CapabilityInfo{}, false
	}
	return capabilityInfoOf(cp), true
}

// CallableCapabilities 实现 platform.SkillCapabilityCatalog（第 8.11.1 节、第 20.4.4 节）：
// 返回调用者当前可调用的能力 ID（能力级授权后的集合），用于校验 Skill.capabilities ⊆ 创建者/操作者可调能力。
func (c capabilityCatalog) CallableCapabilities(ctx context.Context, p *contract.Principal) ([]string, error) {
	// 任务人工控制能力不进入 AI 可调能力集（审计第十轮 H2；Agent 调用也由 Authorize 拒绝）。
	r := c.reg()
	if r == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "注册表尚未就绪")
	}
	caps, err := r.ListFor(ctx, p, "")
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(caps))
	for _, cp := range caps {
		if agentHumanControlCapability(cp.ID) {
			continue
		}
		out = append(out, cp.ID)
	}
	return out, nil
}

// ---- platform.ConfirmedInvoker（延迟绑定：platform 先于 registry 创建）----

type lateConfirmed struct{ reg func() *registry.Registry }

func (l lateConfirmed) InvokeConfirmed(ctx context.Context, p *contract.Principal, capabilityID string, frozenArgs json.RawMessage, confirmationID uuid.UUID) (*contract.Result, error) {
	r := l.reg()
	if r == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "注册表尚未就绪")
	}
	return r.InvokeConfirmed(ctx, p, capabilityID, frozenArgs, confirmationID)
}

// ---- platform.AppLifecycle ← schema（第 6.19 节）----

type appLifecycle struct {
	apiGroup string
	files    func() bundleFiles // 读取按文件导入的导出包（wire_appbundle.go）；为空或返回 nil 时按文件导入不可用
	// drafts 返回升级导入的草稿保存者（schema.Service，ADR-097）；为空或返回 nil 时升级导入不可用。
	drafts func() draftImporter
}

// draftImporter 是 schema.Service 的升级导入方法（第 6.19 节）。
type draftImporter interface {
	ImportDraft(ctx context.Context, key string, src []byte, actor uuid.UUID, replace bool) (*schema.ReleaseResult, error)
}

// ImportDraft 实现 platform.AppDraftImporter：读取并校验导出包、改写为本部署组名与目标应用 key 后保存为目标应用的草稿并生成计划。
// v2 导出包只取 DSL，不导入数据与附件（升级导入不搬运数据，ADR-097）。
func (l appLifecycle) ImportDraft(ctx context.Context, app platform.AppRecord, src platform.ImportSource, actor uuid.UUID, replace bool) (any, error) {
	var d draftImporter
	if l.drafts != nil {
		d = l.drafts()
	}
	if d == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "升级导入服务未启用")
	}
	dslSrc, _, err := l.importSource(ctx, app, src, actor)
	if err != nil {
		return nil, err
	}
	return d.ImportDraft(ctx, app.Key, []byte(dslSrc), actor, replace)
}

// EnqueueProvision 入队建库任务；模板名转换为改写后的 DSL 源随任务传给 schema（stage = published 时首次发布，
// stage = draft 时保存为草稿），并带上 stage、名称、描述与是否创建测试环境（第 6.19.1 节）。
func (l appLifecycle) EnqueueProvision(ctx context.Context, tx pgx.Tx, app platform.AppRecord, req platform.ProvisionRequest, createdBy uuid.UUID) (uuid.UUID, error) {
	src, err := templateSource(req.Template, app.Key, l.apiGroup)
	if err != nil {
		return uuid.Nil, err
	}
	return schema.EnqueueProvisionWith(ctx, tx, app.ID, schema.ProvisionPayload{App: app.Key, CreatedBy: createdBy, Template: string(src),
		Stage: req.Stage, Name: app.Name, Description: req.Description, TestEnv: req.TestEnv})
}

// EnqueueDelete 见 wire_appdelete.go。

// EnqueueExport 入队应用导出任务（app.export，wire_appbundle.go 处理）。
func (appLifecycle) EnqueueExport(ctx context.Context, tx pgx.Tx, app platform.AppRecord, createdBy uuid.UUID) (uuid.UUID, error) {
	return schema.EnqueueExport(ctx, tx, app.ID, app.Key, app.Name, createdBy)
}

// EnqueueImport 读取并校验导出包，改写组名与应用 key 后以其 DSL 入队建库任务（首次发布即导入的 DSL）；
// v2 导出包另在同一事务中入队 app.import_data（建库完成后导入数据与附件，wire_appbundle_v2.go）。
func (l appLifecycle) EnqueueImport(ctx context.Context, tx pgx.Tx, app platform.AppRecord, src platform.ImportSource, createdBy uuid.UUID) (uuid.UUID, error) {
	dslSrc, more, err := l.importSource(ctx, app, src, createdBy)
	if err != nil {
		return uuid.Nil, err
	}
	id, err := schema.EnqueueProvision(ctx, tx, app.ID, app.Key, dslSrc, createdBy)
	if err != nil || more == nil {
		return id, err
	}
	if _, err := enqueueImportData(ctx, tx, *more); err != nil {
		return uuid.Nil, err
	}
	return id, nil
}
