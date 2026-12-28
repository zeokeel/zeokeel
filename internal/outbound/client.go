package outbound

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"strconv"
	"sync"
	"time"
)

// 限制（第 16.6 节）。
const (
	DefaultTimeout          = 10 * time.Second // 连接、TLS 握手、读取响应的总时间
	MaxTimeout              = 30 * time.Second // Connector timeoutMs 的上限
	DefaultMaxResponseBytes = 1 << 20          // 1 MB
	MaxDownloadBytes        = 100 << 20        // 文件下载类上限 100 MB
	MaxRedirects            = 3
	// MaxStreamTimeoutLimit 是 Options.MaxStreamTimeout 的上限。
	MaxStreamTimeoutLimit = 30 * time.Minute
	// MaxStreamLineBytes 是流式响应（RequestOptions.Stream）单行（单个 SSE 事件行）的默认上限，
	// 即客户端的 MaxResponseBytes 默认值；流式响应不按累计字节套用 1 MB 上限（ADR-031）。
	MaxStreamLineBytes = DefaultMaxResponseBytes
	// MaxStreamTotalBytes 是流式响应累计字节的默认上限（防止失控）。
	MaxStreamTotalBytes = 64 << 20 // 64 MB
)

// ErrIdleTimeout 表示两次读取响应之间的间隔超过 RequestOptions.IdleTimeout。
var ErrIdleTimeout = errors.New("读取响应空闲超时")

// ErrTimeout 表示请求（含读取响应体）超过总超时；具体错误为 *TimeoutError。
var ErrTimeout = errors.New("出站请求超过总超时")

// TimeoutError 是总超时错误：Limit 为生效的总超时，Stream 表示流式请求（上限来自 Options.MaxStreamTimeout）。
// 与 ErrIdleTimeout 不同，总超时是确定性的：同样的请求重试通常仍会超时。
type TimeoutError struct {
	Limit  time.Duration
	Stream bool
	Err    error
}

func (e *TimeoutError) Error() string {
	return fmt.Sprintf("出站请求超过总超时 %s: %v", e.Limit, e.Err)
}
func (e *TimeoutError) Unwrap() error        { return e.Err }
func (e *TimeoutError) Is(target error) bool { return target == ErrTimeout }

// ErrResponseTooLarge 表示响应超过大小上限；读取响应体时超限的具体错误为 *ResponseTooLargeError。
var ErrResponseTooLarge = errors.New("响应超过大小上限")

// ResponseTooLargeError 是读取响应体超过上限的错误：Stream 表示流式响应，此时 Total 区分
// 累计总量超限（true）与单行超限（false）；Limit 为生效的上限（字节）。errors.Is(err, ErrResponseTooLarge) 为真。
// 大小上限是确定性的：同样的请求重试通常仍会超限。
type ResponseTooLargeError struct {
	Limit  int64
	Stream bool
	Total  bool
}

func (e *ResponseTooLargeError) Error() string {
	switch {
	case !e.Stream:
		return fmt.Sprintf("%s（%s）", ErrResponseTooLarge, formatBytes(e.Limit))
	case e.Total:
		return fmt.Sprintf("%s：流式响应总量超过 %s", ErrResponseTooLarge, formatBytes(e.Limit))
	default:
		return fmt.Sprintf("%s：流式响应单行超过 %s", ErrResponseTooLarge, formatBytes(e.Limit))
	}
}

func (e *ResponseTooLargeError) Is(target error) bool { return target == ErrResponseTooLarge }

// formatBytes 把字节数格式化为 "1 MB"、"64 MB"、"1000 字节"。
func formatBytes(n int64) string {
	if n >= 1<<20 && n%(1<<20) == 0 {
		return fmt.Sprintf("%d MB", n>>20)
	}
	if n >= 1<<10 && n%(1<<10) == 0 {
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d 字节", n)
}

// DeniedError 表示请求违反出站规则（协议、路径）。
type DeniedError struct {
	Host   string
	Reason string
}

func (e *DeniedError) Error() string {
	if e.Host == "" {
		return "出站请求被拒绝：" + e.Reason
	}
	return "出站请求被拒绝（" + e.Host + "）：" + e.Reason
}

// Resolver 解析主机名；*net.Resolver 满足该接口。
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Options 是出站客户端配置。
type Options struct {
	// Deprecated: Allowlist 对应已废弃的 security.outbound_allowlist（ADR-027）。出站请求不再限制内网地址，
	// 该字段只为向后兼容保留，取值被忽略。
	Allowlist []string
	// Timeout 默认 DefaultTimeout，不超过 MaxTimeout。
	Timeout time.Duration
	// MaxResponseBytes 默认 DefaultMaxResponseBytes，不超过 MaxDownloadBytes。
	MaxResponseBytes int64
	// MaxStreamTimeout 是流式请求（RequestOptions.Stream）总超时的上限，也是其未指定 Timeout 时的默认值；
	// 默认 MaxTimeout（即与非流式请求相同），不超过 MaxStreamTimeoutLimit。
	MaxStreamTimeout time.Duration
	// Version 用于 User-Agent "zeokeel/<版本>"，默认 "dev"。
	Version string
	// Resolver 默认 net.DefaultResolver。
	Resolver Resolver
	// Logger 记录每次出站请求（不记录 body）。默认丢弃。
	Logger *slog.Logger
	// TLSConfig 可选（例如企业内部 CA）。
	TLSConfig *tls.Config
}

// RequestOptions 是单次请求的覆盖项（零值表示使用客户端默认值）。
type RequestOptions struct {
	Timeout          time.Duration // ≤ MaxTimeout；Stream 时 ≤ Options.MaxStreamTimeout
	MaxResponseBytes int64         // ≤ MaxDownloadBytes
	// IdleTimeout > 0 时，收到响应头后两次读取响应体之间的最长间隔；超过时中止并返回 ErrIdleTimeout。
	IdleTimeout time.Duration
	// Stream 表示流式响应（如 SSE）：总超时上限放宽到 Options.MaxStreamTimeout，未指定 Timeout 时取该值；
	// 大小上限改为按行：MaxResponseBytes（默认客户端的 MaxResponseBytes，即 1 MB）限制单行，
	// 累计总量由 MaxStreamTotalBytes 限制。
	Stream bool
	// MaxStreamTotalBytes 是流式响应累计字节上限，默认 MaxStreamTotalBytes（64 MB），不超过 MaxDownloadBytes；
	// 非流式请求忽略。
	MaxStreamTotalBytes int64
}

// Client 是平台唯一的出站 HTTP 客户端；业务代码禁止直接使用 http.DefaultClient 或自建 http.Client。
type Client struct {
	opts      Options
	userAgent string
	resolver  Resolver
	log       *slog.Logger
	rt        http.RoundTripper
	// dial 实际建立 TCP 连接（地址已解析）；测试可替换。
	dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

// New 创建出站客户端。
func New(o Options) (*Client, error) {
	if o.Timeout == 0 {
		o.Timeout = DefaultTimeout
	}
	if o.MaxResponseBytes == 0 {
		o.MaxResponseBytes = DefaultMaxResponseBytes
	}
	if err := checkLimits(o.Timeout, o.MaxResponseBytes); err != nil {
		return nil, err
	}
	if o.MaxStreamTimeout == 0 {
		o.MaxStreamTimeout = MaxTimeout
	}
	if o.MaxStreamTimeout < 0 || o.MaxStreamTimeout > MaxStreamTimeoutLimit {
		return nil, fmt.Errorf("流式请求总超时上限应在 0–%s 之间，当前为 %s", MaxStreamTimeoutLimit, o.MaxStreamTimeout)
	}
	if o.Version == "" {
		o.Version = "dev"
	}
	c := &Client{
		opts:      o,
		userAgent: "zeokeel/" + o.Version,
		resolver:  o.Resolver,
		log:       o.Logger,
	}
	if c.resolver == nil {
		c.resolver = net.DefaultResolver
	}
	if c.log == nil {
		c.log = slog.New(slog.DiscardHandler)
	}
	var nd net.Dialer
	c.dial = nd.DialContext
	var tc *tls.Config
	if o.TLSConfig != nil {
		tc = o.TLSConfig.Clone()
	}
	c.rt = &guardTransport{c: c, base: c.newTransport(tc)}
	return c, nil
}

func (c *Client) newTransport(tc *tls.Config) *http.Transport {
	return &http.Transport{
		Proxy:                 nil, // 不使用环境变量中的代理
		DialContext:           c.dialContext,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   DefaultTimeout,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		ExpectContinueTimeout: time.Second,
		TLSClientConfig:       tc,
	}
}

// WithExtraRootCAs 返回在系统根证书之外再信任 caPEM 中 CA 的客户端（如企业内部 CA 签发证书的 IdP，ADR-550）；
// 限制、日志与解析器与原客户端相同，原客户端不受影响。caPEM 为空时返回原客户端。
func (c *Client) WithExtraRootCAs(caPEM []byte) (*Client, error) {
	if len(bytes.TrimSpace(caPEM)) == 0 {
		return c, nil
	}
	pool, err := ExtraRootCAs(caPEM)
	if err != nil {
		return nil, err
	}
	nc := *c
	tc := &tls.Config{MinVersion: tls.VersionTLS12}
	if c.opts.TLSConfig != nil {
		tc = c.opts.TLSConfig.Clone()
	}
	tc.RootCAs = pool
	nc.rt = &guardTransport{c: &nc, base: nc.newTransport(tc)}
	return &nc, nil
}

// ExtraRootCAs 返回系统根证书加上 caPEM 中全部证书的证书池；caPEM 不含任何有效证书时报错。
func ExtraRootCAs(caPEM []byte) (*x509.CertPool, error) {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("CA 证书无效：需要 PEM 格式（-----BEGIN CERTIFICATE----- 开头）")
	}
	return pool, nil
}

func checkLimits(timeout time.Duration, maxBytes int64) error {
	return checkLimitsMax(timeout, MaxTimeout, maxBytes)
}

func checkLimitsMax(timeout, maxTimeout time.Duration, maxBytes int64) error {
	if timeout < 0 || timeout > maxTimeout {
		return fmt.Errorf("出站请求超时应在 0–%s 之间，当前为 %s", maxTimeout, timeout)
	}
	if maxBytes < 0 || maxBytes > MaxDownloadBytes {
		return fmt.Errorf("出站响应大小上限应在 0–%d 字节之间，当前为 %d", MaxDownloadBytes, maxBytes)
	}
	return nil
}

// Do 使用客户端默认的超时与响应大小上限发送请求。
func (c *Client) Do(ctx context.Context, req *http.Request) (*http.Response, error) {
	return c.DoWith(ctx, req, RequestOptions{})
}

// DoWith 发送请求。返回的响应 body 读取超过上限时返回 ErrResponseTooLarge；超时覆盖整个请求（含读取 body）；
// 设置了 IdleTimeout 时，两次读取之间的间隔超过它返回 ErrIdleTimeout。
func (c *Client) DoWith(ctx context.Context, req *http.Request, ro RequestOptions) (*http.Response, error) {
	timeout, maxTimeout, maxBytes := c.opts.Timeout, MaxTimeout, c.opts.MaxResponseBytes
	if ro.Stream {
		timeout, maxTimeout = c.opts.MaxStreamTimeout, c.opts.MaxStreamTimeout
	}
	if ro.Timeout != 0 {
		timeout = ro.Timeout
	}
	if ro.MaxResponseBytes != 0 {
		maxBytes = ro.MaxResponseBytes
	}
	if err := checkLimitsMax(timeout, maxTimeout, maxBytes); err != nil {
		return nil, err
	}
	total := int64(0)
	if ro.Stream {
		total = ro.MaxStreamTotalBytes
		if total == 0 {
			total = max(MaxStreamTotalBytes, maxBytes)
		}
		if total < 0 || total > MaxDownloadBytes {
			return nil, fmt.Errorf("流式响应总量上限应在 0–%d 字节之间，当前为 %d", MaxDownloadBytes, total)
		}
	}
	if ro.IdleTimeout < 0 {
		return nil, fmt.Errorf("出站请求空闲超时不能为负数：%s", ro.IdleTimeout)
	}
	parent, start := ctx, time.Now()
	// classify 把 http.Client.Timeout 触发的错误转换为 *TimeoutError（调用方取消、空闲超时除外）。
	classify := func(err error) error {
		if err == nil || parent.Err() != nil || errors.Is(err, ErrIdleTimeout) || time.Since(start) < timeout-10*time.Millisecond {
			return err
		}
		var ne net.Error
		if (errors.As(err, &ne) && ne.Timeout()) || errors.Is(err, context.DeadlineExceeded) {
			return &TimeoutError{Limit: timeout, Stream: ro.Stream, Err: err}
		}
		return err
	}
	var cancel context.CancelCauseFunc
	if ro.IdleTimeout > 0 {
		ctx, cancel = context.WithCancelCause(ctx)
	}
	hc := &http.Client{
		Transport: c.rt,
		Timeout:   timeout,
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) > MaxRedirects {
				return fmt.Errorf("重定向次数超过 %d 次", MaxRedirects)
			}
			return nil
		},
	}
	resp, err := hc.Do(req.WithContext(ctx))
	if err != nil {
		if cancel != nil {
			cancel(nil)
		}
		return nil, fmt.Errorf("出站请求 %s: %w", req.URL.Host, classify(err))
	}
	declaredMax := maxBytes
	if ro.Stream {
		declaredMax = total
	}
	if resp.ContentLength > declaredMax {
		_ = resp.Body.Close()
		if cancel != nil {
			cancel(nil)
		}
		return nil, fmt.Errorf("%w：声明长度 %d 字节，上限 %d 字节", ErrResponseTooLarge, resp.ContentLength, declaredMax)
	}
	if ro.Stream {
		resp.Body = &lineLimitedBody{rc: resp.Body, maxLine: maxBytes, left: total, total: total}
	} else {
		resp.Body = &limitedBody{rc: resp.Body, left: maxBytes}
	}
	if cancel != nil {
		resp.Body = newIdleBody(ctx, resp.Body, ro.IdleTimeout, cancel)
	}
	resp.Body = &timeoutBody{rc: resp.Body, classify: classify}
	return resp, nil
}

// timeoutBody 把读取响应体时的总超时错误转换为 *TimeoutError。
type timeoutBody struct {
	rc       io.ReadCloser
	classify func(error) error
}

func (b *timeoutBody) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if err != nil && err != io.EOF {
		err = b.classify(err)
	}
	return n, err
}

func (b *timeoutBody) Close() error { return b.rc.Close() }

// idleBody 在两次读取之间的间隔超过 idle 时取消请求（读取返回 ErrIdleTimeout）。
type idleBody struct {
	ctx    context.Context
	rc     io.ReadCloser
	idle   time.Duration
	timer  *time.Timer
	cancel context.CancelCauseFunc
}

func newIdleBody(ctx context.Context, rc io.ReadCloser, idle time.Duration, cancel context.CancelCauseFunc) *idleBody {
	b := &idleBody{ctx: ctx, rc: rc, idle: idle, cancel: cancel}
	b.timer = time.AfterFunc(idle, func() { cancel(ErrIdleTimeout) })
	return b
}

func (b *idleBody) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if errors.Is(context.Cause(b.ctx), ErrIdleTimeout) {
		return n, fmt.Errorf("%w（超过 %s 未收到数据）", ErrIdleTimeout, b.idle)
	}
	if n > 0 {
		b.timer.Reset(b.idle)
	}
	return n, err
}

func (b *idleBody) Close() error {
	b.timer.Stop()
	err := b.rc.Close()
	b.cancel(nil)
	return err
}

// dialContext 先解析主机名再按顺序连接解析出的地址，使日志能记录实际连接的 IP。
// 不检查目标地址：内网、回环、私有网段都允许（第 16.6 节、ADR-027）。
func (c *Client) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("无效的目标地址 %q: %w", addr, err)
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return nil, fmt.Errorf("无效的目标端口 %q", portStr)
	}
	var ips []netip.Addr
	if ip, perr := netip.ParseAddr(host); perr == nil {
		ips = []netip.Addr{ip}
	} else {
		ips, err = c.resolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, fmt.Errorf("解析主机 %s: %w", host, err)
		}
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("解析主机 %s: 没有可用的地址", host)
	}
	var errs []error
	for _, ip := range ips {
		conn, err := c.dial(ctx, network, netip.AddrPortFrom(ip.Unmap(), uint16(port)).String())
		if err == nil {
			return conn, nil
		}
		errs = append(errs, err)
	}
	return nil, errors.Join(errs...)
}

// guardTransport 对每一跳（包括重定向）检查协议、设置 User-Agent 并记录日志。
type guardTransport struct {
	c    *Client
	base http.RoundTripper
}

func (g *guardTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	c := g.c
	host := req.URL.Hostname()
	ctx := req.Context()
	start := time.Now()
	deny := func(reason string) (*http.Response, error) {
		err := &DeniedError{Host: host, Reason: reason}
		c.log.WarnContext(ctx, "出站请求被拒绝", "host", host, "reason", reason)
		return nil, err
	}
	switch req.URL.Scheme {
	case "https", "http":
	default:
		return deny("不支持的协议 " + req.URL.Scheme + "，只允许 http 和 https")
	}

	var mu sync.Mutex
	var remote string
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		mu.Lock()
		remote = info.Conn.RemoteAddr().String()
		mu.Unlock()
	}})
	out := req.Clone(ctx)
	out.Header.Set("User-Agent", c.userAgent)

	resp, err := g.base.RoundTrip(out)
	mu.Lock()
	ip := remote
	mu.Unlock()
	if err != nil {
		var de *DeniedError
		if errors.As(err, &de) {
			c.log.WarnContext(ctx, "出站请求被拒绝", "host", host, "reason", de.Reason)
		} else {
			c.log.WarnContext(ctx, "出站请求失败", "host", host, "ip", ip, "error", err.Error(),
				"duration_ms", time.Since(start).Milliseconds())
		}
		return nil, err
	}
	resp.Body = &loggedBody{rc: resp.Body, onClose: func(n int64) {
		c.log.InfoContext(ctx, "出站请求", "host", host, "ip", ip, "status", resp.StatusCode,
			"duration_ms", time.Since(start).Milliseconds(), "bytes", n)
	}}
	return resp, nil
}

// loggedBody 统计读取的字节数，关闭时记录一次日志。
type loggedBody struct {
	mu      sync.Mutex
	rc      io.ReadCloser
	n       int64
	once    sync.Once
	onClose func(n int64)
}

func (b *loggedBody) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	b.mu.Lock()
	b.n += int64(n)
	b.mu.Unlock()
	return n, err
}

func (b *loggedBody) Close() error {
	err := b.rc.Close()
	b.once.Do(func() {
		b.mu.Lock()
		n := b.n
		b.mu.Unlock()
		b.onClose(n)
	})
	return err
}

// limitedBody 在读取超过上限时中止并返回 ErrResponseTooLarge。
type limitedBody struct {
	rc       io.ReadCloser
	left     int64
	exceeded bool
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.exceeded {
		return 0, ErrResponseTooLarge
	}
	if int64(len(p)) > b.left+1 {
		p = p[:b.left+1]
	}
	n, err := b.rc.Read(p)
	if int64(n) > b.left {
		n = int(b.left)
		b.left = 0
		b.exceeded = true
		return n, ErrResponseTooLarge
	}
	b.left -= int64(n)
	return n, err
}

func (b *limitedBody) Close() error { return b.rc.Close() }

// lineLimitedBody 是流式响应的大小限制：单行（以 \n 或 \r 结束）不超过 maxLine，累计不超过 total。
type lineLimitedBody struct {
	rc      io.ReadCloser
	maxLine int64
	line    int64 // 当前行已读字节数
	left    int64 // 剩余总量
	total   int64
	err     error
}

func (b *lineLimitedBody) Read(p []byte) (int, error) {
	if b.err != nil {
		return 0, b.err
	}
	if int64(len(p)) > b.left+1 {
		p = p[:b.left+1]
	}
	n, err := b.rc.Read(p)
	if int64(n) > b.left {
		n = int(b.left)
		b.left = 0
		b.err = &ResponseTooLargeError{Limit: b.total, Stream: true, Total: true}
		return n, b.err
	}
	b.left -= int64(n)
	for i, c := range p[:n] {
		if c == '\n' || c == '\r' {
			b.line = 0
			continue
		}
		b.line++
		if b.line > b.maxLine {
			b.err = &ResponseTooLargeError{Limit: b.maxLine, Stream: true}
			return i, b.err
		}
	}
	return n, err
}

func (b *lineLimitedBody) Close() error { return b.rc.Close() }
