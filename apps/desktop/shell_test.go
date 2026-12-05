// The shell document origin: the brand-rewritten index, the shell's own
// assets, and authenticated forwarding to the Host (DSH web-document.ts).

package main

import (
	"bufio"
	"compress/gzip"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// upstreamDouble is the Host: it requires the session cookie and marks plugin
// bundles immutable.
func upstreamDouble(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cookie := r.Header.Get("Cookie"); !strings.Contains(cookie, "dsh-auth-test=token") {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, "authentication required")
			return
		}
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, "<html><head><title>DeepSeek Harness</title></head><body>host</body></html>")
		case "/assets/app.js":
			w.Header().Set("Content-Type", "text/javascript")
			w.Header().Set("Set-Cookie", "dsh-auth-test=token; Path=/")
			_, _ = io.WriteString(w, "console.log('host')")
		case "/plugins/pkg/client.js":
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			_, _ = io.WriteString(w, "export {}")
		default:
			_, _ = io.WriteString(w, "forwarded:"+r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// newShell starts a shell over an injected listener and returns it with its
// base URL.
func newShell(t *testing.T, upstream string) (*Shell, string) {
	t.Helper()
	origin, err := url.Parse(upstream)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	shell, err := NewShell(ShellOptions{Upstream: origin, Cookie: "dsh-auth-test=token", Listener: listener})
	if err != nil {
		t.Fatal(err)
	}
	if err := shell.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shell.Close(ctx)
	})
	return shell, shell.URL()
}

// fetch performs one GET against the shell.
func fetch(t *testing.T, base string, headers map[string]string) (*http.Response, string) {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, base, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response, string(body)
}

func TestShellServesTheBrandedDocument(t *testing.T) {
	upstream := upstreamDouble(t)
	_, base := newShell(t, upstream.URL)
	response, body := fetch(t, base, nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d; want 200", response.StatusCode)
	}
	if !strings.Contains(body, "<title>ZeoKeel</title>") || strings.Contains(body, "DeepSeek Harness") {
		t.Fatalf("document = %s; want the brand overlay", body)
	}
	if got := response.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("document cache-control = %q; want no-store", got)
	}
}

func TestShellServesItsOwnAssets(t *testing.T) {
	upstream := upstreamDouble(t)
	_, base := newShell(t, upstream.URL)
	origin := strings.TrimSuffix(base, "/")
	response, body := fetch(t, origin+FaviconPath, nil)
	if response.StatusCode != http.StatusOK || !strings.Contains(body, "<svg") {
		t.Fatalf("favicon = %d %q", response.StatusCode, body)
	}
	response, body = fetch(t, origin+ManifestPath, nil)
	if response.StatusCode != http.StatusOK || !strings.Contains(body, "ZeoKeel") {
		t.Fatalf("manifest = %d %q", response.StatusCode, body)
	}
}

func TestShellForwardsOtherRequestsWithTheHostCookie(t *testing.T) {
	upstream := upstreamDouble(t)
	_, base := newShell(t, upstream.URL)
	response, body := fetch(t, base+"assets/app.js", nil)
	if response.StatusCode != http.StatusOK || body != "console.log('host')" {
		t.Fatalf("asset = %d %q; want the forwarded script", response.StatusCode, body)
	}
	if cookies := response.Header.Values("Set-Cookie"); len(cookies) != 0 {
		t.Fatalf("the host cookie reached the page: %v", cookies)
	}
	response, body = fetch(t, base+"api/session/list", nil)
	if response.StatusCode != http.StatusOK || body != "forwarded:/api/session/list" {
		t.Fatalf("api = %d %q; want the forwarded path", response.StatusCode, body)
	}
}

func TestShellRelaysApplicationBytesDecoded(t *testing.T) {
	// The shipped Host compresses any response whose request advertises gzip.
	// The shell used to forward the renderer's Accept-Encoding *and* withhold
	// `content-encoding`, so the page received a gzip stream labelled as
	// JavaScript and the window never painted (SyntaxError: Invalid character
	// '\u001f'). The forwarded script must arrive as the bytes the page can run.
	const script = "console.log('compressed host asset')"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			w.Header().Set("Content-Type", "text/javascript")
			_, _ = io.WriteString(w, script)
			return
		}
		w.Header().Set("Content-Type", "text/javascript")
		w.Header().Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		_, _ = io.WriteString(gz, script)
		_ = gz.Close()
	}))
	t.Cleanup(upstream.Close)
	_, base := newShell(t, upstream.URL)

	response, body := fetch(t, base+"assets/index.js", map[string]string{"Accept-Encoding": "gzip, deflate"})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d; want 200", response.StatusCode)
	}
	if body != script {
		t.Fatalf("body = %q; want the decompressed script", body)
	}
	if got := response.Header.Get("Content-Encoding"); got != "" {
		t.Fatalf("content-encoding = %q; want the header withheld with the decoded body", got)
	}
}

func TestShellDoesNotForwardTheRendererAcceptEncoding(t *testing.T) {
	// The probe's byte-level invariant, at the unit boundary: whatever the
	// renderer advertises (`br, zstd, gzip` in the field) must not reach the
	// Host, because the Host would then answer with an encoding the page's
	// parser is not the audience for. The shell deletes the header, the proxy
	// transport asks for gzip on its own and decodes it, so the page receives
	// plain bytes — and a body without an encoding header.
	//
	// The upstream therefore sees at most the transport's own `gzip`; a `br` or
	// `zstd` token there means the renderer's header was forwarded.
	// A buffered channel rather than a slice: the handler runs on its own
	// goroutine, and the test must not depend on the HTTP round trip for its
	// happens-before.
	seen := make(chan string, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case seen <- r.Header.Get("Accept-Encoding"):
		default:
		}
		w.Header().Set("Content-Type", "text/javascript")
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			_, _ = io.WriteString(w, "console.log('plain')")
			return
		}
		w.Header().Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		_, _ = io.WriteString(gz, "console.log('decompressed')")
		_ = gz.Close()
	}))
	t.Cleanup(upstream.Close)
	_, base := newShell(t, upstream.URL)

	response, body := fetch(t, base+"assets/app.js", map[string]string{
		"Accept-Encoding": "br, zstd, gzip, deflate",
	})
	var encoding string
	select {
	case encoding = <-seen:
	default:
		t.Fatal("the upstream never saw the request")
	}
	for _, token := range []string{"br", "zstd", "deflate"} {
		if strings.Contains(encoding, token) {
			t.Fatalf("upstream Accept-Encoding = %q; the renderer's %q token was forwarded", encoding, token)
		}
	}
	if body != "console.log('decompressed')" {
		t.Fatalf("body = %q; want the decoded script", body)
	}
	if got := response.Header.Get("Content-Encoding"); got != "" {
		t.Fatalf("content-encoding = %q; want plain bytes labelled plain", got)
	}
}

func TestShellRelaysAnEncodingItCannotDecode(t *testing.T) {
	// Whatever the body is, the header that describes it travels with it: a
	// response the proxy's transport cannot decode must reach the page labelled
	// correctly rather than mislabelled as plain bytes.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "x-zeokeel")
		_, _ = io.WriteString(w, "opaque")
	}))
	t.Cleanup(upstream.Close)
	_, base := newShell(t, upstream.URL)
	response, _ := fetch(t, base+"assets/opaque.bin", nil)
	if got := response.Header.Get("Content-Encoding"); got != "x-zeokeel" {
		t.Fatalf("content-encoding = %q; want the response's own encoding relayed", got)
	}
}

func TestShellTunnelsWebSocketUpgrades(t *testing.T) {
	// The Host's live stream is a WebSocket at /api/*. The shell must hand the
	// switch through untouched: ReverseProxy compares the request's and the
	// response's Upgrade tokens after ModifyResponse, so a withheld `Upgrade`
	// header turns the stream into a 502 and the page never leaves its
	// "reconnecting" state.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		conn, buffered, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("upstream hijack: %v", err)
			return
		}
		defer conn.Close()
		_, _ = buffered.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		_ = buffered.Flush()
		payload := make([]byte, 4)
		if _, err := io.ReadFull(buffered, payload); err != nil {
			return
		}
		_, _ = buffered.Write(payload)
		_ = buffered.Flush()
	}))
	t.Cleanup(upstream.Close)
	shell, base := newShell(t, upstream.URL)

	conn, err := net.Dial("tcp", strings.TrimPrefix(strings.TrimSuffix(base, "/"), "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	_, _ = io.WriteString(conn, "GET /api/remote.mux HTTP/1.1\r\nHost: "+strings.TrimPrefix(shell.Origin(), "http://")+
		"\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\n"+
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")
	reader := bufio.NewReader(conn)
	status, err := reader.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	sawUpgrade, sawConnection := false, false
	if !strings.Contains(status, "101") {
		tail, _ := io.ReadAll(io.LimitReader(reader, 512))
		t.Fatalf("status = %q (%s); want a 101 protocol switch", strings.TrimSpace(status), tail)
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
		// The switch tokens must survive the response hook as well: the probe
		// (tools/desktop-probe/wscheck.py) reads the same two headers off the
		// wire, and a 101 missing them is a 101 no WebSocket client accepts.
		if name, value, ok := strings.Cut(strings.TrimSpace(line), ":"); ok {
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "upgrade":
				if !strings.EqualFold(strings.TrimSpace(value), "websocket") {
					t.Fatalf("101 upgrade = %q; want websocket", strings.TrimSpace(value))
				}
				sawUpgrade = true
			case "connection":
				if !strings.Contains(strings.ToLower(value), "upgrade") {
					t.Fatalf("101 connection = %q; want an upgrade token", strings.TrimSpace(value))
				}
				sawConnection = true
			}
		}
	}
	if !sawUpgrade || !sawConnection {
		t.Fatalf("101 headers = upgrade:%t connection:%t; both must be relayed", sawUpgrade, sawConnection)
	}
	if _, err := io.WriteString(conn, "ping"); err != nil {
		t.Fatal(err)
	}
	echo := make([]byte, 4)
	if _, err := io.ReadFull(reader, echo); err != nil {
		t.Fatalf("the switched connection did not carry bytes: %v", err)
	}
	if string(echo) != "ping" {
		t.Fatalf("echo = %q; want the tunnelled bytes", echo)
	}
}

func TestShellMarksPluginBundlesNoStore(t *testing.T) {
	upstream := upstreamDouble(t)
	_, base := newShell(t, upstream.URL)
	response, _ := fetch(t, base+"plugins/pkg/client.js", nil)
	if got := response.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("plugin cache-control = %q; want no-store", got)
	}
}

func TestShellRejectsForeignOrigins(t *testing.T) {
	upstream := upstreamDouble(t)
	_, base := newShell(t, upstream.URL)
	response, _ := fetch(t, base+"api/session/list", map[string]string{"Origin": "https://evil.example"})
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d; want 403 for a foreign origin", response.StatusCode)
	}
	response, _ = fetch(t, base+"api/session/list", map[string]string{"Origin": strings.TrimSuffix(base, "/")})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d; want the shell's own origin admitted", response.StatusCode)
	}
}

func TestShellRejectsNonLoopbackUpstream(t *testing.T) {
	origin, _ := url.Parse("http://example.com:8080")
	if _, err := NewShell(ShellOptions{Upstream: origin}); err == nil {
		t.Fatal("a non-loopback host origin must be refused")
	}
	if _, err := NewShell(ShellOptions{}); err == nil {
		t.Fatal("a missing host origin must be refused")
	}
}

func TestCaptureHostSessionCookieConsumesTheLauncherURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("token") != "launch" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "dsh-auth-" + strings.Repeat("a", 43), Value: "secret"})
		http.SetCookie(w, &http.Cookie{Name: "unrelated", Value: "keep"})
		_, _ = io.WriteString(w, "<html></html>")
	}))
	t.Cleanup(server.Close)
	cookie, err := CaptureHostSessionCookie(context.Background(), server.URL+"?token=launch", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(cookie, "dsh-auth-") || !strings.HasSuffix(cookie, "=secret") || strings.Contains(cookie, "unrelated") {
		t.Fatalf("cookie = %q; want only the dsh-auth cookie", cookie)
	}
}

func TestCaptureHostSessionCookieRejectsUnusableLaunchers(t *testing.T) {
	if _, err := CaptureHostSessionCookie(context.Background(), "http://example.com/?token=x", nil); err == nil {
		t.Fatal("a non-loopback launcher URL must be refused")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "<html></html>")
	}))
	t.Cleanup(server.Close)
	if _, err := CaptureHostSessionCookie(context.Background(), server.URL+"?token=x", nil); err == nil {
		t.Fatal("a host that issued no cookie must be reported")
	}
}
