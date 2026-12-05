// Port of DSH packages/web/web-fetch-http/tests/fetch-http.spec.ts, plus the
// end-to-end `web/listProviders` call through the real Gateway.

package webfetchhttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/packages/web/web"
)

var testLimits = HttpFetchLimits{
	MaxResponseBytes: 5_000_000,
	MaxBodyChars:     100_000,
	TimeoutMs:        5_000,
	MaxRedirects:     5,
	UserAgent:        "test-agent/1.0",
}

type fixture struct {
	t       *testing.T
	server  *httptest.Server
	base    string
	handler atomic.Pointer[http.HandlerFunc]
}

func newFixture(t *testing.T) *fixture {
	f := &fixture{t: t}
	f.handle(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Write([]byte("default"))
	})
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		(*f.handler.Load())(w, r)
	}))
	t.Cleanup(f.server.Close)
	f.base = f.server.URL
	return f
}

func (f *fixture) handle(h http.HandlerFunc) { f.handler.Store(&h) }

func (f *fixture) port() string {
	u, _ := url.Parse(f.base)
	return u.Port()
}

func provider(overrides ...func(*HttpFetchLimits)) *HttpFetchProvider {
	limits := testLimits
	for _, o := range overrides {
		o(&limits)
	}
	return NewHttpFetchProvider(limits)
}

func fetch(t *testing.T, p *HttpFetchProvider, u string) web.WebFetchResult {
	t.Helper()
	result, err := p.Fetch(context.Background(), web.WebFetchRequest{URL: u})
	if err != nil {
		t.Fatalf("fetch %s: %v", u, err)
	}
	return result
}

func codeOf(err error) string {
	var webErr *web.WebError
	if errors.As(err, &webErr) {
		return webErr.Code
	}
	return ""
}

func expectCode(t *testing.T, err error, code string, message ...string) {
	t.Helper()
	if codeOf(err) != code {
		t.Fatalf("error %v: code %q, want %q", err, codeOf(err), code)
	}
	if len(message) > 0 && err.Error() != message[0] {
		t.Fatalf("message %q, want %q", err.Error(), message[0])
	}
}

func fetchErr(p *HttpFetchProvider, u string) error {
	_, err := p.Fetch(context.Background(), web.WebFetchRequest{URL: u})
	return err
}

func plain(body string, status int, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		w.WriteHeader(status)
		// Flush the headers first so the body streams without a
		// Content-Length (as Node's res.end after writeHead).
		w.(http.Flusher).Flush()
		w.Write([]byte(body))
	}
}

func TestPolicyHelpers(t *testing.T) {
	if u, err := ParseFetchURL("https://example.com/preflight"); err != nil || u.Path != "/preflight" {
		t.Fatal(u, err)
	}
	if u, err := ValidateFetchURL("https://example.com/x"); err != nil || u.Hostname() != "example.com" {
		t.Fatal(u, err)
	}
	_, err := ValidateFetchURL("ftp://example.com")
	expectCode(t, err, "WEB_INVALID_URL", `unsupported URL scheme "ftp:" (only http and https are allowed)`)
	_, err = ValidateFetchURL("not a url")
	expectCode(t, err, "WEB_INVALID_URL")
	_, err = ValidateFetchURL("https://user:pass@example.com")
	expectCode(t, err, "WEB_BLOCKED_URL")
	prefix := "https://example.com/"
	exact := prefix + strings.Repeat("a", WebFetchMaxURLLength-len(prefix))
	if u, err := ValidateFetchURL(exact); err != nil || u.String() != exact {
		t.Fatal(u, err)
	}
	_, err = ValidateFetchURL(exact + "a")
	expectCode(t, err, "WEB_INVALID_URL")

	for input, want := range map[string]string{
		"text/html; charset=utf-8": "html", "application/xhtml+xml": "html", "text/plain": "text",
		"application/json": "text", "image/png": "", "": "",
	} {
		if got := ClassifyContentType(input); got != want {
			t.Fatalf("classify %q = %q", input, got)
		}
	}

	parse := func(s string) *url.URL { u, _ := url.Parse(s); return u }
	if !IsSameOrigin(parse("https://a.com/x"), parse("https://a.com/y")) ||
		IsSameOrigin(parse("https://a.com"), parse("https://b.com")) ||
		IsSameOrigin(parse("http://a.com"), parse("https://a.com")) {
		t.Fatal("origin comparison")
	}

	if c, ok := ParseCharset("text/html; charset=UTF-8"); !ok || c != "utf-8" {
		t.Fatal(c)
	}
	if c, ok := ParseCharset(`text/plain; charset="iso-8859-1"`); !ok || c != "iso-8859-1" {
		t.Fatal(c)
	}
	if _, ok := ParseCharset("text/plain"); ok {
		t.Fatal("no charset")
	}
}

func TestDecoderForCharset(t *testing.T) {
	if d, err := DecoderForCharset("", false); err != nil || d.Encoding != "utf-8" || d.Fatal {
		t.Fatal(d, err)
	}
	if d, err := DecoderForCharset("iso-8859-1", true); err != nil || d.Encoding != "windows-1252" {
		t.Fatal(d, err)
	}
	if d, err := DecoderForCharset("gb2312", true); err != nil || d.Encoding != "gbk" {
		t.Fatal(d, err)
	}
	if d, err := DecoderForCharset("utf-8", true); err != nil || d.Fatal {
		t.Fatal(d, err)
	}
	_, err := DecoderForCharset("not-a-charset", true)
	expectCode(t, err, "WEB_UNSUPPORTED_CONTENT_TYPE", `unsupported charset "not-a-charset"`)
	for _, charset := range []string{"utf-8,gbk", "gbk,utf8", "not-a-charset, utf-8", "utf-8 utf8"} {
		d, err := DecoderForCharset(charset, true)
		if err != nil || d.Encoding != "utf-8" || !d.Fatal {
			t.Fatalf("%s: %v %v", charset, d, err)
		}
	}
	for _, charset := range []string{"gb2312,gbk", "windows-1252,gbk", ","} {
		_, err := DecoderForCharset(charset, true)
		expectCode(t, err, "WEB_UNSUPPORTED_CONTENT_TYPE")
	}
}

func TestSuccess(t *testing.T) {
	f := newFixture(t)
	f.handle(plain("hello world", 200, "text/plain"))
	result := fetch(t, provider(), f.base)
	if !provider().Available() || result.StatusCode != 200 || result.Body != (web.WebFetchBody{Kind: "text", Content: "hello world"}) || result.Truncated {
		t.Fatal(result)
	}
	if result.URL != f.base+"/" {
		t.Fatalf("url %q", result.URL)
	}

	f.handle(plain("<h1>hi</h1>", 200, "text/html"))
	if result := fetch(t, provider(), f.base); result.Body != (web.WebFetchBody{Kind: "html", Content: "<h1>hi</h1>"}) {
		t.Fatal(result)
	}

	var seen atomic.Value
	f.handle(func(w http.ResponseWriter, r *http.Request) {
		seen.Store(r.UserAgent())
		plain("ok", 200, "text/plain")(w, r)
	})
	fetch(t, provider(), f.base)
	if seen.Load() != "test-agent/1.0" {
		t.Fatal(seen.Load())
	}

	f.handle(plain("nope", 404, "text/plain"))
	if result := fetch(t, provider(), f.base); result.StatusCode != 404 || result.Body.Content != "nope" {
		t.Fatal(result)
	}
}

func TestCaps(t *testing.T) {
	f := newFixture(t)
	f.handle(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Content-Length", "999999")
		w.Write([]byte(strings.Repeat("x", 999999)))
	})
	expectCode(t, fetchErr(provider(func(l *HttpFetchLimits) { l.MaxResponseBytes = 10 }), f.base), "WEB_FETCH_TOO_LARGE")

	f.handle(plain("abcdefghij", 200, "text/plain"))
	if r := fetch(t, provider(func(l *HttpFetchLimits) { l.MaxResponseBytes = 4 }), f.base); r.Body.Content != "abcd" || !r.Truncated {
		t.Fatal(r)
	}
	f.handle(plain("abcd", 200, "text/plain"))
	if r := fetch(t, provider(func(l *HttpFetchLimits) { l.MaxResponseBytes = 4 }), f.base); r.Body.Content != "abcd" || r.Truncated {
		t.Fatal(r)
	}
	f.handle(plain("abcdefghij", 200, "text/plain"))
	if r := fetch(t, provider(func(l *HttpFetchLimits) { l.MaxBodyChars = 3 }), f.base); r.Body.Content != "abc" || !r.Truncated {
		t.Fatal(r)
	}
	f.handle(plain("binary", 200, "image/png"))
	expectCode(t, fetchErr(provider(), f.base), "WEB_UNSUPPORTED_CONTENT_TYPE")
	f.handle(func(w http.ResponseWriter, _ *http.Request) {
		w.Header()["Content-Type"] = nil // suppress sniffing
		w.Write([]byte("no type"))
	})
	expectCode(t, fetchErr(provider(), f.base), "WEB_UNSUPPORTED_CONTENT_TYPE", `unsupported content type "unknown"`)
	f.handle(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Content-Length", "5")
		w.Write([]byte("sized"))
	})
	if r := fetch(t, provider(), f.base); r.Body.Content != "sized" {
		t.Fatal(r)
	}
	f.handle(plain("caf\xe9", 200, "text/plain; charset=iso-8859-1"))
	if r := fetch(t, provider(), f.base); r.Body.Content != "café" {
		t.Fatal(r)
	}
	f.handle(plain("x", 200, "text/plain; charset=not-a-charset"))
	expectCode(t, fetchErr(provider(), f.base), "WEB_UNSUPPORTED_CONTENT_TYPE")
}

const notUTF8 = "response body is not valid UTF-8 for the malformed charset declaration"

func TestCharsetRecovery(t *testing.T) {
	f := newFixture(t)
	for _, charset := range []string{"utf-8,gbk", "gbk,utf8", "not-a-charset, utf-8"} {
		html := `<meta charset="UTF-8"><p>你好</p>`
		f.handle(plain(html, 200, "text/html; charset="+charset))
		if r := fetch(t, provider(), f.base); r.Body != (web.WebFetchBody{Kind: "html", Content: html}) || r.Truncated {
			t.Fatal(charset, r)
		}
	}
	for _, c := range []struct {
		charset string
		bytes   string
	}{
		{"gbk,utf-8", "\xE4\xB8"}, {"gbk,utf-8", "\xE4"}, {"gbk,utf-8", "\x81\x20"},
		{"gbk,utf-8", "\xD6\xD0\xCE\xC4"}, {"not-a-charset,utf-8", "\xD6\xD0\xCE\xC4"}, {"utf8,utf-8", "\x81\x20"},
	} {
		f.handle(plain(c.bytes, 200, "text/plain; charset="+c.charset))
		expectCode(t, fetchErr(provider(), f.base), "WEB_UNSUPPORTED_CONTENT_TYPE", notUTF8)
	}
	for _, charset := range []string{"gb2312,gbk", "windows-1252,gbk"} {
		f.handle(plain("\xD6\xD0\xCE\xC4", 200, "text/plain; charset="+charset))
		expectCode(t, fetchErr(provider(), f.base), "WEB_UNSUPPORTED_CONTENT_TYPE", fmt.Sprintf("unsupported charset %q", charset))
	}
	// keeps single-label GBK decoding
	f.handle(plain("\xD6\xD0\xCE\xC4", 200, "text/plain; charset=gbk"))
	if r := fetch(t, provider(), f.base); r.Body.Content != "中文" {
		t.Fatalf("%q", r.Body.Content)
	}

	f.handle(plain("\xE4\xB8", 200, "text/plain; charset=utf-8"))
	if r := fetch(t, provider(), f.base); r.Body.Content != "�" {
		t.Fatalf("%q", r.Body.Content)
	}
	for _, c := range []struct {
		body      string
		max       float64
		truncated bool
	}{{"中文", 5, true}, {"中文", 3, true}, {"中", 3, false}} {
		f.handle(plain(c.body, 200, "text/plain; charset=gbk,utf-8"))
		r := fetch(t, provider(func(l *HttpFetchLimits) { l.MaxResponseBytes = c.max }), f.base)
		if r.Body.Content != "中" || r.Truncated != c.truncated {
			t.Fatal(c, r)
		}
	}
	f.handle(plain("\xE4\xB8", 200, "text/plain; charset=gbk,utf-8"))
	expectCode(t, fetchErr(provider(func(l *HttpFetchLimits) { l.MaxResponseBytes = 2 }), f.base), "WEB_UNSUPPORTED_CONTENT_TYPE", notUTF8)
	f.handle(plain("\x81\x20\x61", 200, "text/plain; charset=gbk,utf-8"))
	expectCode(t, fetchErr(provider(func(l *HttpFetchLimits) { l.MaxResponseBytes = 2 }), f.base), "WEB_UNSUPPORTED_CONTENT_TYPE", notUTF8)
	f.handle(plain(strings.Repeat("©", 1000), 200, "text/plain; charset=gbk,utf-8"))
	if r := fetch(t, provider(), f.base); r.Body.Content != strings.Repeat("©", 1000) {
		t.Fatal("©")
	}
}

func counter(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("n"))
	return n
}

func TestRedirects(t *testing.T) {
	f := newFixture(t)
	f.handle(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			w.Header().Set("Location", "/end")
			w.WriteHeader(302)
			return
		}
		plain("arrived", 200, "text/plain")(w, r)
	})
	if r := fetch(t, provider(), f.base+"/start"); r.Body.Content != "arrived" || r.URL != f.base+"/end" {
		t.Fatal(r)
	}

	redirect := func(location string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Location", location); w.WriteHeader(302) }
	}
	f.handle(redirect("https://example.com/"))
	expectCode(t, fetchErr(provider(), f.base), "WEB_REDIRECT_BLOCKED", "cross-origin redirect to https://example.com is not followed automatically; retry against that URL directly")
	f.handle(redirect("http://user:pass@127.0.0.1:" + f.port() + "/"))
	expectCode(t, fetchErr(provider(), f.base), "WEB_BLOCKED_URL")

	var requests atomic.Int32
	f.handle(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		redirect(fmt.Sprintf("/?n=%d", counter(r)+1))(w, r)
	})
	expectCode(t, fetchErr(provider(func(l *HttpFetchLimits) { l.MaxRedirects = 2 }), f.base+"/?n=0"), "WEB_REDIRECT_BLOCKED", "exceeded the maximum of 2 redirects")
	if requests.Load() != 3 {
		t.Fatal(requests.Load())
	}

	requests.Store(0)
	f.handle(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if counter(r) >= 2 {
			plain("landed", 200, "text/plain")(w, r)
			return
		}
		redirect(fmt.Sprintf("/?n=%d", counter(r)+1))(w, r)
	})
	if r := fetch(t, provider(func(l *HttpFetchLimits) { l.MaxRedirects = 2 }), f.base+"/?n=0"); r.Body.Content != "landed" || requests.Load() != 3 {
		t.Fatal(r, requests.Load())
	}

	f.handle(func(w http.ResponseWriter, r *http.Request) {
		if counter(r) == 0 {
			redirect("/?n=1")(w, r)
			return
		}
		redirect("https://example.com/")(w, r)
	})
	expectCode(t, fetchErr(provider(func(l *HttpFetchLimits) { l.MaxRedirects = 1 }), f.base+"/?n=0"), "WEB_REDIRECT_BLOCKED", "exceeded the maximum of 1 redirects")

	f.handle(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/r" {
			redirect("/done")(w, r)
			return
		}
		plain("direct", 200, "text/plain")(w, r)
	})
	zero := provider(func(l *HttpFetchLimits) { l.MaxRedirects = 0 })
	expectCode(t, fetchErr(zero, f.base+"/r"), "WEB_REDIRECT_BLOCKED")
	if r := fetch(t, zero, f.base+"/done"); r.Body.Content != "direct" {
		t.Fatal(r)
	}

	f.handle(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(302) })
	expectCode(t, fetchErr(provider(), f.base), "WEB_PROVIDER_ERROR", "redirect response (HTTP 302) without a Location header")

	f.handle(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/a" {
			w.Header().Set("Location", "b")
			w.WriteHeader(301)
			return
		}
		plain("landed", 200, "text/plain")(w, r)
	})
	if r := fetch(t, provider(), f.base+"/a"); r.Body.Content != "landed" {
		t.Fatal(r)
	}
}

func TestInvalidURLsAndAbort(t *testing.T) {
	f := newFixture(t)
	for _, host := range []string{"localhost", "127.0.0.1"} {
		if r := fetch(t, provider(), "http://"+host+":"+f.port()+"/"); r.Body != (web.WebFetchBody{Kind: "text", Content: "default"}) {
			t.Fatal(host, r)
		}
	}
	expectCode(t, fetchErr(provider(), "ftp://example.com"), "WEB_INVALID_URL")
	expectCode(t, fetchErr(provider(), "http://user:pass@127.0.0.1/"), "WEB_BLOCKED_URL")

	aborted, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := provider().Fetch(aborted, web.WebFetchRequest{URL: f.base})
	expectCode(t, err, "WEB_ABORTED")

	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	f.handle(func(http.ResponseWriter, *http.Request) { <-release })
	inflight, cancel := context.WithCancel(context.Background())
	time.AfterFunc(30*time.Millisecond, cancel)
	_, err = provider().Fetch(inflight, web.WebFetchRequest{URL: f.base})
	expectCode(t, err, "WEB_ABORTED")

	expectCode(t, fetchErr(provider(func(l *HttpFetchLimits) { l.TimeoutMs = 50 }), f.base), "WEB_FETCH_TIMEOUT", "web fetch timed out")

	f.handle(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Content-Length", "100")
		w.Write([]byte("partial"))
		w.(http.Flusher).Flush()
		<-release
	})
	expectCode(t, fetchErr(provider(func(l *HttpFetchLimits) { l.TimeoutMs = 80 }), f.base), "WEB_FETCH_TIMEOUT")

	closing, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer closing.Close()
	go func() {
		for {
			conn, err := closing.Accept()
			if err != nil {
				return
			}
			go func() {
				buffer := make([]byte, 1024)
				conn.Read(buffer)
				conn.Close()
			}()
		}
	}()
	expectCode(t, fetchErr(provider(), "http://"+closing.Addr().String()+"/"), "WEB_FETCH_CONNECTION_INTERRUPTED",
		"web fetch failed: the connection was interrupted (UND_ERR_SOCKET): other side closed")
}

func TestBodyCancellationOnErrorPaths(t *testing.T) {
	f := newFixture(t)
	respondWithOpenBody := func(status int, headers map[string]string) chan struct{} {
		closed := make(chan struct{})
		f.handle(func(w http.ResponseWriter, r *http.Request) {
			for k, v := range headers {
				w.Header().Set(k, v)
			}
			w.WriteHeader(status)
			w.Write([]byte("unfinished"))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			close(closed)
		})
		return closed
	}
	await := func(closed chan struct{}) {
		select {
		case <-closed:
		case <-time.After(5 * time.Second):
			t.Fatal("connection not closed")
		}
	}
	closed := respondWithOpenBody(302, map[string]string{"Location": "https://elsewhere.test/"})
	expectCode(t, fetchErr(provider(), f.base), "WEB_REDIRECT_BLOCKED")
	await(closed)
	for _, charset := range []string{"not-a-charset", "gb2312,gbk", "windows-1252,gbk"} {
		closed := respondWithOpenBody(200, map[string]string{"Content-Type": "text/plain; charset=" + charset})
		expectCode(t, fetchErr(provider(), f.base), "WEB_UNSUPPORTED_CONTENT_TYPE")
		await(closed)
	}
	closed = respondWithOpenBody(302, map[string]string{})
	expectCode(t, fetchErr(provider(), f.base), "WEB_PROVIDER_ERROR")
	await(closed)
}

func mount(t *testing.T, config map[string]any) (cordis.Context, *cordis.Fiber, error) {
	t.Helper()
	os.Unsetenv("ZEOKEEL_WEB_FETCH_PROVIDER")
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(&web.Plugin{}, map[string]any{"fetchProvider": LocalFetchProviderID}); err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(&Plugin{}, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	return root, fiber, err
}

func TestPluginRegistration(t *testing.T) {
	f := newFixture(t)
	root, fiber, err := mount(t, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	runtime, _ := cordis.Get(root, web.Key)
	if r, err := runtime.Fetch(context.Background(), web.WebFetchRequest{URL: f.base + "/"}); err != nil || r.StatusCode != 200 {
		t.Fatal(r, err)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	_, err = runtime.Fetch(context.Background(), web.WebFetchRequest{URL: f.base + "/"})
	expectCode(t, err, "WEB_PROVIDER_CONFIGURED_MISSING")

	for config, want := range map[string]string{
		`{"maxResponseBytes":-1}`:  "maxResponseBytes must be a positive finite number",
		`{"timeoutMs":0}`:          "timeoutMs must be a positive finite number",
		`{"timeoutMs":2147483648}`: "timeoutMs must be no greater than 2147483647",
		`{"maxRedirects":1.5}`:     "maxRedirects must be a non-negative integer",
		`{"maxRedirects":-1}`:      "maxRedirects must be a non-negative integer",
	} {
		var value map[string]any
		json.Unmarshal([]byte(config), &value)
		_, _, err := mount(t, value)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v", config, err)
		}
	}

	root, _, err = mount(t, map[string]any{"maxRedirects": 0})
	if err != nil {
		t.Fatal(err)
	}
	runtime, _ = cordis.Get(root, web.Key)
	if r, err := runtime.Fetch(context.Background(), web.WebFetchRequest{URL: f.base + "/"}); err != nil || r.StatusCode != 200 {
		t.Fatal(r, err)
	}
}

// TestE2EListProviders lists the `http` fetch provider through the real
// Gateway; the entry is byte-equal to the DSH reference trace.
func TestE2EListProviders(t *testing.T) {
	os.Unsetenv("ZEOKEEL_WEB_FETCH_PROVIDER")
	h := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: &web.Plugin{}, Config: map[string]any{"fetchProvider": "http"}},
		gatewaytest.Step{Plugin: &Plugin{}, Config: map[string]any{}},
	)
	status, body := h.Call(t, "web/listProviders", `{}`)
	want := gatewaytest.Value(`{"search":[],"fetch":[` + traceHTTPEntry(t) + `]}`)
	if status != 200 || body != want {
		t.Fatalf("%d %s\nwant %s", status, body, want)
	}
}

// traceHTTPEntry is the `http` fetch entry of the first web/listProviders
// response in the DSH reference trace, re-serialized compactly.
func traceHTTPEntry(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../../testdata/dsh/boot-empty-home.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.Contains(line, `"/api/web/listProviders"`) {
			continue
		}
		var record struct {
			ResBody struct {
				Result struct {
					Value struct {
						Fetch []json.RawMessage `json:"fetch"`
					} `json:"value"`
				} `json:"result"`
			} `json:"resBody"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		for _, entry := range record.ResBody.Result.Value.Fetch {
			if strings.Contains(string(entry), `"id":"http"`) {
				// The trace line is compact, so the entry is verbatim.
				return string(entry)
			}
		}
	}
	t.Fatal("no http entry in the trace")
	return ""
}
