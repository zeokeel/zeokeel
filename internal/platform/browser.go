package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 浏览器插件（第 20.6.5、16.8 节）平台能力。
//
// 分层约束（第 3.3 节）：platform 是第 3 层，不能 import 第 1 层的 internal/browser。
// 因此本文件只定义 platform 需要的最小控制接口 BrowserBridge 与审计写入器 AppendBrowserAudit，
// 由 cmd/zeokeel 把 internal/browser.Bridge 适配注入 Deps.Browser；WSS 协议、确认流程与动作审计在 internal/browser 实现。
//
// 站点黑名单校验规则与 internal/browser/protocol.go 的 NormalizeBlockedHosts 保持一致（两侧各自强制，互为纵深；
// 平台侧负责设置读写，Bridge 侧负责协议快照与运行期校验）：主机名或 `*.` 后缀、仅小写字母/数字/连字符/点、
// 归一化尾点与 IDN（punycode），最多 1000 条。

const (
	// SettingBrowserSiteBlocklist 是浏览器插件站点黑名单的设置键（第 20.6.5 节、第 15.1.2 节）。
	SettingBrowserSiteBlocklist = "browser.site_blocklist"

	// 浏览器动作/授权写入 platform.audit 的 capability_id（不是可调用能力；用于审计检索与哈希链）。
	browserAuditCapabilityEvaluate = "platform.browser.evaluate"
	browserAuditCapabilityGrant    = "platform.browser.grant"
	browserAuditChannel            = "browser"
	browserAuditClientID           = "browser-bridge"

	browserActivityDefaultLimit = 50
	browserActivityMaxLimit     = 200
	browserSessionIDMaxLength   = 128
	browserMaxActivityCursorLen = 32
)

// 浏览器审计记录种类与 outcome（与 internal/browser.AuditRecord 的约定一致）。
const (
	BrowserAuditKindAction = "browser_action"
	BrowserAuditKindGrant  = "browser_grant"

	browserOutcomeOK     = "ok"
	browserOutcomeDenied = "denied"
	browserOutcomeError  = "error"
)

// defaultBrowserSiteBlocklist 是默认站点黑名单：银行、支付、政府类站点（第 20.6.5 节）。
// 条目为后缀（`*.` 前缀）或主机名；`chrome://`、扩展页、DevTools、`file://` 等硬禁止协议是代码级常量，
// 不在此配置、不可放宽（见 BrowserHardForbidden）。
var defaultBrowserSiteBlocklist = []string{
	// 政府与军事
	"*.gov.cn", "*.gov", "*.gov.uk", "*.gov.hk", "*.gov.tw", "*.gov.au", "*.gov.sg", "*.gov.jp", "*.mil",
	// 银行（主要银行域名；按后缀匹配覆盖子域）
	"*.icbc.com.cn", "*.ccb.com", "*.boc.cn", "*.bankofchina.com", "*.abchina.com", "*.bankcomm.com",
	"*.cmbchina.com", "*.psbc.com", "*.citicbank.com", "*.cebbank.com", "*.spdb.com.cn", "*.cib.com.cn",
	"*.hxb.com.cn", "*.cmbc.com.cn", "*.cgbchina.com.cn", "*.pingan.com", "*.bank",
	// 支付
	"*.alipay.com", "*.paypal.com", "*.wechatpay.com", "*.tenpay.com", "*.unionpay.com", "*.95516.com", "*.stripe.com",
}

// BrowserHardForbidden 返回硬禁止项（只读展示，不可通过黑名单配置修改）的副本；实现统一在 contract（与 browser 包共用）。
func BrowserHardForbidden() []string { return contract.BrowserHardForbiddenPrefixes() }

// DefaultBrowserSiteBlocklist 返回默认站点黑名单的副本。
func DefaultBrowserSiteBlocklist() []string {
	return append([]string(nil), defaultBrowserSiteBlocklist...)
}

// NormalizeBrowserSiteBlocklist 校验并归一化站点黑名单（主机名或 `*.` 后缀数组；实现统一在 contract，与 browser 包共用）。
func NormalizeBrowserSiteBlocklist(entries []string) ([]string, error) {
	return contract.NormalizeBrowserBlockedHosts(entries)
}

// ParseBrowserSiteBlocklist 解析设置值 browser.site_blocklist（JSON 字符串数组）并校验归一化。
// 供 platform.settings.update 的 validateSetting（lead 接线）与 policy.get 共用。
func ParseBrowserSiteBlocklist(raw json.RawMessage) ([]string, error) {
	var entries []string
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, errors.New("必须是字符串数组（主机名或 *. 后缀）")
	}
	if entries == nil {
		return nil, errors.New("必须是字符串数组（不能为 null）")
	}
	return NormalizeBrowserSiteBlocklist(entries)
}

func equalBrowserBlocklists(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func parseBrowserActivityCursor(raw string) (uint64, error) {
	if raw == "" {
		return 0, nil
	}
	var n uint64
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c < '0' || c > '9' {
			return 0, errors.New("cursor 必须是正整数")
		}
		if n > (1<<63)/10 {
			return 0, errors.New("cursor 过大")
		}
		n = n*10 + uint64(c-'0')
	}
	if n == 0 {
		return 0, errors.New("cursor 必须是正整数")
	}
	return n, nil
}

// ---------------------------------------------------------------------------
// 注入接口：BrowserBridge 与平台审计写入
// ---------------------------------------------------------------------------

// BrowserSessionStart 是创建浏览器桥会话的参数：会话所有者、可选 Agent 任务与站点黑名单快照。
type BrowserSessionStart struct {
	UserID       uuid.UUID
	TaskID       string
	BlockedHosts []string
}

// BrowserSessionInfo 是创建会话的结果：SessionID 是公开会话句柄；Token 是只返回一次的一次性接入令牌
// （Bridge 只在内存保存其哈希）；ConnectURL 只含 session 查询参数，不含令牌。
type BrowserSessionInfo struct {
	SessionID  string
	Token      string
	ConnectURL string
	ExpiresAt  time.Time
}

// BrowserActivityFilter 是活动时间线查询条件：From 含、To 不含（零值表示不限）。
type BrowserActivityFilter struct {
	UserID    uuid.UUID
	SessionID string
	Limit     int
	Cursor    uint64
	From      time.Time
	To        time.Time
}

// BrowserActivityItem 是活动时间线的一条记录（/me/browser 的「时间、站点、JS 摘要、结果」）。
type BrowserActivityItem struct {
	At            time.Time       `json:"at"`
	SessionID     string          `json:"sessionId,omitempty"`
	Action        string          `json:"action"`
	URL           string          `json:"url"`
	Origin        string          `json:"origin,omitempty"`
	Result        json.RawMessage `json:"result"`
	TaskID        string          `json:"taskId,omitempty"`
	ScriptSummary string          `json:"scriptSummary,omitempty"`
	ScriptSHA256  string          `json:"scriptSha256,omitempty"`
	Outcome       string          `json:"outcome,omitempty"`
	DurationMS    int             `json:"durationMs,omitempty"`
	TabID         int             `json:"tabId,omitempty"`
}

// BrowserActivityPage 是活动时间线一页：Items 最新在前；NextCursor 为空表示没有更多。
type BrowserActivityPage struct {
	Items      []BrowserActivityItem
	NextCursor string
}

// BrowserBridge 是 platform.browser.* 所需的最小浏览器桥控制接口（第 20.6.5 节）。
// 实现由 cmd/zeokeel 以 internal/browser.Bridge 适配后注入 Deps.Browser（platform 不能 import 第 1 层的 browser）。
// 会话内存态、令牌哈希、域级授权、WSS 协议、用户确认与动作审计都在 internal/browser 内完成。
type BrowserBridge interface {
	// StartSession 创建内存会话并返回连接信息；BlockedHosts 为平台设置的站点黑名单快照。
	StartSession(ctx context.Context, req BrowserSessionStart) (BrowserSessionInfo, error)
	// StopSession 停止指定会话：仅所有者或平台管理员（actorIsPlatformAdmin）可以停止；
	// 不存在、已停止或无权停止时返回 (false, nil)（调用方按不存在处理，不泄露会话是否存在）。
	StopSession(ctx context.Context, sessionID string, actor uuid.UUID, actorIsPlatformAdmin bool) (bool, error)
	// StopUserSessions 停止某用户的全部会话（/me/browser「断开全部连接」），返回停止数量。
	StopUserSessions(ctx context.Context, userID uuid.UUID) (int, error)
	// Activity 返回活动时间线一页（按完成顺序最新在前；SessionID 为空表示该用户全部会话）。
	Activity(ctx context.Context, filter BrowserActivityFilter) (BrowserActivityPage, error)
	// ApplyPolicy 把新的站点黑名单快照推送到全部已连接会话（推送失败的连接被关闭）。
	ApplyPolicy(ctx context.Context, blockedHosts []string) error
	// ListBrowserConfirmations 返回该用户未决且未过期的浏览器确认（域级授权与逐次网络请求），
	// 按 createdAt 升序（同刻按 id）；不返回其他用户的条目。
	ListBrowserConfirmations(ctx context.Context, userID uuid.UUID) ([]BrowserConfirmation, error)
	// DecideBrowserConfirmation 记录用户对一条确认的允许/拒绝决定：仅确认所有者可决定；found=false 表示不存在、
	// 非本人或已超过保留期（调用方按 not_found 处理）。已决定重复调用幂等返回当前 status；已过期返回 expired。
	DecideBrowserConfirmation(ctx context.Context, userID uuid.UUID, id string, allow bool) (status BrowserConfirmationStatus, found bool, err error)
}

// BrowserAvailability 是 BrowserBridge 可选实现的接口：桥没能启动时返回原因（如站点地址不是 https），
// 可用时返回空串。就绪清单据此显示 "需要注意"（ADR-550）。
type BrowserAvailability interface {
	BrowserUnavailable() string
}

// BrowserConfirmationAudit 是一次逐次确认决策的审计明细（并入动作审计 result_summary.confirmations）。
type BrowserConfirmationAudit struct {
	ApprovalID   string    `json:"approvalId"`
	Method       string    `json:"method"`
	URL          string    `json:"url"`
	ResourceType string    `json:"resourceType,omitempty"`
	Allow        bool      `json:"allow"`
	At           time.Time `json:"at"`
	Reason       string    `json:"reason,omitempty"`
}

// BrowserAuditRecord 是 internal/browser 交给平台审计写入器的一条完整记录（第 20.6.5、16.8 节）。
// cmd 把 browser.AuditRecord 逐字段转换为本类型后调用 Service.AppendBrowserAudit。
type BrowserAuditRecord struct {
	Kind          string
	Action        string
	Outcome       string
	At            time.Time
	UserID        uuid.UUID
	TaskID        string
	SessionID     string
	Origin        string
	URL           string
	TabID         int
	RequestID     string
	Script        string // 完整脚本（不截断）
	ScriptSHA256  string
	Result        json.RawMessage
	ErrorCode     string
	ErrorMessage  string
	DurationMS    int
	Confirmations []BrowserConfirmationAudit
	GrantedAt     time.Time
}

// AppendBrowserAudit 把一个浏览器动作或域级授权写入 platform.audit（哈希链、365 天保留由平台审计负责，第 10.8.1 节）。
//
// 映射（第 20.6.5 节审计契约 {action, url, script 全文 + SHA-256, result, userId, taskId, at}）：
//   - browser_action → capability_id = platform.browser.evaluate；args 含 kind/action/url/origin/script/scriptSha256/taskId/…；
//     result_summary 含 result/confirmations/errorCode/durationMs；
//   - browser_grant → capability_id = platform.browser.grant；args.kind = browser_grant 且含 origin 与 grantedAt。
//
// 接入令牌与连接 URL 从不进入审计；脚本全文与独立 SHA-256 由 internal/browser 提供。
func (s *Service) AppendBrowserAudit(ctx context.Context, rec BrowserAuditRecord) error {
	if rec.UserID == uuid.Nil {
		return errors.New("browser 审计缺少用户（userId）")
	}
	at := rec.At
	if at.IsZero() {
		at = s.d.Now()
	}
	validOutcome := rec.Outcome == browserOutcomeOK || rec.Outcome == browserOutcomeDenied || rec.Outcome == browserOutcomeError
	if !validOutcome {
		return fmt.Errorf("browser 审计 outcome 非法: %q", rec.Outcome)
	}
	result := rec.Result
	if len(result) == 0 {
		result = json.RawMessage("null")
	}
	if !json.Valid(result) {
		return errors.New("browser 审计 result 不是合法 JSON")
	}
	var capabilityID string
	var args, summary map[string]any
	switch rec.Kind {
	case BrowserAuditKindAction:
		if rec.Action == "" {
			return errors.New("browser 动作审计缺少 action")
		}
		capabilityID = browserAuditCapabilityEvaluate
		args = map[string]any{
			"kind": rec.Kind, "action": rec.Action, "url": rec.URL, "origin": rec.Origin,
			"sessionId": rec.SessionID, "requestId": rec.RequestID, "tabId": rec.TabID,
			"taskId": rec.TaskID, "script": rec.Script, "scriptSha256": rec.ScriptSHA256,
		}
		confs := rec.Confirmations
		if confs == nil {
			confs = []BrowserConfirmationAudit{}
		}
		summary = map[string]any{
			"outcome": rec.Outcome, "result": result, "confirmations": confs, "durationMs": rec.DurationMS,
		}
	case BrowserAuditKindGrant:
		if rec.Origin == "" {
			return errors.New("browser 授权审计缺少 origin")
		}
		if rec.GrantedAt.IsZero() {
			return errors.New("browser 授权审计缺少 grantedAt")
		}
		capabilityID = browserAuditCapabilityGrant
		grantedAt := rec.GrantedAt.UTC().Format(time.RFC3339Nano)
		args = map[string]any{
			"kind": rec.Kind, "action": "grant", "origin": rec.Origin, "url": rec.Origin,
			"grantedAt": grantedAt, "sessionId": rec.SessionID, "taskId": rec.TaskID,
		}
		summary = map[string]any{
			"outcome": rec.Outcome, "result": result, "origin": rec.Origin, "grantedAt": grantedAt,
		}
	default:
		return fmt.Errorf("browser 审计种类非法: %q", rec.Kind)
	}
	if rec.ErrorCode != "" {
		summary["errorCode"] = rec.ErrorCode
	}
	if rec.ErrorMessage != "" {
		summary["errorMessage"] = rec.ErrorMessage
	}
	argsJSON, err := json.Marshal(args)
	if err != nil {
		return fmt.Errorf("编码浏览器审计参数: %w", err)
	}
	summaryJSON, err := json.Marshal(summary)
	if err != nil {
		return fmt.Errorf("编码浏览器审计摘要: %w", err)
	}
	user := rec.UserID
	clientID := browserAuditClientID
	channel := browserAuditChannel
	var trace *string
	if rec.RequestID != "" {
		tr := rec.RequestID
		trace = &tr
	}
	var duration *int
	if rec.Kind == BrowserAuditKindAction {
		d := rec.DurationMS
		duration = &d
	}
	err = store.InTx(ctx, s.d.DB, store.TxOptions{
		Role:    store.RolePlatformRW,
		Session: store.Session{UserID: rec.UserID.String(), RequestID: rec.RequestID},
	}, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := store.AppendAudit(ctx, tx, store.PlatformAuditChain(), store.AuditEntry{
			ID: s.d.NewID(), At: at, UserID: &user, ClientID: &clientID, Channel: &channel,
			CapabilityID: capabilityID, Outcome: rec.Outcome, Args: argsJSON, ResultSummary: summaryJSON,
			TraceID: trace, DurationMS: duration,
		}); err != nil {
			return fmt.Errorf("写浏览器平台审计: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return nil
}

// ---------------------------------------------------------------------------
// 能力描述（第 10.13 节 platform.browser.*）
// ---------------------------------------------------------------------------

func (s *Service) browserSpecs() []contract.CapabilitySpec {
	policyOut := outSchema(
		`"siteBlocklist":{"type":"array","maxItems":1000,"items":{"type":"string"}},`+
			`"hardForbidden":{"type":"array","items":{"type":"string"}},`+
			`"isDefault":{"type":"boolean"},`+
			`"defaultSiteBlocklist":{"type":"array","items":{"type":"string"}},`+
			`"enabled":{"type":"boolean"},`+browserDeployOutSchema,
		"siteBlocklist", "hardForbidden", "isDefault", "defaultSiteBlocklist", "enabled")

	policyGet := querySpec("platform.browser.policy.get", "查询浏览器站点黑名单",
		"读取浏览器插件站点黑名单（设置键 browser.site_blocklist）：未设置时返回默认的银行、支付、政府类主机名。"+
			"hardForbidden 是代码级硬禁止协议（chrome://、扩展页、DevTools、file:// 等），只读展示、不可配置或放宽；"+
			"siteBlocklist 中条目为主机名或 *. 后缀，按后缀匹配覆盖子域。deploy 是企业统一部署（组策略）需要的扩展 ID 与更新地址（公开信息）。"+
			"登录用户只读（/me/browser 展示）；修改仅 platform_admin。",
		"", policyOut, s.browserPolicyGet,
		ex("读取当前站点黑名单", `{}`, ""))

	policySet := mutationSpec("platform.browser.policy.set", "修改浏览器站点黑名单",
		"修改浏览器插件站点黑名单（设置键 browser.site_blocklist）并立即推送到已连接的浏览器会话（推送失败的连接会被关闭，“断开即授权失效”）。"+
			"给出 siteBlocklist 替换名单（主机名或 *. 后缀，最多 1000 条，不支持 scheme/路径/端口），或 restoreDefault=true 恢复默认的银行、支付、政府类主机名；"+
			"二者只能给一个。硬禁止协议（chrome://、file:// 等）是代码级常量，不在此配置。"+
			"enabled 是浏览器连接总开关（browser.enabled，默认开启）：关闭后立即断开全部插件连接、拒绝新的配对，个人助理不再使用浏览器。",
		contract.RiskHigh, false,
		prop("enabled", `{"type":"boolean","description":"浏览器连接总开关；关闭即断开全部插件连接"}`)+","+
			prop("siteBlocklist", `{"type":"array","maxItems":1000,"items":{"type":"string","minLength":1,"maxLength":300}}`)+","+
			prop("restoreDefault", `{"type":"boolean","description":"为 true 时恢复默认站点黑名单；与 siteBlocklist 互斥"}`),
		policyOut, nil, s.browserPolicySet,
		ex("替换站点黑名单", `{"siteBlocklist":["*.gov.cn","*.icbc.com.cn"]}`, ""),
		ex("恢复默认站点黑名单", `{"restoreDefault":true}`, ""),
		ex("开启浏览器连接", `{"enabled":true}`, ""))

	startOut := outSchema(
		`"sessionId":{"type":"string"},"token":{"type":"string"},"connectUrl":{"type":"string"},"expiresAt":`+dateTime,
		"sessionId", "token", "connectUrl", "expiresAt")
	sessionStart := mutationSpec("platform.browser.session.start", "创建浏览器桥会话",
		"为本人（平台管理员可为指定 userId）创建浏览器桥会话，返回连接地址 wss://<publicUrl>/browser/bridge?session=<sessionId> 与一次性接入令牌 token。"+
			"token 只返回一次、不写入审计/幂等记录、不放进连接 URL；扩展在 auth 消息中携带 token 认证，Bridge 只在内存保存其哈希。"+
			"会话默认 30 分钟过期；断开连接、停止会话或服务重启即失效。taskId 可绑定本人的 Agent 任务（写入审计与活动时间线）。",
		contract.RiskMedium, false,
		prop("taskId", `{"type":"string","format":"uuid","description":"可选：绑定本人的 Agent 任务 ID（写入审计/活动的 taskId）"}`)+","+
			prop("userId", `{"type":"string","format":"uuid","description":"可选：仅平台管理员可指定，为他人创建会话"}`),
		startOut, nil, s.browserSessionStart,
		ex("为本人创建浏览器桥会话", `{}`, ""))
	sessionStart.SecretOutput = []string{"token"}
	// 仅界面可用：会话接入令牌一旦进入 MCP/模型上下文即泄露；/me/browser 生成后由用户复制给扩展。
	sessionStart.Expose = contract.Exposure{UI: true, MCP: false}

	sessionStop := mutationSpec("platform.browser.session.stop", "停止浏览器桥会话",
		"停止浏览器桥会话并断开连接：给出 sessionId 停止该会话（仅会话所有者或平台管理员；org_admin 与其他用户按不存在处理）；"+
			"省略 sessionId 断开本人的全部浏览器连接（/me/browser 顶部「断开全部连接」）。停止后接入令牌立即失效，域级授权与在途请求被清理。",
		contract.RiskLow, false,
		prop("sessionId", `{"type":"string","minLength":1,"maxLength":128,"description":"要停止的会话 ID；省略则断开本人全部连接"}`),
		outSchema(`"stopped":{"type":"integer","minimum":0}`, "stopped"), nil, s.browserSessionStop,
		ex("停止指定会话", `{"sessionId":"sess-example"}`, `{"stopped":1}`),
		ex("断开本人全部浏览器连接", `{}`, `{"stopped":0}`))

	itemSchema := `{"type":"object","properties":{` +
		`"at":` + dateTime + `,` +
		`"action":{"type":"string","enum":["evaluate","confirm","grant","guard_request","open_tab","list_tabs","user_stop",` +
		`"page_read","page_screenshot","page_wait","page_click","page_type","page_select","page_press","page_scroll","page_back","page_close"]},` +
		`"url":{"type":"string"},` +
		`"result":{},` +
		`"taskId":{"type":"string"},` +
		`"sessionId":{"type":"string"},` +
		`"origin":{"type":"string"},` +
		`"scriptSummary":{"type":"string"},` +
		`"scriptSha256":{"type":"string"},` +
		`"outcome":{"type":"string","enum":["ok","denied","error"]},` +
		`"durationMs":{"type":"integer"},` +
		`"tabId":{"type":"integer"}},"required":["at","action","url","result"]}`
	activityOut := outSchema(`"items":{"type":"array","items":`+itemSchema+`},"nextCursor":{"type":"string"}`, "items")
	activity := querySpec("platform.browser.activity", "查询浏览器活动时间线",
		"返回浏览器插件动作的活动时间线（时间、动作、站点、JS 摘要、结果、任务）：默认本人，平台管理员可传 userId 查看他人"+
			"（org_admin 不能查看他人）。按最新在前排列，用 limit 与 nextCursor 分页；result 在时间线中可能被截断（完整结果与完整脚本见平台审计）。"+
			"未启用浏览器桥时返回 unavailable。",
		prop("sessionId", `{"type":"string","minLength":1,"maxLength":128}`)+","+
			prop("userId", `{"type":"string","format":"uuid","description":"仅平台管理员可查看他人"}`)+","+
			prop("from", `{"type":"string","format":"date-time","description":"起始时间（含）"}`)+","+
			prop("to", `{"type":"string","format":"date-time","description":"结束时间（不含）"}`)+","+
			prop("limit", `{"type":"integer","minimum":1,"maximum":200,"default":50}`)+","+
			prop("cursor", `{"type":"string","maxLength":32}`),
		activityOut, s.browserActivity,
		ex("查看我最近的浏览器动作", `{"limit":20}`, ""))
	activity.Scopes = []string{"platform:read"}

	specs := []contract.CapabilitySpec{activity, policyGet, policySet, sessionStart, sessionStop}
	specs = append(specs, s.browserConfirmationSpecs()...)
	specs = append(specs, s.browserDeviceSpecs()...)
	sort.Slice(specs, func(i, j int) bool { return specs[i].ID < specs[j].ID })
	return specs
}

// ---------------------------------------------------------------------------
// policy.get / policy.set
// ---------------------------------------------------------------------------

func (s *Service) loadBrowserSiteBlocklist(ctx context.Context, c *contract.Call) ([]string, bool, error) {
	var raw json.RawMessage
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		r, err := store.GetSetting(ctx, tx, SettingBrowserSiteBlocklist)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		raw = r
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	if len(raw) == 0 {
		return DefaultBrowserSiteBlocklist(), true, nil
	}
	list, perr := ParseBrowserSiteBlocklist(raw)
	if perr != nil {
		// 存储值非法时 fail-closed：不能当成空名单放行，也不能静默回退。
		return nil, false, contract.Errorf(contract.CodeUnavailable, "站点黑名单设置 %s 格式非法：%v", SettingBrowserSiteBlocklist, perr)
	}
	return list, equalBrowserBlocklists(list, defaultBrowserSiteBlocklist), nil
}

func (s *Service) browserPatchView(list []string, isDefault bool) map[string]any {
	return map[string]any{
		"siteBlocklist":        list,
		"hardForbidden":        BrowserHardForbidden(),
		"isDefault":            isDefault,
		"defaultSiteBlocklist": DefaultBrowserSiteBlocklist(),
	}
}

func (s *Service) browserPolicyGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	list, isDefault, err := s.loadBrowserSiteBlocklist(ctx, c)
	if err != nil {
		return nil, err
	}
	enabled, err := s.BrowserEnabled(ctx)
	if err != nil {
		return nil, err
	}
	view := s.browserPatchView(list, isDefault)
	view["enabled"] = enabled
	view["deploy"] = browserDeployView()
	return result(view), nil
}

func (s *Service) browserPolicySet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		SiteBlocklist  *[]string `json:"siteBlocklist"`
		RestoreDefault bool      `json:"restoreDefault"`
		Enabled        *bool     `json:"enabled"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.RestoreDefault && in.SiteBlocklist != nil {
		return nil, validation("siteBlocklist", reasonInvalid, "restoreDefault 与 siteBlocklist 只能给一个")
	}
	if !in.RestoreDefault && in.SiteBlocklist == nil && in.Enabled == nil {
		return nil, validation("siteBlocklist", reasonInvalid, "缺少 siteBlocklist（或给出 restoreDefault: true / enabled）")
	}
	if !in.RestoreDefault && in.SiteBlocklist == nil {
		return s.browserEnabledSet(ctx, c, *in.Enabled)
	}
	var normalized []string
	if in.RestoreDefault {
		normalized = DefaultBrowserSiteBlocklist()
	} else {
		var err error
		normalized, err = NormalizeBrowserSiteBlocklist(*in.SiteBlocklist)
		if err != nil {
			return nil, validation("siteBlocklist", reasonInvalid, err.Error())
		}
	}
	isDefault := equalBrowserBlocklists(normalized, defaultBrowserSiteBlocklist)
	out := s.browserPatchView(normalized, isDefault)
	enabled, err := s.BrowserEnabled(ctx)
	if err != nil {
		return nil, err
	}
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	out["enabled"] = enabled
	auditArgs, _ := json.Marshal(map[string]any{"siteBlocklist": normalized, "restoreDefault": in.RestoreDefault, "enabled": in.Enabled})
	summary := map[string]any{"key": SettingBrowserSiteBlocklist, "count": len(normalized), "isDefault": isDefault, "enabled": enabled}
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if err := putBrowserSettingTx(ctx, tx, SettingBrowserSiteBlocklist, normalized, c.Principal.UserID.String(), s.d.Now()); err != nil {
			return nil, err
		}
		if in.Enabled != nil {
			if err := putBrowserSettingTx(ctx, tx, SettingBrowserEnabled, *in.Enabled, c.Principal.UserID.String(), s.d.Now()); err != nil {
				return nil, err
			}
		}
		return &outcome{Value: out, Ident: out, Summary: summary, AuditArgs: auditArgs}, nil
	})
	if err != nil {
		return nil, err
	}
	if devs := s.browserDevices(); devs != nil && in.Enabled != nil {
		devs.SetBrowserEnabled(ctx, *in.Enabled)
	}
	// 事务提交后再推送：避免未提交的策略影响在线会话。推送失败时设置已保存，返回错误提示管理员排查。
	if s.d.Browser != nil {
		if err := s.d.Browser.ApplyPolicy(ctx, normalized); err != nil {
			s.d.Logger.Error("推送浏览器站点黑名单失败", "error", err, "count", len(normalized))
			// 事务已提交：明确告知调用方设置已保存（Details.saved=true、Retryable=true），便于前端与平台错误区分。
			e := contract.Errorf(contract.CodeUnavailable, "站点黑名单已保存，但推送到浏览器会话失败：%v", err)
			e.Retryable = true
			e.Details = map[string]any{"saved": true}
			return nil, e
		}
	}
	return res, nil
}

// ---------------------------------------------------------------------------
// session.start / session.stop
// ---------------------------------------------------------------------------

func (s *Service) browserSessionStart(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		TaskID string     `json:"taskId"`
		UserID *uuid.UUID `json:"userId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	bridge := s.d.Browser
	if bridge == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "浏览器桥未启用")
	}
	caller := c.Principal.UserID
	target := caller
	if in.UserID != nil && *in.UserID != uuid.Nil {
		target = *in.UserID
		if target != caller {
			admin, err := s.isPlatformAdmin(ctx, caller)
			if err != nil {
				return nil, err
			}
			if !admin {
				return nil, contract.Errorf(contract.CodeForbidden, "只有平台管理员可以为他人创建浏览器会话")
			}
			sub, err := s.Subject(ctx, target)
			if err != nil {
				return nil, err
			}
			if !sub.Active {
				return nil, notFound("用户")
			}
		}
	}
	taskID := ""
	if in.TaskID != "" {
		tid, err := uuid.Parse(in.TaskID)
		if err != nil {
			return nil, validation("taskId", reasonInvalid, "taskId 必须是 uuid")
		}
		err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
			var owner uuid.UUID
			qerr := tx.QueryRow(ctx, `SELECT user_id FROM platform.agent_task WHERE id = $1`, tid).Scan(&owner)
			if errors.Is(qerr, pgx.ErrNoRows) || (qerr == nil && owner != target) {
				return notFound("任务")
			}
			return qerr
		})
		if err != nil {
			return nil, err
		}
		taskID = tid.String()
	}
	blocked, _, err := s.loadBrowserSiteBlocklist(ctx, c)
	if err != nil {
		return nil, err
	}
	var info BrowserSessionInfo
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		si, serr := bridge.StartSession(ctx, BrowserSessionStart{UserID: target, TaskID: taskID, BlockedHosts: blocked})
		if serr != nil {
			return nil, contract.Errorf(contract.CodeUnavailable, "创建浏览器会话失败：%v", serr)
		}
		info = si
		value := map[string]any{
			"sessionId": si.SessionID, "token": si.Token, "connectUrl": si.ConnectURL, "expiresAt": si.ExpiresAt,
		}
		// 幂等记录只保存公开会话句柄与过期时间：token/connectUrl 一次性返回、不落库、不进审计。
		ident := map[string]any{"sessionId": si.SessionID, "expiresAt": si.ExpiresAt}
		summary := map[string]any{
			"sessionId": si.SessionID, "expiresAt": si.ExpiresAt, "userId": target.String(), "taskId": taskID,
		}
		auditArgs, _ := json.Marshal(map[string]any{"userId": target.String(), "taskId": taskID})
		return &outcome{Value: value, Ident: ident, Summary: summary, AuditArgs: auditArgs}, nil
	})
	if err != nil {
		// 事务失败（审计/幂等写入失败等）时回滚已创建的 Bridge 会话，避免留下无审计的可用令牌。
		if info.SessionID != "" {
			if _, stopErr := bridge.StopSession(context.WithoutCancel(ctx), info.SessionID, caller, true); stopErr != nil {
				s.d.Logger.Warn("回滚浏览器会话失败", "error", stopErr, "sessionId", info.SessionID)
			}
		}
		return nil, err
	}
	return res, nil
}

func (s *Service) browserSessionStop(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		SessionID string `json:"sessionId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	bridge := s.d.Browser
	if bridge == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "浏览器桥未启用")
	}
	caller := c.Principal.UserID
	sessionID := strings.TrimSpace(in.SessionID)
	if len(sessionID) > browserSessionIDMaxLength {
		return nil, validation("sessionId", reasonInvalid, "sessionId 超过 128 字符")
	}
	// org_admin 不是平台管理员：不能替他人停止会话（Bridge 侧只认 actor 或平台管理员）。
	admin, err := s.isPlatformAdmin(ctx, caller)
	if err != nil {
		return nil, err
	}
	auditArgs, _ := json.Marshal(map[string]any{"sessionId": sessionID, "all": sessionID == ""})
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		stopped := 0
		if sessionID != "" {
			ok, serr := bridge.StopSession(ctx, sessionID, caller, admin)
			if serr != nil {
				return nil, contract.Errorf(contract.CodeUnavailable, "停止浏览器会话失败：%v", serr)
			}
			if !ok {
				return nil, notFound("浏览器会话")
			}
			stopped = 1
		} else {
			n, serr := bridge.StopUserSessions(ctx, caller)
			if serr != nil {
				return nil, contract.Errorf(contract.CodeUnavailable, "停止浏览器会话失败：%v", serr)
			}
			stopped = n
		}
		val := map[string]any{"stopped": stopped}
		return &outcome{Value: val, Ident: val, Summary: val, AuditArgs: auditArgs}, nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// ---------------------------------------------------------------------------
// activity
// ---------------------------------------------------------------------------

func (s *Service) browserActivity(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		SessionID string     `json:"sessionId"`
		UserID    *uuid.UUID `json:"userId"`
		From      *time.Time `json:"from"`
		To        *time.Time `json:"to"`
		Limit     int        `json:"limit"`
		Cursor    string     `json:"cursor"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	bridge := s.d.Browser
	if bridge == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "浏览器桥未启用")
	}
	caller := c.Principal.UserID
	target := caller
	if in.UserID != nil && *in.UserID != uuid.Nil {
		target = *in.UserID
		if target != caller {
			admin, err := s.isPlatformAdmin(ctx, caller)
			if err != nil {
				return nil, err
			}
			if !admin {
				return nil, contract.Errorf(contract.CodeForbidden, "只有平台管理员可以查看他人的浏览器活动")
			}
		}
	}
	sessionID := strings.TrimSpace(in.SessionID)
	if len(sessionID) > browserSessionIDMaxLength {
		return nil, validation("sessionId", reasonInvalid, "sessionId 超过 128 字符")
	}
	limit := in.Limit
	if limit <= 0 {
		limit = browserActivityDefaultLimit
	}
	if limit > browserActivityMaxLimit {
		limit = browserActivityMaxLimit
	}
	cursor, err := parseBrowserActivityCursor(strings.TrimSpace(in.Cursor))
	if err != nil {
		return nil, validation("cursor", reasonInvalid, err.Error())
	}
	var from, to time.Time
	if in.From != nil {
		from = *in.From
	}
	if in.To != nil {
		to = *in.To
	}
	if !from.IsZero() && !to.IsZero() && !from.Before(to) {
		return nil, validation("from", reasonInvalid, "from 必须早于 to")
	}
	page, err := bridge.Activity(ctx, BrowserActivityFilter{UserID: target, SessionID: sessionID, Limit: limit, Cursor: cursor, From: from, To: to})
	if err != nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "查询浏览器活动失败：%v", err)
	}
	items := make([]BrowserActivityItem, 0, len(page.Items))
	for _, it := range page.Items {
		if len(it.Result) == 0 {
			it.Result = json.RawMessage("{}")
		}
		items = append(items, it)
	}
	out := map[string]any{"items": items}
	if page.NextCursor != "" {
		out["nextCursor"] = page.NextCursor
	}
	return result(out), nil
}

// putBrowserSettingTx 写入浏览器设置（这些键在 settings.update 中只读，只能经 policy.set 写）。
func putBrowserSettingTx(ctx context.Context, tx pgx.Tx, key string, value any, by string, now time.Time) error {
	if err := store.PutSetting(ctx, tx, key, value, by, now); err != nil {
		return fmt.Errorf("写入设置 %s: %w", key, err)
	}
	return nil
}

// browserEnabledSet 只修改浏览器连接总开关（ADR-194）。
func (s *Service) browserEnabledSet(ctx context.Context, c *contract.Call, enabled bool) (*contract.Result, error) {
	list, isDefault, err := s.loadBrowserSiteBlocklist(ctx, c)
	if err != nil {
		return nil, err
	}
	out := s.browserPatchView(list, isDefault)
	out["enabled"] = enabled
	auditArgs, _ := json.Marshal(map[string]any{"enabled": enabled})
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if err := putBrowserSettingTx(ctx, tx, SettingBrowserEnabled, enabled, c.Principal.UserID.String(), s.d.Now()); err != nil {
			return nil, err
		}
		return &outcome{Value: out, Ident: out, Summary: map[string]any{"key": SettingBrowserEnabled, "enabled": enabled}, AuditArgs: auditArgs}, nil
	})
	if err != nil {
		return nil, err
	}
	if devs := s.browserDevices(); devs != nil {
		devs.SetBrowserEnabled(ctx, enabled)
	}
	return res, nil
}
