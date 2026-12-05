// Port of DSH packages/interaction/user-questions/src/types.ts.
//
// Question, answer, and event types.

package userquestions

import (
	"context"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// AskUserQuestionOption is one selectable answer offered to the user.
type AskUserQuestionOption struct {
	// Label is the user-facing label.
	Label string `json:"label"`
	// Description is optional extra context rendered by capable UIs.
	Description *string `json:"description,omitempty"`
}

// IntentSubject is approval metadata for human recognition; never an
// authorization identity.
type IntentSubject struct {
	Name string `json:"name"`
	Icon string `json:"icon,omitempty"`
}

// IntentDisplay is the localized question and limited-grant label of an
// approval intent (each map carries `en`).
type IntentDisplay struct {
	Question map[string]string `json:"question"`
	Detail   map[string]string `json:"detail,omitempty"`
	Approve  map[string]string `json:"approve,omitempty"`
}

// Intent kinds.
const (
	IntentPlanReview = "plan-review"
	IntentApproval   = "approval"
)

// AskUserQuestionIntent is a caller-declared presentation intent (tagged by
// Kind). `plan-review`: Approve names the approving option, CallID the
// logged tool invocation holding the plan. `approval`: Approve, Reject and
// optional Always name fixed actions; Subject and Display are presentation.
// An intent changes presentation only, never the protocol.
type AskUserQuestionIntent struct {
	Kind    string         `json:"kind"`
	Approve string         `json:"approve"`
	Reject  string         `json:"reject,omitempty"`
	Always  *string        `json:"always,omitempty"`
	CallID  llm.ToolCallID `json:"callId,omitempty"`
	Subject *IntentSubject `json:"subject,omitempty"`
	Display *IntentDisplay `json:"display,omitempty"`
}

// AskUserQuestionItem is one question in a user-questions request.
type AskUserQuestionItem struct {
	// ID is the stable caller-provided question id, echoed in the answer.
	ID string `json:"id"`
	// Question is the question to display.
	Question string `json:"question"`
	// Detail is optional supporting detail rendered with the question.
	Detail *string `json:"detail,omitempty"`
	// Header is an optional short heading/group label.
	Header *string `json:"header,omitempty"`
	// Options are optional choices the UI can render as a menu (nil = absent).
	Options []AskUserQuestionOption `json:"options,omitempty"`
	// MultiSelect says whether more than one option may be selected (nil = absent).
	MultiSelect *bool `json:"multiSelect,omitempty"`
	// Intent is an optional presentation intent for capable UIs.
	Intent *AskUserQuestionIntent `json:"intent,omitempty"`
}

// AskUserQuestionAnswerItem is the answer to one question.
type AskUserQuestionAnswerItem struct {
	// ID is the answered question id.
	ID string `json:"id"`
	// Selected are the selected option labels.
	Selected []string `json:"selected"`
	// Custom is the optional free-text "Other" answer.
	Custom *string `json:"custom,omitempty"`
}

// AskUserQuestionAnswer is the human's answer.
type AskUserQuestionAnswer struct {
	// Answers are the structured answers keyed by question id.
	Answers []AskUserQuestionAnswerItem `json:"answers"`
}

// UserQuestionState is `open` while the tool call may still return the
// answer; `continued` once the answer can only arrive as a new turn.
type UserQuestionState string

// The question states.
const (
	StateOpen      UserQuestionState = "open"
	StateContinued UserQuestionState = "continued"
)

// PendingUserQuestion is one unanswered timed `ask_user_question` call
// reconstructed from the Session log.
type PendingUserQuestion struct {
	CallID    llm.ToolCallID        `json:"callId"`
	Questions []AskUserQuestionItem `json:"questions"`
	State     UserQuestionState     `json:"state"`
}

// SettledUserQuestion is one timed call and the answers it settled with.
type SettledUserQuestion struct {
	// CallID is the settled call.
	CallID llm.ToolCallID `json:"callId"`
	// Answers are the recorded batch; empty when the late reply carried none.
	Answers []AskUserQuestionAnswerItem `json:"answers"`
}

// UserQuestionProjectionView is both halves of one Session's timed
// `ask_user_question` state, as every Client reads them.
type UserQuestionProjectionView struct {
	// Active are calls that can still take an answer, in ask order.
	Active []PendingUserQuestion `json:"active"`
	// Settled are calls an answer settled, in settlement order.
	Settled []SettledUserQuestion `json:"settled"`
}

// SourceUserQuestionReply is the message source kind of a late reply to a
// continued `ask_user_question` call: `{kind, callId, outcome:'answered'}`.
const SourceUserQuestionReply = "user-question-reply"

// EventRequest is the Agent-scoped `user-questions/request` waterfall: return
// an answer to claim the request or call next() to delegate. Register
// answerers with OnRequest.
const EventRequest = "user-questions/request"

// RequestWait is the tool call a Client card is keyed by; Timed is true for
// a foreground wait that requires a Client claim.
type RequestWait struct {
	CallID llm.ToolCallID `json:"callId"`
	Timed  bool           `json:"timed,omitempty"`
}

// AskUserQuestionRequestEvent is the payload declared for the user-question
// answerer waterfall; AskUserQuestionRequest is the same type.
type AskUserQuestionRequestEvent struct {
	// Questions to display.
	Questions []AskUserQuestionItem
	// Agent is the owning agent (nil = none).
	Agent coreagent.Agent
	// Signal is the cancellation lifetime of the pending request (nil = none).
	Signal context.Context
	// Wait is the business wait stream identity (nil = none).
	Wait *RequestWait
}

// WithAgent implements coreagent.AgentSubjectPayload.
func (e AskUserQuestionRequestEvent) WithAgent(agent coreagent.Agent) coreagent.AgentSubjectPayload {
	e.Agent = agent
	return e
}

// AskUserQuestionRequest is a request for a human answer.
type AskUserQuestionRequest = AskUserQuestionRequestEvent
