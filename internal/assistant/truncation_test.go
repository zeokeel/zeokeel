package assistant

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// truncatedToolReply 生成在工具调用参数中途以 max_tokens 截断的回复（Anthropic 形式）。
func truncatedToolReply(name, partial string) modelTurn {
	return func(n int) []string {
		return []string{
			anthropicEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":100,"output_tokens":1}}}`),
			anthropicEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
			anthropicEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"开始生成整套应用。"}}`),
			anthropicEvent("content_block_stop", `{"type":"content_block_stop","index":0}`),
			anthropicEvent("content_block_start", fmt.Sprintf(`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"tu_%d_0","name":%q,"input":{}}}`, n, name)),
			anthropicEvent("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":%q}}`, partial)),
			anthropicEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"output_tokens":16000}}`),
			anthropicEvent("message_stop", `{"type":"message_stop"}`),
		}
	}
}

// truncatedTextReply 生成只含文本、以 max_tokens 截断的回复。
func truncatedTextReply(text string) modelTurn {
	return func(int) []string {
		return []string{
			anthropicEvent("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":100,"output_tokens":1}}}`),
			anthropicEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
			anthropicEvent("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}`, text)),
			anthropicEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"output_tokens":16000}}`),
			anthropicEvent("message_stop", `{"type":"message_stop"}`),
		}
	}
}

// lastUserText 返回请求中最后一条用户消息的文本（Anthropic 请求体）。
func lastUserText(req map[string]any) string {
	msgs := req["messages"].([]any)
	m := msgs[len(msgs)-1].(map[string]any)
	if m["role"] != "user" {
		return ""
	}
	var b strings.Builder
	switch c := m["content"].(type) {
	case string:
		b.WriteString(c)
	case []any:
		for _, x := range c {
			if blk, ok := x.(map[string]any); ok && blk["type"] == "text" {
				b.WriteString(blk["text"].(string))
			}
		}
	}
	return b.String()
}

// 第 14.3.2 节：工具调用参数中途截断（stopReason = max_tokens）不当作有效调用，也不结束本轮：
// 追加系统说明要求分多次 propose_changes，计为一次续写（ADR-034）；多次提议累积为一个提议。
func TestTruncatedToolCallBecomesContinueRound(t *testing.T) {
	a, b := objYAML("a", "spec: {}\n"), objYAML("b", "spec: {}\n")
	h := newHarness(t,
		truncatedToolReply("propose_changes", `{"summary":"整套应用","changes":[{"op":"upsert","kind":"Object","name":"a","yaml":"apiVersion: paas`),
		toolReply("propose_changes", proposeArgs("第一部分：对象", upsert("Object", "a", a))),
		toolReply("propose_changes", proposeArgs("第二部分：视图", upsert("Object", "b", b))),
		textReply("已分两次提交"))
	f := &fakeDSL{}
	f.install(t, h)
	out, err := h.chat(t, ChatInput{Message: "新建整套应用"})
	require.NoError(t, err)
	require.Equal(t, 4, h.model.calls())

	// 第二次请求：上一条助手消息不含半截工具调用，最后一条为截断说明
	req := h.model.request(1)
	msgs := req["messages"].([]any)
	prev := msgs[len(msgs)-2].(map[string]any)
	assert.Equal(t, "assistant", prev["role"])
	for _, blk := range prev["content"].([]any) {
		assert.NotEqual(t, "tool_use", blk.(map[string]any)["type"], "半截工具调用不能进入历史")
	}
	note := lastUserText(req)
	assert.Contains(t, note, "截断")
	assert.Contains(t, note, "propose_changes")
	assert.Contains(t, note, "16000")

	// 半截工具调用没有执行
	assert.Len(t, f.validates, 2, "只有两次完整的 propose_changes 被校验")
	for _, p := range out.Message.Parts {
		if p.Type == PartToolCall {
			assert.NotEqual(t, "tu_0_0", p.ID)
		}
	}
	// 截断计为一次续写（ADR-034），不消耗修复轮次
	assert.Empty(t, h.sink.byName(EventFixRound))
	cr := h.sink.byName(EventContinueRound)
	require.Len(t, cr, 1)
	assert.Equal(t, map[string]any{"round": float64(1), "max": float64(DefaultLimits().MaxContinueRounds), "reason": "truncated"}, cr[0])

	assert.Equal(t, string(StopEndTurn), out.StopReason)
	require.NotNil(t, out.Proposal, "多次 propose_changes 累积为一个提议")
	assert.Equal(t, 0, out.Proposal.FixRounds)
	assert.Len(t, out.Proposal.Items, 2)
	assert.Equal(t, "第二部分：视图", out.Proposal.Summary)
	assert.Equal(t, []string{"proposal"}, filter(h.sink.types(), "proposal"), "只输出一个提议")
}

func filter(xs []string, keep string) []string {
	var out []string
	for _, x := range xs {
		if x == keep {
			out = append(out, x)
		}
	}
	return out
}

// 截断说明不作为界面上的用户消息，也不作为历史的起点。
func TestTruncationNoteHiddenFromUIAndHistory(t *testing.T) {
	h := newHarness(t, truncatedTextReply("很长的说明……"), textReply("精简的说明"))
	out, err := h.chat(t, ChatInput{Message: "解释一下"})
	require.NoError(t, err)
	conv, err := h.svc.opts.Store.GetConversation(h.ctx(), uuid.MustParse(out.ConversationID))
	require.NoError(t, err)
	stored, err := h.svc.opts.Store.Messages(h.ctx(), conv.ID)
	require.NoError(t, err)
	ui := uiMessages(conv.ID, stored)
	users := 0
	for _, m := range ui {
		if m.Role == RoleUser {
			users++
			assert.Equal(t, "解释一下", m.Parts[0].Text)
		}
	}
	assert.Equal(t, 1, users)
	var msgs []Message
	for _, m := range stored {
		msgs = append(msgs, m.Message)
	}
	trimmed := trimHistory(msgs, 2)
	for _, m := range trimmed {
		if len(m.Content) > 0 {
			assert.False(t, m.Content[0].Note, "截断说明不能作为历史起点")
		}
	}
}

// 连续截断达到续写上限：明确的中文错误，不可重试；已完成的步骤仍保存。
func TestTruncationExhaustedIsClearError(t *testing.T) {
	for _, rounds := range []int{1, 2} {
		t.Run(fmt.Sprint(rounds), func(t *testing.T) {
			partial := `{"summary":"x","changes":[{"op":"upsert","kind":"Object","name":"a","yaml":"apiVer`
			h := newHarness(t)
			h.model.fallback = truncatedToolReply("propose_changes", partial)
			h.svc.opts.Limits.MaxContinueRounds = rounds
			h.svc.opts.Settings = fixedSettings{s: Settings{Provider: ProviderAnthropic, BaseURL: h.model.srv.URL, APIKey: "k",
				MaxFixRounds: ptr(0), MaxOutputTokens: ptr(8000)}}
			_, err := h.chat(t, ChatInput{Message: "新建整套应用"})
			require.Error(t, err)
			ce := contract.AsError(err)
			assert.Equal(t, contract.CodeUnavailable, ce.Code)
			assert.False(t, ce.Retryable)
			assert.Contains(t, ce.Message, "模型单次输出超过上限 8000 tokens")
			assert.Contains(t, ce.Message, "单次输出上限")
			assert.Equal(t, rounds+1, h.model.calls())
			assert.Len(t, h.sink.byName(EventContinueRound), rounds)
			assert.Empty(t, h.sink.byName(EventFixRound))
		})
	}
}

// 单次输出上限取平台设置 assistant.max_output_tokens（未设置时为默认 16000）。
func TestChatUsesMaxOutputTokensSetting(t *testing.T) {
	h := newHarness(t, textReply("好"))
	_, err := h.chat(t, ChatInput{Message: "x"})
	require.NoError(t, err)
	assert.EqualValues(t, DefaultMaxOutputTokens, h.model.request(0)["max_tokens"])

	h = newHarness(t, textReply("好"))
	h.svc.opts.Settings = fixedSettings{s: Settings{Provider: ProviderAnthropic, BaseURL: h.model.srv.URL, APIKey: "k", MaxOutputTokens: ptr(32000)}}
	_, err = h.chat(t, ChatInput{Message: "x"})
	require.NoError(t, err)
	assert.EqualValues(t, 32000, h.model.request(0)["max_tokens"])
	sys := fmt.Sprint(h.model.request(0)["system"])
	assert.Contains(t, sys, fmt.Sprintf("每次不超过约 %d 个资源", ResourcesPerProposal(32000)))
}

func TestSettingsOutputTokens(t *testing.T) {
	assert.Equal(t, 16000, Settings{}.OutputTokens(16000))
	assert.Equal(t, 20000, Settings{}.OutputTokens(20000), "未设置时取服务默认")
	assert.Equal(t, 4096, Settings{MaxOutputTokens: ptr(4096)}.OutputTokens(16000))
	assert.Equal(t, MinMaxOutputTokens, Settings{MaxOutputTokens: ptr(10)}.OutputTokens(16000))
	assert.Equal(t, MaxMaxOutputTokens, Settings{MaxOutputTokens: ptr(1 << 30)}.OutputTokens(16000))
	assert.Equal(t, 1024, MinMaxOutputTokens)
	assert.Equal(t, 131072, MaxMaxOutputTokens)
	assert.Equal(t, 16000, DefaultMaxOutputTokens)
}

// 每次 propose_changes 的资源数估算：按每个资源约 2000 个输出 token（完整 YAML + JSON 转义 + 说明）估算，范围 2–40。
func TestResourcesPerProposal(t *testing.T) {
	for in, want := range map[int]int{1024: 2, 4096: 2, 8000: 4, 16000: 8, 32000: 16, 64000: 32, 131072: 40} {
		assert.Equal(t, want, ResourcesPerProposal(in), "%d", in)
	}
}

// OpenAI 兼容接口：finish_reason = length 时即使已有工具调用片段，也保持 max_tokens（工具参数不完整）。
func TestOpenAILengthWithToolCallsIsMaxTokens(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			openAIChunk(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"propose_changes","arguments":"{\"summary\":\"x\",\"chan"}}]}}]}`),
			openAIChunk(`{"choices":[{"index":0,"delta":{},"finish_reason":"length"}]}`),
			openAIChunk("[DONE]"))
	}))
	defer srv.Close()
	p, _ := NewProvider(Settings{Provider: ProviderOpenAICompatible, BaseURL: srv.URL, APIKey: "k", Model: "m"}, testDoer(t))
	resp, err := p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 5}, nil)
	require.NoError(t, err)
	assert.Equal(t, StopMaxTokens, resp.StopReason)
}

// 模型返回 400 且说明 max_tokens 超过模型允许的上限：明确的中文提示，不可重试。
func TestMaxTokensRejectedByModel(t *testing.T) {
	for _, msg := range []string{
		"Invalid max_tokens value, the valid range of max_tokens is [1, 8192]",
		"max_tokens is too large: 32000. This model supports at most 4096 completion tokens, whereas you provided 32000.",
		"max_tokens: 200000 > 64000, which is the maximum allowed number of output tokens for claude-x",
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, fmt.Sprintf(`{"error":{"message":%q}}`, msg))
		}))
		p, _ := NewProvider(Settings{Provider: ProviderOpenAICompatible, BaseURL: srv.URL, APIKey: "k", Model: "m"}, testDoer(t))
		_, err := p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 32000}, nil)
		ce := contract.AsError(err)
		assert.Equal(t, contract.CodeUnavailable, ce.Code)
		assert.False(t, ce.Retryable)
		assert.Contains(t, ce.Message, "单次输出上限")
		assert.Contains(t, ce.Message, "32000")
		assert.Contains(t, ce.Message, msg)
		srv.Close()
	}
	// 其他 400 保持原样
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"messages 格式错误"}}`)
	}))
	defer srv.Close()
	p, _ := NewProvider(Settings{Provider: ProviderOpenAICompatible, BaseURL: srv.URL, APIKey: "k", Model: "m"}, testDoer(t))
	_, err := p.Stream(context.Background(), &Request{Model: "m", MaxTokens: 32000}, nil)
	assert.NotContains(t, contract.AsError(err).Message, "单次输出上限")
}
