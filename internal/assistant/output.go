package assistant

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 流式事件名（经 contract.StreamSink 输出；HTTP 适配器以 SSE 的 event 字段写出，第 14.5 节）。
// 错误不由助手输出：调用失败时适配器以 event: error（统一错误结构）结束流。
const (
	EventConversation = "conversation" // {conversationId, title}：本轮所属会话（首个事件）
	EventTextDelta    = "text_delta"   // {delta}：模型文本增量
	EventToolCall     = "tool_call"    // {id, tool, args}
	EventToolResult   = "tool_result"  // {id, ok, result?, error?, confirmation?}
	EventProposal     = "proposal"     // {proposal}：按资源的变更提议（等待用户逐项接受）
	EventQuestion     = "question"     // {questions}：本轮以追问结束（v2，与 proposal 互斥）
	EventFixRound     = "fix_round"    // {round, errors}：自动修复循环开始新的一轮（v2）：模型提交了对出错资源的修改
	// EventBatch {batch, final, errors, pending}：一次 propose_changes 已校验（分批提交的第 n 批，ADR-034）。
	EventBatch = "batch"
	// EventContinueRound {round, max, reason: truncated|errors|incomplete}：平台追加说明要求模型继续本轮（ADR-034）。
	EventContinueRound = "continue_round"
	EventDone          = "done" // {messageId}：本轮已保存
)

// 消息片段类型。
const (
	PartText     = "text"
	PartToolCall = "tool_call"
	PartProposal = "proposal"
	PartQuestion = "question"
)

// UIMessage 是界面展示的一条消息：用户消息，或一个轮次中助手的整轮回复。
type UIMessage struct {
	ID        string    `json:"id"` // <会话 ID>:<该消息（或本轮最后一条消息）的序号>
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"createdAt"`
	Parts     []Part    `json:"parts"`
}

// Part 是消息中的一个片段。
type Part struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"` // text
	// tool_call：ID 为工具调用 ID；Tool 为去掉 "<app>." 前缀的能力 ID（工具集之外的调用为模型给出的工具名）。
	ID           string          `json:"id,omitempty"`
	Tool         string          `json:"tool,omitempty"`
	Args         json.RawMessage `json:"args,omitempty"`
	OK           *bool           `json:"ok,omitempty"`
	Result       json.RawMessage `json:"result,omitempty"` // 超过 MaxToolResultBytes 时省略
	Error        *contract.Error `json:"error,omitempty"`
	Confirmation *Confirmation   `json:"confirmation,omitempty"`
	Proposal     *Proposal       `json:"proposal,omitempty"`  // proposal
	Questions    []Question      `json:"questions,omitempty"` // question
}

// Question 是 ask_user 提出的一个结构化问题（第 14.3.1 节）。
type Question struct {
	ID         string   `json:"id"`
	Text       string   `json:"text"`
	Options    []string `json:"options,omitempty"`
	Multiple   bool     `json:"multiple,omitempty"`
	AllowOther bool     `json:"allowOther,omitempty"`
}

// Confirmation 是确认指引（与 428 响应顶层的确认字段一致，第 10.6.3 节）：用户在同一浏览器会话的确认页完成。
type Confirmation struct {
	ConfirmationID string `json:"confirmationId"`
	ConfirmURL     string `json:"confirmUrl"`
	ExpiresAt      string `json:"expiresAt"`
}

// confirmationOf 从 confirmation_required / confirmation_pending 错误中取出确认指引。
func confirmationOf(e *contract.Error) *Confirmation {
	if e == nil || (e.Code != contract.CodeConfirmationRequired && e.Code != contract.CodeConfirmationPending) {
		return nil
	}
	str := func(k string) string { s, _ := e.Details[k].(string); return s }
	c := &Confirmation{ConfirmationID: str("confirmationId"), ConfirmURL: str("confirmUrl"), ExpiresAt: str("expiresAt")}
	if c.ConfirmationID == "" || c.ConfirmURL == "" || c.ExpiresAt == "" {
		return nil
	}
	return c
}

// Proposal 是按资源的变更提议（第 14.3 节第 ⑦ 步、第 14.5.1 节）：用户在界面上逐项接受（dsl.draft.save {resources, remove,
// ifContentHash = BaseContentHash}），接受状态由草稿中资源文本的哈希推导，不存储；发布由用户以本人身份调用 PublishCapability。
type Proposal struct {
	ID              string         `json:"id"` // <会话 ID>:<序号>，同整轮回复的 id
	Summary         string         `json:"summary"`
	BaseContentHash string         `json:"baseContentHash"` // 生成时的草稿（无草稿时为发布版本）哈希
	CandidateHash   string         `json:"candidateHash"`   // 候选（接受全部项后的草稿）哈希
	Items           []ProposalItem `json:"items"`
	Validation      Validation     `json:"validation"` // 最后一次候选校验的诊断
	// Plan 与 <app>.dsl.draft.plan 对候选的输出一致（原样）；候选有错误或计划失败时为 null。
	Plan              json.RawMessage `json:"plan"`
	FixRounds         int             `json:"fixRounds"`
	PublishCapability string          `json:"publishCapability"`
	// Incomplete 为新建应用按 "完整应用" 的定义尚缺的各项（第 14.4 节）；完整或非新建应用时省略。
	Incomplete []string `json:"incomplete,omitempty"`
	// Interrupted 为本轮形成提议后中断本轮的错误（例如模型服务出错，ADR-037）；正常结束时省略。
	Interrupted *contract.Error `json:"interrupted,omitempty"`
}

// 变更项分组（第 14.3.3 节）。
const (
	GroupModel       = "model"       // Object
	GroupPermission  = "permission"  // Role
	GroupFlow        = "flow"        // Workflow、Approval、Action、Script、Posting、Conversion
	GroupUI          = "ui"          // Form、View、Navigation、PublicForm、PrintTemplate
	GroupSettings    = "settings"    // Application
	GroupIntegration = "integration" // Prompt、Connector、Inbound
)

// GroupOf 返回 kind 所属的分组。
func GroupOf(kind string) string {
	switch kind {
	case "Object":
		return GroupModel
	case "Role":
		return GroupPermission
	case "Workflow", "Approval", "Action", "Script", "Posting", "Conversion":
		return GroupFlow
	case "Form", "View", "Navigation", "PublicForm", "PrintTemplate":
		return GroupUI
	case "Prompt", "Connector", "Inbound":
		return GroupIntegration
	}
	return GroupSettings
}

// ProposalItem 是提议中的一个资源级变更项。ID 为 "<Kind>/<name>"；Before / After 为资源完整 YAML（删除项无 After），
// AfterHash = sha256(After)；Requires 为依赖的其他项 ID（引用分析见 dsl.References，由 dsl.draft.validate 的候选输出给出）。
type ProposalItem struct {
	ID         string   `json:"id"`
	Kind       string   `json:"kind"`
	Name       string   `json:"name"`
	ResourceID string   `json:"resourceId,omitempty"`
	Title      string   `json:"title"`
	Group      string   `json:"group"`
	Change     string   `json:"change"` // added | modified | removed
	Before     *string  `json:"before,omitempty"`
	After      *string  `json:"after,omitempty"`
	AfterHash  string   `json:"afterHash,omitempty"`
	Requires   []string `json:"requires"`
}

// Validation 是候选校验的诊断（resource 为 <Kind>/<name>）。
type Validation struct {
	Errors   []ValidationError `json:"errors"`
	Warnings []ValidationError `json:"warnings"`
}

// ValidationError 是一条校验诊断。
type ValidationError struct {
	Resource string `json:"resource,omitempty"` // <Kind>/<name>
	Line     int    `json:"line,omitempty"`
	Column   int    `json:"column,omitempty"`
	Message  string `json:"message"`
}

// diagnosticsOf 取出 dsl.draft.validate 输出中的诊断，按 severity 分为错误与警告（第 5.16 节）。
func diagnosticsOf(content []byte) Validation {
	var v struct {
		Diagnostics []struct {
			Severity string `json:"severity"`
			Kind     string `json:"kind"`
			Name     string `json:"name"`
			Line     int    `json:"line"`
			Column   int    `json:"column"`
			Message  string `json:"message"`
		} `json:"diagnostics"`
	}
	out := Validation{Errors: []ValidationError{}, Warnings: []ValidationError{}}
	if json.Unmarshal(content, &v) != nil {
		return out
	}
	for _, d := range v.Diagnostics {
		e := ValidationError{Line: d.Line, Column: d.Column, Message: d.Message}
		if d.Kind != "" && d.Name != "" {
			e.Resource = d.Kind + "/" + d.Name
		}
		if d.Severity == "" || d.Severity == "error" {
			out.Errors = append(out.Errors, e)
		} else {
			out.Warnings = append(out.Warnings, e)
		}
	}
	return out
}

func messageID(conv uuid.UUID, seq int) string { return fmt.Sprintf("%s:%d", conv, seq) }

// uiMessages 把保存的消息还原为界面消息：每个轮次的用户消息 + 本轮结果中的整轮回复。
func uiMessages(conv uuid.UUID, msgs []StoredMessage) []UIMessage {
	out := []UIMessage{}
	for _, m := range msgs {
		if m.Role == RoleUser && len(m.Content) > 0 && m.Content[0].Type == BlockText && !m.Content[0].Note {
			out = append(out, UIMessage{ID: messageID(conv, m.Seq), Role: RoleUser, CreatedAt: m.CreatedAt.UTC(),
				Parts: []Part{{Type: PartText, Text: m.Content[0].Text}}})
		}
		if m.Result != nil {
			var r struct {
				Message *UIMessage `json:"message"`
			}
			if json.Unmarshal(m.Result, &r) == nil && r.Message != nil {
				out = append(out, *r.Message)
			}
		}
	}
	return out
}
