package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// Stage 是应用实际的 MCP 接入阶段（规格第 10.9.3 节；= min(应用 stage, 客户端策略 stage)）。
type Stage string

const (
	StageOff          Stage = "off"
	StageReadonly     Stage = "readonly"
	StageWriteConfirm Stage = "write_confirm"
	StageWrite        Stage = "write"
)

// Exposure 是端点的工具暴露方式（规格第 10.9.1 节），默认 progressive。
type Exposure string

const (
	ExposureProgressive Exposure = "progressive"
	ExposureFull        Exposure = "full"
)

// ToolSpec 是端点上一个可经 MCP 调用的能力（注册表快照中的视图）。
type ToolSpec struct {
	// Name 是 MCP 工具名，取自快照中的工具名 → 能力 ID 映射（规格第 10.2 节，不靠字符串拆分）。
	Name         string
	CapabilityID string
	Kind         contract.Kind
	Verb         contract.Verb
	Title        string
	Description  string
	Input        json.RawMessage // JSON Schema，type 必须为 object
	Output       json.RawMessage // 可为空
	Annotations  contract.Annotations
	Risk         contract.Risk
	Confirm      contract.ConfirmPolicy
	Tier         contract.Tier
	// Scopes 为在本端点上调用所需的 OAuth scope（满足其一即可）；admin ⊇ write ⊇ read 由适配器推导。
	Scopes []string
	// Details 是 catalog_describe 返回的字段详情（规格第 10.9.2 节），可为空。
	Details json.RawMessage
	// Object 是能力所属对象名（对象级能力，第 10.4.1 节）；应用级与平台能力为空。
	// 对象有 Schema 资源时，工具描述末尾给出资源 URI（第 10.9.2 节，M4）。
	Object string
}

// EndpointView 是某 Principal 在某端点上看到的能力视图。
type EndpointView struct {
	// Tools 按用户角色裁剪（规格第 10.9.1 节），不按 scope 裁剪；不含 catalog_* 目录工具（由适配器生成）。
	// 适配器另外过滤掉 hidden 层级与 MCP 阶段不允许的能力。
	Tools    []ToolSpec
	Exposure Exposure // 空视为 progressive
	Stage    Stage    // 平台端点为空（视为 write）
	// SnapshotNo 是视图对应的应用快照号；能力结果未带快照号时用于 _meta。
	SnapshotNo int64
	// AuthzKey 是视图对应的用户授权范围指纹（例如用户在该应用中的角色集合与角色版本）：
	// 快照号与 AuthzKey 都相同的视图必须给出相同的能力集合，适配器据此复用按请求构建的 *mcp.Server。
	// 为空时按用户 ID 缓存（最长 ServerCacheTTL）。
	AuthzKey string
	// Objects 是用户可读的对象（第 10.9.2 节 Schema 资源与记录资源）。
	// 适配器只为 get 能力（<app>.<obj>.get）在本端点可调用的对象提供资源。
	Objects []ObjectSpec
	// ApprovalDecideNoConfirm 为 true 表示 Application.spec.mcp.approvalDecideConfirm = none
	// （默认 human，第 10.6.2 节条件 4）；用于判断 <app>.approval.decide 能否提供 MCP Apps UI（第 12.8 节）。
	ApprovalDecideNoConfirm bool
	// Prompts 是应用 DSL 中定义的提示词模板（第 5.13 节），已按用户权限裁剪。
	Prompts []PromptSpec
}

// ObjectSpec 是对象资源的数据。
type ObjectSpec struct {
	Name        string
	Title       string
	Description string
	// Schema 是资源 app://<app>/schema/<object> 的内容（application/json）：对象的 JSON Schema 与
	// 字段详情（全部枚举含义、示例、业务规则的自然语言版，第 10.9.2 节）。
	Schema json.RawMessage
}

// PromptSpec 是一个 Prompt（第 5.13 节），映射为 MCP prompts/list、prompts/get。
type PromptSpec struct {
	Name        string
	Title       string
	Description string
	Arguments   []PromptArgument
	Messages    []PromptMessage
}

// PromptArgument 是提示词参数。
type PromptArgument struct {
	Name        string
	Description string
	Required    bool
}

// PromptMessage 是提示词消息；Role 为 user 或 assistant，Text 中的 {{参数名}} 在 prompts/get 时替换。
type PromptMessage struct {
	Role string
	Text string
}

// Registry 是适配器需要的注册表功能（由 cmd/zeokeel 用 registry 实现适配注入，规格第 3.3 节）。
type Registry interface {
	// Endpoint 返回 Principal 在端点上的视图；app 为空表示平台端点。
	// 应用不存在或实际 MCP 阶段为 off 时返回 contract.CodeNotFound 错误（端点 404）。
	Endpoint(ctx context.Context, p *contract.Principal, app string) (*EndpointView, error)
	// Invoke 执行调用管道（registry.Invoke）。确认闸门返回 contract.CodeConfirmationRequired 错误，
	// Details 含 confirmUrl、confirmationId、expiresAt（RFC 3339）。
	// 能力未找到或未暴露（第 ① 步）返回包装 ErrCapabilityNotFound 的错误，适配器映射为 JSON-RPC -32602。
	// 结果 Meta 中可以用键 MetaSnapshotNo（int64）给出本次调用绑定的快照号。
	Invoke(ctx context.Context, p *contract.Principal, capabilityID string, args json.RawMessage) (*contract.Result, error)
}

// AppLister 列出聚合端点 /mcp 包含的应用（P2，规格第 10.10.2 节），由 cmd/zeokeel 注入。
type AppLister interface {
	// MCPApps 返回 Principal 有权访问（在其中有任一有效角色）的应用 key。适配器再对每个应用调用
	// Registry.Endpoint 取视图：返回 contract.CodeNotFound 或实际阶段为 off 的应用不出现在聚合目录中。
	MCPApps(ctx context.Context, p *contract.Principal) ([]string, error)
}

// ErrCapabilityNotFound 表示能力不存在或对当前通道不暴露（规格第 10.5 节第 ① 步）。
var ErrCapabilityNotFound = errors.New("能力不存在或未暴露")

// MetaSnapshotNo 是 contract.Result.Meta 中快照号的键；适配器把它改写为 "<反转组名>/snapshot"。
const MetaSnapshotNo = "snapshot"

// ConfirmationStatus 是 platform.pending_confirmation 的状态。
type ConfirmationStatus string

const (
	ConfirmationPending  ConfirmationStatus = "pending"
	ConfirmationApproved ConfirmationStatus = "approved"
	ConfirmationExecuted ConfirmationStatus = "executed"
	ConfirmationRejected ConfirmationStatus = "rejected"
	ConfirmationExpired  ConfirmationStatus = "expired"
	ConfirmationFailed   ConfirmationStatus = "failed"
)

// Confirmation 是 MRTR 重试时读取的确认记录（规格第 10.6.3 节第 5 步）。
type Confirmation struct {
	ID           uuid.UUID
	UserID       uuid.UUID
	ClientID     string
	CapabilityID string
	Status       ConfirmationStatus
	ExpiresAt    time.Time
	Result       *contract.Result // Status = executed
	Error        *contract.Error  // Status = failed（可为空）
}

// ConfirmationStore 读取确认记录（platform 实现，cmd/zeokeel 注入）。未找到时返回 contract.CodeNotFound 错误。
type ConfirmationStore interface {
	GetConfirmation(ctx context.Context, id uuid.UUID) (*Confirmation, error)
}

// ConfirmationGetID 是平台端点与每个应用端点都提供的确认轮询能力（工具名 confirmation_get，规格第 10.6.3 节第 5 步）。
// 适配器在应用端点上把它所需的 scope 定为该端点的基础读 scope（app:<key>:read），并始终直接列出。
const ConfirmationGetID = "platform.confirmation.get"
