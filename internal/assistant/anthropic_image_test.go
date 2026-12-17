package assistant

import (
	"encoding/json"
	"strings"
	"testing"
)

// 工具结果带图片（read_file 读图，ADR-311）：Anthropic 协议的 tool_result.content 改为 [text, image] 数组；无图片时仍为字符串。
func TestAnthropicToolResultImages(t *testing.T) {
	out := anthropicBlocks([]Block{
		{Type: BlockToolResult, ToolUseID: "t1", Content: `{"kind":"image"}`, Images: []Image{{MediaType: "image/png", Data: []byte{1, 2, 3}}}},
		{Type: BlockToolResult, ToolUseID: "t2", Content: "纯文本"},
	})
	raw, _ := json.Marshal(out)
	s := string(raw)
	if !strings.Contains(s, `"content":[{"text":"{\"kind\":\"image\"}","type":"text"},{"source":{"data":"AQID","media_type":"image/png","type":"base64"},"type":"image"}]`) {
		t.Fatalf("带图片的工具结果: %s", s)
	}
	if !strings.Contains(s, `"content":"纯文本"`) {
		t.Fatalf("无图片时保持字符串: %s", s)
	}
	// 图片不进会话存储格式
	b, _ := json.Marshal(Block{Type: BlockToolResult, Images: []Image{{MediaType: "image/png", Data: []byte{1}}}})
	if strings.Contains(string(b), "image") {
		t.Fatalf("Images 不应序列化: %s", b)
	}
}
