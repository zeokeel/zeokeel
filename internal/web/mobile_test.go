package web

import (
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
)

const (
	iPhoneUA  = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148"
	wxworkUA  = "Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 Chrome/120 wxwork/4.1"
	desktopUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131 Safari/537.36"
)

// mobileFS：桌面端产物 + 移动端产物（web/apps/mobile 输出到 dist/m，第 12.6 节）。
func mobileFS() fstest.MapFS {
	fsys := fixtureFS()
	fsys["m/index.html"] = &fstest.MapFile{Data: []byte(`<!doctype html><html><head><script type="module" src="/m/assets/index-m1.js"></script></head><body><div id="root" data-app="mobile"></div></body></html>`)}
	fsys["m/assets/index-m1.js"] = &fstest.MapFile{Data: []byte(`console.log("m")`)}
	fsys["m/assets/index-m1.css"] = &fstest.MapFile{Data: []byte(`body{}`)}
	return fsys
}

func isMobileShell(body string) bool { return strings.Contains(body, `data-app="mobile"`) }

func TestMobileSPAFallback(t *testing.T) {
	h := newTestHandler(t, Options{FS: mobileFS()})
	for _, target := range []string{
		"/m", "/m/", "/m/index.html", "/m/apps/crm", "/m/apps/crm/objects/deal/0193a1b2/edit", "/m/todo?app=crm",
		"/m/login?next=%2Fapps%2Fcrm",
	} {
		rec := do(t, h, http.MethodGet, target, nil)
		if rec.Code != http.StatusOK || !isMobileShell(rec.Body.String()) {
			t.Errorf("%s: code = %d body = %q", target, rec.Code, rec.Body.String())
			continue
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("%s: Cache-Control = %q", target, cc)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
			t.Errorf("%s: Content-Type = %q", target, ct)
		}
		assertSecurityHeaders(t, rec, wantCSP, target)
	}
	// 以 /m 开头但不是 /m 段的路径仍是桌面端路由
	rec := do(t, h, http.MethodGet, "/me/security", nil)
	if rec.Code != http.StatusOK || isMobileShell(rec.Body.String()) {
		t.Fatalf("/me/security: code = %d mobile = %v", rec.Code, isMobileShell(rec.Body.String()))
	}
}

func TestMobileConfirmShellNotCached(t *testing.T) {
	h := newTestHandler(t, Options{FS: mobileFS()})
	rec := do(t, h, http.MethodGet, "/m/confirm/0193a1b2-c3d4", nil)
	if rec.Code != http.StatusOK || !isMobileShell(rec.Body.String()) {
		t.Fatalf("code = %d", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	assertFrameDenied(t, rec)
	for _, target := range []string{"/m/confirm/a/b", "/m/confirm/a.b", "/m/confirm/", "/m/confirm"} {
		if rec := do(t, h, http.MethodGet, target, nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s: code = %d, want 404", target, rec.Code)
		}
	}
}

func TestMobileAssetsImmutable(t *testing.T) {
	h := newTestHandler(t, Options{FS: mobileFS()})
	rec := do(t, h, http.MethodGet, "/m/assets/index-m1.js", nil)
	if rec.Code != http.StatusOK || rec.Body.String() != `console.log("m")` {
		t.Fatalf("code = %d body = %q", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != cacheImmutable {
		t.Fatalf("Cache-Control = %q", cc)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
		t.Fatalf("Content-Type = %q", ct)
	}
	// 不存在的资源与带扩展名的路径返回 404，不回退到 index.html
	for _, target := range []string{"/m/assets/missing.js", "/m/assets", "/m/assets/", "/m/favicon.svg", "/m/x.js"} {
		if rec := do(t, h, http.MethodGet, target, nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s: code = %d, want 404", target, rec.Code)
		}
	}
}

func TestMobileConfirmRedirect(t *testing.T) {
	h := newTestHandler(t, Options{FS: mobileFS()})
	for _, ua := range []string{iPhoneUA, wxworkUA} {
		rec := do(t, h, http.MethodGet, "/confirm/c_1-x?from=mcp", map[string]string{"User-Agent": ua})
		if rec.Code != http.StatusFound {
			t.Fatalf("%s: code = %d", ua, rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "/m/confirm/c_1-x?from=mcp" {
			t.Fatalf("Location = %q", loc)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != cacheNoStore {
			t.Fatalf("Cache-Control = %q", cc)
		}
		if v := rec.Header().Get("Vary"); v != "User-Agent" {
			t.Fatalf("Vary = %q", v)
		}
		assertSecurityHeaders(t, rec, wantCSP, "/confirm/c_1-x")
	}
	// 桌面浏览器：桌面端确认页外壳；响应随 User-Agent 变化
	rec := do(t, h, http.MethodGet, "/confirm/c_1-x", map[string]string{"User-Agent": desktopUA})
	if rec.Code != http.StatusOK || isMobileShell(rec.Body.String()) {
		t.Fatalf("desktop: code = %d", rec.Code)
	}
	if v := rec.Header().Get("Vary"); v != "User-Agent" {
		t.Fatalf("desktop Vary = %q", v)
	}
	// 授权页（OAuth）不跳转；非法 ID 仍为 404
	if rec := do(t, h, http.MethodGet, "/consent/req_1", map[string]string{"User-Agent": iPhoneUA}); rec.Code != http.StatusOK || isMobileShell(rec.Body.String()) {
		t.Fatalf("consent: code = %d", rec.Code)
	}
	if rec := do(t, h, http.MethodGet, "/confirm/a/b", map[string]string{"User-Agent": iPhoneUA}); rec.Code != http.StatusNotFound {
		t.Fatalf("invalid id: code = %d", rec.Code)
	}
}

func TestMobileNotBuilt(t *testing.T) {
	// 只有桌面端产物：移动设备打开确认链接仍用桌面端外壳；/m/* 返回 503
	h := newTestHandler(t, Options{})
	rec := do(t, h, http.MethodGet, "/confirm/abc", map[string]string{"User-Agent": iPhoneUA})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="root"`) {
		t.Fatalf("confirm: code = %d", rec.Code)
	}
	rec = do(t, h, http.MethodGet, "/m/apps/crm", nil)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "移动端前端未构建") {
		t.Fatalf("/m: code = %d body = %q", rec.Code, rec.Body.String())
	}
}

func TestIsMobileUA(t *testing.T) {
	for _, ua := range []string{iPhoneUA, wxworkUA, "Mozilla/5.0 (Linux; Android 13; Pixel 7)", "DingTalk/7.0 (iPad)", "Lark/7.1 Mobile", "MicroMessenger/8.0"} {
		if !isMobileUA(ua) {
			t.Errorf("%q 应判定为移动端", ua)
		}
	}
	for _, ua := range []string{desktopUA, "", "curl/8.0", "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0) Safari/605.1.15"} {
		if isMobileUA(ua) {
			t.Errorf("%q 不应判定为移动端", ua)
		}
	}
}
