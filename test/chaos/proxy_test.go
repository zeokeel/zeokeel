package chaos

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	irun "github.com/zeokeel/zeokeel/internal/run"
)

// echoServer 启动一个回显服务器，返回其地址。
func echoServer(t *testing.T, prefix string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	irun.Go(context.Background(), "echo", func(context.Context) error {
		for {
			c, err := ln.Accept()
			if err != nil {
				return nil
			}
			irun.Go(context.Background(), "echo-conn", func(context.Context) error {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return nil
					}
					if _, err := io.WriteString(c, prefix+line); err != nil {
						return nil
					}
				}
			}, nil)
		}
	}, nil)
	return ln.Addr().String()
}

func roundTrip(c net.Conn, msg string) (string, error) {
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.WriteString(c, msg+"\n"); err != nil {
		return "", err
	}
	line, err := bufio.NewReader(c).ReadString('\n')
	return strings.TrimSuffix(line, "\n"), err
}

func startProxy(t *testing.T, target string) *Proxy {
	t.Helper()
	p, err := StartProxy("127.0.0.1:0", target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func TestProxyForwards(t *testing.T) {
	p := startProxy(t, echoServer(t, "a:"))
	c, err := net.Dial("tcp", p.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	got, err := roundTrip(c, "hello")
	if err != nil || got != "a:hello" {
		t.Fatalf("got %q %v", got, err)
	}
	if p.Active() != 1 {
		t.Fatalf("Active = %d", p.Active())
	}
}

func TestProxyCutAll(t *testing.T) {
	p := startProxy(t, echoServer(t, ""))
	c, _ := net.Dial("tcp", p.Addr())
	defer c.Close()
	if _, err := roundTrip(c, "x"); err != nil {
		t.Fatal(err)
	}
	if n := p.CutAll(); n != 1 {
		t.Fatalf("CutAll = %d", n)
	}
	if _, err := roundTrip(c, "y"); err == nil {
		t.Fatal("切断后连接应失败")
	}
	// 新连接不受影响。
	c2, _ := net.Dial("tcp", p.Addr())
	defer c2.Close()
	if got, err := roundTrip(c2, "z"); err != nil || got != "z" {
		t.Fatalf("got %q %v", got, err)
	}
}

func TestProxyDownRejectsNewConnections(t *testing.T) {
	p := startProxy(t, echoServer(t, ""))
	p.SetDown(true)
	c, err := net.Dial("tcp", p.Addr())
	if err == nil {
		defer c.Close()
		if _, err := roundTrip(c, "x"); err == nil {
			t.Fatal("down 时新连接应失败")
		}
	}
	p.SetDown(false)
	c2, _ := net.Dial("tcp", p.Addr())
	defer c2.Close()
	if got, err := roundTrip(c2, "ok"); err != nil || got != "ok" {
		t.Fatalf("恢复后 got %q %v", got, err)
	}
}

func TestProxyLatency(t *testing.T) {
	p := startProxy(t, echoServer(t, ""))
	p.SetLatency(100 * time.Millisecond)
	c, _ := net.Dial("tcp", p.Addr())
	defer c.Close()
	start := time.Now()
	if _, err := roundTrip(c, "x"); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 190*time.Millisecond {
		t.Fatalf("往返 %v，应至少两次 100ms 延迟", d)
	}
	p.SetLatency(0)
	start = time.Now()
	_, _ = roundTrip(c, "y")
	if d := time.Since(start); d > 80*time.Millisecond {
		t.Fatalf("取消延迟后往返 %v", d)
	}
}

func TestProxyStall(t *testing.T) {
	p := startProxy(t, echoServer(t, ""))
	c, _ := net.Dial("tcp", p.Addr())
	defer c.Close()
	p.SetStalled(true)
	_ = c.SetDeadline(time.Now().Add(200 * time.Millisecond))
	_, _ = io.WriteString(c, "x\n")
	buf := make([]byte, 8)
	if _, err := c.Read(buf); err == nil {
		t.Fatal("停滞时不应收到数据")
	} else if ne := (net.Error)(nil); !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("应超时：%v", err)
	}
	p.SetStalled(false)
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil || line != "x\n" {
		t.Fatalf("恢复后应收到积压的数据：%q %v", line, err)
	}
}

func TestProxySetTarget(t *testing.T) {
	p := startProxy(t, echoServer(t, "a:"))
	p.SetTarget(echoServer(t, "b:"))
	c, _ := net.Dial("tcp", p.Addr())
	defer c.Close()
	if got, err := roundTrip(c, "x"); err != nil || got != "b:x" {
		t.Fatalf("got %q %v", got, err)
	}
}

func TestProxyTargetUnreachable(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	_ = ln.Close()
	p := startProxy(t, addr)
	c, err := net.Dial("tcp", p.Addr())
	if err != nil {
		return
	}
	defer c.Close()
	if _, err := roundTrip(c, "x"); err == nil {
		t.Fatal("目标不可达时连接应失败")
	}
}

func TestProxyClose(t *testing.T) {
	p, err := StartProxy("127.0.0.1:0", echoServer(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	c, _ := net.Dial("tcp", p.Addr())
	defer c.Close()
	if _, err := roundTrip(c, "x"); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := roundTrip(c, "y"); err == nil {
		t.Fatal("关闭后已有连接应断开")
	}
	if _, err := net.DialTimeout("tcp", p.Addr(), time.Second); err == nil {
		t.Fatal("关闭后不应再接受连接")
	}
}
