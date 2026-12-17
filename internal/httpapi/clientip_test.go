package httpapi

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// Server.clientIP 使用 httpx.ClientIP 的 trusted_proxies 规则（第 15.1.2 节）：
// 可信代理取 XFF 链中最右侧不可信地址，全部可信取最左；无法识别来源时为空串（不能是 "invalid IP"）。
func TestServerClientIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	cases := []struct {
		name   string
		remote string
		xff    string
		want   string
	}{
		{name: "无 XFF 对端", remote: "10.1.2.3:5555", want: "10.1.2.3"},
		{name: "可信代理取最右侧不可信", remote: "10.0.0.2:5555", xff: "203.0.113.7, 10.0.0.9", want: "203.0.113.7"},
		{name: "全部可信取最左", remote: "10.0.0.2:5555", xff: "10.1.1.1, 10.0.0.9", want: "10.1.1.1"},
		{name: "XFF 解析失败回退对端", remote: "10.0.0.2:5555", xff: "garbage", want: "10.0.0.2"},
		{name: "不可信对端忽略 XFF", remote: "198.51.100.7:5555", xff: "203.0.113.7", want: "198.51.100.7"},
		{name: "无法解析的来源为空串", remote: "garbage", want: ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			reg := &fakeReg{res: &contract.Result{Value: map[string]any{"ok": true}}}
			tok := &fakeTokens{}
			s, err := New(Options{Registry: reg, Sessions: fakeSessions{}, Tokens: tok, PublicURL: site + "/", TrustedProxies: trusted})
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(http.MethodPost, "/api/call/crm.customer.query", strings.NewReader(`{}`))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer good")
			r.Header.Set("Origin", site)
			r.RemoteAddr = c.remote
			if c.xff != "" {
				r.Header.Set("X-Forwarded-For", c.xff)
			}
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("请求失败：%d %s", w.Code, w.Body)
			}
			if tok.ip != c.want {
				t.Fatalf("令牌校验拿到的 IP = %q，期望 %q", tok.ip, c.want)
			}
		})
	}
}
