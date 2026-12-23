package httpx

import (
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

// RequestOrigin 返回浏览器访问本站所用的 origin（scheme://host[:非默认端口]，小写）与它是否为安全上下文（ADR-521）。
// 站点可以经任意地址访问（域名、内网 IP、内网主机名、Tailscale 等前置代理），同源校验除 server.public_url 外
// 也接受请求自身的 origin：
//
//   - 协议：对端属于 trusted 且带 X-Forwarded-Proto 时取其第一个值（只认 http / https），否则按本连接是否 TLS；
//   - 主机：对端属于 trusted 且带 X-Forwarded-Host 时取其第一个值，否则取 Host；
//   - 安全上下文：https，或主机是 localhost / 回环地址（浏览器视为安全，可以设置 Secure 与 __Host- Cookie）。
//
// 主机不合法时返回 ""（调用方应拒绝）。不可信对端的转发头一律忽略，防止伪造协议或主机。
func RequestOrigin(r *http.Request, trusted []netip.Prefix) (origin string, secure bool) {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	host := r.Host
	if fromTrustedProxy(r, trusted) {
		if p := firstValue(r.Header.Get("X-Forwarded-Proto")); p == "http" || p == "https" {
			scheme = p
		}
		if h := firstValue(r.Header.Get("X-Forwarded-Host")); h != "" {
			host = h
		}
	}
	u, err := url.Parse(scheme + "://" + host)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	name := strings.ToLower(u.Hostname())
	if name == "" {
		return "", false
	}
	out := name
	if strings.Contains(name, ":") { // IPv6
		out = "[" + name + "]"
	}
	if p := u.Port(); p != "" && !(scheme == "https" && p == "443") && !(scheme == "http" && p == "80") {
		out += ":" + p
	}
	return scheme + "://" + out, scheme == "https" || isLoopbackHost(name)
}

func fromTrustedProxy(r *http.Request, trusted []netip.Prefix) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	return err == nil && isTrusted(peer.Unmap(), trusted)
}

func firstValue(v string) string {
	first, _, _ := strings.Cut(v, ",")
	return strings.ToLower(strings.TrimSpace(first))
}

func isLoopbackHost(name string) bool {
	if name == "localhost" || strings.HasSuffix(name, ".localhost") {
		return true
	}
	a, err := netip.ParseAddr(name)
	return err == nil && a.IsLoopback()
}

// SameOrigin 报告请求的 Origin 头是否等于站点 origin 或请求自身的 origin（RequestOrigin，ADR-521）。
// Host 由浏览器按地址栏填写，跨站页面无法让它等于自己的 Origin，所以 "Origin 等于请求自身" 仍是有效的同源校验。
// 没有 Origin 时为 false。
func SameOrigin(r *http.Request, siteOrigin string, trusted []netip.Prefix) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return false
	}
	if o == siteOrigin {
		return true
	}
	self, _ := RequestOrigin(r, trusted)
	if self == "" {
		return false
	}
	// 前置 TLS 代理（如 Tailscale serve）可能不带 X-Forwarded-Proto：同主机同端口的 https Origin 是同一站点的升级，接受；
	// 反方向（已知是 https 却收到 http Origin）不接受。
	return o == self || (strings.HasPrefix(self, "http://") && o == "https://"+strings.TrimPrefix(self, "http://"))
}
