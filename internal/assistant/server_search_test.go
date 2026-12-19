package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 模型自带联网搜索（第 21.8.6 节 "模型自带搜索"，ADR-477）：请求带服务端工具 web_search，
// 流中的 server_tool_use（参数经 input_json_delta 增量给出）与 web_search_tool_result 作为 opaque 块完整保留并原样回传，
// message_delta 的 usage.server_tool_use.web_search_requests 计入 Usage.WebSearchRequests。
func TestAnthropicServerWebSearch(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		sse(w,
			anthropicEvent("message_start", `{"type":"message_start","message":{"id":"m1","usage":{"input_tokens":50,"output_tokens":1}}}`),
			anthropicEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{}}}`),
			anthropicEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"query\":\"上海"}}`),
			anthropicEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"天气\"}"}}`),
			anthropicEvent("content_block_stop", `{"type":"content_block_stop","index":0}`),
			anthropicEvent("content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"web_search_tool_result","tool_use_id":"srvtoolu_1","content":[{"type":"web_search_result","title":"天气","url":"https://w.example/sh","encrypted_content":"enc","page_age":"1 天"}]}}`),
			anthropicEvent("content_block_stop", `{"type":"content_block_stop","index":1}`),
			anthropicEvent("content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"text","text":""}}`),
			anthropicEvent("content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"晴"}}`),
			anthropicEvent("content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"citations_delta","citation":{"type":"web_search_result_location","url":"https://w.example/sh"}}}`),
			anthropicEvent("content_block_stop", `{"type":"content_block_stop","index":2}`),
			anthropicEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":9,"server_tool_use":{"web_search_requests":1}}}`),
			anthropicEvent("message_stop", `{"type":"message_stop"}`),
		)
	}))
	defer srv.Close()

	p, err := NewProvider(Settings{Provider: ProviderAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "m"}, testDoer(t))
	require.NoError(t, err)
	prior := json.RawMessage(`{"type":"server_tool_use","id":"srvtoolu_0","name":"web_search","input":{"query":"旧"}}`)
	req := &Request{Model: "m", MaxTokens: 100, WebSearch: &WebSearchTool{MaxUses: 3},
		Tools: []ToolDef{{Name: "finish", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		Messages: []Message{
			{Role: RoleUser, Content: []Block{TextBlock("上海天气")}},
			{Role: RoleAssistant, Content: []Block{{Type: BlockOpaque, Provider: ProviderAnthropic, Raw: prior}}},
		}}
	resp, err := p.Stream(context.Background(), req, nil)
	require.NoError(t, err)

	tools := body["tools"].([]any)
	require.Len(t, tools, 2)
	assert.Equal(t, map[string]any{"type": WebSearchToolType, "name": "web_search", "max_uses": float64(3)}, tools[1])
	asst := body["messages"].([]any)[1].(map[string]any)["content"].([]any)
	assert.Equal(t, "srvtoolu_0", asst[0].(map[string]any)["id"], "服务端工具块原样回传")

	require.Len(t, resp.Content, 3)
	assert.Equal(t, BlockOpaque, resp.Content[0].Type)
	assert.JSONEq(t, `{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{"query":"上海天气"}}`, string(resp.Content[0].Raw))
	assert.Equal(t, BlockOpaque, resp.Content[1].Type)
	assert.Contains(t, string(resp.Content[1].Raw), `"encrypted_content":"enc"`)
	assert.Equal(t, BlockText, resp.Content[2].Type)
	assert.Equal(t, "晴", resp.Content[2].Text)
	// 逐句引用（citations_delta）按 Anthropic 响应格式保留在文本块上（ADR-481）
	assert.JSONEq(t, `[{"type":"web_search_result_location","url":"https://w.example/sh"}]`, string(resp.Content[2].Citations))
	assert.EqualValues(t, 1, resp.Usage.WebSearchRequests)
	assert.Equal(t, StopEndTurn, resp.StopReason)
}

// 没有开启模型自带搜索时不发送服务端工具。
func TestAnthropicNoServerWebSearchByDefault(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		sse(w, anthropicEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":1}}}`),
			anthropicEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`),
			anthropicEvent("message_stop", `{"type":"message_stop"}`))
	}))
	defer srv.Close()
	p, err := NewProvider(Settings{Provider: ProviderAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "m"}, testDoer(t))
	require.NoError(t, err)
	_, err = p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 10, Messages: []Message{{Role: RoleUser, Content: []Block{TextBlock("x")}}}}, nil)
	require.NoError(t, err)
	assert.NotContains(t, body, "tools")
}

// 文本块的引用原样回传（ADR-481）；没有引用时不带 citations 字段。
func TestAnthropicBlocksSendCitations(t *testing.T) {
	cites := json.RawMessage(`[{"type":"web_search_result_location","url":"https://a.example","title":"A","encrypted_index":"e1","cited_text":"x"}]`)
	out := anthropicBlocks([]Block{{Type: BlockText, Text: "晴", Citations: cites}, TextBlock("无引用")})
	raw, _ := json.Marshal(out)
	assert.JSONEq(t, `[{"type":"text","text":"晴","citations":[{"type":"web_search_result_location","url":"https://a.example","title":"A","encrypted_index":"e1","cited_text":"x"}]},{"type":"text","text":"无引用"}]`, string(raw))
}
