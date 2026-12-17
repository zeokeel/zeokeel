package assistant

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 思考回调经 context 传入（ADR-325）：Anthropic 的 thinking_delta 外送，正文增量与响应内容不变。
func TestAnthropicStreamThinkingSink(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			anthropicEvent("message_start", `{"type":"message_start","message":{"id":"m1","usage":{"input_tokens":1,"output_tokens":1}}}`),
			anthropicEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`),
			anthropicEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"先想"}}`),
			anthropicEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"一想"}}`),
			anthropicEvent("content_block_stop", `{"type":"content_block_stop","index":0}`),
			anthropicEvent("content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`),
			anthropicEvent("content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"答案"}}`),
			anthropicEvent("content_block_stop", `{"type":"content_block_stop","index":1}`),
			anthropicEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`),
			anthropicEvent("message_stop", `{"type":"message_stop"}`),
		)
	}))
	defer srv.Close()
	p, err := NewProvider(Settings{Provider: ProviderAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "m"}, testDoer(t))
	require.NoError(t, err)
	var thinking, text []string
	ctx := WithThinkingSink(context.Background(), func(s string) { thinking = append(thinking, s) })
	resp, err := p.Stream(ctx, &Request{Model: "m", MaxTokens: 10}, func(s string) { text = append(text, s) })
	require.NoError(t, err)
	assert.Equal(t, []string{"先想", "一想"}, thinking)
	assert.Equal(t, []string{"答案"}, text)
	require.Len(t, resp.Content, 2)
	assert.Equal(t, BlockOpaque, resp.Content[0].Type, "思考块仍按 opaque 回传")
	assert.Equal(t, TextBlock("答案"), resp.Content[1])
}

// OpenAI 兼容端的 reasoning_content（DeepSeek、通义）与 reasoning（部分网关）外送为思考，不进入正文。
func TestOpenAIStreamReasoningSink(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			openAIChunk(`{"choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"推理一"}}]}`),
			openAIChunk(`{"choices":[{"index":0,"delta":{"reasoning":"推理二"}}]}`),
			openAIChunk(`{"choices":[{"index":0,"delta":{"content":"结论"}}]}`),
			openAIChunk(`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`),
			openAIChunk(`[DONE]`),
		)
	}))
	defer srv.Close()
	p, err := NewProvider(Settings{Provider: ProviderOpenAICompatible, BaseURL: srv.URL + "/v1", APIKey: "k", Model: "m"}, testDoer(t))
	require.NoError(t, err)
	var thinking, text []string
	ctx := WithThinkingSink(context.Background(), func(s string) { thinking = append(thinking, s) })
	resp, err := p.Stream(ctx, &Request{Model: "m", MaxTokens: 10}, func(s string) { text = append(text, s) })
	require.NoError(t, err)
	assert.Equal(t, []string{"推理一", "推理二"}, thinking)
	assert.Equal(t, []string{"结论"}, text)
	assert.Equal(t, []Block{TextBlock("结论")}, resp.Content)
}

// 没有思考回调时照常工作（旧调用方）。
func TestThinkingSinkAbsent(t *testing.T) {
	assert.Nil(t, ThinkingSinkFrom(context.Background()))
	assert.Nil(t, ThinkingSinkFrom(WithThinkingSink(context.Background(), nil)))
}
