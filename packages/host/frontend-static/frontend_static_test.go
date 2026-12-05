// Port of DSH packages/host/frontend-static/tests/frontend-static.spec.ts.
//
// DSH composes credentials, webserver, client-connection, the token provider,
// and this plugin through the Loader. client-connection is not ported yet, so
// these tests mount a stand-in that answers `webserver/authorize` the way
// Connection does (anonymous → allow; required → its registered verifier's
// Peer, else 401) and provide a `connection` service so the inject gate opens.
// The full token composition is exercised in
// packages/host/authentication-token/integration_test.go.

package frontendstatic

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

type testPeer struct {
	id     string
	ctx    cordis.Context
	signal context.Context
	cancel context.CancelFunc
}

func newTestPeer(ctx cordis.Context, id string) *testPeer {
	signal, cancel := context.WithCancel(context.Background())
	return &testPeer{id: id, ctx: ctx, signal: signal, cancel: cancel}
}

func (p *testPeer) ID() webserver.PeerID           { return webserver.PeerID(p.id) }
func (p *testPeer) Ctx() cordis.Context            { return p.ctx }
func (p *testPeer) Principal() webserver.Principal { return webserver.OwnerPrincipal() }
func (p *testPeer) Signal() context.Context        { return p.signal }
func (p *testPeer) Interactions() string           { return "answer" }
func (p *testPeer) Dispose() error                 { p.cancel(); return nil }

// standInConnection admits required requests through verify.
type standInConnection struct {
	mu       sync.Mutex
	attempts int
	verify   func(*webserver.WebAuthRequest) (webserver.PeerScope, error)
}

func (c *standInConnection) Name() string { return "connection-stand-in" }

func (c *standInConnection) Activate(ctx cordis.Context, _ cordis.Value) error {
	if _, err := ctx.Provide(cordis.NewServiceKey[*standInConnection]("connection"), c); err != nil {
		return err
	}
	_, err := webserver.OnAuthorize(ctx, func(request *webserver.WebAuthRequest, policy webserver.WebAuthPolicy) (*webserver.WebAdmission, error) {
		if policy == webserver.AuthAnonymous {
			admission := webserver.Allow(nil)
			return &admission, nil
		}
		c.mu.Lock()
		c.attempts++
		verify := c.verify
		c.mu.Unlock()
		peer, err := verify(request)
		if err != nil {
			admission := webserver.Deny(http.StatusServiceUnavailable)
			return &admission, nil
		}
		if peer == nil {
			admission := webserver.Deny(http.StatusUnauthorized)
			return &admission, nil
		}
		admission := webserver.Allow(peer)
		return &admission, nil
	})
	return err
}

func (c *standInConnection) setVerify(verify func(*webserver.WebAuthRequest) (webserver.PeerScope, error)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.verify = verify
}

func (c *standInConnection) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.attempts
}

type composition struct {
	root       cordis.Context
	server     *webserver.WebServer
	dist       fstest.MapFS
	connection *standInConnection
	frontend   *cordis.Fiber
	page       *testPeer
}

func loadComposition(t *testing.T) *composition {
	t.Helper()
	dist := fstest.MapFS{
		"dist/web/index.html":           {Data: []byte("<head></head><body>shell</body>")},
		"dist/web/app.js":               {Data: []byte("export {}")},
		"dist/web/preview.html":         {Data: []byte("<body>preview</body>")},
		"dist/web/blob.bin":             {Data: []byte("BLOB")},
		"dist/web/manifest.webmanifest": {Data: []byte("{}")},
		"dist/web/icon-192.png":         {Data: []byte("PNG")},
		"dist/web/empty":                {Mode: fs.ModeDir},
		"dist/outside.txt":              {Data: []byte("outside")},
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	page := newTestPeer(root, "page")
	connection := &standInConnection{verify: func(request *webserver.WebAuthRequest) (webserver.PeerScope, error) {
		if request.Headers.Get("Cookie") == "session=valid" {
			return page, nil
		}
		return nil, nil
	}}
	frontend, err := root.Plugin(&Plugin{FS: dist}, map[string]any{"distIndex": "dist/web/index.html"})
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0}},
		{connection, nil},
	} {
		if _, err := root.Plugin(step.plugin, step.config); err != nil {
			t.Fatal(err)
		}
	}
	if frontend.State() != cordis.Active {
		t.Fatalf("frontend-static state %v: %v", frontend.State(), frontend.Error())
	}
	server, _ := root.Get(webserver.Key)
	return &composition{root: root, server: server, dist: dist, connection: connection, frontend: frontend, page: page}
}

type result struct {
	status      int
	contentType string
	hasType     bool
	body        string
	header      http.Header
}

func (c *composition) request(t *testing.T, method, path string, header http.Header) result {
	t.Helper()
	port, _ := c.server.Port()
	req, err := http.NewRequest(method, "http://127.0.0.1:"+strconv.Itoa(port)+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.URL.Opaque = ""
	for k, v := range header {
		req.Header[k] = v
	}
	res, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	_, hasType := res.Header["Content-Type"]
	return result{status: res.StatusCode, contentType: res.Header.Get("Content-Type"), hasType: hasType, body: string(body), header: res.Header}
}

func (c *composition) get(t *testing.T, path string) result {
	t.Helper()
	return c.request(t, http.MethodGet, path, nil)
}

var authenticated = http.Header{"Cookie": {"session=valid"}}

func expect(t *testing.T, got result, status int, contentType string, body string) {
	t.Helper()
	if got.status != status || got.contentType != contentType || got.body != body {
		t.Fatalf("got %d %q %q, want %d %q %q", got.status, got.contentType, got.body, status, contentType, body)
	}
}

func TestServesExplicitIndexEntriesAndFilesWhilePreservingHTTPErrorSemantics(t *testing.T) {
	c := loadComposition(t)
	unauthorized := c.get(t, "/")
	if unauthorized.status != 401 || unauthorized.hasType || unauthorized.body != "unauthorized" {
		t.Fatalf("got %+v", unauthorized)
	}
	expect(t, c.get(t, "/app.js"), 200, "text/javascript; charset=utf-8", "export {}")
	expect(t, c.get(t, "/manifest.webmanifest"), 200, "application/manifest+json", "{}")
	expect(t, c.get(t, "/icon-192.png"), 200, "image/png", "PNG")
	expect(t, c.request(t, "HEAD", "/app.js", nil), 200, "text/javascript; charset=utf-8", "")
	c.dist["dist/web/app.js"] = &fstest.MapFile{Data: []byte("export const rebuilt = true")}
	expect(t, c.get(t, "/app.js"), 200, "text/javascript; charset=utf-8", "export const rebuilt = true")
	expect(t, c.get(t, "/blob.bin"), 200, "application/octet-stream", "BLOB")

	untap := c.server.TapIndex(func(html string) string {
		return strings.Replace(html, "<head>", "<head><script>window.__T__=1</script>", 1)
	})
	var renderedFor []webserver.PeerScope
	offRows, _ := webserver.OnIndexInject(c.root, func(table *webserver.IndexInjectionTable, peer webserver.PeerScope) {
		renderedFor = append(renderedFor, peer)
		table.Push(webserver.ScriptPreloadRow("plugins/boot.js"))
	})
	if got := c.get(t, "/index.html?token=ordinary-query"); got.status != 401 {
		t.Fatalf("got %d", got.status)
	}
	baseTag := regexp.MustCompile(`<base\b`)
	for _, path := range []string{"/", "/index.html", "/?view=test", "/index.html?token=ordinary-query"} {
		got := c.request(t, "GET", path, authenticated)
		if got.status != 200 || got.contentType != "text/html; charset=utf-8" || !strings.Contains(got.body, "__T__") || !strings.Contains(got.body, "shell") {
			t.Fatalf("%s: %+v", path, got)
		}
		if len(baseTag.FindAllString(got.body, -1)) != 1 {
			t.Fatalf("%s: base count in %s", path, got.body)
		}
		base := strings.Index(got.body, `<base href="./">`)
		if base > strings.Index(got.body, `<link rel="preload" as="script" href="plugins/boot.js">`) || base > strings.Index(got.body, "<script>window.__T__=1</script>") {
			t.Fatalf("%s: base after rows in %s", path, got.body)
		}
		if got.header.Get("Cache-Control") != "" || got.header.Get("Etag") != "" {
			t.Fatalf("%s: index carried cache headers", path)
		}
	}
	if len(renderedFor) != 4 || renderedFor[0] != webserver.PeerScope(c.page) || renderedFor[3] != webserver.PeerScope(c.page) {
		t.Fatalf("renderedFor %v", renderedFor)
	}
	offRows.Dispose()
	expect(t, c.request(t, "HEAD", "/", authenticated), 200, "text/html; charset=utf-8", "")
	untap()
	if got := c.request(t, "GET", "/", authenticated); strings.Contains(got.body, "__T__") {
		t.Fatal("tap survived removal")
	}

	delete(c.dist, "dist/web/index.html")
	for _, path := range []string{"/", "/index.html"} {
		get := c.request(t, "GET", path, authenticated)
		head := c.request(t, "HEAD", path, authenticated)
		if get.status != 404 || get.hasType || get.body != "" || head.status != 404 || head.body != "" {
			t.Fatalf("%s: %+v %+v", path, get, head)
		}
	}
	for _, path := range []string{"/no/such/route", "/empty", "/app.js/child", "/missing.js", "/missing.css", "/missing.mjs", "/missing.js.map", "/missing.webmanifest", "/missing.manifest"} {
		get := c.get(t, path)
		head := c.request(t, "HEAD", path, nil)
		if get.status != 404 || get.hasType || get.body != "" || head.status != 404 {
			t.Fatalf("%s: %+v %+v", path, get, head)
		}
	}
	if got := c.get(t, "/..%2f..%2fetc%2fpasswd"); got.status != 403 {
		t.Fatalf("traversal: %d", got.status)
	}
	if got := c.get(t, "/..%2foutside.txt"); got.status != 403 {
		t.Fatalf("traversal: %d", got.status)
	}
	if got := c.request(t, "POST", "/app.js", nil); got.status != 405 {
		t.Fatalf("POST: %d", got.status)
	}
	if got := c.get(t, "/bad%00path"); got.status != 400 {
		t.Fatalf("NUL: %d", got.status)
	}

	// Disposing the frontend row releases the fallback seat.
	if err := c.frontend.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := c.get(t, "/no/such/route"); got.status != 404 {
		t.Fatalf("got %d", got.status)
	}
	if _, err := c.server.RegisterFallbackHandler(func(http.ResponseWriter, *http.Request, webserver.PeerScope) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestUsesCentralizedHTTPAdmissionWhilePublicFilesAndInProcessReadsStayIndependent(t *testing.T) {
	c := loadComposition(t)
	for _, path := range []string{"/app.js", "/preview.html", "/missing.js", "/..%2f..%2foutside"} {
		c.get(t, path)
	}
	if c.connection.count() != 0 {
		t.Fatalf("attempts %d", c.connection.count())
	}
	reader := newTestPeer(c.root, "reader")
	read, err := c.server.ReadResource(mustRequest(t, "GET", "http://reader.invalid/"), reader)
	if err != nil || read.Status != 200 || c.connection.count() != 0 {
		t.Fatalf("read %v %v %d", read, err, c.connection.count())
	}
	if got := c.get(t, "/"); got.status != 401 || c.connection.count() != 1 {
		t.Fatalf("got %d attempts %d", got.status, c.connection.count())
	}
	if got := c.request(t, "HEAD", "/index.html", nil); got.status != 401 || c.connection.count() != 2 {
		t.Fatalf("got %d attempts %d", got.status, c.connection.count())
	}
}

func TestRendersEachHTTPIndexForThePeerReturnedByPageAdmission(t *testing.T) {
	c := loadComposition(t)
	reader := newTestPeer(c.root, "reader")
	c.connection.setVerify(func(request *webserver.WebAuthRequest) (webserver.PeerScope, error) {
		if request.Headers.Get("X-Reader") == "external" {
			return reader, nil
		}
		return nil, nil
	})
	var renderedFor []webserver.PeerScope
	_, _ = webserver.OnIndexInject(c.root, func(table *webserver.IndexInjectionTable, peer webserver.PeerScope) {
		renderedFor = append(renderedFor, peer)
		table.Push(webserver.GlobalRow("__READER__", peer == webserver.PeerScope(reader)))
	})
	for _, path := range []string{"/", "/index.html"} {
		got := c.request(t, "GET", path, http.Header{"X-Reader": {"external"}})
		if got.status != 200 || !strings.Contains(got.body, `globalThis["__READER__"] = true`) {
			t.Fatalf("%s: %+v", path, got)
		}
	}
	if len(renderedFor) != 2 || renderedFor[1] != webserver.PeerScope(reader) || c.connection.count() != 2 {
		t.Fatalf("renderedFor %v attempts %d", renderedFor, c.connection.count())
	}
	c.connection.setVerify(func(*webserver.WebAuthRequest) (webserver.PeerScope, error) { return nil, nil })
	if got := c.request(t, "GET", "/", http.Header{"X-Reader": {"external"}}); got.status != 401 {
		t.Fatalf("got %d", got.status)
	}
}

func TestReportsUnavailableAuthenticationWithoutRenderingTheIndex(t *testing.T) {
	c := loadComposition(t)
	c.connection.setVerify(func(*webserver.WebAuthRequest) (webserver.PeerScope, error) {
		return nil, errors.New("provider unavailable")
	})
	rendered := false
	_, _ = webserver.OnIndexInject(c.root, func(*webserver.IndexInjectionTable, webserver.PeerScope) { rendered = true })
	for _, path := range []string{"/", "/index.html"} {
		if got := c.get(t, path); got.status != 503 || got.body != "authentication unavailable" {
			t.Fatalf("%s: %+v", path, got)
		}
		if got := c.request(t, "HEAD", path, nil); got.status != 503 || got.body != "" {
			t.Fatalf("%s: %+v", path, got)
		}
	}
	if rendered {
		t.Fatal("index rendered")
	}
}

func TestDoesNotInjectAnIndexAfterItsPeerEnds(t *testing.T) {
	c := loadComposition(t)
	reader := newTestPeer(c.root, "reader")
	_ = reader.Dispose()
	rendered := false
	_, _ = webserver.OnIndexInject(c.root, func(*webserver.IndexInjectionTable, webserver.PeerScope) { rendered = true })
	if _, err := c.server.ReadResource(mustRequest(t, "GET", "http://reader.invalid/"), reader); err == nil || rendered {
		t.Fatalf("err %v rendered %v", err, rendered)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	request, _ := http.NewRequestWithContext(ctx, "GET", "http://reader.invalid/", nil)
	if _, err := c.server.ReadResource(request, newTestPeer(c.root, "live")); err == nil || rendered {
		t.Fatalf("err %v rendered %v", err, rendered)
	}
}

func mustRequest(t *testing.T, method, target string) *http.Request {
	t.Helper()
	r, err := http.NewRequest(method, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func body(r *webserver.Response) string {
	if r.Body == nil {
		return ""
	}
	b, _ := io.ReadAll(r.Body)
	return string(b)
}

func TestAnswersInProcessReadsForTheGivenPeerWithoutBrowserAuthentication(t *testing.T) {
	c := loadComposition(t)
	reader := newTestPeer(c.root, "reader")
	read := func(method, path string) (*webserver.Response, error) {
		return c.server.ReadResource(mustRequest(t, method, "http://reader.invalid"+path), reader)
	}
	var renderedFor []webserver.PeerScope
	_, _ = webserver.OnIndexInject(c.root, func(table *webserver.IndexInjectionTable, peer webserver.PeerScope) {
		renderedFor = append(renderedFor, peer)
		table.Push(webserver.GlobalRow("__READER__", peer == webserver.PeerScope(reader)))
	})
	for _, path := range []string{"/", "/index.html"} {
		index, err := read("GET", path)
		if err != nil || index.Status != 200 || index.Header.Get("Content-Type") != "text/html; charset=utf-8" {
			t.Fatalf("%s: %v %v", path, index, err)
		}
		html := body(index)
		if !strings.Contains(html, `globalThis["__READER__"] = true`) || strings.Index(html, `<base href="./">`) > strings.Index(html, "__READER__") || !strings.Contains(html, "shell") {
			t.Fatalf("%s: %s", path, html)
		}
	}
	if len(renderedFor) != 2 || c.connection.count() != 0 {
		t.Fatalf("renderedFor %v attempts %d", renderedFor, c.connection.count())
	}
	head, _ := read("HEAD", "/")
	if head.Status != 200 || head.Header.Get("Content-Type") != "text/html; charset=utf-8" || body(head) != "" {
		t.Fatalf("HEAD %+v", head)
	}
	asset, _ := read("GET", "/app.js")
	if asset.Status != 200 || asset.Header.Get("Content-Type") != "text/javascript; charset=utf-8" || body(asset) != "export {}" {
		t.Fatalf("asset %+v", asset)
	}
	for path, status := range map[string]int{"/missing.js": 404, "/..%2f..%2fetc%2fpasswd": 403} {
		if got, _ := read("GET", path); got.Status != status {
			t.Fatalf("%s: %d", path, got.Status)
		}
	}
	if got, _ := read("POST", "/app.js"); got.Status != 405 {
		t.Fatalf("POST %d", got.Status)
	}
	if _, err := read("GET", "/bad%00path"); err == nil {
		t.Fatal("NUL read accepted")
	}
	delete(c.dist, "dist/web/index.html")
	if got, _ := read("GET", "/"); got.Status != 404 {
		t.Fatalf("missing index %d", got.Status)
	}
}

func TestLetsBrowsersRevalidateEveryFileExceptTheIndex(t *testing.T) {
	c := loadComposition(t)
	first := c.get(t, "/app.js")
	etag := first.header.Get("Etag")
	if !regexp.MustCompile(`^W/"[A-Za-z0-9_-]+"$`).MatchString(etag) || first.header.Get("Cache-Control") != "no-cache" || first.body != "export {}" {
		t.Fatalf("first %+v", first)
	}
	revalidated := c.request(t, "GET", "/app.js", http.Header{"If-None-Match": {etag}})
	if revalidated.status != 304 || revalidated.header.Get("Etag") != etag || revalidated.header.Get("Cache-Control") != "no-cache" || revalidated.body != "" {
		t.Fatalf("revalidated %+v", revalidated)
	}
	reader := newTestPeer(c.root, "reader")
	request := mustRequest(t, "GET", "http://reader.invalid/app.js")
	request.Header.Set("If-None-Match", etag)
	if read, _ := c.server.ReadResource(request, reader); read.Status != 304 {
		t.Fatalf("in-process %d", read.Status)
	}
	c.dist["dist/web/app.js"] = &fstest.MapFile{Data: []byte("export const rebuilt = true")}
	rebuilt := c.request(t, "GET", "/app.js", http.Header{"If-None-Match": {etag}})
	if rebuilt.status != 200 || rebuilt.header.Get("Etag") == etag || rebuilt.body != "export const rebuilt = true" {
		t.Fatalf("rebuilt %+v", rebuilt)
	}
	html := c.get(t, "/preview.html")
	if html.status != 200 || html.header.Get("Cache-Control") != "no-cache" || !strings.HasPrefix(html.header.Get("Etag"), "W/") || html.body != "<body>preview</body>" {
		t.Fatalf("preview %+v", html)
	}
	index, _ := c.server.ReadResource(mustRequest(t, "GET", "http://reader.invalid/"), reader)
	if index.Status != 200 || index.Header.Get("Cache-Control") != "" || index.Header.Get("Etag") != "" {
		t.Fatalf("index %+v", index)
	}
}

func TestServesAnAbsoluteDistIndexFromDisk(t *testing.T) {
	dir := t.TempDir()
	plugin := &Plugin{}
	if err := writeFile(dir+"/index.html", "<head></head>disk"); err != nil {
		t.Fatal(err)
	}
	dist, index, err := plugin.resolveDist(dir + "/index.html")
	if err != nil || index != "index.html" {
		t.Fatal(err, index)
	}
	if data, err := fs.ReadFile(dist, index); err != nil || string(data) != "<head></head>disk" {
		t.Fatal(err)
	}
}

func writeFile(name, content string) error { return os.WriteFile(name, []byte(content), 0o644) }
