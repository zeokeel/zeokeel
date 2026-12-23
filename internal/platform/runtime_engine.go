package platform

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/sandbox"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 用户隔离运行时（沙箱）的平台接线（第 20.2、20.3.12 节；ADR-148/149/151/152）。
//
// 分层：platform 是第 3 层，可以 import 第 5 层的 internal/sandbox；本文件在 platform 内定义运行时引擎抽象
// （RuntimeEngine / RuntimeEgress）与注册入口，由 cmd/zeokeel 在 platform.New 之后注入真实沙箱引擎
// （SandboxEngine：internal/sandbox.Manager + EgressProxy）或由测试注入 fake 引擎，从而让 DB/uid/状态机/能力测试
// 不依赖 root、userns、overlay 与真实 rootfs。
//
// 不修改 Deps / Service 结构体（由 lead 维护）：引擎注册表是按 *Service 索引的包级映射，
// lead 只需在 platform.New 之后调用 svc.SetRuntimeEngine(engine)（见 cmd/zeokeel/runtime.go 的 setupRuntime）。

const (
	// RuntimeSessionTTL 是会话级运行时的默认 TTL（20.2.4：默认 8 小时，到期强制销毁）。
	RuntimeSessionTTL = 8 * time.Hour
	// RuntimeIdleTimeout 是运行时默认空闲回收时长（ADR-316）。
	RuntimeIdleTimeout = 30 * time.Minute
	// RuntimeExecCapability 是每次沙箱执行写入 platform.audit 的 capability_id（20.3.12、16.7）。
	RuntimeExecCapability = "platform.runtime.exec"
	// 运行时执行的审计客户端/通道标识（不是能力调用；用于审计检索区分）。
	runtimeAuditClientID = "runtime"
	runtimeAuditChannel  = "runtime"
)

// RuntimeSettings 是平台运行时领域所需的有效配置（由 cmd 从 config.Runtime 映射；测试可直接构造）。
type RuntimeSettings struct {
	Enabled bool // 是否启用；false 时 runtime.* 能力返回 unavailable（20.2.5 显式降级）
	// DisabledReason 说明自动禁用/未启用的具体原因（例如 doctor 自检失败），随 unavailable 错误返回。
	DisabledReason string
	// UIDBounds 是 host_uid/host_gid 的分配区间（runtime.uid_range）。
	UIDBounds sandbox.UIDBounds
	// RootfsDir / UsersDir / CgroupRoot 对应 20.2.2 布局；BaseImage 为基础镜像内容摘要（64 位小写 hex；
	// 为空时由平台在 RootfsDir 下发现唯一一个 sha256 目录）。
	RootfsDir  string
	UsersDir   string
	CgroupRoot string
	BaseImage  string
	// Egress 配置（20.2.6）：mode 仅 proxy；flush_interval 聚合落库间隔；retention_days 仅用于 sandbox_egress 保留期。
	EgressMode          string
	EgressFlushInterval time.Duration
	EgressRetentionDays int
	// WorkspaceRetentionDays 是用户级 workspace 保留天数；0（默认）= 永不自动删除。
	// 显式 >0 时 GC 才删除超过该期限且无活跃运行时的 workspace，并在删除前写审计与站内通知（ADR-171 审计修订）。
	WorkspaceRetentionDays int
	// EgressProxyURL（B 项）：可配置的沙箱出网代理地址（如 http://10.200.0.1:3128）；非空时 ExecRuntime 为命令注入
	// HTTP_PROXY/HTTPS_PROXY/NO_PROXY（调用方显式同名变量优先）。未接通 veth/nftables 前仅注入、不宣称强制代理。
	// cmd/zeokeel 从 ZEOKEEL_RUNTIME_EGRESS_PROXY_URL 读取（待配置层增加 runtime.egress.proxy_url 后迁移）。
	EgressProxyURL string
	// EgressNoProxy 是注入的 NO_PROXY 值；为空时默认 127.0.0.1,localhost,::1。
	EgressNoProxy string
	// EgressNetworkMode（task-20 C 项）：强制出网网络接入模式：
	//   - auto（默认）：每会话分配 /30+veth+双端口+nft REDIRECT，HTTP_PROXY 指向网关:ProxyPort；
	//     宿主无 CAP_NET_ADMIN/缺 ip/nft 或运行期接线失败时自动回退环回代理模式并在执行结果/审计告警；
	//   - off：显式关闭网络重定向（仅 HTTP(S)_PROXY 注入，不声称强制出网）。
	// 对应配置键 runtime.egress.network。
	EgressNetworkMode string
	// EgressSubnet / EgressPortRange 是会话网段与宿主代理端口池（runtime.egress.subnet / port_range，ADR-249）；
	// 空串取默认 10.200.0.0/16 与 20000-29999。同机多实例与测试必须各用互不重叠的一段。
	EgressSubnet    string
	EgressPortRange string
	// DiskMode 是磁盘配额方式（runtime.disk.mode，ADR-269）：auto | image | measure；空串按 measure（保持旧行为）。
	DiskMode string
	// OwnerInstance 是当前实例 ID（写入 platform.user_runtime.owner_instance；多实例时标识运行时归属）。
	OwnerInstance uuid.UUID
	// SessionTTL 是会话级运行时 TTL；默认 8h（RuntimeSessionTTL）。
	SessionTTL time.Duration
	// IdleTimeout 是空闲回收时长（runtime.idle_timeout，ADR-316）：运行时没有任务在执行且 last_active_at 早于
	// now-IdleTimeout 时停止并释放端口、网段、cgroup 与改动层；默认 30 分钟（RuntimeIdleTimeout）。
	IdleTimeout time.Duration
	// ScratchRetention / RunRetention 是助理草稿区（对话闲置多久后清理，默认 7 天）与归档区（命令完整输出、网页全文，
	// 默认 30 天）的保留期（runtime.files.scratch_retention_days / run_retention_days，ADR-359、ADR-360）。
	ScratchRetention time.Duration
	RunRetention     time.Duration
}

// DefaultRuntimeSettings 返回默认运行时设置（未启用；uid 区间 100000-2147483647；默认路径与 egress 配置）。
func DefaultRuntimeSettings() RuntimeSettings {
	return RuntimeSettings{
		Enabled:             false,
		UIDBounds:           sandbox.DefaultUIDBounds(),
		RootfsDir:           "/var/lib/zeokeel/rootfs",
		UsersDir:            "/var/lib/zeokeel/users",
		CgroupRoot:          "/sys/fs/cgroup/zeokeel",
		EgressMode:          "proxy",
		EgressNetworkMode:   "auto",
		EgressFlushInterval: 60 * time.Second,
		EgressRetentionDays: 180,
		SessionTTL:          RuntimeSessionTTL,
		IdleTimeout:         RuntimeIdleTimeout,
		ScratchRetention:    AgentScratchRetention,
		RunRetention:        AgentRunRetention,
	}
}

// Normalize 回填零值默认（不修改接收者）。
func (s RuntimeSettings) Normalize() RuntimeSettings {
	def := DefaultRuntimeSettings()
	if s.UIDBounds.Min == 0 && s.UIDBounds.Max == 0 {
		s.UIDBounds = def.UIDBounds
	}
	if s.RootfsDir == "" {
		s.RootfsDir = def.RootfsDir
	}
	if s.UsersDir == "" {
		s.UsersDir = def.UsersDir
	}
	if s.CgroupRoot == "" {
		s.CgroupRoot = def.CgroupRoot
	}
	if s.EgressMode == "" {
		s.EgressMode = def.EgressMode
	}
	if s.EgressNetworkMode == "" {
		s.EgressNetworkMode = def.EgressNetworkMode
	}
	if s.EgressFlushInterval <= 0 {
		s.EgressFlushInterval = def.EgressFlushInterval
	}
	if s.EgressRetentionDays <= 0 {
		s.EgressRetentionDays = def.EgressRetentionDays
	}
	if s.SessionTTL <= 0 {
		s.SessionTTL = def.SessionTTL
	}
	if s.IdleTimeout <= 0 {
		s.IdleTimeout = def.IdleTimeout
	}
	if s.ScratchRetention <= 0 {
		s.ScratchRetention = def.ScratchRetention
	}
	if s.RunRetention <= 0 {
		s.RunRetention = def.RunRetention
	}
	return s
}

// Validate 校验运行时的关键设置（引擎构造与测试使用；配置层已校验过一次，这里兜底）。
func (s RuntimeSettings) Validate() error {
	if s.UIDBounds.Min == 0 || s.UIDBounds.Min > s.UIDBounds.Max {
		return fmt.Errorf("runtime uid 区间非法: %d-%d", s.UIDBounds.Min, s.UIDBounds.Max)
	}
	if s.RootfsDir == "" || s.UsersDir == "" || s.CgroupRoot == "" {
		return fmt.Errorf("runtime 目录未配置完整（rootfs/users/cgroup）")
	}
	if s.EgressMode != "proxy" {
		return fmt.Errorf("runtime.egress.mode 仅支持 proxy，当前 %q", s.EgressMode)
	}
	switch s.EgressNetworkMode {
	case "", "auto", "off":
	default:
		return fmt.Errorf("runtime.egress.network 仅支持 auto/off，当前 %q", s.EgressNetworkMode)
	}
	if s.EgressRetentionDays <= 0 || s.EgressFlushInterval <= 0 {
		return fmt.Errorf("runtime egress 时长/保留期必须大于 0")
	}
	switch s.DiskMode {
	case "", sandbox.DiskModeAuto, sandbox.DiskModeImage, sandbox.DiskModeMeasure:
	default:
		return fmt.Errorf("runtime.disk.mode 仅支持 auto/image/measure，当前 %q", s.DiskMode)
	}
	if s.BaseImage != "" && !runtimeBaseImageRe.MatchString(s.BaseImage) {
		return fmt.Errorf("runtime base_image 非法: %q", s.BaseImage)
	}
	if _, err := s.NetworkConfig(); err != nil {
		return err
	}
	if strings.TrimSpace(s.EgressProxyURL) != "" {
		if err := ValidateEgressProxyURL(strings.TrimSpace(s.EgressProxyURL)); err != nil {
			return fmt.Errorf("runtime egress proxy url 非法: %w", err)
		}
	}
	return nil
}

// NetworkConfig 解析会话网段与端口池（ADR-249）。
func (s RuntimeSettings) NetworkConfig() (sandbox.NetworkConfig, error) {
	c, err := sandbox.ParseNetworkConfig(s.EgressSubnet, s.EgressPortRange)
	if err != nil {
		return c, fmt.Errorf("runtime.egress 会话网段/端口池非法: %w", err)
	}
	return c, nil
}

// RuntimeEngine 是平台运行时领域使用的沙箱执行抽象。
// 生产实现为 SandboxEngine（internal/platform/runtime_sandbox_engine.go，内部使用 internal/sandbox）；
// 测试可注入 fake 引擎以验证 DB/uid/状态机/能力而不依赖 root/userns/rootfs。
type RuntimeEngine interface {
	// Settings 返回有效运行时设置（Enabled 控制 runtime.* 能力可用性）。
	Settings() RuntimeSettings
	// Prepare 确保会话目录、upper 与 workspace 就绪（sandbox.Manager.Prepare）。
	Prepare(ctx context.Context, sess sandbox.Session) (sandbox.SessionPaths, error)
	// Exec 在会话运行时内执行命令（sandbox.Manager.Exec；ctx 取消时杀进程组）。
	Exec(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error)
	// DestroySession 删除会话级 upper（sessions/<runtime>），保留用户级 workspace。
	DestroySession(ctx context.Context, userID, runtimeID string) error
	// DestroyWorkspace 删除用户级 workspace（gc 回收；调用方保证无活跃会话）。
	DestroyWorkspace(ctx context.Context, userID string) error
	// PathUsage 统计路径占用：bytes 为普通文件字节数之和；exists=false 表示路径不存在。
	PathUsage(ctx context.Context, path string) (bytes int64, exists bool, err error)
}

// RuntimeEgress 是每任务出网代理的可选能力（20.2.6）；由 SandboxEngine 实现，fake 引擎可不实现。
// 注意：当前只实现代理监听端口分配与流量聚合落库；veth/nftables 透明重定向与 HTTP_PROXY 注入
// 的默认接入（task-20）：SandboxEngine 实现 RuntimeNetwork，ExecRuntime 会为每会话分配网关/双端口并注入 HTTP_PROXY；
// 仅当 NetworkAvailable 且实际接入成功时才强制经代理（失败回退环回+告警，不得声称强制）。
type RuntimeEgress interface {
	// StartTaskProxy 为任务分配一个宿主代理监听端口并开始服务；幂等（同一任务返回同一端口）。
	StartTaskProxy(ctx context.Context, taskID uuid.UUID) (RuntimeEgressEndpoint, error)
	// StopTaskProxy 停止该任务的代理监听并强制 flush 聚合记录（任务终态时调用）；幂等。
	StopTaskProxy(ctx context.Context, taskID uuid.UUID) error
	// FlushTaskProxy 强制 flush 当前聚合记录（不停止监听）。
	FlushTaskProxy(ctx context.Context, taskID uuid.UUID) error
}

// RuntimeEgressActivity 是引擎可选的出网访问计数（ADR-241）：返回 taskLabel 累计经出网代理访问的次数
// （单调递增，含被拦截的尝试，不随 flush 清零）。ExecRuntime 在命令前后各读一次，差值即本次命令的出网次数。
// 沙箱始终在独立网络命名空间运行，出网只能经平台代理，因此计数完整；未实现的引擎视为不出网。
type RuntimeEgressActivity interface {
	EgressActivity(taskLabel string) int64
}

// RuntimeEgressEndpoint 是任务代理的接入信息。Port 为宿主侧代理监听端口；ProxyURL 为宿主环回地址
// （http://127.0.0.1:<port>，显式每任务路径）；默认 Exec 的网关/HTTP_PROXY 由 RuntimeNetwork（task-20）注入。
type RuntimeEgressEndpoint struct {
	TaskID   uuid.UUID `json:"taskId"`
	UserID   uuid.UUID `json:"userId"`
	Port     int       `json:"port"`
	ProxyURL string    `json:"proxyUrl"`
}

// runtimeUnavailable 构造带处置建议的 unavailable 错误（20.2.5：自动禁用必须显式提示，不静默降级）。
func runtimeUnavailable(msg, hint string) *contract.Error {
	e := contract.Errorf(contract.CodeUnavailable, "%s", msg)
	e.Hint = hint
	return e
}

// 引擎注册表：按 *Service 索引（Service 无运行时字段；不修改 service.go / Deps）。
var (
	runtimeRegistryMu sync.RWMutex
	// bounded: 按 *Service 实例一项（进程内只有一个 Service），设置为 nil 时删除。
	runtimeRegistry = map[*Service]RuntimeEngine{}
)

// SetRuntimeEngine 为平台服务注入运行时引擎；传 nil 表示取消注入（runtime.* 能力将返回 unavailable）。
// lead 接线：在 platform.New(...) 之后调用（cmd/zeokeel/runtime.go 的 setupRuntime 已封装）。
func (s *Service) SetRuntimeEngine(e RuntimeEngine) {
	if s == nil {
		return
	}
	runtimeRegistryMu.Lock()
	defer runtimeRegistryMu.Unlock()
	if e == nil {
		delete(runtimeRegistry, s)
		return
	}
	runtimeRegistry[s] = e
}

// runtimeTx 在平台事务（zeokeel_platform_rw）中执行 fn；readOnly 时为只读事务。
// 运行时领域的所有 DB 操作都经由平台角色（不直接以 runtime 登录角色写表）；错误经 mapDBError 映射。
func (s *Service) runtimeTx(ctx context.Context, readOnly bool, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return mapDBError(store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: readOnly}, fn))
}

// runtimeEngine 返回当前注入的引擎（未注入为 nil）。
func (s *Service) runtimeEngine() RuntimeEngine {
	runtimeRegistryMu.RLock()
	defer runtimeRegistryMu.RUnlock()
	return runtimeRegistry[s]
}

// RuntimeAvailable 报告运行时是否有效可用（引擎已注入且 Enabled=true 且未被自检禁用）；供 Agent bash 工具注入判定，
// 避免仅凭配置 runtime.enabled=true（doctor/rootfs 失败被禁用）就向模型暴露 bash。
func (s *Service) RuntimeAvailable() (bool, string) {
	if s == nil {
		return false, "运行时服务未就绪"
	}
	eng, st, err := s.requireRuntimeAvailable()
	if err != nil {
		if ce := contract.AsError(err); ce != nil {
			return false, ce.Message
		}
		return false, err.Error()
	}
	if eng == nil || !st.Enabled {
		return false, "用户隔离运行时未启用"
	}
	return true, ""
}

// requireRuntimeAvailable 返回可用引擎与设置；未注入或 Enabled=false 时返回 unavailable（20.2.5 显式降级，
// 不静默失败）：未注入提示 runtime.enabled=false/未启用；Enabled=false 时带 DisabledReason（如 doctor 未通过）。
func (s *Service) requireRuntimeAvailable() (RuntimeEngine, RuntimeSettings, error) {
	e := s.runtimeEngine()
	if e == nil {
		return nil, RuntimeSettings{}, runtimeUnavailable("用户隔离运行时未启用（runtime.enabled=false 或未接线）",
			"设置 runtime.enabled=true 并确保 `zeokeel runtime doctor` 通过后重启")
	}
	st := e.Settings().Normalize()
	if !st.Enabled {
		msg := "用户隔离运行时已禁用"
		if st.DisabledReason != "" {
			msg += "：" + st.DisabledReason
		}
		return nil, st, runtimeUnavailable(msg,
			"修复 `zeokeel runtime doctor` 报告的问题后重启；未启用期间 runtime.* 能力不可用（20.2.5）")
	}
	return e, st, nil
}
