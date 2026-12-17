package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// 沙箱执行错误类别。
var (
	// ErrUnsupported 表示当前环境不满足沙箱运行前置（非 Linux、非 root、userns/overlay/pivot_root/cgroup 不可用等）。
	// 调用方应显式禁用沙箱并提示（20.2.5），不得静默降级。
	ErrUnsupported = errors.New("当前环境不支持沙箱运行时")
	// ErrTimeout 表示命令执行（或 init 初始化阶段）超过超时上限；具体错误为 *TimeoutError。
	ErrTimeout = errors.New("沙箱执行超时")
	// ErrCanceled 表示调用方 ctx 被取消或超期；具体错误包装 ctx.Err()。
	ErrCanceled = errors.New("沙箱执行被取消")
	// ErrWaitTimeout 表示杀进程后等待回收超时（极少见，通常意味着内核/驱动异常）。
	ErrWaitTimeout = errors.New("等待沙箱进程退出超时")
)

// UnsupportedError 携带环境不支持的具体原因；errors.Is(err, ErrUnsupported) 为真。
type UnsupportedError struct {
	Reason string
}

func (e *UnsupportedError) Error() string { return fmt.Sprintf("%s：%s", ErrUnsupported, e.Reason) }

// Unwrap 使 errors.Is(err, ErrUnsupported) 成立。
func (e *UnsupportedError) Unwrap() error { return ErrUnsupported }

// SetupError 是沙箱初始化（父进程启动/init 子进程挂载、切换根、降权、exec）失败。
// Unsupported=true 表示失败源于环境能力缺失（供集成测试 Skip 与自动禁用判定）。
type SetupError struct {
	Stage       string
	Unsupported bool
	Err         error
}

func (e *SetupError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("沙箱初始化失败（%s）", e.Stage)
	}
	return fmt.Sprintf("沙箱初始化失败（%s）: %v", e.Stage, e.Err)
}

// Unwrap 返回底层错误。
func (e *SetupError) Unwrap() error { return e.Err }

// Is 使 Unsupported=true 的 SetupError 被 errors.Is(err, ErrUnsupported) 命中。
func (e *SetupError) Is(target error) bool { return e.Unsupported && target == ErrUnsupported }

// TimeoutError 是超时错误；Phase 为 "run"（命令执行）或 "setup"（init 初始化）。
type TimeoutError struct {
	Timeout time.Duration
	Phase   string
}

func (e *TimeoutError) Error() string {
	if e.Phase == "setup" {
		return fmt.Sprintf("%s：初始化阶段超过 %s", ErrTimeout, e.Timeout)
	}
	return fmt.Sprintf("%s：超过 %s，已终止整个进程组", ErrTimeout, e.Timeout)
}

// Unwrap 使 errors.Is(err, ErrTimeout) 成立。
func (e *TimeoutError) Unwrap() error { return ErrTimeout }

// ExecRequest 是一次沙箱执行请求。
type ExecRequest struct {
	Session
	Command   []string      // argv；Command[0] 为绝对路径或裸命令名（按沙箱内 PATH 解析）
	Env       []string      // 追加/覆盖默认环境变量（KEY=VALUE）；不传入宿主环境变量
	WorkDir   string        // 沙箱内工作目录（规范化绝对路径）；默认 /mnt/workspace
	Timeout   time.Duration // 命令执行超时（不含 init 初始化阶段）；0 = DefaultTimeout；<0 非法
	OutputDir string        // 可选：完整 stdout/stderr 落盘目录（生成 stdout、stderr 文件）；不得位于 rootfs/workspace 内
	Hostname  string        // 沙箱 UTS 主机名；默认 zeokeel-sandbox
	// Bridge 可选：注入本次执行的 zeokeel-call 桥（任务专属 socket + token，20.3.11）。
	// nil 时不注入任何桥文件（/run/zeokeel 保持空）；非 nil 时 init 必须在 pivot_root 后完成 bind 挂载与 token 写入，
	// 否则本次执行失败（不允许在缺少能力桥的情况下运行脚本）。
	Bridge *BridgeMount
	// Network 可选：本次执行的强制出网网络接入规划（veth /30 + nft REDIRECT，20.2.6；task-20）。
	// 非 nil 时：父进程在放行 init 前创建 veth/宿主侧/nft 并把 guest 对端移入沙箱 netns；init 用 netlink 配置 guest
	// 地址/默认路由。确保无权限/缺工具时**回退环回模式**并告警（不阻断命令执行；告警在 ExecResult.Warnings，平台写入审计）；
	// 网络接入失败时本沙箱不具备强制重定向，调用方不得声称强制出网。nil 时保持纯环回代理模式（HTTP_PROXY 由平台注入）。
	Network *NetPlan
	// ReadOnlyMounts 可选：本次执行的只读挂载（ADR-385，连接器目录 → /opt/zeokeel/connectors/<名称>）；
	// 源必须是存在的宿主目录，目标在 /opt/zeokeel/ 下且互不重叠；挂载为 ro,nosuid,nodev（允许执行）。
	ReadOnlyMounts []ReadOnlyMount
	// Stdin 可选：命令的标准输入（命令型 MCP 的 stdio 通道，ADR-414）。必须是 *os.File（通常是 os.Pipe 的读端），
	// 否则 exec 会起一个复制 goroutine、Wait 要等它读到 EOF 才返回。nil 时为 /dev/null（原行为）。
	// 调用方在 Exec 返回后自行关闭。
	Stdin *os.File
	// StdoutTee / StderrTee 可选：命令输出在采集 head/tail 的同时实时写给调用方（不等命令结束）。
	// 写入在复制 goroutine 里进行，必须持续消费，不能长时间阻塞（否则命令写满管道后会卡住）。
	StdoutTee io.Writer
	StderrTee io.Writer
	// Concurrent 走长驻进程通道（命令型 MCP，ADR-414）：只在准备会话目录时短暂持有会话执行锁，命令运行期间不占锁，
	// 同一会话的多个长驻进程与普通命令可以并发（各自独立的挂载点/workdir/cgroup/netns，共享会话 upper 与工作区）。
	// DestroySession 会等这类进程全部退出后才删会话目录（调用方应先取消它们）。
	Concurrent bool
}

// ExecResult 是一次沙箱执行的结果（对应 20.3.12 的 sandbox_exec_result 与输出采集）。
type ExecResult struct {
	ExitCode    int           // 退出码；被信号终止时为 128+signal；无法取得时为 -1
	TimedOut    bool          // 命令执行超时（TimeoutError）
	Canceled    bool          // 调用方取消/ctx 到期
	StartedAt   time.Time     // 命令开始执行时间（init 报告就绪后）
	EndedAt     time.Time     // 进程回收完成时间
	Duration    time.Duration // EndedAt - StartedAt
	StdoutHead  []byte        // 前 8KB
	StdoutTail  []byte        // 后 8KB
	StderrHead  []byte        // 前 8KB
	StderrTail  []byte        // 后 8KB
	StdoutBytes int64         // stdout 总字节数
	StderrBytes int64         // stderr 总字节数
	StdoutFile  string        // OutputDir 非空时的完整 stdout 文件路径；否则为空
	StderrFile  string        // OutputDir 非空时的完整 stderr 文件路径；否则为空
	Warnings    []string      // 非致命告警（如 sysfs 挂载降级、完整输出写盘失败、清理告警）
}

// Manager 是沙箱运行时管理器：无状态执行（每次 Exec 一个隔离实例），线程安全。
type Manager struct {
	cfg    RuntimeConfig
	bounds UIDBounds
	locks  *keyedLocks
	procs  *procCounter
	seq    atomic.Uint64

	// initExeOnce/initExePath/initExeErr：init 子进程以宿主非特权 uid 运行，必须能 exec init 二进制；
	// 平台二进制本身可能在 root-only 目录（如 /tmp/go-build 或受限 /app），因此首次执行时把自身复制到
	// UsersDir/.init/zeokeel-init（root 属主 0755，目录 0711，host_uid 可读/执行；沙箱内不可见）。
	initExeOnce sync.Once
	initExePath string
	initExeErr  error

	// activeMu/active：本进程在途执行 ID（CleanupStale 不得触碰）。
	activeMu sync.Mutex
	active   map[string]bool

	// disks：每用户磁盘镜像（ADR-269）；measure 模式下各操作为空操作。
	disks *diskManager
}

// New 校验并规范化配置，创建管理器。
func New(cfg RuntimeConfig) (*Manager, error) {
	cfg = cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	bounds, err := cfg.UIDBounds()
	if err != nil {
		return nil, err
	}
	return &Manager{cfg: cfg, bounds: bounds, locks: newKeyedLocks(), procs: newProcCounter(), disks: newDiskManager(cfg.UsersDir, cfg.DiskMode)}, nil
}

// Config 返回规范化后的运行时配置。
func (m *Manager) Config() RuntimeConfig { return m.cfg }

// Layout 返回目录布局策略。
func (m *Manager) Layout() Layout {
	return Layout{RootfsDir: m.cfg.RootfsDir, UsersDir: m.cfg.UsersDir}
}

// UIDBounds 返回 host_uid/host_gid 允许区间。
func (m *Manager) UIDBounds() UIDBounds { return m.bounds }

// keyedLocks 是按 key 串行化的互斥锁（同 key 的 Exec 排队；不同 key 可并发）。
// 同一会话运行时的普通执行串行（共享 upper，workspace 的属主切换也依赖该串行化）；长驻进程（Concurrent）只在准备目录时持锁。
type keyedLocks struct {
	mu sync.Mutex
	m  map[string]chan struct{}
}

func newKeyedLocks() *keyedLocks { return &keyedLocks{m: map[string]chan struct{}{}} }

func (k *keyedLocks) lock(ctx context.Context, key string) (func(), error) {
	k.mu.Lock()
	ch, ok := k.m[key]
	if !ok {
		ch = make(chan struct{}, 1)
		k.m[key] = ch
	}
	k.mu.Unlock()
	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// procCounter 记录每个会话在运行的长驻进程数（Concurrent 通道）；DestroySession 据此等待它们退出。
type procCounter struct {
	mu      sync.Mutex
	n       map[string]int
	changed chan struct{} // 计数变化时关闭并换新，等待方据此重新检查
}

func newProcCounter() *procCounter {
	return &procCounter{n: map[string]int{}, changed: make(chan struct{})}
}

// enter 登记一个长驻进程；返回的函数撤销登记（只能调用一次）。
func (p *procCounter) enter(key string) func() {
	p.mu.Lock()
	p.n[key]++
	p.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			if p.n[key]--; p.n[key] <= 0 {
				delete(p.n, key)
			}
			close(p.changed)
			p.changed = make(chan struct{})
			p.mu.Unlock()
		})
	}
}

// wait 等到该会话没有长驻进程（可被 ctx 取消）。
func (p *procCounter) wait(ctx context.Context, key string) error {
	for {
		p.mu.Lock()
		n, ch := p.n[key], p.changed
		p.mu.Unlock()
		if n == 0 {
			return nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return fmt.Errorf("等待会话内的常驻进程退出时被取消: %w", ctx.Err())
		}
	}
}

func lockKey(userID, runtimeID string) string { return userID + "\x00" + runtimeID }

var envKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// 沙箱默认 HOME 位于用户级持久工作区的隐藏子目录（ADR-226）：会话改动层（upper）随会话过期删除，
// 放在工作区才能让 npm -g、pip install、~/.cache、~/.gitconfig 等语言级安装与配置跨会话保留。
const (
	// DefaultSandboxHome 是沙箱内默认 HOME（工作区内隐藏目录，文件页默认不展示）。
	DefaultSandboxHome = "/mnt/workspace/.home"
	// SandboxHomeDirName 是 HOME 在工作区根下的目录名（工作区文件列表默认隐藏）。
	SandboxHomeDirName = ".home"
	// defaultSystemPath 是 rootfs 内系统 PATH（语言级 bin 目录前置于其前）。
	defaultSystemPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
)

// defaultEnv 是沙箱内与 HOME 无关的默认环境变量；不继承宿主环境（避免泄露平台密钥/配置）。
// HOME 及其派生变量（NPM_CONFIG_PREFIX/PYTHONUSERBASE/PATH）由 buildEnv 按最终 HOME 计算。
var defaultEnv = []string{
	"LANG=C.UTF-8",
	"TMPDIR=/tmp",
	"TERM=dumb",
	// pip 默认装到 PYTHONUSERBASE（工作区内）；Debian 的 PEP 668 externally-managed 标记会拒绝 pip 安装，
	// 而系统 site-packages 在只读镜像里本就不可改，用户级安装不会破坏系统包，故显式放行（ADR-226）。
	"PIP_USER=1",
	"PIP_BREAK_SYSTEM_PACKAGES=1",
	// 沙箱内 root 只是映射后的非特权宿主 uid：关掉 pip 的"以 root 运行"警告与 npm 的升级提示，避免干扰助理读输出。
	"PIP_ROOT_USER_ACTION=ignore",
	"NPM_CONFIG_UPDATE_NOTIFIER=false",
	// corepack（pnpm/yarn 启动器）首次运行时下载对应版本前不交互询问：沙箱里没有人回答（ADR-417）。
	"COREPACK_ENABLE_DOWNLOAD_PROMPT=0",
}

// buildEnv 合并默认环境与请求追加项；同名变量后者覆盖前者（只保留一份，避免 execve 后 getenv 取到旧值）。
// HOME 默认 DefaultSandboxHome；未显式给出时 NPM_CONFIG_PREFIX=$HOME/.npm-global、PYTHONUSERBASE=$HOME/.local，
// PATH=$NPM_CONFIG_PREFIX/bin:$PYTHONUSERBASE/bin:<系统 PATH>；调用方显式传入的同名变量一律优先。
func buildEnv(extra []string) []string {
	env := make([]string, 0, len(defaultEnv)+len(extra)+4)
	index := make(map[string]int, len(defaultEnv)+len(extra)+4)
	add := func(kv string) {
		k, _, ok := strings.Cut(kv, "=")
		if ok {
			if i, exists := index[k]; exists {
				env[i] = kv
				return
			}
			index[k] = len(env)
		}
		env = append(env, kv)
	}
	explicit := map[string]string{}
	for _, kv := range extra {
		if k, v, ok := strings.Cut(kv, "="); ok {
			explicit[k] = v
		}
	}
	pick := func(k, def string) string {
		if v, ok := explicit[k]; ok {
			return v
		}
		return def
	}
	home := pick("HOME", DefaultSandboxHome)
	npmPrefix := pick("NPM_CONFIG_PREFIX", strings.TrimRight(home, "/")+"/.npm-global")
	pyBase := pick("PYTHONUSERBASE", strings.TrimRight(home, "/")+"/.local")
	add("PATH=" + npmPrefix + "/bin:" + pyBase + "/bin:" + defaultSystemPath)
	add("HOME=" + home)
	add("NPM_CONFIG_PREFIX=" + npmPrefix)
	add("PYTHONUSERBASE=" + pyBase)
	for _, kv := range defaultEnv {
		add(kv)
	}
	for _, kv := range extra {
		add(kv)
	}
	return env
}

// homeDirFromEnv 返回环境中可由 init 自动创建的 HOME：必须是规范化的绝对路径且不是根目录；否则返回空。
func homeDirFromEnv(env []string) string {
	home := ""
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == "HOME" {
			home = v
		}
	}
	if home == "" || home == "/" || !filepath.IsAbs(home) || filepath.Clean(home) != home {
		return ""
	}
	return home
}

// validateSession 校验会话标识、uid 映射与 rootfs 是否存在，返回路径布局。
func (m *Manager) validateSession(s Session) (SessionPaths, error) {
	if err := ValidateUIDPair(m.bounds, UIDPair{UID: s.HostUID, GID: s.HostGID}); err != nil {
		return SessionPaths{}, err
	}
	paths, err := m.Layout().SessionPaths(s)
	if err != nil {
		return SessionPaths{}, err
	}
	st, err := os.Stat(paths.RootfsDir)
	if err != nil {
		return SessionPaths{}, fmt.Errorf("rootfs 目录 %q 不可用: %w", paths.RootfsDir, err)
	}
	if !st.IsDir() {
		return SessionPaths{}, fmt.Errorf("rootfs 路径 %q 不是目录", paths.RootfsDir)
	}
	return paths, nil
}

// normalizeExecRequest 校验并回填 ExecRequest 默认值；不产生任何副作用。
func (m *Manager) normalizeExecRequest(req ExecRequest) (ExecRequest, error) {
	s := req.Session
	s.Limits = s.Limits.Normalize(m.cfg.Limits)
	if err := s.Limits.Validate(); err != nil {
		return req, err
	}
	paths, err := m.validateSession(s)
	if err != nil {
		return req, err
	}
	req.Session = s

	if len(req.Command) == 0 {
		return req, fmt.Errorf("command 不能为空")
	}
	for i, a := range req.Command {
		if strings.ContainsRune(a, 0) {
			return req, fmt.Errorf("command 第 %d 个参数含 NUL", i)
		}
	}
	argv0 := req.Command[0]
	if argv0 == "" {
		return req, fmt.Errorf("command[0] 不能为空")
	}
	if strings.Contains(argv0, "/") {
		if !strings.HasPrefix(argv0, "/") {
			return req, fmt.Errorf("命令含路径时必须为绝对路径或裸命令名（按 PATH 解析），当前 %q", argv0)
		}
		if filepath.Clean(argv0) != argv0 {
			return req, fmt.Errorf("命令路径 %q 未规范化", argv0)
		}
	}

	for _, e := range req.Env {
		if strings.ContainsRune(e, 0) {
			return req, fmt.Errorf("环境变量含 NUL")
		}
		k, _, ok := strings.Cut(e, "=")
		if !ok || k == "" {
			return req, fmt.Errorf("环境变量格式应为 KEY=VALUE，当前 %q", e)
		}
		if !envKeyRe.MatchString(k) {
			return req, fmt.Errorf("环境变量名非法：%q", k)
		}
	}

	if req.WorkDir == "" {
		req.WorkDir = DefaultWorkDir
	}
	if strings.ContainsRune(req.WorkDir, 0) || !filepath.IsAbs(req.WorkDir) || filepath.Clean(req.WorkDir) != req.WorkDir {
		return req, fmt.Errorf("工作目录必须为规范化的绝对路径，当前 %q", req.WorkDir)
	}

	if req.Timeout < 0 {
		return req, fmt.Errorf("timeout 不能为负，当前 %s", req.Timeout)
	}
	if req.Timeout == 0 {
		req.Timeout = DefaultTimeout
	}

	if req.OutputDir != "" {
		if strings.ContainsRune(req.OutputDir, 0) || !filepath.IsAbs(req.OutputDir) || filepath.Clean(req.OutputDir) != req.OutputDir {
			return req, fmt.Errorf("outputDir 必须为规范化的绝对路径，当前 %q", req.OutputDir)
		}
		if withinDir(m.cfg.RootfsDir, req.OutputDir) {
			return req, fmt.Errorf("outputDir 不能位于 rootfs 目录内：%q", req.OutputDir)
		}
		if withinDir(paths.WorkspaceDir, req.OutputDir) {
			return req, fmt.Errorf("outputDir 不能位于 workspace 内（完整输出需防沙箱内篡改，请由平台在 workspace 之外收集后再写入）：%q", req.OutputDir)
		}
	}

	if req.Hostname == "" {
		req.Hostname = DefaultHostname
	}
	if err := validateHostname(req.Hostname); err != nil {
		return req, err
	}
	if err := validateBridgeMount(req.Bridge); err != nil {
		return req, err
	}
	if err := validateNetworkSpec(req.Network); err != nil {
		return req, fmt.Errorf("network 规划非法: %w", err)
	}
	if err := validateReadOnlyMounts(req.ReadOnlyMounts); err != nil {
		return req, err
	}
	return req, nil
}
