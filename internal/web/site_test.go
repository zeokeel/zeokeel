package web

import (
	"net/http"
	"testing"
)

// 应用站点 /a/*、/t/* 与控制台 /studio/*、/new、/templates 回退到 index.html（第 10.12 节、第 12.12 节）。
func TestSiteAndStudioSPAFallback(t *testing.T) {
	h := newTestHandler(t, Options{FS: mobileFS()})
	for _, target := range []string{
		"/a/crm", "/a/crm/", "/a/crm/objects/deal/0193a1b2/edit", "/a/crm/views/pipeline?q=1",
		"/t/crm", "/t/crm/approvals", "/studio/crm", "/studio/crm/settings/branding", "/new?template=crm", "/templates/oa",
	} {
		rec := do(t, h, http.MethodGet, target, map[string]string{"User-Agent": desktopUA})
		if rec.Code != http.StatusOK || isMobileShell(rec.Body.String()) {
			t.Errorf("%s: code = %d mobile = %v", target, rec.Code, isMobileShell(rec.Body.String()))
			continue
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("%s: Cache-Control = %q", target, cc)
		}
		if v := rec.Header().Get("Vary"); (target[:3] == "/a/" || target[:3] == "/t/") && v != "User-Agent, Cookie" {
			t.Errorf("%s: Vary = %q", target, v)
		}
	}
}

// 移动设备访问 /a/*、/t/* 时 302 到 /m/a/*、/m/t/*，保留查询串（第 12.12.5 节）。
func TestSiteMobileRedirect(t *testing.T) {
	h := newTestHandler(t, Options{FS: mobileFS()})
	cases := map[string]string{
		"/a/crm":                         "/m/a/crm",
		"/a/crm/":                        "/m/a/crm/",
		"/a/crm/objects/deal/0193?x=1&y": "/m/a/crm/objects/deal/0193?x=1&y",
		"/t/crm/approvals":               "/m/t/crm/approvals",
	}
	for _, ua := range []string{iPhoneUA, wxworkUA} {
		for target, want := range cases {
			rec := do(t, h, http.MethodGet, target, map[string]string{"User-Agent": ua})
			if rec.Code != http.StatusFound {
				t.Errorf("%s: code = %d", target, rec.Code)
				continue
			}
			if loc := rec.Header().Get("Location"); loc != want {
				t.Errorf("%s: Location = %q, want %q", target, loc, want)
			}
			if v := rec.Header().Get("Vary"); v != "User-Agent, Cookie" {
				t.Errorf("%s: Vary = %q", target, v)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Errorf("%s: Cache-Control = %q", target, cc)
			}
		}
	}
	// 控制台路由与仅以 a/t 开头的其他路径不跳转
	for _, target := range []string{"/studio/crm", "/about", "/tasks", "/a", "/t"} {
		rec := do(t, h, http.MethodGet, target, map[string]string{"User-Agent": iPhoneUA})
		if rec.Code == http.StatusFound {
			t.Errorf("%s: 不应跳转", target)
		}
	}
	// 含 . / .. 段的路径不跳转
	if rec := do(t, h, http.MethodGet, "/a/crm/../x", map[string]string{"User-Agent": iPhoneUA}); rec.Code != http.StatusNotFound {
		t.Errorf("/a/crm/../x: code = %d", rec.Code)
	}
}

// 手机上主动选择桌面版（"打开桌面版"，第 12.12.5 节）：?desktop=1 不跳转并写入会话 Cookie，
// 此后本次会话内的 /a/*、/t/* 都不再跳转；?desktop=0 清除选择，恢复跳转。
func TestSiteMobileDesktopOptOut(t *testing.T) {
	h := newTestHandler(t, Options{FS: mobileFS()})
	rec := do(t, h, http.MethodGet, "/a/crm/views/sales_board?desktop=1", map[string]string{"User-Agent": iPhoneUA})
	if rec.Code != http.StatusOK || isMobileShell(rec.Body.String()) {
		t.Fatalf("?desktop=1: code = %d mobile = %v", rec.Code, isMobileShell(rec.Body.String()))
	}
	var pref *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == desktopCookie {
			pref = c
		}
	}
	if pref == nil || pref.Value != "1" || pref.Path != "/" || pref.MaxAge != 0 || !pref.Secure || !pref.HttpOnly || pref.SameSite != http.SameSiteLaxMode {
		t.Fatalf("?desktop=1 应写入会话 Cookie，得到 %+v", pref)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("?desktop=1: Cache-Control = %q", cc)
	}
	if v := rec.Header().Get("Vary"); v != "User-Agent, Cookie" {
		t.Errorf("Vary = %q", v)
	}

	// 带 Cookie 的后续请求不跳转
	withPref := map[string]string{"User-Agent": iPhoneUA, "Cookie": desktopCookie + "=1"}
	if rec := do(t, h, http.MethodGet, "/t/crm/approvals", withPref); rec.Code != http.StatusOK || isMobileShell(rec.Body.String()) {
		t.Errorf("Cookie 选择桌面版后仍跳转：code = %d", rec.Code)
	}
	// ?desktop=0 清除选择并跳转到移动端（不带 desktop 参数）
	rec = do(t, h, http.MethodGet, "/a/crm?desktop=0&x=1", withPref)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/m/a/crm?x=1" {
		t.Fatalf("?desktop=0: code = %d Location = %q", rec.Code, rec.Header().Get("Location"))
	}
	cleared := false
	for _, c := range rec.Result().Cookies() {
		if c.Name == desktopCookie && c.MaxAge < 0 && c.Secure {
			cleared = true
		}
	}
	if !cleared {
		t.Error("?desktop=0 应清除 Cookie")
	}
	// 其他取值的 Cookie 不算选择
	if rec := do(t, h, http.MethodGet, "/a/crm", map[string]string{"User-Agent": iPhoneUA, "Cookie": desktopCookie + "=x"}); rec.Code != http.StatusFound {
		t.Errorf("无效 Cookie 不应阻止跳转：code = %d", rec.Code)
	}
}

// 未构建移动端时移动设备仍使用桌面端站点。
func TestSiteMobileRedirectWithoutMobileBuild(t *testing.T) {
	h := newTestHandler(t, Options{FS: fixtureFS()})
	rec := do(t, h, http.MethodGet, "/a/crm", map[string]string{"User-Agent": iPhoneUA})
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
}

// 移动端站点路由 /m/a/*、/m/t/* 回退到移动端 index.html。
func TestMobileSiteRoutes(t *testing.T) {
	h := newTestHandler(t, Options{FS: mobileFS()})
	for _, target := range []string{"/m/a/crm", "/m/t/crm/objects/deal/1", "/m/a/crm/approvals/abc"} {
		rec := do(t, h, http.MethodGet, target, map[string]string{"User-Agent": iPhoneUA})
		if rec.Code != http.StatusOK || !isMobileShell(rec.Body.String()) {
			t.Errorf("%s: code = %d", target, rec.Code)
		}
	}
}

// 通知（IM 工作通知、邮件）里的助理对话与待我处理链接在手机 / IM 内置浏览器打开时转到移动端（ADR-245）。
func TestAssistantLinksMobileRedirect(t *testing.T) {
	h := newTestHandler(t, Options{FS: mobileFS()})
	cases := map[string]string{
		"/assistant/c/0193?task=01a2": "/m/assistant/c/0193?task=01a2",
		"/todo":                       "/m/todo",
	}
	for target, want := range cases {
		rec := do(t, h, http.MethodGet, target, map[string]string{"User-Agent": wxworkUA})
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != want {
			t.Errorf("%s: code = %d Location = %q, want %q", target, rec.Code, rec.Header().Get("Location"), want)
		}
	}
	// 桌面浏览器与助理的其他页面不跳转
	for _, c := range []struct{ path, ua string }{{"/assistant/c/0193", ""}, {"/assistant/files", iPhoneUA}, {"/assistant/c/", iPhoneUA}} {
		if rec := do(t, h, http.MethodGet, c.path, map[string]string{"User-Agent": c.ua}); rec.Code == http.StatusFound {
			t.Errorf("%s (%q): 不应跳转", c.path, c.ua)
		}
	}
}
