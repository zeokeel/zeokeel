package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// `zeokeel runtime doctor`：用户隔离运行时的环境自检（第 15.2 节、15.3.3、16.7 节、ADR-148）。
//
// 检查项：
//   - sandbox.Probe：linux、root、userns、cgroup（未委派时失败；仅 ZEOKEEL_DEV=1 时降级为告警）、rootfs、users、staging-mounts；
//   - base-image：rootfs_dir 下基础镜像目录存在（或 runtime.base_image 可解析）；
//   - subuid：/etc/subuid 与 /etc/subgid 覆盖 runtime.uid_range（15.3.3；本实现用 root 直接写 uid_map，
//     不覆盖时只告警并给出说明，ADR-524）；
//   - capabilities：生效 capability 覆盖 20.2.3/15.3.3 所需集合（SYS_ADMIN 等）；
//   - egress：出网配置（mode=proxy）、回环代理监听、HTTP(S)_PROXY 注入地址（runtime.egress.proxy_url 优先；env 兜底）；
//     非法兜底环境变量单列 egress-proxy 错误；
//   - egress-network（实际校验）：runtime.egress.network=off → warn（仅 HTTP(S)_PROXY 注入，不声称强制）；
//     auto → 校验 root/CAP_NET_ADMIN/ip/nft（通过=ok：默认 Exec 接入 veth/nft+透明重定向；缺失=error：运行期回退
//     环回模式+告警，不能声称强制出网）；
//   - egress-subnet（ADR-249）：会话网段 runtime.egress.subnet 与本机网卡、端口池 runtime.egress.port_range 与本机监听端口
//     是否冲突（非本平台网卡占用网段 = error；同机另一实例/端口被占用 = warn），给出改哪个配置的处置；
//   - runtime / dev-mode（提示）：runtime.enabled 状态与 ZEOKEEL_DEV=1 降级告警；
//   - image / apparmor / users-traverse（ADR-189）：镜像形态（nonroot 默认镜像不能启用）、AppArmor 强制配置拦截挂载、
//     users_dir 各级父目录对沙箱 uid 可穿越。
//
// 只读性说明：复用 sandbox.Probe 会短暂创建/删除 users 目录（若不存在）、.staging 暂存挂载与 cgroup 探测目录（均清理），
// 不改持久配置；严格只读的 doctor 需要 sandbox 侧提供只读 probe（internal/sandbox 不在本轮写作用域，见报告）。
//
// 退出码：任一必需项失败（[ERROR]）时返回错误（CLI 非零退出）；[WARN]/[INFO] 不影响退出码。

// runtimeDoctorCheck 是自检的一行结果。State: ok | info | warn | error。
type runtimeDoctorCheck struct {
	Name   string
	State  string
	Detail string
}

// runtimeDoctorProbe 是自检探测函数（测试可注入 fake）。
type runtimeDoctorProbe func(ctx context.Context, cfg *config.Config) []runtimeDoctorCheck

func newRuntimeDoctorCmd(d *deps, g *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "用户隔离运行时环境自检（第 15.2 节、15.3.3 节）",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load(config.Options{File: g.configFile, DefaultPath: d.defaultConfigPath, Environ: d.env()})
			if err != nil {
				return err
			}
			return runRuntimeDoctor(cmd.Context(), d.stdout, cfg, probeRuntimeEnvironment)
		},
	}
}

// runRuntimeDoctor 执行自检、输出可读结果，并在存在必需项失败时返回错误（非零退出）。
func runRuntimeDoctor(ctx context.Context, out io.Writer, cfg *config.Config, probe runtimeDoctorProbe) error {
	checks := probe(ctx, cfg)
	devMode := runtimeDevMode(os.Environ())
	header := fmt.Sprintf("用户隔离运行时环境自检（runtime.enabled=%t", cfg.Runtime.Enabled)
	if devMode {
		header += "，ZEOKEEL_DEV=1 开发降级"
	}
	header += "）："
	fmt.Fprintln(out, header)
	errorsN, warnsN := 0, 0
	for _, c := range checks {
		label := "[OK]   "
		switch c.State {
		case "info":
			label = "[INFO] "
		case "warn":
			label = "[WARN] "
			warnsN++
		case "error":
			label = "[ERROR]"
			errorsN++
		}
		fmt.Fprintf(out, "  %s %-22s %s\n", label, c.Name, c.Detail)
	}
	if errorsN > 0 {
		fmt.Fprintf(out, "结论：%d 项必需检查失败，%d 项告警；runtime.enabled=true 时将自动禁用沙箱（第 20.2.5 节）。\n", errorsN, warnsN)
		return fmt.Errorf("runtime doctor 发现 %d 项必需检查失败", errorsN)
	}
	if warnsN > 0 {
		fmt.Fprintf(out, "结论：必需检查全部通过，%d 项告警（见上；告警不影响启动，但相关能力未闭环）。\n", warnsN)
		return nil
	}
	fmt.Fprintln(out, "结论：必需检查全部通过。")
	return nil
}

// probeRuntimeEnvironment 是生产自检实现：sandbox.Probe + 基础镜像/subuid/capabilities/egress 检查。
func probeRuntimeEnvironment(ctx context.Context, cfg *config.Config) []runtimeDoctorCheck {
	devMode := runtimeDevMode(os.Environ())
	var checks []runtimeDoctorCheck
	add := func(name, state, detail string) {
		checks = append(checks, runtimeDoctorCheck{Name: name, State: state, Detail: detail})
	}

	// 1) 运行时提示 / 开发模式告警
	if cfg.Runtime.Enabled {
		add("runtime", "info", "runtime.enabled=true：用户隔离运行时已配置启用")
	} else {
		add("runtime", "info", "runtime.enabled=false：沙箱未启用（以下为启用前置自检；未启用时 runtime.* 返回 unavailable）")
	}
	if devMode {
		add("dev-mode", "warn", "ZEOKEEL_DEV=1：允许 cgroup 限额降级（仅限开发/测试，不得用于生产）；生产请取消该环境变量以使 cgroup 强制生效")
	}

	// 2) sandbox.Probe：linux/root/userns/cgroup/rootfs/users/staging-mounts
	settings, serr := runtimeSettingsFromConfig(cfg, [16]byte{})
	if serr != nil {
		add("config", "error", serr.Error())
		return checks
	}
	mgr, err := sandbox.New(sandboxConfigFromSettings(settings, devMode))
	if err != nil {
		add("config", "error", fmt.Sprintf("运行时配置无效（sandbox.New）: %v", err))
		return checks
	}
	rep := mgr.Probe(ctx)
	for _, c := range rep.Checks {
		switch c.Name {
		case "cgroup":
			if devMode {
				// ZEOKEEL_DEV=1：cgroup 降级为告警（即便本机可委派也未强制）。
				add("cgroup", "warn", "ZEOKEEL_DEV=1 降级：cgroup 限额未强制（仅限开发/测试）；生产需可写 /sys/fs/cgroup 委派 cgroup v2 子树")
				continue
			}
			if c.OK {
				add("cgroup", "ok", c.Detail)
			} else {
				add("cgroup", "error", c.Detail+"；处置：容器需以 root 启动并委派 cgroup v2（可写 /sys/fs/cgroup 且父 cgroup 启用 cpu/memory/pids 控制器，15.3.3）")
			}
		case "staging-mounts":
			if c.OK {
				add(c.Name, "ok", c.Detail)
			} else {
				add(c.Name, "error", c.Detail+"；处置：容器需允许在父挂载命名空间挂载 proc/sysfs（/proc 含锁定子挂载时依赖该暂存挂载点）")
			}
		case "rootfs", "users":
			if c.OK {
				add(c.Name, "ok", c.Detail)
			} else {
				add(c.Name, "error", c.Detail)
			}
		default: // linux/root/userns
			if c.OK {
				add(c.Name, "ok", c.Detail)
			} else {
				add(c.Name, "error", c.Detail)
			}
		}
	}

	// 2.5) 交付形态（ADR-189）：镜像变体、AppArmor、用户目录可穿越——给出业务化处置而不是只报系统调用错误。
	st, detail := checkRuntimeImageVariant(os.Geteuid())
	add("image", st, detail)
	aa, _ := os.ReadFile("/proc/self/attr/current")
	st, detail = checkRuntimeAppArmor(string(aa))
	add("apparmor", st, detail)
	st, detail = checkRuntimeUsersTraversable(settings.UsersDir)
	add("users-traverse", st, detail)
	st, detail = checkRuntimeSandboxTraversable(settings.RootfsDir)
	add("sandbox-traverse", st, detail)
	// 磁盘配额方式（ADR-269/270）：auto 会探测一次（在 users_dir/.disks 建 8MB 试验镜像并挂载/卸载）。
	st, detail = checkRuntimeDisk(cfg.Runtime.Disk.Mode, mgr.DiskMode(), mgr.DiskModeReason())
	add("disk", st, detail)

	// 3) 基础镜像目录（单一容器镜像：sandbox.img 由启动代码只读 loop 挂载到 runtime.rootfs_dir/<sha>）
	if settings.BaseImage == "" {
		add("base-image", "error", fmt.Sprintf("未找到基础镜像：%q 下需有且仅有一个 64 位 sha256 目录，或配置 runtime.base_image；请检查容器启动日志中 sandbox.img 只读 loop 挂载是否成功（需要宿主 /dev/loop-control）", settings.RootfsDir))
	} else {
		baseDir := filepath.Join(settings.RootfsDir, settings.BaseImage)
		if fi, err := os.Stat(baseDir); err != nil || !fi.IsDir() {
			add("base-image", "error", fmt.Sprintf("基础镜像目录 %q 不存在或不是目录（检查 sandbox.img 挂载与 runtime.base_image）", baseDir))
		} else if img, err := sandbox.InspectRootfs(settings.RootfsDir, settings.BaseImage); err != nil {
			add("base-image", "error", fmt.Sprintf("基础镜像 %s 无法读取: %v", settings.BaseImage, err))
		} else {
			add("base-image", "ok", fmt.Sprintf("基础镜像 %s（rootfs/%s）· %s", settings.BaseImage, settings.BaseImage, rootfsSummary(img)))
			if len(img.Missing) > 0 {
				add("base-image-tools", "warn", rootfsMissingText(img.Missing)+"；处置：检查官方本体镜像完整性（sandbox.img 由 CMake sandbox-image 目标 / deploy/rootfs/build-rootfs.sh 构建并内置）")
			} else {
				add("base-image-tools", "ok", "包含 bash、python3、node、zeokeel-call、officecli、soffice、tesseract")
			}
		}
	}

	// 4) /etc/subuid 与 /etc/subgid 覆盖 uid 区间（15.3.3）
	if detail, ok := checkSubIDCoverage(settings.UIDBounds.Min, settings.UIDBounds.Max); ok {
		add("subuid", "ok", detail)
	} else {
		// 平台以 root 直接写 uid_map，不经 newuidmap，因此不覆盖时沙箱仍可用；只作提醒（ADR-524）
		add("subuid", "warn", detail+"；平台直接写 uid_map，不影响沙箱运行。如需与宿主其他程序的 uid 分配保持一致，在 /etc/subuid 与 /etc/subgid 中加入覆盖区间（如 root:100000:2147383648），或调整 runtime.uid_range")
	}

	// 5) 容器 capability 集合（15.3.3/20.2.3）
	if missing, detail := checkRuntimeCapabilities(); len(missing) > 0 {
		add("capabilities", "error", detail+"；处置：compose 增加 cap_add: [SYS_ADMIN, MKNOD, SETUID, SETGID, CHOWN, DAC_OVERRIDE, FOWNER, FSETID, KILL]（禁止 --privileged，15.3.3）")
	} else {
		add("capabilities", "ok", detail)
	}

	// 6) 出网配置与回环代理监听（配置已在 Load 校验；这里验证代理所需环回监听可用）
	// B 项代理地址：runtime.egress.proxy_url 优先；为空时回退环境变量 ZEOKEEL_RUNTIME_EGRESS_PROXY_URL（dev/测试覆盖）。
	proxyURL, proxySource := strings.TrimSpace(cfg.Runtime.Egress.ProxyURL), "runtime.egress.proxy_url"
	var proxyErr error
	if proxyURL == "" {
		proxyURL, proxyErr = runtimeEgressProxyURLFromEnv(os.Environ())
		proxySource = "环境变量 " + runtimeEgressProxyURLEnv
	}
	if ln, err := net.Listen("tcp", "127.0.0.1:0"); err != nil {
		add("egress", "error", fmt.Sprintf("出网代理无法监听环回端口: %v", err))
	} else {
		_ = ln.Close()
		detail := fmt.Sprintf("egress.mode=%s，flush_interval=%s，retention_days=%d；环回代理端口可用（每任务动态分配）",
			cfg.Runtime.Egress.Mode, cfg.Runtime.Egress.FlushInterval, cfg.Runtime.Egress.RetentionDays)
		if proxyErr != nil {
			add("egress-proxy", "error", proxyErr.Error())
		} else if proxyURL != "" {
			detail += "；HTTP(S)_PROXY 全局注入地址=" + proxyURL + "（来源 " + proxySource + "；网络接入可用时每会话改指向 http://<网关>:<ProxyPort>，回退环回模式时使用该地址；仅注入不构成强制代理）"
		} else {
			detail += "；未配置 runtime.egress.proxy_url（也不存在 " + runtimeEgressProxyURLEnv + "），回退环回模式下不注入 HTTP(S)_PROXY"
		}
		netMode := cfg.Runtime.Egress.Network
		if netMode == "" {
			netMode = "auto"
		}
		// 展示网络接入的实际规划取值（默认分配器首个会话示例；运行时按会话序号分配 10.200.a.b+1 与 20000+2*i/20001+2*i）。
		netCfg, _ := sandbox.ParseNetworkConfig(cfg.Runtime.Egress.Subnet, cfg.Runtime.Egress.PortRange) // 配置已在 Load 校验
		if netMode == "auto" {
			alloc := sandbox.NewNetworkAllocator(netCfg.Options(""))
			if p, perr := alloc.Allocate("doctor-probe"); perr == nil {
				detail += "；network=auto（每会话 /30 网关，首会话示例：网关 " + p.GatewayIP + "，ProxyPort " + fmt.Sprint(p.ProxyPort) +
					"，TransparentPort " + fmt.Sprint(p.TransparentPort) + "，veth " + p.HostVeth + "/" + p.GuestVeth +
					"，nft 表 inet " + p.NFTTable + "；会话网段 " + netCfg.Subnet.String() + "，端口池 " + fmt.Sprintf("%d-%d", netCfg.PortMin, netCfg.PortMax) +
					"、容量 " + fmt.Sprint(alloc.Capacity()) + "；HTTP(S)_PROXY 指向 http://<网关>:<ProxyPort>）"
				alloc.Release("doctor-probe")
			} else {
				detail += "；network=auto（网络规划分配失败：" + perr.Error() + "）"
			}
		} else {
			detail += "；network=" + netMode + "（off：仅环回代理，不接 veth/nft）"
		}
		add("egress", "ok", detail)
	}

	// 7) 强制出网网络接入（task-20 C 项）：从"未接线告警"升级为实际校验工具/权限。
	//    - runtime.egress.network=off：显式关闭 → warn（仅 HTTP(S)_PROXY 注入，不声称强制出网）；
	//    - auto（默认）：校验 root、CAP_NET_ADMIN、ip、nft（缺失 → error，运行期会回退环回模式+告警，不能声称强制）；
	//      通过 → ok（默认 Exec 接入 veth/nft，HTTP_PROXY 指向网关；运行期接线失败仍自动回退并告警，仅在接入成功时强制）。
	netMode := cfg.Runtime.Egress.Network
	if netMode == "" {
		netMode = "auto"
	}
	switch netMode {
	case "off":
		add("egress-network", "warn", "已显式关闭强制出网网络重定向（runtime.egress.network=off）：仅 HTTP(S)_PROXY 注入，不能声称强制经代理；如需强制重定向改为 auto 并确保容器具备 CAP_NET_ADMIN 与 iproute2/nftables")
	default:
		if ok, netDetail, missing := sandbox.NetworkProbe(ctx); ok {
			add("egress-network", "ok", "强制出网网络接入可用："+netDetail+"；默认 Exec 会为每会话分配 /30 网关 + 双端口并安装 nft REDIRECT（veth 随执行建立、结束清理），HTTP(S)_PROXY 指向 http://<网关>:<ProxyPort>；运行期接线失败自动回退环回模式并告警（执行结果/审计）；仅当配置与实际接入均成功时强制经代理")
		} else {
			add("egress-network", "error", "强制出网网络接入不可用（缺少："+strings.Join(missing, "、")+"）："+netDetail+"；运行期将回退环回代理模式（不能声称强制经代理）；处置：容器 cap_add: [NET_ADMIN]（勿 --privileged）+ 镜像提供 iproute2（ip）与 nftables（nft），或设置 runtime.egress.network=off 显式使用环回模式")
		}
	}

	// 8) 会话网段与端口池占用（ADR-249）：网段与本机网卡重叠、端口池被占用会让会话启动失败或串线。
	if netMode != "off" {
		netCfg, _ := sandbox.ParseNetworkConfig(cfg.Runtime.Egress.Subnet, cfg.Runtime.Egress.PortRange)
		ifaces, _ := sandbox.HostIfaceAddrs()
		var listens []netip.AddrPort
		if b, err := os.ReadFile("/proc/net/tcp"); err == nil {
			listens = sandbox.ParseProcNetTCPListen(string(b))
		}
		state, detail := checkRuntimeNetConflicts(netCfg, ifaces, listens)
		add("egress-subnet", state, detail)
	}
	// 连接器（ADR-382）：只读检查 connectors.dir 中每个连接器的当前版本。
	checks = append(checks, checkConnectors(cfg.Connectors.Dir)...)

	return checks
}

// checkRuntimeNetConflicts 把网段 / 端口冲突转为 doctor 结果（业务化处置，ADR-249）：
//   - 非本平台网卡占用网段 → error（会话网络会与公司内网或 docker 网桥串线），处置：改 runtime.egress.subnet；
//   - zeokeel 会话网卡或会话代理端口在用 → warn（本实例运行中属正常；若是同机另一个实例，则两边必须改成互不重叠的网段与端口池）；
//   - 端口池中有端口被其它程序监听 → warn（分到该端口的会话会启动失败），处置：改 runtime.egress.port_range。
func checkRuntimeNetConflicts(c sandbox.NetworkConfig, ifaces []sandbox.IfaceAddr, listens []netip.AddrPort) (string, string) {
	pool := fmt.Sprintf("%d-%d", c.PortMin, c.PortMax)
	capacity := sandbox.NewNetworkAllocator(c.Options("")).Capacity()
	head := fmt.Sprintf("会话网段 %s，端口池 %s（最多同时 %d 个会话）", c.Subnet, pool, capacity)
	var foreign, sandboxIfs, ports, sandboxPorts []string
	for _, x := range sandbox.CheckNetworkConflicts(c.Subnet, c.PortMin, c.PortMax, ifaces, listens) {
		switch x.Kind {
		case "subnet-foreign":
			foreign = append(foreign, x.What)
		case "subnet-sandbox":
			sandboxIfs = append(sandboxIfs, x.What)
		case "port":
			ports = append(ports, x.What)
		default:
			sandboxPorts = append(sandboxPorts, x.What)
		}
	}
	limit := func(list []string) string {
		if len(list) > 5 {
			return strings.Join(list[:5], "、") + fmt.Sprintf(" 等 %d 个", len(list))
		}
		return strings.Join(list, "、")
	}
	if len(foreign) > 0 {
		return "error", head + "：本机网卡 " + limit(foreign) + " 已在使用这个网段（公司内网、docker 网桥或其它服务），助理电脑的网络会与它们串线；" +
			"处置：在配置中把 runtime.egress.subnet 改为本机和公司内网都没有使用的网段（例如 10.201.0.0/16 或 172.30.0.0/16），重启后生效"
	}
	var notes []string
	if len(sandboxIfs) > 0 || len(sandboxPorts) > 0 {
		what := limit(append(sandboxIfs, sandboxPorts...))
		notes = append(notes, "已有助理电脑的会话网络在使用这个网段（"+what+"）：如果就是本实例在运行，可以忽略；"+
			"如果同一台机器上还运行着另一个平台实例（例如试用环境与正式环境），两个实例必须配置互不重叠的 runtime.egress.subnet 与 runtime.egress.port_range，否则会出现“地址已被占用”、会话启动失败")
	}
	if len(ports) > 0 {
		notes = append(notes, "端口池中的 "+limit(ports)+" 已被其它程序占用，分到这些端口的会话会启动失败；处置：把 runtime.egress.port_range 改为没有程序使用的一段端口（例如 31000-31999），或停掉占用端口的程序")
	}
	if len(notes) > 0 {
		return "warn", head + "：" + strings.Join(notes, "；")
	}
	return "ok", head + "：本机没有网卡或程序占用"
}

// checkSubIDCoverage 检查 /etc/subuid 与 /etc/subgid 是否存在覆盖 [min,max] 的条目（格式 name:start:count）。
// checkRuntimeDisk 把磁盘配额方式转为 doctor 结果（ADR-269/270）：硬限制 ok；auto 退回软限制 warn；
// 显式 image 但不可用 error；显式 measure info。
func checkRuntimeDisk(requested, mode, reason string) (string, string) {
	const fix = "；处置：宿主安装 e2fsprogs（mkfs.ext4、resize2fs、e2fsck），容器部署放行 loop 设备（device_cgroup_rules: ['b 7:* rmw', 'c 10:237 rmw'] 并挂入 /dev/loop-control），users_dir 不得跨宿主共享"
	switch {
	case mode == sandbox.DiskModeImage:
		return "ok", reason + "；镜像位于 runtime.users_dir/.disks/（稀疏文件，按用户数 × 磁盘上限规划数据盘，随 users_dir 备份）"
	case requested == sandbox.DiskModeImage:
		return "error", reason + fix
	case requested == sandbox.DiskModeMeasure:
		return "info", reason + "（员工可能在命令执行期间短暂超出上限，沙箱内 df 显示的是数据盘大小；改为 auto 或 image 可启用硬限制）"
	default:
		return "warn", reason + "：员工可能在命令执行期间短暂超出上限，沙箱内 df 显示的是数据盘大小" + fix
	}
}

// checkRuntimeImageVariant 检查镜像形态：单一容器镜像以 root 启动（compose user: "0:0"），沙箱在本体容器内执行。
func checkRuntimeImageVariant(euid int) (string, string) {
	if euid == 0 {
		return "ok", "以 root 启动（单一容器镜像形态）"
	}
	return "error", fmt.Sprintf("当前进程以 uid %d 运行，不能启用助理运行环境；"+
		"处置：使用发布 docker-compose.yaml 中的 zeokeel 服务部署（user: \"0:0\"、最小 capability、cgroup: private）", euid)
}

// checkRuntimeAppArmor 根据 /proc/self/attr/current 判断是否被 AppArmor 强制配置拦截 mount（Docker 默认 docker-default 配置
// 拒绝 mount，即使有 CAP_SYS_ADMIN 也无法挂 overlay/proc）。
func checkRuntimeAppArmor(current string) (string, string) {
	c := strings.TrimSpace(current)
	if c == "" || strings.HasPrefix(c, "unconfined") {
		return "ok", "未受 AppArmor 强制配置限制"
	}
	if strings.Contains(c, "(enforce)") {
		return "error", "容器受 AppArmor 配置 " + c + " 约束，挂载会被拒绝；处置：使用发布 docker-compose.yaml（已设置 security_opt: [apparmor=unconfined]）"
	}
	return "ok", "AppArmor 配置 " + c + "（非强制模式）"
}

// checkRuntimeUsersTraversable 检查 runtime.users_dir（不存在时取最近的已存在祖先）的每一级祖先目录对 others 可执行：
// 沙箱 init 以宿主非特权 uid 运行，必须能穿越到 users/.init 与 workspace，否则每次执行都失败（permission denied）。
// checkRuntimeSandboxTraversable（ADR-461）：基础镜像挂载目录不可穿越时 overlay 挂载 lowerdir 返回 EACCES。
func checkRuntimeSandboxTraversable(dir string) (string, string) {
	if p, ok := firstUntraversableDir(dir); !ok {
		return "error", fmt.Sprintf("目录 %s 权限为 %o，沙箱用户无法穿越到基础镜像目录 %s（overlay 挂载会报 permission denied）；处置：使用官方镜像入口（sandbox-mount 会把挂载目录设为 0755），或执行 chmod o+x %s", p.path, p.perm, dir, p.path)
	}
	return "ok", fmt.Sprintf("%s 的各级父目录允许沙箱用户穿越", dir)
}

type dirPerm struct {
	path string
	perm os.FileMode
}

// firstUntraversableDir 从 dir 向上找第一个其他用户不可进入（缺 o+x）的已存在目录。
func firstUntraversableDir(dir string) (dirPerm, bool) {
	p, err := filepath.Abs(dir)
	if err != nil {
		return dirPerm{path: dir}, false
	}
	for {
		if fi, err := os.Stat(p); err == nil && fi.IsDir() && fi.Mode().Perm()&0o001 == 0 {
			return dirPerm{path: p, perm: fi.Mode().Perm()}, false
		}
		parent := filepath.Dir(p)
		if parent == p {
			return dirPerm{}, true
		}
		p = parent
	}
}

func checkRuntimeUsersTraversable(usersDir string) (string, string) {
	p, err := filepath.Abs(usersDir)
	if err != nil {
		return "error", fmt.Sprintf("runtime.users_dir %q 非法: %v", usersDir, err)
	}
	for {
		fi, err := os.Stat(p)
		if err == nil {
			if fi.IsDir() && fi.Mode().Perm()&0o001 == 0 {
				return "error", fmt.Sprintf("目录 %s 权限为 %o，沙箱用户无法穿越到 %s；处置：把 runtime.users_dir 放到每级父目录都允许其他用户进入（o+x）的位置，如默认 /var/lib/zeokeel/users", p, fi.Mode().Perm(), usersDir)
			}
		}
		parent := filepath.Dir(p)
		if parent == p {
			return "ok", fmt.Sprintf("%s 的各级父目录允许沙箱用户穿越", usersDir)
		}
		p = parent
	}
}

func checkSubIDCoverage(minUID, maxUID uint32) (string, bool) {
	var missing []string
	for _, f := range []string{"/etc/subuid", "/etc/subgid"} {
		ok, err := fileCoversRange(f, minUID, maxUID)
		if err != nil {
			missing = append(missing, fmt.Sprintf("%s 不可读（%v）", f, err))
			continue
		}
		if !ok {
			missing = append(missing, fmt.Sprintf("%s 未覆盖区间 %d-%d", f, minUID, maxUID))
		}
	}
	if len(missing) > 0 {
		return "subuid 前置不满足：" + strings.Join(missing, "；"), false
	}
	return fmt.Sprintf("/etc/subuid 与 /etc/subgid 覆盖 uid 区间 %d-%d", minUID, maxUID), true
}

func fileCoversRange(path string, minUID, maxUID uint32) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, ":")
		if len(parts) < 3 {
			continue
		}
		start, e1 := strconv.ParseUint(strings.TrimSpace(parts[1]), 10, 64)
		count, e2 := strconv.ParseUint(strings.TrimSpace(parts[2]), 10, 64)
		if e1 != nil || e2 != nil || count == 0 {
			continue
		}
		end := start + count - 1
		if start <= uint64(minUID) && end >= uint64(maxUID) {
			return true, nil
		}
	}
	return false, sc.Err()
}

// runtimeRequiredCaps 是 15.3.3/20.2.3 要求容器具备的 capability（名字与 Linux capability 编号）。
var runtimeRequiredCaps = []struct {
	name string
	bit  uint
}{
	{"CAP_CHOWN", 0}, {"CAP_DAC_OVERRIDE", 1}, {"CAP_FOWNER", 3}, {"CAP_FSETID", 4}, {"CAP_KILL", 5},
	{"CAP_SETGID", 6}, {"CAP_SETUID", 7}, {"CAP_SYS_ADMIN", 21}, {"CAP_MKNOD", 27},
}

// checkRuntimeCapabilities 解析 /proc/self/status 的 CapEff，检查必需 capability 是否全部生效。
// 说明：实现依赖 CAP_SYS_ADMIN/SETUID/SETGID/CHOWN/DAC_OVERRIDE/FOWNER/KILL 等；MKNOD 按 15.3.3 清单要求但本批未使用
// （/dev 设备经 bind 挂载而非 mknod）；FSETID 与 MKNOD 缺失时给出明确缺项。
func checkRuntimeCapabilities() (missing []string, detail string) {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return []string{"CapEff 不可读"}, fmt.Sprintf("读取 /proc/self/status 失败: %v", err)
	}
	var eff uint64
	found := false
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "CapEff:") {
			hexStr := strings.TrimSpace(strings.TrimPrefix(line, "CapEff:"))
			v, perr := strconv.ParseUint(hexStr, 16, 64)
			if perr != nil {
				return []string{"CapEff 解析失败"}, fmt.Sprintf("CapEff=%q 解析失败: %v", hexStr, perr)
			}
			eff = v
			found = true
		}
	}
	if !found {
		return []string{"CapEff 缺失"}, "/proc/self/status 中未找到 CapEff"
	}
	for _, c := range runtimeRequiredCaps {
		if eff&(uint64(1)<<c.bit) == 0 {
			missing = append(missing, c.name)
		}
	}
	if len(missing) > 0 {
		return missing, "容器缺少必需 capability：" + strings.Join(missing, "、")
	}
	return nil, "CapEff 覆盖 20.2.3/15.3.3 所需 capability 集合"
}
