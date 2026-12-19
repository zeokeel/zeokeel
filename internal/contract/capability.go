package contract

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Scope 区分平台能力与应用能力（规格第 10.1.1 节）。
type Scope string

const (
	ScopePlatform Scope = "platform"
	ScopeApp      Scope = "app"
)

// Kind 是能力的类别。
type Kind string

const (
	KindQuery    Kind = "query"
	KindMutation Kind = "mutation"
	KindJob      Kind = "job"
)

// Verb 是生成动词（规格第 10.4 节）。
type Verb string

const (
	VerbQuery          Verb = "query"
	VerbGet            Verb = "get"
	VerbAggregate      Verb = "aggregate"
	VerbCreate         Verb = "create"
	VerbUpdate         Verb = "update"
	VerbAssign         Verb = "assign"
	VerbDelete         Verb = "delete"
	VerbRestore        Verb = "restore"
	VerbHistory        Verb = "history"
	VerbShare          Verb = "share"
	VerbUnshare        Verb = "unshare"
	VerbShares         Verb = "shares"
	VerbBulkUpdate     Verb = "bulk_update"
	VerbBulkTransition Verb = "bulk_transition"
	VerbBulkDelete     Verb = "bulk_delete"
	VerbImport         Verb = "import"
	VerbExport         Verb = "export"
	VerbTransition     Verb = "transition"
	VerbAction         Verb = "action"
	VerbPrint          Verb = "print" // <obj>.print（ADR-087）
	VerbOther          Verb = ""      // 平台能力及应用领域能力
)

// Risk 风险等级，可比较大小。
type Risk int

const (
	RiskLow Risk = iota + 1
	RiskMedium
	RiskHigh
	RiskCritical
)

func (r Risk) String() string {
	switch r {
	case RiskLow:
		return "low"
	case RiskMedium:
		return "medium"
	case RiskHigh:
		return "high"
	case RiskCritical:
		return "critical"
	}
	return "unknown"
}

// ConfirmPolicy 确认策略。
type ConfirmPolicy string

const (
	ConfirmNone     ConfirmPolicy = "none"
	ConfirmHuman    ConfirmPolicy = "human"
	ConfirmApproval ConfirmPolicy = "approval"
)

// RateClass 限流类别（规格第 8.12 节）。
type RateClass string

const (
	RateRead  RateClass = "read"
	RateWrite RateClass = "write"
	RateHeavy RateClass = "heavy"
)

// Tier 渐进式披露层级（规格第 10.9.1 节）。
type Tier string

const (
	TierCore     Tier = "core"
	TierExtended Tier = "extended"
	TierHidden   Tier = "hidden"
)

// Source 能力来源。
type Source string

const (
	SourceStatic    Source = "static"
	SourceDSL       Source = "dsl"
	SourceFederated Source = "federated"
)

// Exposure 暴露范围。Tier = hidden 时 MCP 必须为 false。
type Exposure struct {
	MCP bool
	UI  bool
}

// Annotations 是 MCP 工具注解；适配器必须输出全部四个值（规格第 10.1.3 节）。
type Annotations struct {
	ReadOnly    bool
	Destructive bool
	Idempotent  bool
	OpenWorld   bool
}

// AuditPolicy 审计策略（规格第 10.8 节）。
type AuditPolicy string

const (
	AuditNone      AuditPolicy = "none"
	AuditMutation  AuditPolicy = "mutation"   // 与业务同事务
	AuditReadAsync AuditPolicy = "read_async" // 异步批量写入
)

// Example 是能力示例：用于文档、模型提示与契约测试。
type Example struct {
	Title  string
	Input  json.RawMessage
	Output json.RawMessage // 可为空
}

// CapabilitySpec 由领域包描述自己提供的能力，registry 组装为能力（规格第 3.3 节规则 5、第 10.1.1 节）。
// Input/Output 为 JSON Schema 2020-12 文档（原始 JSON），由 registry 编译。
type CapabilitySpec struct {
	ID          string
	Scope       Scope
	App         string
	Kind        Kind
	Verb        Verb
	Title       string
	Description string
	Input       json.RawMessage
	Output      json.RawMessage
	Examples    []Example
	Annotations Annotations
	Risk        Risk
	Confirm     ConfirmPolicy
	Reauth      bool
	Scopes      []string
	Authorize   func(ctx context.Context, p *Principal, args json.RawMessage) error
	RateClass   RateClass
	Audit       AuditPolicy
	Idempotent  bool
	Tier        Tier
	Expose      Exposure
	Source      Source
	// SecretOutput 是输出对象中只返回一次的顶层字段名（例如 "password"、"clientSecret"，规格第 10.1.1 节）：
	// 领域包写幂等记录、确认结果与审计时不得保存这些字段；registry 对重放结果把它们替换为 "***" 并提示重新生成。
	SecretOutput []string
	// SecretInput 是输入对象中的一次性密钥字段名（例如 "value"、"secret"、"apiKey"，规格第 10.1.1 节，与 SecretOutput 对称）：
	// registry 在待确认记录中加密保存这些参数（确认执行时解密），并通过 Call.SecretInput 告知领域包在审计中替换为 "***"。
	// 幂等记录只保存参数哈希与标识性结果，不含参数。
	SecretInput []string
	// DryRun 可选：为确认页生成预览（例如 "将修改 37 条记录"）。第一段（第一个空行之前）是面向业务用户的摘要，
	// 空行之后的内容（若有）是技术详情，确认页折叠显示（第 12.4 节，ADR-040）。
	DryRun  func(ctx context.Context, call *Call) (string, error)
	Handler func(ctx context.Context, call *Call) (*Result, error)
}

// Channel 调用通道（规格第 10.1.1 节）。
type Channel string

const (
	ChannelUI        Channel = "ui"
	ChannelMCP       Channel = "mcp"
	ChannelWorkflow  Channel = "workflow"
	ChannelAssistant Channel = "assistant"
	// ChannelAPI 是开放 API：/api/call 以 Bearer 令牌调用（ADR-080）。
	ChannelAPI Channel = "api"
	// ChannelAgent 是 Agent 任务卡：调度器或沙箱内 zeokeel-call 以任务所有者身份调用，
	// 并受任务卡 allowedCaps 二次收窄（第 10.1.1、20.4.2 节）。
	ChannelAgent Channel = "agent"
)

// Agent 任务 origin 的取值（第 20.4.5 节）：只有 console_input 产生 user_directive；
// 其余来源与混合来源一律 autonomous。空值按最保守的 autonomous 处理。
const (
	AgentOriginUserDirective = "user_directive"
	AgentOriginAutonomous    = "autonomous"
)

// AgentAllCaps 是任务卡 allowedCaps 的通配项（ADR-195）：表示「任务所有者当前可调的全部能力」，
// 用于不限定操作范围的个人助理任务；能力是否可调仍由 registry 按所有者的实时权限判定。
const AgentAllCaps = "*"

// AgentCapAllowed 报告能力 id 是否在任务卡 allowedCaps 内（含通配项 AgentAllCaps）；nil / 空集合不允许任何能力。
func AgentCapAllowed(allowed []string, id string) bool {
	for _, c := range allowed {
		if c == id || c == AgentAllCaps {
			return true
		}
	}
	return false
}

// External 报告是否为外部通道（MCP、API）：暴露判定、scope、外部接入阶段与确认规则相同（ADR-080）。
func (c Channel) External() bool { return c == ChannelMCP || c == ChannelAPI }

// 固定的客户端 ID。
const (
	ClientWebConsole = "web-console"
	ClientAssistant  = "web-console:assistant"
)

// SystemUserID 是系统用户的固定 ID（规格第 4.2.3 节）。
var SystemUserID = uuid.MustParse("00000000-0000-7000-8000-000000000001")

// Principal 是调用者身份。
type Principal struct {
	UserID   uuid.UUID
	ClientID string
	Scopes   []string
	Channel  Channel
	App      string // ChannelWorkflow：发起调用的流程所属应用
	AuthTime time.Time
	// Env（v2）是应用能力的目标环境：EnvProd（零值）= 正式版，EnvTest = 测试版（第 3.9 节）；平台能力忽略。
	Env Env
	// ActAs（v2）是测试环境中应用管理员 "以角色视角试用" 的角色名（第 6.20.3 节）；其他情况为空。
	ActAs string
	// AllowedCaps（仅 ChannelAgent）：任务卡允许调用的能力 ID 集合；不在集合内的能力按不存在处理
	// （not_found，details.reason=capability_not_found，第 10.1.1、20.4.2 节）。nil / 空表示不允许任何能力；
	// 含 AgentAllCaps（"*"）表示所有者当前可调的全部能力（ADR-195）。
	AllowedCaps []string
	// AgentOrigin（仅 ChannelAgent）：任务的来源判定（user_directive / autonomous），
	// 由服务端根据 agent_task.source 写入，模型与前端无法影响（第 20.4.5 节）。
	AgentOrigin string
	// AgentGrantExcluded（仅 ChannelAgent，ADR-476）：本次调用不在任务的 GrantToken 范围内（令牌已撤销、已过期
	// 或 caps 不含该能力）。为 true 时 user_directive 任务的写操作按 autonomous 判定确认；零值不改变既有行为。
	AgentGrantExcluded bool
	// SessionHash（仅 ChannelUI，ADR-292）：当前浏览器会话的 id_hash（会话 ID 的 SHA-256），由会话校验填入，
	// 用于 "登录设备" 标出当前设备；不是凭据（无法据此还原 Cookie），其他通道为空。
	SessionHash string
}

// IsSystem 报告是否为系统用户。
func (p *Principal) IsSystem() bool { return p != nil && p.UserID == SystemUserID }

// Call 是一次能力调用的上下文。
type Call struct {
	CapabilityID   string
	Principal      *Principal
	Args           json.RawMessage // 已归一化、已校验的参数（不含 idempotency_key）
	IdempotencyKey string
	ArgsHash       string // 归一化参数的 SHA-256（hex）
	RequestID      string
	SnapshotNo     int64 // 应用能力：绑定的应用快照号；平台能力为 0
	// ConfirmationID 非空表示来自确认执行（规格第 10.6.3 节第 4 步）。
	ConfirmationID *uuid.UUID
	// SecretInput 是能力声明的一次性密钥输入字段（CapabilitySpec.SecretInput）：领域包写审计时须替换为 "***"。
	SecretInput []string
}

// Result 是能力结果。Value 按 outputSchema 序列化为 structuredContent。
type Result struct {
	Value any
	// Text 可选：给模型的文本说明；为空时适配器用 Value 的 JSON。
	Text string
	// Replayed 表示幂等重放（规格第 10.7 节）。
	Replayed bool
	Meta     map[string]any
}

// Invoker 执行能力调用（registry 实现；workflow、assistant 通过它调用）。
type Invoker interface {
	Invoke(ctx context.Context, p *Principal, capabilityID string, rawArgs json.RawMessage) (*Result, error)
}
