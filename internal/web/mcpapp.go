package web

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"regexp"
	"strings"
)

// mcpappDist 是 MCP Apps 独立页面的构建产物（第 12.8 节）：packages/renderer 的 vite.mcpapp.config.ts
// 输出 mcpapp.js（IIFE）与 mcpapp.css 到 internal/web/mcpapp。与 dist 分开存放，console 构建清空 dist 时不受影响；
// 生成物不入库（.gitignore 忽略该目录内容、只保留 .keep），由 web-build 构建期生成。
// 目录中始终有占位文件 .keep，未构建时 go build 仍可编译。
//
//go:embed all:mcpapp
var mcpappDist embed.FS

// ErrMCPAppNotBuilt 表示 MCP Apps 页面未构建（此时不提供 MCP Apps）。
var ErrMCPAppNotBuilt = errors.New("MCP Apps 页面未构建：请先在 web/ 下执行 pnpm build")

// MCPAppDist 返回内嵌的 MCP Apps 构建产物目录。
func MCPAppDist() fs.FS {
	sub, err := fs.Sub(mcpappDist, "mcpapp")
	if err != nil {
		panic(fmt.Sprintf("web: 内嵌目录无效: %v", err))
	}
	return sub
}

// MCPApp 是已加载的 MCP Apps 页面脚本与样式。
type MCPApp struct {
	js, css string
}

// LoadMCPApp 从构建产物目录读取 mcpapp.js 与 mcpapp.css；脚本不存在时返回 ErrMCPAppNotBuilt。
func LoadMCPApp(fsys fs.FS) (*MCPApp, error) {
	js, err := fs.ReadFile(fsys, "mcpapp.js")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrMCPAppNotBuilt
	}
	if err != nil {
		return nil, fmt.Errorf("读取 MCP Apps 脚本: %w", err)
	}
	css, err := fs.ReadFile(fsys, "mcpapp.css")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("读取 MCP Apps 样式: %w", err)
	}
	return &MCPApp{js: escapeEndTag(string(js), "script"), css: escapeEndTag(string(css), "style")}, nil
}

// bounded: 只读常量表，初始化后不再写入。
var endTags = map[string]*regexp.Regexp{
	"script": regexp.MustCompile(`(?i)</(script)`),
	"style":  regexp.MustCompile(`(?i)</(style)`),
}

// escapeEndTag 把内联内容中的 "</script"、"</style" 改写为 "<\/…"，避免提前闭合元素（JS 字符串与 CSS 中 "\/" 等价于 "/"）。
func escapeEndTag(s, tag string) string { return endTags[tag].ReplaceAllString(s, `<\/$1`) }

// Page 生成一个独立 HTML（MIME text/html;profile=mcp-app）：内联脚本与样式，页面配置 config 以 JSON 放在
// <script type="application/json" id="zeokeel-mcp-app"> 中。配置不得包含记录数据与令牌（第 12.8 节）。
func (a *MCPApp) Page(title string, config any) (string, error) {
	cfg, err := json.Marshal(config) // 默认转义 <、>、&，不会闭合 script 元素
	if err != nil {
		return "", fmt.Errorf("编码 MCP Apps 页面配置: %w", err)
	}
	var b strings.Builder
	b.WriteString(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">`)
	b.WriteString(`<meta name="viewport" content="width=device-width, initial-scale=1">`)
	b.WriteString(`<title>` + html.EscapeString(title) + `</title>`)
	b.WriteString(`<style>` + a.css + `</style></head><body><div id="root"></div>`)
	b.WriteString(`<script type="application/json" id="zeokeel-mcp-app">` + string(cfg) + `</script>`)
	b.WriteString(`<script>` + a.js + `</script></body></html>`)
	return b.String(), nil
}
