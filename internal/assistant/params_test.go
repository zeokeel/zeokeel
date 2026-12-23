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

// 模型参数（ADR-520）：管理员自定义的请求参数并入请求体；平台控制的字段不能覆盖。

// captureBody 启动一个只记录请求体并回放 events 的模型服务。
func captureBody(t *testing.T, path string, body *map[string]any, events ...string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, path, r.URL.Path)
		require.NoError(t, json.NewDecoder(r.Body).Decode(body))
		sse(w, events...)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestProvidersSendModelParams(t *testing.T) {
	params := map[string]any{"temperature": 1.0, "top_p": 0.8, "extra_body": map[string]any{"x": "y"}}
	cases := []struct {
		name, provider, path, base string
		events                     []string
		reservedKey                string
	}{
		{"openai_compatible", ProviderOpenAICompatible, "/v1/chat/completions", "/v1",
			[]string{openAIChunk(`{"choices":[{"index":0,"delta":{"content":"x"},"finish_reason":"stop"}]}`), openAIChunk("[DONE]")}, "max_tokens"},
		{"openai_responses", ProviderOpenAIResponses, "/v1/responses", "/v1",
			[]string{responsesEvent(`{"type":"response.output_text.delta","delta":"x"}`),
				responsesEvent(`{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":1,"output_tokens":1}}}`)}, "max_output_tokens"},
		{"anthropic", ProviderAnthropic, "/v1/messages", "",
			[]string{anthropicEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":1}}}`),
				anthropicEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`),
				anthropicEvent("message_stop", `{"type":"message_stop"}`)}, "max_tokens"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var body map[string]any
			srv := captureBody(t, c.path, &body, c.events...)
			// 平台控制的字段即使混进参数（未经校验的旧数据）也不覆盖。
			ps := map[string]any{c.reservedKey: 3, "model": "evil"}
			for k, v := range params {
				ps[k] = v
			}
			p, err := NewProvider(Settings{Provider: c.provider, BaseURL: srv.URL + c.base, APIKey: "k", Model: "m", Params: ps}, testDoer(t))
			require.NoError(t, err)
			_, err = p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 500,
				Messages: []Message{{Role: RoleUser, Content: []Block{TextBlock("hi")}}}}, nil)
			require.NoError(t, err)
			assert.Equal(t, 1.0, body["temperature"])
			assert.Equal(t, 0.8, body["top_p"])
			assert.Equal(t, map[string]any{"x": "y"}, body["extra_body"])
			assert.Equal(t, "m", body["model"])
			assert.EqualValues(t, 500, body[c.reservedKey])
			assert.Equal(t, true, body["stream"])
		})
	}
}
