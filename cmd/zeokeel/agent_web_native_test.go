package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/assistant"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// 模型自带联网搜索（ADR-477）：Anthropic 协议支持，请求带服务端工具；回复中的服务端工具块映射为 server_tool 块，
// 再次发送时原样回传；OpenAI 兼容协议不支持。
func TestAgentModelAdapterNativeWebSearch(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("解码请求: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, e := range []string{
			`{"type":"message_start","message":{"usage":{"input_tokens":5}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","id":"srv1","name":"web_search","input":{"query":"x"}}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"web_search_tool_result","tool_use_id":"srv1","content":[]}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"content_block_start","index":2,"content_block":{"type":"thinking","thinking":"t","signature":"s"}}`,
			`{"type":"content_block_stop","index":2}`,
			`{"type":"content_block_start","index":3,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":3,"delta":{"type":"text_delta","text":"晴"}}`,
			`{"type":"content_block_delta","index":3,"delta":{"type":"citations_delta","citation":{"type":"web_search_result_location","url":"https://w.example/sh","title":"天气"}}}`,
			`{"type":"content_block_stop","index":3}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`,
			`{"type":"message_stop"}`,
		} {
			_, _ = io.WriteString(w, "data: "+e+"\n\n")
		}
	}))
	defer srv.Close()
	adapter := &agentModelAdapter{settings: &fakeAgentSettingsSource{s: assistant.Settings{
		Provider: assistant.ProviderAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "m"}}, doer: testAgentDoer(t)}
	if !adapter.SupportsModelWebSearch(context.Background(), "personal") {
		t.Fatal("Anthropic 协议应支持模型自带搜索")
	}
	prior := json.RawMessage(`{"type":"server_tool_use","id":"srv0","name":"web_search","input":{"query":"旧"}}`)
	out, err := adapter.Stream(context.Background(), platform.AgentModelRequest{
		WebSearch: &platform.AgentModelWebSearch{MaxUses: 2},
		Messages: []platform.AgentMessage{
			{Role: platform.AgentRoleUser, Content: []platform.AgentContentBlock{{Type: platform.AgentBlockText, Text: "查"}}},
			{Role: platform.AgentRoleAssistant, Content: []platform.AgentContentBlock{{Type: platform.AgentBlockServerTool, Raw: prior},
				{Type: platform.AgentBlockText, Text: "旧答", Citations: json.RawMessage(`[{"type":"web_search_result_location","url":"https://o.example"}]`)}}},
		},
	}, nil)
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	raw, _ := json.Marshal(body)
	if !strings.Contains(string(raw), `"type":"`+assistant.WebSearchToolType+`"`) || !strings.Contains(string(raw), `"max_uses":2`) || !strings.Contains(string(raw), `"id":"srv0"`) {
		t.Fatalf("请求应带服务端搜索工具并回传服务端工具块: %s", raw)
	}
	if len(out.Content) != 3 || out.Content[0].Type != platform.AgentBlockServerTool || out.Content[1].Type != platform.AgentBlockServerTool ||
		!strings.Contains(string(out.Content[1].Raw), "web_search_tool_result") {
		t.Fatalf("服务端工具块应映射为 server_tool（思考块仍不进入）: %+v", out.Content)
	}
	// 引用（ADR-481）：回复文本块带上 citations，检查点里的引用随文本块回传
	if c := out.Content[2]; c.Type != platform.AgentBlockText || !strings.Contains(string(c.Citations), "https://w.example/sh") {
		t.Fatalf("文本块应保留引用: %+v", c)
	}
	if !strings.Contains(string(raw), `"url":"https://o.example"`) {
		t.Fatalf("检查点文本块的引用应回传: %s", raw)
	}

	openai := &agentModelAdapter{settings: &fakeAgentSettingsSource{s: assistant.Settings{
		Provider: assistant.ProviderOpenAICompatible, BaseURL: "http://x", APIKey: "k", Model: "m"}}, doer: testAgentDoer(t)}
	if openai.SupportsModelWebSearch(context.Background(), "personal") {
		t.Fatal("OpenAI 兼容协议不支持模型自带搜索")
	}
}
