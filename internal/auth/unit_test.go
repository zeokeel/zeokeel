package auth

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/crypto"
)

func TestValidatePassword(t *testing.T) {
	p := PasswordPolicy{MinLength: 10}
	if err := ValidatePassword("alice", "correct-horse", p); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"short", "123456789", "alice", "ALICE"} {
		if err := ValidatePassword("alice", bad, p); err == nil {
			t.Errorf("密码 %q 应被拒绝", bad)
		}
	}
	if err := ValidatePassword("alicealice", "AliceAlice", p); err == nil {
		t.Fatal("密码不得与用户名相同（忽略大小写）")
	}
	if err := ValidatePassword("bob", "abc", PasswordPolicy{}); err == nil {
		t.Fatal("零值策略按默认最少 10 位")
	}
}

func TestNewFirstAdmin(t *testing.T) {
	a, err := NewFirstAdmin("Admin", "管理员", "admin@example.com", "first-admin-pw")
	if err != nil {
		t.Fatal(err)
	}
	if a.Username != "admin" || a.DisplayName != "管理员" || a.Email != "admin@example.com" {
		t.Fatalf("%+v", a)
	}
	ok, err := crypto.VerifyPassword("first-admin-pw", a.PasswordHash)
	if err != nil || !ok {
		t.Fatal("密码应以 argon2id 哈希保存")
	}
	for _, c := range [][2]string{{"admin", "short"}, {"system", "long-enough-pw"}, {"", "long-enough-pw"}, {"a b", "long-enough-pw"}} {
		if _, err := NewFirstAdmin(c[0], "x", "", c[1]); err == nil {
			t.Errorf("%v 应被拒绝", c)
		}
	}
}

func TestSafeReturnTo(t *testing.T) {
	cases := map[string]string{
		"/apps/crm?x=1":        "/apps/crm?x=1",
		"/oauth/authorize?a=b": "/oauth/authorize?a=b",
		"":                     "/",
		"https://evil.com/":    "/",
		"//evil.com/x":         "/",
		"/\\evil.com":          "/",
		"javascript:alert(1)":  "/",
		"apps":                 "/",
		"/\t/evil.com":         "/",
	}
	for in, want := range cases {
		if got := SafeReturnTo(in); got != want {
			t.Errorf("SafeReturnTo(%q) = %q，期望 %q", in, got, want)
		}
	}
}

func TestIsLocalURL(t *testing.T) {
	for _, in := range []string{"/", "/apps/crm?x=1", "/oauth/authorize?a=b"} {
		if !isLocalURL(in) {
			t.Errorf("isLocalURL(%q) 应为 true", in)
		}
	}
	for _, in := range []string{"", "https://evil.com/", "//evil.com/x", "/\\evil.com", "javascript:alert(1)", "apps"} {
		if isLocalURL(in) {
			t.Errorf("isLocalURL(%q) 应为 false", in)
		}
	}
}

func TestSessionCookieAttributes(t *testing.T) {
	w := httptest.NewRecorder()
	(&Service{}).setSessionCookie(w, httptest.NewRequest("GET", "https://zk.example.com/", nil), "abc")
	c := w.Header().Get("Set-Cookie")
	for _, part := range []string{"__Host-zeokeel_sid=abc", "Path=/", "Secure", "HttpOnly", "SameSite=Lax"} {
		if !strings.Contains(c, part) {
			t.Fatalf("Cookie 缺少 %s: %s", part, c)
		}
	}
	if strings.Contains(c, "Domain=") {
		t.Fatal("__Host- Cookie 不得带 Domain")
	}
	w = httptest.NewRecorder()
	(&Service{}).clearSessionCookie(w, httptest.NewRequest("GET", "https://zk.example.com/", nil))
	if c := w.Header().Get("Set-Cookie"); !strings.Contains(c, "__Host-zeokeel_sid=;") || !strings.Contains(c, "Max-Age=0") {
		t.Fatalf("清除 Cookie: %s", c)
	}
}

func TestOriginCheck(t *testing.T) {
	s := &Service{origin: "https://zeokeel.example.com"}
	mk := func(method, origin string) *http.Request {
		r := httptest.NewRequest(method, "https://zeokeel.example.com/x", nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		return r
	}
	if !s.originOK(mk("GET", "")) || !s.originOK(mk("HEAD", "https://evil.com")) {
		t.Fatal("GET/HEAD 不校验 Origin")
	}
	if !s.originOK(mk("POST", "https://zeokeel.example.com")) {
		t.Fatal("同源 POST 应通过")
	}
	for _, o := range []string{"", "https://evil.com", "https://zeokeel.example.com.evil.com", "http://zeokeel.example.com", "null"} {
		if s.originOK(mk("POST", o)) {
			t.Errorf("Origin %q 应拒绝", o)
		}
	}
}

// 任意访问地址（ADR-521）：除 public_url 外也接受请求自身的 origin（Host 与可信代理的 X-Forwarded-Proto）。
func TestOriginCheckRequestOrigin(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("172.16.0.0/12")}
	s := &Service{origin: "http://localhost", o: Options{TrustedProxies: trusted}}
	mk := func(remote, host, origin, proto string) *http.Request {
		r := httptest.NewRequest("POST", "http://x/auth/login", nil)
		r.RemoteAddr, r.Host = remote, host
		r.Header.Set("Origin", origin)
		if proto != "" {
			r.Header.Set("X-Forwarded-Proto", proto)
		}
		return r
	}
	for _, r := range []*http.Request{
		mk("172.18.0.5:1", "192.168.1.20", "http://192.168.1.20", ""),
		mk("172.18.0.5:1", "nas.lan:8080", "http://nas.lan:8080", "http"),
		mk("172.18.0.5:1", "box.tail1.ts.net", "https://box.tail1.ts.net", "https"),
		mk("172.18.0.5:1", "anything", "http://localhost", ""),
		mk("172.18.0.5:1", "192.168.1.20", "https://192.168.1.20", "http"), // 前置 TLS 代理没有传协议：同主机的 https 视为同源
	} {
		if !s.originOK(r) {
			t.Errorf("应通过：Host=%s Origin=%s", r.Host, r.Header.Get("Origin"))
		}
	}
	for _, r := range []*http.Request{
		mk("172.18.0.5:1", "192.168.1.20", "http://evil.example", ""),
		mk("172.18.0.5:1", "192.168.1.20", "http://192.168.1.21", ""),
		mk("203.0.113.9:1", "box.tail1.ts.net", "https://evil.example", "https"),   // 不可信对端的转发头被忽略，Origin 主机须等于 Host
		mk("172.18.0.5:1", "box.tail1.ts.net", "http://box.tail1.ts.net", "https"), // 已知 https 时不接受 http Origin
		mk("172.18.0.5:1", "192.168.1.20", "", ""),
		mk("172.18.0.5:1", "192.168.1.20", "null", ""),
	} {
		if s.originOK(r) {
			t.Errorf("应拒绝：Host=%s Origin=%q", r.Host, r.Header.Get("Origin"))
		}
	}
}

// 会话 Cookie（ADR-521）：public_url 为 http 时，经非回环地址的纯 HTTP 访问用不带 __Host- 与 Secure 的 Cookie；
// 其余（https、localhost、public_url 为 https 的站点）一律 __Host- + Secure，读取时只认对应的那个。
func TestSessionCookieByRequest(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("172.16.0.0/12")}
	httpSite := &Service{origin: "http://localhost", httpSite: true, o: Options{TrustedProxies: trusted}}
	httpsSite := &Service{origin: "https://zk.example.com", o: Options{TrustedProxies: trusted}}
	req := func(host, proto string) *http.Request {
		r := httptest.NewRequest("GET", "http://x/", nil)
		r.RemoteAddr, r.Host = "172.18.0.5:1", host
		if proto != "" {
			r.Header.Set("X-Forwarded-Proto", proto)
		}
		return r
	}
	set := func(s *Service, r *http.Request) string {
		w := httptest.NewRecorder()
		s.setSessionCookie(w, r, "abc")
		return w.Header().Get("Set-Cookie")
	}
	if c := set(httpSite, req("192.168.1.20", "")); !strings.HasPrefix(c, "zeokeel_sid=abc") || strings.Contains(c, "Secure") ||
		!strings.Contains(c, "HttpOnly") || !strings.Contains(c, "SameSite=Lax") {
		t.Fatalf("纯 HTTP 内网地址: %s", c)
	}
	for _, c := range []string{
		set(httpSite, req("localhost", "")),
		set(httpSite, req("box.ts.net", "https")),
		set(httpsSite, req("192.168.1.20", "")), // https 站点不降级
		set(httpsSite, req("zk.example.com", "https")),
	} {
		if !strings.HasPrefix(c, "__Host-zeokeel_sid=abc") || !strings.Contains(c, "Secure") {
			t.Fatalf("应为 __Host- + Secure: %s", c)
		}
	}
	r := req("192.168.1.20", "")
	r.AddCookie(&http.Cookie{Name: "__Host-zeokeel_sid", Value: "h"})
	r.AddCookie(&http.Cookie{Name: "zeokeel_sid", Value: "p"})
	if v := httpSite.sessionCookieValue(r); v != "p" {
		t.Fatalf("纯 HTTP 读不带前缀的: %q", v)
	}
	r = req("box.ts.net", "https")
	r.AddCookie(&http.Cookie{Name: "zeokeel_sid", Value: "planted"})
	if v := httpSite.sessionCookieValue(r); v != "" {
		t.Fatalf("安全上下文不能读不带前缀的 Cookie（可被纯 HTTP 响应种入）: %q", v)
	}
	w := httptest.NewRecorder()
	httpSite.clearSessionCookie(w, req("192.168.1.20", ""))
	if c := w.Header().Get("Set-Cookie"); !strings.HasPrefix(c, "zeokeel_sid=;") || !strings.Contains(c, "Max-Age=0") {
		t.Fatalf("清除: %s", c)
	}
}

func TestSiteOrigin(t *testing.T) {
	for in, want := range map[string]string{
		"https://ZeoKeel.example.com/":    "https://zeokeel.example.com",
		"https://zeokeel.example.com:443": "https://zeokeel.example.com",
		"http://127.0.0.1:8080/base":      "http://127.0.0.1:8080",
	} {
		got, err := siteOrigin(in)
		if err != nil || got != want {
			t.Errorf("siteOrigin(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := siteOrigin("not a url"); err == nil {
		t.Fatal("应失败")
	}
}

func TestMFAToken(t *testing.T) {
	signer, err := crypto.NewSigner(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	tok := signMFA(signer, mfaState{UserID: "u1", Username: "alice", Expires: now.Add(5 * time.Minute).Unix()})
	st, ok := verifyMFA(signer, tok, now)
	if !ok || st.UserID != "u1" || st.Username != "alice" {
		t.Fatalf("%+v %v", st, ok)
	}
	if _, ok := verifyMFA(signer, tok, now.Add(6*time.Minute)); ok {
		t.Fatal("过期应失败")
	}
	if _, ok := verifyMFA(signer, tok[:len(tok)-2]+"AA", now); ok {
		t.Fatal("签名错误应失败")
	}
	other, _ := crypto.NewSigner(bytes.Repeat([]byte{8}, 32))
	if _, ok := verifyMFA(other, tok, now); ok {
		t.Fatal("其他密钥应失败")
	}
	if _, ok := verifyMFA(signer, "garbage", now); ok {
		t.Fatal("格式错误应失败")
	}
}

func TestParseDurationSetting(t *testing.T) {
	for in, want := range map[string]time.Duration{`"8h"`: 8 * time.Hour, `3600`: time.Hour, `"30m"`: 30 * time.Minute} {
		got, err := parseDurationSetting(json.RawMessage(in))
		if err != nil || got != want {
			t.Errorf("%s: %v %v", in, got, err)
		}
	}
	for _, bad := range []string{`"abc"`, `-5`, `"0s"`, `{}`} {
		if _, err := parseDurationSetting(json.RawMessage(bad)); err == nil {
			t.Errorf("%s 应失败", bad)
		}
	}
}
