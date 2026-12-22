package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/run"
)

// 默认参数。会话 TTL、空闲超时、确认超时等规格未给出数值的项在 Options 中集中定义并写入报告。
const (
	defaultSessionTTL       = 30 * time.Minute // 会话默认有效期（/me/browser 生成后 30 分钟内连接）
	defaultAuthTimeout      = 10 * time.Second // 与扩展认证超时（10 秒）一致
	defaultIdleTimeout      = 120 * time.Second
	defaultPingInterval     = 30 * time.Second
	defaultConfirmTimeout   = 20 * time.Second // 必须小于扩展的 25 秒确认超时
	maxConfirmTimeout       = 24 * time.Second
	defaultResultGrace      = 5 * time.Second // 扩展自身超时后等待其收尾的宽限；桥接层兜底超时 = timeoutMs + grace
	defaultCleanupInterval  = 15 * time.Second
	defaultActivityCapacity = 2000
	defaultMaxActivityBytes = 4096
	defaultActivityLimit    = 50
	maxActivityLimit        = 200
	defaultConnectPath      = "/browser/bridge"
	maxTaskIDLength         = 128
	maxSeenRequestIDs       = 1000
	maxSeenApprovals        = 1000
	wsWriteTimeout          = 5 * time.Second
)

// Options 是 BrowserBridge 的配置，由 cmd/zeokeel 组装。
type Options struct {
	// PublicURL 是平台公网地址（server.public_url，https://… 或 wss://…）；用于生成 wss://<host>/browser/bridge?session=… 连接地址。
	// http/ws 会被拒绝（浏览器扩展只接受 wss://，第 20.6.5 节）。
	PublicURL string
	// Path 是 WSS 端点路径，默认 /browser/bridge。
	Path string
	// Auditor 是平台审计写入器（必填；未配置时拒绝构造 Bridge —— fail-closed）。
	Auditor Auditor
	// Confirmer 是用户确认器（域级授权与逐次确认）；为空时一律拒绝，绝不能自动放行。
	Confirmer Confirmer
	// BlockedHosts 是 StartSession 未显式给出策略快照时使用的默认黑名单（平台应始终显式传入）。
	// nil 表示没有默认策略：此时 StartSession 必须显式给出（否则拒绝，fail-closed）。
	BlockedHosts []string
	// SessionTTL 是会话默认有效期，默认 30 分钟。
	SessionTTL time.Duration
	// AuthTimeout 是连接后等待 auth 消息的时限，默认 10 秒。
	AuthTimeout time.Duration
	// IdleTimeout 是认证后两次入站消息之间的最大空闲时间，默认 120 秒。
	IdleTimeout time.Duration
	// PingInterval 是服务端主动发送应用层 ping 的间隔，默认 30 秒；负值表示关闭。
	PingInterval time.Duration
	// ConfirmTimeout 是等待 Confirmer 返回的时限，默认 20 秒（不超过 24 秒，早于扩展的 25 秒超时）。
	ConfirmTimeout time.Duration
	// ResultGrace 是桥接层兜底超时在 timeoutMs 之上的宽限，默认 5 秒。
	ResultGrace time.Duration
	// CleanupInterval 是过期会话清理周期，默认 15 秒。
	CleanupInterval time.Duration
	// ActivityCapacity 是活动环形缓冲容量（全局），默认 2000。
	ActivityCapacity int
	// MaxActivityResultBytes 是活动时间线中单条 result 的上限（超出截断；完整结果在审计），默认 4096。
	MaxActivityResultBytes int
	// Logger 默认 slog.Default()。
	Logger *slog.Logger

	// Devices 持久化长期配对设备（ADR-191）；nil 时不支持配对与设备令牌认证（只支持一次性会话令牌）。
	Devices DeviceStore
	// PairingTTL 是连接码有效期，默认 10 分钟。
	PairingTTL time.Duration
	// GrantTimeout 是域级授权等待员工决定的时限（脚本尚未下发，不受扩展 25 秒限制）；0 时等于 ConfirmTimeout。
	GrantTimeout time.Duration
	// Pairings 可选：连接码共享存储（ADR-294，多实例时由平台库实现）；nil 时连接码只在本实例内存中。
	Pairings PairingStore
	// Presence 可选：在线连接共享存储（ADR-294）；非空时连接建立、断开与每个 CleanupInterval 同步本实例的在线连接。
	Presence PresenceStore
	// InstanceID 是本实例标识（Presence 非空时必填）。
	InstanceID string
	// PlatformHost 是平台自身主机（server.public_url 的主机名）；非空时并入每个会话的站点黑名单，
	// 浏览器动作一律不能操作平台自身页面（ADR-193：助理不能在员工浏览器里替员工点确认）。
	PlatformHost string
}

// session 是 Bridge 内存中的一次浏览器桥会话。除特别说明外字段由 Bridge.mu 保护。
type session struct {
	id           string
	tokenHash    [32]byte
	userID       uuid.UUID
	taskID       string
	expiresAt    time.Time
	createdAt    time.Time
	blockedHosts []string // 站点黑名单快照

	conn    *connState
	closed  bool
	connGen uint64
	grants  map[string]time.Time // origin → 授权时间（会话级，断开即清空）
	tabBusy map[int]string       // tabId → 正在执行的 requestId（同一 tab 同时只允许一个动作）
	// requests 是当前在途请求（含等待域级授权/确认的请求）。
	requests map[string]*requestState
	// seenRequests 是本会话已接受过的 requestId 环形集合（最多 maxSeenRequestIDs 条），用于去重。
	seenRequests map[string]struct{}
	seenOrder    []string
	// approvals 是本会话见过的 approvalId 集合，用于拒绝重复确认（仅首次可被允许）。
	approvals     map[string]struct{}
	approvalOrder []string

	// 设备会话（ADR-191）：长期配对设备的一次连接；deviceID 为零表示一次性令牌会话。
	deviceID    uuid.UUID
	deviceName  string
	browserName string
	extVersion  string
	connectedAt time.Time
	// guards 是标签页保护记录（ADR-192）：tabId → 最近一次下发到该标签页的动作。
	// 扩展在脚本结束后的保护期内发出的 confirm_request 以它校验；断线即清空。
	guards map[int]*tabGuard
	// simple 是在途的简单请求（listTabs / openTab）：requestId → 等待者。
	simple map[string]*simpleRequest
	// abandoned 记录平台已放弃（超时 / 取消）的简单请求 ID 与放弃时间：插件晚到的结果直接丢弃，不算协议违规（ADR-499）。
	abandoned map[string]time.Time
	// lastTaskID 是最近一次使用浏览器的任务；stopped 是员工叫停的任务（ADR-475，user_stop.go）。
	lastTaskID string
	stopped    map[string]time.Time
}

// tabGuard 是标签页保护期内用于校验残留请求的动作快照。
type tabGuard struct {
	requestID string
	script    string
	scriptSHA string
	origin    string
	taskID    string
	purpose   string
}

// grantKey 返回域级授权键：任务 × 站点（ADR-193）；无任务的临时会话按会话级（taskID 为空）。
func grantKey(taskID, origin string) string { return taskID + "\x00" + origin }

// requestState 是一次 evaluate 动作的状态。
type requestState struct {
	requestID      string
	tabID          int
	expectedOrigin string
	script         string
	scriptSHA      string
	timeoutMS      int
	taskID         string
	purpose        string
	startedAt      time.Time
	conn           *connState
	done           chan reqOutcome
	// ctx 是本请求的生命周期上下文（连接断开/停止/过期/请求完成时取消）：域级授权等待必须随会话失效而取消。
	ctx    context.Context
	cancel context.CancelFunc

	// 以下由 Bridge.mu 保护。
	finished      bool
	startSeen     bool
	startURL      string
	startTitle    string
	startAt       time.Time
	confirmations []ConfirmationAudit
	confWG        sync.WaitGroup
}

type reqOutcome struct {
	result *resultOutcome
	err    *Error
}

type resultOutcome struct {
	Value    json.RawMessage
	TypeName string
	URL      string
	Title    string
	TabID    int
	At       time.Time
}

// Bridge 是浏览器插件 WSS 协议 v1 的平台侧会话与动作分发器（第 20.6.5 节）。
// 所有会话、令牌哈希、域级授权与活动时间线都只在内存中；服务重启或断开连接即失效。
type Bridge struct {
	opts        Options
	connectBase string // wss://host[…]/browser/bridge
	logger      *slog.Logger

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	closed bool

	mu       sync.Mutex
	sessions map[string]*session
	activity *activityRing
	// presenceKick 触发一次在线状态同步（连接建立 / 断开时，ADR-294）。
	presenceKick chan struct{}
	// pairings 是未使用的连接码（ADR-191）：code → 配对；每个用户同时只有一个。
	pairings map[string]*pairing
	// disabled 为 true 表示管理员关闭了浏览器连接（ADR-194）：拒绝认证/配对/动作。由 mu 保护。
	disabled bool
}

// New 校验配置并创建 Bridge。缺少 Auditor、公网地址或配置非法时返回错误（fail-closed）。
func New(opts Options) (*Bridge, error) {
	if opts.Auditor == nil {
		return nil, errors.New("browser: 缺少审计写入器（Auditor）")
	}
	if opts.PublicURL == "" {
		return nil, errors.New("browser: 缺少公网地址（PublicURL）")
	}
	path := opts.Path
	if path == "" {
		path = defaultConnectPath
	}
	if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "?#") {
		return nil, fmt.Errorf("browser: 端点路径 %q 非法", path)
	}
	connectBase, err := buildConnectBase(opts.PublicURL, path)
	if err != nil {
		return nil, err
	}
	if opts.SessionTTL < 0 {
		return nil, errors.New("browser: SessionTTL 不能为负")
	}
	if opts.SessionTTL == 0 {
		opts.SessionTTL = defaultSessionTTL
	}
	if opts.AuthTimeout < 0 {
		return nil, errors.New("browser: AuthTimeout 不能为负")
	}
	if opts.AuthTimeout == 0 {
		opts.AuthTimeout = defaultAuthTimeout
	}
	if opts.IdleTimeout < 0 {
		return nil, errors.New("browser: IdleTimeout 不能为负")
	}
	if opts.IdleTimeout == 0 {
		opts.IdleTimeout = defaultIdleTimeout
	}
	if opts.PingInterval == 0 {
		opts.PingInterval = defaultPingInterval
	}
	if opts.ConfirmTimeout < 0 {
		return nil, errors.New("browser: ConfirmTimeout 不能为负")
	}
	if opts.ConfirmTimeout == 0 {
		opts.ConfirmTimeout = defaultConfirmTimeout
	}
	if opts.ConfirmTimeout > maxConfirmTimeout {
		return nil, fmt.Errorf("browser: ConfirmTimeout 不能超过 %v（扩展 25 秒确认超时）", maxConfirmTimeout)
	}
	if opts.ResultGrace < 0 {
		return nil, errors.New("browser: ResultGrace 不能为负")
	}
	if opts.ResultGrace == 0 {
		opts.ResultGrace = defaultResultGrace
	}
	if opts.CleanupInterval < 0 {
		return nil, errors.New("browser: CleanupInterval 不能为负")
	}
	if opts.CleanupInterval == 0 {
		opts.CleanupInterval = defaultCleanupInterval
	}
	if opts.ActivityCapacity < 0 {
		return nil, errors.New("browser: ActivityCapacity 不能为负")
	}
	if opts.ActivityCapacity == 0 {
		opts.ActivityCapacity = defaultActivityCapacity
	}
	if opts.MaxActivityResultBytes < 0 {
		return nil, errors.New("browser: MaxActivityResultBytes 不能为负")
	}
	if opts.MaxActivityResultBytes == 0 {
		opts.MaxActivityResultBytes = defaultMaxActivityBytes
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.PairingTTL < 0 || opts.GrantTimeout < 0 {
		return nil, errors.New("browser: PairingTTL / GrantTimeout 不能为负")
	}
	if opts.PairingTTL == 0 {
		opts.PairingTTL = defaultPairingTTL
	}
	if opts.GrantTimeout == 0 {
		opts.GrantTimeout = opts.ConfirmTimeout
	}
	if opts.PlatformHost != "" {
		norm, err := NormalizeBlockedHosts([]string{opts.PlatformHost})
		if err != nil || len(norm) != 1 {
			return nil, fmt.Errorf("browser: 平台主机 %q 非法", opts.PlatformHost)
		}
		opts.PlatformHost = norm[0]
	}
	// 默认策略快照：显式给出时先校验；nil 表示没有默认值（StartSession 必须显式传入）。
	if opts.BlockedHosts != nil {
		norm, err := NormalizeBlockedHosts(opts.BlockedHosts)
		if err != nil {
			return nil, fmt.Errorf("browser: 默认站点黑名单非法: %w", err)
		}
		opts.BlockedHosts = norm
	}
	ctx, cancel := context.WithCancel(context.Background())
	b := &Bridge{
		opts:        opts,
		connectBase: connectBase,
		logger:      opts.Logger,
		ctx:         ctx,
		cancel:      cancel,
		done:        make(chan struct{}),
		sessions:    make(map[string]*session),
		activity:    newActivityRing(opts.ActivityCapacity),
		pairings:    make(map[string]*pairing),
	}
	b.presenceKick = make(chan struct{}, 1)
	// 过期会话清理：关闭连接、清理在途请求与域级授权（断开/过期即全部失效）；顺带同步共享在线状态（ADR-294）。
	run.Go(ctx, "browser-session-cleanup", func(ctx context.Context) error {
		defer close(b.done)
		ticker := time.NewTicker(opts.CleanupInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-ticker.C:
				b.cleanupExpired()
				b.syncPresence(ctx)
			case <-b.presenceKick:
				b.syncPresence(ctx)
			}
		}
	}, func(name string, err error) {
		b.logger.Error("浏览器桥后台协程异常退出", "name", name, "error", err)
	})
	return b, nil
}

// buildConnectBase 把 PublicURL 与端点路径组合为 wss://host/path 形式。
func buildConnectBase(publicURL, path string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(publicURL))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("browser: 公网地址 %q 非法", publicURL)
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "wss":
	default:
		return "", fmt.Errorf("browser: 公网地址 %q 必须使用 https:// 或 wss://（浏览器扩展只接受 wss://）", publicURL)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("browser: 公网地址 %q 不能包含用户信息、查询或片段", publicURL)
	}
	basePath := strings.TrimRight(u.Path, "/")
	return "wss://" + u.Host + basePath + path, nil
}

// Close 关闭 Bridge：停止清理协程、撤销全部会话、断开连接、清理在途请求与授权。可重复调用。
func (b *Bridge) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		<-b.done
		return nil
	}
	b.closed = true
	var conns []*connState
	for id, s := range b.sessions {
		if c := b.removeSessionLocked(s, CodeSessionClosed, "浏览器桥已关闭"); c != nil {
			conns = append(conns, c)
		}
		delete(b.sessions, id)
	}
	b.mu.Unlock()
	b.cancel()
	for _, c := range conns {
		c.shutdown(true)
	}
	<-b.done
	return nil
}
