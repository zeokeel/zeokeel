package web

import (
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

func fixtureFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html":                  {Data: []byte(`<!doctype html><html><head><script type="module" src="/assets/index-abc123.js"></script></head><body><div id="root"></div></body></html>`)},
		"assets/index-abc123.js":      {Data: []byte(`console.log("app")`)},
		"assets/index-abc123.css":     {Data: []byte(`body{margin:0}`)},
		"assets/editor.worker-x.js":   {Data: []byte(`self.onmessage=()=>{}`)},
		"favicon.svg":                 {Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)},
		"robots.txt":                  {Data: []byte("User-agent: *\nDisallow: /\n")},
		"assets/sub/nested-def456.js": {Data: []byte(`1`)},
	}
}

func newTestHandler(t *testing.T, opts Options) http.Handler {
	t.Helper()
	if opts.FS == nil {
		opts.FS = fixtureFS()
	}
	h, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return h
}

func do(t *testing.T, h http.Handler, method, target string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

const wantCSP = "default-src 'self'; script-src 'self' 'unsafe-eval'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; worker-src 'self' blob:; base-uri 'none'; form-action 'self'"

func TestCSPWithoutFilesDomain(t *testing.T) {
	got, err := CSP("")
	if err != nil {
		t.Fatal(err)
	}
	if got != wantCSP {
		t.Fatalf("CSP =\n%s\nwant\n%s", got, wantCSP)
	}
}

func TestCSPWithFilesDomain(t *testing.T) {
	got, err := CSP("https://files.example.com/base/path")
	if err != nil {
		t.Fatal(err)
	}
	want := "default-src 'self'; script-src 'self' 'unsafe-eval'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self' https://files.example.com; frame-ancestors 'none'; worker-src 'self' blob:; base-uri 'none'; form-action 'self' https://files.example.com"
	if got != want {
		t.Fatalf("CSP =\n%s\nwant\n%s", got, want)
	}
	// img-src 不包含文件域名（第 16.2 节）
	if strings.Contains(strings.Split(got, "img-src")[1][:30], "files.example.com") {
		t.Fatal("img-src 不得包含文件域名")
	}
}

func TestCSPRejectsInvalidFilesURL(t *testing.T) {
	for _, u := range []string{"not a url", "ftp://files.example.com", "https://", "https://a.com; script-src *", "javascript:alert(1)"} {
		if _, err := CSP(u); err == nil {
			t.Errorf("CSP(%q) 应当报错", u)
		}
	}
}

func TestNewRejectsInvalidFilesURL(t *testing.T) {
	if _, err := New(Options{FS: fixtureFS(), FilesPublicURL: "https://a.com; script-src *"}); err == nil {
		t.Fatal("New 应当拒绝非法 FilesPublicURL")
	}
}

// sitePermissions 是站点页面（/m、/a、/t、/p）开放摄像头与定位的 Permissions-Policy（第 16.2 节、ADR-098）。
const sitePermissions = "camera=(self), microphone=(), geolocation=(self)"

// wantPermissions 返回请求路径 target 应得的 Permissions-Policy。
func wantPermissions(target string) string {
	p, _, _ := strings.Cut(target, "?")
	if p == "/m" || strings.HasPrefix(p, "/m/") {
		return sitePermissions
	}
	for _, pre := range []string{"/a/", "/t/", "/p/"} {
		if strings.HasPrefix(p, pre) && len(p) > len(pre) {
			return sitePermissions
		}
	}
	return "camera=(), microphone=(), geolocation=()"
}

func assertSecurityHeaders(t *testing.T, rec *httptest.ResponseRecorder, csp, target string) {
	t.Helper()
	want := map[string]string{
		"Strict-Transport-Security":  "max-age=31536000; includeSubDomains",
		"Content-Security-Policy":    csp,
		"X-Content-Type-Options":     "nosniff",
		"Referrer-Policy":            "strict-origin-when-cross-origin",
		"Permissions-Policy":         wantPermissions(target),
		"Cross-Origin-Opener-Policy": "same-origin-allow-popups",
	}
	for k, v := range want {
		if got := rec.Header().Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
}

func TestSecurityHeadersOnAllResponses(t *testing.T) {
	h := newTestHandler(t, Options{})
	for _, target := range []string{"/", "/apps/crm/objects/opportunity", "/assets/index-abc123.js", "/assets/missing.js", "/confirm/0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b", "/consent/abc", "/favicon.svg"} {
		rec := do(t, h, http.MethodGet, target, nil)
		assertSecurityHeaders(t, rec, wantCSP, target)
	}
	rec := do(t, h, http.MethodPost, "/", nil)
	assertSecurityHeaders(t, rec, wantCSP, "/")
}

// TestPermissionsPolicyByPath：摄像头与定位只对站点页面开放（ADR-098），控制台其他页面与 API 保持禁用。
func TestPermissionsPolicyByPath(t *testing.T) {
	mw, err := SecurityHeaders("")
	if err != nil {
		t.Fatal(err)
	}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	cases := map[string]string{
		"/m": sitePermissions, "/m/": sitePermissions, "/m/apps/crm/objects/deal/new": sitePermissions,
		"/a/crm": sitePermissions, "/a/crm/objects/deal": sitePermissions, "/t/crm": sitePermissions,
		"/p/itsm/repair": sitePermissions, "/": "camera=(), microphone=(), geolocation=()",
		"/me/security": "camera=(), microphone=(), geolocation=()",
		"/a/":          "camera=(), microphone=(), geolocation=()", "/p/": "camera=(), microphone=(), geolocation=()",
		"/apps/crm": "camera=(), microphone=(), geolocation=()", "/api/call/crm.deal.create": "camera=(), microphone=(), geolocation=()",
		"/studio/crm": "camera=(), microphone=(), geolocation=()", "/admin": "camera=(), microphone=(), geolocation=()",
	}
	for target, want := range cases {
		rec := httptest.NewRecorder()
		mw(inner).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if got := rec.Header().Get("Permissions-Policy"); got != want {
			t.Errorf("%s: Permissions-Policy = %q, want %q", target, got, want)
		}
	}
}

func TestSecurityHeadersMiddlewareWrapsOtherHandlers(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTeapot) })
	mw, err := SecurityHeaders("https://files.example.com")
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	mw(inner).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/capabilities", nil))
	if rec.Code != http.StatusTeapot {
		t.Fatalf("code = %d", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "connect-src 'self' https://files.example.com") {
		t.Fatalf("CSP = %q", rec.Header().Get("Content-Security-Policy"))
	}
}

func TestIndexServedAtRoot(t *testing.T) {
	h := newTestHandler(t, Options{})
	rec := do(t, h, http.MethodGet, "/", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if !strings.Contains(rec.Body.String(), `<div id="root">`) {
		t.Fatalf("body = %q", rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("Cache-Control = %q", cc)
	}
}

func TestIndexHTMLPathRedirectsOrServesShell(t *testing.T) {
	h := newTestHandler(t, Options{})
	rec := do(t, h, http.MethodGet, "/index.html", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="root"`) {
		t.Fatalf("code = %d body = %q", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("Cache-Control = %q", cc)
	}
}

func TestSPAFallbackForClientRoutes(t *testing.T) {
	h := newTestHandler(t, Options{})
	for _, target := range []string{
		"/apps/crm", "/apps/crm/views/pipeline", "/apps/crm/objects/opportunity/new",
		"/apps/crm/objects/opportunity/0193a1b2/edit", "/admin/users", "/me/security", "/login",
		"/apps/crm/objects/opportunity?x=1",
	} {
		rec := do(t, h, http.MethodGet, target, nil)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="root"`) {
			t.Errorf("%s: code = %d", target, rec.Code)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("%s: Cache-Control = %q", target, cc)
		}
	}
}

func TestHashedAssetsAreImmutable(t *testing.T) {
	h := newTestHandler(t, Options{})
	rec := do(t, h, http.MethodGet, "/assets/index-abc123.js", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	if body := rec.Body.String(); body != `console.log("app")` {
		t.Fatalf("body = %q", body)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
		t.Fatalf("Content-Type = %q", ct)
	}
	rec = do(t, h, http.MethodGet, "/assets/index-abc123.css", nil)
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/css") {
		t.Fatalf("css Content-Type = %q", ct)
	}
	rec = do(t, h, http.MethodGet, "/assets/sub/nested-def456.js", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("nested code = %d", rec.Code)
	}
}

func TestRootFilesRevalidate(t *testing.T) {
	h := newTestHandler(t, Options{})
	rec := do(t, h, http.MethodGet, "/favicon.svg", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/svg+xml" {
		t.Fatalf("Content-Type = %q", ct)
	}
}

func TestETagConditionalRequest(t *testing.T) {
	h := newTestHandler(t, Options{})
	rec := do(t, h, http.MethodGet, "/favicon.svg", nil)
	etag := rec.Header().Get("ETag")
	if etag == "" || !strings.HasPrefix(etag, `"`) {
		t.Fatalf("ETag = %q", etag)
	}
	rec = do(t, h, http.MethodGet, "/favicon.svg", map[string]string{"If-None-Match": etag})
	if rec.Code != http.StatusNotModified {
		t.Fatalf("code = %d, want 304", rec.Code)
	}
	// SPA 回退时 ETag 为 index.html 的 ETag
	a := do(t, h, http.MethodGet, "/", nil).Header().Get("ETag")
	b := do(t, h, http.MethodGet, "/apps/crm", nil).Header().Get("ETag")
	if a == "" || a != b {
		t.Fatalf("index ETag %q vs fallback %q", a, b)
	}
}

func TestMissingAssetIs404NotIndex(t *testing.T) {
	h := newTestHandler(t, Options{})
	for _, target := range []string{"/assets/missing.js", "/assets/", "/nope.js", "/apps/crm/missing.css", "/assets"} {
		rec := do(t, h, http.MethodGet, target, nil)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: code = %d, want 404", target, rec.Code)
		}
		if strings.Contains(rec.Body.String(), `id="root"`) {
			t.Errorf("%s: 不应回退到 index.html", target)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s: Cache-Control = %q", target, cc)
		}
	}
}

func TestBackendPrefixesAreNotFallback(t *testing.T) {
	h := newTestHandler(t, Options{})
	for _, target := range []string{
		"/api", "/api/call/crm.x.query", "/api/capabilities", "/mcp", "/mcp/crm", "/oauth/authorize",
		"/auth/login", "/files/abc", "/.well-known/oauth-protected-resource", "/healthz", "/readyz", "/metrics",
	} {
		rec := do(t, h, http.MethodGet, target, nil)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: code = %d, want 404", target, rec.Code)
		}
	}
}

func TestDirectoryListingNotExposed(t *testing.T) {
	h := newTestHandler(t, Options{})
	rec := do(t, h, http.MethodGet, "/assets/sub/", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code = %d", rec.Code)
	}
}

func TestPathTraversalRejected(t *testing.T) {
	h := newTestHandler(t, Options{})
	for _, target := range []string{"/assets/../index.html", "/assets/%2e%2e/index.html", "/assets/..%2findex.html", "/assets/sub/../../index.html"} {
		rec := do(t, h, http.MethodGet, target, nil)
		if rec.Code == http.StatusOK && !strings.Contains(rec.Body.String(), `id="root"`) {
			t.Errorf("%s: 返回了非 index 内容 %q", target, rec.Body.String())
		}
	}
}

func TestMethodNotAllowed(t *testing.T) {
	h := newTestHandler(t, Options{})
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		rec := do(t, h, m, "/apps/crm", nil)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: code = %d", m, rec.Code)
		}
		if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
			t.Errorf("%s: Allow = %q", m, allow)
		}
	}
}

func TestHeadServesHeadersOnly(t *testing.T) {
	h := newTestHandler(t, Options{})
	rec := do(t, h, http.MethodHead, "/assets/index-abc123.js", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("HEAD 返回了 body")
	}
}

func TestConfirmShell(t *testing.T) {
	h := newTestHandler(t, Options{})
	rec := do(t, h, http.MethodGet, "/confirm/0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="root"`) {
		t.Fatalf("code = %d body = %q", rec.Code, rec.Body.String())
	}
	// 确认页与授权页外壳不缓存
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	assertFrameDenied(t, rec)
}

func TestConsentShell(t *testing.T) {
	h := newTestHandler(t, Options{})
	rec := do(t, h, http.MethodGet, "/consent/req_01JF8ZK", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="root"`) {
		t.Fatalf("code = %d", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	assertFrameDenied(t, rec)
}

func assertFrameDenied(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatal("确认页必须禁止被嵌入")
	}
}

func TestConfirmConsentInvalidIDs(t *testing.T) {
	h := newTestHandler(t, Options{})
	long := strings.Repeat("a", 129)
	for _, target := range []string{"/confirm", "/confirm/", "/confirm/a/b", "/consent/", "/consent/x/y", "/confirm/" + long, "/confirm/a.b", "/consent/%3Cscript%3E"} {
		rec := do(t, h, http.MethodGet, target, nil)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: code = %d, want 404", target, rec.Code)
		}
	}
}

func TestFrontendNotBuilt(t *testing.T) {
	h := newTestHandler(t, Options{FS: fstest.MapFS{".keep": {Data: nil}}})
	for _, target := range []string{"/", "/apps/crm", "/confirm/abc"} {
		rec := do(t, h, http.MethodGet, target, nil)
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s: code = %d, want 503", target, rec.Code)
		}
		body, _ := io.ReadAll(rec.Body)
		if !strings.Contains(string(body), "前端未构建") {
			t.Errorf("%s: body = %q", target, body)
		}
		assertSecurityHeaders(t, rec, wantCSP, target)
	}
	rec := do(t, h, http.MethodGet, "/.keep", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("/.keep code = %d", rec.Code)
	}
}

func TestDotfilesHidden(t *testing.T) {
	fsys := fixtureFS()
	fsys[".keep"] = &fstest.MapFile{Data: []byte("x")}
	fsys["assets/.secret"] = &fstest.MapFile{Data: []byte("x")}
	h := newTestHandler(t, Options{FS: fsys})
	for _, target := range []string{"/.keep", "/assets/.secret"} {
		if rec := do(t, h, http.MethodGet, target, nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s: code = %d", target, rec.Code)
		}
	}
}

func TestDistEmbedded(t *testing.T) {
	d := Dist()
	if d == nil {
		t.Fatal("Dist() = nil")
	}
	// 未构建前端时 dist 只有占位文件；New 必须仍然成功
	if _, err := New(Options{FS: d}); err != nil {
		t.Fatalf("New(Dist()) = %v", err)
	}
	if _, err := New(Options{}); err != nil {
		t.Fatalf("New(默认 FS) = %v", err)
	}
}

// 构建产物中的 index.html 不得含内联脚本（CSP script-src 'self'，第 16.2 节）。未构建前端时跳过。
func TestEmbeddedIndexHasNoInlineScript(t *testing.T) {
	b, err := fs.ReadFile(Dist(), "index.html")
	if err != nil {
		t.Skip("前端未构建")
	}
	re := regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script>`)
	for _, m := range re.FindAllStringSubmatch(string(b), -1) {
		if !strings.Contains(m[1], "src=") || strings.TrimSpace(m[2]) != "" {
			t.Errorf("内联脚本: %s", m[0])
		}
	}
	if strings.Contains(strings.ToLower(string(b)), " on") && regexp.MustCompile(`(?i)\son[a-z]+=`).Match(b) {
		t.Error("index.html 含内联事件处理器")
	}
}
