package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// Probe：连通性测试只发一条极小的消息（不带工具、max_tokens 很小），返回模型的回复与耗时。
func TestProbe(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer k-oa", r.Header.Get("Authorization"))
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		sse(w, openAIChunk(`{"choices":[{"index":0,"delta":{"content":"pong"},"finish_reason":"stop"}]}`), openAIChunk(`[DONE]`))
	}))
	defer srv.Close()
	res, err := Probe(context.Background(), Settings{Provider: ProviderOpenAICompatible, BaseURL: srv.URL + "/v1/", APIKey: "k-oa", Model: "m1"}, testDoer(t))
	require.NoError(t, err)
	assert.Equal(t, "pong", res.Reply)
	assert.Equal(t, "m1", res.Model)
	assert.GreaterOrEqual(t, res.Latency, time.Duration(0))
	assert.EqualValues(t, ProbeMaxTokens, body["max_tokens"])
	assert.Nil(t, body["tools"])
	assert.Len(t, body["messages"], 1)
}

// 推理模型会先用 token 输出思考内容，再输出正文：连通性测试的 max_tokens 必须足够大，不能只给 16 个 token，
// 否则回复为空、界面显示“连接成功”却看不到任何回复，甚至误判模型不会回答。
func TestProbeReasoningModelGetsFinalText(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		budget, _ := body["max_tokens"].(float64)
		if budget < 128 {
			sse(w, openAIChunk(`{"choices":[{"index":0,"delta":{"reasoning_content":"思考中…"},"finish_reason":"length"}]}`),
				openAIChunk(`[DONE]`))
			return
		}
		sse(w, openAIChunk(`{"choices":[{"index":0,"delta":{"reasoning_content":"思考完成"},"finish_reason":null}]}`),
			openAIChunk(`{"choices":[{"index":0,"delta":{"content":"pong"},"finish_reason":"stop"}]}`),
			openAIChunk(`[DONE]`))
	}))
	defer srv.Close()
	res, err := Probe(context.Background(), Settings{Provider: ProviderOpenAICompatible, BaseURL: srv.URL + "/v1/", APIKey: "k", Model: "m"}, testDoer(t))
	require.NoError(t, err)
	assert.Equal(t, "pong", res.Reply, "推理模型也要拿到正文回复")
}

func TestProbeErrors(t *testing.T) {
	// 参数不完整：未配置
	_, err := Probe(context.Background(), Settings{Provider: ProviderOpenAICompatible, BaseURL: "http://127.0.0.1:1/v1", Model: "m"}, testDoer(t))
	assert.Equal(t, contract.CodeUnavailable, contract.AsError(err).Code)
	assert.Contains(t, err.Error(), "api_key")

	// 连不上：unavailable（界面显示原因）
	_, err = Probe(context.Background(), Settings{Provider: ProviderOpenAICompatible, BaseURL: "http://127.0.0.1:1/v1", APIKey: "k", Model: "m"}, testDoer(t))
	assert.Equal(t, contract.CodeUnavailable, contract.AsError(err).Code)

	// 鉴权失败：带上模型服务的错误说明
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid api key"}}`))
	}))
	defer srv.Close()
	_, err = Probe(context.Background(), Settings{Provider: ProviderOpenAICompatible, BaseURL: srv.URL, APIKey: "bad", Model: "m"}, testDoer(t))
	assert.Contains(t, err.Error(), "401")
	assert.Contains(t, err.Error(), "invalid api key")
}

// 测试连接有自己的总超时，不受流式出站上限（可长达 30 分钟）影响。
func TestProbeTimeout(t *testing.T) {
	old := ProbeTimeout
	ProbeTimeout = 100 * time.Millisecond
	t.Cleanup(func() { ProbeTimeout = old })
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-done:
		}
	}))
	defer srv.Close()
	defer close(done)
	start := time.Now()
	_, err := Probe(context.Background(), Settings{Provider: ProviderOpenAICompatible, BaseURL: srv.URL, APIKey: "k", Model: "m"}, testDoer(t))
	require.Error(t, err)
	assert.Less(t, time.Since(start), 2*time.Second)
}
