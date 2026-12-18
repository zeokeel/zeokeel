package platform

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/run"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// SandboxEngineOptions 是真实沙箱引擎（SandboxEngine）的可选参数。
type SandboxEngineOptions struct {
	// DisableCgroup 仅用于测试或显式 ZEOKEEL_DEV=1 开发降级：跳过 cgroup 限额。
	// 生产（runtime.enabled=true 且非开发模式）不得置为 true；配置层没有 DisableCgroup 用户配置项，
	// 由 cmd/zeokeel/runtime.go 的 setupRuntime 仅在该显式开关下设置，并在启动日志与 doctor 中告警。
	DisableCgroup bool
	Logger        *slog.Logger
	// ListenAddr 是每任务出网代理的宿主监听地址（默认 127.0.0.1:0，即环回随机端口）。
	// 每任务分配一个独立环回端口（StartTaskEgress 等显式路径）；默认 Exec 的强制出网走会话级网络接入（RuntimeNetwork，task-20）。
	ListenAddr string
	// 透传给 sandbox.EgressOptions 的明文 HTTP 代理限制（默认由 sandbox 决定：2m 空闲超时 / 请求体 16MiB / 响应体不限）。
	RequestTimeout  time.Duration
	MaxRequestBody  int64
	MaxResponseBody int64
	// DialContext 可选：出网代理上游拨号钩子（测试用：把透明/显式代理恢复出的目标映射到本地回显/HTTP 服务，
	// 不依赖外网）；nil 时使用默认 net.Dialer（生产）。显式 HTTP 代理与透明重定向代理共用。
	DialContext sandbox.EgressDialFunc
	// NetworkNameTag 可选：会话网络命名标签（1-2 位小写字母/数字；默认空 = 生产命名 zeokeel-hXXXX/inet zeokeel_XXXX）。
	// 测试用（如 "pt"）把 veth/nft 表名与其它测试包/默认命名隔离，避免 `go test ./...` 并行或孤儿清理互相影响；
	// 不改变 /30 地址与端口分配。
	NetworkNameTag string
	// EgressDeny 是部署登记的平台依赖地址（平台数据库 host:port、平台监听地址等，ADR-187），追加到
	// sandbox.DefaultEgressDenyPolicy（宿主环回/网卡、链路本地/元数据、沙箱网段）之上；沙箱出网一律拒绝这些目标。
	EgressDeny []string
	// EgressDenyPolicy 可选：整体替换拦截策略（仅测试：把本机回显服务当作"外网"上游）；生产不设置。
	EgressDenyPolicy *sandbox.EgressDenyPolicy
}

// SandboxEngine 是 RuntimeEngine + RuntimeEgress 的生产实现：internal/sandbox.Manager 执行命令，
// internal/sandbox.EgressProxy 提供每任务出网代理；聚合记录经 flush 回调写入 platform.sandbox_egress
// （cmd 注入 svc.EgressFlush；测试可注入 fake flush）。
type SandboxEngine struct {
	settings RuntimeSettings
	mgr      *sandbox.Manager
	proxy    *sandbox.EgressProxy
	log      *slog.Logger
	listen   string

	mu      sync.Mutex
	tasks   map[uuid.UUID]*sandboxTaskProxy
	runCtx  context.Context
	runStop context.CancelFunc
	started bool
	closed  bool

	// 强制出网网络接入（task-20）：每会话 NetPlan + 双端口 freebind 监听；由 netMu 保护（与 tasks 锁分离，
	// 避免网络监听启动/停止与任务代理/flush 互相等待）。
	netMu    sync.Mutex
	networks map[uuid.UUID]*runtimeNetwork
	netAlloc *sandbox.NetworkAllocator
}

type sandboxTaskProxy struct {
	ln     net.Listener
	cancel context.CancelFunc
	port   int
	done   chan struct{} // ServeTask 返回（在途请求均已写入聚合）后关闭
}

// NewSandboxEngine 构造真实沙箱引擎（不执行 IO 探测；是否可用由平台启动时的 Probe 决定）。
// flush 为出网聚合记录落库回调（通常为 (*Service).EgressFlush）；为 nil 时出网记录无法落库（gc CLI 场景不需要）。
func NewSandboxEngine(settings RuntimeSettings, flush sandbox.EgressFlushFunc, opts SandboxEngineOptions) (*SandboxEngine, error) {
	settings = settings.Normalize()
	if err := settings.Validate(); err != nil {
		return nil, err
	}
	if settings.OwnerInstance == uuid.Nil {
		// owner_instance 允许为空（gc CLI 等），但生产 serve 应传入实例 ID。
	}
	sbCfg := sandbox.RuntimeConfig{
		Enabled:       true,
		RootfsDir:     settings.RootfsDir,
		UsersDir:      settings.UsersDir,
		UIDRange:      fmt.Sprintf("%d-%d", settings.UIDBounds.Min, settings.UIDBounds.Max),
		CgroupRoot:    settings.CgroupRoot,
		StagingDir:    filepath.Join(settings.UsersDir, ".staging"),
		DisableCgroup: opts.DisableCgroup,
		Egress: sandbox.EgressConfig{
			Mode: settings.EgressMode, FlushInterval: settings.EgressFlushInterval, RetentionDays: settings.EgressRetentionDays,
		},
		Limits:   sandbox.DefaultLimits(),
		DiskMode: settings.DiskMode,
	}
	mgr, err := sandbox.New(sbCfg)
	if err != nil {
		return nil, fmt.Errorf("创建沙箱管理器失败: %w", err)
	}
	listen := opts.ListenAddr
	if listen == "" {
		listen = "127.0.0.1:0"
	}
	netCfg, err := settings.NetworkConfig() // Validate 已校验，这里取值
	if err != nil {
		return nil, err
	}
	deny := opts.EgressDenyPolicy
	if deny == nil {
		deny = sandbox.DefaultEgressDenyPolicyFor(netCfg.Subnet) // 沙箱网段按配置拒绝（ADR-187/249）
		if err := deny.AddTargets(opts.EgressDeny...); err != nil {
			return nil, fmt.Errorf("出网拦截目标非法: %w", err)
		}
	}
	proxy := sandbox.NewEgressProxy(sandbox.EgressOptions{
		Deny:            deny,
		FlushInterval:   settings.EgressFlushInterval,
		Flush:           flush,
		RequestTimeout:  opts.RequestTimeout,
		MaxRequestBody:  opts.MaxRequestBody,
		MaxResponseBody: opts.MaxResponseBody,
		DialContext:     opts.DialContext,
	})
	return &SandboxEngine{
		settings: settings, mgr: mgr, proxy: proxy, log: opts.Logger, listen: listen, tasks: map[uuid.UUID]*sandboxTaskProxy{},
		networks: map[uuid.UUID]*runtimeNetwork{}, netAlloc: sandbox.NewNetworkAllocator(netCfg.Options(opts.NetworkNameTag)),
	}, nil
}

// EgressActivity 实现 RuntimeEgressActivity（ADR-241）：任务标签累计经出网代理的访问次数。
func (e *SandboxEngine) EgressActivity(taskLabel string) int64 {
	return e.proxy.TaskActivity(taskLabel)
}

// Settings 实现 RuntimeEngine。
func (e *SandboxEngine) Settings() RuntimeSettings {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.settings
}

// SetEnabled 更新引擎的启用状态与禁用原因：setupRuntime 在环境自检失败时用它显式自动禁用（20.2.5）；
// 测试也可用于构造 disabled 场景。禁用后 runtime.* 能力返回 unavailable 并带 DisabledReason。
func (e *SandboxEngine) SetEnabled(enabled bool, reason string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.settings.Enabled = enabled
	e.settings.DisabledReason = reason
}

// Probe 转发 sandbox.Manager.Probe（环境自检：userns/root/cgroup/rootfs/users/staging-mounts），
// 供 setupRuntime 自动禁用判定与 `zeokeel runtime doctor` 使用。
func (e *SandboxEngine) Probe(ctx context.Context) sandbox.ProbeReport {
	return e.mgr.Probe(ctx)
}

// Prepare 实现 RuntimeEngine。
func (e *SandboxEngine) Prepare(ctx context.Context, sess sandbox.Session) (sandbox.SessionPaths, error) {
	return e.mgr.Prepare(ctx, sess)
}

// Exec 实现 RuntimeEngine。
func (e *SandboxEngine) Exec(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
	return e.mgr.Exec(ctx, req)
}

// DestroySession 实现 RuntimeEngine（停止/重置/GC 时杀进程组并删除会话 upper，保留 workspace）。
func (e *SandboxEngine) DestroySession(ctx context.Context, userID, runtimeID string) error {
	return e.mgr.DestroySession(ctx, userID, runtimeID)
}

// DestroyWorkspace 实现 RuntimeEngine（GC 回收用户级 workspace）。
func (e *SandboxEngine) DestroyWorkspace(ctx context.Context, userID string) error {
	return e.mgr.DestroyWorkspace(ctx, userID)
}

// EnsureUserDisk 实现 RuntimeWorkspaceMounter（ADR-299）：平台读写工作区文件前确保员工磁盘镜像已挂载。
func (e *SandboxEngine) EnsureUserDisk(ctx context.Context, userID string) error {
	return e.mgr.EnsureUserDisk(ctx, userID)
}

// DiskMode 实现 RuntimeDiskImages（ADR-269）：生效的磁盘配额模式与说明（首次调用时探测）。
func (e *SandboxEngine) DiskMode() (string, string) {
	return e.mgr.DiskMode(), e.mgr.DiskModeReason()
}

// DiskUsage 实现 RuntimeDiskImages：用户磁盘镜像的 statfs 用量。
func (e *SandboxEngine) DiskUsage(userID string) (sandbox.DiskUsage, bool) {
	return e.mgr.DiskUsage(userID)
}

// SessionDiskUsage 实现 RuntimeSessionDisks：会话临时镜像的 statfs 用量（ADR-462）。
func (e *SandboxEngine) SessionDiskUsage(userID, runtimeID string) (sandbox.DiskUsage, bool) {
	return e.mgr.SessionDiskUsage(userID, runtimeID)
}

// PathUsage 实现 RuntimeEngine：累计路径下普通文件大小；路径不存在返回 (0,false,nil)。
func (e *SandboxEngine) PathUsage(ctx context.Context, path string) (int64, bool, error) {
	if err := ctx.Err(); err != nil {
		return 0, false, err
	}
	if path == "" {
		return 0, false, fmt.Errorf("路径为空")
	}
	fi, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("检查路径 %q 失败: %w", path, err)
	}
	if !fi.IsDir() {
		if fi.Mode().IsRegular() {
			return fi.Size(), true, nil
		}
		return 0, true, nil
	}
	var total int64
	err = filepath.WalkDir(path, func(p string, d os.DirEntry, werr error) error {
		if werr != nil {
			// 并发删除导致的 ENOENT 视为已不存在，不阻断统计
			if os.IsNotExist(werr) {
				return nil
			}
			return werr
		}
		if d.Type().IsRegular() {
			if info, ierr := d.Info(); ierr == nil {
				total += info.Size()
			}
		}
		return nil
	})
	if err != nil {
		return 0, true, fmt.Errorf("统计路径 %q 占用失败: %w", path, err)
	}
	return total, true, nil
}

// CleanupStaleExecs 实现 RuntimeStaleCleaner：回收崩溃遗留的 exec-* 执行目录、暂存挂载与空 cgroup（ADR-189）。
func (e *SandboxEngine) CleanupStaleExecs(ctx context.Context, olderThan time.Duration) (sandbox.StaleCleanup, error) {
	return e.mgr.CleanupStale(ctx, olderThan)
}

// Start 启动后台 flush 循环（周期把出网聚合写入入口回调）；ctx 取消时做最后一次 flush。
// 可重复调用（幂等）；未调用 Start 时每任务代理仍可用，StopTaskProxy 会强制 flush。
func (e *SandboxEngine) Start(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return errors.New("沙箱引擎已关闭")
	}
	if e.started {
		return nil
	}
	e.runCtx, e.runStop = context.WithCancel(ctx)
	e.started = true
	rctx := e.runCtx
	if e.proxy != nil {
		run.Go(rctx, "runtime-egress-flush", func(ctx context.Context) error {
			return e.proxy.Run(rctx)
		}, func(name string, err error) {
			if err != nil && e.log != nil {
				e.log.Error("运行时出网聚合 flush 循环退出", "err", err)
			}
		})
	}
	return nil
}

// Close 停止引擎：取消任务代理监听、停止 flush 循环并强制 flush 一次（用于 serve 关闭）。
func (e *SandboxEngine) Close(ctx context.Context) error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	stop := e.runStop
	tasks := make([]*sandboxTaskProxy, 0, len(e.tasks))
	for id, p := range e.tasks {
		tasks = append(tasks, p)
		delete(e.tasks, id)
	}
	proxy := e.proxy
	e.mu.Unlock()
	if stop != nil {
		stop()
	}
	for _, p := range tasks {
		p.cancel()
		_ = p.ln.Close()
	}
	// 停止全部会话网络监听并释放规划/端口（先关监听，再统一 flush；由 proxy.FlushNow 落库残留聚合）。
	e.netMu.Lock()
	nets := make([]*runtimeNetwork, 0, len(e.networks))
	for id, n := range e.networks {
		nets = append(nets, n)
		delete(e.networks, id)
	}
	e.netMu.Unlock()
	for _, n := range nets {
		n.cancel()
		_ = n.httpLn.Close()
		_ = n.transLn.Close()
	}
	for _, n := range nets {
		// 关闭引擎时 best-effort 清理已知规划的宿主 veth/nft；随后仍做一次全局 flush（Close 为关停语义，drain 全部标签）。
		e.teardownNetworkPlan(n.plan)
		if e.netAlloc != nil && n.plan != nil {
			e.netAlloc.Release(n.plan.RuntimeID)
		}
	}
	if proxy != nil {
		if err := proxy.FlushNow(ctx); err != nil {
			return err
		}
		_ = proxy.Close()
	}
	return nil
}

// StartTaskProxy 实现 RuntimeEgress：为任务分配一个环回监听端口并启动代理服务（幂等）。
func (e *SandboxEngine) StartTaskProxy(ctx context.Context, taskID uuid.UUID) (RuntimeEgressEndpoint, error) {
	if taskID == uuid.Nil {
		return RuntimeEgressEndpoint{}, fmt.Errorf("taskId 不能为空")
	}
	if e.proxy == nil {
		return RuntimeEgressEndpoint{}, errors.New("出网代理未初始化")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return RuntimeEgressEndpoint{}, errors.New("沙箱引擎已关闭")
	}
	if p, ok := e.tasks[taskID]; ok {
		return RuntimeEgressEndpoint{TaskID: taskID, Port: p.port, ProxyURL: "http://" + p.ln.Addr().String()}, nil
	}
	ln, err := net.Listen("tcp", e.listen)
	if err != nil {
		return RuntimeEgressEndpoint{}, fmt.Errorf("分配出网代理监听端口失败: %w", err)
	}
	port := 0
	if addr, ok := ln.Addr().(*net.TCPAddr); ok {
		port = addr.Port
	}
	base := e.runCtx
	if base == nil {
		base = context.Background()
	}
	taskCtx, cancel := context.WithCancel(base)
	proxy := e.proxy
	log := e.log
	id := taskID
	done := make(chan struct{})
	run.Go(taskCtx, "runtime-egress-serve-"+id.String(), func(ctx context.Context) error {
		defer close(done)
		return proxy.ServeTask(taskCtx, id.String(), ln)
	}, func(name string, err error) {
		if err != nil && log != nil {
			log.Error("任务出网代理退出", "taskId", id.String(), "err", err)
		}
	})
	e.tasks[taskID] = &sandboxTaskProxy{ln: ln, cancel: cancel, port: port, done: done}
	return RuntimeEgressEndpoint{TaskID: taskID, Port: port, ProxyURL: "http://" + ln.Addr().String()}, nil
}

// StopTaskProxy 实现 RuntimeEgress：停止该任务的代理监听并强制 flush 聚合记录（任务终态必须调用；幂等）。
func (e *SandboxEngine) StopTaskProxy(ctx context.Context, taskID uuid.UUID) error {
	e.mu.Lock()
	p := e.tasks[taskID]
	if p != nil {
		delete(e.tasks, taskID)
	}
	e.mu.Unlock()
	if p != nil {
		p.cancel()
		_ = p.ln.Close()
		// 等代理服务中断并记录完在途请求再 flush，避免终态落库漏掉最后一次请求（有上限，不无限阻塞终态处理）。
		if p.done != nil {
			select {
			case <-p.done:
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
			}
		}
	}
	if e.proxy == nil {
		return nil
	}
	if err := e.proxy.FlushTask(ctx, taskID.String()); err != nil {
		return fmt.Errorf("任务终态 flush 出网记录失败: %w", err)
	}
	return nil
}

// FlushTaskProxy 实现 RuntimeEgress：只 flush 指定任务的聚合记录而不停止监听。
func (e *SandboxEngine) FlushTaskProxy(ctx context.Context, taskID uuid.UUID) error {
	if e.proxy == nil {
		return nil
	}
	if err := e.proxy.FlushTask(ctx, taskID.String()); err != nil {
		return fmt.Errorf("flush 出网记录失败: %w", err)
	}
	return nil
}

//
// ---- 强制出网网络接入（RuntimeNetwork 实现；task-20 C 项） ----
//

// NetworkAvailable 实现 RuntimeNetwork：报告当前宿主是否具备默认 Exec 网络接入前置。
//   - runtime.egress.network=off → 不可用（显式关闭；平台回退环回模式并告警，不声称强制出网）；
//   - 否则按 sandbox.NetworkProbe（root、CAP_NET_ADMIN、ip、nft）判定；不可用时给出缺失原因/处置提示。
func (e *SandboxEngine) NetworkAvailable() (bool, string) {
	st := e.Settings()
	if st.EgressNetworkMode == "off" {
		return false, "runtime.egress.network=off（已显式关闭网络强制重定向，仅 HTTP(S)_PROXY 注入）"
	}
	ok, detail, missing := sandbox.NetworkProbe(context.Background())
	if !ok {
		if len(missing) > 0 {
			return false, detail + "（缺少：" + strings.Join(missing, "、") + "）"
		}
		return false, detail
	}
	return true, detail
}

// EnsureRuntimeNetwork 实现 RuntimeNetwork：为会话分配/复用 NetPlan 与双端口监听。
//   - 同 runtime 同 taskLabel → 幂等复用；
//   - 同 runtime 不同 taskLabel → 保留 NetPlan/端口，停止旧监听并 flush 旧任务聚合后以新标签重启监听；
//   - 新 runtime → 分配 /30+端口对，以 IP_FREEBIND 绑定网关地址上的 ProxyPort（HTTP 代理）与 TransparentPort
//     （透明重定向代理），启动 ServeTask / ServeTaskTransparent（记录归属 taskLabel）；
//   - 失败：释放已分配规划/关闭监听并返回 unavailable（平台回退环回代理模式并告警，不阻断命令执行）。
func (e *SandboxEngine) EnsureRuntimeNetwork(ctx context.Context, runtimeID uuid.UUID, taskLabel string) (*RuntimeNetworkEndpoint, error) {
	if runtimeID == uuid.Nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "runtimeId 不能为空")
	}
	if ok, reason := e.NetworkAvailable(); !ok {
		return nil, runtimeNetworkUnavailable("强制出网网络接入不可用："+reason,
			"安装 iproute2（ip）与 nftables（nft）并为容器增加 NET_ADMIN（勿 --privileged），或设置 runtime.egress.network=off 显式使用环回代理模式")
	}
	if taskLabel == "" {
		taskLabel = runtimeID.String()
	}
	if e.proxy == nil {
		return nil, runtimeNetworkUnavailable("出网代理未初始化", "检查运行时引擎初始化")
	}
	e.netMu.Lock()
	defer e.netMu.Unlock()
	if e.closed {
		return nil, runtimeNetworkUnavailable("沙箱引擎已关闭", "重启服务后重试")
	}
	if e.networks == nil {
		e.networks = map[uuid.UUID]*runtimeNetwork{}
	}
	if e.netAlloc == nil {
		cfg, _ := e.settings.NetworkConfig()
		e.netAlloc = sandbox.NewNetworkAllocator(cfg.Options(""))
	}
	if n, ok := e.networks[runtimeID]; ok {
		if n.taskLabel == taskLabel && n.httpLn != nil && n.transLn != nil {
			return n.endpoint(), nil
		}
		// 任务切换/监听异常：保留规划与端口，停旧监听并 flush 旧任务聚合，再以新标签重启。
		plan := n.plan
		e.stopNetworkLocked(n)
		delete(e.networks, runtimeID)
		return e.startNetworkLocked(runtimeID, plan, taskLabel)
	}
	plan, err := e.netAlloc.Allocate(runtimeID.String())
	if err != nil {
		return nil, runtimeNetworkUnavailable("分配会话网络规划失败："+err.Error(),
			"等待其它会话结束/停止以释放 /30 地址与端口对，或降低并发会话数")
	}
	return e.startNetworkLocked(runtimeID, plan, taskLabel)
}

// startNetworkLocked 在持有 netMu 时启动会话双端口监听（freebind 绑定网关地址；veth 随 Exec 建立/销毁）。
// 失败时释放规划并关闭已开监听，返回 unavailable（调用方回退环回模式）。
func (e *SandboxEngine) startNetworkLocked(runtimeID uuid.UUID, plan *sandbox.NetPlan, taskLabel string) (*RuntimeNetworkEndpoint, error) {
	releasePlan := func() {
		if e.netAlloc != nil && plan != nil {
			e.netAlloc.Release(plan.RuntimeID)
		}
	}
	httpLn, err := sandbox.ListenFreebind(context.Background(), plan.ProxyListenAddr)
	if err != nil {
		releasePlan()
		return nil, runtimeNetworkUnavailable("监听会话显式出网代理（"+plan.ProxyListenAddr+"）失败："+err.Error(),
			"检查宿主端口占用/网络能力（CAP_NET_ADMIN 与 IP_FREEBIND）；或设置 runtime.egress.network=off")
	}
	transLn, err := sandbox.ListenFreebind(context.Background(), plan.TransparentListenAddr)
	if err != nil {
		_ = httpLn.Close()
		releasePlan()
		return nil, runtimeNetworkUnavailable("监听会话透明出网代理（"+plan.TransparentListenAddr+"）失败："+err.Error(),
			"检查宿主端口占用/网络能力（CAP_NET_ADMIN 与 IP_FREEBIND）；或设置 runtime.egress.network=off")
	}
	nctx, cancel := context.WithCancel(context.Background())
	n := &runtimeNetwork{plan: plan, taskLabel: taskLabel, cancel: cancel, httpLn: httpLn, transLn: transLn}
	e.networks[runtimeID] = n
	log := e.log
	rid := runtimeID.String()
	if log != nil {
		log.Info("会话网络接入已就绪（veth/nft 强制重定向）",
			"runtime_id", rid, "task_label", taskLabel, "gateway", plan.GatewayIP,
			"proxy_port", plan.ProxyPort, "transparent_port", plan.TransparentPort, "proxy_url", plan.ProxyURL,
			"host_veth", plan.HostVeth, "guest_veth", plan.GuestVeth, "nft_table", plan.NFTTable)
	}
	run.Go(nctx, "runtime-net-http-"+rid, func(ctx context.Context) error {
		return e.proxy.ServeTask(nctx, taskLabel, httpLn)
	}, func(name string, err error) {
		if err != nil && log != nil {
			log.Warn("会话显式出网代理监听退出", "runtime_id", rid, "task", taskLabel, "error", err)
		}
	})
	run.Go(nctx, "runtime-net-transparent-"+rid, func(ctx context.Context) error {
		return e.proxy.ServeTaskTransparent(nctx, taskLabel, transLn)
	}, func(name string, err error) {
		if err != nil && log != nil {
			log.Warn("会话透明出网代理监听退出", "runtime_id", rid, "task", taskLabel, "error", err)
		}
	})
	return n.endpoint(), nil
}

// teardownNetworkPlan 对已知会话规划 best-effort 清理宿主 veth/nft（忽略"已不存在"；其它错误记日志）。
// 正常 Agent 执行结束由 sandbox.Manager 的 execCleanup 清理；本函数覆盖 stop/reset/expire/task 切换/Close 等
// 引擎侧路径（以及崩溃后由 CleanupOrphanNetworks 兜底），避免残留 veth/nft 导致下个会话同 slot 冲突。
func (e *SandboxEngine) teardownNetworkPlan(plan *sandbox.NetPlan) {
	if plan == nil {
		return
	}
	tctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := sandbox.TeardownHostNetwork(tctx, &sandbox.ExecNetRunner{}, plan); err != nil && e.log != nil {
		e.log.Warn("清理会话网络宿主对象（veth/nft）失败（best-effort；孤儿清理/下轮 Reap 兜底）",
			"runtime_id", plan.RuntimeID, "host_veth", plan.HostVeth, "nft_table", plan.NFTTable, "error", err)
	}
}

// stopNetworkLocked 停止监听、按当前任务标签 flush 残留聚合、并 best-effort teardown 已知规划（不释放规划；
// 由调用方决定释放/重启；任务切换时新标签监听会复用同一规划/端口）。持有 netMu 时调用。
// 注意：这里只 FlushTask(n.taskLabel)，不全局 FlushNow——避免把其它任务/运行时的聚合记录一并 drain（跨任务语义回退）；
// 切换标签前旧标签的记录在此 flush，新标签记录独立；引擎 Close 才做全局 drain。
func (e *SandboxEngine) stopNetworkLocked(n *runtimeNetwork) {
	if n == nil {
		return
	}
	if n.cancel != nil {
		n.cancel()
	}
	if n.httpLn != nil {
		_ = n.httpLn.Close()
	}
	if n.transLn != nil {
		_ = n.transLn.Close()
	}
	if e.proxy != nil && n.taskLabel != "" {
		fctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := e.proxy.FlushTask(fctx, n.taskLabel); err != nil && e.log != nil {
			e.log.Warn("会话网络切换/停止时 flush 本运行时会话出网聚合失败（记录保留重试）", "task_label", n.taskLabel, "error", err)
		}
		cancel()
	}
	e.teardownNetworkPlan(n.plan)
}

// ReleaseRuntimeNetwork 实现 RuntimeNetwork：停止监听、flush 聚合、释放规划与端口（幂等）。
// 由 stop/reset/expire（stopRuntimeTaskResourcesTx）、GC 终态清理与 ReapRuntimeNetworks 调用。
func (e *SandboxEngine) ReleaseRuntimeNetwork(ctx context.Context, runtimeID uuid.UUID) error {
	if runtimeID == uuid.Nil {
		return nil
	}
	e.netMu.Lock()
	n := e.networks[runtimeID]
	if n != nil {
		delete(e.networks, runtimeID)
	}
	e.netMu.Unlock()
	if n == nil {
		if e.netAlloc != nil {
			e.netAlloc.Release(runtimeID.String())
		}
		return nil
	}
	if n.cancel != nil {
		n.cancel()
	}
	if n.httpLn != nil {
		_ = n.httpLn.Close()
	}
	if n.transLn != nil {
		_ = n.transLn.Close()
	}
	// 先 best-effort 清理已知规划的宿主 veth/nft（正常执行结束时已由 execCleanup 清理；此处覆盖 stop/reset/expire
	// 与执行异常路径；忽略"已不存在"，其它错误仅记日志，孤儿清理/Reap 兜底）。
	e.teardownNetworkPlan(n.plan)
	// 只 flush 该运行时当前任务标签的聚合记录（不全局 drain 其它任务；任务切换时旧标签已在 stopNetworkLocked flush）。
	var flushErr error
	if e.proxy != nil {
		fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		if n.taskLabel != "" {
			flushErr = e.proxy.FlushTask(fctx, n.taskLabel)
		}
		cancel()
	}
	if e.netAlloc != nil && n.plan != nil {
		e.netAlloc.Release(n.plan.RuntimeID)
	}
	if flushErr != nil {
		return fmt.Errorf("flush 会话网络出网聚合失败: %w", flushErr)
	}
	return nil
}

// ListRuntimeNetworkIDs 实现 RuntimeNetworkLister：列出当前持有网络监听的运行时（ReapRuntimeNetworks 使用）。
func (e *SandboxEngine) ListRuntimeNetworkIDs() []uuid.UUID {
	e.netMu.Lock()
	defer e.netMu.Unlock()
	out := make([]uuid.UUID, 0, len(e.networks))
	for id := range e.networks {
		out = append(out, id)
	}
	return out
}

// CleanupOrphanNetworks 实现 RuntimeNetworkOrphanCleaner：清理宿主上本实例命名空间（NameTag 锚定前缀）的孤儿
// 网络对象（崩溃残留的 zeokeel-hXXXX/zeokeel-gXXXX veth 与 inet zeokeel_XXXX nft 表）。
//   - 持有 netMu：扫描/删除期间阻塞新的 Ensure/Release（新会话不会在此窗口创建 veth/nft），并保证活动规划集合一致；
//   - keep：当前仍持有的全部分布的 HostVeth/GuestVeth/NFTTable（含其配对端）——不会误删正在执行/即将执行的网络；
//   - 无权限/缺 ip/nft 时返回错误（不 panic、不影响主流程；Reap/启动日志告警并下轮重试）。
func (e *SandboxEngine) CleanupOrphanNetworks(ctx context.Context) (sandbox.OrphanNetworks, error) {
	e.netMu.Lock()
	defer e.netMu.Unlock()
	var keep []string
	for _, n := range e.networks {
		if n == nil || n.plan == nil {
			continue
		}
		keep = append(keep, n.plan.HostVeth, n.plan.GuestVeth, n.plan.NFTTable)
	}
	tag := ""
	if e.netAlloc != nil {
		tag = e.netAlloc.NameTag()
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	return sandbox.CleanupOrphanNetworks(rctx, &sandbox.ExecNetRunner{}, tag, keep...)
}
