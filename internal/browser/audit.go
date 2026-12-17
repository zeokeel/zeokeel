package browser

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// 审计记录种类（写入 platform.audit 时放入 args.kind，第 20.6.5 节）。
const (
	// AuditKindGrant 是域级授权审计：首次对某个 origin 执行时的单独确认（kind = browser_grant，含 origin 与授权时间）。
	AuditKindGrant = "browser_grant"
	// AuditKindAction 是每条浏览器动作（evaluate / 逐次确认明细）的审计，保留完整脚本、SHA-256、URL、结果、用户与任务。
	AuditKindAction = "browser_action"
)

// 审计 outcome（与 platform.audit.outcome 的 ok/denied/error 对齐）。
const (
	OutcomeOK     = "ok"
	OutcomeDenied = "denied"
	OutcomeError  = "error"
)

// 确认种类。
const (
	// ConfirmDomainGrant 是域级授权：首次对某个 origin 执行时的单独确认（会话内有效，断开即失效）。
	ConfirmDomainGrant = "domain_grant"
	// ConfirmNetworkRequest 是逐次确认：非幂等请求或带凭据/跨源请求在执行前逐条确认。
	ConfirmNetworkRequest = "network_request"
)

// ConfirmationAudit 是一次确认决策的审计明细（并入 browser_action 审计的 result_summary.confirmations）。
type ConfirmationAudit struct {
	ApprovalID   string    `json:"approvalId"`
	Method       string    `json:"method"`
	URL          string    `json:"url"`
	ResourceType string    `json:"resourceType,omitempty"`
	Allow        bool      `json:"allow"`
	At           time.Time `json:"at"`
	// Reason 是决策原因：allowed / denied / timeout / cancelled / blocked / duplicate / no_confirmer / error / session_closed。
	Reason string `json:"reason,omitempty"`
}

// AuditRecord 是 BrowserBridge 交给平台审计写入器的完整记录（第 20.6.5、16.8 节）。
// 平台审计负责保留期（365 天）与哈希链（10.8.1 节）；Bridge 不截断脚本、不保存原始接入令牌。
type AuditRecord struct {
	// Kind 为 AuditKindAction 或 AuditKindGrant。
	Kind string
	// Action 是动作名：evaluate 或 grant。
	Action string
	// Outcome 为 OutcomeOK / OutcomeDenied / OutcomeError。
	Outcome string
	At      time.Time
	UserID  uuid.UUID
	TaskID  string
	// SessionID 是公开会话句柄（非接入令牌），用于把审计与活动时间线关联。
	SessionID    string
	Origin       string
	URL          string
	TabID        int
	RequestID    string
	Script       string // 完整脚本，不截断
	ScriptSHA256 string // 平台独立计算（不是信任扩展回传值）
	Result       json.RawMessage
	ErrorCode    string
	ErrorMessage string
	DurationMS   int
	// Confirmations 是动作执行期间的全部逐次确认决策（仅 Kind = browser_action）。
	Confirmations []ConfirmationAudit
	// GrantedAt 仅 Kind = browser_grant 使用：origin 的授权时间。
	GrantedAt time.Time
}

// Auditor 是平台审计写入接口。实现由 cmd/zeokeel 适配（写入 platform.audit 哈希链）。
// 写入失败必须返回错误：Bridge 将其视为 fail-closed（不授权、不返回未审计的成功结果、断开连接）。
type Auditor interface {
	WriteBrowserAudit(ctx context.Context, rec AuditRecord) error
}

// ConfirmationRequest 是向用户请求确认的上下文（域级授权或逐次确认）。
type ConfirmationRequest struct {
	// Kind 为 ConfirmDomainGrant 或 ConfirmNetworkRequest。
	Kind      string
	UserID    uuid.UUID
	TaskID    string
	SessionID string
	// Origin：域级授权为待授权 origin；逐次确认为页面 origin（expectedOrigin）。
	Origin    string
	RequestID string
	// ApprovalID / Method / ResourceType 仅逐次确认使用。
	ApprovalID   string
	Method       string
	ResourceType string
	// TabID 是动作所在标签页（域级授权与逐次确认都会尽量给出）。
	TabID int
	// URL：域级授权为待授权 origin；逐次确认为被拦截请求的 URL（可能跨源）。
	URL string
	// Script / ScriptSHA256 是触发本次确认的完整脚本与平台独立计算的 SHA-256，供确认页展示。
	Script       string
	ScriptSHA256 string
	// Deadline 是本次确认的截止时间；超时按拒绝处理。
	Deadline time.Time
	// Purpose 是调用方（Agent 浏览器工具）给出的业务说明，供确认卡展示（可空）。
	Purpose string
	// AfterScript 为 true 表示请求发生在脚本结束后的标签页保护期内（ADR-192）：
	// 可能来自助理留下的延迟脚本，也可能是员工自己的操作。
	AfterScript bool
}

// Confirmer 是用户确认接口（确认中心 / 用户确认 UI 适配）。
// 实现只有在用户明确允许时才能返回 (true, nil)；错误、超时或未注入 Confirmer 一律按拒绝处理。
type Confirmer interface {
	Confirm(ctx context.Context, req ConfirmationRequest) (bool, error)
}
