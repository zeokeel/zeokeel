package httpx

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

// 请求自身的 origin（任意访问地址，ADR-521）：协议只在对端是可信代理时取 X-Forwarded-Proto，主机取 X-Forwarded-Host 或 Host。
func TestRequestOrigin(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("172.16.0.0/12")}
	cases := []struct {
		name, remote, host, proto, fwdHost string
		tls                                bool
		want                               string
		secure                             bool
	}{
		{"直连 http", "192.168.1.9:5000", "192.168.1.20", "", "", false, "http://192.168.1.20", false},
		{"直连 https", "192.168.1.9:5000", "zk.example.com", "", "", true, "https://zk.example.com", true},
		{"去掉默认端口", "192.168.1.9:5000", "zk.example.com:443", "", "", true, "https://zk.example.com", true},
		{"保留非默认端口、主机小写", "192.168.1.9:5000", "ZK.Example.com:8443", "", "", true, "https://zk.example.com:8443", true},
		{"可信代理的协议与主机", "172.18.0.3:4000", "zeokeel:8080", "https", "box.tail1234.ts.net", false, "https://box.tail1234.ts.net", true},
		{"可信代理多级协议取第一个", "172.18.0.3:4000", "nas.lan", "https, http", "", false, "https://nas.lan", true},
		{"不可信对端的转发头被忽略", "203.0.113.7:4000", "nas.lan", "https", "evil.example", false, "http://nas.lan", false},
		{"localhost 的 http 视为安全上下文", "127.0.0.1:4000", "localhost", "", "", false, "http://localhost", true},
		{"127.0.0.1 的 http 视为安全上下文", "127.0.0.1:4000", "127.0.0.1:8080", "", "", false, "http://127.0.0.1:8080", true},
		{"IPv6 主机", "192.168.1.9:5000", "[fd00::5]:80", "", "", false, "http://[fd00::5]", false},
		{"非法协议回退", "172.18.0.3:4000", "nas.lan", "gopher", "", false, "http://nas.lan", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "http://placeholder/api/call", nil)
			r.RemoteAddr = c.remote
			r.Host = c.host
			if c.proto != "" {
				r.Header.Set("X-Forwarded-Proto", c.proto)
			}
			if c.fwdHost != "" {
				r.Header.Set("X-Forwarded-Host", c.fwdHost)
			}
			if c.tls {
				r.TLS = &tls.ConnectionState{}
			}
			got, secure := RequestOrigin(r, trusted)
			if got != c.want || secure != c.secure {
				t.Fatalf("RequestOrigin = %q, %v；期望 %q, %v", got, secure, c.want, c.secure)
			}
		})
	}
	r := httptest.NewRequest("GET", "http://x/", nil)
	r.Host = "bad host"
	if got, _ := RequestOrigin(r, nil); got != "" {
		t.Fatalf("非法主机应返回空: %q", got)
	}
}

func TestSameOrigin(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("172.16.0.0/12")}
	mk := func(host, origin string) *http.Request {
		r := httptest.NewRequest("POST", "http://x/", nil)
		r.RemoteAddr, r.Host = "172.18.0.3:1", host
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		return r
	}
	ok := []struct{ host, origin string }{
		{"nas.lan", "http://localhost"},      // 站点 origin
		{"nas.lan", "http://nas.lan"},        // 请求自身
		{"box.ts.net", "https://box.ts.net"}, // 前置 TLS 代理没有传 X-Forwarded-Proto：同主机的 https 视为同源
		{"nas.lan:8080", "https://nas.lan:8080"},
	}
	for _, c := range ok {
		if !SameOrigin(mk(c.host, c.origin), "http://localhost", trusted) {
			t.Errorf("应同源：Host=%s Origin=%s", c.host, c.origin)
		}
	}
	bad := []struct{ host, origin string }{
		{"nas.lan", ""},
		{"nas.lan", "null"},
		{"nas.lan", "http://evil.example"},
		{"nas.lan", "http://nas.lan:8080"},
		{"nas.lan:8080", "https://nas.lan"},
	}
	for _, c := range bad {
		if SameOrigin(mk(c.host, c.origin), "http://localhost", trusted) {
			t.Errorf("应拒绝：Host=%s Origin=%q", c.host, c.origin)
		}
	}
	// 已知是 https 时不接受 http 的 Origin（降级方向）
	r := mk("box.ts.net", "http://box.ts.net")
	r.Header.Set("X-Forwarded-Proto", "https")
	if SameOrigin(r, "http://localhost", trusted) {
		t.Error("https 请求不接受 http Origin")
	}
}
