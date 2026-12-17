package e2e

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const mcpAppsDSL = `apiVersion: paas.example.com/v1alpha1
kind: Application
metadata: {name: mapp, title: 卡片应用}
spec:
  timezone: Asia/Shanghai
  mcp: {stage: write}
---
apiVersion: paas.example.com/v1alpha1
kind: Object
metadata: {name: customer, title: 客户}
spec:
  titleField: name
  schema:
    type: object
    required: [name]
    properties:
      name: {type: string, title: 客户名称, maxLength: 200}
  mcp: {tier: core}
`

// MCP Apps（第 12.8 节）：真实二进制内嵌 packages/renderer 构建的页面；声明扩展的客户端看到 ui:// 引用并能读取页面。
func TestMCPAppsEndToEnd(t *testing.T) {
	if _, err := os.Stat(filepath.Join(repoRoot(t), "internal/web/mcpapp/mcpapp.js")); err != nil {
		t.Skip("MCP Apps 页面未构建（web/ 下 pnpm build）")
	}
	e := setup(t)
	ctx := context.Background()
	admin := e.login("admin", adminPass)
	e.createApp(admin, "mapp", "卡片应用", mcpAppsDSL)
	// 等发布后的对象能力进入注册表快照（迁移完成与快照加载异步）。
	e.waitCapability(admin, "mapp.customer.query", map[string]any{})
	e.sql(`INSERT INTO platform.oauth_client (id, kind, name, redirect_uris, status, created_at)
		VALUES ($1, 'registered', 'E2E Agent', $2, 'active', now())`, clientID, []string{redirectURI})
	resource := e.base + "/mcp/apps/mapp"
	token := e.oauthToken(admin, resource, "app:mapp:read app:mapp:write")
	s := e.mcpSession(ctx, resource, token)

	meta := mcp.Meta{"io.modelcontextprotocol/clientCapabilities": map[string]any{
		"extensions": map[string]any{"io.modelcontextprotocol/ui": map[string]any{"mimeTypes": []string{"text/html;profile=mcp-app"}}}}}
	tl, err := s.ListTools(ctx, &mcp.ListToolsParams{Meta: meta})
	require.NoError(t, err)
	uri := ""
	for _, tool := range tl.Tools {
		if tool.Name == "customer_create" {
			if ui, ok := tool.Meta["ui"].(map[string]any); ok {
				uri, _ = ui["resourceUri"].(string)
			}
		}
	}
	require.Equal(t, "ui://mapp/customer_create", uri)

	rr, err := s.ReadResource(ctx, &mcp.ReadResourceParams{Meta: meta, URI: uri})
	require.NoError(t, err)
	require.Len(t, rr.Contents, 1)
	assert.Equal(t, "text/html;profile=mcp-app", rr.Contents[0].MIMEType)
	html := rr.Contents[0].Text
	assert.True(t, strings.HasPrefix(html, "<!doctype html>"))
	const open = `<script type="application/json" id="zeokeel-mcp-app">`
	i := strings.Index(html, open)
	require.Positive(t, i)
	rest := html[i+len(open):]
	var cfg map[string]any
	require.NoError(t, json.Unmarshal([]byte(rest[:strings.Index(rest, "</script>")]), &cfg))
	assert.Equal(t, "customer_create", cfg["tool"])
	assert.Equal(t, "form", cfg["kind"])
	assert.Contains(t, cfg["inputSchema"].(map[string]any)["properties"], "name")

	// 未声明扩展（另一个会话）：工具不带 UI 引用
	tl, err = e.mcpSession(ctx, resource, token).ListTools(ctx, nil)
	require.NoError(t, err)
	for _, tool := range tl.Tools {
		assert.Nil(t, tool.Meta["ui"], tool.Name)
	}
}
