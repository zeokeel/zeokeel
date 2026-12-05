// Port of DSH packages/core/agent/src/types.ts.
//
// Durable agent session-event vocabulary shared with type-only consumers:
// the Agent identity, the `agent` typert lookup and Context, the inbox and
// model-selection event payloads, and the turn-boundary projection state.

package agent

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// Agent is the live-agent handle (DSH `Agent`: `types.ts` declares the
// identity, `runtime-types.ts` augments the live capabilities; Go has one
// interface). Implementations are pointer types: Agent values are compared
// by identity (registry entries, scope keys, lookups).
type Agent interface {
	// ID is the Session-backed Agent identity.
	ID() session.SessionID
	// Options are the route fallback and output controls; a pointer, so the
	// fields act as live accessors until the Session records a selection or
	// request.
	Options() *AgentOptions
	// Session is the live session this agent drives; its log is the durable
	// source of truth.
	Session() *session.Session
	// Model is agent-owned access to durable model selection for future steps.
	Model() Model
	// Inbox is agent-owned access to durable pending work.
	Inbox() Inbox
	// Status is the current lifecycle state, mirrored on every
	// `agent/status` transition.
	Status() AgentStatus
	// Ctx is the agent-scoped context; its contributions are agent-local,
	// unwind on disposal, and reject registration afterwards.
	Ctx() cordis.Context

	// Cancel clears queued and steering work — unless KeepInbox — and aborts
	// the active turn or between-turn task. The first cause wins for that
	// activity. With no active activity it is a no-op and does not arm later
	// work. Queue-write failures still abort the activity and are returned.
	Cancel(cause session.AgentCancelCause, options *CancelOptions) error
	// WhenIdle returns after the current whole-agent activity reaches
	// quiescence (or c is done).
	WhenIdle(c context.Context) error
	// RunMaintenance runs one non-turn maintenance task from the true idle
	// phase. It fails immediately when turn-driving or another maintenance
	// task already owns the agent; otherwise it returns the task's result.
	// The task's signal is cancelled by Cancel.
	RunMaintenance(task func(signal context.Context) (any, error)) (any, error)
	// Send routes identified input to an inbox boundary and optionally wakes
	// the driver.
	Send(message llm.Message, target InboxTarget, wakeup bool) error
	// Followup queues an ordinary follow-up turn and wakes the driver.
	Followup(message llm.Message) error
	// Steer submits steering for the nearest step.
	Steer(message llm.Message) error
	// Inject queues model-facing context for the next pre-step without
	// waking the driver.
	Inject(message llm.Message) error
}

// AgentLookup is the `agent` typert lookup (DSH TypertLookupMap `agent`):
// a live Agent addressed on the wire by `agentId` (a SessionId). This is the
// canonical declaration; consumers name the lookup with the struct tag
// `remote:"agent,lookup"`.
var AgentLookup = gateway.LookupDefinition{
	Key:            "agent",
	Parameter:      "agent",
	Wire:           "agentId",
	HostTypeSymbol: "@deepseek-ai/dsh-agent#Agent",
	WireTypeSymbol: "@deepseek-ai/dsh-session/types#SessionId",
}

// AgentContext is the `agent` scoped typert Context (DSH TypertContextMap
// `agent`): the Agent Context identity shared by Host and Client adapters.
var AgentContext = gateway.ContextDefinition{
	Key:            "agent",
	Wire:           "agentId",
	WireTypeSymbol: "@deepseek-ai/dsh-session/types#SessionId",
}

// ActivityTurn is the `turn` family this package merges into the Workspace
// registry's archive admission (DSH SessionActivityKindMap `turn`): the
// session's own Agent is inside a turn, including one waiting for an
// approval or an answer.
const ActivityTurn = "turn"

// InboxTarget is one of the two ordered pending-message lists owned by an
// agent.
type InboxTarget string

// Inbox targets.
const (
	NextTurn InboxTarget = "next-turn"
	NextStep InboxTarget = "next-step"
)

// InboxState is the complete pending Inbox value reconstructed from durable
// splices.
type InboxState struct {
	NextTurn []llm.Message `json:"next-turn"`
	NextStep []llm.Message `json:"next-step"`
}

// InboxWireState is the wire-JSON pending Inbox value (the `inbox` Session
// projection's Client view): each message round-trips the session log
// losslessly.
type InboxWireState struct {
	NextTurn []any `json:"next-turn"`
	NextStep []any `json:"next-step"`
}

// InboxProjectionKey is the `inbox` SessionProjectionMap key (registered by
// the loop).
const InboxProjectionKey = "inbox"

// TurnBoundaryProjection is the turn and step positions recorded in a
// Session.
type TurnBoundaryProjection struct {
	// OpenTurnStartSeq is the seq of the open turn's `turn/start`, or nil
	// between turns.
	OpenTurnStartSeq *session.SessionSeq `json:"openTurnStartSeq"`
	// LastStepStartSeq is the seq of the latest `step/start` event, or nil
	// before the first step.
	LastStepStartSeq *session.SessionSeq `json:"lastStepStartSeq"`
	// LastStepBoundary is the latest step boundary and its seq, or nil before
	// the first step boundary.
	LastStepBoundary *StepBoundary `json:"lastStepBoundary"`
	// LastTurn is the turn number of the latest `turn/start`; 0 before the
	// first turn.
	LastTurn int `json:"lastTurn"`
}

// StepBoundary is one `step/start` (`start`) or `step/end` (`end`) position.
type StepBoundary struct {
	Kind string             `json:"kind"`
	Seq  session.SessionSeq `json:"seq"`
}

// ModelSelection is the complete provider, model, and optional reasoning
// effort chosen for one Session's model steps.
type ModelSelection struct {
	// Provider is the registered provider route.
	Provider string `json:"provider"`
	// Model is the provider-owned model id.
	Model string `json:"model"`
	// ReasoningEffort is the adapter-owned effort; "" means provider/default
	// behavior (DSH: absent).
	ReasoningEffort llm.ReasoningEffortID `json:"reasoningEffort,omitempty"`
}

// ModelSelectionProjection is the Client view of the durable
// model-selection fold.
type ModelSelectionProjection struct {
	// LastUsed is the selection used by the latest recorded model request.
	LastUsed *ModelSelection `json:"lastUsed"`
	// Next is the selection the next model step uses; nil while the Agent's
	// initial options supply the route.
	Next *ModelSelection `json:"next"`
}

// Session events this package declares (DSH SessionEventMap).
const (
	// EventInboxSpliced is one normalized mutation of an agent's durable
	// pending-message lists (payload InboxSplicedData).
	EventInboxSpliced = "agent/inbox/spliced"
	// EventModelSelection is the complete model selection that applies from
	// the next model step until a later selection (payload ModelSelection).
	// Log-only: it never enters derived model history.
	EventModelSelection = "model/selection"
)

// InboxSplicedData is the `agent/inbox/spliced` payload.
type InboxSplicedData struct {
	Target       InboxTarget   `json:"target"`
	Start        int           `json:"start"`
	RemovedCount *int          `json:"removedCount,omitempty"`
	Inserted     []llm.Message `json:"inserted"`
	// Outcome is "canceled" for a cancellation; "" when absent.
	Outcome string `json:"outcome,omitempty"`
}

// InboxOutcomeCanceled is the `outcome` of a cancelling splice.
const InboxOutcomeCanceled = "canceled"
