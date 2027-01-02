package sandbox

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zeokeel/zeokeel/internal/run"
)

// EgressRecord 是一条按 (task_id, host, port) 聚合的出网流量记录（对应 platform.sandbox_egress，规格第 20.2.6 节）。
//
// 精度边界（规格 20.2.6 已声明）：CONNECT 隧道不 TLS 解密，因此只能看到目标 host:port 与双向字节数，
// 看不到 URL 路径与请求体；本结构与记录均不包含路径/查询串/正文，符合 16.6「不记录 body」。
type EgressRecord struct {
	TaskID       string    `json:"taskId"`
	Host         string    `json:"host"`
	Port         int       `json:"port"`
	RequestCount int64     `json:"requestCount"`
	BytesOut     int64     `json:"bytesOut"` // 沙箱 → 目标
	BytesIn      int64     `json:"bytesIn"`  // 目标 → 沙箱
	FirstAt      time.Time `json:"firstAt"`
	LastAt       time.Time `json:"lastAt"`
}

// EgressDialFunc 是与 outbound 解耦的 TCP 拨号注入点（规格 20.2.6：真实网络经平台拨号逻辑）。
// 注意：internal/sandbox 与 internal/outbound 同属第 5 层，archcheck 禁止同层互相 import；
// 因此由 cmd/zeokeel 注入拨号函数（例如基于 outbound 的拨号策略），未注入时使用 net.Dialer。
type EgressDialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// EgressFlushFunc 把聚合记录落库（platform.sandbox_egress）；由平台层注入。
// 返回错误时本代理会把这些记录合并回内存缓冲，等待下一次 flush 重试（不丢数据）。
type EgressFlushFunc func(ctx context.Context, records []EgressRecord) error

// EgressOptions 是出网代理配置（20.2.6）。代理不维护域名白名单、不限制目标（策略：完全开放、强制经代理、按主机聚合记录）。
type EgressOptions struct {
	FlushInterval time.Duration  // 聚合落库间隔；默认 60s
	DialContext   EgressDialFunc // 可选：注入平台拨号；默认 net.Dialer
	Flush         EgressFlushFunc
	Now           func() time.Time // 可选：测试注入时钟
	// RequestTimeout 默认 2 分钟（明文 HTTP 下的含义见 MaxResponseBody 注释）。
	RequestTimeout time.Duration
	// MaxRequestBody 是明文 HTTP 请求体上限（默认 16 MiB）；MaxResponseBody 是响应体上限（默认 0 = 不限，
	// 流式转发、空闲超时由 RequestTimeout 约束；仅在显式配置 >0 时截断）。
	// RequestTimeout 对明文 HTTP 的含义：读请求、等上游响应头的时限，以及响应体单次读写的空闲时限（不是总时长）。
	MaxRequestBody  int64
	MaxResponseBody int64
	// Deny 是出网目标拦截策略（ADR-187）；nil 时使用 DefaultEgressDenyPolicy()。
	// 拦截对 CONNECT、明文 HTTP、透明重定向三条路径一致生效；未注入 DialContext 时默认拨号器还会按实际连接 IP 复核。
	Deny *EgressDenyPolicy
}

type egressKey struct {
	taskID string
	host   string
	port   int
}

// egressAggregator 按 (task_id, host, port) 在内存聚合（20.2.6）；线程安全。
type egressAggregator struct {
	mu  sync.Mutex
	m   map[egressKey]*EgressRecord
	now func() time.Time
}

func newEgressAggregator(now func() time.Time) *egressAggregator {
	if now == nil {
		now = time.Now
	}
	return &egressAggregator{m: make(map[egressKey]*EgressRecord), now: now}
}

// add 累加一次连接/请求的计数与字节数。
func (a *egressAggregator) add(taskID, host string, port int, out, in int64, first, last time.Time) {
	key := egressKey{taskID: taskID, host: host, port: port}
	a.mu.Lock()
	defer a.mu.Unlock()
	rec, ok := a.m[key]
	if !ok {
		rec = &EgressRecord{TaskID: taskID, Host: host, Port: port, FirstAt: first, LastAt: last}
		a.m[key] = rec
	}
	rec.RequestCount++
	rec.BytesOut += out
	rec.BytesIn += in
	if !first.IsZero() && (rec.FirstAt.IsZero() || first.Before(rec.FirstAt)) {
		rec.FirstAt = first
	}
	if last.After(rec.LastAt) {
		rec.LastAt = last
	}
}

// drain 取出并清空当前聚合记录（按 taskID、host、port 排序，保证落库顺序稳定）。
func (a *egressAggregator) drain() []EgressRecord {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.m) == 0 {
		return nil
	}
	out := make([]EgressRecord, 0, len(a.m))
	for _, r := range a.m {
		out = append(out, *r)
	}
	a.m = make(map[egressKey]*EgressRecord)
	sort.Slice(out, func(i, j int) bool {
		if out[i].TaskID != out[j].TaskID {
			return out[i].TaskID < out[j].TaskID
		}
		if out[i].Host != out[j].Host {
			return out[i].Host < out[j].Host
		}
		return out[i].Port < out[j].Port
	})
	return out
}

// drainTask 只取出指定 taskID 的聚合记录（供任务终态按任务 flush，避免把其它任务正在进行的窗口提前落库/截断）。
func (a *egressAggregator) drainTask(taskID string) []EgressRecord {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []EgressRecord
	for k, r := range a.m {
		if k.taskID == taskID {
			out = append(out, *r)
			delete(a.m, k)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Host != out[j].Host {
			return out[i].Host < out[j].Host
		}
		return out[i].Port < out[j].Port
	})
	return out
}

// merge 把未能落库的记录合并回内存缓冲（计数累加、首末时间收敛），供 flush 失败重试。
func (a *egressAggregator) merge(records []EgressRecord) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, r := range records {
		key := egressKey{taskID: r.TaskID, host: r.Host, port: r.Port}
		cur, ok := a.m[key]
		if !ok {
			cp := r
			a.m[key] = &cp
			continue
		}
		cur.RequestCount += r.RequestCount
		cur.BytesOut += r.BytesOut
		cur.BytesIn += r.BytesIn
		if !r.FirstAt.IsZero() && (cur.FirstAt.IsZero() || r.FirstAt.Before(cur.FirstAt)) {
			cur.FirstAt = r.FirstAt
		}
		if r.LastAt.After(cur.LastAt) {
			cur.LastAt = r.LastAt
		}
	}
}

// EgressProxy 是实现 20.2.6 出网代理的纯 Go 代理（CONNECT 隧道 + HTTP 代理；不解密 TLS、不设白名单）。
//
// 每会话由平台分配网关地址上的两个端口：ServeTask（HTTP_PROXY 指向的显式代理）与 ServeTaskTransparent
// （veth + nft REDIRECT 的透明代理，netplan.go）；三条路径共用目标拦截（egress_guard.go，ADR-187）。
type EgressProxy struct {
	opts EgressOptions
	agg  *egressAggregator
	now  func() time.Time
	deny *EgressDenyPolicy
	// activity 是按任务的单调访问计数（ADR-241）：每次 CONNECT / HTTP 请求 / 透明连接计一次（含被拦截的尝试），
	// 不随 flush 清零；平台在命令前后读取差值判断"本次命令是否出过网"。
	activityMu sync.Mutex
	activity   map[string]int64
}

// TaskActivity 返回 taskID 累计经代理访问的次数（单调递增；未访问过为 0）。
func (p *EgressProxy) TaskActivity(taskID string) int64 {
	p.activityMu.Lock()
	defer p.activityMu.Unlock()
	return p.activity[taskID]
}

func (p *EgressProxy) touch(taskID string) {
	p.activityMu.Lock()
	if p.activity == nil {
		p.activity = map[string]int64{}
	}
	p.activity[taskID]++
	p.activityMu.Unlock()
}

// NewEgressProxy 创建出网代理（默认 FlushInterval=60s、net.Dialer 拨号；Flush 回调由平台注入）。
func NewEgressProxy(opts EgressOptions) *EgressProxy {
	if opts.FlushInterval <= 0 {
		opts.FlushInterval = DefaultFlushInterval
	}
	if opts.Deny == nil {
		opts.Deny = DefaultEgressDenyPolicy()
	}
	if opts.DialContext == nil {
		opts.DialContext = guardedDialer(opts.Deny).DialContext
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.RequestTimeout <= 0 {
		opts.RequestTimeout = egressHTTPRequestTimeout
	}
	if opts.MaxRequestBody <= 0 {
		opts.MaxRequestBody = maxEgressHTTPRequestBody
	}
	if opts.MaxResponseBody < 0 {
		opts.MaxResponseBody = 0 // 0 = 不限（默认）
	}
	return &EgressProxy{opts: opts, agg: newEgressAggregator(opts.Now), now: opts.Now, deny: opts.Deny}
}

// countingConn 统计底层连接的写/读字节数（沙箱→目标为 out，目标→沙箱为 in）。
type countingConn struct {
	net.Conn
	out *atomic.Int64
	in  *atomic.Int64
}

func (c *countingConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if c.out != nil && n > 0 {
		c.out.Add(int64(n))
	}
	return n, err
}

// ReadFrom 必须显式实现：嵌入的 *net.TCPConn 自带 ReadFrom，io.Copy 会优先走它而绕过 Write 计数。
func (c *countingConn) ReadFrom(r io.Reader) (int64, error) {
	return io.Copy(&countingWriter{w: c.Conn, out: c.out}, r)
}

type countingWriter struct {
	w   io.Writer
	out *atomic.Int64
}

func (c *countingWriter) Write(b []byte) (int, error) {
	n, err := c.w.Write(b)
	if c.out != nil && n > 0 {
		c.out.Add(int64(n))
	}
	return n, err
}

func (c *countingConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if c.in != nil && n > 0 {
		c.in.Add(int64(n))
	}
	return n, err
}

// 明文 HTTP 代理的防资源耗尽边界（沙箱内程序不可信，代理在宿主进程内运行）：
// 请求/响应体上限、单请求总时限与服务器读写超时；超限/超时按 413/502 或截断处理，避免无限流占满宿主 goroutine/fd。
const (
	maxEgressHTTPRequestBody = 16 << 20 // 16 MiB
	egressHTTPRequestTimeout = 2 * time.Minute
)

// ServeTask 在 ln 上为 taskID 提供代理服务（每沙箱一个监听端口）；ctx 取消时关闭服务并返回 nil。
func (p *EgressProxy) ServeTask(ctx context.Context, taskID string, ln net.Listener) error {
	if taskID == "" {
		return fmt.Errorf("出网代理 taskID 不能为空")
	}
	if ln == nil {
		return fmt.Errorf("出网代理 listener 不能为空")
	}
	// inflight 跟踪在途请求：ctx 取消（任务终态）时先关闭服务、中断在途上游连接，再等所有请求把流量写入聚合后才返回，
	// 保证调用方紧随其后的终态 flush 不漏掉最后的请求。
	var inflight sync.WaitGroup
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			inflight.Add(1)
			defer inflight.Done()
			p.handle(ctx, taskID, w, r)
		}),
		ReadHeaderTimeout: 30 * time.Second,
		ReadTimeout:       p.opts.RequestTimeout,
		// 不设 WriteTimeout：响应体按空闲超时逐块续期写截止时间（handleHTTP），大文件/慢速下载不受总时长限制。
		IdleTimeout:    60 * time.Second,
		MaxHeaderBytes: 1 << 20,
	}
	stop := context.AfterFunc(ctx, func() { _ = srv.Close() })
	defer stop()
	err := srv.Serve(ln)
	if ctx.Err() != nil {
		inflight.Wait()
	}
	if err == nil || errors.Is(err, http.ErrServerClosed) || ctx.Err() != nil {
		return nil
	}
	return fmt.Errorf("出网代理服务 %q 异常退出: %w", taskID, err)
}

// Run 周期 flush 循环：每 FlushInterval 落库一次；ctx 取消时做最后一次 flush 后返回。
// flush 失败时记录合并回缓冲并在下一个周期重试（不中断循环、不丢记录）。
func (p *EgressProxy) Run(ctx context.Context) error {
	t := time.NewTicker(p.opts.FlushInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			fctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = p.FlushNow(fctx)
			cancel()
			return nil
		case <-t.C:
			_ = p.FlushNow(ctx)
		}
	}
}

// FlushNow 强制把当前聚合记录落库（任务卡进入终态时必须调用，20.2.6）；
// 未配置 Flush 回调或回调失败时记录保留在缓冲中，返回错误供调用方告警/重试。
func (p *EgressProxy) FlushNow(ctx context.Context) error {
	recs := p.agg.drain()
	if len(recs) == 0 {
		return nil
	}
	if p.opts.Flush == nil {
		p.agg.merge(recs)
		return fmt.Errorf("出网代理未配置 Flush 回调，%d 条记录保留在内存缓冲", len(recs))
	}
	if err := p.opts.Flush(ctx, recs); err != nil {
		p.agg.merge(recs)
		return fmt.Errorf("出网记录落库失败（%d 条已保留待重试）: %w", len(recs), err)
	}
	return nil
}

// FlushTask 只 flush 指定任务的聚合记录（任务终态强制 flush；不影响其它任务进行中的窗口）。
func (p *EgressProxy) FlushTask(ctx context.Context, taskID string) error {
	if taskID == "" {
		return p.FlushNow(ctx)
	}
	recs := p.agg.drainTask(taskID)
	if len(recs) == 0 {
		return nil
	}
	if p.opts.Flush == nil {
		p.agg.merge(recs)
		return fmt.Errorf("出网代理未配置 Flush 回调，%d 条记录保留在内存缓冲", len(recs))
	}
	if err := p.opts.Flush(ctx, recs); err != nil {
		p.agg.merge(recs)
		return fmt.Errorf("出网记录落库失败（%d 条已保留待重试）: %w", len(recs), err)
	}
	return nil
}

// Close 关闭代理（当前实现无长连接池；不负责 flush，调用方应先 FlushNow）。
func (p *EgressProxy) Close() error { return nil }

// handle 处理一条代理请求：CONNECT 走原始 TCP 隧道；其余按 HTTP 代理转发。
func (p *EgressProxy) handle(ctx context.Context, taskID string, w http.ResponseWriter, r *http.Request) {
	p.touch(taskID)
	start := p.now()
	if r.Method == http.MethodConnect {
		p.handleConnect(ctx, taskID, w, r, start)
		return
	}
	p.handleHTTP(ctx, taskID, w, r, start)
}

// parseTarget 解析目标 host 与端口；defaultPort 在缺少端口时使用。返回无括号 host 与 host:port。
func parseTarget(authority, scheme string) (host string, port int, addr string, err error) {
	if authority == "" {
		return "", 0, "", fmt.Errorf("缺少目标主机")
	}
	if strings.Contains(authority, "@") {
		return "", 0, "", fmt.Errorf("目标地址不得包含用户信息")
	}
	h, ps, serr := net.SplitHostPort(authority)
	if serr != nil {
		// 无端口：按 scheme 取默认端口；去掉 IPv6 方括号
		h = authority
		if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
			h = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
		}
		port = 80
		if scheme == "https" {
			port = 443
		}
	} else {
		port, err = strconv.Atoi(ps)
		if err != nil || port < 1 || port > 65535 {
			return "", 0, "", fmt.Errorf("目标端口非法: %q", ps)
		}
	}
	if h == "" {
		return "", 0, "", fmt.Errorf("缺少目标主机")
	}
	return h, port, net.JoinHostPort(h, strconv.Itoa(port)), nil
}

// parseConnectTarget 解析 CONNECT 的 authority-form 目标（必须是 host:port）。
func parseConnectTarget(authority string) (host string, port int, addr string, err error) {
	if authority == "" {
		return "", 0, "", fmt.Errorf("缺少目标主机")
	}
	if strings.Contains(authority, "@") {
		return "", 0, "", fmt.Errorf("目标地址不得包含用户信息")
	}
	h, ps, serr := net.SplitHostPort(authority)
	if serr != nil {
		return "", 0, "", fmt.Errorf("CONNECT 目标必须为 host:port：%w", serr)
	}
	port, perr := strconv.Atoi(ps)
	if perr != nil || port < 1 || port > 65535 {
		return "", 0, "", fmt.Errorf("目标端口非法: %q", ps)
	}
	if h == "" {
		return "", 0, "", fmt.Errorf("缺少目标主机")
	}
	return h, port, net.JoinHostPort(h, strconv.Itoa(port)), nil
}

func (p *EgressProxy) record(taskID, host string, port int, out, in int64, first, last time.Time) {
	p.agg.add(taskID, host, port, out, in, first, last)
}

func (p *EgressProxy) handleConnect(ctx context.Context, taskID string, w http.ResponseWriter, r *http.Request, start time.Time) {
	authority := r.Host
	if authority == "" {
		authority = r.URL.Host
	}
	host, port, addr, err := parseConnectTarget(authority)
	if err != nil {
		http.Error(w, "CONNECT 目标必须为 host:port："+err.Error(), http.StatusBadRequest)
		return
	}
	var out, in atomic.Int64
	record := func() { p.record(taskID, host, port, out.Load(), in.Load(), start, p.now()) }
	target, derr := p.dial(ctx, host, addr)
	if IsEgressDenied(derr) {
		// 受保护目标：拒绝且不记录到任务（防串账），不回显内部拓扑细节。
		http.Error(w, "出网目标不允许访问：沙箱不能连接平台所在主机、云元数据或平台内部地址", http.StatusForbidden)
		return
	}
	if derr != nil {
		record()
		http.Error(w, "无法连接目标 "+addr+"："+derr.Error(), http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = target.Close()
		record()
		http.Error(w, "服务器不支持连接劫持", http.StatusInternalServerError)
		return
	}
	client, brw, herr := hj.Hijack()
	if herr != nil {
		_ = target.Close()
		record()
		return
	}
	defer func() {
		_ = client.Close()
		_ = target.Close()
		record()
	}()
	// 劫持后的连接不受 http.Server.Close 管理：任务停止（ctx 取消）时主动关闭两端，让 ServeTask 能等到隧道结束。
	stopTunnel := context.AfterFunc(ctx, func() {
		_ = client.Close()
		_ = target.Close()
	})
	defer stopTunnel()
	if _, werr := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); werr != nil {
		return
	}
	// 客户端→目标：brw.Reader 可能已预读 TLS ClientHello 等字节，先经它转发，缓冲耗尽后自动读 client 连接。
	// 目标→客户端：直接读目标连接。双向字节分别累计到 out / in。
	done := make(chan struct{}, 2)
	c2t := &countReader{Reader: brw.Reader, count: &out}
	t2c := &countReader{Reader: target, count: &in}
	run.Go(ctx, "egress-c2t", func(ctx context.Context) error {
		_, _ = io.Copy(target, c2t)
		done <- struct{}{}
		return nil
	}, run.LogError)
	run.Go(ctx, "egress-t2c", func(ctx context.Context) error {
		_, _ = io.Copy(client, t2c)
		done <- struct{}{}
		return nil
	}, run.LogError)
	// 任一方向结束（含半关闭）立即关闭两端，打断另一方向，避免空耗连接/goroutine；计数用 atomic 避免并发读改写竞争。
	<-done
	_ = client.Close()
	_ = target.Close()
	<-done
}

// ServeTaskTransparent 在 ln 上为 taskID 提供透明 TCP 代理（20.2.6 veth/nftables REDIRECT 场景）：
// 每条已接受连接通过 SO_ORIGINAL_DST 恢复原始目标（host:port），经 DialContext 建立上游连接后双向隧道转发，
// 按 (task,host,port) 聚合请求数/字节（每次隧道计 1 次请求）；ctx 取消时关闭监听与在途连接。
// 与 ServeTask（显式 HTTP 代理，HTTP_PROXY 注入指向的端口）配合：NetPlan 为每沙箱分配一对端口
// （ProxyPort / TransparentPort），分别运行 ServeTask / ServeTaskTransparent。
// 安全：恢复出的原始目标为环回/未指定/链路本地/组播地址时拒绝（防止经重定向访问宿主本地服务）；
// 无法恢复 SO_ORIGINAL_DST 的连接（如直连代理端口）直接关闭、不记录、不转发。
func (p *EgressProxy) ServeTaskTransparent(ctx context.Context, taskID string, ln net.Listener) error {
	return p.serveTaskTransparent(ctx, taskID, ln, OriginalDst)
}

// serveTaskTransparent 是可注入原始目标解析器的透明代理实现（测试用注入替代 SO_ORIGINAL_DST；生产用 OriginalDst）。
func (p *EgressProxy) serveTaskTransparent(ctx context.Context, taskID string, ln net.Listener, resolve func(*net.TCPConn) (string, int, error)) error {
	if taskID == "" {
		return fmt.Errorf("出网代理 taskID 不能为空")
	}
	if ln == nil {
		return fmt.Errorf("出网代理 listener 不能为空")
	}
	if resolve == nil {
		resolve = OriginalDst
	}
	stop := context.AfterFunc(ctx, func() { _ = ln.Close() })
	defer stop()
	var wg sync.WaitGroup
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				wg.Wait()
				return nil
			}
			return fmt.Errorf("透明出网代理服务 %q 异常退出: %w", taskID, err)
		}
		tc, ok := conn.(*net.TCPConn)
		if !ok {
			_ = conn.Close()
			continue
		}
		wg.Add(1)
		run.Go(ctx, "egress-transparent-"+taskID, func(ctx context.Context) error {
			defer wg.Done()
			defer func() { _ = tc.Close() }()
			p.handleTransparentConn(ctx, taskID, tc, resolve)
			return nil
		}, run.LogError)
	}
}

// handleTransparentConn 处理一条透明重定向连接：恢复原始目标 → 拨号 → 双向隧道 → 聚合记录。
func (p *EgressProxy) handleTransparentConn(ctx context.Context, taskID string, client *net.TCPConn, resolve func(*net.TCPConn) (string, int, error)) {
	p.touch(taskID)
	start := p.now()
	host, port, err := resolve(client)
	if err != nil || host == "" || port < 1 || port > 65535 || isLocalOnlyTarget(host) {
		return // 无原始目标/本机目标：拒绝，不记录
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	var out, in atomic.Int64
	target, derr := p.dial(ctx, host, addr)
	if IsEgressDenied(derr) {
		return // 宿主网卡/其它沙箱网关/平台依赖：拒绝，不记录（防串账）
	}
	if derr != nil {
		// 建连失败也计 1 次请求（与 CONNECT 行为一致），字节为 0，便于审计"尝试出网但失败"。
		p.record(taskID, host, port, 0, 0, start, p.now())
		return
	}
	stopClose := context.AfterFunc(ctx, func() { _ = client.Close(); _ = target.Close() })
	defer func() {
		stopClose()
		_ = client.Close()
		_ = target.Close()
		p.record(taskID, host, port, out.Load(), in.Load(), start, p.now())
	}()
	done := make(chan struct{}, 2)
	run.Go(ctx, "egress-transparent-c2t", func(ctx context.Context) error {
		_, _ = io.Copy(target, &countReader{Reader: client, count: &out})
		done <- struct{}{}
		return nil
	}, run.LogError)
	run.Go(ctx, "egress-transparent-t2c", func(ctx context.Context) error {
		_, _ = io.Copy(client, &countReader{Reader: target, count: &in})
		done <- struct{}{}
		return nil
	}, run.LogError)
	<-done
	_ = client.Close()
	_ = target.Close()
	<-done
}

// countReader 统计读入的字节数（CONNECT 隧道：c2t 计 out，t2c 计 in）。
type countReader struct {
	io.Reader
	count *atomic.Int64
}

func (r *countReader) Read(b []byte) (int, error) {
	n, err := r.Reader.Read(b)
	if n > 0 {
		r.count.Add(int64(n))
	}
	return n, err
}

var errEgressBodyTooLarge = errors.New("请求体超过代理上限")

// egressBodyLimit 在读取时限制请求体大小并记录是否超限（http.Request.Write 会把读错误包装成不可 Unwrap 的错误，故用标志位判断）。
type egressBodyLimit struct {
	rc        io.ReadCloser
	remaining int64
	exceeded  bool
}

func (b *egressBodyLimit) Read(p []byte) (int, error) {
	if b.exceeded {
		return 0, errEgressBodyTooLarge
	}
	if b.remaining <= 0 {
		var one [1]byte
		n, err := b.rc.Read(one[:])
		if n > 0 {
			b.exceeded = true
			return 0, errEgressBodyTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > b.remaining {
		p = p[:b.remaining]
	}
	n, err := b.rc.Read(p)
	b.remaining -= int64(n)
	return n, err
}

func (b *egressBodyLimit) Close() error { return b.rc.Close() }

func (p *EgressProxy) handleHTTP(ctx context.Context, taskID string, w http.ResponseWriter, r *http.Request, start time.Time) {
	authority := r.URL.Host
	if authority == "" {
		authority = r.Host
	}
	if r.URL.User != nil {
		http.Error(w, "代理请求目标不得包含用户信息", http.StatusBadRequest)
		return
	}
	scheme := strings.ToLower(r.URL.Scheme)
	if scheme == "" {
		scheme = "http"
	}
	if scheme != "http" && scheme != "https" {
		http.Error(w, "不支持的代理协议: "+scheme, http.StatusBadRequest)
		return
	}
	host, port, addr, err := parseTarget(authority, scheme)
	if err != nil {
		http.Error(w, "代理请求目标非法："+err.Error(), http.StatusBadRequest)
		return
	}
	if r.ContentLength > p.opts.MaxRequestBody {
		http.Error(w, "请求体超过代理上限", http.StatusRequestEntityTooLarge)
		return
	}
	// 每次 HTTP 代理请求使用独立连接与计数包装（不复用连接池），out/in 严格归属该请求。
	// 直接写出请求并读取响应（不走 Transport 的持久连接写路径），确保请求/响应字节都经过计数连接。
	// 防资源耗尽：等响应头有总时限（RequestTimeout）；响应体按空闲超时流式转发（每次读写都续期 RequestTimeout），
	// 默认不设大小上限与总时长——与 CONNECT 隧道一致，HTTP 镜像源的大包、慢速下载不会被截断（评审 #6，ADR-187）。
	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var out, in atomic.Int64
	raw, derr := p.dial(reqCtx, host, addr)
	if IsEgressDenied(derr) {
		http.Error(w, "出网目标不允许访问：沙箱不能连接平台所在主机、云元数据或平台内部地址", http.StatusForbidden)
		return
	}
	defer func() { p.record(taskID, host, port, out.Load(), in.Load(), start, p.now()) }()
	if derr != nil {
		http.Error(w, "代理转发失败："+derr.Error(), http.StatusBadGateway)
		return
	}
	cc := &countingConn{Conn: raw, out: &out, in: &in}
	defer cc.Close()
	// 任务停止（ctx 取消）时立即中断上游连接，避免在途请求阻塞到 RequestTimeout。
	stopUpstream := context.AfterFunc(reqCtx, func() { _ = raw.Close() })
	defer stopUpstream()
	_ = raw.SetDeadline(time.Now().Add(p.opts.RequestTimeout))

	outReq := r.Clone(reqCtx)
	outReq.RequestURI = ""
	outReq.URL.Scheme = scheme
	outReq.URL.Host = addr
	if r.Host != "" {
		outReq.Host = r.Host
	} else {
		outReq.Host = authority
	}
	outReq.Close = true // 每次请求独立连接，响应结束即关闭；避免上游保持连接导致读取阻塞。
	stripHopByHopHeaders(outReq.Header)
	var bodyLimit *egressBodyLimit
	if r.Body != nil {
		bodyLimit = &egressBodyLimit{rc: r.Body, remaining: p.opts.MaxRequestBody}
		outReq.Body = bodyLimit
	}
	if werr := outReq.Write(cc); werr != nil {
		if bodyLimit != nil && bodyLimit.exceeded {
			http.Error(w, "请求体超过代理上限", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "代理转发失败："+werr.Error(), http.StatusBadGateway)
		return
	}
	br := bufio.NewReader(cc)
	var resp *http.Response
	var rerr error
	for {
		resp, rerr = http.ReadResponse(br, outReq)
		if rerr != nil {
			http.Error(w, "代理转发失败："+rerr.Error(), http.StatusBadGateway)
			return
		}
		// 1xx 中间响应：丢弃后继续读最终响应（101 协议升级不支持，按 502 失败）。
		if resp.StatusCode >= 100 && resp.StatusCode < 200 {
			if resp.StatusCode == http.StatusSwitchingProtocols {
				http.Error(w, "代理不支持协议升级", http.StatusBadGateway)
				return
			}
			_ = resp.Body.Close()
			continue
		}
		break
	}
	defer resp.Body.Close()
	if p.opts.MaxResponseBody > 0 && resp.ContentLength > p.opts.MaxResponseBody {
		http.Error(w, "上游响应超过代理上限", http.StatusBadGateway)
		return
	}
	stripHopByHopHeaders(resp.Header)
	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	w.WriteHeader(resp.StatusCode)
	var body io.Reader = resp.Body
	if p.opts.MaxResponseBody > 0 {
		// 显式配置了上限：已开始写响应体，无法改状态码；超出部分截断并关闭连接。
		body = io.LimitReader(resp.Body, p.opts.MaxResponseBody)
	}
	rc := http.NewResponseController(w)
	buf := make([]byte, 32<<10)
	for {
		_ = raw.SetReadDeadline(time.Now().Add(p.opts.RequestTimeout))
		n, rerr := body.Read(buf)
		if n > 0 {
			_ = rc.SetWriteDeadline(time.Now().Add(p.opts.RequestTimeout))
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			_ = rc.Flush()
		}
		if rerr != nil {
			return
		}
	}
}

// stripHopByHopHeaders 移除逐跳头（含 Connection 头列出的自定义 token）；代理不得把代理专用头传给上游。
func stripHopByHopHeaders(h http.Header) {
	hop := map[string]bool{
		"Connection":          true,
		"Proxy-Connection":    true,
		"Keep-Alive":          true,
		"Proxy-Authenticate":  true,
		"Proxy-Authorization": true,
		"Te":                  true,
		"Trailer":             true,
		"Transfer-Encoding":   true,
		"Upgrade":             true,
	}
	for _, v := range h.Values("Connection") {
		for _, tok := range strings.Split(v, ",") {
			if t := strings.TrimSpace(tok); t != "" {
				hop[http.CanonicalHeaderKey(t)] = true
			}
		}
	}
	for k := range h {
		if hop[http.CanonicalHeaderKey(k)] {
			h.Del(k)
		}
	}
}
