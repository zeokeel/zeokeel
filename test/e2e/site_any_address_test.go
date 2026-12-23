package e2e

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// 站点可经任意地址访问（ADR-521）：public_url 为 http://localhost:<port> 时，浏览器经内网 IP 地址（Host 不同）
// 能登录：Origin 等于请求自身的 origin 时放行，会话 Cookie 不带 __Host- 与 Secure；跨站 Origin 仍然 403。
func TestSiteReachableByAnyAddress(t *testing.T) {
	e := setup(t)
	u, err := url.Parse(e.base)
	require.NoError(t, err)
	lanHost := "192.168.77.20:" + u.Port()
	lanOrigin := "http://" + lanHost
	do := func(method, path, origin, body string, cookie *http.Cookie) *http.Response {
		req, _ := http.NewRequest(method, e.base+path, strings.NewReader(body))
		req.Host = lanHost
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		return resp
	}
	login := `{"username":"admin","password":"` + adminPass + `"}`

	resp := do("POST", "/auth/login", "http://evil.example", login, nil)
	resp.Body.Close()
	require.Equal(t, 403, resp.StatusCode, "跨站 Origin 应拒绝")

	resp = do("POST", "/auth/login", lanOrigin, login, nil)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.Equal(t, 200, resp.StatusCode, string(b))
	var sid *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "zeokeel_sid" {
			sid = c
		}
		require.NotEqual(t, cookieName, c.Name, "纯 HTTP 内网地址不应下发 __Host- Cookie")
	}
	require.NotNil(t, sid, "应下发 zeokeel_sid")
	require.False(t, sid.Secure, "纯 HTTP 内网地址的会话 Cookie 不能带 Secure")
	require.True(t, sid.HttpOnly)

	resp = do("POST", "/api/call/platform.user.me", lanOrigin, `{}`, sid)
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	require.Equal(t, 200, resp.StatusCode, string(b))
	require.Contains(t, string(b), `"admin"`)

	resp = do("POST", "/api/call/platform.user.me", "http://evil.example", `{}`, sid)
	resp.Body.Close()
	require.Equal(t, 403, resp.StatusCode, "带会话的跨站请求仍应拒绝")

	// 主地址（localhost，安全上下文）不认不带前缀的 Cookie
	req, _ := http.NewRequest("POST", e.base+"/api/call/platform.user.me", strings.NewReader(`{}`))
	req.Header.Set("Origin", e.base)
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "zeokeel_sid", Value: sid.Value})
	resp, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, 401, resp.StatusCode, "安全上下文只认 __Host- Cookie")
}
