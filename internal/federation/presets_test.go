package federation

import (
	"net/url"
	"testing"
)

// 内置推荐连接（ADR-497）：Notion、腾讯文档、Linear 的官方托管 MCP 服务，员工一键连接、各自 OAuth 授权。
func TestMCPPresets(t *testing.T) {
	want := map[string]string{
		"notion":       "https://mcp.notion.com/mcp",
		"tencent-docs": "https://docs.qq.com/openapi/mcp",
		"linear":       "https://mcp.linear.app/mcp",
	}
	if len(MCPPresets) != len(want) {
		t.Fatalf("推荐连接数量 = %d，期望 %d", len(MCPPresets), len(want))
	}
	for _, p := range MCPPresets {
		if want[p.Key] != p.URL {
			t.Errorf("%s 的地址 = %q，期望 %q", p.Key, p.URL, want[p.Key])
		}
		if u, err := url.Parse(p.URL); err != nil || u.Scheme != "https" {
			t.Errorf("%s 的地址必须是 https：%q", p.Key, p.URL)
		}
		if p.Title == "" || p.Description == "" {
			t.Errorf("%s 缺少名称或说明", p.Key)
		}
	}
}
