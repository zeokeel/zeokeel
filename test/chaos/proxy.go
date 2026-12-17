// Package chaos 是混沌测试（规格第 17.1 节 "混沌测试"、第 17.2 节第 3 条、第 17.4 节夜间流水线）：
// 迁移中途杀进程、数据库主备切换（PG 容器重启）、网络中断与延迟。
//
// 场景测试带构建标签 chaos（go test -tags 'ne chaos' ./test/chaos/），需要 docker 与镜像 postgres:19.0；
// 本文件的故障注入 TCP 代理（Proxy，代替 toxiproxy）没有构建标签，其单元测试随普通测试运行。
package chaos

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	irun "github.com/zeokeel/zeokeel/internal/run"
)

// Proxy 是可注入故障的 TCP 代理：客户端连接 Addr()，代理转发到 target。
// 支持切断全部连接、拒绝新连接（down）、双向延迟、停滞（不转发也不断开）与切换目标地址（容器重启后端口变化）。
type Proxy struct {
	ln net.Listener

	mu      sync.Mutex
	cond    *sync.Cond
	target  string
	latency time.Duration
	down    bool
	stalled bool
	closed  bool
	conns   map[*link]struct{}
}

type link struct{ client, server net.Conn }

func (l *link) close() {
	_ = l.client.Close()
	if l.server != nil {
		_ = l.server.Close()
	}
}

// StartProxy 在 listen（例如 "127.0.0.1:0"）上监听并转发到 target。
func StartProxy(listen, target string) (*Proxy, error) {
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return nil, err
	}
	p := &Proxy{ln: ln, target: target, conns: map[*link]struct{}{}}
	p.cond = sync.NewCond(&p.mu)
	irun.Go(context.Background(), "chaos-proxy-accept", p.acceptLoop, nil)
	return p, nil
}

// Addr 返回代理的监听地址（host:port）。
func (p *Proxy) Addr() string { return p.ln.Addr().String() }

// SetTarget 修改转发目标；只影响之后建立的连接。
func (p *Proxy) SetTarget(addr string) {
	p.mu.Lock()
	p.target = addr
	p.mu.Unlock()
}

// SetLatency 设置每个数据块在每个方向上的额外延迟。
func (p *Proxy) SetLatency(d time.Duration) {
	p.mu.Lock()
	p.latency = d
	p.mu.Unlock()
}

// SetDown 为 true 时新连接被立即关闭（模拟数据库不可达）；已有连接不受影响（需要时配合 CutAll）。
func (p *Proxy) SetDown(down bool) {
	p.mu.Lock()
	p.down = down
	p.mu.Unlock()
}

// SetStalled 为 true 时暂停双向转发（数据积压、连接不断开，模拟网络分区中的半开连接）；恢复后积压的数据继续转发。
func (p *Proxy) SetStalled(stalled bool) {
	p.mu.Lock()
	p.stalled = stalled
	p.mu.Unlock()
	p.cond.Broadcast()
}

// CutAll 立即关闭全部活动连接（两端），返回关闭的连接数。
func (p *Proxy) CutAll() int {
	p.mu.Lock()
	ls := make([]*link, 0, len(p.conns))
	for l := range p.conns {
		ls = append(ls, l)
	}
	p.conns = map[*link]struct{}{}
	p.mu.Unlock()
	for _, l := range ls {
		l.close()
	}
	return len(ls)
}

// Active 返回活动连接数。
func (p *Proxy) Active() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.conns)
}

// Close 停止监听并关闭全部连接。
func (p *Proxy) Close() error {
	p.mu.Lock()
	p.closed = true
	p.stalled = false
	p.mu.Unlock()
	p.cond.Broadcast()
	err := p.ln.Close()
	p.CutAll()
	return err
}

func (p *Proxy) acceptLoop(ctx context.Context) error {
	for {
		c, err := p.ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			continue
		}
		p.mu.Lock()
		down, target := p.down || p.closed, p.target
		p.mu.Unlock()
		if down {
			_ = c.Close()
			continue
		}
		irun.Go(ctx, "chaos-proxy-conn", func(context.Context) error {
			p.serve(c, target)
			return nil
		}, nil)
	}
}

func (p *Proxy) serve(client net.Conn, target string) {
	server, err := net.DialTimeout("tcp", target, 5*time.Second)
	if err != nil {
		_ = client.Close()
		return
	}
	l := &link{client: client, server: server}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		l.close()
		return
	}
	p.conns[l] = struct{}{}
	p.mu.Unlock()

	done := make(chan struct{}, 2)
	pipe := func(dst, src net.Conn) {
		defer func() { done <- struct{}{} }()
		buf := make([]byte, 32<<10)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				if !p.wait() {
					return
				}
				if _, werr := dst.Write(buf[:n]); werr != nil {
					return
				}
			}
			if err != nil { // EOF 或连接被切断：关闭两端
				return
			}
		}
	}
	irun.Go(context.Background(), "chaos-proxy-up", func(context.Context) error { pipe(server, client); return nil }, nil)
	irun.Go(context.Background(), "chaos-proxy-down", func(context.Context) error { pipe(client, server); return nil }, nil)
	<-done
	l.close()
	<-done
	p.mu.Lock()
	delete(p.conns, l)
	p.mu.Unlock()
}

// wait 在转发一个数据块之前等待停滞结束并施加延迟；代理已关闭时返回 false。
func (p *Proxy) wait() bool {
	p.mu.Lock()
	for p.stalled && !p.closed {
		p.cond.Wait()
	}
	closed, d := p.closed, p.latency
	p.mu.Unlock()
	if closed {
		return false
	}
	if d > 0 {
		time.Sleep(d)
	}
	return true
}
