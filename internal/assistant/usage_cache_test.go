package assistant

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 缓存 token（ADR-281）：OpenAI 兼容接口的 cached_tokens 从 prompt_tokens 中拆出记为缓存读；
// 部分网关（DeepSeek 等）用 prompt_cache_hit_tokens。
func TestOpenAIUsageCachedTokens(t *testing.T) {
	for name, usage := range map[string]string{
		"details": `{"prompt_tokens":100,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":60}}`,
		"hit":     `{"prompt_tokens":100,"completion_tokens":5,"prompt_cache_hit_tokens":60,"prompt_cache_miss_tokens":40}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sse(w,
					openAIChunk(`{"choices":[{"index":0,"delta":{"content":"a"},"finish_reason":"stop"}]}`),
					openAIChunk(`{"choices":[],"usage":`+usage+`}`),
					openAIChunk(`[DONE]`),
				)
			}))
			defer srv.Close()
			p, _ := NewProvider(Settings{Provider: ProviderOpenAICompatible, BaseURL: srv.URL, APIKey: "k", Model: "m"}, testDoer(t))
			resp, err := p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 5}, nil)
			require.NoError(t, err)
			assert.Equal(t, Usage{InputTokens: 40, OutputTokens: 5, CacheReadTokens: 60}, resp.Usage)
			assert.Equal(t, int64(105), resp.Usage.Total(), "拆分后总数与之前相同")
		})
	}
}

// Anthropic：cache_read_input_tokens / cache_creation_input_tokens 分别记为缓存读、写（input_tokens 不含二者）。
func TestAnthropicUsageCacheTokens(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			anthropicEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":10,"output_tokens":1,"cache_read_input_tokens":300,"cache_creation_input_tokens":50}}}`),
			anthropicEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":7}}`),
			anthropicEvent("message_stop", `{"type":"message_stop"}`),
		)
	}))
	defer srv.Close()
	p, _ := NewProvider(Settings{Provider: ProviderAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "m"}, testDoer(t))
	resp, err := p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 5}, nil)
	require.NoError(t, err)
	assert.Equal(t, Usage{InputTokens: 10, OutputTokens: 7, CacheReadTokens: 300, CacheWriteTokens: 50}, resp.Usage)
	assert.Equal(t, int64(367), resp.Usage.Total())
}
