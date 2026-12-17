package assistant

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/outbound"
)

// 模型流式回复超过出站总超时（security.outbound_max_stream_timeout）：确定性失败，返回 retryable = false 的 unavailable，
// 中文消息给出当前上限与需要调大的配置项；空闲超时（连接停滞）仍可重试。
func TestModelStreamTotalTimeoutNotRetryable(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		for range 100 {
			_, _ = io.WriteString(w, ": keep\n\n")
			fl.Flush()
			select {
			case <-time.After(30 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
	}))
	defer slow.Close()
	ob, err := outbound.New(outbound.Options{MaxStreamTimeout: 200 * time.Millisecond})
	require.NoError(t, err)

	for _, prov := range []string{ProviderOpenAICompatible, ProviderAnthropic} {
		t.Run(prov, func(t *testing.T) {
			p, err := NewProvider(Settings{Provider: prov, BaseURL: slow.URL, APIKey: "k", Model: "m"}, ob)
			require.NoError(t, err)
			_, err = p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 10, Messages: []Message{{Role: RoleUser, Content: []Block{TextBlock("x")}}}}, func(string) {})
			var ce *contract.Error
			require.True(t, errors.As(err, &ce), "%v", err)
			assert.Equal(t, contract.CodeUnavailable, ce.Code)
			assert.False(t, ce.Retryable, "总超时是确定性的，不应提示重试")
			assert.Contains(t, ce.Message, "模型回复超时（当前上限 200ms）")
			assert.Contains(t, ce.Message, "security.outbound_max_stream_timeout")
		})
	}

	// 收到响应头之前的总超时同样不可重试。
	hang := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	}))
	defer hang.Close()
	p, err := NewProvider(Settings{Provider: ProviderOpenAICompatible, BaseURL: hang.URL, APIKey: "k", Model: "m"}, ob)
	require.NoError(t, err)
	_, err = p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 10, Messages: []Message{{Role: RoleUser, Content: []Block{TextBlock("x")}}}}, func(string) {})
	var ce *contract.Error
	require.True(t, errors.As(err, &ce), "%v", err)
	assert.False(t, ce.Retryable)
	assert.Contains(t, ce.Message, "security.outbound_max_stream_timeout")

	// 空闲超时仍可重试。
	assert.True(t, readFailed(outbound.ErrIdleTimeout).(*contract.Error).Retryable)
}
