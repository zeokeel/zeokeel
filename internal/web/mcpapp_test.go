package web

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/fstest"
)

// MCP Apps 独立页面（第 12.8 节）：packages/renderer 构建的脚本与样式内联为一个 HTML（宿主沙箱 iframe 不能加载站点资源）。
func TestMCPAppPage(t *testing.T) {
	if _, err := LoadMCPApp(fstest.MapFS{".keep": {}}); !errors.Is(err, ErrMCPAppNotBuilt) {
		t.Fatalf("未构建: %v", err)
	}
	app, err := LoadMCPApp(fstest.MapFS{
		"mcpapp.js":  {Data: []byte(`var s="</script><b>";console.log(s)`)},
		"mcpapp.css": {Data: []byte(`body{margin:0}/*</style>*/`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	html, err := app.Page("新建<客户>", map[string]any{"app": "crm", "tool": "customer_create", "title": "</script><img>"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<!doctype html>", `<title>新建&lt;客户&gt;</title>`, `<div id="root"></div>`,
		`<script type="application/json" id="zeokeel-mcp-app">`, `body{margin:0}`, `console.log(s)`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("缺少 %q:\n%s", want, html)
		}
	}
	// 脚本、样式与配置中的结束标签被转义，不能提前闭合
	if strings.Count(html, "</script>") != 2 || strings.Count(html, "</style>") != 1 || strings.Contains(html, "<img>") {
		t.Fatalf("结束标签未转义:\n%s", html)
	}
	start := strings.Index(html, `id="zeokeel-mcp-app">`) + len(`id="zeokeel-mcp-app">`)
	end := strings.Index(html[start:], "</script>")
	var cfg map[string]any
	if err := json.Unmarshal([]byte(html[start:start+end]), &cfg); err != nil || cfg["title"] != "</script><img>" || cfg["tool"] != "customer_create" {
		t.Fatalf("配置: %v %v", cfg, err)
	}
	// 内嵌产物：未构建时返回 ErrMCPAppNotBuilt，构建后可加载
	if _, err := LoadMCPApp(MCPAppDist()); err != nil && !errors.Is(err, ErrMCPAppNotBuilt) {
		t.Fatal(err)
	}
}
