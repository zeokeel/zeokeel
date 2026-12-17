package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// doBearer 以 Authorization: Bearer 调用（不带 Origin 与 Cookie，模拟外部系统）。
func doBearer(t *testing.T, method, url, token, body string) (int, http.Header, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	require.NoError(t, err)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(b)
}

// ADR-080：个人访问令牌经 /api/call 调用；scope 限制；吊销后失效（NOTIFY）；OpenAPI 声明 Bearer。
func TestServe_APITokens(t *testing.T) {
	d := sharedDeploy(t)
	h := startServe(t, productionHooks(), "--config", d.configPath)
	defer func() {
		h.cancel()
		require.NoError(t, h.wait())
	}()
	sid := login(t, h.base, "admin", d.adminPass)
	code, _, body := doReq(t, "POST", h.base+"/api/call/platform.token.create", sid, `{"name":"集成测试","scopes":["platform:read"],"expiresInDays":1}`)
	require.Equal(t, 200, code, body)
	var created struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &created))
	require.True(t, strings.HasPrefix(created.Token, "zkp_"), body)

	code, _, body = doBearer(t, "POST", h.base+"/api/call/platform.user.me", created.Token, `{}`)
	require.Equal(t, 200, code, body)
	assert.Contains(t, body, `"admin"`)

	// scope 不足：platform:read 不能写
	code, _, body = doBearer(t, "POST", h.base+"/api/call/platform.notification.mark_read", created.Token, `{"all":true}`)
	assert.Equal(t, 403, code, body)
	assert.Contains(t, body, "insufficient_scope")

	// 令牌不能创建令牌（仅界面能力）
	code, _, _ = doBearer(t, "POST", h.base+"/api/call/platform.token.create", created.Token, `{"name":"x","scopes":["platform:read"],"expiresInDays":1}`)
	assert.Equal(t, 404, code)

	// OpenAPI：只含 scope 覆盖的能力，声明 bearer
	code, _, body = doBearer(t, "GET", h.base+"/api/openapi.json", created.Token, "")
	require.Equal(t, 200, code, body)
	assert.Contains(t, body, `"bearer"`)
	assert.Contains(t, body, "platform.user.me")
	assert.NotContains(t, body, "platform.app.create")

	// 无效令牌
	code, hdr, _ := doBearer(t, "POST", h.base+"/api/call/platform.user.me", created.Token+"x", `{}`)
	assert.Equal(t, 401, code)
	assert.Contains(t, hdr.Get("WWW-Authenticate"), `error="invalid_token"`)

	// 吊销后经 NOTIFY 在本实例失效
	code, _, body = doReq(t, "POST", h.base+"/api/call/platform.token.revoke", sid, `{"id":"`+created.ID+`"}`)
	require.Equal(t, 200, code, body)
	deadline := time.Now().Add(10 * time.Second)
	for {
		code, _, _ = doBearer(t, "POST", h.base+"/api/call/platform.user.me", created.Token, `{}`)
		if code == 401 || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	assert.Equal(t, 401, code, "吊销后应在缓存失效后拒绝")
}
