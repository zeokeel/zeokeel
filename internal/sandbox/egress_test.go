package sandbox

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/run"
)

// flushCollector 收集 EgressProxy 的 flush 回调记录。
type flushCollector struct {
	mu      sync.Mutex
	batches [][]EgressRecord
	errs    []error
	failN   int // 前 N 次 flush 返回错误
	calls   int
	ch      chan []EgressRecord
}

func newFlushCollector() *flushCollector {
	return &flushCollector{ch: make(chan []EgressRecord, 16)}
}

func (c *flushCollector) flush(_ context.Context, recs []EgressRecord) error {
	c.mu.Lock()
	c.calls++
	c.errs = append(c.errs, nil)
	fail := c.calls <= c.failN
	if !fail {
		c.batches = append(c.batches, recs)
	}
	c.mu.Unlock()
	if fail {
		return errors.New("模拟落库失败")
	}
	select {
	case c.ch <- recs:
	default:
	}
	return nil
}

func (c *flushCollector) all() []EgressRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []EgressRecord
	for _, b := range c.batches {
		out = append(out, b...)
	}
	return out
}

func startProxyServer(t *testing.T, p *EgressProxy) (net.Listener, context.CancelFunc) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	run.Go(ctx, "egress-test-serve", func(ctx context.Context) error {
		done <- p.ServeTask(ctx, "task-1", ln)
		return nil
	}, nil)
	t.Cleanup(func() {
		cancel()
		_ = ln.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	})
	return ln, cancel
}

func TestEgressAggregator(t *testing.T) {
	t.Parallel()
	a := newEgressAggregator(nil)
	t1 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Second)
	a.add("task-1", "example.com", 443, 100, 200, t1, t1)
	a.add("task-1", "example.com", 443, 50, 20, t2, t2)
	a.add("task-1", "other.com", 80, 7, 8, t2, t2)
	a.add("task-2", "example.com", 443, 1, 2, t1, t1)
	recs := a.drain()
	if len(recs) != 3 {
		t.Fatalf("drain 记录数 = %d，期望 3: %+v", len(recs), recs)
	}
	// 排序：task-1/example.com:443, task-1/other.com:80, task-2/example.com:443
	if recs[0].TaskID != "task-1" || recs[0].Host != "example.com" || recs[0].Port != 443 {
		t.Fatalf("排序/聚合异常: %+v", recs)
	}
	if recs[0].RequestCount != 2 || recs[0].BytesOut != 150 || recs[0].BytesIn != 220 {
		t.Fatalf("聚合计数异常: %+v", recs[0])
	}
	if !recs[0].FirstAt.Equal(t1) || !recs[0].LastAt.Equal(t2) {
		t.Fatalf("first/last 时间异常: %+v", recs[0])
	}
	if recs[1].Host != "other.com" || recs[1].Port != 80 || recs[2].TaskID != "task-2" {
		t.Fatalf("排序异常: %+v", recs)
	}
	if again := a.drain(); len(again) != 0 {
		t.Fatalf("drain 后应清空: %+v", again)
	}
	// 合并回缓冲（flush 失败重试）：计数与首末时间保持
	a.merge(recs[:1])
	a.add("task-1", "example.com", 443, 10, 0, t2.Add(time.Second), t2.Add(time.Second))
	merged := a.drain()
	if len(merged) != 1 || merged[0].RequestCount != 3 || merged[0].BytesOut != 160 || merged[0].BytesIn != 220 {
		t.Fatalf("merge 后聚合异常: %+v", merged)
	}
	if !merged[0].FirstAt.Equal(t1) || !merged[0].LastAt.Equal(t2.Add(time.Second)) {
		t.Fatalf("merge 后 first/last 异常: %+v", merged[0])
	}
}

func TestEgressProxyCONNECT(t *testing.T) {
	// 上游 echo TCP 服务
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	run.Go(context.Background(), "echo", func(ctx context.Context) error {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return nil
			}
			run.Go(ctx, "echo-conn", func(ctx context.Context) error { _, _ = io.Copy(c, c); _ = c.Close(); return nil }, nil)
		}
	}, nil)
	collector := newFlushCollector()
	p := NewEgressProxy(EgressOptions{Deny: testAllowLoopback(), Flush: collector.flush})
	proxyLn, _ := startProxyServer(t, p)
	proxyAddr := proxyLn.Addr().String()
	targetAddr := echoLn.Addr().String()
	host, portStr, _ := net.SplitHostPort(targetAddr)

	conn, err := net.DialTimeout("tcp", proxyAddr, 3*time.Second)
	if err != nil {
		t.Fatalf("连接代理失败: %v", err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", targetAddr, targetAddr)
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("读取 CONNECT 响应失败: %v", err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("CONNECT 状态码 = %d", resp.StatusCode)
	}
	payload := []byte("hello")
	if _, err := conn.Write(payload); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(br, got); err != nil {
		t.Fatalf("读取隧道回显失败: %v", err)
	}
	if string(got) != "hello" {
		t.Fatalf("回显内容 = %q", got)
	}
	_ = conn.Close()
	// 等待隧道 goroutine 完成计数后强制 flush
	deadline := time.Now().Add(3 * time.Second)
	var recs []EgressRecord
	for time.Now().Before(deadline) {
		if err := p.FlushNow(context.Background()); err != nil {
			t.Fatalf("FlushNow 失败: %v", err)
		}
		recs = collector.all()
		if len(recs) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(recs) != 1 {
		t.Fatalf("应记录 1 条出网记录，实际 %d: %+v", len(recs), recs)
	}
	r := recs[0]
	if r.TaskID != "task-1" || r.Host != host || r.Port != mustAtoi(t, portStr) {
		t.Fatalf("记录目标异常: %+v（期望 %s:%s）", r, host, portStr)
	}
	if r.RequestCount != 1 || r.BytesOut != 5 || r.BytesIn != 5 {
		t.Fatalf("CONNECT 计数异常: %+v", r)
	}
	if r.FirstAt.IsZero() || r.LastAt.Before(r.FirstAt) {
		t.Fatalf("时间异常: %+v", r)
	}
}

func TestEgressProxyPlainHTTP(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 代理不应改变路径/查询串，也不应把代理头传给上游
		if r.URL.Path != "/api/v1/echo" || r.URL.RawQuery != "x=1" {
			t.Errorf("上游收到路径异常: %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		if r.Header.Get("Proxy-Authorization") != "" || r.Header.Get("Proxy-Connection") != "" {
			t.Errorf("上游不应收到代理专用头: %v", r.Header)
		}
		w.Header().Set("X-Upstream", "yes")
		_, _ = w.Write([]byte("pong-body"))
	}))
	defer upstream.Close()
	u, _ := url.Parse(upstream.URL)
	host, portStr, _ := net.SplitHostPort(u.Host)

	collector := newFlushCollector()
	p := NewEgressProxy(EgressOptions{Deny: testAllowLoopback(), Flush: collector.flush})
	proxyLn, _ := startProxyServer(t, p)
	proxyURL, _ := url.Parse("http://" + proxyLn.Addr().String())
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true}, Timeout: 5 * time.Second}
	req, _ := http.NewRequest(http.MethodGet, upstream.URL+"/api/v1/echo?x=1", nil)
	req.Header.Set("Proxy-Authorization", "Basic secret")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("经代理请求失败: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "pong-body" || resp.Header.Get("X-Upstream") != "yes" {
		t.Fatalf("代理响应异常: status=%d body=%q headers=%v", resp.StatusCode, body, resp.Header)
	}
	if err := p.FlushNow(context.Background()); err != nil {
		t.Fatalf("FlushNow 失败: %v", err)
	}
	// 上游响应写完到代理记录落库之间是异步的；与 CONNECT 用例一致，轮询等待记录出现后再断言。
	var recs []EgressRecord
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := p.FlushNow(context.Background()); err != nil {
			t.Fatalf("FlushNow 失败: %v", err)
		}
		recs = collector.all()
		if len(recs) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(recs) != 1 {
		t.Fatalf("应记录 1 条出网记录，实际 %d: %+v", len(recs), recs)
	}
	r := recs[0]
	if r.TaskID != "task-1" || r.Host != host || r.Port != mustAtoi(t, portStr) || r.RequestCount != 1 {
		t.Fatalf("HTTP 代理记录异常: %+v", r)
	}
	if r.BytesOut <= 0 || r.BytesIn < int64(len("pong-body")) {
		t.Fatalf("HTTP 代理字节计数异常: %+v", r)
	}
}

func TestEgressProxyDialFailureRecorded(t *testing.T) {
	// 取一个已关闭的本地端口
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddr := ln.Addr().String()
	_ = ln.Close()
	host, portStr, _ := net.SplitHostPort(deadAddr)

	collector := newFlushCollector()
	p := NewEgressProxy(EgressOptions{Deny: testAllowLoopback(), Flush: collector.flush, DialContext: (&net.Dialer{Timeout: 500 * time.Millisecond}).DialContext})
	proxyLn, _ := startProxyServer(t, p)
	conn, err := net.DialTimeout("tcp", proxyLn.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", deadAddr, deadAddr)
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("目标不可达应返回 502，实际 %d", resp.StatusCode)
	}
	_ = conn.Close()
	// 等处理完成
	deadline := time.Now().Add(3 * time.Second)
	var recs []EgressRecord
	for time.Now().Before(deadline) {
		if err := p.FlushNow(context.Background()); err != nil {
			t.Fatal(err)
		}
		recs = collector.all()
		if len(recs) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(recs) != 1 || recs[0].Host != host || recs[0].Port != mustAtoi(t, portStr) || recs[0].RequestCount != 1 || recs[0].BytesOut != 0 || recs[0].BytesIn != 0 {
		t.Fatalf("失败连接也应记录目标与请求数: %+v", recs)
	}
}

func TestEgressProxyFlushRetryDoesNotLoseRecords(t *testing.T) {
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	run.Go(context.Background(), "echo", func(ctx context.Context) error {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return nil
			}
			run.Go(ctx, "echo-conn", func(ctx context.Context) error { _, _ = io.Copy(c, c); _ = c.Close(); return nil }, nil)
		}
	}, nil)
	collector := newFlushCollector()
	collector.failN = 1
	p := NewEgressProxy(EgressOptions{Deny: testAllowLoopback(), Flush: collector.flush})
	proxyLn, _ := startProxyServer(t, p)
	target := echoLn.Addr().String()
	conn, err := net.DialTimeout("tcp", proxyLn.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	br := bufio.NewReader(conn)
	if resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect}); err != nil || resp.StatusCode != 200 {
		t.Fatalf("CONNECT 失败: resp=%v err=%v", resp, err)
	}
	_, _ = conn.Write([]byte("abc"))
	_, _ = io.ReadFull(br, make([]byte, 3))
	_ = conn.Close()
	deadline := time.Now().Add(3 * time.Second)
	var err1 error
	for time.Now().Before(deadline) {
		err1 = p.FlushNow(context.Background())
		if err1 != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err1 == nil {
		t.Fatal("第一次 flush 应返回模拟错误")
	}
	if len(collector.all()) != 0 {
		t.Fatalf("失败批次不应计入成功记录")
	}
	if err := p.FlushNow(context.Background()); err != nil {
		t.Fatalf("重试 flush 失败: %v", err)
	}
	recs := collector.all()
	if len(recs) != 1 || recs[0].BytesOut != 3 || recs[0].BytesIn != 3 || recs[0].RequestCount != 1 {
		t.Fatalf("重试后记录丢失或错误: %+v", recs)
	}
}

func TestEgressProxyRunPeriodicFlush(t *testing.T) {
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	run.Go(context.Background(), "echo", func(ctx context.Context) error {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return nil
			}
			run.Go(ctx, "echo-conn", func(ctx context.Context) error { _, _ = io.Copy(c, c); _ = c.Close(); return nil }, nil)
		}
	}, nil)
	collector := newFlushCollector()
	p := NewEgressProxy(EgressOptions{Deny: testAllowLoopback(), Flush: collector.flush, FlushInterval: 30 * time.Millisecond})
	proxyLn, _ := startProxyServer(t, p)
	runCtx, cancelRun := context.WithCancel(context.Background())
	defer cancelRun()
	runDone := make(chan error, 1)
	run.Go(context.Background(), "egress-run", func(ctx context.Context) error { runDone <- p.Run(runCtx); return nil }, nil)
	target := echoLn.Addr().String()
	conn, err := net.DialTimeout("tcp", proxyLn.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	br := bufio.NewReader(conn)
	if resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect}); err != nil || resp.StatusCode != 200 {
		t.Fatalf("CONNECT 失败: resp=%v err=%v", resp, err)
	}
	_, _ = conn.Write([]byte("xy"))
	_, _ = io.ReadFull(br, make([]byte, 2))
	_ = conn.Close()
	select {
	case recs := <-collector.ch:
		if len(recs) != 1 || recs[0].BytesOut != 2 || recs[0].BytesIn != 2 {
			t.Fatalf("周期 flush 记录异常: %+v", recs)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("周期 flush 未在 3 秒内发生")
	}
	// 取消后 Run 应做最后一次 flush 并正常返回
	cancelRun()
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Run 返回错误: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run 未在 ctx 取消后退出")
	}
}

func TestEgressProxyRejectsMalformed(t *testing.T) {
	collector := newFlushCollector()
	p := NewEgressProxy(EgressOptions{Deny: testAllowLoopback(), Flush: collector.flush})
	proxyLn, _ := startProxyServer(t, p)
	conn, err := net.DialTimeout("tcp", proxyLn.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = conn.Write([]byte("CONNECT no-port HTTP/1.1\r\nHost: no-port\r\n\r\n"))
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err == nil && resp.StatusCode == 200 {
		t.Fatalf("缺少端口的 CONNECT 不应成功")
	}
	_ = p.FlushNow(context.Background())
	if recs := collector.all(); len(recs) != 0 {
		t.Fatalf("非法请求不应产生流量记录: %+v", recs)
	}
	_ = strings.Builder{}
}

func mustAtoi(t *testing.T, s string) int {
	t.Helper()
	var n int
	if _, err := fmt.Sscanf(s, "%d", &n); err != nil {
		t.Fatalf("解析端口 %q 失败: %v", s, err)
	}
	return n
}

// 请求体超限：代理返回 413，不把无限 body 转发给上游。
func TestEgressProxyPlainHTTPBodyLimit(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = w.Write([]byte("ok"))
	}))
	defer upstream.Close()
	collector := newFlushCollector()
	p := NewEgressProxy(EgressOptions{Deny: testAllowLoopback(), Flush: collector.flush, MaxRequestBody: 8, RequestTimeout: 2 * time.Second})
	proxyLn, _ := startProxyServer(t, p)
	proxyURL, _ := url.Parse("http://" + proxyLn.Addr().String())
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true}, Timeout: 5 * time.Second}
	req, _ := http.NewRequest(http.MethodPost, upstream.URL+"/upload", strings.NewReader(strings.Repeat("x", 64)))
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("超限请求体应返回 413，实际 %d", resp.StatusCode)
	}
}

// 响应体超限：代理截断并关闭连接，不无限转发。
func TestEgressProxyPlainHTTPResponseLimit(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(strings.Repeat("y", 128)))
	}))
	defer upstream.Close()
	collector := newFlushCollector()
	p := NewEgressProxy(EgressOptions{Deny: testAllowLoopback(), Flush: collector.flush, MaxResponseBody: 8, RequestTimeout: 2 * time.Second})
	proxyLn, _ := startProxyServer(t, p)
	proxyURL, _ := url.Parse("http://" + proxyLn.Addr().String())
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true}, Timeout: 5 * time.Second}
	req, _ := http.NewRequest(http.MethodGet, upstream.URL+"/big", nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusBadGateway {
		if !strings.Contains(string(body), "上限") {
			t.Fatalf("超限响应应返回 502 上限提示: %q", body)
		}
	} else if len(body) > 9 {
		t.Fatalf("响应体应被限制在 9 字节内，实际 %d（status=%d）", len(body), resp.StatusCode)
	}
}

// 上游先回 100 Continue 再回 200：代理丢弃 1xx，正确转发最终响应。
func TestEgressProxyPlainHTTPInterimResponse(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run.Go(ctx, "raw-upstream", func(ctx context.Context) error {
		c, err := ln.Accept()
		if err != nil {
			return nil
		}
		defer c.Close()
		br := bufio.NewReader(c)
		if _, err := http.ReadRequest(br); err != nil {
			return nil
		}
		_, _ = io.WriteString(c, "HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok")
		return nil
	}, nil)
	collector := newFlushCollector()
	p := NewEgressProxy(EgressOptions{Deny: testAllowLoopback(), Flush: collector.flush, RequestTimeout: 2 * time.Second})
	proxyLn, _ := startProxyServer(t, p)
	proxyURL, _ := url.Parse("http://" + proxyLn.Addr().String())
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true}, Timeout: 5 * time.Second}
	req, _ := http.NewRequest(http.MethodGet, "http://"+ln.Addr().String()+"/x", nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "ok" {
		t.Fatalf("1xx 后应转发最终响应: status=%d body=%q", resp.StatusCode, body)
	}
}

// 慢速请求体：服务器读超时生效，代理在 RequestTimeout 内结束并拒绝，不永久占用 goroutine/连接。
func TestEgressProxyPlainHTTPSlowBodyTimeout(t *testing.T) {
	collector := newFlushCollector()
	p := NewEgressProxy(EgressOptions{Deny: testAllowLoopback(), Flush: collector.flush, RequestTimeout: 250 * time.Millisecond})
	proxyLn, _ := startProxyServer(t, p)
	conn, err := net.DialTimeout("tcp", proxyLn.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = io.WriteString(conn, "POST http://127.0.0.1:1/upload HTTP/1.1\r\nHost: 127.0.0.1:1\r\nContent-Length: 100\r\n\r\nx")
	start := time.Now()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _ = io.ReadAll(conn)
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("慢速请求体应被超时中断，实际等待 %v", elapsed)
	}
}

// FlushTask 只取指定任务的聚合，不提前落库/截断其它任务进行中的窗口（审计 high）。
func TestEgressFlushTaskIsolation(t *testing.T) {
	collector := newFlushCollector()
	p := NewEgressProxy(EgressOptions{Deny: testAllowLoopback(), Flush: collector.flush, Now: func() time.Time { return time.Unix(1000, 0) }})
	p.agg.add("task-a", "a.example.com", 443, 10, 20, time.Unix(1000, 0), time.Unix(1001, 0))
	p.agg.add("task-b", "b.example.com", 443, 30, 40, time.Unix(1000, 0), time.Unix(1002, 0))
	// 既有 a 又有 b；FlushTask(a) 只落 a。
	if err := p.FlushTask(context.Background(), "task-a"); err != nil {
		t.Fatalf("FlushTask(a): %v", err)
	}
	recs := collector.all()
	if len(recs) != 1 || recs[0].TaskID != "task-a" || recs[0].BytesOut != 10 || recs[0].BytesIn != 20 {
		t.Fatalf("FlushTask 应只落 task-a: %+v", recs)
	}
	// b 仍在缓冲；FlushNow 才落 b。
	if err := p.FlushNow(context.Background()); err != nil {
		t.Fatalf("FlushNow: %v", err)
	}
	recs = collector.all()
	if len(recs) != 2 || recs[1].TaskID != "task-b" || recs[1].BytesOut != 30 || recs[1].BytesIn != 40 {
		t.Fatalf("FlushNow 应落 task-b: %+v", recs)
	}
}

// 明文 HTTP 大文件/慢速下载（评审 #6）：默认不设响应体上限、不设总时长，只要持续有数据就一直转发；
// RequestTimeout 只约束「等响应头」与「单次读写空闲」。
func TestEgressProxyPlainHTTPLargeAndSlowDownload(t *testing.T) {
	const big = 65 << 20 // 大于旧的 64MiB 上限
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fl := w.(http.Flusher)
		if r.URL.Path == "/slow" {
			for i := 0; i < 8; i++ { // 共约 800ms，大于 RequestTimeout，但每次空闲 100ms
				_, _ = w.Write([]byte(strings.Repeat("s", 10)))
				fl.Flush()
				time.Sleep(100 * time.Millisecond)
			}
			return
		}
		chunk := []byte(strings.Repeat("b", 1<<20))
		for i := 0; i < big>>20; i++ {
			_, _ = w.Write(chunk)
		}
	}))
	defer upstream.Close()
	collector := newFlushCollector()
	p := NewEgressProxy(EgressOptions{Deny: testAllowLoopback(), Flush: collector.flush, RequestTimeout: 400 * time.Millisecond})
	proxyLn, _ := startProxyServer(t, p)
	proxyURL, _ := url.Parse("http://" + proxyLn.Addr().String())
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true}, Timeout: 30 * time.Second}
	for path, want := range map[string]int64{"/big": big, "/slow": 80} {
		resp, err := client.Get(upstream.URL + path)
		if err != nil {
			t.Fatalf("%s: 请求失败: %v", path, err)
		}
		n, rerr := io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != 200 || n != want || rerr != nil {
			t.Fatalf("%s: 应完整转发 %d 字节，实际 status=%d n=%d err=%v", path, want, resp.StatusCode, n, rerr)
		}
	}
}

// testAllowLoopback 返回不拦截任何目标的策略：本文件用例把本机回显/HTTP 服务当作"外网"上游。
// 生产拦截见 egress_guard_test.go（默认策略拒绝环回）。
func testAllowLoopback() *EgressDenyPolicy { return &EgressDenyPolicy{} }

// 按任务的访问计数（ADR-241）：每次经代理访问计一次（含被拦截的尝试），不随 flush 清零，任务之间互不影响。
func TestEgressProxyTaskActivity(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer upstream.Close()

	p := NewEgressProxy(EgressOptions{Deny: testAllowLoopback(), Flush: newFlushCollector().flush})
	if got := p.TaskActivity("task-1"); got != 0 {
		t.Fatalf("尚未访问时计数应为 0，got %d", got)
	}
	proxyLn, _ := startProxyServer(t, p)
	proxyURL, _ := url.Parse("http://" + proxyLn.Addr().String())
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true}, Timeout: 5 * time.Second}
	resp, err := client.Get(upstream.URL + "/a")
	if err != nil {
		t.Fatalf("经代理请求失败: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if got := p.TaskActivity("task-1"); got != 1 {
		t.Fatalf("一次访问后计数应为 1，got %d", got)
	}
	if err := p.FlushNow(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := p.TaskActivity("task-1"); got != 1 {
		t.Fatalf("flush 不应清零计数，got %d", got)
	}
	if got := p.TaskActivity("task-2"); got != 0 {
		t.Fatalf("其它任务计数应为 0，got %d", got)
	}

	// 被拦截的访问（默认策略拒绝环回）也计入：访问过代理即视为尝试出网。
	denyP := NewEgressProxy(EgressOptions{Flush: newFlushCollector().flush})
	denyLn, _ := startProxyServer(t, denyP)
	denyURL, _ := url.Parse("http://" + denyLn.Addr().String())
	dc := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(denyURL), DisableKeepAlives: true}, Timeout: 5 * time.Second}
	if resp, err := dc.Get(upstream.URL + "/b"); err == nil {
		_ = resp.Body.Close()
	}
	if got := denyP.TaskActivity("task-1"); got != 1 {
		t.Fatalf("被拦截的访问也应计数，got %d", got)
	}
}

// TestEgressServeTaskWaitsInFlightRecords：任务终态停止代理时（ctx 取消），ServeTask 必须中断在途请求并等它们把
// 流量记录写入聚合后才返回——否则紧随其后的终态 flush 会漏掉最后一次请求（runtime 端到端用例偶发少一行）。
func TestEgressServeTaskWaitsInFlightRecords(t *testing.T) {
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		_, _ = w.Write([]byte("head"))
		w.(http.Flusher).Flush()
		<-release // 上游迟迟不结束响应体
	}))
	defer upstream.Close()
	defer close(release)

	collector := newFlushCollector()
	p := NewEgressProxy(EgressOptions{Deny: testAllowLoopback(), Flush: collector.flush, RequestTimeout: time.Minute})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	run.Go(ctx, "egress-test-serve", func(ctx context.Context) error {
		done <- p.ServeTask(ctx, "task-1", ln)
		return nil
	}, nil)

	proxyURL, _ := url.Parse("http://" + ln.Addr().String())
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true}}
	resp, err := client.Get(upstream.URL + "/slow")
	if err != nil {
		t.Fatalf("经代理请求失败: %v", err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 4)
	if _, err := io.ReadFull(resp.Body, buf); err != nil {
		t.Fatalf("读取响应头部字节失败: %v", err)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ctx 取消后 ServeTask 应在在途请求中断后及时返回")
	}
	if err := p.FlushTask(context.Background(), "task-1"); err != nil {
		t.Fatalf("FlushTask 失败: %v", err)
	}
	recs := collector.all()
	if len(recs) != 1 || recs[0].RequestCount != 1 || recs[0].BytesIn < 4 {
		t.Fatalf("ServeTask 返回时在途请求的记录应已进入聚合，实际 %+v", recs)
	}
}
