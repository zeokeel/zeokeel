package sandbox

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/run"
)

// 出网目标拦截（ADR-187）：沙箱经出网代理访问宿主环回/链路本地/云元数据/平台自身/其它沙箱网关属于逃逸，必须拒绝；
// 其余内外网放开（ADR-027）。

// startLoopbackEcho 起一个宿主环回服务（模拟只绑 127.0.0.1 的平台数据库/管理端口）。
func startLoopbackEcho(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	run.Go(context.Background(), "loopback-secret", func(ctx context.Context) error {
		for {
			c, err := ln.Accept()
			if err != nil {
				return nil
			}
			_, _ = io.WriteString(c, "HOST-SECRET\n")
			_ = c.Close()
		}
	}, nil)
	return ln.Addr().String()
}

// PoC 回归：默认配置的代理收到 CONNECT 127.0.0.1:<port> 必须拒绝，且读不到宿主环回服务的内容。
func TestEgressProxyRejectsConnectToHostLoopback(t *testing.T) {
	secretAddr := startLoopbackEcho(t)
	p := NewEgressProxy(EgressOptions{Flush: newFlushCollector().flush})
	ln, _ := startProxyServer(t, p)

	c, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", secretAddr, secretAddr)
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("读取 CONNECT 响应失败: %v", err)
	}
	body, _ := io.ReadAll(br)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("CONNECT 宿主环回应被拒（403），实际 %d", resp.StatusCode)
	}
	if strings.Contains(string(body), "HOST-SECRET") {
		t.Fatalf("不应读到宿主环回服务内容")
	}
}

// 显式 HTTP 代理路径同样拒绝环回与元数据目标。
func TestEgressProxyRejectsHTTPToLoopbackAndMetadata(t *testing.T) {
	secretAddr := startLoopbackEcho(t)
	p := NewEgressProxy(EgressOptions{Flush: newFlushCollector().flush})
	ln, _ := startProxyServer(t, p)
	for _, target := range []string{
		"http://" + secretAddr + "/",
		"http://localhost:" + strings.Split(secretAddr, ":")[1] + "/",
		"http://169.254.169.254/latest/meta-data/",
		"http://[::1]:80/",
	} {
		c, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n", target)
		resp, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err != nil {
			_ = c.Close()
			t.Fatalf("%s: 读取响应失败: %v", target, err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = c.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s: 期望 403，实际 %d", target, resp.StatusCode)
		}
		if strings.Contains(string(b), "HOST-SECRET") {
			t.Errorf("%s: 读到了宿主环回内容", target)
		}
	}
}

// 默认策略的判定矩阵：环回/链路本地/元数据/组播/沙箱网段/宿主网卡/显式拒绝地址拒绝；客户内网与公网放行。
func TestEgressDenyPolicyMatrix(t *testing.T) {
	pol := DefaultEgressDenyPolicy()
	if err := pol.AddTargets("10.9.8.7:5432", "192.168.50.0/24"); err != nil {
		t.Fatal(err)
	}
	ifaceAddr := ""
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if pn, ok := a.(*net.IPNet); ok && !pn.IP.IsLoopback() && pn.IP.To4() != nil && !pn.IP.IsLinkLocalUnicast() {
				ifaceAddr = pn.IP.String()
				break
			}
		}
	}
	deny := []string{
		"127.0.0.1:5432", "127.8.9.1:80", "[::1]:80", "0.0.0.0:80", "[::]:22",
		"169.254.169.254:80", "169.254.10.1:443", "[fe80::1]:80", "[fd00:ec2::254]:80",
		"100.100.100.200:80", "192.0.0.192:80", "224.0.0.1:80",
		"10.200.3.1:20001", "10.200.0.2:443", // 其它沙箱网关
		"10.9.8.7:5432",      // 平台数据库（显式拒绝 ip:port）
		"192.168.50.17:8080", // 显式拒绝网段
		"[::ffff:127.0.0.1]:80",
	}
	if ifaceAddr != "" {
		deny = append(deny, net.JoinHostPort(ifaceAddr, "8080"))
	}
	for _, s := range deny {
		ap := netip.MustParseAddrPort(s)
		if !pol.Denied(ap.Addr(), int(ap.Port())) {
			t.Errorf("%s 应被拒绝", s)
		}
	}
	allow := []string{"10.9.8.7:443", "10.1.2.3:443", "172.16.5.4:80", "192.168.1.10:22", "8.8.8.8:53", "[2001:db8::1]:443"}
	for _, s := range allow {
		ap := netip.MustParseAddrPort(s)
		if pol.Denied(ap.Addr(), int(ap.Port())) {
			t.Errorf("%s 不应被拒绝（内网不设防，ADR-027）", s)
		}
	}
	if err := pol.AddTargets("not a target"); err == nil {
		t.Errorf("非法拒绝目标应报错")
	}
}

// 主机名目标：localhost 预拦截；其它主机名经默认拨号器解析后在连接前按实际 IP 判定（防 DNS 指向环回）。
func TestEgressGuardHostnameResolvedToLoopback(t *testing.T) {
	secretAddr := startLoopbackEcho(t)
	_, port, _ := net.SplitHostPort(secretAddr)
	p := NewEgressProxy(EgressOptions{Flush: newFlushCollector().flush})
	for _, host := range []string{"localhost", "LOCALHOST.", "api.localhost"} {
		if _, err := p.dial(context.Background(), host, net.JoinHostPort(host, port)); err == nil {
			t.Errorf("%s 应被拒绝", host)
		} else if !IsEgressDenied(err) {
			t.Errorf("%s 拒绝错误应可识别为 ErrEgressDenied: %v", host, err)
		}
	}
	// 解析到环回的普通主机名（用 hosts 无关的方式模拟：默认拨号器的 Control 钩子按实际连接地址判定）。
	d := guardedDialer(p.deny)
	if _, err := d.DialContext(context.Background(), "tcp", secretAddr); err == nil || !IsEgressDenied(err) {
		t.Errorf("默认拨号器应在连接前拒绝环回实际地址，err=%v", err)
	}
}

// 客户内网/公网目标放行：注入拨号器记录实际拨号地址。
func TestEgressGuardAllowsIntranet(t *testing.T) {
	var mu sync.Mutex
	var dialed []string
	p := NewEgressProxy(EgressOptions{
		Flush: newFlushCollector().flush,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			mu.Lock()
			dialed = append(dialed, addr)
			mu.Unlock()
			return nil, fmt.Errorf("测试拨号器不真正连接")
		},
	})
	for _, addr := range []string{"10.1.2.3:443", "git.corp.example:22"} {
		host, _, _ := net.SplitHostPort(addr)
		if _, err := p.dial(context.Background(), host, addr); IsEgressDenied(err) {
			t.Errorf("%s 不应被拒绝: %v", addr, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(dialed) != 2 {
		t.Fatalf("内网目标应交给拨号器，实际 %v", dialed)
	}
}

// 透明路径：恢复出的原始目标为宿主网卡地址/其它沙箱网关时拒绝且不记录（防串账）。
func TestEgressTransparentRejectsOtherSandboxGateway(t *testing.T) {
	collector := newFlushCollector()
	p := NewEgressProxy(EgressOptions{Flush: collector.flush,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			t.Errorf("不应拨号被拒目标 %s", addr)
			return nil, fmt.Errorf("x")
		}})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	run.Go(ctx, "transparent-test", func(ctx context.Context) error {
		defer close(done)
		return p.serveTaskTransparent(ctx, "task-a", ln, func(*net.TCPConn) (string, int, error) { return "10.200.0.6", 20002, nil })
	}, nil)
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, rerr := c.Read(make([]byte, 1))
	_ = c.Close()
	if rerr == nil {
		t.Fatalf("被拒连接应被关闭")
	}
	cancel()
	<-done
	_ = p.FlushNow(context.Background())
	if recs := collector.all(); len(recs) != 0 {
		t.Fatalf("被拒目标不应记录到任何任务: %+v", recs)
	}
}
