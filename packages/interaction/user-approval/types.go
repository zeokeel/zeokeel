// Port of DSH packages/interaction/user-approval/src/types.ts.
//
// Wire-safe approval identifiers, outcome vocabulary, and the answerer
// waterfall payload.

package userapproval

import (
	"context"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// ApprovalRequestId pairs one `approval/asked` audit event with its
// `approval/decided`; service-issued, one fresh id per Request call.
type ApprovalRequestId string

// ApprovalOutcome is the closed approval outcome: a one-shot grant, explicit
// rejection, withdrawn request, or unavailable answerer. Callers fail closed
// on `unavailable`.
type ApprovalOutcome string

// The approval outcomes.
const (
	OutcomeAllowedOnce ApprovalOutcome = "allowed-once"
	OutcomeRejected    ApprovalOutcome = "rejected"
	OutcomeCancelled   ApprovalOutcome = "cancelled"
	OutcomeUnavailable ApprovalOutcome = "unavailable"
)

// Session event types (log-only audit; never surface events).
const (
	// EventAsked: an approval question was put to the answerer chain.
	EventAsked = "approval/asked"
	// EventDecided: the outcome of a prior `approval/asked` (same id).
	EventDecided = "approval/decided"
	// EventPolicy: the session's approval policy was switched (index.ts).
	EventPolicy = "approval/policy"
)

// EventRequest is the Agent-scoped `approval/request` waterfall: return an
// outcome to claim the request or call next() to delegate. Register
// answerers with OnRequest.
const EventRequest = "approval/request"

// AskedData is the `approval/asked` payload, in DSH field order.
type AskedData struct {
	ID       ApprovalRequestId `json:"id"`
	ToolName string            `json:"toolName"`
	CallID   llm.ToolCallID    `json:"callId,omitempty"`
	Reason   *string           `json:"reason,omitempty"`
}

// DecidedData is the `approval/decided` payload.
type DecidedData struct {
	ID      ApprovalRequestId `json:"id"`
	Outcome ApprovalOutcome   `json:"outcome"`
}

// ApprovalRequestEvent is the payload declared for the approval answerer
// waterfall; ApprovalRequest is the same type.
type ApprovalRequestEvent struct {
	// Agent is the agent on whose behalf the question is asked; it routes
	// the question and receives the audit events on its session log.
	Agent coreagent.Agent
	// ToolName is the tool whose operation requires a decision.
	ToolName string
	// CallID is the exact tool call being decided ("" = absent).
	CallID llm.ToolCallID
	// Reason is the asker's human-readable explanation (nil = absent).
	Reason *string
	// DisplayReason is localized presentation only (`en` required when
	// set); never persisted in approval audit events.
	DisplayReason map[string]string
	// Signal withdraws the question when cancelled: the request settles
	// `cancelled` immediately and a late answer is discarded. nil never
	// cancels.
	Signal context.Context
}

// WithAgent implements coreagent.AgentSubjectPayload.
func (e ApprovalRequestEvent) WithAgent(agent coreagent.Agent) coreagent.AgentSubjectPayload {
	e.Agent = agent
	return e
}

// ApprovalRequest is a readonly same-process permission question (DSH
// `ApprovalRequest extends ApprovalRequestEvent`).
type ApprovalRequest = ApprovalRequestEvent
