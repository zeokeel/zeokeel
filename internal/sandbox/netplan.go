package sandbox

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// 沙箱网络接入规划与可测组件（20.2.6 拓扑；task-19 C 项）。
//
// 目标拓扑（每个会话级运行时一个 /30 子网）：
//
//	沙箱 netns                                宿主 netns
//	┌──────────────────────────┐             ┌─────────────────────────────────────────────┐
//	│ zeokeel-gXXXX 10.200.a.b+2/30 ── veth ── │ zeokeel-hXXXX 10.200.a.b+1/30（网关）        │
//	│ default via 10.200.a.b+1 │             │ nft inet zeokeel_XXXX：                      │
//	└──────────────────────────┘             │   prerouting: iifname h, daddr != gw, tcp   │
//	                                         │     → redirect to :TransparentPort          │
//	                                         │   input: 仅允许 dport ∈ {TransparentPort,   │
//	                                         │     ProxyPort}，其余 drop                   │
//	                                         │   forward: drop（禁止绕过代理转发）          │
//	                                         │ 透明代理（TransparentPort）：SO_ORIGINAL_DST │
//	                                         │   恢复原始目标 → 隧道 + 聚合                  │
//	                                         │ 显式 HTTP 代理（ProxyPort）：ServeTask        │
//	                                         └─────────────────────────────────────────────┘
//
// 职责边界（task-20 起已接入默认 Exec）：
//   - 本文件提供可单测的规划/分配器/命令生成/nft 规则/`NetworkProbe`/`ListenFreebind`/`SO_ORIGINAL_DST` 解析；
//     `SetupHostNetwork`/`TeardownHostNetwork` 通过 NetRunner 执行（生产用 ExecNetRunner 调 ip/nft；测试用 fake 或真实集成测试）；
//   - 默认 `Manager.Exec`（runtime.go）：父进程在放行 init 前 `SetupHostNetwork`（veth/宿主侧/移 guest 对端入 netns/nft）并写
//     同步字节 `N`；失败/无权限写 `F` 回退环回模式+告警；init 收到 `N` 后用纯 Go netlink 配 guest 地址/默认路由
//     （`configureGuestNetwork`，netlink_linux.go）；执行结束 `TeardownHostNetwork` 幂等清理；
//   - 平台 `SandboxEngine` 每会话（user_runtime）分配 NetPlan 与双端口监听（`IP_FREEBIND` 绑定网关地址），
//     `ServeTask`（显式 HTTP 代理，HTTP_PROXY 指向网关:ProxyPort）+ `EgressProxy.ServeTaskTransparent`（透明重定向，
//     SO_ORIGINAL_DST 恢复目标并聚合）；`ExecRuntime` 注入网关 HTTP_PROXY 并在不可用时回退环回+告警（见 platform/runtime_network.go）；
//   - `NetworkProbe` 检查 root/CAP_NET_ADMIN/ip/nft（默认 Exec 前置；nsenter/unshare 仅测试/诊断）；doctor `egress-network` 使用它。
//
// 真实集成验证（本机具备 CAP_NET_ADMIN 时）：
//   - `TestIntegrationNetVethNftRedirect`：`unshare -n` 独立 guest netns + 容器 netns 内唯一命名 veth/nft 表，验证
//     REDIRECT + SO_ORIGINAL_DST + 透明隧道 + 聚合 + input drop + 清理；`TestIntegrationNetworkExecFallback`：缺 ip/nft 回退；
//   - 平台 `TestRuntimeRealSandboxNetworkRedirect`：真实 ExecRuntime 默认接入（透明 TCP/显式 HTTP 代理/网关 HTTP_PROXY/释放 flush）；
//   - 无 CAP_NET_ADMIN/ip/nft 时真实用例 Skip（逐条说明），仅保留规划/命令/解析/透明代理/首包/回退单测。

const (
	// defaultNetBase0/1 是沙箱网段前两字节：10.200.0.0/16（每 /30 一块，最多 16384 块）。
	defaultNetBase0 = 10
	defaultNetBase1 = 200
	// defaultNetMaxBlocks 是 /30 块上限（10.200.0.0–10.200.255.252）。
	defaultNetMaxBlocks = 16384
	// defaultNetPortMin/Max 是每沙箱宿主代理端口池（每沙箱占 2 个：显式 HTTP 代理 + 透明重定向代理）。
	defaultNetPortMin = 20000
	defaultNetPortMax = 29999
	// netVethNameMax 是 Linux interface 名上限（IFNAMSIZ-1 = 15）。
	netVethNameMax = 15
	// soOriginalDst 是 Linux SO_ORIGINAL_DST（IPv4 与 IP6T_SO_ORIGINAL_DST 数值同为 80）。
	soOriginalDst = 80
)

var (
	// ErrNetExhausted 表示 /30 子网/代理端口池已耗尽。
	ErrNetExhausted = errors.New("沙箱网络地址/端口池已耗尽")
	// ErrOriginalDstUnavailable 表示连接不是经透明重定向（或目标族不受支持），无法恢复原始目标。
	ErrOriginalDstUnavailable = errors.New("SO_ORIGINAL_DST 不可用")
)

// PortAllocator 是通用宿主端口分配器（按 key 幂等分配/释放；线程安全）。供每沙箱代理端口分配与测试使用。
type PortAllocator struct {
	mu    sync.Mutex
	min   int
	max   int
	byKey map[string]int
	used  map[int]string
}

// NewPortAllocator 创建 [min,max] 闭区间端口分配器。
func NewPortAllocator(min, max int) (*PortAllocator, error) {
	if min < 1 || max > 65535 || min > max {
		return nil, fmt.Errorf("端口区间非法: %d-%d", min, max)
	}
	return &PortAllocator{min: min, max: max, byKey: map[string]int{}, used: map[int]string{}}, nil
}

// Allocate 为 key 分配端口；同一 key 已分配时返回同一端口（幂等）；池满返回 ErrNetExhausted。
func (a *PortAllocator) Allocate(key string) (int, error) {
	if key == "" {
		return 0, fmt.Errorf("端口分配 key 不能为空")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if p, ok := a.byKey[key]; ok {
		return p, nil
	}
	for p := a.min; p <= a.max; p++ {
		if _, used := a.used[p]; used {
			continue
		}
		a.byKey[key] = p
		a.used[p] = key
		return p, nil
	}
	return 0, fmt.Errorf("%w：端口区间 %d-%d 已用尽", ErrNetExhausted, a.min, a.max)
}

// Release 释放 key 的端口（幂等；未知 key 忽略）。
func (a *PortAllocator) Release(key string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if p, ok := a.byKey[key]; ok {
		delete(a.byKey, key)
		delete(a.used, p)
	}
}

// Lookup 返回 key 当前端口（不存在则 false）。
func (a *PortAllocator) Lookup(key string) (int, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, ok := a.byKey[key]
	return p, ok
}

// InUse 返回当前已分配端口数。
func (a *PortAllocator) InUse() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.byKey)
}

// NetworkOptions 是 NetworkAllocator 的可选配置（零值字段用默认值；测试可缩小范围验证耗尽）。
type NetworkOptions struct {
	// Subnet 是会话网段（runtime.egress.subnet，ADR-249）：IPv4，前缀长度 16–24；有效时优先于 Base，
	// 块数上限取网段可容纳的 /30 块数与 MaxBlocks 的较小者。
	Subnet    netip.Prefix
	Base      [2]byte // 网段前两字节（默认 {10,200}；Subnet 无效时使用，等价 Base.0.0/16）
	MaxBlocks int     // /30 块上限（默认 16384）
	PortMin   int     // 端口池起点（默认 20000）
	PortMax   int     // 端口池终点（默认 29999）
	// NameTag 可选：1-2 位小写字母/数字，附加到 veth/nft 表名以隔离并发测试或多实例命名空间
	// （如 "nt" → zeokeel-hnt0000 / zeokeel_nt_0000）；默认空 = zeokeel-h0000 / zeokeel_0000。
	// 生产默认空；仅用于测试并行/特殊隔离，不影响 /30 地址与端口分配。
	NameTag string
}

// NetPlan 是一个沙箱的网络接入规划（纯值；由 NetworkAllocator 分配，方法均不修改接收者）。
type NetPlan struct {
	RuntimeID             string
	BlockIndex            int    // /30 块序号（0..capacity-1）
	HostVeth              string // 宿主侧 veth 名（≤15 字符，如 zeokeel-h0001）
	GuestVeth             string // 沙箱侧 veth 名（≤15 字符，如 zeokeel-g0001）
	HostIP                string // 宿主侧/网关地址（/30 的第一个可用地址）
	GuestIP               string // 沙箱侧地址（/30 的第二个可用地址）
	GatewayIP             string // 沙箱默认路由网关（== HostIP）
	PrefixLen             int    // 30
	ProxyPort             int    // 显式 HTTP 代理端口（HTTP_PROXY 指向 http://GatewayIP:ProxyPort；ServeTask）
	TransparentPort       int    // 透明重定向代理端口（nft redirect 目标；ServeTaskTransparent）
	ProxyListenAddr       string // GatewayIP:ProxyPort（ServeTask 监听）
	TransparentListenAddr string // GatewayIP:TransparentPort（ServeTaskTransparent 监听）
	ProxyURL              string // http://GatewayIP:ProxyPort（沙箱 HTTP_PROXY/HTTPS_PROXY 注入值）
	NFTTable              string // 宿主 nft 表名（inet zeokeel_XXXX）
}

// NetworkAllocator 为会话级运行时分配 /30 子网、veth 名与一对宿主代理端口（幂等/可释放/线程安全）。
type NetworkAllocator struct {
	mu        sync.Mutex
	subnet    netip.Prefix
	maxBlocks int
	portMin   int
	portMax   int
	nameTag   string
	capacity  int
	used      map[int]bool
	byKey     map[string]*NetPlan
}

// NewNetworkAllocator 创建网络分配器；opts 为 nil 时使用默认值（10.200.0.0/16，端口 20000-29999）。
func NewNetworkAllocator(opts *NetworkOptions) *NetworkAllocator {
	o := NetworkOptions{Base: [2]byte{defaultNetBase0, defaultNetBase1}, MaxBlocks: defaultNetMaxBlocks, PortMin: defaultNetPortMin, PortMax: defaultNetPortMax}
	if opts != nil {
		if opts.Base != ([2]byte{}) {
			o.Base = opts.Base
		}
		o.Subnet = opts.Subnet
		if opts.MaxBlocks > 0 {
			o.MaxBlocks = opts.MaxBlocks
		}
		if opts.PortMin > 0 {
			o.PortMin = opts.PortMin
		}
		if opts.PortMax > 0 {
			o.PortMax = opts.PortMax
		}
		o.NameTag = sanitizeNameTag(opts.NameTag)
	}
	if o.PortMin < 1 {
		o.PortMin = defaultNetPortMin
	}
	if o.PortMax > 65535 || o.PortMax < o.PortMin {
		o.PortMax = defaultNetPortMax
	}
	subnet := netip.PrefixFrom(netip.AddrFrom4([4]byte{o.Base[0], o.Base[1], 0, 0}), 16)
	if validNetSubnet(o.Subnet) == nil {
		subnet = o.Subnet
	}
	capByPorts := (o.PortMax - o.PortMin + 1) / 2
	capByBlocks := o.MaxBlocks
	if limit := 1 << (30 - subnet.Bits()); capByBlocks > limit {
		capByBlocks = limit // 网段可容纳的 /30 块数（/16 = 16384）
	}
	capacity := capByPorts
	if capByBlocks < capacity {
		capacity = capByBlocks
	}
	if capacity < 0 {
		capacity = 0
	}
	return &NetworkAllocator{
		subnet: subnet, maxBlocks: capByBlocks, portMin: o.PortMin, portMax: o.PortMax, nameTag: o.NameTag, capacity: capacity,
		used: map[int]bool{}, byKey: map[string]*NetPlan{},
	}
}

// sanitizeNameTag 规范化 NameTag：仅保留 1-2 位 [a-z0-9]；非法/空 → 空（使用默认命名）。
func sanitizeNameTag(tag string) string {
	out := make([]rune, 0, 2)
	for _, r := range strings.ToLower(tag) {
		if (r >= 'a' && r <= 'z' || r >= '0' && r <= '9') && len(out) < 2 {
			out = append(out, r)
		}
	}
	return string(out)
}

// netNames 生成本 /30 块的 veth 名与 nft 表名（默认 zeokeel-h0000/zeokeel-g0000/zeokeel_0000；NameTag 非空时插入标签；
// 长度均 ≤15/≤14，满足 Linux 接口名与 nft 表名约束）。
func (a *NetworkAllocator) netNames(slot int) (hostVeth, guestVeth, nftTable string) {
	if a.nameTag != "" {
		return fmt.Sprintf("zeokeel-h%s%04x", a.nameTag, slot), fmt.Sprintf("zeokeel-g%s%04x", a.nameTag, slot), fmt.Sprintf("zeokeel_%s_%04x", a.nameTag, slot)
	}
	return fmt.Sprintf("zeokeel-h%04x", slot), fmt.Sprintf("zeokeel-g%04x", slot), fmt.Sprintf("zeokeel_%04x", slot)
}

// Capacity 返回可同时分配的沙箱数上限（= min(/30 块数, 端口对数量)）。
func (a *NetworkAllocator) Capacity() int { return a.capacity }

// NameTag 返回规范化后的命名标签（空 = 默认 zeokeel-hXXXX/zeokeel_XXXX）；nil 安全返回空。
// 供平台在孤儿清理（CleanupOrphanNetworks）时按本实例命名空间扫描，不误删其它前缀/标签的对象。
func (a *NetworkAllocator) NameTag() string {
	if a == nil {
		return ""
	}
	return a.nameTag
}

// Allocate 为 runtimeID 分配网络规划；同一 runtimeID 已分配时返回同一规划（幂等）；池满返回 ErrNetExhausted。
func (a *NetworkAllocator) Allocate(runtimeID string) (*NetPlan, error) {
	if runtimeID == "" {
		return nil, fmt.Errorf("网络分配 key（runtimeID）不能为空")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if p, ok := a.byKey[runtimeID]; ok {
		cp := *p
		return &cp, nil
	}
	slot := -1
	for i := 0; i < a.capacity; i++ {
		if !a.used[i] {
			slot = i
			break
		}
	}
	if slot < 0 {
		return nil, fmt.Errorf("%w：容量 %d（/30 块与端口对）", ErrNetExhausted, a.capacity)
	}
	b := a.subnet.Addr().As4()
	base := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	blockAddr := func(off uint32) string {
		v := base + uint32(slot)*4 + off
		return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}).String()
	}
	hostIP, guestIP := blockAddr(1), blockAddr(2)
	hostVeth, guestVeth, nftTable := a.netNames(slot)
	plan := &NetPlan{
		RuntimeID: runtimeID, BlockIndex: slot,
		HostVeth: hostVeth, GuestVeth: guestVeth,
		HostIP: hostIP, GuestIP: guestIP, GatewayIP: hostIP, PrefixLen: 30,
		ProxyPort: a.portMin + slot*2, TransparentPort: a.portMin + slot*2 + 1,
		NFTTable: nftTable,
	}
	plan.ProxyListenAddr = net.JoinHostPort(plan.HostIP, strconv.Itoa(plan.ProxyPort))
	plan.TransparentListenAddr = net.JoinHostPort(plan.HostIP, strconv.Itoa(plan.TransparentPort))
	plan.ProxyURL = "http://" + plan.ProxyListenAddr
	a.used[slot] = true
	a.byKey[runtimeID] = plan
	cp := *plan
	return &cp, nil
}

// Release 释放 runtimeID 的网络规划（幂等；未知 key 忽略）。
func (a *NetworkAllocator) Release(runtimeID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if p, ok := a.byKey[runtimeID]; ok {
		delete(a.byKey, runtimeID)
		delete(a.used, p.BlockIndex)
	}
}

// InUse 返回当前已分配数量。
func (a *NetworkAllocator) InUse() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.byKey)
}

// NetCommand 是一条宿主侧网络接线命令（按顺序执行；Stdin 非空时以 stdin 传给命令，如 nft -f -）。
type NetCommand struct {
	Name  string   // 可执行文件：ip / nft / nsenter；netlink 表示平台进程内执行
	Args  []string // 参数
	Stdin string   // 可选标准输入
	Desc  string   // 中文说明（日志/错误）
}

// String 返回可读命令串（stdin 以 "<配置>" 表示；不打印多行 nft 配置，避免日志冗长）。
func (c NetCommand) String() string {
	s := c.Name
	if len(c.Args) > 0 {
		s += " " + strings.Join(c.Args, " ")
	}
	if c.Stdin != "" {
		s += " <nft-config>"
	}
	return s
}

// NetRunner 执行网络接线命令的抽象（生产用 ExecNetRunner；单测用 fake）。
type NetRunner interface {
	Run(ctx context.Context, cmd NetCommand) error
}

// ExecNetRunner 用宿主机上的 ip/nft/nsenter 执行网络接线命令（生产/真实集成测试用）。
type ExecNetRunner struct {
	Timeout time.Duration // 单条命令超时；默认 10s
}

// Run 实现 NetRunner：执行命令并在失败时返回含命令摘要与输出尾部的错误。
func (r *ExecNetRunner) Run(ctx context.Context, cmd NetCommand) error {
	if cmd.Name == "" {
		return fmt.Errorf("网络命令为空")
	}
	if cmd.Name == netlinkCommand {
		return runNetlinkCommand(cmd)
	}
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := exec.CommandContext(cctx, cmd.Name, cmd.Args...)
	if cmd.Stdin != "" {
		c.Stdin = strings.NewReader(cmd.Stdin)
	}
	out, err := c.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 500 {
			msg = msg[:500] + "…"
		}
		if msg != "" {
			return fmt.Errorf("执行网络命令失败（%s）：%w：%s", cmd.String(), err, msg)
		}
		return fmt.Errorf("执行网络命令失败（%s）：%w", cmd.String(), err)
	}
	return nil
}

// NFTConfig 生成该沙箱的 nftables 规则脚本（独立表 inet zeokeel_XXXX，只匹配本沙箱宿主 veth，互不影响）：
//   - prerouting（nat）：来自宿主 veth、目的非网关的 TCP 全部 redirect 到透明代理端口；
//   - input（filter）：来自宿主 veth 的流量只允许 TCP 到透明代理端口或显式 HTTP 代理端口，其余 drop
//     （阻止沙箱访问宿主其它监听端口/非 TCP 服务）；
//   - forward（filter）：来自宿主 veth 的转发流量 drop（不提供路由转发；IPv4/IPv6 均受 inet 表约束）。
func (p *NetPlan) NFTConfig() string {
	var b strings.Builder
	fmt.Fprintf(&b, "table inet %s {\n", p.NFTTable)
	fmt.Fprintf(&b, "  chain prerouting {\n")
	fmt.Fprintf(&b, "    type nat hook prerouting priority dstnat; policy accept;\n")
	fmt.Fprintf(&b, "    iifname %q ip daddr != %s meta l4proto tcp redirect to :%d\n", p.HostVeth, p.GatewayIP, p.TransparentPort)
	fmt.Fprintf(&b, "  }\n")
	fmt.Fprintf(&b, "  chain input {\n")
	fmt.Fprintf(&b, "    type filter hook input priority filter; policy accept;\n")
	fmt.Fprintf(&b, "    iifname %q meta l4proto tcp tcp dport { %d, %d } accept\n", p.HostVeth, p.TransparentPort, p.ProxyPort)
	fmt.Fprintf(&b, "    iifname %q drop\n", p.HostVeth)
	fmt.Fprintf(&b, "  }\n")
	fmt.Fprintf(&b, "  chain forward {\n")
	fmt.Fprintf(&b, "    type filter hook forward priority filter; policy accept;\n")
	fmt.Fprintf(&b, "    iifname %q drop\n", p.HostVeth)
	fmt.Fprintf(&b, "  }\n")
	fmt.Fprintf(&b, "}\n")
	return b.String()
}

// HostSetupCommands 返回**宿主侧**接线命令序列（按顺序执行；任一步失败由 SetupHostNetwork 回滚）：
//  1. 创建 veth 对（宿主侧 zeokeel-hXXXX / 沙箱侧 zeokeel-gXXXX）；
//  2. 宿主侧配 /30 地址并 up；
//  3. 把沙箱侧 veth 移入 sandboxPID 的网络命名空间（沙箱 init 此时在 fd3 同步管道上等待）；
//  4. nft -f - 安装本沙箱规则（redirect/input/forward）。
//
// 沙箱内 guest 侧（lo/地址/默认路由）由 init 在收到父进程放行信号后、用 netlink 自行配置（见 configureGuestNetwork，
// 不依赖 rootfs 内的 ip/nsenter）；测试/诊断可用 GuestSetupIPCommands 经 nsenter 模拟。
// sandboxPID 是沙箱 init 进程（新 netns 的 PID 1）的宿主 PID；必须在放行 init（写 fd3 同步字节）之前完成。
func (p *NetPlan) HostSetupCommands(sandboxPID int) []NetCommand {
	return []NetCommand{
		{Name: "ip", Args: []string{"link", "add", p.HostVeth, "type", "veth", "peer", "name", p.GuestVeth}, Desc: "创建 veth 对"},
		{Name: "ip", Args: []string{"addr", "add", p.HostIP + "/" + strconv.Itoa(p.PrefixLen), "dev", p.HostVeth}, Desc: "配置宿主侧 /30 地址"},
		{Name: "ip", Args: []string{"link", "set", p.HostVeth, "up"}, Desc: "拉起宿主侧 veth"},
		p.moveGuestCommand(sandboxPID),
		{Name: "nft", Args: []string{"-f", "-"}, Stdin: p.NFTConfig(), Desc: "安装 nftables 重定向/过滤规则"},
	}
}

// moveGuestCommand 把沙箱侧 veth 移入 sandboxPID 的网络命名空间。由平台进程直接发 netlink 请求（Name = netlinkCommand），
// 不用 `ip link set … netns <pid>`：部分 iproute2 版本会先打开 /proc/<pid>/ns/net，沙箱进程属主是映射后的 uid，
// 容器没有 CAP_SYS_PTRACE 时被拒，所有沙箱都没有网络（ADR-496）。
func (p *NetPlan) moveGuestCommand(sandboxPID int) NetCommand {
	return NetCommand{Name: netlinkCommand, Args: []string{"link", "set", p.GuestVeth, "netns-pid", strconv.Itoa(sandboxPID)}, Desc: "把沙箱侧 veth 移入沙箱 netns"}
}

// netlinkCommand 表示由平台进程内的 netlink 实现执行、而不是调用外部程序的网络命令。
const netlinkCommand = "netlink"

// runNetlinkCommand 执行内置 netlink 命令（目前只有 link set <dev> netns-pid <pid>）。
func runNetlinkCommand(cmd NetCommand) error {
	a := cmd.Args
	if len(a) == 5 && a[0] == "link" && a[1] == "set" && a[3] == "netns-pid" {
		pid, err := strconv.ParseUint(a[4], 10, 32)
		if err != nil || pid == 0 || pid > 0xffffffff {
			return fmt.Errorf("进程号非法: %q", a[4])
		}
		if err := nlMoveLinkToPID(a[2], uint32(pid)); err != nil {
			return fmt.Errorf("执行网络命令失败（%s）：%w", cmd.String(), err)
		}
		return nil
	}
	return fmt.Errorf("不支持的内置网络命令：%s", cmd.String())
}

// GuestSetupIPCommands 返回沙箱 netns 内的 guest 侧配置命令（与 init 的 netlink 配置等价；用于真实网络集成测试
// 以 nsenter 模拟 init，或手工诊断；默认 Exec 的 guest 配置由 init 内 netlink 完成，不依赖这些外部命令/rootfs 内 ip）。
func (p *NetPlan) GuestSetupIPCommands() []NetCommand {
	return []NetCommand{
		{Name: "ip", Args: []string{"link", "set", "lo", "up"}, Desc: "拉起沙箱 lo"},
		{Name: "ip", Args: []string{"addr", "add", p.GuestIP + "/" + strconv.Itoa(p.PrefixLen), "dev", p.GuestVeth}, Desc: "配置沙箱侧 /30 地址"},
		{Name: "ip", Args: []string{"link", "set", p.GuestVeth, "up"}, Desc: "拉起沙箱侧 veth"},
		{Name: "ip", Args: []string{"route", "add", "default", "via", p.GatewayIP, "dev", p.GuestVeth}, Desc: "配置沙箱默认路由"},
	}
}

// HostTeardownCommands 返回清理命令（幂等尽力：nft 删表 + ip 删宿主 veth；沙箱 netns 退出时对端 veth 已随命名空间销毁，
// 宿主 veth 通常也已被内核自动删除，故 TeardownHostNetwork 忽略"不存在"类错误）。
func (p *NetPlan) HostTeardownCommands() []NetCommand {
	return []NetCommand{
		{Name: "nft", Args: []string{"delete", "table", "inet", p.NFTTable}, Desc: "删除本沙箱 nftables 表"},
		{Name: "ip", Args: []string{"link", "del", p.HostVeth}, Desc: "删除 veth 对"},
	}
}

// SetupHostNetwork 按顺序执行接线命令；任一步失败时尽力回滚（执行 Teardown 命令，忽略回滚错误）并返回错误。
func SetupHostNetwork(ctx context.Context, runner NetRunner, plan *NetPlan, sandboxPID int) error {
	if runner == nil {
		return fmt.Errorf("网络接线 runner 不能为空")
	}
	if plan == nil {
		return fmt.Errorf("网络规划不能为空")
	}
	if sandboxPID <= 0 {
		return fmt.Errorf("沙箱 netns PID 非法: %d", sandboxPID)
	}
	if plan.HostVeth == "" || plan.GuestVeth == "" || plan.NFTTable == "" || plan.HostIP == "" || plan.GuestIP == "" || plan.GatewayIP == "" || plan.ProxyPort <= 0 || plan.TransparentPort <= 0 {
		return fmt.Errorf("网络规划字段不完整: %+v", plan)
	}
	for _, cmd := range plan.HostSetupCommands(sandboxPID) {
		if err := runner.Run(ctx, cmd); err != nil {
			rollbackCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			for _, tc := range plan.HostTeardownCommands() {
				_ = runner.Run(rollbackCtx, tc)
			}
			cancel()
			return fmt.Errorf("沙箱网络接入失败（%s）: %w", cmd.Desc, err)
		}
	}
	return nil
}

// isNetNotFoundErr 判断网络清理/删除命令的"对象已不存在"类错误（幂等清理应忽略：沙箱 netns 退出时对端 veth 被内核
// 连带删除、重复 teardown/nft 表已删等）。只匹配明确的 not-found 文案，其余错误（权限、命令缺失、语法）仍上报。
func isNetNotFoundErr(err error) bool {
	if err == nil {
		return false
	}
	low := strings.ToLower(err.Error())
	for _, s := range []string{
		"cannot find device", "no such device", "does not exist", "no such file or directory",
		"no such table", "not found", "not exist", "device not found",
	} {
		if strings.Contains(low, s) {
			return true
		}
	}
	return false
}

// TeardownHostNetwork 执行清理命令（nft 删表、删 veth）；尽力执行全部命令并返回合并错误（忽略"已不存在"类错误，
// 保证 stop/GC/重复清理幂等；其余错误上报供告警）。
func TeardownHostNetwork(ctx context.Context, runner NetRunner, plan *NetPlan) error {
	if runner == nil || plan == nil {
		return nil
	}
	var errs []error
	for _, cmd := range plan.HostTeardownCommands() {
		if err := runner.Run(ctx, cmd); err != nil && !isNetNotFoundErr(err) {
			errs = append(errs, fmt.Errorf("%s: %w", cmd.Desc, err))
		}
	}
	return errors.Join(errs...)
}

// OriginalDst 通过 SO_ORIGINAL_DST 恢复经 nftables REDIRECT 的 TCP 连接原始目标（host/port）。
// 仅对经 NAT REDIRECT/DNAT 的已接受连接有效；普通直连返回 ErrOriginalDstUnavailable（原因为 ENOTCONN/ENOENT 等）。
// IPv4 使用 SOL_IP，IPv6 使用 SOL_IPV6（IP6T_SO_ORIGINAL_DST 数值同为 80）。
func OriginalDst(conn *net.TCPConn) (host string, port int, err error) {
	if conn == nil {
		return "", 0, fmt.Errorf("%w：连接为空", ErrOriginalDstUnavailable)
	}
	level := unix.SOL_IP
	if ta, ok := conn.RemoteAddr().(*net.TCPAddr); ok && ta.IP.To4() == nil {
		level = unix.SOL_IPV6
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return "", 0, fmt.Errorf("%w: %v", ErrOriginalDstUnavailable, err)
	}
	var (
		buf  [128]byte
		n    = uint32(len(buf))
		serr error
		cerr error
	)
	if cerr = raw.Control(func(fd uintptr) {
		_, _, errno := unix.Syscall6(unix.SYS_GETSOCKOPT, fd, uintptr(level), uintptr(soOriginalDst),
			uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)), 0)
		if errno != 0 {
			serr = errno
		}
	}); cerr != nil {
		return "", 0, fmt.Errorf("%w: %v", ErrOriginalDstUnavailable, cerr)
	}
	if serr != nil {
		return "", 0, fmt.Errorf("%w: %v", ErrOriginalDstUnavailable, serr)
	}
	if n > uint32(len(buf)) {
		n = uint32(len(buf))
	}
	return ParseOriginalDstSockaddr(buf[:n])
}

// ParseOriginalDstSockaddr 解析 getsockopt(SO_ORIGINAL_DST) 返回的 sockaddr（纯函数，便于单测）：
// sockaddr_in（AF_INET：family(2 LE) port(2 BE) addr(4)）或 sockaddr_in6（AF_INET6：family(2 LE) port(2 BE)
// flowinfo(4) addr(16) scope(4)）。返回无括号 host 与端口。
func ParseOriginalDstSockaddr(raw []byte) (host string, port int, err error) {
	if len(raw) < 8 {
		return "", 0, fmt.Errorf("%w：sockaddr 太短（%d 字节）", ErrOriginalDstUnavailable, len(raw))
	}
	family := binary.LittleEndian.Uint16(raw[0:2])
	port = int(binary.BigEndian.Uint16(raw[2:4]))
	if port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("%w：原始目标端口非法 %d", ErrOriginalDstUnavailable, port)
	}
	switch family {
	case unix.AF_INET:
		ip := net.IPv4(raw[4], raw[5], raw[6], raw[7])
		if ip.IsUnspecified() {
			return "", 0, fmt.Errorf("%w：原始目标地址为 0.0.0.0", ErrOriginalDstUnavailable)
		}
		return ip.String(), port, nil
	case unix.AF_INET6:
		if len(raw) < 28 {
			return "", 0, fmt.Errorf("%w：sockaddr_in6 太短（%d 字节）", ErrOriginalDstUnavailable, len(raw))
		}
		ip := make(net.IP, 16)
		copy(ip, raw[8:24])
		if ip.IsUnspecified() {
			return "", 0, fmt.Errorf("%w：原始目标地址为未指定的 IPv6 地址", ErrOriginalDstUnavailable)
		}
		return ip.String(), port, nil
	default:
		return "", 0, fmt.Errorf("%w：不支持的地址族 %d", ErrOriginalDstUnavailable, family)
	}
}

// cloudMetadataIPs 是云环境元数据/凭据服务的已知地址黑名单（透明代理拒绝访问，纵深防御；20.2.6 安全边界：
// 沙箱内不应经出网通道直接触达云元数据服务）。169.254.0.0/16 等链路本地地址本来即被 isLocalOnlyTarget 拒绝；
// 这里补充非链路本地的元数据地址（如阿里云 100.100.100.200、AWS IPv6 fd00:ec2::254、Oracle 192.0.0.192 等）。
var cloudMetadataIPs = []net.IP{
	net.ParseIP("169.254.169.254"), // AWS/GCP/Azure/OpenStack 等实例元数据（链路本地本已拒绝；显式列入便于审计）
	net.ParseIP("169.254.170.2"),   // AWS ECS 任务元数据
	net.ParseIP("100.100.100.200"), // 阿里云元数据
	net.ParseIP("192.0.0.192"),     // Oracle Cloud 元数据
	net.ParseIP("fd00:ec2::254"),   // AWS IPv6 实例元数据
}

// isCloudMetadataTarget 判断目标是否命中云元数据地址黑名单。
func isCloudMetadataTarget(ip net.IP) bool {
	if ip == nil {
		return false
	}
	for _, m := range cloudMetadataIPs {
		if m != nil && ip.Equal(m) {
			return true
		}
	}
	return false
}

// isLocalOnlyTarget 判断透明代理恢复出的原始目标是否应拒绝：本机/未指定/链路本地/组播/云元数据地址。
// 目的：防止经重定向访问宿主环回服务，或经透明通道触达云元数据服务（纵深防御；HTTP 代理路径另由 EgressProxy 开放策略决定）。
func isLocalOnlyTarget(host string) bool {
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if isCloudMetadataTarget(ip) {
		return true
	}
	return ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast()
}

// NetworkProbe 检查默认 Exec 网络接入（veth + nftables REDIRECT）的宿主前置：
//   - Linux、进程 root、具备 CAP_NET_ADMIN（bit 12）；
//   - 宿主 PATH 有 ip 与 nft（默认 Exec 由父进程调它们建 veth/nft 表；init 内 guest 配置用纯 Go netlink，不依赖 rootfs 工具）。
//
// nsenter/unshare 仅真实网络集成测试/诊断使用（默认 Exec 不需要），缺失时仍视为可用，但在 detail 中注明。
// 返回 (可用, 详情/缺失原因, 缺失的必需项名称列表)。
func NetworkProbe(ctx context.Context) (ok bool, detail string, missing []string) {
	if err := ctx.Err(); err != nil {
		return false, "网络接入检查被取消", []string{"canceled"}
	}
	var notes []string
	if runtime.GOOS != "linux" {
		missing = append(missing, "linux")
		return false, fmt.Sprintf("网络接入仅支持 Linux（当前 %s）", runtime.GOOS), missing
	}
	if os.Geteuid() != 0 {
		missing = append(missing, "root")
	}
	capOK, capDetail := hasCapNetAdmin()
	if !capOK {
		missing = append(missing, "cap_net_admin")
	}
	for _, tool := range []string{"ip", "nft"} {
		if _, err := exec.LookPath(tool); err != nil {
			missing = append(missing, tool)
		}
	}
	if len(missing) > 0 {
		detail = "缺少网络接入前置：" + strings.Join(missing, "、")
		if !capOK && capDetail != "" {
			detail += "（" + capDetail + "）"
		}
		if os.Geteuid() != 0 {
			detail += "；需以 root 启动容器（15.3.3）"
		}
		detail += "；处置：容器增加 cap_add: [NET_ADMIN]（勿 --privileged），镜像内提供 iproute2（ip）与 nftables（nft），并保持 /sys/fs/cgroup 等既有前提"
		return false, detail, missing
	}
	notes = append(notes, "root、CAP_NET_ADMIN、ip、nft 均可用")
	for _, opt := range []string{"nsenter", "unshare"} {
		if _, err := exec.LookPath(opt); err != nil {
			notes = append(notes, "可选工具缺失："+opt+"（仅真实网络集成测试/诊断使用，默认 Exec 不需要）")
		}
	}
	return true, "veth/nft 强制重定向可用（" + strings.Join(notes, "；") + "）", nil
}

// ListenFreebind 在指定地址上创建 TCP 监听（IP_FREEBIND + SO_REUSEADDR）：允许在网关地址尚未挂到 veth 之前
// 先绑定该地址（每会话网络监听在运行时创建，veth 随每次 Exec 建立/销毁；地址不存在时绑定仍成功，待 veth 地址
// 就绪后即可接收；已实测 IP_FREEBIND 在地址加入后能正常 accept）。仅 IPv4（NetPlan 为 IPv4 /30）。
func ListenFreebind(ctx context.Context, addr string) (net.Listener, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("监听地址非法 %q: %w", addr, err)
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.To4() == nil {
		return nil, fmt.Errorf("ListenFreebind 仅支持 IPv4 地址，当前 %q", addr)
	}
	if p, perr := strconv.Atoi(port); perr != nil || p < 1 || p > 65535 {
		return nil, fmt.Errorf("监听端口非法 %q", port)
	}
	lc := net.ListenConfig{Control: func(network, address string, c syscall.RawConn) error {
		var serr error
		if err := c.Control(func(fd uintptr) {
			if serr = unix.SetsockoptInt(int(fd), unix.SOL_IP, unix.IP_FREEBIND, 1); serr != nil {
				return
			}
			serr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEADDR, 1)
		}); err != nil {
			return err
		}
		return serr
	}}
	ln, err := lc.Listen(ctx, "tcp4", addr)
	if err != nil {
		return nil, fmt.Errorf("监听 %q 失败（IP_FREEBIND/SO_REUSEADDR）: %w", addr, err)
	}
	return ln, nil
}

// validateNetworkSpec 校验传给 ExecRequest/initSpec 的网络规划字段（父进程 normalize 与 init 解码共用；纵深防御）。
func validateNetworkSpec(p *NetPlan) error {
	if p == nil {
		return nil
	}
	if err := validateNetDeviceName(p.HostVeth); err != nil {
		return fmt.Errorf("hostVeth 非法: %w", err)
	}
	if err := validateNetDeviceName(p.GuestVeth); err != nil {
		return fmt.Errorf("guestVeth 非法: %w", err)
	}
	if p.HostVeth == p.GuestVeth {
		return fmt.Errorf("hostVeth 与 guestVeth 不能相同: %q", p.HostVeth)
	}
	hostIP, guestIP, gwIP := net.ParseIP(p.HostIP), net.ParseIP(p.GuestIP), net.ParseIP(p.GatewayIP)
	for name, ip := range map[string]net.IP{"hostIp": hostIP, "guestIp": guestIP, "gatewayIp": gwIP} {
		if ip == nil || ip.To4() == nil {
			return fmt.Errorf("%s 必须为 IPv4 地址，当前 %q", name, map[string]string{"hostIp": p.HostIP, "guestIp": p.GuestIP, "gatewayIp": p.GatewayIP}[name])
		}
	}
	if !hostIP.Equal(gwIP) {
		return fmt.Errorf("gatewayIp 必须等于 hostIp（%s != %s）", p.GatewayIP, p.HostIP)
	}
	if p.PrefixLen != 30 {
		return fmt.Errorf("prefixLen 必须为 30，当前 %d", p.PrefixLen)
	}
	// 同 /30：host 与 guest 仅在最低 2 位不同，且 host 为 .1、guest 为 .2（网络地址 .0 / 广播 .3）。
	hb, gb := hostIP.To4(), guestIP.To4()
	if hb == nil || gb == nil || hb[0] != gb[0] || hb[1] != gb[1] || hb[2] != gb[2] || hb[3]&^0x3 != gb[3]&^0x3 {
		return fmt.Errorf("hostIp/guestIp 必须位于同一 /30 子网: %s / %s", p.HostIP, p.GuestIP)
	}
	if hostIP.To4()[3]&0x3 != 1 || guestIP.To4()[3]&0x3 != 2 {
		return fmt.Errorf("/30 地址需为 host=.1、guest=.2，当前 %s / %s", p.HostIP, p.GuestIP)
	}
	if p.ProxyPort < 1 || p.ProxyPort > 65535 || p.TransparentPort < 1 || p.TransparentPort > 65535 {
		return fmt.Errorf("代理端口非法: proxy=%d transparent=%d", p.ProxyPort, p.TransparentPort)
	}
	if p.ProxyPort == p.TransparentPort {
		return fmt.Errorf("ProxyPort 与 TransparentPort 不能相同: %d", p.ProxyPort)
	}
	if p.NFTTable == "" || len(p.NFTTable) > 32 {
		return fmt.Errorf("nftTable 非法: %q", p.NFTTable)
	}
	for _, r := range p.NFTTable {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return fmt.Errorf("nftTable 含非法字符: %q", p.NFTTable)
		}
	}
	return nil
}

// validateNetDeviceName 校验 Linux 网络接口名（1-15 字符；字母/数字/_/-/.)。
func validateNetDeviceName(name string) error {
	if name == "" || len(name) > 15 {
		return fmt.Errorf("接口名长度需为 1-15，当前 %q（%d 字节）", name, len(name))
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.') {
			return fmt.Errorf("接口名含非法字符: %q", name)
		}
	}
	return nil
}

// hasCapNetAdmin 读取 /proc/self/status CapEff 判断 CAP_NET_ADMIN（bit 12）是否生效；返回详情用于 doctor 提示。
func hasCapNetAdmin() (bool, string) {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return false, "无法读取 /proc/self/status: " + err.Error()
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "CapEff:") {
			v, perr := strconv.ParseUint(strings.TrimSpace(strings.TrimPrefix(line, "CapEff:")), 16, 64)
			if perr != nil {
				return false, "CapEff 解析失败"
			}
			if v&(1<<12) != 0 {
				return true, "CAP_NET_ADMIN 已生效"
			}
			return false, "CapEff 未包含 CAP_NET_ADMIN（bit 12）"
		}
	}
	return false, "/proc/self/status 未找到 CapEff"
}

//
// ---- 孤儿网络对象清理（崩溃残留：宿主 veth / nft 表） ----
//

// NetCommandRunner 是 CleanupOrphanNetworks 所需的 runner：除执行命令外还能读取命令输出（列出 veth/nft 表）。
// ExecNetRunner 实现；测试用 fake 实现。
type NetCommandRunner interface {
	NetRunner
	Output(ctx context.Context, cmd NetCommand) (string, error)
}

// Output 实现 NetCommandRunner：执行扫描命令（ip -o link show type veth / nft list tables）并返回标准输出。
// 与 Run 同样受 Timeout 约束；失败时错误含命令摘要与输出尾部。
func (r *ExecNetRunner) Output(ctx context.Context, cmd NetCommand) (string, error) {
	if cmd.Name == "" {
		return "", fmt.Errorf("网络命令为空")
	}
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := exec.CommandContext(cctx, cmd.Name, cmd.Args...)
	if cmd.Stdin != "" {
		c.Stdin = strings.NewReader(cmd.Stdin)
	}
	out, err := c.Output()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 500 {
			msg = msg[:500] + "…"
		}
		if msg != "" {
			return "", fmt.Errorf("执行网络命令失败（%s）：%w：%s", cmd.String(), err, msg)
		}
		return "", fmt.Errorf("执行网络命令失败（%s）：%w", cmd.String(), err)
	}
	return string(out), nil
}

// OrphanNetworks 是一次孤儿清理扫描到的/已尽力删除的网络对象名（veth 与 nft 表）。
type OrphanNetworks struct {
	Veths     []string `json:"veths,omitempty"`
	NFTTables []string `json:"nftTables,omitempty"`
}

// Empty 报告是否未发现任何孤儿对象。
func (o OrphanNetworks) Empty() bool { return len(o.Veths) == 0 && len(o.NFTTables) == 0 }

// orphanNamePatterns 返回本命名标签下的孤儿对象名匹配规则（锚定，避免误删其它实例/标签/无关对象）：
//   - 默认标签（空）：veth `zeokeel-[hg][0-9a-f]{4}`，nft 表 `zeokeel_[0-9a-f]{4}`（如 zeokeel-h0000 / zeokeel_0000）；
//   - 标签 tag（1-2 位小写字母/数字，如测试隔离 "nt"）：veth `zeokeel-[hg]<tag>[0-9a-f]{4}`，nft 表 `zeokeel_<tag>_[0-9a-f]{4}`
//     （如 zeokeel-hnt0000 / zeokeel_nt_0000）。
//
// 锚定 + 标签是安全边界：默认清理不会命中带标签的测试对象；带标签清理也不会命中默认/其它标签；无关对象（zeokeel-hzzzz、
// inet zeokeel_keep 等）一律不删。多实例共享同一宿主 netns 且使用默认（空）标签时无法区分实例归属——见 README 限制。
func orphanNamePatterns(nameTag string) (vethRe, nftRe *regexp.Regexp) {
	tag := sanitizeNameTag(nameTag)
	if tag == "" {
		return regexp.MustCompile(`^zeokeel-[hg][0-9a-f]{4}$`), regexp.MustCompile(`^zeokeel_[0-9a-f]{4}$`)
	}
	q := regexp.QuoteMeta(tag)
	return regexp.MustCompile(`^zeokeel-[hg]` + q + `[0-9a-f]{4}$`), regexp.MustCompile(`^zeokeel_` + q + `_[0-9a-f]{4}$`)
}

// vethCounterpart 返回 veth 对端名（zeokeel-hXXXX ↔ zeokeel-gXXXX，含标签形式）；非本前缀返回空。
// 用于 keep 集合保护：保留宿主侧对端时也跳过其配对端，避免 `ip link del` 连带删除活动 veth 对。
func vethCounterpart(name string) string {
	const prefix = "zeokeel-"
	if !strings.HasPrefix(name, prefix) || len(name) < len(prefix)+2 {
		return ""
	}
	switch name[len(prefix)] {
	case 'h':
		return prefix + "g" + name[len(prefix)+1:]
	case 'g':
		return prefix + "h" + name[len(prefix)+1:]
	}
	return ""
}

// orphanVethNames 从 `ip -o link show type veth` 输出解析出本标签下的 veth 名称（按出现顺序去重）。
func orphanVethNames(out, nameTag string) []string {
	vethRe, _ := orphanNamePatterns(nameTag)
	re := regexp.MustCompile(`(?m)^\d+:\s+([^\s:@]+)`)
	seen := map[string]bool{}
	var names []string
	for _, m := range re.FindAllStringSubmatch(out, -1) {
		name := m[1]
		if vethRe.MatchString(name) && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}

// orphanNFTTables 从 `nft list tables` 输出解析出本标签下的 inet 表名（如 "table inet zeokeel_0000"）。
func orphanNFTTables(out, nameTag string) []string {
	_, nftRe := orphanNamePatterns(nameTag)
	seen := map[string]bool{}
	var names []string
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) >= 3 && f[0] == "table" && f[1] == "inet" && nftRe.MatchString(f[2]) && !seen[f[2]] {
			seen[f[2]] = true
			names = append(names, f[2])
		}
	}
	return names
}

// CleanupOrphanNetworks 扫描并删除宿主上本实例命名空间（nameTag）的孤儿网络对象（崩溃残留的 veth 与 nft 表）：
//   - 列出 `ip -o link show type veth` 与 `nft list tables`，按锚定规则匹配本标签前缀（默认 zeokeel-hXXXX/zeokeel-gXXXX/
//     inet zeokeel_XXXX；标签 nt → zeokeel-hntXXXX/zeokeel-gntXXXX/inet zeokeel_nt_XXXX）；不匹配的对象（其它标签/无关名字/
//     非 inet 表）一律不删；
//   - keep 为当前活动规划的网络对象名（HostVeth/GuestVeth/NFTTable；引擎在 Reap 时传入自身仍持有的 plan）：
//     命中 keep（含其 veth 对端）的对象跳过，避免清理正在执行/即将执行的沙箱网络；
//   - 删除顺序：先 nft 表再 veth（与 TeardownHostNetwork 一致）；"已不存在"类错误忽略（幂等）；其它错误合并返回；
//   - 清理本身幂等：再调一次发现为空、不产生删除命令。
//
// 需要 runner 实现 NetCommandRunner（ExecNetRunner 可）；仅实现 NetRunner 的 fake 返回错误。
func CleanupOrphanNetworks(ctx context.Context, runner NetRunner, nameTag string, keep ...string) (OrphanNetworks, error) {
	var rep OrphanNetworks
	if runner == nil {
		return rep, fmt.Errorf("孤儿网络清理 runner 不能为空")
	}
	or, ok := runner.(NetCommandRunner)
	if !ok {
		return rep, fmt.Errorf("网络 runner 不支持读取命令输出（需实现 NetCommandRunner），无法扫描孤儿网络对象")
	}
	vethRe, _ := orphanNamePatterns(nameTag)
	keepSet := make(map[string]bool, len(keep)*2)
	for _, k := range keep {
		if k == "" {
			continue
		}
		keepSet[k] = true
		if cp := vethCounterpart(k); cp != "" {
			keepSet[cp] = true
		}
	}
	keepVeth := func(name string) bool {
		return keepSet[name] || (vethCounterpart(name) != "" && keepSet[vethCounterpart(name)])
	}
	var errs []error
	// 1) 列出 nft 表（失败则记录错误但继续尝试 veth 清理，最大化清理效果）。
	tableListCmd := NetCommand{Name: "nft", Args: []string{"list", "tables"}, Desc: "列出 nft 表（孤儿清理）"}
	var tableOut string
	tableListErr := error(nil)
	if out, err := or.Output(ctx, tableListCmd); err != nil {
		tableListErr = fmt.Errorf("列出 nft 表失败: %w", err)
		errs = append(errs, tableListErr)
	} else {
		tableOut = out
	}
	// 2) 列出 veth（同上）。
	vethListCmd := NetCommand{Name: "ip", Args: []string{"-o", "link", "show", "type", "veth"}, Desc: "列出宿主 veth（孤儿清理）"}
	var vethOut string
	if out, err := or.Output(ctx, vethListCmd); err != nil {
		errs = append(errs, fmt.Errorf("列出宿主 veth 失败: %w", err))
	} else {
		vethOut = out
	}
	// 3) 先删 nft 表（不删非 inet / 不匹配前缀；keep 中的表跳过）。
	for _, t := range orphanNFTTables(tableOut, nameTag) {
		if keepSet[t] {
			continue
		}
		rep.NFTTables = append(rep.NFTTables, t)
		cmd := NetCommand{Name: "nft", Args: []string{"delete", "table", "inet", t}, Desc: "清理孤儿 nft 表 " + t}
		if err := or.Run(ctx, cmd); err != nil && !isNetNotFoundErr(err) {
			errs = append(errs, fmt.Errorf("删除孤儿 nft 表 %s 失败: %w", t, err))
		}
	}
	// 4) 再删 veth（命中 keep 或其配对端的跳过；删一端即删整对；"已不存在"忽略）。
	for _, v := range orphanVethNames(vethOut, nameTag) {
		if !vethRe.MatchString(v) || keepVeth(v) {
			continue
		}
		rep.Veths = append(rep.Veths, v)
		cmd := NetCommand{Name: "ip", Args: []string{"link", "del", v}, Desc: "清理孤儿 veth " + v}
		if err := or.Run(ctx, cmd); err != nil && !isNetNotFoundErr(err) {
			errs = append(errs, fmt.Errorf("删除孤儿 veth %s 失败: %w", v, err))
		}
	}
	return rep, errors.Join(errs...)
}
