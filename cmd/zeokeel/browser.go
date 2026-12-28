package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/browser"
	"github.com/zeokeel/zeokeel/internal/platform"
)

var errBrowserBridgeNotReady = errors.New("浏览器桥尚未就绪")

// browserRuntime 同时实现 platform.BrowserBridge、browser.Auditor 与 browser.Confirmer。
// platform.Service 与 browser.Bridge 互相需要（Service 持有 BrowserBridge 适配器；Bridge 通过 Auditor 写 platform.audit），
// 因此先 platform.New(Deps{..., Browser: rt})，再用 rt 作为 Auditor 与 Confirmer 创建 Bridge，最后 rt.bridge.Store(br)；
// 适配器在调用时原子读取 bridge，避免启动期循环依赖（第 20.6.5 节）。
//
// 确认中心：browserRuntime 持有内存态 browser.ConfirmationQueue 并作为 browser.Confirmer 注入 Bridge；
// platform.browser.confirmation.list / decide 通过 browserRuntime 的 ListBrowserConfirmations / DecideBrowserConfirmation
// 委托该队列（能力契约见 internal/platform/browser_confirmation.go）。队列只在内存中，重启即清理。
type browserRuntime struct {
	svc    *platform.Service
	bridge atomic.Pointer[browser.Bridge]
	// disabled 表示浏览器桥被禁用（未配置 public_url / 初始化失败）。生产装配始终注入 browserRuntime，
	// 因此不能仅凭 bridge==nil 判断禁用（单测直接构造 browserRuntime 验证确认队列时 bridge 也为 nil）。
	disabled atomic.Bool
	// disabledReason 是禁用原因（就绪清单显示，ADR-550）。
	disabledReason atomic.Pointer[string]

	confirmOnce sync.Once
	confirms    *browser.ConfirmationQueue

	// 多实例共享（ADR-294）：shared 非空时待确认、在线连接与动作路由走平台库；instance 是本实例标识。
	shared    browserSharedStore
	instance  string
	pollEvery time.Duration
	// autoApprove 报告该任务是否助理免确认（ADR-500；由 wire 注入 platform.Service.AgentAutoApproveTask）：
	// 是则网页里的提交 / 修改请求直接放行，不进确认中心。
	autoApprove func(ctx context.Context, userID uuid.UUID, taskID string) bool
	// localExec 仅测试注入：替代本实例执行中继动作。
	localExec func(ctx context.Context, c browserRelayCall) (json.RawMessage, error)
}

// 编译期断言：browserRuntime 必须同时满足平台桥接口、审计写入与确认器接口。
var (
	_ platform.BrowserBridge = (*browserRuntime)(nil)
	_ browser.Auditor        = (*browserRuntime)(nil)
	_ browser.Confirmer      = (*browserRuntime)(nil)
)

// confirmationQueue 返回内存确认队列（首次调用时创建；测试可在首次使用前注入自定义队列）。
func (r *browserRuntime) confirmationQueue() *browser.ConfirmationQueue {
	r.confirmOnce.Do(func() {
		if r.confirms == nil {
			r.confirms = browser.NewConfirmationQueue(browser.ConfirmationQueueOptions{})
		}
	})
	return r.confirms
}

// Confirm 实现 browser.Confirmer：登记待确认条目并阻塞等待用户 Decide、ctx 取消或到期（到期/取消返回 false，绝不自动放行）。
func (r *browserRuntime) Confirm(ctx context.Context, req browser.ConfirmationRequest) (bool, error) {
	if req.Kind == browser.ConfirmNetworkRequest && req.TaskID != "" && r.autoApprove != nil && r.autoApprove(ctx, req.UserID, req.TaskID) {
		return true, nil
	}
	if r.shared != nil {
		return r.sharedConfirm(ctx, req)
	}
	return r.confirmationQueue().Confirm(ctx, req)
}

// ListBrowserConfirmations 实现 platform.BrowserBridge：返回当前用户未决且未过期的确认（按 createdAt 升序）。
func (r *browserRuntime) ListBrowserConfirmations(ctx context.Context, userID uuid.UUID) ([]platform.BrowserConfirmation, error) {
	if r.disabled.Load() {
		// 桥被禁用（未配置 public_url / 初始化失败）：确认中心不可用，不能假装“没有待确认请求”。
		return nil, errBrowserBridgeNotReady
	}
	if r.shared != nil {
		return r.sharedListConfirmations(ctx, userID)
	}
	pending := r.confirmationQueue().List(userID)
	out := make([]platform.BrowserConfirmation, 0, len(pending))
	for _, p := range pending {
		out = append(out, platform.BrowserConfirmation{
			ID: p.ID, Kind: p.Kind, UserID: p.UserID, SessionID: p.SessionID, TaskID: p.TaskID,
			Origin: p.Origin, URL: p.URL, Method: p.Method, ResourceType: p.ResourceType, TabID: p.TabID,
			Script: p.Script, ScriptSHA256: p.ScriptSHA256, CreatedAt: p.CreatedAt, ExpiresAt: p.ExpiresAt,
			Purpose: p.Purpose, AfterScript: p.AfterScript,
		})
	}
	return out, nil
}

// DecideBrowserConfirmation 实现 platform.BrowserBridge：记录用户决定；found=false 表示不存在/非本人（非本人按不存在处理）。
func (r *browserRuntime) DecideBrowserConfirmation(ctx context.Context, userID uuid.UUID, id string, allow bool) (platform.BrowserConfirmationStatus, bool, error) {
	if r.disabled.Load() {
		return "", false, errBrowserBridgeNotReady
	}
	if r.shared != nil {
		st, found, err := r.shared.DecideSharedBrowserConfirmation(ctx, userID, id, allow)
		return platform.BrowserConfirmationStatus(st), found, err
	}
	status, found := r.confirmationQueue().Decide(userID, id, allow)
	if !found {
		return "", false, nil
	}
	return platform.BrowserConfirmationStatus(status), true, nil
}

// CloseBridge 关闭浏览器桥（优雅退出/测试清理）：断开全部连接、清理会话/在途请求/授权与待确认。
func (r *browserRuntime) CloseBridge() error {
	if b := r.bridge.Load(); b != nil {
		return b.Close()
	}
	return nil
}

func (r *browserRuntime) StartSession(ctx context.Context, req platform.BrowserSessionStart) (platform.BrowserSessionInfo, error) {
	b := r.bridge.Load()
	if b == nil {
		return platform.BrowserSessionInfo{}, errBrowserBridgeNotReady
	}
	info, err := b.StartSession(ctx, browser.StartSessionRequest{UserID: req.UserID, TaskID: req.TaskID, BlockedHosts: req.BlockedHosts})
	if err != nil {
		return platform.BrowserSessionInfo{}, err
	}
	return platform.BrowserSessionInfo{SessionID: info.SessionID, Token: info.Token, ConnectURL: info.ConnectURL, ExpiresAt: info.ExpiresAt}, nil
}

func (r *browserRuntime) StopSession(ctx context.Context, sessionID string, actor uuid.UUID, actorIsPlatformAdmin bool) (bool, error) {
	b := r.bridge.Load()
	if b == nil {
		return false, errBrowserBridgeNotReady
	}
	return b.StopSession(ctx, sessionID, actor, actorIsPlatformAdmin)
}

func (r *browserRuntime) StopUserSessions(ctx context.Context, userID uuid.UUID) (int, error) {
	n, err := r.localStopUser(ctx, userID)
	if err != nil || r.shared == nil {
		return n, err
	}
	// 其他实例上的连接经中继断开（ADR-294）。
	for _, inst := range r.otherInstances(ctx, userID, uuid.Nil) {
		var m int
		if r.relay(ctx, inst, browserRelayCall{Kind: "stop_user", UserID: userID}, time.Now().Add(10*time.Second), &m) == nil {
			n += m
		}
	}
	return n, nil
}

func (r *browserRuntime) localStopUser(ctx context.Context, userID uuid.UUID) (int, error) {
	b := r.bridge.Load()
	if b == nil {
		return 0, errBrowserBridgeNotReady
	}
	return b.StopUserSessions(ctx, userID)
}

func (r *browserRuntime) Activity(ctx context.Context, filter platform.BrowserActivityFilter) (platform.BrowserActivityPage, error) {
	b := r.bridge.Load()
	if b == nil {
		return platform.BrowserActivityPage{}, errBrowserBridgeNotReady
	}
	page, err := b.Activity(ctx, browser.ActivityFilter{
		UserID: filter.UserID, SessionID: filter.SessionID, Limit: filter.Limit, Cursor: filter.Cursor,
		From: filter.From, To: filter.To,
	})
	if err != nil {
		return platform.BrowserActivityPage{}, err
	}
	out := platform.BrowserActivityPage{Items: make([]platform.BrowserActivityItem, 0, len(page.Items)), NextCursor: page.NextCursor}
	for _, it := range page.Items {
		out.Items = append(out.Items, platform.BrowserActivityItem{
			At: it.At, SessionID: it.SessionID, Action: it.Action, URL: it.URL, Origin: it.Origin, Result: it.Result,
			TaskID: it.TaskID, ScriptSummary: it.ScriptSummary, ScriptSHA256: it.ScriptSHA256, Outcome: it.Outcome,
			DurationMS: it.DurationMS, TabID: it.TabID,
		})
	}
	return out, nil
}

func (r *browserRuntime) ApplyPolicy(ctx context.Context, blockedHosts []string) error {
	b := r.bridge.Load()
	if b == nil {
		// 桥被禁用（未配置 public_url / 初始化失败）时没有已连接会话可推送；黑名单已保存，不应当报“推送失败”。
		return nil
	}
	return b.ApplyPolicy(ctx, blockedHosts)
}

// WriteBrowserAudit 实现 browser.Auditor：把动作/域级授权写 platform.audit 哈希链
// （完整脚本 + SHA-256 + URL + 结果 + 用户 + 任务；365 天保留归平台审计）。
func (r *browserRuntime) WriteBrowserAudit(ctx context.Context, rec browser.AuditRecord) error {
	out := platform.BrowserAuditRecord{
		Kind: rec.Kind, Action: rec.Action, Outcome: rec.Outcome, At: rec.At, UserID: rec.UserID, TaskID: rec.TaskID,
		SessionID: rec.SessionID, Origin: rec.Origin, URL: rec.URL, TabID: rec.TabID, RequestID: rec.RequestID,
		Script: rec.Script, ScriptSHA256: rec.ScriptSHA256, Result: rec.Result, ErrorCode: rec.ErrorCode,
		ErrorMessage: rec.ErrorMessage, DurationMS: rec.DurationMS, GrantedAt: rec.GrantedAt,
	}
	for _, c := range rec.Confirmations {
		out.Confirmations = append(out.Confirmations, platform.BrowserConfirmationAudit{
			ApprovalID: c.ApprovalID, Method: c.Method, URL: c.URL, ResourceType: c.ResourceType,
			Allow: c.Allow, At: c.At, Reason: c.Reason,
		})
	}
	return r.svc.AppendBrowserAudit(ctx, out)
}

// Handler 返回 WSS 处理器（挂到 /browser/bridge；桥未就绪时 404）。
func (r *browserRuntime) Handler() http.Handler {
	b := r.bridge.Load()
	if b == nil {
		return http.NotFoundHandler()
	}
	return b.Handler()
}

// setupBrowser 创建 Bridge（在 registerInstance 中 platform.New 之后调用）。
// 未配置 server.public_url 时禁用浏览器插件（platform.browser.* 返回 unavailable，黑名单配置仍可用）。
func (w *wiring) setupBrowser(env *serveEnv) {
	if w.browser == nil || w.platform == nil {
		return
	}
	rt := w.browser
	rt.svc = w.platform
	platform.BrowserExtensionVersion = browserextVersion()
	if strings.TrimSpace(env.cfg.Server.PublicURL) == "" {
		rt.disable(browserDisabledReason("", nil))
		env.log.Warn("未配置 server.public_url，浏览器插件桥未启用")
		return
	}
	// 启动时载入站点黑名单与浏览器连接总开关（ADR-194）；读取失败按默认黑名单、开启处理并记录。
	blocked, enabled, perr := w.platform.BrowserStartupPolicy(context.Background())
	if perr != nil {
		env.log.Warn("读取浏览器策略失败，按默认策略启动", "error", perr)
	}
	br, err := browser.New(browser.Options{
		PublicURL:    env.cfg.Server.PublicURL,
		BlockedHosts: blocked,
		Devices:      browserDeviceStore{svc: w.platform},
		// 平台自身页面不允许插件操作（ADR-193）；临时会话的域级授权等员工 2 分钟（助理任务的站点授权在对话里问，最长 8 小时，ADR-293）。
		PlatformHost: browserPublicHost(env.cfg.Server.PublicURL),
		GrantTimeout: 2 * time.Minute,
		Auditor:      rt,
		// Confirmer：生产确认中心（内存待确认队列）。域级授权与逐次确认都会登记为 pending，由用户在
		// /me/browser 经 platform.browser.confirmation.list/decide 允许后才放行；到期/取消/拒绝一律 false（绝不自动放行）。
		Confirmer: rt,
		Logger:    env.log,
		// 多实例共享（ADR-294）：连接码与在线状态写平台库。
		Pairings:   browserPairingStore{svc: w.platform},
		Presence:   browserPresenceStore{svc: w.platform},
		InstanceID: w.instanceID.String(),
	})
	if err != nil {
		rt.disable(browserDisabledReason(env.cfg.Server.PublicURL, err))
		env.log.Error("初始化浏览器插件桥失败，浏览器插件功能不可用", "error", err)
		return
	}
	br.SetEnabled(enabled)
	rt.shared, rt.instance = w.platform, w.instanceID.String()
	rt.bridge.Store(br)
	env.spawn("browser-relay", rt.relayLoop)
	env.spawn("browser-bridge", func(ctx context.Context) error {
		<-ctx.Done()
		return rt.CloseBridge()
	})
}

// disable 禁用浏览器桥并记录原因。
func (r *browserRuntime) disable(reason string) {
	r.disabledReason.Store(&reason)
	r.disabled.Store(true)
}

// BrowserUnavailable 实现 platform.BrowserAvailability：桥被禁用时返回原因，否则为空串（ADR-550）。
func (r *browserRuntime) BrowserUnavailable() string {
	if !r.disabled.Load() {
		return ""
	}
	if p := r.disabledReason.Load(); p != nil && *p != "" {
		return *p
	}
	return "浏览器插件桥未启用"
}

// browserDisabledReason 把桥未能启动的情况写成管理员能处理的说明。
func browserDisabledReason(publicURL string, err error) string {
	u := strings.TrimSpace(publicURL)
	switch {
	case u == "":
		return "没有配置站点地址（server.public_url），浏览器插件无法连接"
	case strings.HasPrefix(strings.ToLower(u), "http://"):
		return "站点地址是 http，浏览器插件只能通过 https 连接：把站点地址（compose 的 x-site-url）改成 https 域名后重启"
	case err != nil:
		return "浏览器插件桥启动失败：" + err.Error()
	}
	return "浏览器插件桥未启用"
}

// browserPublicHost 返回 server.public_url 的主机名。
func browserPublicHost(publicURL string) string {
	u, err := url.Parse(strings.TrimSpace(publicURL))
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}
