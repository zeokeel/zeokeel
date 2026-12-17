package platform

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 浏览器确认中心（task-10 / 第 20.6.5、16.8 节）：让 /me/browser 展示并决定域级授权与逐次网络确认。
//
// 能力（均仅界面，与 confirmation.view/decide 一致：Tier=hidden、Expose{UI:true,MCP:false}、Authorize 仅 ChannelUI）：
//   - platform.browser.confirmation.list：只返回当前登录用户未决且未过期的确认；
//   - platform.browser.confirmation.decide：仅确认所有者可决定（非本人/不存在按 not_found），已决重复调用幂等返回当前 status，已过期返回 expired。
//
// 待确认队列本身在 internal/browser.ConfirmationQueue（cmd/zeokeel 的 browserRuntime 持有并实现 platform.BrowserBridge
// 的这两个方法；platform 不能 import 第 1 层的 browser）。数据仅在进程内存中，重启/断开即清理。

const (
	// browserAuditCapabilityConfirmationDecide 是用户决定浏览器确认时写入 platform.audit 的 capability_id
	// （能力调用审计；完整的确认结果明细另由 bridge 写入 platform.browser.evaluate 动作审计的 confirmations）。
	browserAuditCapabilityConfirmationDecide = "platform.browser.confirmation.decide"

	// 确认条目长度上限（不透明字符串；network_request 为 sessionId:approvalId）。
	browserConfirmationIDMaxLength = 300
)

// 确认种类（与 browser.ConfirmDomainGrant / ConfirmNetworkRequest 取值一致）。
const (
	BrowserConfirmationKindDomainGrant    = "domain_grant"
	BrowserConfirmationKindNetworkRequest = "network_request"
)

// BrowserConfirmationStatus 是用户决定后的确认状态（与 browser.ConfirmationQueue 的终态一致）。
type BrowserConfirmationStatus string

const (
	BrowserConfirmationAllowed BrowserConfirmationStatus = "allowed"
	BrowserConfirmationDenied  BrowserConfirmationStatus = "denied"
	BrowserConfirmationExpired BrowserConfirmationStatus = "expired"
)

// BrowserConfirmation 是一条待确认的浏览器动作：
//   - 域级授权（domain_grant）：首次对某 origin 执行脚本前的一次性确认；origin=url=被授权 origin；
//   - 逐次网络请求（network_request）：扩展在脚本执行期间拦截到非幂等/跨源请求时逐条确认；url=被拦截请求 URL，origin=页面 origin。
//
// ID 是不透明字符串：domain_grant 为 bconf_<uuid>；network_request 为 <sessionId>:<approvalId>（跨会话不碰撞）。
// UserID 仅用于归属过滤，不进入对外输出（json:"-"）；Script 为完整脚本（不截断），供确认页展示。
type BrowserConfirmation struct {
	ID           string    `json:"id"`
	Kind         string    `json:"kind"`
	UserID       uuid.UUID `json:"-"`
	SessionID    string    `json:"sessionId"`
	TaskID       string    `json:"taskId,omitempty"`
	Origin       string    `json:"origin"`
	URL          string    `json:"url"`
	Method       string    `json:"method,omitempty"`
	ResourceType string    `json:"resourceType,omitempty"`
	TabID        int       `json:"tabId,omitempty"`
	Script       string    `json:"script"`
	ScriptSHA256 string    `json:"scriptSha256"`
	// Purpose 是 Agent 浏览器工具给出的业务说明；AfterScript 表示请求在脚本结束后（保护期内）才发出（ADR-192、193）。
	Purpose     string    `json:"purpose,omitempty"`
	AfterScript bool      `json:"afterScript,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
	ExpiresAt   time.Time `json:"expiresAt"`
}

// BrowserConfirmationDecide 是一次 decide 的结果：Status 为 allowed / denied / expired；
// Found=false 表示 id 不存在、非本人或已超过保留期（handler 按 not_found 处理，不泄露存在性）。
type BrowserConfirmationDecide struct {
	Status BrowserConfirmationStatus
	Found  bool
}

func validateBrowserConfirmationID(id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("id 不能为空或全为空白")
	}
	if utf8.RuneCountInString(id) > browserConfirmationIDMaxLength {
		return fmt.Errorf("id 超过 %d 字符", browserConfirmationIDMaxLength)
	}
	for _, r := range id {
		if unicode.IsControl(r) {
			return errors.New("id 不能包含控制字符")
		}
	}
	return nil
}

func validBrowserConfirmationKind(kind string) bool {
	return kind == BrowserConfirmationKindDomainGrant || kind == BrowserConfirmationKindNetworkRequest
}

func validBrowserConfirmationStatus(status BrowserConfirmationStatus) bool {
	return status == BrowserConfirmationAllowed || status == BrowserConfirmationDenied || status == BrowserConfirmationExpired
}

// browserConfirmationSpecs 返回浏览器确认中心的两个仅界面能力（第 10.13 节 platform.browser.confirmation.*）。
func (s *Service) browserConfirmationSpecs() []contract.CapabilitySpec {
	item := `{"type":"object","properties":{` +
		`"id":{"type":"string","minLength":1,"maxLength":300,"description":"不透明确认 ID：domain_grant 为 bconf_<uuid>，network_request 为 <sessionId>:<approvalId>"},` +
		`"kind":{"type":"string","enum":["domain_grant","network_request"]},` +
		`"sessionId":{"type":"string","description":"公开会话句柄（非接入令牌）"},` +
		`"taskId":{"type":"string","description":"触发动作的 Agent 任务（可空）"},` +
		`"origin":{"type":"string","description":"domain_grant：待授权 origin；network_request：页面 origin"},` +
		`"url":{"type":"string","description":"domain_grant：同 origin；network_request：被拦截请求 URL（可能跨源）"},` +
		`"method":{"type":"string","description":"仅 network_request：HTTP 方法（大写，如 POST）"},` +
		`"resourceType":{"type":"string","description":"仅 network_request：资源类型（如 XHR/Fetch）"},` +
		`"tabId":{"type":"integer","description":"动作所在标签页"},` +
		`"script":{"type":"string","description":"触发本次确认的完整脚本（不截断）"},` +
		`"scriptSha256":{"type":"string","description":"平台独立计算的脚本 SHA-256"},` +
		`"purpose":{"type":"string","description":"助理给出的业务说明（如「读取客户列表」）"},` +
		`"afterScript":{"type":"boolean","description":"请求在脚本结束后（保护期内）才发出"},` +
		`"createdAt":` + dateTime + `,` +
		`"expiresAt":` + dateTime + `},` +
		`"required":["id","kind","sessionId","origin","url","script","scriptSha256","createdAt","expiresAt"]}`
	listOut := outSchema(`"items":{"type":"array","items":`+item+`}`, "items")
	list := querySpec("platform.browser.confirmation.list", "查询待确认的浏览器动作",
		"读取当前登录用户未决且未过期的浏览器确认（域级授权与逐次网络请求），供 /me/browser 展示并决定。"+
			"只返回本人条目；按 createdAt 升序（同刻按 id）。domain_grant 的 origin/url 为待授权 origin；"+
			"network_request 的 origin 为页面 origin、url 为被拦截请求 URL（可能跨源），并给出 method/resourceType/tabId。"+
			"script 为完整脚本（不截断），scriptSha256 为平台独立计算的 SHA-256；expiresAt 用于显示剩余时间（默认 createdAt+20s）。"+
			"仅界面可用（不暴露 MCP）。",
		"", listOut, s.browserConfirmationList,
		ex("查询我待确认的浏览器动作", `{}`, `{"items":[]}`))
	uiOnly(&list)

	decideOut := outSchema(`"id":{"type":"string"},"status":{"type":"string","enum":["allowed","denied","expired"]}`, "id", "status")
	decide := mutationSpec("platform.browser.confirmation.decide", "决定浏览器确认",
		"允许或拒绝一条待确认的浏览器动作（域级授权或逐次网络请求）。仅确认所有者可决定；不存在或非本人返回 not_found（不泄露存在性）。"+
			"allow=true 仅放行本次确认（域级授权在本会话内对该 origin 生效；逐次请求仅放行该条请求），绝不会自动放行。"+
			"已决定重复调用幂等返回当前 status（allowed/denied），不重复放行；已过期返回 expired（tombstone 保留 2 分钟内仍返回 expired，之后 not_found）。"+
			"决定会唤醒正在等待的浏览器动作；逐次确认决策并入浏览器动作审计的 confirmations，域级授权决策写入 browser_grant 审计与活动时间线。仅界面可用（不暴露 MCP）。",
		contract.RiskMedium, false,
		prop("id", `{"type":"string","minLength":1,"maxLength":300,"description":"待确认动作的 id（来自 confirmation.list，不透明字符串）"}`)+","+
			prop("allow", `{"type":"boolean","description":"true=允许（仅本次/本会话该 origin）；false=拒绝"}`),
		decideOut, []string{"id", "allow"}, s.browserConfirmationDecide,
		ex("允许一条域级授权", `{"id":"bconf_example","allow":true}`, `{"id":"bconf_example","status":"allowed"}`),
		ex("拒绝一条逐次网络请求", `{"id":"sess-example:r-1|1","allow":false}`, `{"id":"sess-example:r-1|1","status":"denied"}`))
	uiOnly(&decide)

	return []contract.CapabilitySpec{list, decide}
}

// browserConfirmationList 返回当前登录用户未决且未过期的浏览器确认。
func (s *Service) browserConfirmationList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	bridge := s.d.Browser
	if bridge == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "浏览器桥未启用")
	}
	items, err := bridge.ListBrowserConfirmations(ctx, c.Principal.UserID)
	if err != nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "查询浏览器确认失败：%v", err)
	}
	if items == nil {
		items = []BrowserConfirmation{}
	}
	out := make([]BrowserConfirmation, 0, len(items))
	for _, it := range items {
		if !validBrowserConfirmationKind(it.Kind) {
			return nil, fmt.Errorf("浏览器确认返回了未知 kind %q", it.Kind)
		}
		out = append(out, it)
	}
	return result(map[string]any{"items": out}), nil
}

// browserConfirmationDecide 记录用户对一条确认的允许/拒绝决定。
// 非本人/不存在 → not_found；已决定 → 幂等返回当前 status；已过期 → 返回 expired。
func (s *Service) browserConfirmationDecide(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID    string `json:"id"`
		Allow *bool  `json:"allow"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if err := validateBrowserConfirmationID(in.ID); err != nil {
		return nil, validation("id", reasonInvalid, err.Error())
	}
	if in.Allow == nil {
		return nil, validation("allow", reasonRequired, "缺少 allow（必须为 true 或 false）")
	}
	bridge := s.d.Browser
	if bridge == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "浏览器桥未启用")
	}
	allow := *in.Allow
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		status, found, derr := bridge.DecideBrowserConfirmation(ctx, c.Principal.UserID, in.ID, allow)
		if derr != nil {
			return nil, contract.Errorf(contract.CodeUnavailable, "处理浏览器确认失败：%v", derr)
		}
		if !found {
			// 非本人与不存在同样处理：不泄露该 id 是否存在。
			return nil, notFound("确认")
		}
		if !validBrowserConfirmationStatus(status) {
			return nil, fmt.Errorf("浏览器确认返回了未知状态 %q", status)
		}
		val := map[string]any{"id": in.ID, "status": string(status)}
		return &outcome{Value: val, Ident: val, Summary: val}, nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}
