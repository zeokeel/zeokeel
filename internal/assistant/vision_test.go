package assistant

import (
	"encoding/json"
	"strings"
	"testing"
)

// 用户消息里的图片（员工附件，ADR-432）：Anthropic 协议为 user 消息的 image 块（base64）。
func TestAnthropicUserImageBlock(t *testing.T) {
	out := anthropicBlocks([]Block{
		TextBlock("看看这张截图"),
		{Type: BlockImage, Images: []Image{{MediaType: "image/png", Data: []byte{1, 2, 3}}}},
	})
	raw, _ := json.Marshal(out)
	s := string(raw)
	want := `[{"text":"看看这张截图","type":"text"},{"source":{"data":"AQID","media_type":"image/png","type":"base64"},"type":"image"}]`
	if s != want {
		t.Fatalf("Anthropic 图片块:\n got %s\nwant %s", s, want)
	}
	// 没有加载到图片字节的图片块（模型不支持读图 / 读取失败）不发送
	out = anthropicBlocks([]Block{TextBlock("x"), {Type: BlockImage}})
	if raw, _ := json.Marshal(out); strings.Contains(string(raw), "image") {
		t.Fatalf("空图片块不应发送: %s", raw)
	}
}

// OpenAI 兼容协议：用户消息带图片时 content 为 [text, image_url(data URI)…] 数组；无图片时仍为字符串。
func TestOpenAIUserImageParts(t *testing.T) {
	msgs := openAIMessages("sys", []Message{
		{Role: RoleUser, Content: []Block{TextBlock("看看这张截图"), {Type: BlockImage, Images: []Image{{MediaType: "image/jpeg", Data: []byte{1, 2, 3}}}}}},
		{Role: RoleAssistant, Content: []Block{TextBlock("好的")}},
		{Role: RoleUser, Content: []Block{TextBlock("纯文本"), {Type: BlockImage}}},
	})
	raw, _ := json.Marshal(msgs)
	s := string(raw)
	if !strings.Contains(s, `{"content":[{"text":"看看这张截图","type":"text"},{"image_url":{"url":"data:image/jpeg;base64,AQID"},"type":"image_url"}],"role":"user"}`) {
		t.Fatalf("带图片的用户消息: %s", s)
	}
	if !strings.Contains(s, `{"content":"纯文本","role":"user"}`) {
		t.Fatalf("无图片字节时保持字符串: %s", s)
	}
}

// OpenAI 兼容协议的 tool 消息只能是文本：read_file 读到的图片以紧随其后的一条 user 消息交给模型（ADR-432）。
func TestOpenAIToolResultImages(t *testing.T) {
	msgs := openAIMessages("", []Message{
		{Role: RoleAssistant, Content: []Block{{Type: BlockToolUse, ID: "c1", Name: "read_file", Input: json.RawMessage(`{"path":"a.png"}`)}}},
		{Role: RoleUser, Content: []Block{
			{Type: BlockToolResult, ToolUseID: "c1", Content: `{"kind":"image"}`, Images: []Image{{MediaType: "image/png", Data: []byte{1, 2, 3}}}},
		}},
	})
	raw, _ := json.Marshal(msgs)
	s := string(raw)
	if len(msgs) != 3 {
		t.Fatalf("应为 assistant + tool + user(图片) 三条: %s", s)
	}
	if msgs[1]["role"] != "tool" || msgs[1]["content"] != `{"kind":"image"}` {
		t.Fatalf("tool 消息保持文本: %s", s)
	}
	if msgs[2]["role"] != "user" || !strings.Contains(s, `"image_url":{"url":"data:image/png;base64,AQID"}`) || !strings.Contains(s, "上面工具读取到的图片") {
		t.Fatalf("图片以紧随其后的 user 消息交给模型: %s", s)
	}
}

// 读图能力以设置的 Vision 为准（ADR-430），不再按协议判断。
func TestSettingsVisionCarried(t *testing.T) {
	s, err := Settings{Provider: ProviderOpenAICompatible, BaseURL: "http://x", APIKey: "k", Model: "gpt-4o", Vision: true}.Resolve()
	if err != nil || !s.Vision {
		t.Fatalf("Resolve 应保留 Vision: %+v %v", s, err)
	}
}
