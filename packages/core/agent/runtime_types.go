// Port of DSH packages/core/agent/src/runtime-types.ts.
//
// Public agent types and live-runtime events. Durable transcript facts and
// turn/step boundaries remain `@deepseek-ai/dsh-session` events. Each event
// payload carries its Agent subject; dispatch goes through AgentEvents (the
// fused scope-carrier dispatcher, dispatch.go) and listeners register with
// the On* helpers below, which apply the dsh-scope filter.

package agent

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// AgentOptions are merge-extensible agent options. Route fields act as live
// accessors (the Agent exposes a pointer) until the Session records a
// selection or request; step preparation captures their value. Persona
// belongs to system-prompt sections.
type AgentOptions struct {
	// Provider is the provider route (must have a registered adapter at call
	// time); "" = absent.
	Provider string `json:"provider,omitempty"`
	// Model is the model id interpreted by the selected provider adapter.
	Model string `json:"model,omitempty"`
	// ReasoningEffort is the adapter-owned reasoning effort for the selected
	// route; "" = absent.
	ReasoningEffort llm.ReasoningEffortID `json:"reasoningEffort,omitempty"`
	// MaxTokens is the maximum output tokens for each conversation-model
	// request; nil = absent.
	MaxTokens *int `json:"maxTokens,omitempty"`
	// SubagentDepth is the delegation depth: zero (absent) for a top-level
	// agent and parent depth + 1 for a child. DSH declares it by module
	// augmentation from `@deepseek-ai/dsh-subagent`; Go has no declaration
	// merging, so the field lives here (the only writer is the subagent
	// manager; the persisted Session header `delegationDepth` stays the
	// authoritative monotone floor).
	SubagentDepth *int `json:"subagentDepth,omitempty"`
}

// CancelOptions are the options for Agent.Cancel.
type CancelOptions struct {
	// KeepInbox preserves queued and steering inbox items instead of
	// discarding them. The active turn is still aborted, but un-started and
	// pending work survives for a later turn and no canceled inbox splice is
	// logged.
	KeepInbox bool
}

// Model is agent-owned access to the model choice for future steps.
type Model interface {
	// Current resolves the choice for the next step to begin preparation.
	// Recorded choices take precedence over the last request and then the
	// Agent's live options. It returns a detached choice, or nil when no
	// source names both provider and model.
	Current() *ModelSelection
	// Select replaces the next step's complete selection. An omitted effort
	// follows adapter defaults. An equal recorded choice is a no-op; an
	// options-only fallback is always recorded. Callers own model
	// availability and capability validation.
	Select(selection ModelSelection) error
}

// Inbox is agent-owned access to pending work; concrete storage belongs to
// the driver.
type Inbox interface {
	// NextTurn are prompts awaiting individual turns.
	NextTurn() []llm.Message
	// NextStep is input awaiting the next step boundary.
	NextStep() []llm.Message
	// Clear durably cancels all pending input, clearing next-step before
	// next-turn.
	Clear() error
	// Append appends one message to a pending list.
	Append(target InboxTarget, message llm.Message) error
	// Prepend prepends one message to a pending list.
	Prepend(target InboxTarget, message llm.Message) error
	// Replace replaces one pending message in place; false when it is no
	// longer pending.
	Replace(messageID llm.MessageID, newMessage llm.Message) (bool, error)
	// Remove removes one pending message; false when it is no longer pending.
	Remove(messageID llm.MessageID) (bool, error)
	// Splice applies standard splice semantics, durably records the
	// normalized result, and returns the removed messages.
	Splice(target InboxTarget, start, deleteCount int, inserted []llm.Message) ([]llm.Message, error)
}

// AgentStatus is an agent's lifecycle state, emitted on every transition as
// `agent/status`: `idle` means no driver is active; `running` begins when
// waking input starts cancellable pre-step processing and lasts while the
// driver drains, closes, or checkpoints turns.
type AgentStatus string

// Agent statuses.
const (
	StatusIdle    AgentStatus = "idle"
	StatusRunning AgentStatus = "running"
)

// PreStepDecision is whether and with which messages the loop enters a
// proposed step: Kind `reject`, or `enter` with Messages.
type PreStepDecision struct {
	Kind     string
	Messages []llm.Message
	// StartsRequestSeries starts a distinct model-message series before this
	// step's admitted messages (DSH `startsRequestSeries?: true`).
	StartsRequestSeries bool
}

// Pre-step decision kinds.
const (
	DecisionReject = "reject"
	DecisionEnter  = "enter"
)

// RequestErrorAction is the action returned by a listener that owns
// model-request recovery: {kind: 'retry'}, or nil (DSH `undefined`) to leave
// the failure terminal.
type RequestErrorAction struct {
	Kind string `json:"kind"`
}

// RequestErrorRetry is the `retry` action kind.
const RequestErrorRetry = "retry"

// SessionStartSource is why a session lifecycle began; seeded creates are
// `startup`, while persisted loads are `resume`.
type SessionStartSource string

// Session start sources.
const (
	SourceStartup SessionStartSource = "startup"
	SourceResume  SessionStartSource = "resume"
	SourceClear   SessionStartSource = "clear"
	SourceCompact SessionStartSource = "compact"
)

// AssistantStreamFrame is one process-local live assistant streaming
// publication, discriminated by Type (`start`, `chunk`, `end`).
type AssistantStreamFrame struct {
	Type      string            `json:"type"`
	AttemptID llm.LlmAttemptID  `json:"attemptId"`
	Revision  int               `json:"revision"`
	Turn      int               `json:"turn,omitempty"`
	Step      int               `json:"step,omitempty"`
	Index     int               `json:"index,omitempty"`
	Time      int64             `json:"time,omitempty"`
	Chunk     *llm.StreamChunk  `json:"chunk,omitempty"`
	Outcome   *AssistantOutcome `json:"outcome,omitempty"`
}

// Assistant stream frame types.
const (
	FrameStart = "start"
	FrameChunk = "chunk"
	FrameEnd   = "end"
)

// AssistantOutcome is an `end` frame's outcome: `committed` (with the
// durable EventType and Seq) or `abandoned`.
type AssistantOutcome struct {
	Kind      string             `json:"kind"`
	EventType string             `json:"eventType,omitempty"`
	Seq       session.SessionSeq `json:"seq,omitempty"`
}

// Agent events (DSH `declare module '@deepseek-ai/cordis' { interface Events }`).
// Every dispatch is scope-filtered (`@deepseek-ai/dsh-scope`): agent-scoped
// listeners receive only their agent.
const (
	// EventCreated (serial): an entered agent is ready for per-agent
	// initialization after factory setup. Listeners run in order and are
	// awaited; an error fails creation and skips later listeners.
	EventCreated = "agent/created"
	// EventDisposed (emit): an agent left the registry.
	EventDisposed = "agent/disposed"
	// EventStatus (emit): agent status changed (`idle` ⇄ `running`).
	EventStatus = "agent/status"
	// EventInboxInserted (emit): one message entered the live inbox.
	EventInboxInserted = "agent/inbox/inserted"
	// EventInboxClaimed (emit): one message left the inbox inside its open turn.
	EventInboxClaimed = "agent/inbox/claimed"
	// EventInboxDiscarded (emit): one message was discarded from the live inbox.
	EventInboxDiscarded = "agent/inbox/discarded"
	// EventPreStep (waterfall): reject a proposed step or replace the
	// messages that enter it.
	EventPreStep = "agent/pre-step"
	// EventRequest (waterfall, deprecated): replace the frozen call
	// configuration.
	EventRequest = "agent/request"
	// EventRequestError (waterfall): handle one failed model-request attempt.
	EventRequestError = "agent/request-error"
	// EventAssistantStream (emit): process-local assistant-stream publication.
	EventAssistantStream = "agent/assistant-stream"
	// EventTurnStopping (serial): the turn is about to close.
	EventTurnStopping = "agent/turn-stopping"
	// EventError (emit): a step or turn errored.
	EventError = "agent/error"
)

// AgentSubjectPayload is an event payload whose subject is an Agent (DSH
// AgentSubjectEvent): the fused dispatcher injects the subject through
// WithAgent, so the scope key and the payload's agent cannot diverge.
// Packages declaring further agent-subject events implement it on their
// payload types.
type AgentSubjectPayload interface {
	// WithAgent returns a copy of the payload carrying agent as its subject.
	WithAgent(agent Agent) AgentSubjectPayload
}

// CreatedPayload is the `agent/created` payload. The factory initialization
// cancellation signal, when provided, is the listener's context.
type CreatedPayload struct {
	Agent  Agent
	Source SessionStartSource
}

// WithAgent implements AgentSubjectPayload.
func (p CreatedPayload) WithAgent(agent Agent) AgentSubjectPayload { p.Agent = agent; return p }

// DisposedPayload is the `agent/disposed` payload.
type DisposedPayload struct{ Agent Agent }

// WithAgent implements AgentSubjectPayload.
func (p DisposedPayload) WithAgent(agent Agent) AgentSubjectPayload { p.Agent = agent; return p }

// StatusPayload is the `agent/status` payload.
type StatusPayload struct {
	Agent Agent
	// Status is the status just entered.
	Status AgentStatus
}

// WithAgent implements AgentSubjectPayload.
func (p StatusPayload) WithAgent(agent Agent) AgentSubjectPayload { p.Agent = agent; return p }

// InboxInsertedPayload is the `agent/inbox/inserted` payload.
type InboxInsertedPayload struct {
	Agent   Agent
	Message llm.Message
}

// WithAgent implements AgentSubjectPayload.
func (p InboxInsertedPayload) WithAgent(agent Agent) AgentSubjectPayload { p.Agent = agent; return p }

// InboxClaimedPayload is the `agent/inbox/claimed` payload.
type InboxClaimedPayload struct {
	Agent   Agent
	Message llm.Message
	Turn    int
}

// WithAgent implements AgentSubjectPayload.
func (p InboxClaimedPayload) WithAgent(agent Agent) AgentSubjectPayload { p.Agent = agent; return p }

// InboxDiscardedPayload is the `agent/inbox/discarded` payload.
type InboxDiscardedPayload struct {
	Agent   Agent
	Message llm.Message
}

// WithAgent implements AgentSubjectPayload.
func (p InboxDiscardedPayload) WithAgent(agent Agent) AgentSubjectPayload { p.Agent = agent; return p }

// PreStepPayload is the `agent/pre-step` payload. The current turn's
// cancellation signal is the listener's context.
type PreStepPayload struct {
	Agent Agent
	// Messages were removed from the inbox for this step.
	Messages []llm.Message
	Turn     int
	Step     int
	// ModelSelection is the captured step selection, retained across retries.
	ModelSelection ModelSelection
}

// WithAgent implements AgentSubjectPayload.
func (p PreStepPayload) WithAgent(agent Agent) AgentSubjectPayload { p.Agent = agent; return p }

// RequestPayload is the deprecated `agent/request` payload. The turn's
// signal is the listener's context.
type RequestPayload struct {
	Agent Agent
	Turn  int
	Step  int
}

// WithAgent implements AgentSubjectPayload.
func (p RequestPayload) WithAgent(agent Agent) AgentSubjectPayload { p.Agent = agent; return p }

// RequestErrorPayload is the `agent/request-error` payload. The turn's
// signal is the listener's context.
type RequestErrorPayload struct {
	Agent    Agent
	Turn     int
	Step     int
	Provider string
	Failure  llm.LlmFailure
	// RetryPolicy is the policy of the adapter registration that served the
	// failed request; nil when unknown.
	RetryPolicy *llm.ResolvedRetryPolicy
}

// WithAgent implements AgentSubjectPayload.
func (p RequestErrorPayload) WithAgent(agent Agent) AgentSubjectPayload { p.Agent = agent; return p }

// AssistantStreamPayload is the `agent/assistant-stream` payload.
type AssistantStreamPayload struct {
	Agent Agent
	Frame AssistantStreamFrame
}

// WithAgent implements AgentSubjectPayload.
func (p AssistantStreamPayload) WithAgent(agent Agent) AgentSubjectPayload { p.Agent = agent; return p }

// TurnStoppingPayload is the `agent/turn-stopping` payload. The turn's
// signal is the listener's context.
type TurnStoppingPayload struct {
	Agent Agent
	Turn  int
}

// WithAgent implements AgentSubjectPayload.
func (p TurnStoppingPayload) WithAgent(agent Agent) AgentSubjectPayload { p.Agent = agent; return p }

// ErrorPayload is the `agent/error` payload.
type ErrorPayload struct {
	Agent Agent
	Turn  int
	Step  int
	// Error is the failure, verbatim.
	Error error
}

// WithAgent implements AgentSubjectPayload.
func (p ErrorPayload) WithAgent(agent Agent) AgentSubjectPayload { p.Agent = agent; return p }

// --- typed listener registration (scope-filtered) ---

// OnCreated registers a serial `agent/created` listener; an error fails
// creation and skips later listeners.
func OnCreated(ctx cordis.Context, listener func(c context.Context, payload CreatedPayload) error) (*cordis.Disposer, error) {
	return OnSerial(ctx, EventCreated, listener)
}

// OnDisposed registers an `agent/disposed` listener; failures are contained.
func OnDisposed(ctx cordis.Context, listener func(payload DisposedPayload) error) (*cordis.Disposer, error) {
	return OnEmit(ctx, EventDisposed, listener)
}

// OnStatus registers an `agent/status` listener.
func OnStatus(ctx cordis.Context, listener func(payload StatusPayload) error) (*cordis.Disposer, error) {
	return OnEmit(ctx, EventStatus, listener)
}

// OnInboxInserted registers an `agent/inbox/inserted` listener.
func OnInboxInserted(ctx cordis.Context, listener func(payload InboxInsertedPayload) error) (*cordis.Disposer, error) {
	return OnEmit(ctx, EventInboxInserted, listener)
}

// OnInboxClaimed registers an `agent/inbox/claimed` listener.
func OnInboxClaimed(ctx cordis.Context, listener func(payload InboxClaimedPayload) error) (*cordis.Disposer, error) {
	return OnEmit(ctx, EventInboxClaimed, listener)
}

// OnInboxDiscarded registers an `agent/inbox/discarded` listener.
func OnInboxDiscarded(ctx cordis.Context, listener func(payload InboxDiscardedPayload) error) (*cordis.Disposer, error) {
	return OnEmit(ctx, EventInboxDiscarded, listener)
}

// OnPreStep registers an `agent/pre-step` waterfall middleware. Calling
// next preserves the current messages; c is the turn's signal.
func OnPreStep(ctx cordis.Context, listener func(c context.Context, payload PreStepPayload, next func() (PreStepDecision, error)) (PreStepDecision, error)) (*cordis.Disposer, error) {
	return OnWaterfall(ctx, EventPreStep, listener)
}

// OnPreStepPrepend registers an `agent/pre-step` middleware ahead of the
// existing ones (DSH `{ prepend: true }`).
func OnPreStepPrepend(ctx cordis.Context, listener func(c context.Context, payload PreStepPayload, next func() (PreStepDecision, error)) (PreStepDecision, error)) (*cordis.Disposer, error) {
	return OnWaterfallWithOptions(ctx, EventPreStep, cordis.EventOptions{Prepend: true}, listener)
}

// OnRequest registers a deprecated `agent/request` waterfall middleware.
func OnRequest(ctx cordis.Context, listener func(c context.Context, payload RequestPayload, next func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error)) (*cordis.Disposer, error) {
	return OnWaterfall(ctx, EventRequest, listener)
}

// OnRequestError registers an `agent/request-error` waterfall middleware.
// Return a retry action without calling next to own recovery.
func OnRequestError(ctx cordis.Context, listener func(c context.Context, payload RequestErrorPayload, next func() (*RequestErrorAction, error)) (*RequestErrorAction, error)) (*cordis.Disposer, error) {
	return OnWaterfall(ctx, EventRequestError, listener)
}

// OnAssistantStream registers an `agent/assistant-stream` listener.
func OnAssistantStream(ctx cordis.Context, listener func(payload AssistantStreamPayload) error) (*cordis.Disposer, error) {
	return OnEmit(ctx, EventAssistantStream, listener)
}

// OnTurnStopping registers a serial `agent/turn-stopping` listener.
func OnTurnStopping(ctx cordis.Context, listener func(c context.Context, payload TurnStoppingPayload) error) (*cordis.Disposer, error) {
	return OnSerial(ctx, EventTurnStopping, listener)
}

// OnError registers an `agent/error` listener.
func OnError(ctx cordis.Context, listener func(payload ErrorPayload) error) (*cordis.Disposer, error) {
	return OnEmit(ctx, EventError, listener)
}
