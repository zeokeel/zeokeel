package assistant

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// bigArgs 生成约 n 字节的 propose_changes 参数 JSON（含中文与转义字符）。
func bigArgs(n int) string {
	var sb strings.Builder
	sb.WriteString(`{"summary":"新建应用","files":[`)
	for i := 0; sb.Len() < n; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		fmt.Fprintf(&sb, `{"path":"entities/e%d.yaml","content":"name: e%d\ntitle: \"实体 %d\"\nfields:\n  - name: f\n"}`, i, i, i)
	}
	sb.WriteString(`]}`)
	return sb.String()
}

// pieces 把 s 按 size 个字节切成片段（不切断 UTF-8 字符）。
func pieces(s string, size int) []string {
	var out []string
	for len(s) > 0 {
		n := min(size, len(s))
		for n < len(s) && !utf8Start(s[n]) {
			n++
		}
		out = append(out, s[:n])
		s = s[n:]
	}
	return out
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// 真实网关每个增量都带完整 JSON 包装（id、model、system_fingerprint、choices、usage:null 等）。
const openAIWrap = `{"id":"chatcmpl-0123456789abcdef0123456789abcdef","object":"chat.completion.chunk","created":1765432100,"model":"qwen3-max-2026-09-23","system_fingerprint":"fp_0123456789abcdef","service_tier":"default","choices":[{"index":0,"delta":%s,"logprobs":null,"finish_reason":null}],"usage":null}`

// 流式回复累计超过 1 MB（大量小片段，内容合计约 60 KB）时应完整收到（缺陷：曾报 "响应超过大小上限"）。
func TestOpenAIStreamManySmallChunksOver1MB(t *testing.T) {
	text := strings.Repeat("我来为你创建这个应用。", 1000) // 约 30 KB
	args := bigArgs(30 << 10)
	var total int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		bw := bufio.NewWriter(w)
		write := func(s string) {
			n, _ := io.WriteString(bw, "data: "+s+"\n\n")
			total += int64(n)
		}
		for _, p := range pieces(text, 3) {
			d, _ := json.Marshal(map[string]any{"content": p})
			write(fmt.Sprintf(openAIWrap, d))
		}
		for i, p := range pieces(args, 4) {
			tc := map[string]any{"index": 0, "function": map[string]any{"arguments": p}}
			if i == 0 {
				tc["id"], tc["type"] = "call_1", "function"
				tc["function"].(map[string]any)["name"] = "propose_changes"
			}
			d, _ := json.Marshal(map[string]any{"tool_calls": []any{tc}})
			write(fmt.Sprintf(openAIWrap, d))
		}
		write(`{"id":"x","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":null}`)
		write(`{"id":"x","choices":[],"usage":{"prompt_tokens":1234,"completion_tokens":5678,"total_tokens":6912}}`)
		write(`[DONE]`)
		_ = bw.Flush()
	}))
	defer srv.Close()
	p, err := NewProvider(Settings{Provider: ProviderOpenAICompatible, BaseURL: srv.URL, APIKey: "k", Model: "m"}, testDoer(t))
	require.NoError(t, err)
	var streamed strings.Builder
	resp, err := p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 10}, func(s string) { streamed.WriteString(s) })
	require.NoError(t, err)
	require.Greater(t, total, int64(1<<20), "测试数据应超过 1 MB")
	assert.Equal(t, text, streamed.String())
	require.Len(t, resp.Content, 2)
	assert.Equal(t, text, resp.Content[0].Text)
	assert.Equal(t, "propose_changes", resp.Content[1].Name)
	assert.Equal(t, "call_1", resp.Content[1].ID)
	assert.Equal(t, args, string(resp.Content[1].Input))
	assert.Equal(t, StopToolUse, resp.StopReason)
	assert.Equal(t, Usage{InputTokens: 1234, OutputTokens: 5678}, resp.Usage)
}

func TestAnthropicStreamManySmallChunksOver1MB(t *testing.T) {
	text := strings.Repeat("我来为你创建这个应用。", 1000)
	thinking := strings.Repeat("思考", 5000)
	args := bigArgs(30 << 10)
	var total int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		bw := bufio.NewWriter(w)
		write := func(typ, data string) {
			n, _ := io.WriteString(bw, anthropicEvent(typ, data)+"\n\n")
			total += int64(n)
		}
		write("message_start", `{"type":"message_start","message":{"id":"msg_0123456789","type":"message","role":"assistant","model":"claude-x","content":[],"stop_reason":null,"usage":{"input_tokens":321,"output_tokens":1}}}`)
		write("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`)
		for _, p := range pieces(thinking, 3) {
			d, _ := json.Marshal(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "thinking_delta", "thinking": p}})
			write("content_block_delta", string(d))
		}
		write("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig"}}`)
		write("content_block_stop", `{"type":"content_block_stop","index":0}`)
		write("content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`)
		for _, p := range pieces(text, 3) {
			d, _ := json.Marshal(map[string]any{"type": "content_block_delta", "index": 1, "delta": map[string]any{"type": "text_delta", "text": p}})
			write("content_block_delta", string(d))
		}
		write("content_block_stop", `{"type":"content_block_stop","index":1}`)
		write("content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"tu_1","name":"propose_changes","input":{}}}`)
		for _, p := range pieces(args, 4) {
			d, _ := json.Marshal(map[string]any{"type": "content_block_delta", "index": 2, "delta": map[string]any{"type": "input_json_delta", "partial_json": p}})
			write("content_block_delta", string(d))
		}
		write("content_block_stop", `{"type":"content_block_stop","index":2}`)
		write("message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":4321}}`)
		write("message_stop", `{"type":"message_stop"}`)
		_ = bw.Flush()
	}))
	defer srv.Close()
	p, err := NewProvider(Settings{Provider: ProviderAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "m"}, testDoer(t))
	require.NoError(t, err)
	resp, err := p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 10}, nil)
	require.NoError(t, err)
	require.Greater(t, total, int64(1<<20), "测试数据应超过 1 MB")
	require.Len(t, resp.Content, 3)
	var th map[string]any
	require.NoError(t, json.Unmarshal(resp.Content[0].Raw, &th))
	assert.Equal(t, thinking, th["thinking"])
	assert.Equal(t, "sig", th["signature"])
	assert.Equal(t, text, resp.Content[1].Text)
	assert.Equal(t, "propose_changes", resp.Content[2].Name)
	assert.Equal(t, args, string(resp.Content[2].Input))
	assert.Equal(t, StopToolUse, resp.StopReason)
	assert.Equal(t, Usage{InputTokens: 321, OutputTokens: 4321}, resp.Usage)
}

// 单个 SSE 事件超过 1 MB：确定性失败，不可重试，消息说明是单行超限。
func TestStreamLineTooLargeNotRetryable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		huge := strings.Repeat("x", 1<<20+10)
		if strings.HasSuffix(r.URL.Path, "/v1/messages") {
			sse(w, anthropicEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"`+huge+`"}}`))
			return
		}
		sse(w, openAIChunk(`{"choices":[{"index":0,"delta":{"content":"`+huge+`"}}]}`))
	}))
	defer srv.Close()
	for _, prov := range []string{ProviderOpenAICompatible, ProviderAnthropic} {
		t.Run(prov, func(t *testing.T) {
			p, _ := NewProvider(Settings{Provider: prov, BaseURL: srv.URL, APIKey: "k", Model: "m"}, testDoer(t))
			_, err := p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 5}, nil)
			var ce *contract.Error
			require.True(t, errors.As(err, &ce), "%v", err)
			assert.Equal(t, contract.CodeUnavailable, ce.Code)
			assert.False(t, ce.Retryable, "大小上限是确定性的，不应提示重试")
			assert.Contains(t, ce.Message, "单个事件超过 1 MB")
		})
	}
}

// 部分 OpenAI 兼容网关的 tool_calls 增量不带 index：按 id 区分不同调用，无 id 的片段续接上一个调用。
func TestOpenAIToolCallsWithoutIndex(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			openAIChunk(`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"a","type":"function","function":{"name":"dsl_get","arguments":"{\"x\""}}]}}]}`),
			openAIChunk(`{"choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":":1}"}}]}}]}`),
			openAIChunk(`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"b","type":"function","function":{"name":"dsl_schema","arguments":"{}"}}]}}]}`),
			openAIChunk(`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`),
			openAIChunk(`[DONE]`),
		)
	}))
	defer srv.Close()
	p, _ := NewProvider(Settings{Provider: ProviderOpenAICompatible, BaseURL: srv.URL, APIKey: "k", Model: "m"}, testDoer(t))
	resp, err := p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 5}, nil)
	require.NoError(t, err)
	require.Len(t, resp.Content, 2)
	assert.Equal(t, "a", resp.Content[0].ID)
	assert.JSONEq(t, `{"x":1}`, string(resp.Content[0].Input))
	assert.Equal(t, "b", resp.Content[1].ID)
	assert.Equal(t, "dsl_schema", resp.Content[1].Name)
}

// usage：部分网关在每个片段都带 usage（累计值，最后一个最大），或在带 finish_reason 的片段中一并给出；
// 全零的 usage 不覆盖已读到的值。
func TestOpenAIUsageVariants(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			openAIChunk(`{"choices":[{"index":0,"delta":{"content":"a"}}],"usage":{"prompt_tokens":10,"completion_tokens":1}}`),
			openAIChunk(`{"choices":[{"index":0,"delta":{"content":"b"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`),
			openAIChunk(`{"choices":[],"usage":{"prompt_tokens":0,"completion_tokens":0}}`),
			openAIChunk(`[DONE]`),
		)
	}))
	defer srv.Close()
	p, _ := NewProvider(Settings{Provider: ProviderOpenAICompatible, BaseURL: srv.URL, APIKey: "k", Model: "m"}, testDoer(t))
	resp, err := p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 5}, nil)
	require.NoError(t, err)
	assert.Equal(t, Usage{InputTokens: 10, OutputTokens: 2}, resp.Usage)
}

// Anthropic message_delta 的 usage 可能带 input_tokens（累计值）：有值时更新。
func TestAnthropicMessageDeltaInputTokens(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			anthropicEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":5,"output_tokens":1}}}`),
			anthropicEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":50,"output_tokens":7}}`),
			anthropicEvent("message_stop", `{"type":"message_stop"}`),
		)
	}))
	defer srv.Close()
	p, _ := NewProvider(Settings{Provider: ProviderAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "m"}, testDoer(t))
	resp, err := p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 5}, nil)
	require.NoError(t, err)
	assert.Equal(t, Usage{InputTokens: 50, OutputTokens: 7}, resp.Usage)
}
