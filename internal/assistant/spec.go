package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 助手能力 ID（第 10.4.2 节、第 14.5 节）。
func ChatCapability(app string) string               { return app + ".assistant.chat" }
func StatusCapability(app string) string             { return app + ".assistant.status" }
func ConversationListCapability(app string) string   { return app + ".assistant.conversation.list" }
func ConversationGetCapability(app string) string    { return app + ".assistant.conversation.get" }
func ConversationDeleteCapability(app string) string { return app + ".assistant.conversation.delete" }

// 会话列表的条数。
const (
	DefaultListLimit = 50
	MaxListLimit     = 200
)

const chatInputSchema = `{
  "type": "object",
  "properties": {
    "conversationId": {"type": "string", "format": "uuid", "description": "继续已有会话；省略时新建会话"},
    "message": {"type": "string", "maxLength": 8000, "description": "用户的需求；只回答上一轮的问题时可为空串"},
    "mode": {"type": "string", "enum": ["build", "data"], "description": "build（默认）：AI 构建助手；data：应用站点的数据问答，只用本人有权的查询与统计回答业务数据问题"},
    "allowDataQuery": {"type": "boolean", "description": "用户明确要求助手查询业务数据时为 true（结果受本人权限约束）；默认 false"},
    "allowTestWrites": {"type": "boolean", "description": "在测试版中写入 AI 生成的示例数据（只写测试版）；默认 false"},
    "answers": {"type": "array", "maxItems": 3, "description": "回答上一轮的 question", "items": {"type": "object", "properties": {
      "questionId": {"type": "string", "minLength": 1}, "choices": {"type": "array", "items": {"type": "string"}}, "other": {"type": "string", "maxLength": 2000}},
      "required": ["questionId", "choices"], "additionalProperties": false}},
    "idempotency_key": {"type": "string", "maxLength": 128}
  },
  "required": ["message"],
  "additionalProperties": false
}`

// 界面消息、提议与追问的 Schema 片段（第 14.5.1 节）。
const validationItems = `{"type": "array", "items": {"type": "object", "properties": {
        "resource": {"type": "string"}, "line": {"type": "integer"}, "column": {"type": "integer"}, "message": {"type": "string"}},
        "required": ["message"]}}`

const uiMessageSchema = `{"type": "object", "properties": {
  "id": {"type": "string"}, "role": {"type": "string", "enum": ["user", "assistant"]},
  "createdAt": {"type": "string", "format": "date-time"},
  "parts": {"type": "array", "items": {"type": "object", "properties": {
    "type": {"type": "string", "enum": ["text", "tool_call", "proposal", "question"]},
    "text": {"type": "string"},
    "id": {"type": "string"}, "tool": {"type": "string"}, "args": {}, "ok": {"type": "boolean"}, "result": {},
    "error": {"type": "object"},
    "confirmation": {"type": "object", "properties": {"confirmationId": {"type": "string"}, "confirmUrl": {"type": "string"}, "expiresAt": {"type": "string"}},
      "required": ["confirmationId", "confirmUrl", "expiresAt"]},
    "questions": {"type": "array", "items": {"type": "object", "properties": {
      "id": {"type": "string"}, "text": {"type": "string"}, "options": {"type": "array", "items": {"type": "string"}},
      "multiple": {"type": "boolean"}, "allowOther": {"type": "boolean"}}, "required": ["id", "text"]}},
    "proposal": {"type": "object", "properties": {
      "id": {"type": "string"}, "summary": {"type": "string"}, "baseContentHash": {"type": "string"}, "candidateHash": {"type": "string"},
      "items": {"type": "array", "items": {"type": "object", "properties": {
        "id": {"type": "string"}, "kind": {"type": "string"}, "name": {"type": "string"}, "resourceId": {"type": "string"}, "title": {"type": "string"},
        "group": {"type": "string", "enum": ["model", "permission", "flow", "ui", "settings", "integration"]},
        "change": {"type": "string", "enum": ["added", "removed", "modified"]}, "before": {"type": "string"}, "after": {"type": "string"},
        "afterHash": {"type": "string"}, "requires": {"type": "array", "items": {"type": "string"}}},
        "required": ["id", "kind", "name", "title", "group", "change", "requires"]}},
      "validation": {"type": "object", "properties": {"errors": ` + validationItems + `, "warnings": ` + validationItems + `}, "required": ["errors", "warnings"]},
      "plan": {"type": ["object", "null"], "description": "与 <app>.dsl.draft.plan 对候选的输出一致；候选有错误时为 null"},
      "fixRounds": {"type": "integer", "minimum": 0}, "publishCapability": {"type": "string"}},
      "required": ["id", "summary", "baseContentHash", "candidateHash", "items", "validation", "plan", "fixRounds", "publishCapability"]}},
    "required": ["type"]}}},
  "required": ["id", "role", "createdAt", "parts"]}`

var chatOutputSchema = `{
  "type": "object",
  "properties": {
    "conversationId": {"type": "string"},
    "message": ` + uiMessageSchema + `,
    "stopReason": {"type": "string", "enum": ["end_turn", "tool_use", "max_tokens", "refusal", "limit", "validation_failed"]},
    "usage": {"type": "object", "properties": {"inputTokens": {"type": "integer"}, "outputTokens": {"type": "integer"}}}
  },
  "required": ["conversationId", "message", "stopReason", "usage"]
}`

const conversationIDInput = `{
  "type": "object",
  "properties": {"conversationId": {"type": "string", "format": "uuid"}%s},
  "required": ["conversationId"],
  "additionalProperties": false
}`

const listInputSchema = `{
  "type": "object",
  "properties": {"limit": {"type": "integer", "minimum": 1, "maximum": 200, "description": "默认 50"}},
  "additionalProperties": false
}`

const listOutputSchema = `{
  "type": "object",
  "properties": {"items": {"type": "array", "items": {"type": "object", "properties": {
    "id": {"type": "string"}, "title": {"type": "string"},
    "createdAt": {"type": "string", "format": "date-time"}, "updatedAt": {"type": "string", "format": "date-time"}},
    "required": ["id", "title", "createdAt", "updatedAt"]}}},
  "required": ["items"]
}`

var getOutputSchema = `{
  "type": "object",
  "properties": {"id": {"type": "string"}, "title": {"type": "string"},
    "createdAt": {"type": "string", "format": "date-time"}, "updatedAt": {"type": "string", "format": "date-time"},
    "messages": {"type": "array", "items": ` + uiMessageSchema + `}},
  "required": ["id", "title", "createdAt", "updatedAt", "messages"]
}`

const statusOutputSchema = `{
  "type": "object",
  "properties": {"configured": {"type": "boolean"}, "model": {"type": "string"}},
  "required": ["configured"]
}`

const exampleConvID = "0193a5b2-7c1e-7000-8000-000000000001"

// Specs 返回应用 app 的助手能力（P1，全部 Tier hidden、只在界面暴露，第 10.4.2 节、第 10.12 节、第 14.5 节）：
// chat（发送一轮）、status、conversation.list / get / delete。只接受 UI 通道（浏览器会话）的调用。
// 能力级授权（在该应用中有任一有效角色，第 8.11 节）由 registry 第 ⑤ 步完成；会话只对本人可见。
func (s *Service) Specs(app string) []contract.CapabilitySpec {
	ui := func(spec contract.CapabilitySpec, h func(ctx context.Context, c *contract.Call) (*contract.Result, error)) contract.CapabilitySpec {
		spec.Scope, spec.App, spec.Tier, spec.Expose, spec.Source = contract.ScopeApp, app, contract.TierHidden, contract.Exposure{UI: true}, contract.SourceStatic
		spec.Risk, spec.Confirm, spec.Audit = contract.RiskLow, contract.ConfirmNone, contract.AuditNone
		if spec.Kind == contract.KindQuery {
			spec.Annotations.ReadOnly = true
		} else {
			spec.Idempotent = true
		}
		spec.Handler = func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			if c.Principal == nil || c.Principal.Channel != contract.ChannelUI {
				return nil, contract.Errorf(contract.CodeForbidden, "助手只能在界面中使用")
			}
			return h(ctx, c)
		}
		return spec
	}
	return []contract.CapabilitySpec{
		ui(contract.CapabilitySpec{
			ID: ChatCapability(app), Kind: contract.KindMutation, Verb: contract.VerbOther,
			Title: "AI 构建助手：发送消息",
			Description: "向 AI 构建助手发送一条消息（或回答上一轮的问题）并执行一个对话轮次：助手以当前用户身份读取 DSL，在内存中组装候选、" +
				"校验（自动修复）并生成迁移计划，返回整轮回复与按资源的变更提议或追问。请求头 Accept: text/event-stream 时以 SSE 流式输出。" +
				"助手不保存草稿、不发布：用户在界面上逐项接受提议（dsl.draft.save）并发布。",
			Input: json.RawMessage(chatInputSchema), Output: json.RawMessage(chatOutputSchema),
			Examples: []contract.Example{{
				Title: "提出修改需求",
				Input: json.RawMessage(`{"message":"给客户对象增加必填的手机号字段"}`),
				Output: json.RawMessage(`{"conversationId":"` + exampleConvID + `","message":{"id":"` + exampleConvID + `:6","role":"assistant",` +
					`"createdAt":"2026-12-11T10:00:00Z","parts":[{"type":"tool_call","id":"tu_1","tool":"propose_changes","args":{"summary":"新增字段 phone","changes":[]},"ok":true},` +
					`{"type":"text","text":"已提议新增字段 phone，请逐项确认。"},` +
					`{"type":"proposal","proposal":{"id":"` + exampleConvID + `:6","summary":"新增字段 phone","baseContentHash":"h0","candidateHash":"h1",` +
					`"items":[{"id":"Object/customer","kind":"Object","name":"customer","resourceId":"obj_01JG2K8M4N6P8R0T2V4X6Z8B01","title":"客户",` +
					`"group":"model","change":"modified","before":"…","after":"…","afterHash":"h2","requires":[]}],` +
					`"validation":{"errors":[],"warnings":[]},"plan":{"risk":"low","text":"新增字段 phone","executable":true,"contentHash":"h1"},` +
					`"fixRounds":0,"publishCapability":"crm.dsl.publish"}}]},` +
					`"stopReason":"end_turn","usage":{"inputTokens":1200,"outputTokens":300}}`),
			}},
			// 调用外部模型服务；本身不修改业务数据（草稿保存由 dsl.draft.save 审计）
			Annotations: contract.Annotations{OpenWorld: true}, RateClass: contract.RateHeavy,
		}, func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			var in ChatInput
			if err := json.Unmarshal(c.Args, &in); err != nil {
				return nil, contract.Errorf(contract.CodeInvalidInput, "参数无效")
			}
			out, err := s.Chat(ctx, c.Principal, app, in, c.IdempotencyKey)
			if err != nil {
				return nil, err
			}
			return &contract.Result{Value: out, Text: textOfMessage(out.Message), Replayed: out.Replayed}, nil
		}),
		ui(contract.CapabilitySpec{
			ID: StatusCapability(app), Kind: contract.KindQuery, Verb: contract.VerbOther,
			Title:       "AI 构建助手：状态",
			Description: "返回助手的模型接入参数是否完整（configured）及模型名；不完整时 configured 为 false，界面显示 \"助手未配置\"。",
			Input:       json.RawMessage(`{"type":"object","additionalProperties":false}`), Output: json.RawMessage(statusOutputSchema),
			Examples: []contract.Example{{Title: "查询状态", Input: json.RawMessage(`{}`), Output: json.RawMessage(`{"configured":true,"model":"claude-opus-5-5"}`)}},
		}, func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			raw, err := s.opts.Settings.AssistantSettings(ctx)
			if err != nil {
				return nil, err
			}
			st, err := raw.Resolve()
			if err != nil {
				return &contract.Result{Value: map[string]any{"configured": false}, Text: "助手未配置"}, nil
			}
			return &contract.Result{Value: map[string]any{"configured": true, "model": st.Model}, Text: "助手已配置：" + st.Model}, nil
		}),
		ui(contract.CapabilitySpec{
			ID: ConversationListCapability(app), Kind: contract.KindQuery, Verb: contract.VerbOther,
			Title:       "AI 构建助手：会话列表",
			Description: "按最近更新时间降序列出当前用户在本应用中的助手会话。",
			Input:       json.RawMessage(listInputSchema), Output: json.RawMessage(listOutputSchema),
			Examples: []contract.Example{{Title: "列出会话", Input: json.RawMessage(`{}`),
				Output: json.RawMessage(`{"items":[{"id":"` + exampleConvID + `","title":"给客户加手机号","createdAt":"2026-12-11T10:00:00Z","updatedAt":"2026-12-11T10:05:00Z"}]}`)}},
		}, func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			var in struct {
				Limit int `json:"limit"`
			}
			if len(c.Args) > 0 {
				if err := json.Unmarshal(c.Args, &in); err != nil {
					return nil, contract.Errorf(contract.CodeInvalidInput, "参数无效")
				}
			}
			if in.Limit <= 0 {
				in.Limit = DefaultListLimit
			}
			convs, err := s.opts.Store.ListConversations(ctx, app, c.Principal.UserID, min(in.Limit, MaxListLimit))
			if err != nil {
				return nil, err
			}
			items := make([]map[string]any, 0, len(convs))
			for _, cv := range convs {
				items = append(items, map[string]any{"id": cv.ID.String(), "title": cv.Title, "createdAt": cv.CreatedAt.UTC(), "updatedAt": cv.UpdatedAt.UTC()})
			}
			return &contract.Result{Value: map[string]any{"items": items}}, nil
		}),
		ui(contract.CapabilitySpec{
			ID: ConversationGetCapability(app), Kind: contract.KindQuery, Verb: contract.VerbOther,
			Title:       "AI 构建助手：读取会话",
			Description: "读取当前用户的一个助手会话及其消息（每轮的用户消息与助手的整轮回复）。",
			Input:       json.RawMessage(fmt.Sprintf(conversationIDInput, "")), Output: json.RawMessage(getOutputSchema),
			Examples: []contract.Example{{Title: "读取会话", Input: json.RawMessage(`{"conversationId":"` + exampleConvID + `"}`)}},
		}, func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			conv, err := s.convArg(ctx, c, app)
			if err != nil {
				return nil, err
			}
			msgs, err := s.opts.Store.Messages(ctx, conv.ID)
			if err != nil {
				return nil, err
			}
			return &contract.Result{Value: map[string]any{"id": conv.ID.String(), "title": conv.Title, "createdAt": conv.CreatedAt.UTC(),
				"updatedAt": conv.UpdatedAt.UTC(), "messages": uiMessages(conv.ID, msgs)}}, nil
		}),
		ui(contract.CapabilitySpec{
			ID: ConversationDeleteCapability(app), Kind: contract.KindMutation, Verb: contract.VerbOther,
			Title:       "AI 构建助手：删除会话",
			Description: "删除当前用户的一个助手会话及其消息（不影响已保存的草稿与已发布的 DSL）。",
			Input:       json.RawMessage(fmt.Sprintf(conversationIDInput, `, "idempotency_key": {"type": "string", "maxLength": 128}`)),
			Output:      json.RawMessage(`{"type":"object","properties":{"deleted":{"type":"boolean"}},"required":["deleted"]}`),
			Examples:    []contract.Example{{Title: "删除会话", Input: json.RawMessage(`{"conversationId":"` + exampleConvID + `"}`)}},
		}, func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			conv, err := s.convArg(ctx, c, app)
			if err != nil {
				return nil, err
			}
			if err := s.opts.Store.DeleteConversation(ctx, conv.ID); err != nil && !errors.Is(err, ErrNotFound) {
				return nil, err
			}
			return &contract.Result{Value: map[string]any{"deleted": true}, Text: "已删除会话"}, nil
		}),
	}
}

// convArg 解析 {conversationId} 并读取本人在本应用中的会话。
func (s *Service) convArg(ctx context.Context, c *contract.Call, app string) (*Conversation, error) {
	var in struct {
		ConversationID string `json:"conversationId"`
	}
	if err := json.Unmarshal(c.Args, &in); err != nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "参数无效")
	}
	return s.ownConversation(ctx, c.Principal, app, in.ConversationID)
}

// textOfMessage 返回消息中文本片段的拼接（Result.Text）。
func textOfMessage(m UIMessage) string {
	var out string
	for _, p := range m.Parts {
		if p.Type == PartText {
			if out != "" {
				out += "\n"
			}
			out += p.Text
		}
	}
	return out
}
