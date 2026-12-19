package registry

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// AppStatusActive 是应用可调用的状态（platform.app.status，规格第 4.5 节）。
const AppStatusActive = "active"

// AppState 是第 ② 步需要的应用状态。
type AppState struct {
	Status   string   // provisioning | active | disabled | deleting | deleted
	MCPStage MCPStage // Application.spec.mcp.stage
	// ApprovalDecideConfirm 是 Application.spec.mcp.approvalDecideConfirm；空值按默认 human 处理（第 11.5.3 节）。
	ApprovalDecideConfirm contract.ConfirmPolicy
	// TestEnvStatus 是 platform.app.test_env_status（v2，第 6.20.1 节）；Env = test 的调用只在
	// ready / syncing / blocked / failed 时可调用。
	TestEnvStatus string
	// TestMCPStage 是测试环境运行的草稿中的 Application.spec.mcp.stage（第 6.20.3 节）。
	TestMCPStage MCPStage
}

// TestEnvCallable 报告测试环境状态是否可调用（以最近一次成功同步的快照运行，第 10.5 节第 ② 步）。
func TestEnvCallable(status string) bool {
	switch status {
	case "ready", "syncing", "blocked", "failed":
		return true
	}
	return false
}

// GrantLimit 是 MCP 按人授权（platform.mcp_grant，规格第 8.11.1 节、第 20.4.1 节）对用户访问某个应用
// 或外部服务（target = "ext:<prefix>"）的合并限制。
type GrantLimit struct {
	// Stage 为所有匹配 grant 的 max_stage 最小值；没有任何匹配 grant 时为 StageWrite（授权只收紧，ADR-198）。
	Stage MCPStage
	// Allow 为 nil 表示不做工具白名单限制；非 nil（含空切片）表示只允许列出的条目（空 = 全部不允许）。
	// 条目可匹配能力 ID、MCP 工具名或外部工具键；Deny 中的条目一律拒绝（deny 优先）。
	Allow []string
	Deny  []string
}

// AppStates 提供应用状态、MCP 客户端策略与按人授权（规格第 10.5 节第 ② 步、第 10.9.3 节、第 8.11.1 节）。
// 由 platform / snapshot 组装后注入。
type AppStates interface {
	// AppState 返回应用状态；应用不存在时返回 contract.Error（not_found）。
	AppState(ctx context.Context, app string) (AppState, error)
	// ClientStageLimit 返回平台设置 mcp.client_policy 允许该客户端访问该应用的最高阶段；
	// 没有策略时返回 StageWrite，应用不在允许列表中时返回 StageOff。
	ClientStageLimit(ctx context.Context, clientID, app string) (MCPStage, error)
	// GrantLimit 返回用户对 target（应用 key 或 ext:<prefix>）的按人授权合并限制；
	// 没有任何匹配 grant 时 Stage 为 StageWrite（授权只收紧，不收紧即取应用 stage）。
	GrantLimit(ctx context.Context, userID uuid.UUID, target string) (GrantLimit, error)
}

// Decider 是第 ⑤ 步的能力级授权（规格第 8.11 节）。由 authz 实现、cmd/zeokeel 注入。
// 平台能力按第 8.11 节的表；应用能力判定用户在该应用存在授予此动作的权限条目（行级、字段级、when 在 handler 内判定）。
type Decider interface {
	CanInvoke(ctx context.Context, p *contract.Principal, capabilityID string) (bool, error)
}

// RateLimiter 是第 ⑥ 步的调用频率限制（规格第 8.12 节）。返回 false 时附带建议的重试等待时间。
type RateLimiter interface {
	Allow(p *contract.Principal, class contract.RateClass) (ok bool, retryAfter time.Duration)
}

// ServiceAccounts 判断用户是否为服务账号（服务账号无法完成人工确认，规格第 10.6.1 节）。
type ServiceAccounts interface {
	IsServiceAccount(ctx context.Context, userID uuid.UUID) (bool, error)
}

// ApprovalStarter 为 Confirm = approval 的能力创建审批实例（规格第 10.6.4 节），由 workflow 实现。
// 返回 {"status": "pending_approval", "approvalInstanceId": "..."}。
type ApprovalStarter interface {
	StartCapabilityApproval(ctx context.Context, call *contract.Call) (*contract.Result, error)
}

// ConfirmationStatus 是 platform.pending_confirmation.status（规格第 4.5.5 节）。
type ConfirmationStatus string

const (
	ConfirmationPending  ConfirmationStatus = "pending"
	ConfirmationApproved ConfirmationStatus = "approved"
	ConfirmationExecuted ConfirmationStatus = "executed"
	ConfirmationFailed   ConfirmationStatus = "failed"
	ConfirmationRejected ConfirmationStatus = "rejected"
	ConfirmationExpired  ConfirmationStatus = "expired"
)

// PendingConfirmation 对应 platform.pending_confirmation 的一行（规格第 4.5.5 节、第 10.6.3 节）。
type PendingConfirmation struct {
	ID       uuid.UUID
	UserID   uuid.UUID
	ClientID string
	Scopes   []string
	Channel  contract.Channel
	Env      contract.Env // v2：冻结的环境，确认后在该环境中执行（第 6.20.3 节）
	// AllowedCaps / AgentOrigin：仅 ChannelAgent；确认后重跑管道时保留 ①′ 范围与来源判定。
	AllowedCaps []string
	AgentOrigin string
	// CapabilityID 与冻结参数（归一化参数，带 idempotency_key 时包含它）。
	CapabilityID   string
	Args           json.RawMessage
	ArgsHash       string
	SnapshotNo     int64 // 应用快照号；平台能力为 0（存储为 NULL）
	Preview        string
	Risk           contract.Risk
	Status         ConfirmationStatus
	RequiresReauth bool
	CreatedAt      time.Time
	ExpiresAt      time.Time
	DecidedAt      *time.Time
	Result         json.RawMessage
}

// IdempotencyStatus 是幂等行状态（规格第 10.7 节）。
type IdempotencyStatus string

const (
	IdempotencyConfirming IdempotencyStatus = "confirming"
	IdempotencyPending    IdempotencyStatus = "pending"
	IdempotencyDone       IdempotencyStatus = "done"
)

// IdempotencyKey 是幂等表主键。
type IdempotencyKey struct {
	PrincipalID  uuid.UUID
	ClientID     string
	CapabilityID string
	Key          string
}

// IdempotencyRow 是幂等表的一行（app_<key>_sys.idempotency 或 platform.idempotency）。
type IdempotencyRow struct {
	IdempotencyKey
	ArgsHash       string
	Status         IdempotencyStatus
	ConfirmationID *uuid.UUID
	Result         json.RawMessage
}

// ConfirmStore 是确认闸门（第 ⑦ 步）需要的存储（规格第 10.6.3 节第 1 步）。
// app 为空表示平台能力（platform.idempotency，平台事务）；否则为应用能力（app_<key>_sys.idempotency，zeokeel_app_<key>_rw 事务）。
type ConfirmStore interface {
	// CreateConfirmation 在平台事务中插入 pending_confirmation。
	CreateConfirmation(ctx context.Context, c *PendingConfirmation) error
	// GetConfirmation 读取确认；不存在时返回 (nil, nil)。
	GetConfirmation(ctx context.Context, id uuid.UUID) (*PendingConfirmation, error)
	// ExpireConfirmation 把仍为 pending 的确认置为 expired。
	ExpireConfirmation(ctx context.Context, id uuid.UUID) error
	// GetIdempotency 读取幂等行；不存在时返回 (nil, nil)。
	GetIdempotency(ctx context.Context, app string, k IdempotencyKey) (*IdempotencyRow, error)
	// InsertConfirmingIdempotency 以 INSERT … ON CONFLICT DO NOTHING 写入 status = confirming 的行；
	// 插入成功返回 (nil, nil)，已有行时返回已有行。
	InsertConfirmingIdempotency(ctx context.Context, app string, row IdempotencyRow) (*IdempotencyRow, error)
	// DeleteIdempotency 删除仍为 confirming 且 confirmation_id 等于给定值的幂等行（避免误删并发请求刚写入的行）。
	DeleteIdempotency(ctx context.Context, app string, k IdempotencyKey, confirmationID uuid.UUID) error
}

// CallLogEntry 是 platform.call_log 的一行（规格第 4.5.5 节、第 10.8 节）。
type CallLogEntry struct {
	ID           uuid.UUID
	At           time.Time
	UserID       uuid.UUID // 未认证时为 uuid.Nil（存储为 NULL）
	ClientID     string
	Channel      contract.Channel
	AppKey       string       // 平台能力为空
	Env          contract.Env // v2：调用者所在环境（第 6.20.4 节）
	CapabilityID string
	Outcome      string // ok | error
	ErrorCode    contract.Code
	ErrorMessage string // 错误消息（ADR-467）：internal 为脱敏后的内部原因摘要，其他为对外 message；≤ 2000 字符
	ErrorReason  string // 错误的 details.reason（如 capability_not_found），没有时为空
	DurationMs   int
	IP           string
	TraceID      string
}

// CallLogger 接收调用日志（第 ⑩ 步）；实现必须是非阻塞的（例如 AsyncCallLog）。
type CallLogger interface {
	LogCall(e CallLogEntry)
}

// RiskReporter 给出一次调用的实际风险（第 6.15 节：dsl.publish 等取迁移计划的风险），由 schema 实现、cmd/zeokeel 注入。
// 返回 0 表示使用能力声明的静态风险；实际风险为 critical 时确认要求重新认证。
type RiskReporter interface {
	EffectiveRisk(ctx context.Context, call *contract.Call) (contract.Risk, error)
}
