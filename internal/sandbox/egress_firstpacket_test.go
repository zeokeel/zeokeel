package sandbox

import (
	"context"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/run"
)

// 审计第七轮：透明代理在 accept 前已到达的首包（如 TLS ClientHello/HTTP 请求）不能丢失。
// 这里让 DialContext 延迟 80ms 再拨号（客户端数据先进入接收缓冲），验证隧道建立后首包仍被完整转发并收到回显。
func TestEgressProxyTransparentPreservesEarlyPayload(t *testing.T) {
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run.Go(ctx, "echo-early", func(ctx context.Context) error {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return nil
			}
			run.Go(ctx, "echo-early-conn", func(ctx context.Context) error {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				buf := make([]byte, 256)
				n, err := c.Read(buf)
				if err != nil && n == 0 {
					return nil
				}
				_, _ = c.Write([]byte("echo:" + string(buf[:n])))
				return nil
			}, nil)
		}
	}, nil)
	echoAddr := echoLn.Addr().String()

	var mu sync.Mutex
	var got []byte
	proxy := NewEgressProxy(EgressOptions{
		FlushInterval: time.Hour,
		Flush:         func(context.Context, []EgressRecord) error { return nil },
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			// 模拟慢拨号：客户端数据在 accept 前/后立即写入并停留在内核接收缓冲。
			select {
			case <-time.After(80 * time.Millisecond):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return net.DialTimeout("tcp", echoAddr, 2*time.Second)
		},
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	run.Go(ctx, "transparent-early", func(ctx context.Context) error {
		_ = proxy.serveTaskTransparent(ctx, "task-early", ln, func(*net.TCPConn) (string, int, error) {
			return "203.0.113.9", 443, nil
		})
		return nil
	}, nil)

	c, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("连接透明代理失败: %v", err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(4 * time.Second))
	payload := "early-payload-0123456789"
	if _, err := c.Write([]byte(payload)); err != nil {
		t.Fatalf("写入首包失败: %v", err)
	}
	out, err := io.ReadAll(c)
	if err != nil && len(out) == 0 {
		t.Fatalf("读取回显失败: %v", err)
	}
	mu.Lock()
	got = out
	mu.Unlock()
	if string(got) != "echo:"+payload {
		t.Fatalf("首包丢失或被截断: got=%q want=%q", string(got), "echo:"+payload)
	}
}
