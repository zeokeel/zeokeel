package httpx

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// ClientIP 返回请求的客户端 IP，规则见规格第 15.1.2 节（trusted_proxies）：
//
//  1. 从 r.RemoteAddr 解析 TCP 对端地址（兼容 host:port 与裸 IP）；
//  2. 对端不属于 trusted 时直接返回对端，忽略 X-Forwarded-For（防止客户端伪造）；
//  3. 对端属于 trusted 时，按出现顺序展开全部 X-Forwarded-For 头（含逗号分隔的跳），
//     从右往左返回第一个不属于 trusted 的地址；
//  4. 若所有跳都属于 trusted，返回最左侧的 hops[0]；没有 X-Forwarded-For 时返回对端；
//  5. X-Forwarded-For 中任一地址解析失败时回退到对端地址。
//
// 返回的地址都经过 Unmap（IPv4-mapped IPv6 归一为 IPv4）。对端地址无法解析时返回零值
// netip.Addr{}（IsValid() 为 false），调用方应视为未知来源：不参与 IP 限流、不写 IP 字段。
func ClientIP(r *http.Request, trusted []netip.Prefix) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	peer = peer.Unmap()
	if !isTrusted(peer, trusted) {
		return peer
	}
	var hops []netip.Addr
	for _, v := range r.Header.Values("X-Forwarded-For") {
		for _, part := range strings.Split(v, ",") {
			a, err := netip.ParseAddr(strings.TrimSpace(part))
			if err != nil {
				return peer
			}
			hops = append(hops, a.Unmap())
		}
	}
	if len(hops) == 0 {
		return peer
	}
	for i := len(hops) - 1; i >= 0; i-- {
		if !isTrusted(hops[i], trusted) {
			return hops[i]
		}
	}
	return hops[0]
}

// isTrusted 判断地址是否属于任一可信代理前缀。
func isTrusted(a netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}
