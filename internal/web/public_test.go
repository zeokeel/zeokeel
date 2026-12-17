package web

import (
	"net/http"
	"testing"
)

// 公开表单页 /p/{app}/{form} 与进度页 /p/s/{token}（ADR-086，第 12.13 节）：由移动端产物提供，不按 UA 跳转。
func TestPublicFormPages(t *testing.T) {
	h := newTestHandler(t, Options{FS: mobileFS()})
	for _, target := range []string{"/p/itsm/repair", "/p/s/eyJhIjoiaXRzbSJ9.c2ln", "/p/visitor/booking?from=qr"} {
		for _, ua := range []string{iPhoneUA, desktopUA} {
			r := do(t, h, http.MethodGet, target, map[string]string{"User-Agent": ua})
			if r.Code != http.StatusOK || !isMobileShell(r.Body.String()) {
				t.Errorf("%s (%s): code = %d", target, ua[:20], r.Code)
				continue
			}
			if cc := r.Header().Get("Cache-Control"); cc != "no-store" {
				t.Errorf("%s: Cache-Control = %q", target, cc)
			}
			assertSecurityHeaders(t, r, wantCSP, target)
		}
	}
	for _, target := range []string{"/p", "/p/", "/p/itsm", "/p/itsm/", "/p/itsm/repair/x", "/p/s/", "/p/itsm/Re-pair", "/p/itsm/../x", "/p/itsm/a.js"} {
		if r := do(t, h, http.MethodGet, target, nil); r.Code != http.StatusNotFound {
			t.Errorf("%s: code = %d, want 404", target, r.Code)
		}
	}
	// /hooks 是后端路由
	if r := do(t, h, http.MethodGet, "/hooks/itsm/mail_in", nil); r.Code != http.StatusNotFound {
		t.Errorf("/hooks: code = %d", r.Code)
	}
}
