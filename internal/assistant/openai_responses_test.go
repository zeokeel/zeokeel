package assistant

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// OpenAI Responses 协议（POST {base_url}/responses，ADR-520）。

// responsesEvent 构造一条 Responses 流事件（event 行取 data 中的 type）。
func responsesEvent(data string) string {
	var v struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal([]byte(data), &v)
	return "event: " + v.Type + "\ndata: " + data
}

func TestOpenAIResponsesStream(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/responses", r.URL.Path)
		assert.Equal(t, "Bearer k-oa", r.Header.Get("Authorization"))
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		sse(w,
			responsesEvent(`{"type":"response.created","response":{"status":"in_progress"}}`),
			responsesEvent(`{"type":"response.reasoning_summary_text.delta","delta":"想一想"}`),
			responsesEvent(`{"type":"response.output_text.delta","delta":"好"}`),
			responsesEvent(`{"type":"response.output_text.delta","delta":"的"}`),
			responsesEvent(`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"fc_1","call_id":"c1","name":"dsl_get","arguments":""}}`),
			responsesEvent(`{"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":1,"delta":"{\"ver"}`),
			responsesEvent(`{"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":1,"delta":"sion\":2}"}`),
			responsesEvent(`{"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","id":"fc_1","call_id":"c1","name":"dsl_get","arguments":"{\"version\":2}"}}`),
			responsesEvent(`{"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","id":"fc_2","call_id":"c2","name":"dsl_schema","arguments":""}}`),
			responsesEvent(`{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":70,"output_tokens":9,"input_tokens_details":{"cached_tokens":20}}}}`),
		)
	}))
	defer srv.Close()
	p, err := NewProvider(Settings{Provider: ProviderOpenAIResponses, BaseURL: srv.URL + "/v1", APIKey: "k-oa", Model: "gpt-5"}, testDoer(t))
	require.NoError(t, err)
	img := Image{MediaType: "image/png", Data: []byte{1, 2, 3}}
	req := &Request{
		Model: "gpt-5", System: "系统", MaxTokens: 500,
		Tools: []ToolDef{{Name: "dsl_get", Description: "获取", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		Messages: []Message{
			{Role: RoleUser, Content: []Block{TextBlock("你好"), {Type: BlockImage, Images: []Image{img}}}},
			{Role: RoleAssistant, Content: []Block{
				{Type: BlockOpaque, Provider: ProviderAnthropic, Raw: json.RawMessage(`{"type":"thinking"}`)},
				TextBlock("查一下"),
				{Type: BlockToolUse, ID: "c0", Name: "dsl_get", Input: json.RawMessage(`{}`)},
			}},
			{Role: RoleUser, Content: []Block{{Type: BlockToolResult, ToolUseID: "c0", Content: `{"ok":true}`, Images: []Image{img}}, TextBlock("继续")}},
		},
	}
	var deltas, thinking []string
	ctx := WithThinkingSink(context.Background(), func(s string) { thinking = append(thinking, s) })
	resp, err := p.Stream(ctx, req, func(s string) { deltas = append(deltas, s) })
	require.NoError(t, err)

	assert.Equal(t, "gpt-5", body["model"])
	assert.Equal(t, "系统", body["instructions"])
	assert.Equal(t, true, body["stream"])
	assert.Equal(t, false, body["store"], "平台每次发送完整历史，不让服务端保存对话")
	assert.EqualValues(t, 500, body["max_output_tokens"])
	assert.Equal(t, []any{map[string]any{"type": "function", "name": "dsl_get", "description": "获取",
		"parameters": map[string]any{"type": "object"}}}, body["tools"])
	const dataURI = "data:image/png;base64,AQID"
	assert.Equal(t, []any{
		map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "input_text", "text": "你好"},
			map[string]any{"type": "input_image", "image_url": dataURI}}},
		map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "查一下"}}},
		map[string]any{"type": "function_call", "call_id": "c0", "name": "dsl_get", "arguments": "{}"},
		map[string]any{"type": "function_call_output", "call_id": "c0", "output": `{"ok":true}`},
		map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "input_text", "text": openAIToolImagesNote},
			map[string]any{"type": "input_image", "image_url": dataURI}}},
		map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_text", "text": "继续"}}},
	}, body["input"])

	assert.Equal(t, []string{"好", "的"}, deltas)
	assert.Equal(t, []string{"想一想"}, thinking)
	assert.Equal(t, StopToolUse, resp.StopReason)
	assert.Equal(t, Usage{InputTokens: 50, OutputTokens: 9, CacheReadTokens: 20}, resp.Usage)
	require.Len(t, resp.Content, 3)
	assert.Equal(t, TextBlock("好的"), resp.Content[0])
	assert.Equal(t, "c1", resp.Content[1].ID)
	assert.Equal(t, "dsl_get", resp.Content[1].Name)
	assert.JSONEq(t, `{"version":2}`, string(resp.Content[1].Input))
	assert.Equal(t, "c2", resp.Content[2].ID)
	assert.JSONEq(t, `{}`, string(resp.Content[2].Input), "空参数视为 {}")
}

func TestOpenAIResponsesStopReasons(t *testing.T) {
	cases := map[string]StopReason{
		`{"type":"response.completed","response":{"status":"completed"}}`:                                                       StopEndTurn,
		`{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}}`: StopMaxTokens,
		`{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"content_filter"}}}`:    StopRefusal,
	}
	for final, want := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sse(w, responsesEvent(`{"type":"response.output_text.delta","delta":"x"}`), responsesEvent(final))
		}))
		p, _ := NewProvider(Settings{Provider: ProviderOpenAIResponses, BaseURL: srv.URL, APIKey: "k", Model: "m"}, testDoer(t))
		resp, err := p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 16}, nil)
		require.NoError(t, err, final)
		assert.Equal(t, want, resp.StopReason, final)
		srv.Close()
	}
}

func TestOpenAIResponsesErrors(t *testing.T) {
	for name, events := range map[string][]string{
		"error 事件":        {responsesEvent(`{"type":"error","code":"bad","message":"参数 temperature 不支持"}`)},
		"response.failed": {responsesEvent(`{"type":"response.failed","response":{"status":"failed","error":{"code":"x","message":"参数 temperature 不支持"}}}`)},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { sse(w, events...) }))
		p, _ := NewProvider(Settings{Provider: ProviderOpenAIResponses, BaseURL: srv.URL, APIKey: "k", Model: "m"}, testDoer(t))
		_, err := p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 16}, nil)
		require.Error(t, err, name)
		assert.Contains(t, contract.AsError(err).Message, "temperature", name)
		srv.Close()
	}

	// 流在 response.completed 之前中断：视为错误。
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, responsesEvent(`{"type":"response.output_text.delta","delta":"x"}`))
	}))
	p, _ := NewProvider(Settings{Provider: ProviderOpenAIResponses, BaseURL: srv.URL, APIKey: "k", Model: "m"}, testDoer(t))
	_, err := p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 16}, nil)
	require.Error(t, err)
	assert.Equal(t, contract.CodeUnavailable, contract.AsError(err).Code)
	srv.Close()

	// HTTP 错误：带服务的说明。
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"Unsupported parameter: 'temperature'"}}`)
	}))
	defer srv.Close()
	p, _ = NewProvider(Settings{Provider: ProviderOpenAIResponses, BaseURL: srv.URL, APIKey: "k", Model: "m"}, testDoer(t))
	_, err = p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 16}, nil)
	assert.Contains(t, contract.AsError(err).Message, "temperature")
}

func TestResolveAcceptsOpenAIResponses(t *testing.T) {
	s, err := Settings{Provider: ProviderOpenAIResponses, BaseURL: "https://api.openai.com/v1/", APIKey: "k", Model: "gpt-5"}.Resolve()
	require.NoError(t, err)
	assert.Equal(t, "https://api.openai.com/v1", s.BaseURL)
	_, err = Settings{Provider: ProviderOpenAIResponses, BaseURL: "https://api.openai.com/v1", APIKey: "k"}.Resolve()
	require.Error(t, err, "Responses 协议必须填模型名")
}
