package assistant

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func bigText(n int) string { return strings.Repeat("客户资料", n) }

// trimHistoryTokens 从最早的消息开始丢弃，直到估算 token 不超过预算；保留部分仍从一条员工文本消息开始。
func TestTrimHistoryTokens(t *testing.T) {
	hist := []Message{
		{Role: RoleUser, Content: []Block{TextBlock(bigText(3000))}},
		{Role: RoleAssistant, Content: []Block{TextBlock("好")}},
		{Role: RoleUser, Content: []Block{TextBlock("第二句")}},
		{Role: RoleAssistant, Content: []Block{TextBlock("收到")}},
	}
	assert.Len(t, trimHistoryTokens(hist, 1_000_000), 4, "预算足够时不截断")
	got := trimHistoryTokens(hist, 200)
	require.Len(t, got, 2)
	assert.Equal(t, "第二句", got[0].Content[0].Text)
	assert.Empty(t, trimHistoryTokens(hist, 0))
}

// 建应用助手按所用模型的上下文长度截断历史（ADR-465）：上下文长度小时，较早的大段历史不再发给模型。
func TestChatTrimsHistoryToContextWindow(t *testing.T) {
	h := newHarness(t, textReply("你好"), textReply("继续"))
	small := 8000
	fs := h.svc.opts.Settings.(fixedSettings)
	fs.s.ContextWindow = &small
	h.svc.opts.Settings = fs
	out, err := h.chat(t, ChatInput{Message: bigText(1900)})
	require.NoError(t, err)
	_, err = h.chat(t, ChatInput{Message: "第二句", ConversationID: out.ConversationID})
	require.NoError(t, err)
	msgs := h.model.request(1)["messages"].([]any)
	require.Len(t, msgs, 1, "超过上下文长度的旧历史应被截掉，只发本轮消息")
}

// 模型返回上下文超长时，丢掉较早的一半历史重试一次，不让本轮直接失败。
func TestChatRetriesOnContextOverflow(t *testing.T) {
	h := newHarness(t, textReply("一"), textReply("二"),
		errorReply(`{"error":{"message":"This model's maximum context length is 32768 tokens","code":"context_length_exceeded"}}`),
		textReply("三"))
	out, err := h.chat(t, ChatInput{Message: "第一句"})
	require.NoError(t, err)
	_, err = h.chat(t, ChatInput{Message: "第二句", ConversationID: out.ConversationID})
	require.NoError(t, err)
	res, err := h.chat(t, ChatInput{Message: "第三句", ConversationID: out.ConversationID})
	require.NoError(t, err)
	assert.Equal(t, "三", res.Reply)
	require.Equal(t, 4, h.model.calls())
	before := len(h.model.request(2)["messages"].([]any))
	after := len(h.model.request(3)["messages"].([]any))
	assert.Less(t, after, before, "重试时应发送更少的历史")
}
