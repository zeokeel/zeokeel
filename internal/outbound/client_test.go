package outbound

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeResolver 按表解析主机名。
type fakeResolver map[string][]string

func (f fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	ips, ok := f[host]
	if !ok {
		return nil, fmt.Errorf("no such host %s", host)
	}
	out := make([]netip.Addr, 0, len(ips))
	for _, s := range ips {
		out = append(out, netip.MustParseAddr(s))
	}
	return out, nil
}

// recordingDialer 记录实际拨号地址；redirect 非空时改为连接到该地址（模拟公网目标）。
type recordingDialer struct {
	mu       sync.Mutex
	addrs    []string
	redirect string
}

func (d *recordingDialer) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	d.mu.Lock()
	d.addrs = append(d.addrs, addr)
	d.mu.Unlock()
	target := addr
	if d.redirect != "" {
		target = d.redirect
	}
	var nd net.Dialer
	return nd.DialContext(ctx, network, target)
}

func (d *recordingDialer) dialed() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.addrs...)
}

func newTestClient(t *testing.T, o Options, d *recordingDialer, tlsSrv *httptest.Server) *Client {
	t.Helper()
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if tlsSrv != nil {
		o.TLSConfig = &tls.Config{RootCAs: tlsSrv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs}
	}
	c, err := New(o)
	require.NoError(t, err)
	if d != nil {
		c.dial = d.dial
	}
	return c
}

func get(t *testing.T, c *Client, url string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	require.NoError(t, err)
	return c.Do(context.Background(), req)
}

func portOf(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	require.NoError(t, err)
	return port
}

func requireDenied(t *testing.T, err error, reason string) {
	t.Helper()
	var de *DeniedError
	require.ErrorAs(t, err, &de, "应为 DeniedError：%v", err)
	assert.Contains(t, de.Error(), reason)
}

func TestNew_Validation(t *testing.T) {
	_, err := New(Options{Timeout: 31 * time.Second})
	assert.ErrorContains(t, err, "超时")
	_, err = New(Options{MaxResponseBytes: MaxDownloadBytes + 1})
	assert.ErrorContains(t, err, "响应大小")
	c, err := New(Options{})
	require.NoError(t, err)
	assert.Equal(t, DefaultTimeout, c.opts.Timeout)
	assert.Equal(t, int64(DefaultMaxResponseBytes), c.opts.MaxResponseBytes)
	assert.Equal(t, "zeokeel/dev", c.userAgent)
}

// security.outbound_allowlist 已废弃（ADR-027）：仍可传入（向后兼容），任何取值都不报错、不影响行为。
func TestAllowlist_DeprecatedIgnored(t *testing.T) {
	c, err := New(Options{Allowlist: []string{"*.corp.local", "", "10.1.2.0/24", "erp.corp.local"}})
	require.NoError(t, err)
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer plain.Close()
	resp, err := get(t, c, plain.URL)
	require.NoError(t, err)
	_ = resp.Body.Close()
}

func TestScheme_HTTPAndHTTPSOnly(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "plain")
	}))
	defer plain.Close()
	d := &recordingDialer{redirect: plain.Listener.Addr().String()}
	c := newTestClient(t, Options{Resolver: fakeResolver{"example.com": {"93.184.216.34"}}}, d, nil)
	resp, err := get(t, c, "http://example.com/")
	require.NoError(t, err, "http 不需要白名单")
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, "plain", string(b))
	assert.Equal(t, []string{"93.184.216.34:80"}, d.dialed())

	for _, u := range []string{"ftp://example.com/", "file:///etc/passwd", "gopher://example.com/"} {
		_, err = get(t, c, u)
		requireDenied(t, err, "协议")
	}
	assert.Len(t, d.dialed(), 1, "被拒绝的请求不应拨号")
}

// 企业部署的出站目标大多在内网（ADR-027）：私有网段、回环、链路本地与内网域名都允许。
func TestDial_PrivateAndLoopbackAllowed(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer plain.Close()
	d := &recordingDialer{redirect: plain.Listener.Addr().String()}
	c := newTestClient(t, Options{Resolver: fakeResolver{
		"erp.corp.local": {"10.0.0.5"},
		"llm.lan":        {"192.168.1.20"},
		"meta.test":      {"169.254.169.254"},
		"lo.test":        {"::ffff:127.0.0.1"},
		"v6.lan":         {"fd12::1"},
	}}, d, nil)
	for _, host := range []string{"erp.corp.local", "llm.lan", "meta.test", "lo.test", "v6.lan"} {
		resp, err := get(t, c, "http://"+host+":8080/")
		require.NoError(t, err, host)
		b, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, "ok", string(b), host)
	}
	assert.Equal(t, []string{"10.0.0.5:8080", "192.168.1.20:8080", "169.254.169.254:8080", "127.0.0.1:8080", "[fd12::1]:8080"}, d.dialed())
}

func TestDial_LoopbackLiteralAllowed(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()
	c := newTestClient(t, Options{}, nil, srv)
	resp, err := get(t, c, srv.URL)
	require.NoError(t, err)
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, "ok", string(b))
}

func TestDial_ResolverError(t *testing.T) {
	c := newTestClient(t, Options{Resolver: fakeResolver{}}, nil, nil)
	_, err := get(t, c, "https://unknown.test/")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "解析")
}

func TestDial_TriesResolvedAddressesInOrder(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.Header.Get("User-Agent")+"|"+r.Header.Get("Authorization")+"|"+r.Header.Get("Cookie"))
	}))
	defer srv.Close()
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	d := &recordingDialer{redirect: srv.Listener.Addr().String()}
	res := fakeResolver{"example.com": {"10.0.0.1", "93.184.216.34"}}
	var logBuf bytes.Buffer
	c := newTestClient(t, Options{Resolver: res, Version: "1.2.3", Logger: slog.New(slog.NewJSONHandler(&logBuf, nil))}, d, srv)

	resp, err := get(t, c, "https://example.com/path?q=secret")
	require.NoError(t, err)
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, "zeokeel/1.2.3||", string(b), "固定 User-Agent，不携带平台凭据")
	assert.Equal(t, []string{"10.0.0.1:443"}, d.dialed(), "连接解析出的第一个可用地址，不使用代理")

	logs := logBuf.String()
	assert.Contains(t, logs, `"host":"example.com"`)
	assert.Contains(t, logs, `"status":200`)
	assert.Contains(t, logs, `"bytes":15`)
	assert.Contains(t, logs, "duration_ms")
	assert.NotContains(t, logs, "secret", "不记录查询串与 body")
}

func TestDeniedRequestIsLogged(t *testing.T) {
	var logBuf bytes.Buffer
	c := newTestClient(t, Options{Logger: slog.New(slog.NewJSONHandler(&logBuf, nil))}, nil, nil)
	_, err := get(t, c, "ftp://files.test/")
	require.Error(t, err)
	assert.Contains(t, logBuf.String(), "files.test")
	assert.Contains(t, logBuf.String(), "协议")
}

func TestRedirects(t *testing.T) {
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var n int
		_, _ = fmt.Sscanf(r.URL.Path, "/r/%d", &n)
		switch {
		case r.URL.Path == "/private":
			http.Redirect(w, r, "http://inner.lan/", http.StatusFound)
		case r.URL.Path == "/ftp":
			http.Redirect(w, r, "ftp://inner.lan/x", http.StatusFound)
		case n > 0:
			http.Redirect(w, r, fmt.Sprintf("%s/r/%d", srvURL, n-1), http.StatusFound)
		default:
			_, _ = io.WriteString(w, "done")
		}
	}))
	defer srv.Close()
	srvURL = srv.URL
	d := &recordingDialer{redirect: srv.Listener.Addr().String()}
	c := newTestClient(t, Options{Resolver: fakeResolver{"inner.lan": {"10.0.0.1"}}}, d, nil)

	resp, err := get(t, c, srv.URL+"/r/3")
	require.NoError(t, err, "3 次重定向允许")
	_ = resp.Body.Close()

	_, err = get(t, c, srv.URL+"/r/4")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "重定向")

	resp, err = get(t, c, srv.URL+"/private")
	require.NoError(t, err, "重定向到内网地址允许")
	_ = resp.Body.Close()
	assert.Contains(t, d.dialed(), "10.0.0.1:80")

	_, err = get(t, c, srv.URL+"/ftp")
	requireDenied(t, err, "协议")
}

func TestTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	c := newTestClient(t, Options{Timeout: 100 * time.Millisecond}, nil, nil)
	start := time.Now()
	_, err := get(t, c, srv.URL)
	require.Error(t, err)
	assert.Less(t, time.Since(start), time.Second)

	c2 := newTestClient(t, Options{}, nil, nil)
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	start = time.Now()
	_, err = c2.DoWith(context.Background(), req, RequestOptions{Timeout: 100 * time.Millisecond})
	require.Error(t, err)
	assert.Less(t, time.Since(start), time.Second)

	_, err = c2.DoWith(context.Background(), req, RequestOptions{Timeout: 31 * time.Second})
	assert.ErrorContains(t, err, "超时")
	_, err = c2.DoWith(context.Background(), req, RequestOptions{MaxResponseBytes: MaxDownloadBytes + 1})
	assert.ErrorContains(t, err, "响应大小")
}

func TestResponseSizeLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := 0
		_, _ = fmt.Sscanf(r.URL.Query().Get("n"), "%d", &n)
		if r.URL.Query().Get("chunked") == "" {
			w.Header().Set("Content-Length", fmt.Sprint(n))
		} else {
			w.(http.Flusher).Flush()
		}
		_, _ = w.Write(bytes.Repeat([]byte("x"), n))
	}))
	defer srv.Close()
	c := newTestClient(t, Options{MaxResponseBytes: 1000}, nil, nil)

	resp, err := get(t, c, srv.URL+"/?n=1000")
	require.NoError(t, err)
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Len(t, b, 1000)
	_ = resp.Body.Close()

	_, err = get(t, c, srv.URL+"/?n=1001")
	assert.ErrorIs(t, err, ErrResponseTooLarge, "Content-Length 超限时直接报错")

	resp, err = get(t, c, srv.URL+"/?n=5000&chunked=1")
	require.NoError(t, err)
	_, err = io.ReadAll(resp.Body)
	assert.ErrorIs(t, err, ErrResponseTooLarge, "未声明长度时读取超限报错")
	_, err = resp.Body.Read(make([]byte, 10))
	assert.ErrorIs(t, err, ErrResponseTooLarge)
	_ = resp.Body.Close()

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/?n=3000", nil)
	resp, err = c.DoWith(context.Background(), req, RequestOptions{MaxResponseBytes: 5000})
	require.NoError(t, err, "单次请求可以放宽上限（文件下载）")
	_ = resp.Body.Close()
}

func TestDeniedErrorIsMatchable(t *testing.T) {
	err := fmt.Errorf("x: %w", &DeniedError{Host: "h", Reason: "r"})
	var de *DeniedError
	assert.True(t, errors.As(err, &de))
	assert.Equal(t, "出站请求被拒绝（h）：r", de.Error())
}

// trickle 返回一个先写 head、每隔 gap 再写一段、共 n 段的服务器。
func trickle(gap time.Duration, n int) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fl := w.(http.Flusher)
		_, _ = w.Write([]byte("head;"))
		fl.Flush()
		for i := 0; i < n; i++ {
			select {
			case <-time.After(gap):
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write([]byte("x"))
			fl.Flush()
		}
	}))
}

func TestIdleTimeout(t *testing.T) {
	c := newTestClient(t, Options{}, nil, nil)

	// 两次读之间的间隔超过 IdleTimeout：中止并返回 ErrIdleTimeout
	slow := trickle(2*time.Second, 1)
	defer slow.Close()
	req, _ := http.NewRequest(http.MethodGet, slow.URL, nil)
	resp, err := c.DoWith(context.Background(), req, RequestOptions{IdleTimeout: 100 * time.Millisecond})
	require.NoError(t, err)
	start := time.Now()
	_, err = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.ErrorIs(t, err, ErrIdleTimeout)
	assert.Less(t, time.Since(start), time.Second)

	// 持续有数据时，总时长可以超过 IdleTimeout
	steady := trickle(50*time.Millisecond, 6)
	defer steady.Close()
	req, _ = http.NewRequest(http.MethodGet, steady.URL, nil)
	resp, err = c.DoWith(context.Background(), req, RequestOptions{IdleTimeout: 200 * time.Millisecond})
	require.NoError(t, err)
	b, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.NoError(t, err)
	assert.Equal(t, "head;xxxxxx", string(b))

	_, err = c.DoWith(context.Background(), req, RequestOptions{IdleTimeout: -time.Second})
	assert.ErrorContains(t, err, "空闲超时")
}

func TestStreamTimeout(t *testing.T) {
	// 默认：流式请求的总超时上限同样是 MaxTimeout（行为不变）
	def := newTestClient(t, Options{}, nil, nil)
	req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:1/", nil)
	_, err := def.DoWith(context.Background(), req, RequestOptions{Stream: true, Timeout: 45 * time.Second})
	assert.ErrorContains(t, err, "超时")

	// 配置了 MaxStreamTimeout：流式请求的总超时可放宽到该值，非流式请求仍受 MaxTimeout 限制
	c := newTestClient(t, Options{MaxStreamTimeout: 10 * time.Minute}, nil, nil)
	_, err = c.DoWith(context.Background(), req, RequestOptions{Timeout: 45 * time.Second})
	assert.ErrorContains(t, err, "超时")
	_, err = c.DoWith(context.Background(), req, RequestOptions{Stream: true, Timeout: 11 * time.Minute})
	assert.ErrorContains(t, err, "超时")
	_, err = c.DoWith(context.Background(), req, RequestOptions{Stream: true, Timeout: 45 * time.Second})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "超时应在")

	// Stream 且未指定 Timeout 时使用 MaxStreamTimeout
	short := newTestClient(t, Options{MaxStreamTimeout: 150 * time.Millisecond}, nil, nil)
	slow := trickle(2*time.Second, 1)
	defer slow.Close()
	req, _ = http.NewRequest(http.MethodGet, slow.URL, nil)
	start := time.Now()
	resp, err := short.DoWith(context.Background(), req, RequestOptions{Stream: true})
	if err == nil {
		_, err = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
	}
	require.Error(t, err)
	assert.Less(t, time.Since(start), time.Second)

	_, err = New(Options{MaxStreamTimeout: MaxStreamTimeoutLimit + time.Second})
	assert.ErrorContains(t, err, "流式")
	_, err = New(Options{MaxStreamTimeout: -time.Second})
	assert.ErrorContains(t, err, "流式")
}
