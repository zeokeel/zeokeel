package httpx

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/run"
)

type readResult struct {
	n    int
	err  error
	took time.Duration
}

// bodyServer 启动带 BodyReadTimeout 的测试服务：处理器读完请求体，把结果送到返回的通道。
func bodyServer(t *testing.T, idle, total time.Duration) (string, <-chan readResult) {
	t.Helper()
	ch := make(chan readResult, 1)
	h := BodyReadTimeout(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		b, err := io.ReadAll(r.Body)
		ch <- readResult{n: len(b), err: err, took: time.Since(start)}
	}), func(*http.Request) (time.Duration, time.Duration) { return idle, total })
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String(), ch
}

// trickle 发出声明 n 字节请求体的请求，每隔 every 发 1 字节，共发 send 字节后停住（不关闭连接）。
func trickle(t *testing.T, addr string, n, send int, every time.Duration) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	fmt.Fprintf(c, "POST /x HTTP/1.1\r\nHost: x\r\nContent-Length: %d\r\n\r\n", n)
	run.Go(context.Background(), "slow-client", func(context.Context) error { // 模拟慢客户端
		for i := 0; i < send; i++ {
			time.Sleep(every)
			if _, err := c.Write([]byte("a")); err != nil {
				return nil
			}
		}
		return nil
	}, func(_ string, err error) { t.Error(err) })
	return c
}

func wait(t *testing.T, ch <-chan readResult) readResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("读取请求体挂住，未按读超时返回")
	}
	return readResult{}
}

func TestBodyReadTimeoutStalledClient(t *testing.T) {
	addr, ch := bodyServer(t, 200*time.Millisecond, 0)
	trickle(t, addr, 100, 3, 10*time.Millisecond)
	r := wait(t, ch)
	if r.err == nil {
		t.Fatalf("请求体停止发送后读取应超时失败，读到 %d 字节", r.n)
	}
}

func TestBodyReadTimeoutTotalCap(t *testing.T) {
	addr, ch := bodyServer(t, time.Second, 300*time.Millisecond)
	trickle(t, addr, 100, 100, 50*time.Millisecond)
	r := wait(t, ch)
	if r.err == nil {
		t.Fatal("超过总时长仍在读请求体时应失败")
	}
	if r.took > 2*time.Second {
		t.Fatalf("总时长上限未生效：耗时 %v", r.took)
	}
}

// 上传路由只限空闲：持续有数据时总时长超过空闲超时也能读完。
func TestBodyReadTimeoutIdleOnlyAllowsSlowSteadyUpload(t *testing.T) {
	addr, ch := bodyServer(t, 300*time.Millisecond, 0)
	trickle(t, addr, 12, 12, 100*time.Millisecond)
	r := wait(t, ch)
	if r.err != nil || r.n != 12 {
		t.Fatalf("持续上传应成功：n=%d err=%v", r.n, r.err)
	}
}

// 没有请求体的长请求（下载、流式、WebSocket 升级前）不受影响：请求上下文不会被读超时取消。
func TestBodyReadTimeoutNoBodyKeepsContext(t *testing.T) {
	testContextSurvives(t, "GET /x HTTP/1.1\r\nHost: x\r\n\r\n")
}

// 请求体读完后处理器继续长时间运行（如 SSE）：读截止时间不得取消请求上下文。
func TestBodyReadTimeoutAfterBodyKeepsContext(t *testing.T) {
	testContextSurvives(t, "POST /x HTTP/1.1\r\nHost: x\r\nContent-Length: 2\r\n\r\n{}")
}

func testContextSurvives(t *testing.T, raw string) {
	t.Helper()
	errc := make(chan error, 1)
	h := BodyReadTimeout(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		time.Sleep(400 * time.Millisecond)
		errc <- r.Context().Err()
		_, _ = io.WriteString(w, "ok")
	}), func(*http.Request) (time.Duration, time.Duration) {
		return 100 * time.Millisecond, 150 * time.Millisecond
	})
	srv := httptest.NewServer(h)
	defer srv.Close()
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = io.WriteString(c, raw)
	select {
	case err := <-errc:
		if err != nil {
			t.Fatalf("请求上下文被取消: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("处理器未结束")
	}
	line, _ := bufio.NewReader(c).ReadString('\n')
	if !strings.Contains(line, "200") {
		t.Fatalf("响应 %q", line)
	}
}

// CopyWithWriteIdle：客户端不读数据时在空闲写超时内返回错误；正常读取时完整写出。
func TestCopyWithWriteIdleSlowClient(t *testing.T) {
	errc := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := CopyWithWriteIdle(w, io.LimitReader(zeros{}, 1<<30), 200*time.Millisecond)
		errc <- err
	}))
	defer srv.Close()
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprintf(c, "GET /x HTTP/1.1\r\nHost: x\r\n\r\n")
	select {
	case err := <-errc:
		if err == nil {
			t.Fatal("慢客户端时应返回写超时错误")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("下载写出在慢客户端上挂住")
	}
}

func TestCopyWithWriteIdleNormal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = CopyWithWriteIdle(w, strings.NewReader(strings.Repeat("z", 100<<10)), time.Second)
	}))
	defer srv.Close()
	resp, err := srv.Client().Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if len(b) != 100<<10 {
		t.Fatalf("写出 %d 字节", len(b))
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// WriteIdle：包装后交给 http.ServeContent / zip 等写出方，客户端不读数据时在空闲写超时内返回错误（ADR-481）。
func TestWriteIdleServeContentSlowClient(t *testing.T) {
	errc := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ww := WriteIdle(w, 200*time.Millisecond)
		_, err := io.Copy(ww, io.LimitReader(zeros{}, 1<<30))
		errc <- err
	}))
	defer srv.Close()
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprintf(c, "GET /x HTTP/1.1\r\nHost: x\r\n\r\n")
	select {
	case err := <-errc:
		if err == nil {
			t.Fatal("慢客户端时应返回写超时错误")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("下载写出在慢客户端上挂住")
	}
}

func TestWriteIdleNormalAndUnwrap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ww := WriteIdle(w, time.Second)
		if u, ok := ww.(interface{ Unwrap() http.ResponseWriter }); !ok || u.Unwrap() != w {
			t.Error("WriteIdle 应可 Unwrap 到原 ResponseWriter")
		}
		http.ServeContent(ww, r, "a.txt", time.Time{}, strings.NewReader(strings.Repeat("z", 100<<10)))
	}))
	defer srv.Close()
	resp, err := srv.Client().Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if len(b) != 100<<10 {
		t.Fatalf("写出 %d 字节", len(b))
	}
}
