package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/jsonfmt"
)

func compile(t *testing.T, raw json.RawMessage) *jsonschema.Schema {
	t.Helper()
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	require.NoError(t, err)
	c := jsonfmt.NewCompiler()
	require.NoError(t, c.AddResource("urn:test", doc))
	s, err := c.Compile("urn:test")
	require.NoError(t, err)
	return s
}

func validateJSON(t *testing.T, s *jsonschema.Schema, raw []byte) error {
	t.Helper()
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	require.NoError(t, err)
	return s.Validate(v)
}

func specByID(t *testing.T, specs []contract.CapabilitySpec, id string) contract.CapabilitySpec {
	t.Helper()
	for _, s := range specs {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("没有能力 %s", id)
	return contract.CapabilitySpec{}
}

func TestSpecsShape(t *testing.T) {
	h := newHarness(t)
	specs := h.svc.Specs("crm")
	ids := []string{}
	for _, s := range specs {
		ids = append(ids, s.ID)
	}
	assert.ElementsMatch(t, []string{"crm.assistant.chat", "crm.assistant.status", "crm.assistant.conversation.list",
		"crm.assistant.conversation.get", "crm.assistant.conversation.delete"}, ids)
	kinds := map[string]contract.Kind{
		"crm.assistant.chat": contract.KindMutation, "crm.assistant.conversation.delete": contract.KindMutation,
		"crm.assistant.status": contract.KindQuery, "crm.assistant.conversation.list": contract.KindQuery, "crm.assistant.conversation.get": contract.KindQuery,
	}
	for _, s := range specs {
		assert.Equal(t, contract.ScopeApp, s.Scope, s.ID)
		assert.Equal(t, "crm", s.App, s.ID)
		assert.Equal(t, kinds[s.ID], s.Kind, s.ID)
		assert.Equal(t, contract.TierHidden, s.Tier, s.ID)
		assert.Equal(t, contract.Exposure{MCP: false, UI: true}, s.Expose, "仅界面（第 10.12 节）：%s", s.ID)
		assert.Equal(t, contract.ConfirmNone, s.Confirm, s.ID)
		assert.Equal(t, contract.RiskLow, s.Risk, s.ID)
		assert.LessOrEqual(t, len(s.Description), 1024, s.ID)
		assert.Equal(t, s.Kind == contract.KindQuery, s.Annotations.ReadOnly, s.ID)
		require.NotNil(t, s.Handler, s.ID)
		in, out := compile(t, s.Input), compile(t, s.Output)
		require.NotEmpty(t, s.Examples, s.ID)
		for _, ex := range s.Examples {
			assert.NoError(t, validateJSON(t, in, ex.Input), "%s %s", s.ID, ex.Title)
			if len(ex.Output) > 0 {
				assert.NoError(t, validateJSON(t, out, ex.Output), "%s %s", s.ID, ex.Title)
			}
		}
		if s.Kind == contract.KindMutation {
			assert.True(t, s.Idempotent, s.ID)
			var props struct {
				Properties map[string]any `json:"properties"`
			}
			require.NoError(t, json.Unmarshal(s.Input, &props))
			assert.Contains(t, props.Properties, "idempotency_key", s.ID)
		}
	}
	chat := specByID(t, specs, "crm.assistant.chat")
	assert.Equal(t, contract.RateHeavy, chat.RateClass)
	assert.True(t, chat.Annotations.OpenWorld)
	in := compile(t, chat.Input)
	assert.Error(t, validateJSON(t, in, []byte(`{}`)), "message 必填")
	assert.Error(t, validateJSON(t, in, []byte(`{"message":"a","extra":1}`)))
	assert.NoError(t, validateJSON(t, in, []byte(`{"message":"a","allowDataQuery":true}`)))
	assert.NoError(t, validateJSON(t, in, []byte(`{"message":"","answers":[{"questionId":"q1","choices":["两级"],"other":"x"}],"allowTestWrites":true}`)))
	assert.Error(t, validateJSON(t, in, []byte(`{"message":"a","answers":[{"choices":[]}]}`)), "answers 需要 questionId")
	assert.NoError(t, validateJSON(t, compile(t, specByID(t, specs, "crm.assistant.conversation.list").Input), []byte(`{}`)), "list 无参数")
}

func call(t *testing.T, h *harness, s contract.CapabilitySpec, p *contract.Principal, args string) (map[string]any, error) {
	t.Helper()
	res, err := s.Handler(h.ctx(), &contract.Call{CapabilityID: s.ID, Principal: p, Args: json.RawMessage(args)})
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(res.Value)
	require.NoError(t, err)
	assert.NoError(t, validateJSON(t, compile(t, s.Output), b), "%s 输出符合 outputSchema: %s", s.ID, b)
	var m map[string]any
	require.NoError(t, json.Unmarshal(b, &m))
	return m, nil
}

func TestStatusCapability(t *testing.T) {
	h := newHarness(t)
	s := specByID(t, h.svc.Specs("crm"), "crm.assistant.status")
	m, err := call(t, h, s, h.user, `{}`)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"configured": true, "model": "claude-opus-5-5"}, m)
	// 模型参数不完整：返回 configured = false，不报 unavailable
	h.svc.opts.Settings = fixedSettings{s: Settings{Provider: ProviderAnthropic}}
	m, err = call(t, h, s, h.user, `{}`)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"configured": false}, m)
	assert.Zero(t, h.model.calls())
}

func TestConversationCapabilities(t *testing.T) {
	h := newHarness(t, toolReply("propose_changes", proposeArgs("加手机号", upsert("Object", "customer", draftYAML))), textReply("完成"), textReply("第二轮"))
	(&fakeDSL{}).install(t, h)
	specs := h.svc.Specs("crm")
	out, err := h.chat(t, ChatInput{Message: "给客户加手机号"})
	require.NoError(t, err)
	h.now = h.now.Add(time.Minute)
	_, err = h.chat(t, ChatInput{Message: "再看看", ConversationID: out.ConversationID})
	require.NoError(t, err)

	list := specByID(t, specs, "crm.assistant.conversation.list")
	m, err := call(t, h, list, h.user, `{}`)
	require.NoError(t, err)
	items := m["items"].([]any)
	require.Len(t, items, 1)
	it := items[0].(map[string]any)
	assert.Equal(t, out.ConversationID, it["id"])
	assert.Equal(t, "给客户加手机号", it["title"])
	assert.Equal(t, "2026-12-11T10:01:00Z", it["updatedAt"])

	get := specByID(t, specs, "crm.assistant.conversation.get")
	m, err = call(t, h, get, h.user, `{"conversationId":"`+out.ConversationID+`"}`)
	require.NoError(t, err)
	assert.Equal(t, out.ConversationID, m["id"])
	msgs := m["messages"].([]any)
	require.Len(t, msgs, 4, "两轮：用户消息 + 助手回复")
	u0, a0 := msgs[0].(map[string]any), msgs[1].(map[string]any)
	assert.Equal(t, "user", u0["role"])
	assert.Equal(t, []any{map[string]any{"type": "text", "text": "给客户加手机号"}}, u0["parts"])
	assert.Equal(t, out.ConversationID+":1", u0["id"])
	assert.Equal(t, "assistant", a0["role"])
	assert.Equal(t, out.Message.ID, a0["id"])
	parts := a0["parts"].([]any)
	assert.Equal(t, "tool_call", parts[0].(map[string]any)["type"])
	assert.Equal(t, "propose_changes", parts[0].(map[string]any)["tool"])
	assert.Equal(t, "proposal", parts[len(parts)-1].(map[string]any)["type"])
	assert.Equal(t, "第二轮", msgs[3].(map[string]any)["parts"].([]any)[0].(map[string]any)["text"])

	// 只能访问本人在本应用中的会话
	other := &contract.Principal{UserID: uuid.New(), ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI}
	_, err = call(t, h, get, other, `{"conversationId":"`+out.ConversationID+`"}`)
	assert.Equal(t, contract.CodeNotFound, contract.AsError(err).Code)
	m, err = call(t, h, list, other, `{}`)
	require.NoError(t, err)
	assert.Empty(t, m["items"])
	del := specByID(t, specs, "crm.assistant.conversation.delete")
	_, err = call(t, h, del, other, `{"conversationId":"`+out.ConversationID+`"}`)
	assert.Equal(t, contract.CodeNotFound, contract.AsError(err).Code)
	_, err = call(t, h, specByID(t, h.svc.Specs("oa"), "oa.assistant.conversation.get"), h.user, `{"conversationId":"`+out.ConversationID+`"}`)
	assert.Equal(t, contract.CodeNotFound, contract.AsError(err).Code)
	_, err = call(t, h, get, h.user, `{"conversationId":"bad"}`)
	assert.Equal(t, contract.CodeInvalidInput, contract.AsError(err).Code)

	m, err = call(t, h, del, h.user, `{"conversationId":"`+out.ConversationID+`"}`)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"deleted": true}, m)
	_, err = call(t, h, get, h.user, `{"conversationId":"`+out.ConversationID+`"}`)
	assert.Equal(t, contract.CodeNotFound, contract.AsError(err).Code)
}

func TestSpecHandlersRejectNonUIChannel(t *testing.T) {
	h := newHarness(t, textReply("x"))
	for _, s := range h.svc.Specs("crm") {
		for _, ch := range []contract.Channel{contract.ChannelMCP, contract.ChannelAssistant, contract.ChannelWorkflow} {
			p := *h.user
			p.Channel = ch
			_, err := s.Handler(context.Background(), &contract.Call{CapabilityID: s.ID, Principal: &p, Args: json.RawMessage(`{"message":"hi","conversationId":"` + uuid.NewString() + `"}`)})
			assert.Equal(t, contract.CodeForbidden, contract.AsError(err).Code, "%s %s", s.ID, ch)
		}
	}
	assert.Zero(t, h.model.calls())
}

func TestChatSpecHandlerContract(t *testing.T) {
	h := newHarness(t,
		toolReply("propose_changes", proposeArgs("加手机号", upsert("Object", "customer", draftYAML))),
		textReply("完成"),
		textReply("再次"),
	)
	(&fakeDSL{}).install(t, h)
	s := specByID(t, h.svc.Specs("crm"), "crm.assistant.chat")
	out := compile(t, s.Output)
	for _, ex := range s.Examples {
		res, err := s.Handler(h.ctx(), &contract.Call{CapabilityID: s.ID, Principal: h.user, Args: ex.Input, IdempotencyKey: "idem-1"})
		require.NoError(t, err)
		b, err := json.Marshal(res.Value)
		require.NoError(t, err)
		assert.NoError(t, validateJSON(t, out, b), string(b))
		assert.NotEmpty(t, res.Text)
		var o ChatOutput
		require.NoError(t, json.Unmarshal(b, &o))
		require.NotEmpty(t, o.Message.Parts)
		assert.Equal(t, PartProposal, o.Message.Parts[len(o.Message.Parts)-1].Type)

		// 同一会话、同一幂等键：重放
		args, _ := json.Marshal(map[string]any{"conversationId": o.ConversationID, "message": "x"})
		res2, err := s.Handler(h.ctx(), &contract.Call{CapabilityID: s.ID, Principal: h.user, Args: args, IdempotencyKey: "idem-1"})
		require.NoError(t, err)
		assert.True(t, res2.Replayed)
	}
}

func TestChatSpecHandlerRejectsBadArgs(t *testing.T) {
	h := newHarness(t, textReply("x"))
	s := specByID(t, h.svc.Specs("crm"), "crm.assistant.chat")
	_, err := s.Handler(context.Background(), &contract.Call{CapabilityID: s.ID, Principal: h.user, Args: json.RawMessage(`{"message":1}`)})
	assert.Equal(t, contract.CodeInvalidInput, contract.AsError(err).Code)
}

func TestNewRequiresDependencies(t *testing.T) {
	_, err := New(Options{})
	assert.Error(t, err)
	assert.Equal(t, "crm.assistant.chat", ChatCapability("crm"))
	l := Limits{MaxModelCalls: 5}.withDefaults()
	assert.Equal(t, 5, l.MaxModelCalls)
	assert.Equal(t, DefaultLimits().MaxTestWrites, l.MaxTestWrites)
	assert.Equal(t, 200, DefaultLimits().MaxTestWrites)
}
