package fakellm_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/assistant"
	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/test/e2e/fakellm"
)

type plainDoer struct{}

func (plainDoer) DoWith(_ context.Context, req *http.Request, _ outbound.RequestOptions) (*http.Response, error) {
	return http.DefaultClient.Do(req)
}

// 契约测试：平台自己的 OpenAI 兼容客户端（internal/assistant）能解析假服务的流式文本与工具调用，
// 下一轮请求的历史（assistant 工具调用 + tool 结果）让假服务选到第二轮。
func TestPlatformProviderCompat(t *testing.T) {
	s := fakellm.Start(t, fakellm.Options{APIKey: "sk-e2e", ChunkSize: 5, Script: fakellm.Script{Cases: []fakellm.Case{{
		Name: "compat", Model: "fake-compat",
		Turns: []fakellm.Turn{
			{Text: "先读取当前草稿。", ToolCalls: []fakellm.ToolCall{{Name: "dsl_draft_get", Arguments: json.RawMessage(`{}`)}}},
			{ExpectLast: "resources", Text: "已完成"},
		},
	}}}})
	p, err := assistant.NewProvider(assistant.Settings{Provider: "openai_compatible", BaseURL: s.URL + "/v1", APIKey: "sk-e2e", Model: "fake-compat"}, plainDoer{})
	require.NoError(t, err)
	ctx := context.Background()
	req := &assistant.Request{Model: "fake-compat", System: "sys", MaxTokens: 1000,
		Messages: []assistant.Message{{Role: "user", Content: []assistant.Block{assistant.TextBlock("你好")}}},
		Tools:    []assistant.ToolDef{{Name: "dsl_draft_get", Description: "读取草稿", InputSchema: json.RawMessage(`{"type":"object"}`)}}}
	var streamed string
	r1, err := p.Stream(ctx, req, func(s string) { streamed += s })
	require.NoError(t, err)
	assert.Equal(t, "先读取当前草稿。", streamed)
	assert.Equal(t, assistant.StopReason("tool_use"), r1.StopReason)
	require.Len(t, r1.Content, 2)
	call := r1.Content[1]
	assert.Equal(t, "dsl_draft_get", call.Name)
	assert.Positive(t, r1.Usage.InputTokens)

	req.Messages = append(req.Messages,
		assistant.Message{Role: "assistant", Content: r1.Content},
		assistant.Message{Role: "user", Content: []assistant.Block{{Type: "tool_result", ToolUseID: call.ID, Content: `{"resources":[]}`}}})
	r2, err := p.Stream(ctx, req, nil)
	require.NoError(t, err, "%v", s.Errors())
	assert.Equal(t, assistant.StopReason("end_turn"), r2.StopReason)
	assert.Equal(t, "已完成", r2.Content[0].Text)
	assert.Empty(t, s.Errors())
	assert.Equal(t, []string{"dsl_draft_get"}, s.Requests()[0].Tools)
}
