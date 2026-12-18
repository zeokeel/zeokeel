package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/spf13/cobra"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// 用户隔离运行时（沙箱）的 CLI 接线（第 20.2、15.2、15.3.3 节；ADR-148/149/151/152）。
//
// 本文件提供：
//   - runtimeSettingsFromConfig：config.Runtime → platform.RuntimeSettings（uid 区间/路径/egress/proxy_url/no_proxy/基础镜像自动发现）；
//   - (*wiring).setupRuntime：在 platform.New 之后构造 SandboxEngine、执行自检（不通过则显式自动禁用并记录原因）、
//     注入 platform.Service（SetRuntimeEngine）、启动后台出网 flush 与关闭清理；
//   - registerRuntime：向根命令注册 `zeokeel runtime doctor|gc`；
//   - runtimeDevMode：仅显式 ZEOKEEL_DEV=1 才允许 cgroup 限额降级（生产默认 strict；配置层无 DisableCgroup 用户项）。
//
// lead 接线（wire.go 的 registerInstance，在 w.platform 创建且 w.setupBrowser(env) 之后加一行）：
//
//	if err := w.setupRuntime(ctx, env); err != nil { return err }
//
// 不需要修改 platform.Deps / Service 结构体；不需要修改 authz.go（runtime.* 默认 RequirePlatformAdmin）。
// 另需 lead 在 specs.go 的 Specs() 加入 s.runtimeSpecs()，并在 contract seedExamples 末尾调用 e.seedRuntimeExamples(t)
// （测试用 fake 引擎在 newTestEnv 中注入：svc.SetRuntimeEngine(newRuntimeFakeEngine())——见 runtime_integration_test.go）。

// runtimeDevEnv 是显式开发降级开关：仅当 ZEOKEEL_DEV=1 时允许跳过 cgroup 限额（测试/无委派开发环境）。
const runtimeDevEnv = "ZEOKEEL_DEV"

// runtimeDevMode 判断是否显式启用开发降级（只在 ZEOKEEL_DEV=1 时；其它值/未设置均为 false）。
func runtimeDevMode(environ []string) bool {
	for _, kv := range environ {
		if k, v, ok := cutKV(kv); ok && k == runtimeDevEnv && v == "1" {
			return true
		}
	}
	return false
}

func cutKV(s string) (string, string, bool) {
	for i := 0; i < len(s); i++ {
		if s[i] == '=' {
			return s[:i], s[i+1:], true
		}
	}
	return "", "", false
}

// runtimeSettingsFromConfig 把 config.Runtime 映射为平台运行时设置；基础镜像未配置时在 rootfs_dir 下自动发现
// 唯一一个 64 位 sha256 目录（未找到/不唯一时留空，由 doctor 报告、serve 显式自动禁用）。
func runtimeSettingsFromConfig(cfg *config.Config, instanceID uuid.UUID) (platform.RuntimeSettings, error) {
	rc := cfg.Runtime
	bounds, err := sandbox.ParseUIDBounds(rc.UIDRange)
	if err != nil {
		return platform.RuntimeSettings{}, fmt.Errorf("runtime.uid_range 非法: %w", err)
	}
	baseImage := rc.BaseImage
	if baseImage == "" {
		baseImage = autoDetectRuntimeBaseImage(rc.RootfsDir)
	}
	st := platform.RuntimeSettings{
		Enabled:                rc.Enabled,
		UIDBounds:              bounds,
		RootfsDir:              rc.RootfsDir,
		UsersDir:               rc.UsersDir,
		CgroupRoot:             rc.CgroupRoot,
		BaseImage:              baseImage,
		EgressMode:             rc.Egress.Mode,
		EgressFlushInterval:    rc.Egress.FlushInterval,
		EgressRetentionDays:    rc.Egress.RetentionDays,
		EgressProxyURL:         rc.Egress.ProxyURL,
		EgressNoProxy:          rc.Egress.NoProxy,
		EgressNetworkMode:      rc.Egress.Network,
		EgressSubnet:           rc.Egress.Subnet,
		EgressPortRange:        rc.Egress.PortRange,
		WorkspaceRetentionDays: rc.WorkspaceRetentionDays,
		DiskMode:               rc.Disk.Mode,
		OwnerInstance:          instanceID,
		SessionTTL:             platform.RuntimeSessionTTL,
		IdleTimeout:            rc.IdleTimeout,
		ScratchRetention:       time.Duration(rc.Files.ScratchRetentionDays) * 24 * time.Hour,
		RunRetention:           time.Duration(rc.Files.RunRetentionDays) * 24 * time.Hour,
	}
	return st, nil
}

// autoDetectRuntimeBaseImage 在 rootfs_dir 下寻找唯一一个 64 位小写十六进制目录（base_image_sha256）。
func autoDetectRuntimeBaseImage(rootfsDir string) string {
	entries, err := os.ReadDir(rootfsDir)
	if err != nil {
		return ""
	}
	found := ""
	for _, e := range entries {
		if e.IsDir() && len(e.Name()) == 64 && isLowerHex(e.Name()) {
			if found != "" {
				return "" // 不唯一：需显式配置 runtime.base_image
			}
			found = e.Name()
		}
	}
	return found
}

func isLowerHex(s string) bool {
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// sandboxConfigFromSettings 把平台设置映射为 internal/sandbox 配置。disableCgroup 仅测试或 ZEOKEEL_DEV=1 时为 true。
func sandboxConfigFromSettings(st platform.RuntimeSettings, disableCgroup bool) sandbox.RuntimeConfig {
	return sandbox.RuntimeConfig{
		Enabled:       st.Enabled,
		RootfsDir:     st.RootfsDir,
		UsersDir:      st.UsersDir,
		UIDRange:      fmt.Sprintf("%d-%d", st.UIDBounds.Min, st.UIDBounds.Max),
		CgroupRoot:    st.CgroupRoot,
		StagingDir:    filepath.Join(st.UsersDir, ".staging"),
		DisableCgroup: disableCgroup,
		Egress: sandbox.EgressConfig{
			Mode: st.EgressMode, FlushInterval: st.EgressFlushInterval, RetentionDays: st.EgressRetentionDays,
		},
		Limits:   sandbox.DefaultLimits(),
		DiskMode: st.DiskMode,
	}
}

// setupRuntime 在 platform.New 之后接入用户隔离运行时（由 lead 在 wire.go 的 registerInstance 调用）。
//
// 行为（20.2.5：不满足前置时自动禁用并显式提示，不静默降级）：
//   - runtime.enabled=false：不注入引擎，runtime.* 返回 unavailable（提示未启用）；记录 info 日志；
//   - runtime.enabled=true：构造 SandboxEngine 并自检（userns/root/rootfs/users/staging/cgroup）；
//     任一必需项失败 → 记录 error 日志 + 引擎标记为禁用（DisabledReason 带入 unavailable 错误），serve 继续运行；
//   - 仅 ZEOKEEL_DEV=1 时允许 cgroup 降级（DisableCgroup=true），并记录 warn 日志（不得用于生产）；
//   - 自检通过：注入引擎、组装 zeokeel-call 桥适配器并注入、启动后台出网 flush/桥 Reaper/网络 Reaper；
//     记录网络接入状态（task-20：auto 可用则每会话 veth/nft 强制重定向 + HTTP_PROXY 指向网关；不可用/失败回退环回+告警；
//     仅当实际接入成功时才强制经代理，未验证不得声称强制出网）。
func (w *wiring) setupRuntime(ctx context.Context, env *serveEnv) error {
	if w.platform == nil || env == nil || env.cfg == nil {
		return nil
	}
	cfg := env.cfg
	log := w.log()
	settings, err := runtimeSettingsFromConfig(cfg, w.instanceID)
	if err != nil {
		return err
	}
	// B 项：代理地址 / NO_PROXY 环境变量覆盖（ZEOKEEL_RUNTIME_EGRESS_PROXY_URL 等；非法值启动即失败）。
	if err := applyRuntimeEnvOverrides(&settings, os.Environ()); err != nil {
		return err
	}
	if !settings.Enabled {
		log.Info("用户隔离运行时未启用（runtime.enabled=false）：沙箱不可用，助理退回「只对话 + 调能力」模式（第 20.2.5 节）")
		return nil
	}
	devMode := runtimeDevMode(os.Environ())
	if devMode {
		log.Warn("ZEOKEEL_DEV=1：允许 cgroup 限额降级（仅限开发/测试环境，不得用于生产）；doctor 将明确告警")
	}
	opts := platform.SandboxEngineOptions{DisableCgroup: devMode, Logger: log, EgressDeny: runtimeEgressDenyTargets(cfg)}
	eng, err := platform.NewSandboxEngine(settings, w.platform.EgressFlush, opts)
	if err != nil {
		// 配置/构造失败：自动禁用沙箱并显式记录（不阻断 serve；runtime.* 返回 unavailable）。
		log.Error("用户隔离运行时初始化失败，已自动禁用沙箱（runtime.enabled=true 但引擎构造失败）", "err", err)
		return nil
	}
	disable := func(reason string) error {
		eng.SetEnabled(false, reason)
		// 仍注册禁用引擎：runtime.* 返回 unavailable 且带具体原因（显式提示，不静默降级）。
		w.platform.SetRuntimeEngine(eng)
		log.Error("用户隔离运行时自检未通过，已自动禁用沙箱（第 20.2.5 节）", "reason", reason)
		return nil
	}
	if devMode {
		// 降级模式下的明确告警（cgroup 未强制；启动日志可追溯）。
		log.Warn("用户隔离运行时降级：cgroup 限额未强制（ZEOKEEL_DEV=1）；仅限开发/测试")
	}
	if settings.BaseImage == "" {
		return disable("未找到基础镜像：runtime.rootfs_dir 下需有且仅有一个 sha256 目录，或配置 runtime.base_image（使用官方容器镜像并检查 sandbox.img 挂载日志）")
	}
	rep := eng.Probe(ctx)
	if !rep.Supported {
		failed := rep.Failed()
		detail := "环境自检未通过"
		for _, c := range rep.Checks {
			if c.Required && !c.OK {
				detail += fmt.Sprintf("；%s: %s", c.Name, c.Detail)
			}
		}
		return disable(fmt.Sprintf("%s（失败项：%s；请运行 `zeokeel runtime doctor`）", detail, joinStrings(failed, "、")))
	}
	if err := eng.Start(ctx); err != nil {
		return disable(fmt.Sprintf("启动出网 flush 循环失败：%v", err))
	}
	w.platform.SetRuntimeEngine(eng)

	// 启动时清理宿主孤儿网络对象（崩溃残留 veth/nft；task-20 安全复核）：按本实例 NameTag 锚定前缀扫描
	// （默认 zeokeel-hXXXX/zeokeel-gXXXX/inet zeokeel_XXXX；测试隔离标签不会被默认清理误删），保留活动规划；
	// best-effort：无权限/缺 ip/nft 只告警不阻断启动，后台 Reaper 会周期重试。
	if orch, oerr := eng.CleanupOrphanNetworks(ctx); oerr != nil {
		if log != nil {
			log.Warn("启动时清理孤儿网络对象失败（不阻断启动；后台 Reaper 将重试）", "err", oerr)
		}
	} else if !orch.Empty() && log != nil {
		log.Info("启动时已清理孤儿网络对象（崩溃残留的宿主 veth/nft）", "veths", orch.Veths, "nftTables", orch.NFTTables)
	}

	// 运行时周期维护（ADR-189）：启动时先回收一次（崩溃遗留的过期运行时/执行目录/暂存挂载/空 cgroup），
	// 随后每 platform.RuntimeMaintenanceInterval 一轮：TTL 回收 + GC + 出网记录清理 + 遗留执行资源 + 磁盘用量刷新。
	runMaint := func(runCtx context.Context) {
		r := w.platform.RuntimeMaintenance(runCtx)
		if log == nil {
			return
		}
		for _, e := range r.Errors {
			log.Warn("运行时维护告警（下一轮重试）", "err", e)
		}
		if !r.Empty() {
			attrs := []any{"staleExecDirs", len(r.Stale.ExecDirs), "staleStaging", len(r.Stale.StagingDirs), "staleCgroups", len(r.Stale.Cgroups), "diskMeasured", r.DiskMeasure}
			if r.GC != nil {
				attrs = append(attrs, "gcDeleted", r.GC.Deleted, "gcFreedBytes", r.GC.FreedBytes, "egressDeleted", r.GC.EgressDeleted)
			}
			attrs = append(attrs, "scratchCleaned", r.Areas.Scratch, "runsCleaned", r.Areas.Runs, "workspacesTidied", r.Areas.Migrated)
			log.Info("运行时维护完成", attrs...)
		}
	}
	runMaint(ctx)
	env.spawn("runtime-maintenance", func(runCtx context.Context) error {
		ticker := time.NewTicker(platform.RuntimeMaintenanceInterval)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return nil
			case <-ticker.C:
				runMaint(runCtx)
			}
		}
	})

	// 沙箱空闲回收（ADR-316）：每分钟一轮，任务终态/对话删除时提前唤醒；没有任务在用且空闲超过
	// runtime.idle_timeout 的运行时、被同一员工更近使用的运行时取代的空闲运行时、所属对话已删除的运行时被停止。
	env.spawn("runtime-idle-reclaim", func(runCtx context.Context) error {
		return w.platform.RunRuntimeReclaimLoop(runCtx, platform.RuntimeReclaimInterval)
	})

	// zeokeel-call 桥（20.3.11）：sandbox.Bridge → platform.RuntimeBridge → ExecRuntime 注入；
	// 每次执行结束 ReleaseTask；终态/stop/reset/expire 与后台 Reaper 兜底清理；Handler 走 registry.Invoke。
	bridged := newRuntimeBridgeAdapter(runtimeBridgeSocketDir(os.Environ(), settings.UsersDir), w.platform, lateInvoker{w.registry})
	w.platform.SetRuntimeBridge(bridged)
	env.spawn("runtime-bridge-reaper", func(runCtx context.Context) error {
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return nil
			case <-ticker.C:
				if n, rerr := w.platform.ReapRuntimeBridges(runCtx); rerr != nil {
					if log != nil {
						log.Warn("回收遗留任务调用桥失败（下轮重试）", "reaped", n, "err", rerr)
					}
				} else if n > 0 && log != nil {
					log.Info("已回收终态/已删除任务的遗留调用桥", "count", n)
				}
			}
		}
	})
	// 会话网络接入兜底回收（task-20）：非 running 运行时遗留的双端口监听与 /30/端口规划（与桥 Reaper 并行；20s）。
	env.spawn("runtime-network-reaper", func(runCtx context.Context) error {
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return nil
			case <-ticker.C:
				if n, rerr := w.platform.ReapRuntimeNetworks(runCtx); rerr != nil {
					if log != nil {
						log.Warn("回收遗留会话网络接入失败（下轮重试）", "reaped", n, "err", rerr)
					}
				} else if n > 0 && log != nil {
					log.Info("已回收终态/已删除运行时的遗留会话网络接入", "count", n)
				}
			}
		}
	})
	env.spawn("runtime-bridge-close", func(runCtx context.Context) error {
		<-runCtx.Done()
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if cerr := bridged.Close(); cerr != nil && log != nil {
			log.Error("关闭任务调用桥失败", "err", cerr)
		}
		_ = cctx
		return nil
	})
	env.spawn("runtime-close", func(runCtx context.Context) error {
		<-runCtx.Done()
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if cerr := eng.Close(cctx); cerr != nil && log != nil {
			log.Error("关闭用户隔离运行时引擎失败（可能残留未落库出网记录）", "err", cerr)
		}
		return nil
	})
	netOK, netReason := eng.NetworkAvailable()
	diskMode, diskReason := eng.DiskMode() // ADR-269：启动时探测一次磁盘镜像可用性
	if diskMode == sandbox.DiskModeImage {
		log.Info("磁盘配额：" + diskReason)
	} else {
		log.Warn("磁盘配额：" + diskReason + "；运行 `zeokeel runtime doctor` 查看处置")
	}
	log.Info("用户隔离运行时已启用",
		"uidRange", fmt.Sprintf("%d-%d", settings.UIDBounds.Min, settings.UIDBounds.Max),
		"rootfsDir", settings.RootfsDir, "usersDir", settings.UsersDir, "cgroupRoot", settings.CgroupRoot,
		"baseImage", settings.BaseImage, "egressMode", settings.EgressMode,
		"egressNetwork", settings.EgressNetworkMode, "egressNetworkAvailable", netOK,
		"egressFlushInterval", settings.EgressFlushInterval, "egressRetentionDays", settings.EgressRetentionDays,
		"cgroupLimitEnforced", !devMode, "devMode", devMode,
		"egressProxyURL", settings.EgressProxyURL, "egressNoProxy", settings.EgressNoProxy,
		"bridgeSocketDir", runtimeBridgeSocketDir(os.Environ(), settings.UsersDir))
	log.Info("zeokeel-call 桥已启用：沙箱内 /run/zeokeel/<task_id>.sock + /run/zeokeel/token（0600）；" +
		"每次沙箱执行结束 RemoveTask；任务终态/stop/reset/expire 与后台 Reaper 兜底清理；Handler 以任务卡 ChannelAgent Principal 走 registry.Invoke")
	if netOK {
		log.Info("强制出网网络接入已启用（runtime.egress.network=" + settings.EgressNetworkMode + "）：每会话分配 /30 网关 + 双端口（ProxyPort 显式 HTTP 代理 / TransparentPort nft REDIRECT 透明代理），" +
			"父进程在放行 init 前建 veth/宿主侧/nft，init 用 netlink 配 guest 地址与默认路由；HTTP(S)_PROXY 指向 http://<网关>:<ProxyPort>；" +
			"运行期网络接线失败会自动回退环回代理模式并告警（写入执行结果/审计）；仅在网络接入实际成功时强制经代理，未验证时不得声称已强制出网")
	} else {
		log.Warn("强制出网网络接入不可用，已回退环回代理模式（未强制重定向）：" + netReason + "；HTTP(S)_PROXY 仅按配置注入，不能声称强制经代理；运行 `zeokeel runtime doctor` 检查")
	}
	if settings.EgressProxyURL != "" {
		log.Info("HTTP_PROXY/HTTPS_PROXY 全局注入地址已配置（地址=" + settings.EgressProxyURL + "；来源：runtime.egress.proxy_url 优先，" + runtimeEgressProxyURLEnv + " 兜底）；网络接入可用时每会话 HTTP_PROXY 指向网关:ProxyPort 优先，回退环回模式时使用该全局地址；仅注入不构成强制代理")
	}
	log.Info("出网代理已启动（每任务环回端口 + 按 host:port 聚合落库；网络接入可用时每会话另起网关双端口监听）")
	return nil
}

// runtimeEgressDenyTargets 返回沙箱出网必须拒绝的平台依赖地址（ADR-187）：平台数据库（运行时/迁移连接串的
// 每个 host:port，含多主机回退）与平台监听地址（显式 IP 时）。宿主环回、网卡地址、链路本地/元数据、沙箱网段
// 由 sandbox.DefaultEgressDenyPolicy 内置。连接串解析失败时忽略（数据库连接本身会报错）。
func runtimeEgressDenyTargets(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(t string) {
		if t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	for _, dsn := range []string{cfg.Database.URL, cfg.Database.MigratorURL} {
		if strings.TrimSpace(dsn) == "" {
			continue
		}
		pc, err := pgconn.ParseConfig(dsn)
		if err != nil {
			continue
		}
		hosts := []struct {
			h string
			p uint16
		}{{pc.Host, pc.Port}}
		for _, fb := range pc.Fallbacks {
			hosts = append(hosts, struct {
				h string
				p uint16
			}{fb.Host, fb.Port})
		}
		for _, h := range hosts {
			if h.h == "" || strings.HasPrefix(h.h, "/") || h.p == 0 { // unix socket 不经网络
				continue
			}
			add(net.JoinHostPort(h.h, strconv.Itoa(int(h.p))))
		}
	}
	if host, port, err := net.SplitHostPort(strings.TrimSpace(cfg.Server.Listen)); err == nil && host != "" && port != "" && port != "0" {
		add(net.JoinHostPort(host, port))
	}
	return out
}

func joinStrings(xs []string, sep string) string {
	out := ""
	for i, x := range xs {
		if i > 0 {
			out += sep
		}
		out += x
	}
	return out
}

// runtimeEgressProxyURLFromEnv 读取并校验 ZEOKEEL_RUNTIME_EGRESS_PROXY_URL（doctor 展示用；空表示未配置）。
func runtimeEgressProxyURLFromEnv(environ []string) (string, error) {
	for _, kv := range environ {
		if k, v, ok := cutKV(kv); ok && k == runtimeEgressProxyURLEnv {
			u := strings.TrimSpace(v)
			if u == "" {
				return "", nil
			}
			if err := platform.ValidateEgressProxyURL(u); err != nil {
				return "", fmt.Errorf("环境变量 %s 非法: %w", runtimeEgressProxyURLEnv, err)
			}
			return u, nil
		}
	}
	return "", nil
}

// registerRuntime 向根命令注册 `zeokeel runtime doctor|gc`（root.go 调用；与其它命令注册方式一致）。
func registerRuntime(root *cobra.Command, d *deps, g *globalFlags) {
	root.AddCommand(newRuntimeCmd(d, g))
}

// newRuntimeCmd 构建 runtime 父命令（doctor / gc）。
func newRuntimeCmd(d *deps, g *globalFlags) *cobra.Command {
	c := &cobra.Command{Use: "runtime", Short: "用户隔离运行时（沙箱）运维（第 15.2 节、ADR-148）", Args: noArgs}
	c.AddCommand(newRuntimeDoctorCmd(d, g), newRuntimeGCCmd(d, g),
		newRuntimeCgroupSetupCmd(), newRuntimeSandboxMountCmd(), newRuntimeSelftestCmd(d, g))
	return c
}
