package platform

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// ConfirmedInvoker 执行确认后的调用（规格第 10.6.3 节第 4.2 步）。由 registry.Registry 实现、cmd/zeokeel 注入。
type ConfirmedInvoker interface {
	InvokeConfirmed(ctx context.Context, p *contract.Principal, capabilityID string, frozenArgs json.RawMessage,
		confirmationID uuid.UUID) (*contract.Result, error)
}

// CapabilityInfo 是确认页展示所需的能力信息。
type CapabilityInfo struct {
	Title string
	App   string          // 平台能力为空
	Input json.RawMessage // inputSchema（前端按字段显示名渲染冻结参数）
	// SecretOutput 是只返回一次的输出字段（contract.CapabilitySpec.SecretOutput）：确认后执行的结果中这些字段
	// 只出现在 confirmation.decide 的响应里，不写入 pending_confirmation.result（第 10.6.3 节）。
	SecretOutput []string
}

// CapabilityCatalog 按能力 ID 查找能力信息（由 cmd/zeokeel 以注册表快照实现）。
type CapabilityCatalog interface {
	CapabilityInfo(id string) (CapabilityInfo, bool)
}

// AppInfo 提供应用快照中的信息（由 cmd/zeokeel 以 snapshot 实现）。
type AppInfo interface {
	// MCPSettings 返回 Application.spec.mcp.stage 与 approvalDecideConfirm；快照未加载时 ok = false。
	MCPSettings(app string) (stage string, approvalDecideConfirm contract.ConfirmPolicy, ok bool)
	// RoleID 把应用角色名（DSL metadata.name）解析为稳定 ID（notification.send 的 toRole）。
	RoleID(app, roleName string) (string, bool)
}

// AppLifecycle 是应用生命周期任务的入队接口（迁移引擎与任务队列实现，第 6.19、6.20.8 节）。
// 每个方法在 tx（zeokeel_platform_rw 事务，已写入 / 更新 platform.app）中入队对应任务，返回任务 ID。
type AppLifecycle interface {
	// EnqueueProvision 入队 app.provision（第 6.19.1 节）；req 给出模板、stage、是否创建测试环境与描述。
	EnqueueProvision(ctx context.Context, tx pgx.Tx, app AppRecord, req ProvisionRequest, createdBy uuid.UUID) (uuid.UUID, error)
	// EnqueueDelete 入队 app.delete；platform.app.discard 也使用它（exportBackup = false，第 6.20.8 节）。
	EnqueueDelete(ctx context.Context, tx pgx.Tx, app AppRecord, exportBackup bool, createdBy uuid.UUID) (uuid.UUID, error)
	EnqueueExport(ctx context.Context, tx pgx.Tx, app AppRecord, createdBy uuid.UUID) (uuid.UUID, error)
	EnqueueImport(ctx context.Context, tx pgx.Tx, app AppRecord, src ImportSource, createdBy uuid.UUID) (uuid.UUID, error)
}

// ImportSource 是 platform.app.import 的导出包来源：FileID（已上传的文件）与 Content（导出包文本，≤ 10 MiB）二选一。
type ImportSource struct {
	FileID  string
	Content string
}

// AppRoles 提供用户在应用中的有效角色 ID（第 8.3 节）。由 cmd/zeokeel 以 authz.Subjects 适配实现
// （Subject(ctx, app, user).RoleIDs，带 60 秒缓存与 roles_changed 失效）；platform 与 authz 同层，不重复实现。
// 应用的角色或系统表不存在时返回的错误应包装原始 PG 错误（platform 据此把应用视为未就绪并跳过）。
type AppRoles interface {
	AppRoleIDs(ctx context.Context, app string, user uuid.UUID) ([]string, error)
}

// AuthRevoker 删除会话、吊销令牌（第 9.2 节、第 9.3.4 节）。由 cmd/zeokeel 以 auth.RevokeUserSessions 与
// oauth.RevokeUserGrants / RevokeConsent / RevokeClient 适配实现（platform → oauth / auth 注入边）。
// 全部在调用方的事务（zeokeel_platform_rw）中执行，auth_revoked 的 NOTIFY 随提交送达。
type AuthRevoker interface {
	RevokeUserSessions(ctx context.Context, db store.DBTX, userID string) error
	RevokeUserGrants(ctx context.Context, db store.DBTX, userID string, now time.Time) error
	RevokeConsent(ctx context.Context, db store.DBTX, userID, clientID, resource string, now time.Time) error
	RevokeClient(ctx context.Context, db store.DBTX, clientID string, now time.Time) error
}

// Deps 是平台领域模块的依赖，由 cmd/zeokeel 注入。DB 必须提供；其余缺省时相应能力返回 unavailable。
type Deps struct {
	DB        store.Beginner // runtime 连接池（zeokeel_runtime）
	Confirmed ConfirmedInvoker
	Catalog   CapabilityCatalog
	Apps      AppInfo
	Lifecycle AppLifecycle
	// Templates 是内置模板目录（platform.template.list / get，第 14.8 节）；为空时这两个能力返回 unavailable。
	Templates TemplateCatalog
	// AssistantConfigured 报告 AI 构建助手是否已启用且模型参数完整（platform.assistant.status）；为空时视为未配置。
	AssistantConfigured func(ctx context.Context) (bool, error)
	// AssistantState 报告 platform.system.status 的 assistant 段（模块开关、是否已配置、今日 token 用量，assistantadmin.go）；可为空。
	AssistantState func(ctx context.Context) (AssistantState, error)
	// OpsChecks 返回 doctor 的运维检查（sandbox_rootfs / disk_space / queue_health，ADR-474），用于系统状态页的
	// health.ops 段（ADR-481）；可为空（只列失败任务）。由 cmd/zeokeel 注入（检查依赖配置文件）。
	OpsChecks func(ctx context.Context) []store.Check
	// AssistantTest 以给定参数（为空的字段取已保存的设置）向模型发一个极小的请求（platform.assistant.test）；为空时该能力不可用。
	AssistantTest func(ctx context.Context, p AssistantProbe) (AssistantProbeResult, error)
	Roles         AppRoles
	// RoleAdmin 是应用角色的解释与接管（platform.user.app_access、platform.me.permissions、platform.app.assign_owner、ownerCount；
	// cmd/zeokeel 以 authz.Roles 适配，wire_perm.go）；为空时前两者降级、后者返回 unavailable。
	RoleAdmin AppRoleAdmin
	Revoker   AuthRevoker
	// Handover 执行离职交接与委托转交的应用内部分（handover.go，platform → data / workflow 注入边）；为空时
	// platform.user.handover、platform.handover.preview、platform.delegate.apply 返回 unavailable。
	Handover RecordHandover
	Consent  ConsentBackend
	// Channels 为 platform.notification.send 写入的通知入队渠道推送（notifychannels.go）；可为空。
	Channels ChannelPusher
	// Personal 为平台写入的个人通知（助理在等你，ADR-244）按本人偏好入队 IM / 邮件推送（agent_task_notify.go）；可为空。
	Personal PersonalPusher
	// Wechat 是微信 ClawBot 协议客户端（internal/outbound/ilink，第 21.12.5 节）；为空时微信渠道不可用。
	Wechat WechatAPI
	// Browser 是浏览器插件桥（platform.browser.*，第 20.6.5 节）；为空时相关能力返回 unavailable。
	Browser BrowserBridge
	// PersonalMCP 提供员工本人的个人 MCP 工具（第 10.14.10 节，ADR-341；federation 经 cmd/zeokeel 注入）；为空时助理不提供个人 MCP 工具。
	PersonalMCP AgentPersonalMCP
	// WebAuthn 提供本人的 WebAuthn 凭据（platform.auth.webauthn.*，第 9.2.3 节）；为空时这两个能力返回 unavailable。
	WebAuthn WebAuthnStore
	// CalendarChanged 在修改工作日历（设置、逐日、导入）的事务中调用，cmd/zeokeel 注入为入队服务时限批量重算
	// （workflow.EnqueueSLARecalc，第 11.12 节第 5 条）；可为空。
	CalendarChanged func(ctx context.Context, tx pgx.Tx, name string) error
	// Version 是 zeokeel 版本（platform.system.status）。
	Version string
	// PublicURL 是 server.public_url（platform.deployment.info 的 publicUrl，控制台据此显示 MCP 接入地址，ADR-105）；可为空。
	PublicURL string
	Logger    *slog.Logger
	Now       func() time.Time
	NewID     func() uuid.UUID
	// ReauthWindow 是 security.reauth_window，默认 5 分钟（第 9.2.4 节）。
	ReauthWindow time.Duration
	// Location 是 server.timezone（计费账期与日限额按平台时区自然月/自然日计算，ADR-196）；nil 时为 UTC。
	Location *time.Location
	// EncryptSecret 以信封加密（第 4.4 节）加密密钥类设置的值，返回 v1:<dek_id>:<nonce>:<ciphertext>；为空时拒绝写入密钥类设置。
	EncryptSecret func(purpose, plaintext string) (string, error)
	// DecryptSecret 解密 EncryptSecret 的结果（组织同步读取 IdP 密钥，IdPCredentials）；为空时有密钥的 IdP 无法同步。
	DecryptSecret func(ciphertext string) (string, error)
	// HashPassword 默认 crypto.HashPassword（argon2id）；测试可替换为快速实现。
	HashPassword func(string) (string, error)
	// Metrics 是 Agent / 计费 / 沙箱的 Prometheus 打点（第 15.7 节，ADR-248，metrics.go）；为空时不打点。
	Metrics PlatformMetrics
}

// Service 实现平台领域能力（第 10.13 节）与 registry 需要的平台库存储。
type Service struct {
	d Deps
	// shellBeat 是后台命令心跳间隔；零值取 agentShellBeatEvery（只供测试调短，ADR-507）。
	shellBeat time.Duration
	// autoApproveDefaultOff 为 true 时，未设置 agent.auto_approve.enabled 视为关闭（只供测试环境使用，ADR-500）。
	autoApproveDefaultOff atomic.Bool
	// assistantDisabled 由 cmd 按 assistant.enabled 设置（默认 false=启用）；仅用于 personal.chat 的显式降级（M6）。
	assistantDisabled atomic.Bool
	// batch 是批量确认执行器（ADR-387，RegisterBatchExecutor）。
	batch batchExecutors
	// conn 是连接器框架的目录与驱动（ADR-382、384，SetConnectorsDir / RegisterConnectorDriver）。
	conn connectorRegistry
	// runtimeCapacity 覆盖本机容量探测（测试注入）；nil 时读取容器 cgroup 与 /proc/meminfo（ADR-462）。
	runtimeCapacity func() RuntimeCapacity
}

// SetAssistantEnabled 设置个人助理总开关（assistant.enabled）；false 时 personal.chat 返回 unavailable（不静默排队）。
func (s *Service) SetAssistantEnabled(enabled bool) {
	s.assistantDisabled.Store(!enabled)
}

// AssistantDisabled 报告个人助理是否被总开关禁用。
func (s *Service) AssistantDisabled() bool {
	return s != nil && s.assistantDisabled.Load()
}

// New 创建平台服务。
func New(d Deps) (*Service, error) {
	if d.DB == nil {
		return nil, errors.New("platform: 缺少 DB")
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.NewID == nil {
		d.NewID = func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	}
	if d.ReauthWindow <= 0 {
		d.ReauthWindow = 5 * time.Minute
	}
	if d.HashPassword == nil {
		d.HashPassword = defaultHashPassword
	}
	return &Service{d: d}, nil
}
