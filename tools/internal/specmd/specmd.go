// Package specmd 提供规格 Markdown 解析的共用小工具（tools/routecheck 与 tools/versioncheck 共用）。
// 只处理本项目规格文档的固定写法：编号标题（## 10.12 …）与行内反引号、Markdown 表格行。
package specmd

import (
	"regexp"
	"strings"
)

var (
	// HeadingRE 匹配形如 "## 10.12 路由白名单" 的编号标题；第 1 组为章节号（如 10.12）。
	HeadingRE = regexp.MustCompile(`^#{2,6}\s+(\d+(?:\.\d+)*)\s`)
	// TickRE 匹配行内反引号内容；第 1 组为反引号内的文本（可能含首尾空格，取用方按需 TrimSpace）。
	TickRE = regexp.MustCompile("`([^`]+)`")
)

// Ticks 返回 s 中所有反引号内容（已 TrimSpace）。
func Ticks(s string) []string {
	var out []string
	for _, m := range TickRE.FindAllStringSubmatch(s, -1) {
		out = append(out, strings.TrimSpace(m[1]))
	}
	return out
}

// Cells 把一行 Markdown 表格拆成单元格（去掉首尾的 |、每格 TrimSpace）。
func Cells(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	parts := strings.Split(line, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}
