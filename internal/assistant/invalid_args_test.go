package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 模型给出的工具调用参数不是合法 JSON 的几种形态（第 14.3.2 节）。
var badArgsCases = map[string]string{
	"多余反斜杠":  `{"summary":"s","changes":[]\"}`,
	"尾部多余字符": `{"summary":"s","changes":[]} 好的`,
	"未闭合":    `{"summary":"s","changes":[{"op":"upsert"`,
	"两个对象相连": `{"summary":"s"}{"summary":"t"}`,
	"不是对象":   `["a"]`,
}

func TestToolInputParsing(t *testing.T) {
	in, bad, msg := toolInput(`{"a":1}`)
	assert.JSONEq(t, `{"a":1}`, string(in))
	assert.Empty(t, bad)
	assert.Empty(t, msg)

	in, bad, msg = toolInput("  ")
	assert.Equal(t, `{}`, string(in), "空参数视为 {}")
	assert.Empty(t, bad+msg)

	// 宽松修复：只去掉尾部多余的括号、引号、反斜杠与空白，修复后必须是合法 JSON 对象
	in, bad, msg = toolInput(`{"a":[1]}}` + "\n")
	assert.JSONEq(t, `{"a":[1]}`, string(in))
	assert.Empty(t, bad+msg)
	in, _, msg = toolInput(`{"a":"x"}\"`)
	assert.JSONEq(t, `{"a":"x"}`, string(in))
	assert.Empty(t, msg)

	for name, raw := range badArgsCases {
		in, bad, msg := toolInput(raw)
		assert.Equal(t, `{}`, string(in), name)
		assert.Equal(t, raw, bad, name)
		assert.NotEmpty(t, msg, name)
		assert.True(t, json.Valid(in), name)
	}
	_, _, msg = toolInput(`{"summary":"s","changes":[]\"}`)
	assert.Contains(t, msg, "第 ")
	assert.Contains(t, msg, "字节")

	// 原始文本过长时截断保存
	long := `{"a":"` + strings.Repeat("长", 3000)
	_, bad, _ = toolInput(long)
	assert.Less(t, len(bad), len(long))
	assert.True(t, strings.HasPrefix(long, strings.TrimSuffix(bad, "…")))
}

// 历史中旧的非法参数（或任何来源的非法 RawMessage）在发给模型、写事件、保存时都替换为 {}。
func TestEmptyObjectRejectsInvalidJSON(t *testing.T) {
	assert.Equal(t, `{}`, string(emptyObject(`{"a":[1]\}`)))
	assert.Equal(t, `{"a":1}`, string(emptyObject(`{"a":1}`)))
}

// storedMessagesEncode 断言会话中保存的每条消息都能编码为 JSON（PGStore 保存时 json.Marshal 不失败）。
func storedMessagesEncode(t *testing.T, h *harness, convID string) []StoredMessage {
	t.Helper()
	msgs, err := h.store.Messages(context.Background(), uuid.MustParse(convID))
	require.NoError(t, err)
	require.NotEmpty(t, msgs)
	for _, m := range msgs {
		_, err := json.Marshal(m.Content)
		require.NoError(t, err, "保存的消息必须能编码")
	}
	return msgs
}

// 第 14.3.2 节：非法参数的工具调用不执行，回传 tool_result 错误要求重新调用；会话照常保存，提议不丢失。（Anthropic）
func TestInvalidToolArgsAnthropic(t *testing.T) {
	a := objYAML("a", "spec: {}\n")
	good := proposeArgs("新增对象 a", upsert("Object", "a", a))
	for name, raw := range badArgsCases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t,
				toolReply("propose_changes", raw),
				toolReply("propose_changes", good),
				textReply("已提交"))
			f := &fakeDSL{}
			f.install(t, h)
			out, err := h.chat(t, ChatInput{Message: "加对象 a"})
			require.NoError(t, err)
			require.NotNil(t, out.Proposal)
			assert.Len(t, f.validates, 1, "非法参数的调用没有执行")
			require.Equal(t, 3, h.model.calls())

			// 第二次请求：上一次的 tool_use input 为 {}，tool_result 为中文错误
			msgs := h.model.request(1)["messages"].([]any)
			prev := msgs[len(msgs)-2].(map[string]any)
			var use map[string]any
			for _, b := range prev["content"].([]any) {
				if bm := b.(map[string]any); bm["type"] == "tool_use" {
					use = bm
				}
			}
			require.NotNil(t, use)
			assert.Equal(t, map[string]any{}, use["input"])
			last := msgs[len(msgs)-1].(map[string]any)["content"].([]any)[0].(map[string]any)
			assert.Equal(t, "tool_result", last["type"])
			assert.Equal(t, true, last["is_error"])
			assert.Contains(t, last["content"], "不是合法的 JSON")
			assert.Contains(t, last["content"], "重新调用")

			// 不计修复轮次；界面上该调用失败
			assert.Empty(t, h.sink.byName(EventFixRound))
			assert.Equal(t, 0, out.Proposal.FixRounds)
			require.GreaterOrEqual(t, len(out.ToolCalls), 2)
			assert.False(t, out.ToolCalls[0].OK)
			assert.Equal(t, string(contract.CodeInvalidInput), out.ToolCalls[0].Code)
			for _, ev := range h.sink.byName(EventToolCall) {
				assert.NotNil(t, ev["tool"])
			}

			stored := storedMessagesEncode(t, h, out.ConversationID)
			var saved *Block
			for _, m := range stored {
				for i, b := range m.Content {
					if b.Type == BlockToolUse && b.InputError != "" {
						saved = &m.Content[i]
					}
				}
			}
			require.NotNil(t, saved, "非法参数以合法形式保存，并附原始文本")
			assert.Equal(t, raw, saved.InvalidInput)
			assert.JSONEq(t, `{}`, string(saved.Input))
		})
	}
}

func TestEmptyToolArgsAnthropic(t *testing.T) {
	a := objYAML("a", "spec: {}\n")
	h := newHarness(t,
		toolReply("propose_changes", ""),
		toolReply("propose_changes", proposeArgs("新增对象 a", upsert("Object", "a", a))),
		textReply("已提交"))
	f := &fakeDSL{}
	f.install(t, h)
	out, err := h.chat(t, ChatInput{Message: "加对象 a"})
	require.NoError(t, err)
	require.NotNil(t, out.Proposal)
	storedMessagesEncode(t, h, out.ConversationID)
}

// 非法参数计为续写（ADR-036）：模型一直给出非法参数时，续写次数用尽后以 limit 结束，已有成果保存，不是 internal 错误。
func TestInvalidToolArgsExhaustContinueRounds(t *testing.T) {
	a := objYAML("a", "spec: {}\n")
	h := newHarness(t, toolReply("propose_changes", proposeArgs("新增对象 a", upsert("Object", "a", a))))
	h.model.fallback = toolReply("propose_changes", `{"changes":[}`)
	f := &fakeDSL{}
	f.install(t, h)
	out, err := h.chat(t, ChatInput{Message: "加对象 a"})
	require.NoError(t, err)
	assert.Equal(t, StoppedLimit, out.StopReason)
	require.NotNil(t, out.Proposal, "之前的提议保留")
	assert.Equal(t, 1+DefaultMaxContinueRounds+1, h.model.calls())
	assert.Contains(t, out.Reply, "工具参数")
	storedMessagesEncode(t, h, out.ConversationID)
}

// ---- OpenAI 兼容 ----

// fakeOpenAI 是用 httptest 伪造的 Chat Completions 接口：按脚本逐次返回回复，并记录请求体。
type fakeOpenAI struct {
	mu       sync.Mutex
	srv      *httptest.Server
	script   [][]string
	requests []map[string]any
}

func newFakeOpenAI(t *testing.T, turns ...[]string) *fakeOpenAI {
	t.Helper()
	m := &fakeOpenAI{script: turns}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		m.mu.Lock()
		n := len(m.requests)
		m.requests = append(m.requests, body)
		m.mu.Unlock()
		if n >= len(m.script) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"脚本已用完"}}`))
			return
		}
		sse(w, m.script[n]...)
	}))
	t.Cleanup(m.srv.Close)
	return m
}

// openAIToolTurn 生成一次工具调用（参数分两段流式拼接）。
func openAIToolTurn(id, name, args string) []string {
	half := len(args) / 2
	a, _ := json.Marshal(args[:half])
	b, _ := json.Marshal(args[half:])
	return []string{
		openAIChunk(fmt.Sprintf(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":%q,"type":"function","function":{"name":%q,"arguments":%s}}]}}]}`, id, name, a)),
		openAIChunk(fmt.Sprintf(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":%s}}]}}]}`, b)),
		openAIChunk(`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`),
		openAIChunk(`{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5}}`),
		openAIChunk(`[DONE]`),
	}
}

func openAITextTurn(text string) []string {
	c, _ := json.Marshal(text)
	return []string{
		openAIChunk(fmt.Sprintf(`{"choices":[{"index":0,"delta":{"content":%s}}]}`, c)),
		openAIChunk(`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`),
		openAIChunk(`[DONE]`),
	}
}

// useOpenAI 把 harness 的助手服务换成 OpenAI 兼容提供方（其余依赖不变）。
func (h *harness) useOpenAI(t *testing.T, m *fakeOpenAI, store Store) {
	t.Helper()
	svc, err := New(Options{
		Invoker: h.inv, Catalog: h.catalog,
		Settings: fixedSettings{s: Settings{Provider: ProviderOpenAICompatible, BaseURL: m.srv.URL, APIKey: "k", Model: "m", MaxTokensPerDay: 1_000_000}},
		Doer:     testDoer(t), Store: store, Usage: h.store,
		Now: func() time.Time { return h.now },
	})
	require.NoError(t, err)
	h.svc = svc
}

func TestInvalidToolArgsOpenAI(t *testing.T) {
	a := objYAML("a", "spec: {}\n")
	good := proposeArgs("新增对象 a", upsert("Object", "a", a))
	for name, raw := range badArgsCases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			m := newFakeOpenAI(t,
				openAIToolTurn("c1", "propose_changes", raw),
				openAIToolTurn("c2", "propose_changes", good),
				openAITextTurn("已提交"))
			h.useOpenAI(t, m, h.store)
			f := &fakeDSL{}
			f.install(t, h)
			out, err := h.chat(t, ChatInput{Message: "加对象 a"})
			require.NoError(t, err)
			require.NotNil(t, out.Proposal)
			assert.Len(t, f.validates, 1)
			require.Len(t, m.requests, 3)

			msgs := m.requests[1]["messages"].([]any)
			var call, result map[string]any
			for _, x := range msgs {
				mm := x.(map[string]any)
				if tc, ok := mm["tool_calls"].([]any); ok {
					call = tc[0].(map[string]any)["function"].(map[string]any)
				}
				if mm["role"] == "tool" {
					result = mm
				}
			}
			require.NotNil(t, call)
			assert.Equal(t, "{}", call["arguments"])
			require.NotNil(t, result)
			assert.Contains(t, result["content"], "不是合法的 JSON")
			storedMessagesEncode(t, h, out.ConversationID)
		})
	}
}

// failingStore 的 SaveTurn 总是失败。
type failingStore struct{ *MemoryStore }

func (failingStore) SaveTurn(context.Context, *Conversation, Turn) error {
	return errors.New("编码消息: 模拟失败")
}

// 保存本轮失败时返回明确的错误（不是 internal）。
func TestSaveTurnFailureIsClearError(t *testing.T) {
	h := newHarness(t)
	m := newFakeOpenAI(t, openAITextTurn("你好"))
	h.useOpenAI(t, m, failingStore{h.store})
	_, err := h.chat(t, ChatInput{Message: "你好"})
	require.Error(t, err)
	e := contract.AsError(err)
	assert.NotEqual(t, contract.CodeInternal, e.Code)
	assert.Contains(t, e.Message, "保存")
}
