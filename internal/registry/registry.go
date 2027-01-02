package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// NotificationSendID 是以 system 身份运行的流程除本应用能力外唯一可调用的平台能力（规格第 10.5 节第 ⑤ 步）。
const NotificationSendID = "platform.notification.send"

// DefaultConfirmationTTL 是确认的有效期（规格第 10.6.3 节）。
const DefaultConfirmationTTL = 10 * time.Minute

// DefaultAgentConfirmationTTL 是 Agent 通道（个人助理）发起的确认的有效期（ADR-244）：员工进入等待即收到通知，
// 离开后回来仍能在对话里处理，与 waiting_user 的 8 小时一致。
const DefaultAgentConfirmationTTL = 8 * time.Hour

// Deps 是调用管道的外部依赖，由 cmd/zeokeel 注入。Apps、Decider、Confirmations 必须提供。
type Deps struct {
	Apps            AppStates
	Decider         Decider
	Confirmations   ConfirmStore
	Limiter         RateLimiter     // 可选；为空时不限流
	ServiceAccounts ServiceAccounts // 可选；为空时只按通道与 system 判定无法确认的调用方
	Approvals       ApprovalStarter // 可选；为空时 Confirm = approval 的能力返回 unavailable
	CallLog         CallLogger      // 可选
	Risk            RiskReporter    // 可选；为空时确认使用能力声明的静态风险
	Sealer          Sealer          // 可选；为空时声明了 SecretInput 且需要确认的调用返回 unavailable
	Prechecks       Prechecks       // 可选：按能力 ID 提供确认前校验（Capability.Precheck）
	Logger          *slog.Logger
	Now             func() time.Time
	NewID           func() uuid.UUID
}

// Options 是注册表配置。
type Options struct {
	// PublicURL 是 server.public_url，确认链接为 <PublicURL>/confirm/<id>。
	PublicURL string
	// APIGroup 是部署的 API 组名（第 5.2.4 节）；结果 _meta 键为 <反转组名>/snapshot。为空时不输出。
	APIGroup string
	// ConfirmationTTL 默认 10 分钟。
	ConfirmationTTL time.Duration
	// AgentConfirmationTTL 是 ChannelAgent 发起的确认的有效期，默认 8 小时（ADR-244）。
	AgentConfirmationTTL time.Duration
	// SkipRecordReadOutputCheck 为 true 时，应用的记录读取能力（Verb = get / query）跳过运行时 outputSchema 校验
	// （ADR-251：其输出由查询编译器按快照生成、字段全部可选，校验约占处理器 CPU 的 1/4；契约测试继续校验）。
	// 生产装配开启；默认关闭。
	SkipRecordReadOutputCheck bool
}

// Registry 是能力注册表：持有原子替换的注册表快照，执行调用管道（规格第 10.3、10.5 节）。实现 contract.Invoker。
type Registry struct {
	deps    Deps
	opts    Options
	metaKey string
	mu      sync.Mutex // 串行化快照写入
	cur     atomic.Pointer[Snapshot]
}

var _ contract.Invoker = (*Registry)(nil)

// New 创建注册表，初始快照为空。
func New(deps Deps, opts Options) (*Registry, error) {
	var missing []string
	if deps.Apps == nil {
		missing = append(missing, "Apps")
	}
	if deps.Decider == nil {
		missing = append(missing, "Decider")
	}
	if deps.Confirmations == nil {
		missing = append(missing, "Confirmations")
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("registry 缺少依赖: %s", strings.Join(missing, ", "))
	}
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.NewID == nil {
		deps.NewID = func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	}
	if opts.ConfirmationTTL <= 0 {
		opts.ConfirmationTTL = DefaultConfirmationTTL
	}
	if opts.AgentConfirmationTTL <= 0 {
		opts.AgentConfirmationTTL = DefaultAgentConfirmationTTL
	}
	r := &Registry{deps: deps, opts: opts}
	if opts.APIGroup != "" {
		r.metaKey = ReverseAPIGroup(opts.APIGroup) + "/snapshot"
	}
	empty, _ := NewSnapshot(nil)
	r.cur.Store(empty)
	return r, nil
}

// ReverseAPIGroup 把组名按 "." 分段后逆序拼接（zeokeel.com → com.zeokeel，第 5.2.4 节）。
func ReverseAPIGroup(group string) string { return contract.ReverseAPIGroup(group) }

// Snapshot 返回当前注册表快照。
func (r *Registry) Snapshot() *Snapshot { return r.cur.Load() }

// SetPlatform 组装平台能力并原子替换快照；失败时保留原快照。
func (r *Registry) SetPlatform(specs []contract.CapabilitySpec) error {
	set, err := BuildPlatformSet(specs)
	if err != nil {
		return err
	}
	r.attachPrechecks(set)
	r.mu.Lock()
	defer r.mu.Unlock()
	old := r.cur.Load()
	apps := make([]*CapabilitySet, 0, len(old.src))
	for _, a := range old.src {
		apps = append(apps, a)
	}
	snap, err := NewSnapshot(set, apps...)
	if err != nil {
		return err
	}
	r.cur.Store(snap)
	return nil
}

// PutApp 用应用的新快照能力构建新的注册表快照并原子替换；失败时保留原快照。
func (r *Registry) PutApp(ac AppCapabilities) error {
	set, err := BuildAppSet(ac)
	if err != nil {
		return err
	}
	r.attachPrechecks(set)
	r.mu.Lock()
	defer r.mu.Unlock()
	snap, err := r.cur.Load().withApp(set.ref(), set)
	if err != nil {
		return err
	}
	r.cur.Store(snap)
	return nil
}

// RemoveApp 从注册表中移除应用的两个环境（应用删除后）。
func (r *Registry) RemoveApp(app string) {
	r.RemoveAppEnv(app, contract.EnvProd)
	r.RemoveAppEnv(app, contract.EnvTest)
}

// RemoveAppEnv 从注册表中移除应用的一个环境（测试环境删除、重置时移除测试环境，第 6.20.2 节）。
func (r *Registry) RemoveAppEnv(app string, env contract.Env) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if snap, err := r.cur.Load().withApp(appRef(app, env), nil); err == nil {
		r.cur.Store(snap)
	}
}

// RequestInfo 是适配器传给调用管道的请求信息（调用日志、traceId）。
type RequestInfo struct {
	RequestID string
	TraceID   string
	IP        string
}

type requestInfoKey struct{}

// WithRequestInfo 在 ctx 中附加请求信息。
func WithRequestInfo(ctx context.Context, info RequestInfo) context.Context {
	return context.WithValue(ctx, requestInfoKey{}, info)
}

// RequestInfoFrom 取出 ctx 中的请求信息（没有时为零值）。
func RequestInfoFrom(ctx context.Context) RequestInfo {
	info, _ := ctx.Value(requestInfoKey{}).(RequestInfo)
	return info
}

// exposed 按第 10.1.1 节通道表判定能力是否对通道暴露。
func exposed(c *Capability, ch contract.Channel) bool {
	switch ch {
	case contract.ChannelUI:
		return c.Expose.UI
	case contract.ChannelMCP, contract.ChannelAPI, contract.ChannelWorkflow, contract.ChannelAssistant, contract.ChannelAgent:
		return c.Expose.MCP
	}
	return false
}

// Invoke 执行调用管道第 ①–⑩ 步（规格第 10.5 节）。返回的错误一律是 *contract.Error。
func (r *Registry) Invoke(ctx context.Context, p *contract.Principal, capabilityID string, rawArgs json.RawMessage) (*contract.Result, error) {
	return r.invoke(ctx, p, capabilityID, rawArgs, resumeMode{})
}

// InvokeConfirmed 是确认后的执行（规格第 10.6.3 节第 4.2 步）：以冻结的 Principal 与冻结参数重新执行第 ①–⑥ 步与第 ⑧–⑩ 步，
// 跳过第 ⑦ 步（Confirm = approval 的能力此时创建审批实例）。权限和快照以执行时为准。
// 一律使用幂等键：冻结参数自带 idempotency_key 时用它，否则用 confirm:<确认 ID>。
func (r *Registry) InvokeConfirmed(ctx context.Context, p *contract.Principal, capabilityID string, frozenArgs json.RawMessage, confirmationID uuid.UUID) (*contract.Result, error) {
	return r.invoke(ctx, p, capabilityID, frozenArgs, resumeMode{confirmationID: &confirmationID})
}

// InvokeApproved 是审批通过后的执行（规格第 10.6.4 节、第 11.5.2 节）：以冻结的发起人身份重新执行第 ②–⑥ 步与第 ⑧ 步，
// 跳过第 ⑦ 步，且直接调用能力的 handler（不再创建审批实例）。权限和快照以执行时为准；幂等键一律为 idempotencyKey
// （approval:<审批实例 ID>）。实现 workflow.ApprovedCallInvoker。
func (r *Registry) InvokeApproved(ctx context.Context, p *contract.Principal, capabilityID string, frozenArgs json.RawMessage, idempotencyKey string) (*contract.Result, error) {
	return r.invoke(ctx, p, capabilityID, frozenArgs, resumeMode{approvedKey: idempotencyKey, approved: true})
}

// resumeMode 区分普通调用、确认后的执行与审批通过后的执行。
type resumeMode struct {
	confirmationID *uuid.UUID
	approved       bool
	approvedKey    string
}

// ReasonCapabilityNotFound 是第 ① 步 "能力不存在" 的 details.reason：界面调用的能力 ID 由代码给出，
// 不存在即平台缺陷，前端据此统一显示 "平台内部错误"（第 12.10.6 节、ADR-041）。
const ReasonCapabilityNotFound = "capability_not_found"

func (r *Registry) invoke(ctx context.Context, p *contract.Principal, id string, raw json.RawMessage, mode resumeMode) (*contract.Result, error) {
	start := r.deps.Now()
	info := RequestInfoFrom(ctx)
	if info.RequestID == "" {
		info.RequestID = r.deps.NewID().String()
	}
	snap := r.cur.Load() // ① 绑定注册表快照，调用结束前不变
	res, err := r.pipeline(ctx, snap, p, id, raw, mode, info)
	var ce *contract.Error
	if err != nil {
		ce = r.publicError(err, id, p, info)
		res = nil
	}
	r.logCall(p, snap, id, err, ce, start, info)
	if ce != nil {
		return nil, ce
	}
	return res, nil
}

func (r *Registry) pipeline(ctx context.Context, snap *Snapshot, p *contract.Principal, id string, raw json.RawMessage,
	mode resumeMode, info RequestInfo) (*contract.Result, error) {
	confirmationID := mode.confirmationID
	// ① 查找能力并检查暴露
	if p == nil {
		return nil, contract.Errorf(contract.CodeUnauthenticated, "未认证")
	}
	c, ok := snap.CapabilityIn(p.Env, id) // v2：应用能力按 Principal.Env 选择环境（第 3.9 节）
	if !ok || !exposed(c, p.Channel) {
		e := contract.Errorf(contract.CodeNotFound, "能力 %s 不存在", id)
		e.Details = r.notFoundDetails(p, id) // 应用有加载问题时附 appLoadError（ADR-468）
		return nil, e
	}
	// ①′ ChannelAgent 的 allowedCaps 二次收窄（第 10.1.1、20.4.2 节）：不在任务卡集合内的能力
	// 与「不存在」同一语义返回 not_found，避免模型据 forbidden 推断存在并尝试绕过。
	if p.Channel == contract.ChannelAgent && !contract.AgentCapAllowed(p.AllowedCaps, c.ID) {
		e := contract.Errorf(contract.CodeNotFound, "能力 %s 不存在", id)
		e.Details = map[string]any{"reason": ReasonCapabilityNotFound}
		return nil, e
	}
	// ② 应用状态、MCP 接入阶段与按人授权
	stage, decideHuman, err := r.checkApp(ctx, snap, c, p)
	if err != nil {
		return nil, err
	}
	// ③ scope（外部通道：MCP 中间件已检查，此处防御性重复；API 在此检查；其他通道视为拥有全部 scope）
	if p.Channel.External() && !ScopeSatisfied(p.Scopes, c.Scopes) {
		e := contract.Errorf(contract.CodeInsufficientScope, "授权范围不足")
		e.Hint = "需要以下任一 scope：" + strings.Join(c.Scopes, " ")
		e.Details = map[string]any{"requiredScopes": c.Scopes}
		return nil, e
	}
	// 确认执行：解密冻结参数中的一次性输入（SecretInput，第 10.1.1 节）
	if confirmationID != nil && len(c.SecretInput) > 0 {
		opened, err := openArgs(r.deps.Sealer, raw, c.SecretInput)
		if err != nil {
			return nil, err
		}
		raw = opened
	}
	// ④ 别名归一化与 JSON Schema 校验
	args, ae := prepareArgs(c, snap.aliasesFor(c), raw)
	if ae != nil {
		return nil, ae
	}
	// ⑤ 能力级授权
	if err := r.authorize(ctx, c, p, args.Args); err != nil {
		return nil, err
	}
	// ⑥ 限流（system 不限流）
	if r.deps.Limiter != nil && !p.IsSystem() {
		if ok, wait := r.deps.Limiter.Allow(p, c.RateClass); !ok {
			e := contract.Errorf(contract.CodeRateLimited, "调用过于频繁，请稍后重试")
			e.Retryable = true
			e.RetryAfterMs = max(wait.Milliseconds(), 1)
			return nil, e
		}
	}
	call := &contract.Call{
		CapabilityID: c.ID, Principal: p, Args: args.Args, IdempotencyKey: args.Key, ArgsHash: args.Hash,
		RequestID: info.RequestID, ConfirmationID: confirmationID, SecretInput: c.SecretInput,
	}
	if c.App != "" {
		call.SnapshotNo, _ = snap.AppSnapshotNoIn(c.App, c.Env)
	}
	// 确认前校验（能力可声明，第 10.5 节）：拒绝时不创建确认记录；确认执行、审批通过后的执行跳过
	if c.Precheck != nil && confirmationID == nil && !mode.approved {
		if err := c.Precheck(ctx, call); err != nil {
			return nil, err
		}
	}
	// ⑦ 确认闸门（确认后、审批通过后的执行跳过）
	if mode.approved {
		call.IdempotencyKey = mode.approvedKey
	} else if confirmationID == nil {
		if res, err := r.gate(ctx, c, p, call, args, stage, decideHuman); res != nil || err != nil {
			return redactReplay(c, res), err
		}
	} else if call.IdempotencyKey == "" {
		call.IdempotencyKey = "confirm:" + confirmationID.String()
	}
	// ⑧ 执行
	res, err := r.execute(ctx, c, call, mode.approved)
	if err != nil {
		return nil, err
	}
	res = redactReplay(c, res)
	// ⑨ 输出
	if !res.Replayed && (c.Confirm != contract.ConfirmApproval || mode.approved) && !r.skipOutputCheck(c) {
		if err := c.ValidateOutput(res.Value); err != nil {
			return nil, fmt.Errorf("能力 %s 的输出不符合 outputSchema: %w", c.ID, err)
		}
	}
	if c.App != "" && r.metaKey != "" {
		meta := make(map[string]any, len(res.Meta)+1)
		for k, v := range res.Meta {
			meta[k] = v
		}
		meta[r.metaKey] = map[string]any{"app": c.App, "snapshot": call.SnapshotNo}
		cp := *res
		cp.Meta = meta
		res = &cp
	}
	return res, nil
}

func (r *Registry) checkApp(ctx context.Context, snap *Snapshot, c *Capability, p *contract.Principal) (MCPStage, bool, error) {
	if err := testEnvWorkflowFallback(c, p); err != nil {
		return 0, false, err
	}
	target := GrantTarget(c)
	if c.App == "" {
		// 平台能力：只有外部服务工具（platform.ext.<prefix>.*）属于按人授权目标。
		// 第 20.4.3 节的三层控制对所有面向用户的通道生效（MCP/API/UI/助手/流程），
		// 否则用户可以从 UI 或助手绕过部门管理员的 ext 授权与 tool_filter。
		if target == "" {
			return StageWrite, false, nil
		}
		if p.ActAs != "" {
			return 0, false, contract.Errorf(contract.CodeForbidden, "只有测试版支持以角色视角试用")
		}
		g, err := r.deps.Apps.GrantLimit(ctx, p.UserID, target)
		if err != nil {
			return 0, false, fmt.Errorf("读取 MCP 访问限制: %w", err)
		}
		switch {
		case g.Stage == StageOff:
			return 0, false, contract.Errorf(contract.CodeForbidden, "未获授访问 %s 的 MCP 权限", target)
		case g.Stage == StageReadonly && c.Kind != contract.KindQuery:
			return 0, false, contract.Errorf(contract.CodeForbidden, "%s 的 MCP 接入阶段为只读，不能调用写操作", target)
		}
		if !GrantAllowsTool(g, c, snap) {
			return 0, false, contract.Errorf(contract.CodeForbidden, "当前授权不允许调用 %s", c.Title)
		}
		return g.Stage, false, nil
	}
	st, err := r.deps.Apps.AppState(ctx, c.App)
	if err != nil {
		return 0, false, fmt.Errorf("读取应用状态: %w", err)
	}
	if st.Status != AppStatusActive {
		e := contract.Errorf(contract.CodeUnavailable, "应用 %s 当前不可用（%s）", c.App, st.Status)
		e.Retryable = st.Status == "provisioning"
		return 0, false, e
	}
	decideHuman := st.ApprovalDecideConfirm != contract.ConfirmNone
	stage := st.MCPStage
	if c.Env.IsTest() {
		if !TestEnvCallable(st.TestEnvStatus) {
			e := contract.Errorf(contract.CodeUnavailable, "应用 %s 的测试版当前不可用（%s）", c.App, st.TestEnvStatus)
			e.Retryable = st.TestEnvStatus == "provisioning"
			return 0, false, e
		}
		stage = st.TestMCPStage
	}
	if p.ActAs != "" && (!c.Env.IsTest() || p.Channel.External()) {
		return 0, false, contract.Errorf(contract.CodeForbidden, "只有测试版支持以角色视角试用")
	}
	if p.Channel == contract.ChannelAgent {
		// 第 20.4.2 节第 ① 轮：Agent 工具集 = mcp_grant ∩ 应用 stage ∩ 用户角色（角色由第 ⑤ 步判定）。
		// 即使 allowedCaps 含某能力，没有 grant / 应用 stage 为 off 仍不得调用；只读阶段不能调用写操作；
		// tool_filter 仍只能进一步收窄。客户端策略不适用于任务卡（client_id=agent:<task_id>）。
		g, err := r.deps.Apps.GrantLimit(ctx, p.UserID, c.App)
		if err != nil {
			return 0, false, fmt.Errorf("读取 Agent 应用授权: %w", err)
		}
		stage = MinStage(stage, g.Stage)
		switch {
		case stage == StageOff:
			return 0, false, contract.Errorf(contract.CodeForbidden, "应用 %s 未向该任务开放", c.App)
		case stage == StageReadonly && c.Kind != contract.KindQuery:
			return 0, false, contract.Errorf(contract.CodeForbidden, "应用 %s 的接入阶段为只读，不能调用写操作", c.App)
		}
		if !GrantAllowsTool(g, c, snap) {
			return 0, false, contract.Errorf(contract.CodeForbidden, "当前授权不允许调用 %s", c.Title)
		}
		return stage, decideHuman, nil
	}
	if !p.Channel.External() {
		return stage, decideHuman, nil
	}
	limit, err := r.deps.Apps.ClientStageLimit(ctx, p.ClientID, c.App)
	if err != nil {
		return 0, false, fmt.Errorf("读取客户端策略: %w", err)
	}
	stage = MinStage(stage, limit)
	// 第 8.11.1 节：实际 stage = min(应用 stage, 客户端策略 stage, 所有匹配 MCP 访问限制的 max_stage 最小值)；
	// 访问限制只收紧（ADR-198、ADR-233）：没有匹配限制时 GrantLimit 返回 StageWrite（不收紧），生效值即应用与客户端策略的较小者。
	g, err := r.deps.Apps.GrantLimit(ctx, p.UserID, c.App)
	if err != nil {
		return 0, false, fmt.Errorf("读取 MCP 访问限制: %w", err)
	}
	stage = MinStage(stage, g.Stage)
	switch {
	case stage == StageOff:
		return 0, false, contract.Errorf(contract.CodeForbidden, "应用 %s 未对你开放 MCP 接入", c.App)
	case stage == StageReadonly && c.Kind != contract.KindQuery:
		return 0, false, contract.Errorf(contract.CodeForbidden, "应用 %s 的 MCP 接入阶段为只读，不能调用写操作", c.App)
	}
	// tool_filter 是 stage 之后的后置过滤：只能进一步收窄，不能放宽 stage（第 20.4.1 节）。
	if !GrantAllowsTool(g, c, snap) {
		return 0, false, contract.Errorf(contract.CodeForbidden, "当前授权不允许调用 %s", c.Title)
	}
	return stage, decideHuman, nil
}

// GrantTarget 返回能力对应的按人授权目标（第 20.4.1 节、第 20.4.3 节）：
// 应用能力为其应用 key；外部服务工具（platform.ext.<prefix>.*）为 ext:<prefix>；其他平台能力为空（不受按人授权约束）。
func GrantTarget(c *Capability) string {
	if c == nil {
		return ""
	}
	if c.App != "" {
		return c.App
	}
	rest, ok := strings.CutPrefix(c.ID, "platform.ext.")
	if !ok {
		return ""
	}
	prefix, tool, ok := strings.Cut(rest, ".")
	if !ok || prefix == "" || tool == "" {
		return ""
	}
	return "ext:" + prefix
}

// GrantAllowsTool 报告按人授权的合并 tool_filter 是否允许能力 c。
// 过滤条目可匹配：能力 ID、端点上该能力的 MCP 工具名（含 DSL mcp.names 改名），外部服务工具另可用工具键
// （platform.ext.<prefix>.<工具键> 的 <工具键>）。deny 优先；Allow 为 nil 表示不限，非 nil 空表示全部不允许。
func GrantAllowsTool(g GrantLimit, c *Capability, snap *Snapshot) bool {
	if c == nil {
		return true
	}
	if len(g.Deny) == 0 && g.Allow == nil {
		return true
	}
	names := []string{c.ID}
	ref := ""
	if c.App != "" {
		ref = c.App
		if c.Env.IsTest() {
			ref = c.App + "@test"
		}
	}
	if snap != nil {
		if name, ok := snap.ToolName(ref, c.ID); ok {
			names = append(names, name)
		}
	}
	if rest, ok := strings.CutPrefix(c.ID, "platform.ext."); ok {
		if _, key, ok := strings.Cut(rest, "."); ok && key != "" {
			names = append(names, key)
		}
	}
	for _, d := range g.Deny {
		if slices.Contains(names, d) {
			return false
		}
	}
	if g.Allow == nil {
		return true
	}
	for _, a := range g.Allow {
		if slices.Contains(names, a) {
			return true
		}
	}
	return false
}

// testEnvWorkflowFallback：测试环境中的流程调用其他应用或平台的非 query 能力（platform.notification.send 除外）
// 应已由 workflow 拦截（第 6.20.4 节）；此处兜底返回 forbidden。
func testEnvWorkflowFallback(c *Capability, p *contract.Principal) error {
	if p.Channel != contract.ChannelWorkflow || !p.Env.IsTest() || c.Kind == contract.KindQuery || c.ID == NotificationSendID {
		return nil
	}
	if c.App != "" && c.App == p.App {
		return nil
	}
	return contract.Errorf(contract.CodeForbidden, "测试版中的流程不能调用其他应用或平台的写操作 %s", c.ID)
}

func (r *Registry) authorize(ctx context.Context, c *Capability, p *contract.Principal, args json.RawMessage) error {
	if ok, decided := systemWorkflowAllowed(c, p); decided {
		if !ok {
			return contract.Errorf(contract.CodeForbidden, "以系统身份运行的流程只能调用本应用的能力与 %s", NotificationSendID)
		}
	} else {
		ok, err := r.deps.Decider.CanInvoke(ctx, p, c.ID)
		if err != nil {
			return fmt.Errorf("能力级授权: %w", err)
		}
		if !ok {
			return contract.Errorf(contract.CodeForbidden, "无权调用 %s", c.Title)
		}
	}
	if c.Authorize != nil {
		return c.Authorize(ctx, p, args)
	}
	return nil
}

// systemWorkflowAllowed 实现第 ⑤ 步对 ChannelWorkflow 且 system 用户的应用边界（第 11.4.2 节）。
// decided=false 表示不适用，交给 Decider。system 的隐式 rol_admin 只在 Principal.App 内有效。
func systemWorkflowAllowed(c *Capability, p *contract.Principal) (ok, decided bool) {
	if p.Channel != contract.ChannelWorkflow || !p.IsSystem() {
		return false, false
	}
	return (c.App != "" && c.App == p.App) || c.ID == NotificationSendID, true
}

// approved 为 true 时（审批已通过）直接执行 handler。
func (r *Registry) execute(ctx context.Context, c *Capability, call *contract.Call, approved bool) (res *contract.Result, err error) {
	defer func() {
		if v := recover(); v != nil {
			// 栈只写服务端日志，不放进返回给调用方的错误（防止内部细节经 HTTP 响应泄露）。
			r.deps.Logger.Error("能力 handler panic", "capability", c.ID, "panic", v, "stack", string(debug.Stack()))
			err = fmt.Errorf("能力 %s 的 handler panic: %v", c.ID, v)
		}
	}()
	if c.Confirm == contract.ConfirmApproval && !approved {
		if r.deps.Approvals == nil {
			return nil, contract.Errorf(contract.CodeUnavailable, "审批型确认暂不可用")
		}
		res, err = r.deps.Approvals.StartCapabilityApproval(ctx, call)
	} else {
		res, err = c.Handler(ctx, call)
	}
	if err == nil && res == nil {
		err = fmt.Errorf("能力 %s 的 handler 返回空结果", c.ID)
	}
	return res, err
}

// publicError 统一错误映射（规格第 10.5.1 节）：非 contract.Error 一律为 internal，不暴露内部细节。
// 所有错误都带 traceId（ADR-467）；internal 记 Error 日志，capability_not_found 记 Warn 日志（界面调用的能力不存在是平台缺陷）。
func (r *Registry) publicError(err error, id string, p *contract.Principal, info RequestInfo) *contract.Error {
	traceID := info.TraceID
	if traceID == "" {
		traceID = info.RequestID
	}
	var ce *contract.Error
	if !errors.As(err, &ce) && (errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)) {
		e := contract.Wrap(contract.CodeUnavailable, err, "请求超时或已取消")
		e.Retryable = true
		e.TraceID = traceID
		return e
	}
	ce = contract.AsError(err)
	cp := *ce // 不修改调用方的错误对象
	if cp.TraceID == "" {
		cp.TraceID = traceID
	}
	switch {
	case cp.Code == contract.CodeInternal:
		r.deps.Logger.Error("能力调用内部错误", "capability", id, "request_id", info.RequestID, "trace_id", cp.TraceID, "error", err)
	case errorReason(&cp) == ReasonCapabilityNotFound:
		env, channel := contract.EnvProd, contract.Channel("")
		if p != nil {
			env, channel = p.Env, p.Channel
		}
		r.deps.Logger.Warn("调用的能力不存在", "capability", id, "env", env.String(), "app", appOfCapability(id),
			"channel", string(channel), "reason", ReasonCapabilityNotFound, "request_id", info.RequestID, "trace_id", cp.TraceID)
	}
	return &cp
}

// errorReason 返回错误 details.reason（字符串）；没有时为空。
func errorReason(ce *contract.Error) string {
	if ce == nil {
		return ""
	}
	s, _ := ce.Details["reason"].(string)
	return s
}

// appOfCapability 返回能力 ID 的应用段（"<app>.<entity>.<verb>" 的第一段）；平台能力（platform.*）为空。
func appOfCapability(id string) string {
	app, _, _ := strings.Cut(id, ".")
	if app == string(contract.ScopePlatform) {
		return ""
	}
	return app
}

// maxCallLogMessage 是 call_log.error_message 的最大字符数（ADR-467）。
const maxCallLogMessage = 2000

// callLogMessage 返回写入调用日志的错误消息：internal 为内部原因摘要（脱敏），其他为对外 message；截断到 2000 字符。
func callLogMessage(err error, ce *contract.Error) string {
	msg := ce.Message
	if ce.Code == contract.CodeInternal && err != nil {
		msg = err.Error()
		var inner *contract.Error
		if errors.As(err, &inner) && inner.Unwrap() != nil {
			msg += ": " + inner.Unwrap().Error()
		}
		msg = redactSecrets(msg)
	}
	return truncateRunes(msg, maxCallLogMessage)
}

func (r *Registry) logCall(p *contract.Principal, snap *Snapshot, id string, err error, ce *contract.Error, start time.Time, info RequestInfo) {
	if r.deps.CallLog == nil {
		return
	}
	e := CallLogEntry{
		ID: r.deps.NewID(), At: start, CapabilityID: id, Outcome: "ok",
		DurationMs: int(r.deps.Now().Sub(start).Milliseconds()), IP: info.IP, TraceID: info.TraceID,
	}
	if e.TraceID == "" {
		e.TraceID = info.RequestID
	}
	env := contract.EnvProd
	if p != nil {
		env = p.Env
	}
	if c, ok := snap.CapabilityIn(env, id); ok {
		e.AppKey = c.App
	}
	if p != nil {
		e.UserID, e.ClientID, e.Channel, e.Env = p.UserID, p.ClientID, p.Channel, p.Env
	}
	if ce != nil {
		e.Outcome, e.ErrorCode = "error", ce.Code
		e.ErrorMessage, e.ErrorReason = callLogMessage(err, ce), truncateRunes(errorReason(ce), 200)
	}
	r.deps.CallLog.LogCall(e)
}

// ListFor 返回当前用户在通道上可用的能力（按暴露与能力级授权裁剪；只有 API 通道按 scope 裁剪，第 10.9.1 节、第 10.11 节、ADR-080）。
// app 非空时只返回该应用端点的能力（应用引用，"<key>@test" 为测试环境）；为空时返回平台与正式版的全部（平台能力在前）。
func (r *Registry) ListFor(ctx context.Context, p *contract.Principal, app string) ([]*Capability, error) {
	if p == nil {
		return nil, contract.Errorf(contract.CodeUnauthenticated, "未认证")
	}
	snap := r.cur.Load()
	var caps []*Capability
	if app == "" {
		caps = snap.All()
	} else if _, ok := snap.set(app); ok {
		caps = snap.Capabilities(app)
	}
	out := make([]*Capability, 0, len(caps))
	for _, c := range caps {
		if !exposed(c, p.Channel) {
			continue
		}
		// 开放 API 按令牌 scope 裁剪（ADR-080；MCP 的工具列表不按 scope 裁剪，第 10.9.1 节）
		if p.Channel == contract.ChannelAPI && !ScopeSatisfied(p.Scopes, c.Scopes) {
			continue
		}
		if ok, decided := systemWorkflowAllowed(c, p); decided {
			if ok {
				out = append(out, c)
			}
			continue
		}
		ok, err := r.deps.Decider.CanInvoke(ctx, p, c.ID)
		if err != nil {
			return nil, fmt.Errorf("能力级授权: %w", err)
		}
		if ok {
			out = append(out, c)
		}
	}
	return out, nil
}

// skipOutputCheck 判断是否跳过输出校验（ADR-251）：只对应用的 get / query 生效。
func (r *Registry) skipOutputCheck(c *Capability) bool {
	return r.opts.SkipRecordReadOutputCheck && c.App != "" && (c.Verb == contract.VerbGet || c.Verb == contract.VerbQuery)
}
