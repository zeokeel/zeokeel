package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testOrigin = "http://zeokeel.test"

// doReq 发送请求（带 Origin 与会话 Cookie），返回状态码、响应头与正文。
func doReq(t *testing.T, method, url, sid, body string) (int, http.Header, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Origin", testOrigin)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if sid != "" {
		req.AddCookie(&http.Cookie{Name: "__Host-zeokeel_sid", Value: sid})
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(b)
}

func login(t *testing.T, base, user, pass string) string {
	t.Helper()
	req, _ := http.NewRequest("POST", base+"/auth/login", strings.NewReader(`{"username":"`+user+`","password":"`+pass+`"}`))
	req.Header.Set("Origin", testOrigin)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	require.Equal(t, 200, resp.StatusCode, string(b))
	for _, c := range resp.Cookies() {
		if c.Name == "__Host-zeokeel_sid" {
			return c.Value
		}
	}
	t.Fatalf("登录响应没有会话 Cookie：%s", b)
	return ""
}

func TestServe_ProductionWiring(t *testing.T) {
	d := sharedDeploy(t)
	h := startServe(t, productionHooks(), "--config", d.configPath)

	code, body := httpGet(t, h.base+"/readyz")
	require.Equal(t, 200, code, body)

	// 浏览器会话 → /api/call 平台能力。
	sid := login(t, h.base, "admin", d.adminPass)
	code, _, body = doReq(t, "POST", h.base+"/api/call/platform.user.me", sid, `{}`)
	require.Equal(t, 200, code, body)
	assert.Contains(t, body, `"admin"`)

	code, _, body = doReq(t, "GET", h.base+"/api/capabilities", sid, "")
	require.Equal(t, 200, code, body)
	assert.Contains(t, body, "platform.app.create")

	// 未登录 → 401。
	code, _, _ = doReq(t, "POST", h.base+"/api/call/platform.user.me", "", `{}`)
	assert.Equal(t, 401, code)

	// OAuth 元数据与 MCP 端点（无 token → 401 + WWW-Authenticate）。
	code, _, body = doReq(t, "GET", h.base+"/.well-known/oauth-authorization-server", "", "")
	require.Equal(t, 200, code, body)
	var meta map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &meta))
	assert.Equal(t, testOrigin, meta["issuer"])
	code, hdr, _ := doReq(t, "POST", h.base+"/mcp/platform", "", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	assert.Equal(t, 401, code)
	assert.Contains(t, hdr.Get("WWW-Authenticate"), "resource_metadata")

	// 安全响应头包装整站。
	code, hdr, _ = doReq(t, "GET", h.base+"/", "", "")
	if code == http.StatusServiceUnavailable {
		t.Skip("前端未构建；运行 cmake --build build --target web-build 后重试")
	}
	assert.Equal(t, 200, code)
	assert.NotEmpty(t, hdr.Get("Content-Security-Policy"))

	h.cancel()
	require.NoError(t, h.wait())
}
