package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func toolNames(req map[string]any) []string {
	var out []string
	tools, _ := req["tools"].([]any)
	for _, t := range tools {
		out = append(out, t.(map[string]any)["name"].(string))
	}
	return out
}

func lastToolResults(req map[string]any) []map[string]any {
	msgs := req["messages"].([]any)
	last := msgs[len(msgs)-1].(map[string]any)
	var out []map[string]any
	for _, b := range last["content"].([]any) {
		if m := b.(map[string]any); m["type"] == "tool_result" {
			out = append(out, m)
		}
	}
	return out
}

// ctxReads 是每轮开始时适配层读取的上下文（第 14.3 节第 ① 步）：JSON Schema、当前草稿（无草稿时为发布版本）、应用描述。
var ctxReads = []string{"crm.dsl.schema", "crm.dsl.draft.get", "crm.dsl.get", "platform.app.get"}

func TestChatHappyPathReadsAsUser(t *testing.T) {
	h := newHarness(t,
		toolReply("dsl_get", `{}`),
		toolReply("dsl_draft_validate", `{}`, "dsl_draft_plan", `{}`),
		textReply("客户对象目前有一个字段。"),
	)
	out, err := h.chat(t, ChatInput{Message: "看看客户对象"})
	require.NoError(t, err)

	// 工具以当前用户身份、ChannelAssistant 调用
	assert.Equal(t, append(append([]string{}, ctxReads...), "crm.dsl.get", "crm.dsl.draft.validate", "crm.dsl.draft.plan"), h.inv.ids())
	for _, c := range h.inv.calls {
		assert.Equal(t, h.user.UserID, c.P.UserID)
		assert.Equal(t, contract.ChannelAssistant, c.P.Channel)
		assert.Equal(t, contract.ClientAssistant, c.P.ClientID)
		assert.Equal(t, contract.EnvProd, c.P.Env)
	}
	assert.Equal(t, contract.ChannelAssistant, h.catalog.got.Channel)

	assert.Equal(t, "客户对象目前有一个字段。", out.Reply)
	assert.Equal(t, string(StopEndTurn), out.StopReason)
	assert.Nil(t, out.Proposal, "没有调用 propose_changes 就没有提议")
	assert.Len(t, out.ToolCalls, 3)
	assert.Equal(t, ToolCallSummary{Tool: "dsl_draft_validate", CapabilityID: "crm.dsl.draft.validate", OK: true}, out.ToolCalls[1])

	msg := out.Message
	assert.Equal(t, "assistant", msg.Role)
	assert.Equal(t, out.ConversationID+":6", msg.ID)
	assert.Equal(t, h.now, msg.CreatedAt)
	require.Len(t, msg.Parts, 4)
	for i, tool := range []string{"dsl.get", "dsl.draft.validate", "dsl.draft.plan"} {
		p := msg.Parts[i]
		assert.Equal(t, PartToolCall, p.Type)
		assert.Equal(t, tool, p.Tool, "工具名为去掉 <app>. 前缀的能力 ID")
		require.NotNil(t, p.OK)
		assert.True(t, *p.OK)
		assert.NotEmpty(t, p.Result)
	}
	assert.Equal(t, Part{Type: PartText, Text: "客户对象目前有一个字段。"}, msg.Parts[3])
	b, _ := json.Marshal(out)
	var wire map[string]any
	require.NoError(t, json.Unmarshal(b, &wire))
	assert.Equal(t, out.ConversationID, wire["conversationId"])
	assert.NotContains(t, wire, "reply")
	assert.Equal(t, Usage{InputTokens: 300, OutputTokens: 40}, out.Usage)

	// 请求：工具集与系统提示
	req := h.model.request(0)
	assert.Equal(t, "claude-opus-5-5", req["model"])
	names := toolNames(req)
	for _, n := range []string{"propose_changes", "ask_user", "dsl_draft_validate", "testenv_get"} {
		assert.Contains(t, names, n)
	}
	for _, n := range []string{"dsl_draft_save", "dsl_publish", "customer_create", "customer_query"} {
		assert.NotContains(t, names, n)
	}
	sys := req["system"].(string)
	for _, s := range []string{"DSL_SUMMARY_MARKER", "CEL_FUNCTIONS_MARKER", "OBJECT_SCHEMA_MARKER", "customer", "查询客户", "dsl.publish", "propose_changes"} {
		assert.Contains(t, sys, s)
	}
	used, _ := h.store.TokensUsed(context.Background(), dayOf(h.now, nil))
	assert.EqualValues(t, 340, used)

	cid, err := uuid.Parse(out.ConversationID)
	require.NoError(t, err)
	conv, err := h.store.GetConversation(context.Background(), cid)
	require.NoError(t, err)
	assert.Equal(t, "看看客户对象", conv.Title)
	msgs, _ := h.store.Messages(context.Background(), cid)
	assert.Len(t, msgs, 6)

	assert.Equal(t, []string{EventConversation, EventToolCall, EventToolResult, EventToolCall, EventToolResult,
		EventToolCall, EventToolResult, EventTextDelta, EventDone}, h.sink.types())
	calls := h.sink.byName(EventToolCall)
	results := h.sink.byName(EventToolResult)
	assert.Equal(t, "dsl.draft.validate", calls[1]["tool"])
	assert.Equal(t, calls[1]["id"], results[1]["id"])
	var deltas string
	for _, d := range h.sink.byName(EventTextDelta) {
		deltas += d["delta"].(string)
	}
	assert.Equal(t, out.Reply, deltas)
	assert.Equal(t, msg.ID, h.sink.byName(EventDone)[0]["messageId"])
}

func TestChatRejectsToolsOutsideToolset(t *testing.T) {
	h := newHarness(t,
		toolReply("dsl_publish", `{}`, "migration_abort", `{"id":"m1"}`, "customer_create", `{}`, "dsl_draft_save", `{}`),
		textReply("我不能直接发布。"),
	)
	out, err := h.chat(t, ChatInput{Message: "直接发布"})
	require.NoError(t, err)
	assert.Equal(t, ctxReads, h.inv.ids(), "工具集之外的能力不会被调用")
	results := lastToolResults(h.model.request(1))
	require.Len(t, results, 4)
	for _, r := range results {
		assert.Equal(t, true, r["is_error"])
		assert.Contains(t, r["content"], "forbidden")
	}
	for _, c := range out.ToolCalls {
		assert.False(t, c.OK)
		assert.Equal(t, string(contract.CodeForbidden), c.Code)
	}
	assert.Nil(t, out.Proposal)
}

func TestChatToolErrorsAreReturnedToModel(t *testing.T) {
	h := newHarness(t, toolReply("dsl_draft_get", `{}`), textReply("没有草稿"))
	_, err := h.chat(t, ChatInput{Message: "看看草稿"})
	require.NoError(t, err)
	r := lastToolResults(h.model.request(1))
	require.Len(t, r, 1)
	assert.Equal(t, true, r[0]["is_error"])
	var ce contract.Error
	require.NoError(t, json.Unmarshal([]byte(r[0]["content"].(string)), &ce))
	assert.Equal(t, contract.CodeNotFound, ce.Code)
}

func TestChatDataQueryOnlyWhenRequested(t *testing.T) {
	h := newHarness(t, toolReply("customer_query", `{}`), textReply("共 1 个客户"))
	_, err := h.chat(t, ChatInput{Message: "查一下客户", AllowDataQuery: true})
	require.NoError(t, err)
	assert.Contains(t, toolNames(h.model.request(0)), "customer_query")
	assert.Contains(t, h.inv.ids(), "crm.customer.query")
}

func TestChatModelCallLimit(t *testing.T) {
	h := newHarness(t)
	h.model.fallback = toolReply("dsl_get", `{}`)
	h.svc.opts.Limits.MaxModelCalls = 3
	out, err := h.chat(t, ChatInput{Message: "循环"})
	require.NoError(t, err)
	assert.Equal(t, 3, h.model.calls())
	assert.Equal(t, StoppedLimit, out.StopReason)
}

func TestChatToolCallLimit(t *testing.T) {
	h := newHarness(t, toolReply("dsl_get", `{}`, "dsl_get", `{}`, "dsl_get", `{}`), textReply("好"))
	h.svc.opts.Limits.MaxToolCalls = 2
	out, err := h.chat(t, ChatInput{Message: "多次读取"})
	require.NoError(t, err)
	assert.Equal(t, append(append([]string{}, ctxReads...), "crm.dsl.get", "crm.dsl.get"), h.inv.ids())
	assert.Equal(t, StoppedLimit, out.StopReason)
	assert.Equal(t, 1, h.model.calls())
}

func TestChatUnconfigured(t *testing.T) {
	h := newHarness(t, textReply("x"))
	h.svc.opts.Settings = fixedSettings{s: Settings{Provider: ProviderAnthropic}}
	_, err := h.chat(t, ChatInput{Message: "你好"})
	ce := contract.AsError(err)
	assert.Equal(t, contract.CodeUnavailable, ce.Code)
	assert.Contains(t, ce.Message, "助手未配置")
	assert.Zero(t, h.model.calls())
}

func TestChatDailyTokenLimit(t *testing.T) {
	h := newHarness(t, textReply("一"), textReply("二"))
	h.svc.opts.Settings = fixedSettings{s: Settings{Provider: ProviderAnthropic, BaseURL: h.model.srv.URL, APIKey: "k", MaxTokensPerDay: 150}}
	_, err := h.chat(t, ChatInput{Message: "第一轮"})
	require.NoError(t, err) // 用量 120 < 150
	_, err = h.chat(t, ChatInput{Message: "第二轮"})
	require.NoError(t, err) // 当前轮次不被中断；用量 240
	_, err = h.chat(t, ChatInput{Message: "第三轮"})
	ce := contract.AsError(err)
	assert.Equal(t, contract.CodeRateLimited, ce.Code)
	assert.Positive(t, ce.RetryAfterMs)
	assert.Equal(t, 2, h.model.calls())

	// 次日恢复
	h.now = h.now.AddDate(0, 0, 1)
	h.model.fallback = textReply("三")
	_, err = h.chat(t, ChatInput{Message: "第三轮"})
	require.NoError(t, err)
}

func TestChatContinuesOwnConversationOnly(t *testing.T) {
	h := newHarness(t, textReply("你好"), textReply("继续"))
	out, err := h.chat(t, ChatInput{Message: "第一句"})
	require.NoError(t, err)
	_, err = h.chat(t, ChatInput{Message: "第二句", ConversationID: out.ConversationID})
	require.NoError(t, err)
	msgs := h.model.request(1)["messages"].([]any)
	require.Len(t, msgs, 3, "带上历史消息")

	other := &contract.Principal{UserID: uuid.New(), ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI}
	_, err = h.svc.Chat(h.ctx(), other, "crm", ChatInput{Message: "偷看", ConversationID: out.ConversationID}, "")
	assert.Equal(t, contract.CodeNotFound, contract.AsError(err).Code)
	_, err = h.svc.Chat(h.ctx(), h.user, "oa", ChatInput{Message: "换应用", ConversationID: out.ConversationID}, "")
	assert.Equal(t, contract.CodeNotFound, contract.AsError(err).Code)
	_, err = h.chat(t, ChatInput{Message: "x", ConversationID: "bad"})
	assert.Equal(t, contract.CodeInvalidInput, contract.AsError(err).Code)
	assert.Equal(t, 2, h.model.calls())
}

func TestChatIdempotentReplay(t *testing.T) {
	h := newHarness(t, textReply("好的"))
	_, err := h.svc.Chat(h.ctx(), h.user, "crm", ChatInput{Message: "a", ConversationID: uuid.NewString()}, "k1")
	require.Error(t, err, "不存在的会话")
	out, err := h.svc.Chat(h.ctx(), h.user, "crm", ChatInput{Message: "a"}, "k1")
	require.NoError(t, err)
	again, err := h.svc.Chat(h.ctx(), h.user, "crm", ChatInput{Message: "a", ConversationID: out.ConversationID}, "k1")
	require.NoError(t, err)
	assert.Equal(t, out.Message, again.Message)
	assert.True(t, again.Replayed)
	assert.Equal(t, 1, h.model.calls())

	// 新建会话的重试（不带 conversationId，同一幂等键）：重放，不重复建会话
	retry, err := h.svc.Chat(h.ctx(), h.user, "crm", ChatInput{Message: "a"}, "k1")
	require.NoError(t, err)
	assert.True(t, retry.Replayed)
	assert.Equal(t, out.ConversationID, retry.ConversationID)
	assert.Equal(t, 1, h.model.calls())
	list, _ := h.store.ListConversations(context.Background(), "crm", h.user.UserID, 10)
	assert.Len(t, list, 1)
}

// 本轮执行期间同一会话已保存了其他轮次：保存时冲突，返回 conflict（可重试）。
func TestChatConcurrentTurnConflict(t *testing.T) {
	h := newHarness(t, textReply("一"), toolReply("ui_manifest", `{}`), textReply("二"))
	out, err := h.chat(t, ChatInput{Message: "第一句"})
	require.NoError(t, err)
	cid, _ := uuid.Parse(out.ConversationID)
	conv, _ := h.store.GetConversation(context.Background(), cid)
	h.inv.handlers["crm.ui.manifest"] = func(json.RawMessage) (*contract.Result, error) {
		// 模拟另一个标签页的轮次先完成
		require.NoError(t, h.store.SaveTurn(context.Background(), conv, Turn{BaseSeq: 2, Messages: []Message{userMsg("并发")}, At: h.now}))
		return &contract.Result{Value: map[string]any{}}, nil
	}
	_, err = h.chat(t, ChatInput{Message: "第二句", ConversationID: out.ConversationID})
	ce := contract.AsError(err)
	assert.Equal(t, contract.CodeConflict, ce.Code)
	assert.True(t, ce.Retryable)
	msgs, _ := h.store.Messages(context.Background(), cid)
	assert.Len(t, msgs, 3, "冲突的轮次不保存")
}

// 本轮执行期间同一幂等键的重试已先保存：返回已保存的结果。
func TestChatDuplicateKeyOnSaveReplays(t *testing.T) {
	h := newHarness(t, toolReply("ui_manifest", `{}`), textReply("好"))
	saved := json.RawMessage(`{"conversationId":"c-other","message":{"id":"c-other:2","role":"assistant","createdAt":"2026-12-11T10:00:00Z","parts":[]},"stopReason":"end_turn","usage":{"inputTokens":0,"outputTokens":0}}`)
	h.inv.handlers["crm.ui.manifest"] = func(json.RawMessage) (*contract.Result, error) {
		c := &Conversation{ID: uuid.New(), App: "crm", UserID: h.user.UserID, Title: "x", CreatedAt: h.now, UpdatedAt: h.now}
		require.NoError(t, h.store.SaveTurn(context.Background(), c, Turn{New: true, Messages: []Message{userMsg("a")}, IdempotencyKey: "k9", Result: saved, At: h.now}))
		return &contract.Result{Value: map[string]any{}}, nil
	}
	out, err := h.svc.Chat(h.ctx(), h.user, "crm", ChatInput{Message: "a"}, "k9")
	require.NoError(t, err)
	assert.True(t, out.Replayed)
	assert.Equal(t, "c-other", out.ConversationID)
}

// 工具需要人工确认时，tool_result 带确认指引（与 428 的确认字段一致）。
func TestChatToolConfirmationGuide(t *testing.T) {
	h := newHarness(t, toolReply("customer_create", `{}`), textReply("请在确认页完成确认"))
	h.inv.handlers["crm.customer.create"] = func(json.RawMessage) (*contract.Result, error) {
		e := contract.Errorf(contract.CodeConfirmationRequired, "需要确认")
		e.Details = map[string]any{"confirmationId": "cf1", "confirmUrl": "https://paas.example.com/confirm/cf1", "expiresAt": "2026-12-11T10:10:00Z"}
		return nil, e
	}
	out, err := h.chat(t, ChatInput{Message: "写示例数据", AllowTestWrites: true})
	require.NoError(t, err)
	r := h.sink.byName(EventToolResult)[0]
	assert.Equal(t, false, r["ok"])
	assert.Equal(t, "confirmation_required", r["error"].(map[string]any)["code"])
	assert.Equal(t, map[string]any{"confirmationId": "cf1", "confirmUrl": "https://paas.example.com/confirm/cf1", "expiresAt": "2026-12-11T10:10:00Z"}, r["confirmation"])
	p := out.Message.Parts[0]
	require.NotNil(t, p.Confirmation)
	assert.Equal(t, "cf1", p.Confirmation.ConfirmationID)
	require.NotNil(t, p.Error)
}

func TestChatProviderErrorPersistsCompletedSteps(t *testing.T) {
	h := newHarness(t, toolReply("dsl_get", `{}`)) // 第二次调用返回 500
	_, err := h.chat(t, ChatInput{Message: "读取"})
	require.Error(t, err)
	assert.Equal(t, contract.CodeUnavailable, contract.AsError(err).Code)
	assert.Empty(t, h.sink.byName("error"), "错误由适配器以 event: error 输出")
	assert.Empty(t, h.sink.byName(EventDone))
	id, _ := uuid.Parse(h.sink.byName(EventConversation)[0]["conversationId"].(string))
	msgs, err := h.store.Messages(context.Background(), id)
	require.NoError(t, err)
	assert.Len(t, msgs, 3, "用户消息、工具调用与工具结果")
}

func TestChatFirstModelErrorCreatesNothing(t *testing.T) {
	h := newHarness(t)
	_, err := h.chat(t, ChatInput{Message: "x"})
	require.Error(t, err)
	assert.Empty(t, h.store.convs)
}

func TestChatToolResultTruncated(t *testing.T) {
	h := newHarness(t, toolReply("dsl_get", `{}`), textReply("好"))
	h.inv.handlers["crm.dsl.get"] = value(map[string]any{"source": strings.Repeat("a", 5000)})
	h.svc.opts.Limits.MaxToolResultBytes = 1000
	_, err := h.chat(t, ChatInput{Message: "读"})
	require.NoError(t, err)
	r := lastToolResults(h.model.request(1))
	content := r[0]["content"].(string)
	assert.LessOrEqual(t, len(content), 1200)
	assert.Contains(t, content, "已截断")
}

func TestTrimHistory(t *testing.T) {
	u := func(s string) Message { return Message{Role: RoleUser, Content: []Block{TextBlock(s)}} }
	a := func(s string) Message { return Message{Role: RoleAssistant, Content: []Block{TextBlock(s)}} }
	tr := Message{Role: RoleUser, Content: []Block{{Type: BlockToolResult, ToolUseID: "x"}}}
	tu := Message{Role: RoleAssistant, Content: []Block{{Type: BlockToolUse, ID: "x", Name: "dsl_get"}}}
	msgs := []Message{u("1"), tu, tr, a("2"), u("3"), tu, tr, a("4")}
	assert.Equal(t, msgs, trimHistory(msgs, 100))
	assert.Empty(t, trimHistory(msgs, 3), "截断后必须从用户文本开始，不能以工具调用或工具结果开头")
	assert.Equal(t, []Message{u("3"), tu, tr, a("4")}, trimHistory(msgs, 4))
	assert.Equal(t, []Message{u("3"), tu, tr, a("4")}, trimHistory(msgs, 5))
}

func TestDayOf(t *testing.T) {
	loc := mustLoc(t, "Asia/Shanghai")
	// UTC 16:30 = 上海次日 00:30
	d := dayOf(h0().Add(16*3600e9+30*60e9), loc)
	assert.Equal(t, "2026-12-12", d.Format("2006-01-02"))
	assert.Equal(t, "2026-12-11", dayOf(h0(), nil).Format("2006-01-02"))
}

// 客户端断开（界面点 "停止"、关闭页面）不中止本轮：本轮继续执行并保存（第 14.5.3 节、第 10.11 节）。
func TestChatClientDisconnectStillCompletesAndSaves(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	slow := func(n int) []string {
		cancel() // 模型回复期间客户端断开
		time.Sleep(50 * time.Millisecond)
		return textReply("后台完成的回复")(n)
	}
	h := newHarness(t, slow)
	out, err := h.svc.Chat(contract.WithStreamSink(ctx, h.sink), h.user, "crm", ChatInput{Message: "慢一点"}, "")
	require.NoError(t, err)
	assert.Equal(t, "后台完成的回复", out.Reply)
	id, _ := uuid.Parse(out.ConversationID)
	msgs, err := h.store.Messages(context.Background(), id)
	require.NoError(t, err)
	assert.Len(t, msgs, 2, "用户消息与助手回复都已保存")
}

// 新会话的 conversation 事件在准备轮次（列出能力、构建提示）之前发出：
// 界面在首个模型事件前点 "停止" 时已拿到会话 ID（ADR-481）。
func TestChatEmitsConversationBeforeBuildTurn(t *testing.T) {
	h := newHarness(t, textReply("好的"))
	var seen []string
	h.catalog.onList = func() { seen = append(seen, h.sink.types()...) }
	_, err := h.svc.Chat(h.ctx(), h.user, "crm", ChatInput{Message: "你好"}, "")
	require.NoError(t, err)
	require.NotEmpty(t, seen, "列出能力时应已发出 conversation 事件")
	assert.Equal(t, EventConversation, seen[0])
	assert.Len(t, h.sink.byName(EventConversation), 1, "conversation 事件只发一次")
}
