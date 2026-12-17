package mcpserver

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// textLimit 是成功结果文本内容的上限（规格第 10.10.3 节：超过 16 KB 截断）。
const textLimit = 16 * 1024

const replayHint = contract.ReplayText

// mapResult 把能力结果映射为 MCP 成功结果（规格第 10.10.3 节）：
// structuredContent = 能力输出；content = 一条文本（默认为输出的 JSON）；_meta 带快照信息（第 10.3 节）。
func mapResult(r *contract.Result, app string, viewSnapshot int64, snapshotKey string) *mcp.CallToolResult {
	if r == nil {
		r = &contract.Result{}
	}
	out := &mcp.CallToolResult{}
	text := r.Text
	if r.Value != nil {
		out.StructuredContent = r.Value
		if text == "" {
			b, err := json.Marshal(r.Value)
			if err != nil {
				return errorResult(contract.Wrap(contract.CodeInternal, err, "结果序列化失败"))
			}
			text = string(b)
		}
	}
	if r.Replayed {
		text = replayHint + "\n" + text
	}
	if len(text) > textLimit {
		cut := textLimit
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = text[:cut] + "\n…（结果过长已截断"
		if r.Value != nil {
			text += "，完整结果见 structuredContent"
		}
		text += "）"
	}
	out.Content = []mcp.Content{&mcp.TextContent{Text: text}}

	meta := mcp.Meta{}
	snapshot := viewSnapshot
	for k, v := range r.Meta {
		if k == MetaSnapshotNo {
			if n, ok := asInt64(v); ok {
				snapshot = n
			}
			continue
		}
		meta[k] = v
	}
	if snapshot > 0 {
		s := map[string]any{"snapshot": snapshot}
		if app != "" {
			s["app"] = app
		}
		meta[snapshotKey] = s
	}
	if len(meta) > 0 {
		out.Meta = meta
	}
	return out
}

func asInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case float64:
		return int64(n), true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	}
	return 0, false
}

// errorResult 生成 isError 结果：只带文本（一句中文说明 + 错误 JSON），不带 structuredContent（规格第 10.5.1 节）。
func errorResult(e *contract.Error) *mcp.CallToolResult {
	b, _ := json.Marshal(e)
	return textError(e.Message, string(b))
}

func textError(lines ...string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: strings.Join(lines, "\n")}}}
}

// flatError 生成确认相关的扁平 JSON 文本结果（规格第 10.6.3 节第 2、5 步给出的格式）。
func flatError(hint string, fields map[string]any) *mcp.CallToolResult {
	b, _ := json.Marshal(fields)
	return textError(string(b), hint)
}
