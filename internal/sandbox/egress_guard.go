package sandbox

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// 出网目标拦截（ADR-187，规格 20.2.6「不放行的目标」）。
//
// 出网策略仍是「完全开放、强制经代理、只记录不限制」（ADR-027：客户内网不设防）；但下列目标不属于"出网"，
// 而是沙箱逃逸到平台自身，一律拒绝：
//   - 宿主环回（127.0.0.0/8、::1）、未指定地址、组播；
//   - 链路本地与云元数据（169.254.0.0/16、fe80::/10、fd00:ec2::254、100.100.100.200、192.0.0.192 等）；
//   - 沙箱网段（默认 10.200.0.0/16）：其它沙箱的网关代理端口（防止把流量记到别人的任务上，串账）；
//   - 宿主（平台进程所在网络命名空间）全部网卡地址：平台自身监听端口、nft input 想挡住的其它宿主服务；
//   - 部署显式登记的平台依赖（平台数据库 host:port、平台对外监听地址等），由 cmd 注入。
//
// 判定时机：字面 IP 目标在拨号前判定；主机名目标在默认拨号器的 Control 钩子里按**实际连接的 IP** 判定
// （防 DNS 解析到环回/元数据；同时天然防 DNS rebinding）；localhost/*.localhost 直接拒绝。

// ErrEgressDenied 表示出网目标属于平台自身/宿主/元数据等受保护地址，被代理拒绝。
var ErrEgressDenied = errors.New("出网目标不允许访问（宿主本机、云元数据或平台内部地址）")

// IsEgressDenied 判断错误是否由出网目标拦截引起。
func IsEgressDenied(err error) bool { return errors.Is(err, ErrEgressDenied) }

// defaultDenyPrefixes 是默认整段拒绝的地址（与端口无关）。
var defaultDenyPrefixes = []string{
	"127.0.0.0/8", "::1/128", "0.0.0.0/8", "::/128",
	"169.254.0.0/16", "fe80::/10",
	"224.0.0.0/4", "ff00::/8", "255.255.255.255/32",
	"100.100.100.200/32", "192.0.0.192/32", "fd00:ec2::254/128",
}

// hostIfaceCacheTTL 是宿主网卡地址缓存时长（网卡地址很少变化；veth 增删不影响，沙箱网段整段拒绝）。
const hostIfaceCacheTTL = 30 * time.Second

// EgressDenyPolicy 是出网目标拦截策略；零值不拒绝任何目标（仅测试用：需要把本机回显服务当作"外网"时）。
// 生产一律使用 DefaultEgressDenyPolicy 并追加部署登记的平台依赖地址。并发安全。
type EgressDenyPolicy struct {
	mu        sync.Mutex
	prefixes  []netip.Prefix
	addrPorts map[netip.AddrPort]bool
	hostPorts map[string]bool // 主机名:端口（小写；解析结果按 TTL 缓存）
	resolved  map[string]resolvedHost
	hostIface bool

	ifaceAt   time.Time
	ifaceAddr map[netip.Addr]bool
	// interfaceAddrs / lookup 可注入（测试）；默认 net.InterfaceAddrs / net.DefaultResolver。
	interfaceAddrs func() ([]net.Addr, error)
	lookup         func(ctx context.Context, host string) ([]netip.Addr, error)
}

type resolvedHost struct {
	at    time.Time
	addrs []netip.Addr
}

// DefaultEgressDenyPolicy 返回默认拦截策略：环回/未指定/链路本地/组播/云元数据 + 沙箱网段 + 宿主网卡地址。
func DefaultEgressDenyPolicy() *EgressDenyPolicy {
	p := &EgressDenyPolicy{hostIface: true}
	for _, s := range defaultDenyPrefixes {
		p.prefixes = append(p.prefixes, netip.MustParsePrefix(s))
	}
	p.prefixes = append(p.prefixes, netip.PrefixFrom(netip.AddrFrom4([4]byte{defaultNetBase0, defaultNetBase1, 0, 0}), 16))
	return p
}

// AddTargets 追加拒绝目标：CIDR（整段）、IP（整个地址）、host:port / ip:port（仅该端口）。
// 主机名在判定时解析（缓存 60s）。空字符串忽略；非法写法返回错误。
func (p *EgressDenyPolicy) AddTargets(targets ...string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, raw := range targets {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		if strings.Contains(t, "/") {
			pf, err := netip.ParsePrefix(t)
			if err != nil {
				return fmt.Errorf("出网拒绝目标 %q 不是合法网段: %w", t, err)
			}
			p.prefixes = append(p.prefixes, pf.Masked())
			continue
		}
		if a, err := netip.ParseAddr(strings.Trim(t, "[]")); err == nil {
			p.prefixes = append(p.prefixes, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
			continue
		}
		host, ps, err := net.SplitHostPort(t)
		if err != nil {
			return fmt.Errorf("出网拒绝目标 %q 须为 CIDR、IP 或 host:port: %w", t, err)
		}
		port, perr := strconv.Atoi(ps)
		if perr != nil || port < 1 || port > 65535 {
			return fmt.Errorf("出网拒绝目标 %q 端口非法", t)
		}
		if host == "" {
			// ":8080" 表示本机全部地址上的该端口：宿主网卡地址与环回本已整段拒绝，无需额外登记。
			continue
		}
		if a, aerr := netip.ParseAddr(host); aerr == nil {
			if p.addrPorts == nil {
				p.addrPorts = map[netip.AddrPort]bool{}
			}
			p.addrPorts[netip.AddrPortFrom(a.Unmap(), uint16(port))] = true
			continue
		}
		if p.hostPorts == nil {
			p.hostPorts = map[string]bool{}
		}
		p.hostPorts[net.JoinHostPort(strings.TrimSuffix(strings.ToLower(host), "."), strconv.Itoa(port))] = true
	}
	return nil
}

// Denied 判断 ip:port 是否属于拒绝目标。
func (p *EgressDenyPolicy) Denied(ip netip.Addr, port int) bool {
	if p == nil {
		return false
	}
	if !ip.IsValid() {
		return true
	}
	ip = ip.Unmap()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, pf := range p.prefixes {
		if pf.Contains(ip) {
			return true
		}
	}
	if port > 0 && port <= 65535 && p.addrPorts[netip.AddrPortFrom(ip, uint16(port))] {
		return true
	}
	if p.hostIface && p.hostInterfaceAddrsLocked()[ip] {
		return true
	}
	if len(p.hostPorts) > 0 && port > 0 {
		for hp := range p.hostPorts {
			h, ps, _ := net.SplitHostPort(hp)
			if ps != strconv.Itoa(port) {
				continue
			}
			for _, a := range p.resolveLocked(h) {
				if a == ip {
					return true
				}
			}
		}
	}
	return false
}

// deniedHostname 判断主机名目标是否在解析前即可拒绝（localhost 家族，或登记的平台依赖 host:port）。
func (p *EgressDenyPolicy) deniedHostname(host string, port int) bool {
	if p == nil {
		return false
	}
	h := strings.TrimSuffix(strings.ToLower(host), ".")
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return p.hostIface || len(p.prefixes) > 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.hostPorts[net.JoinHostPort(h, strconv.Itoa(port))]
}

func (p *EgressDenyPolicy) hostInterfaceAddrsLocked() map[netip.Addr]bool {
	if p.ifaceAddr != nil && time.Since(p.ifaceAt) < hostIfaceCacheTTL {
		return p.ifaceAddr
	}
	list := p.interfaceAddrs
	if list == nil {
		list = net.InterfaceAddrs
	}
	m := map[netip.Addr]bool{}
	if addrs, err := list(); err == nil {
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if na, ok := netip.AddrFromSlice(ip); ok {
				m[na.Unmap()] = true
			}
		}
	}
	p.ifaceAddr, p.ifaceAt = m, time.Now()
	return m
}

func (p *EgressDenyPolicy) resolveLocked(host string) []netip.Addr {
	if r, ok := p.resolved[host]; ok && time.Since(r.at) < time.Minute {
		return r.addrs
	}
	lookup := p.lookup
	if lookup == nil {
		lookup = func(ctx context.Context, h string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", h)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	addrs, err := lookup(ctx, host)
	if err != nil {
		addrs = nil
	}
	for i := range addrs {
		addrs[i] = addrs[i].Unmap()
	}
	if p.resolved == nil {
		p.resolved = map[string]resolvedHost{}
	}
	p.resolved[host] = resolvedHost{at: time.Now(), addrs: addrs}
	return addrs
}

// deniedError 构造拒绝错误（对沙箱内程序展示业务化原因，不泄露平台内部拓扑）。
func deniedError(target string) error {
	return fmt.Errorf("%w：%s", ErrEgressDenied, target)
}

// guardedDialer 返回带目标拦截 Control 钩子的默认拨号器：在 connect() 之前按实际连接 IP 判定。
func guardedDialer(pol *EgressDenyPolicy) *net.Dialer {
	return &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(network, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return fmt.Errorf("%w：无法解析连接地址 %q", ErrEgressDenied, address)
			}
			if pol.Denied(ap.Addr(), int(ap.Port())) {
				return deniedError(address)
			}
			return nil
		},
	}
}

// dial 是代理三条路径（CONNECT、明文 HTTP、透明）共用的上游拨号：先做目标拦截，再调用拨号函数。
func (p *EgressProxy) dial(ctx context.Context, host, addr string) (net.Conn, error) {
	_, ps, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("目标地址非法: %w", err)
	}
	port, _ := strconv.Atoi(ps)
	if a, perr := netip.ParseAddr(strings.Trim(host, "[]")); perr == nil {
		if p.deny.Denied(a, port) {
			return nil, deniedError(addr)
		}
	} else if p.deny.deniedHostname(host, port) {
		return nil, deniedError(addr)
	}
	return p.opts.DialContext(ctx, "tcp", addr)
}
