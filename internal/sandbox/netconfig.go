package sandbox

import (
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// 会话网段与宿主代理端口池配置（runtime.egress.subnet / runtime.egress.port_range，ADR-249）。
//
// 默认 10.200.0.0/16 与 20000-29999。同一台机器上运行多个实例（试用 + 正式、或并行测试）时，每个实例必须用互不重叠的
// 网段与端口池：网关地址与代理监听端口在宿主网络命名空间里是共享的，重叠会出现 "address already in use" 或路由串线。

// DefaultNetSubnet 是默认会话网段。
var DefaultNetSubnet = netip.MustParsePrefix("10.200.0.0/16")

// NetworkConfig 是解析后的网段与端口池。
type NetworkConfig struct {
	Subnet  netip.Prefix
	PortMin int
	PortMax int
}

// Options 转为 NetworkAllocator 的配置（NameTag 由调用方另给）。
func (c NetworkConfig) Options(nameTag string) *NetworkOptions {
	return &NetworkOptions{Subnet: c.Subnet, PortMin: c.PortMin, PortMax: c.PortMax, NameTag: nameTag}
}

// validNetSubnet 校验会话网段：IPv4、前缀长度 16–24、写的是网络地址。
func validNetSubnet(p netip.Prefix) error {
	if !p.IsValid() {
		return fmt.Errorf("会话网段无效")
	}
	if !p.Addr().Is4() {
		return fmt.Errorf("会话网段必须是 IPv4 网段")
	}
	if p.Bits() < 16 || p.Bits() > 24 {
		return fmt.Errorf("会话网段前缀长度须在 16–24 之间（每个会话占一个 /30），当前为 /%d", p.Bits())
	}
	if p.Masked() != p {
		return fmt.Errorf("会话网段须写网络地址，例如 %s", p.Masked())
	}
	return nil
}

// ParseNetworkConfig 解析 runtime.egress.subnet 与 runtime.egress.port_range（空串取默认值）。
func ParseNetworkConfig(subnet, portRange string) (NetworkConfig, error) {
	c := NetworkConfig{Subnet: DefaultNetSubnet, PortMin: defaultNetPortMin, PortMax: defaultNetPortMax}
	if s := strings.TrimSpace(subnet); s != "" {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return c, fmt.Errorf("会话网段 %q 不是合法网段（例如 10.201.0.0/16）", s)
		}
		if err := validNetSubnet(p); err != nil {
			return c, err
		}
		c.Subnet = p
	}
	if r := strings.TrimSpace(portRange); r != "" {
		lo, hi, ok := strings.Cut(r, "-")
		a, err1 := strconv.Atoi(strings.TrimSpace(lo))
		b, err2 := strconv.Atoi(strings.TrimSpace(hi))
		if !ok || err1 != nil || err2 != nil || a < 1 || b > 65535 || b < a {
			return c, fmt.Errorf("端口池 %q 非法（写成 起始-结束，例如 31000-31999，范围 1–65535）", r)
		}
		if b-a+1 < 2 {
			return c, fmt.Errorf("端口池 %q 至少要有 2 个端口（每个会话占 2 个）", r)
		}
		c.PortMin, c.PortMax = a, b
	}
	return c, nil
}

// Subnet 返回分配器使用的会话网段。
func (a *NetworkAllocator) Subnet() netip.Prefix { return a.subnet }

// PortRange 返回分配器使用的端口池。
func (a *NetworkAllocator) PortRange() (int, int) { return a.portMin, a.portMax }

// DefaultEgressDenyPolicyFor 与 DefaultEgressDenyPolicy 相同，但沙箱网段取配置值（改了网段后原 10.200.0.0/16
// 可能是企业内网，不应再整段拒绝）。
func DefaultEgressDenyPolicyFor(subnet netip.Prefix) *EgressDenyPolicy {
	p := &EgressDenyPolicy{hostIface: true}
	for _, s := range defaultDenyPrefixes {
		p.prefixes = append(p.prefixes, netip.MustParsePrefix(s))
	}
	if validNetSubnet(subnet) != nil {
		subnet = DefaultNetSubnet
	}
	p.prefixes = append(p.prefixes, subnet)
	return p
}

// IfaceAddr 是宿主网卡上的一个地址（名称 + 带前缀的地址）。
type IfaceAddr struct {
	Name   string
	Prefix netip.Prefix
}

// NetConflict 是一项网段 / 端口冲突。Kind：
//   - subnet-foreign：非本平台网卡的地址与会话网段重叠（公司内网、docker 网桥等）——必须改网段；
//   - subnet-sandbox：有 zeokeel 会话网卡在用这个网段（本实例正在运行，或同机另一个实例用了同一网段）；
//   - port：端口池里的端口被其它程序监听——会话分配到这个端口时会启动失败；
//   - port-sandbox：端口在会话网段地址上被监听（本实例或同机另一实例的会话代理）。
type NetConflict struct {
	Kind string
	What string // 网卡名或 地址:端口
}

// CheckNetworkConflicts 检查会话网段与端口池是否与宿主现有网卡地址、监听端口冲突（纯函数，doctor 使用）。
// 结果按 Kind、What 排序。
func CheckNetworkConflicts(subnet netip.Prefix, portMin, portMax int, ifaces []IfaceAddr, listens []netip.AddrPort) []NetConflict {
	var out []NetConflict
	for _, ifa := range ifaces {
		pf := ifa.Prefix
		if !pf.IsValid() || !pf.Addr().Is4() {
			continue
		}
		if !subnet.Overlaps(pf.Masked()) && !subnet.Contains(pf.Addr()) {
			continue
		}
		kind := "subnet-foreign"
		if strings.HasPrefix(ifa.Name, "zeokeel-") {
			kind = "subnet-sandbox"
		}
		out = append(out, NetConflict{Kind: kind, What: ifa.Name})
	}
	for _, l := range listens {
		port := int(l.Port())
		if port < portMin || port > portMax {
			continue
		}
		kind := "port"
		if subnet.Contains(l.Addr().Unmap()) {
			kind = "port-sandbox"
		}
		out = append(out, NetConflict{Kind: kind, What: l.String()})
	}
	slices.SortFunc(out, func(a, b NetConflict) int {
		if c := strings.Compare(conflictOrder(a.Kind), conflictOrder(b.Kind)); c != 0 {
			return c
		}
		return strings.Compare(a.What, b.What)
	})
	return slices.Compact(out)
}

func conflictOrder(kind string) string {
	switch kind {
	case "subnet-foreign":
		return "0"
	case "subnet-sandbox":
		return "1"
	case "port":
		return "2"
	}
	return "3"
}

// HostIfaceAddrs 读取宿主（当前网络命名空间）全部网卡地址。
func HostIfaceAddrs() ([]IfaceAddr, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("读取网卡列表: %w", err)
	}
	var out []IfaceAddr
	for _, ifc := range ifs {
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok {
				if ip, ok := netip.AddrFromSlice(ipn.IP); ok {
					ones, _ := ipn.Mask.Size()
					out = append(out, IfaceAddr{Name: ifc.Name, Prefix: netip.PrefixFrom(ip.Unmap(), ones)})
				}
			}
		}
	}
	return out, nil
}

// ParseProcNetTCPListen 解析 /proc/net/tcp 内容，返回处于 LISTEN（0A）状态的 IPv4 地址:端口。
func ParseProcNetTCPListen(content string) []netip.AddrPort {
	var out []netip.AddrPort
	for _, line := range strings.Split(content, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 || f[3] != "0A" {
			continue
		}
		hexIP, hexPort, ok := strings.Cut(f[1], ":")
		if !ok || len(hexIP) != 8 {
			continue
		}
		v, err1 := strconv.ParseUint(hexIP, 16, 32)
		port, err2 := strconv.ParseUint(hexPort, 16, 16)
		if err1 != nil || err2 != nil {
			continue
		}
		// /proc/net/tcp 的 IPv4 地址按主机字节序（小端）打印
		ip := netip.AddrFrom4([4]byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)})
		out = append(out, netip.AddrPortFrom(ip, uint16(port)))
	}
	return out
}
