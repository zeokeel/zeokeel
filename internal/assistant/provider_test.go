package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/outbound"
)

// testDoer 返回访问本机 httptest 服务的出站客户端（出站默认允许回环地址，第 16.6 节、ADR-027）。
func testDoer(t *testing.T) Doer {
	t.Helper()
	c, err := outbound.New(outbound.Options{})
	require.NoError(t, err)
	return c
}

func sse(w http.ResponseWriter, events ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, e := range events {
		_, _ = io.WriteString(w, e+"\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
}

func anthropicEvent(typ, data string) string { return "event: " + typ + "\ndata: " + data }

func TestReadSSE(t *testing.T) {
	in := "event: a\ndata: {\"x\":1}\n\n: comment\ndata: line1\ndata: line2\n\nevent: b\ndata: z\n"
	var got []string
	err := readSSE(strings.NewReader(in), func(ev, data string) error {
		got = append(got, ev+"|"+data)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"a|{\"x\":1}", "|line1\nline2", "b|z"}, got)
}

func TestNewProviderRejectsUnknown(t *testing.T) {
	_, err := NewProvider(Settings{Provider: "x"}, testDoer(t))
	require.Error(t, err)
}

func TestAnthropicStream(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/messages", r.URL.Path)
		assert.Equal(t, "k-ant", r.Header.Get("x-api-key"))
		assert.Equal(t, anthropicVersion, r.Header.Get("anthropic-version"))
		assert.Empty(t, r.Header.Get("Authorization"))
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		sse(w,
			anthropicEvent("message_start", `{"type":"message_start","message":{"id":"m1","usage":{"input_tokens":120,"output_tokens":1}}}`),
			anthropicEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`),
			anthropicEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"想"}}`),
			anthropicEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig"}}`),
			anthropicEvent("content_block_stop", `{"type":"content_block_stop","index":0}`),
			anthropicEvent("ping", `{"type":"ping"}`),
			anthropicEvent("content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`),
			anthropicEvent("content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"好的，"}}`),
			anthropicEvent("content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"先读取 DSL。"}}`),
			anthropicEvent("content_block_stop", `{"type":"content_block_stop","index":1}`),
			anthropicEvent("content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"tu1","name":"dsl_get","input":{}}}`),
			anthropicEvent("content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"vers"}}`),
			anthropicEvent("content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"ion\":1}"}}`),
			anthropicEvent("content_block_stop", `{"type":"content_block_stop","index":2}`),
			anthropicEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":45}}`),
			anthropicEvent("message_stop", `{"type":"message_stop"}`),
		)
	}))
	defer srv.Close()

	p, err := NewProvider(Settings{Provider: ProviderAnthropic, BaseURL: srv.URL, APIKey: "k-ant", Model: "claude-opus-5-5"}, testDoer(t))
	require.NoError(t, err)
	req := &Request{
		Model: "claude-opus-5-5", System: "系统提示", MaxTokens: 1000,
		Tools: []ToolDef{{Name: "dsl_get", Description: "获取 DSL", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		Messages: []Message{
			{Role: RoleUser, Content: []Block{TextBlock("加一个字段")}},
			{Role: RoleAssistant, Content: []Block{
				{Type: BlockOpaque, Provider: ProviderAnthropic, Raw: json.RawMessage(`{"type":"thinking","thinking":"t","signature":"s"}`)},
				{Type: BlockToolUse, ID: "tu0", Name: "dsl_get", Input: json.RawMessage(`{}`)},
			}},
			{Role: RoleUser, Content: []Block{{Type: BlockToolResult, ToolUseID: "tu0", Content: `{"x":1}`, IsError: true}}},
		},
	}
	var deltas []string
	resp, err := p.Stream(context.Background(), req, func(s string) { deltas = append(deltas, s) })
	require.NoError(t, err)

	// 请求体
	assert.Equal(t, "claude-opus-5-5", body["model"])
	assert.Equal(t, true, body["stream"])
	assert.Equal(t, "系统提示", body["system"])
	assert.EqualValues(t, 1000, body["max_tokens"])
	assert.NotContains(t, body, "temperature")
	tools := body["tools"].([]any)
	assert.Equal(t, "dsl_get", tools[0].(map[string]any)["name"])
	assert.Equal(t, map[string]any{"type": "object"}, tools[0].(map[string]any)["input_schema"])
	msgs := body["messages"].([]any)
	require.Len(t, msgs, 3)
	asst := msgs[1].(map[string]any)["content"].([]any)
	assert.Equal(t, map[string]any{"type": "thinking", "thinking": "t", "signature": "s"}, asst[0], "思考块原样传回")
	assert.Equal(t, map[string]any{"type": "tool_use", "id": "tu0", "name": "dsl_get", "input": map[string]any{}}, asst[1])
	tr := msgs[2].(map[string]any)["content"].([]any)[0].(map[string]any)
	assert.Equal(t, "tool_result", tr["type"])
	assert.Equal(t, "tu0", tr["tool_use_id"])
	assert.Equal(t, `{"x":1}`, tr["content"])
	assert.Equal(t, true, tr["is_error"])

	// 响应
	assert.Equal(t, []string{"好的，", "先读取 DSL。"}, deltas)
	assert.Equal(t, StopToolUse, resp.StopReason)
	assert.Equal(t, Usage{InputTokens: 120, OutputTokens: 45}, resp.Usage)
	require.Len(t, resp.Content, 3)
	assert.Equal(t, BlockOpaque, resp.Content[0].Type)
	assert.JSONEq(t, `{"type":"thinking","thinking":"想","signature":"sig"}`, string(resp.Content[0].Raw))
	assert.Equal(t, TextBlock("好的，先读取 DSL。"), resp.Content[1])
	assert.Equal(t, "tu1", resp.Content[2].ID)
	assert.Equal(t, "dsl_get", resp.Content[2].Name)
	assert.JSONEq(t, `{"version":1}`, string(resp.Content[2].Input))
}

func TestAnthropicHTTPErrorAndStreamError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") == "bad" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`)
			return
		}
		sse(w, anthropicEvent("error", `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`))
	}))
	defer srv.Close()
	p, err := NewProvider(Settings{Provider: ProviderAnthropic, BaseURL: srv.URL, APIKey: "bad", Model: "m"}, testDoer(t))
	require.NoError(t, err)
	_, err = p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 10}, nil)
	ce := contract.AsError(err)
	assert.Equal(t, contract.CodeUnavailable, ce.Code)
	assert.Contains(t, ce.Message, "401")
	assert.Contains(t, ce.Message, "invalid x-api-key")
	assert.NotContains(t, ce.Message, "bad")

	p, _ = NewProvider(Settings{Provider: ProviderAnthropic, BaseURL: srv.URL, APIKey: "good", Model: "m"}, testDoer(t))
	_, err = p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 10}, nil)
	ce = contract.AsError(err)
	assert.Equal(t, contract.CodeUnavailable, ce.Code)
	assert.True(t, ce.Retryable)
	assert.Contains(t, ce.Message, "Overloaded")
}

// 模型请求经出站客户端发出（User-Agent 由它设置）；内网 / 回环地址的模型服务不需要出站白名单（第 16.6 节、ADR-027）。
func TestProviderGoesThroughOutbound(t *testing.T) {
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.Header.Get("User-Agent")
		http.Error(w, `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`, 529)
	}))
	defer srv.Close()
	c, err := outbound.New(outbound.Options{Version: "9.9.9"})
	require.NoError(t, err)
	p, err := NewProvider(Settings{Provider: ProviderAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "m"}, c)
	require.NoError(t, err)
	_, err = p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 10}, nil)
	require.Error(t, err)
	assert.Contains(t, contract.AsError(err).Message, "Overloaded", "请求到达了回环地址上的模型服务")
	assert.Equal(t, "zeokeel/9.9.9", ua)
}

func openAIChunk(s string) string { return "data: " + s }

func TestOpenAIStream(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/chat/completions", r.URL.Path)
		assert.Equal(t, "Bearer k-oa", r.Header.Get("Authorization"))
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		sse(w,
			openAIChunk(`{"choices":[{"index":0,"delta":{"role":"assistant","content":"好"}}]}`),
			openAIChunk(`{"choices":[{"index":0,"delta":{"content":"的"}}]}`),
			openAIChunk(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"dsl_get","arguments":"{\"ver"}}]}}]}`),
			openAIChunk(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"sion\":2}"}}]}}]}`),
			openAIChunk(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"c2","type":"function","function":{"name":"dsl_schema","arguments":""}}]}}]}`),
			openAIChunk(`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`),
			openAIChunk(`{"choices":[],"usage":{"prompt_tokens":70,"completion_tokens":9}}`),
			openAIChunk(`[DONE]`),
		)
	}))
	defer srv.Close()
	p, err := NewProvider(Settings{Provider: ProviderOpenAICompatible, BaseURL: srv.URL + "/v1", APIKey: "k-oa", Model: "qwen"}, testDoer(t))
	require.NoError(t, err)
	req := &Request{
		Model: "qwen", System: "系统", MaxTokens: 500,
		Tools: []ToolDef{{Name: "dsl_get", Description: "获取", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		Messages: []Message{
			{Role: RoleUser, Content: []Block{TextBlock("你好")}},
			{Role: RoleAssistant, Content: []Block{
				{Type: BlockOpaque, Provider: ProviderAnthropic, Raw: json.RawMessage(`{"type":"thinking"}`)},
				TextBlock("查一下"),
				{Type: BlockToolUse, ID: "c0", Name: "dsl_get", Input: json.RawMessage(`{}`)},
			}},
			{Role: RoleUser, Content: []Block{{Type: BlockToolResult, ToolUseID: "c0", Content: `{"ok":true}`}, TextBlock("继续")}},
		},
	}
	var deltas []string
	resp, err := p.Stream(context.Background(), req, func(s string) { deltas = append(deltas, s) })
	require.NoError(t, err)

	assert.Equal(t, "qwen", body["model"])
	assert.Equal(t, true, body["stream"])
	assert.Equal(t, map[string]any{"include_usage": true}, body["stream_options"])
	assert.EqualValues(t, 500, body["max_tokens"])
	tools := body["tools"].([]any)
	assert.Equal(t, map[string]any{"type": "function", "function": map[string]any{
		"name": "dsl_get", "description": "获取", "parameters": map[string]any{"type": "object"}}}, tools[0])
	msgs := body["messages"].([]any)
	require.Len(t, msgs, 5)
	assert.Equal(t, map[string]any{"role": "system", "content": "系统"}, msgs[0])
	assert.Equal(t, map[string]any{"role": "user", "content": "你好"}, msgs[1])
	a := msgs[2].(map[string]any)
	assert.Equal(t, "assistant", a["role"])
	assert.Equal(t, "查一下", a["content"])
	assert.Equal(t, []any{map[string]any{"id": "c0", "type": "function", "function": map[string]any{"name": "dsl_get", "arguments": "{}"}}}, a["tool_calls"])
	assert.Equal(t, map[string]any{"role": "tool", "tool_call_id": "c0", "content": `{"ok":true}`}, msgs[3])
	assert.Equal(t, map[string]any{"role": "user", "content": "继续"}, msgs[4])

	assert.Equal(t, []string{"好", "的"}, deltas)
	assert.Equal(t, StopToolUse, resp.StopReason)
	assert.Equal(t, Usage{InputTokens: 70, OutputTokens: 9}, resp.Usage)
	require.Len(t, resp.Content, 3)
	assert.Equal(t, TextBlock("好的"), resp.Content[0])
	assert.Equal(t, "c1", resp.Content[1].ID)
	assert.JSONEq(t, `{"version":2}`, string(resp.Content[1].Input))
	assert.Equal(t, "dsl_schema", resp.Content[2].Name)
	assert.JSONEq(t, `{}`, string(resp.Content[2].Input), "空参数视为 {}")
}

func TestOpenAIFinishReasons(t *testing.T) {
	for reason, want := range map[string]StopReason{"stop": StopEndTurn, "length": StopMaxTokens, "content_filter": StopRefusal} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sse(w, openAIChunk(fmt.Sprintf(`{"choices":[{"index":0,"delta":{"content":"x"},"finish_reason":%q}]}`, reason)), openAIChunk("[DONE]"))
		}))
		p, _ := NewProvider(Settings{Provider: ProviderOpenAICompatible, BaseURL: srv.URL, APIKey: "k", Model: "m"}, testDoer(t))
		resp, err := p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 5}, nil)
		require.NoError(t, err)
		assert.Equal(t, want, resp.StopReason, reason)
		srv.Close()
	}
}

func TestOpenAIHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"message":"rate limit"}}`)
	}))
	defer srv.Close()
	p, _ := NewProvider(Settings{Provider: ProviderOpenAICompatible, BaseURL: srv.URL, APIKey: "k", Model: "m"}, testDoer(t))
	_, err := p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 5}, nil)
	ce := contract.AsError(err)
	assert.Equal(t, contract.CodeUnavailable, ce.Code)
	assert.True(t, ce.Retryable)
	assert.Contains(t, ce.Message, "rate limit")
}

func TestTruncatedStreamIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/v1/messages") {
			sse(w, anthropicEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":1}}}`))
			return
		}
		sse(w, openAIChunk(`{"choices":[{"index":0,"delta":{"content":"x"}}]}`))
	}))
	defer srv.Close()
	for _, prov := range []string{ProviderAnthropic, ProviderOpenAICompatible} {
		p, _ := NewProvider(Settings{Provider: prov, BaseURL: srv.URL, APIKey: "k", Model: "m"}, testDoer(t))
		_, err := p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 5}, nil)
		require.Error(t, err, prov)
		assert.Equal(t, contract.CodeUnavailable, contract.AsError(err).Code, prov)
	}
}

// recordingDoer 记录请求选项后交给真实出站客户端。
type recordingDoer struct {
	d    Doer
	opts []outbound.RequestOptions
}

func (r *recordingDoer) DoWith(ctx context.Context, req *http.Request, ro outbound.RequestOptions) (*http.Response, error) {
	r.opts = append(r.opts, ro)
	return r.d.DoWith(ctx, req, ro)
}

// 模型调用是流式请求：总超时放宽到出站客户端配置的流式上限，并设置空闲超时（第 14.2 节）。
func TestProviderUsesStreamingTimeouts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, anthropicEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":1}}}`),
			anthropicEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`),
			anthropicEvent("message_stop", `{"type":"message_stop"}`))
	}))
	defer srv.Close()
	rd := &recordingDoer{d: testDoer(t)}
	p, err := NewProvider(Settings{Provider: ProviderAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "m"}, rd)
	require.NoError(t, err)
	_, err = p.Stream(context.Background(), &Request{Model: "m", Messages: []Message{userMsg("hi")}, MaxTokens: 10}, nil)
	require.NoError(t, err)
	require.Len(t, rd.opts, 1)
	assert.True(t, rd.opts[0].Stream)
	assert.Zero(t, rd.opts[0].Timeout, "总超时取出站客户端的 MaxStreamTimeout")
	assert.Equal(t, ModelIdleTimeout, rd.opts[0].IdleTimeout)
}
