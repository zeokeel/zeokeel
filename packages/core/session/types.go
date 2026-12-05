// Port of DSH packages/core/session/src/types.ts.

package session

import (
	"encoding/json"
	"fmt"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// SessionID identifies one session in the store (and its persistence
// artifacts). DSH `SessionId`.
type SessionID string

// SessionSeq is the sequence number of one existing event in a Session log.
type SessionSeq int

// MaxSafeInteger is JavaScript's Number.MAX_SAFE_INTEGER, the bound DSH
// applies to every sequence, offset and time value.
const MaxSafeInteger = 1<<53 - 1

// NewSessionSeq admits a numeric value as an existing Session event position.
func NewSessionSeq(value int) (SessionSeq, error) {
	if value < 0 || value > MaxSafeInteger {
		return 0, fmt.Errorf("SessionSeq must be a non-negative safe integer, got %d", value)
	}
	return SessionSeq(value), nil
}

// SessionLogOffset is a Session log gap, prefix length, or read offset, which
// may equal the event count.
type SessionLogOffset int

// NewSessionLogOffset admits a numeric value as a Session log offset.
func NewSessionLogOffset(value int) (SessionLogOffset, error) {
	if value < 0 || value > MaxSafeInteger {
		return 0, fmt.Errorf("SessionLogOffset must be a non-negative safe integer, got %d", value)
	}
	return SessionLogOffset(value), nil
}

// SessionSeqCursor is an inclusive Session event watermark, or -1 before any
// event exists.
type SessionSeqCursor = int

// SessionFormatVersion is the current logical Session format version,
// stamped into every newly written SessionHeader (DSH SESSION_FORMAT_VERSION).
// See the DSH doc comment for the compatibility rules: the version is a
// single monotonic integer bumped only when an existing discriminator cannot
// prevent unsafe interpretation.
const SessionFormatVersion = 4

// SessionOrigin is the durable product classification of a Session that is
// not an ordinary top-level Session: "subagent" or "side".
type SessionOrigin string

// Session origins.
const (
	OriginSubagent SessionOrigin = "subagent"
	OriginSide     SessionOrigin = "side"
)

// SessionHeader is immutable validated storage metadata, kept outside the
// conversation event log. JSON member order matches DSH buildSessionHeader.
type SessionHeader struct {
	// Version is the current logical format version (SessionFormatVersion).
	Version int `json:"version"`
	// ID is the session's id.
	ID SessionID `json:"id"`
	// CreatedAt is non-negative safe-integer Unix epoch milliseconds.
	CreatedAt int64 `json:"createdAt"`
	// Cwd is the canonical absolute working directory ("" = absent).
	Cwd string `json:"cwd,omitempty"`
	// ParentSession is the direct creator of a subagent Session or the source
	// of a side conversation ("" = absent).
	ParentSession SessionID `json:"parentSession,omitempty"`
	// IsSeeded reports whether this Session contains a fork-inherited prefix.
	IsSeeded bool `json:"isSeeded"`
	// Origin is the coarse product classification ("" = ordinary Session).
	Origin SessionOrigin `json:"origin,omitempty"`
	// DelegationDepth is absent (nil) for a top-level session.
	DelegationDepth *int `json:"delegationDepth,omitempty"`
	// AgentPreset is the id of the agent preset this session was composed
	// from ("" = absent).
	AgentPreset string `json:"agentPreset,omitempty"`
}

// ToObject returns the header as an order-preserving JSON object in DSH
// field order.
func (h SessionHeader) ToObject() *sf.Object {
	o := sf.NewObject("version", float64(h.Version), "id", string(h.ID), "createdAt", float64(h.CreatedAt))
	if h.Cwd != "" {
		o.Set("cwd", h.Cwd)
	}
	if h.ParentSession != "" {
		o.Set("parentSession", string(h.ParentSession))
	}
	o.Set("isSeeded", h.IsSeeded)
	if h.Origin != "" {
		o.Set("origin", string(h.Origin))
	}
	if h.DelegationDepth != nil {
		o.Set("delegationDepth", float64(*h.DelegationDepth))
	}
	if h.AgentPreset != "" {
		o.Set("agentPreset", h.AgentPreset)
	}
	return o
}

// SessionHeaderMeta holds the caller-supplied storage fields that
// BuildSessionHeader folds into a new SessionHeader.
type SessionHeaderMeta struct {
	Cwd             string
	ParentSession   SessionID
	CreatedAt       *int64
	IsSeeded        bool
	Origin          SessionOrigin
	DelegationDepth *int
	AgentPreset     string
}

// CreateSessionOptions are the options for creating a Session via the store.
type CreateSessionOptions struct {
	// Seed is initial replay or fork history; nil means no seed (an empty
	// non-nil slice counts as a seed).
	Seed []SessionEvent
	// InheritedEventCount is the exact fork-inherited prefix length when
	// Meta.IsSeeded is true; nil means omitted.
	InheritedEventCount *SessionLogOffset
	// Meta is the storage metadata read once before publication.
	Meta *SessionHeaderMeta
}

// SessionSeedEventState is the aliasing state of an adoptable Session seed.
type SessionSeedEventState string

// Seed event states.
const (
	SeedDetached     SessionSeedEventState = "detached"
	SeedSharedFrozen SessionSeedEventState = "shared-frozen"
)

// RestoredSessionOptions are adoptable storage values transferred to
// SessionStore.Prepare without another copy.
type RestoredSessionOptions struct {
	Seed                []SessionEvent
	Meta                SessionHeader
	InheritedEventCount SessionLogOffset
	EventState          SessionSeedEventState
}

// AgentCancelCause says why an active agent driver was cancelled:
// {kind:"user"|"parent"|"disposed"} or {kind:"hook", reason}. A durable
// TurnEndCancelCause may also be {kind:"legacy"}.
type AgentCancelCause struct {
	Kind   string `json:"kind"`
	Reason string `json:"reason,omitempty"`
}

// MarshalJSON writes `reason` only for the hook kind (where it is required).
func (c AgentCancelCause) MarshalJSON() ([]byte, error) {
	if c.Kind == "hook" {
		return json.Marshal(struct {
			Kind   string `json:"kind"`
			Reason string `json:"reason"`
		}{c.Kind, c.Reason})
	}
	return json.Marshal(struct {
		Kind string `json:"kind"`
	}{c.Kind})
}

// TurnEndCancelCause is a durable cancellation cause (AgentCancelCause or legacy).
type TurnEndCancelCause = AgentCancelCause

// Turn-end reason kinds (DSH TurnEndReasonMap; merge-extensible).
const (
	TurnEndCompleted   = "completed"
	TurnEndAborted     = "aborted"
	TurnEndBlocked     = "blocked"
	TurnEndError       = "error"
	TurnEndMaxTokens   = "max-tokens"
	TurnEndInterrupted = "interrupted"
	TurnEndForked      = "forked"
)

// TurnEndReason says why a turn ended: Kind selects the variant; Reason is
// the aborted cause and Error the error failure.
type TurnEndReason struct {
	Kind   string              `json:"kind"`
	Reason *TurnEndCancelCause `json:"reason,omitempty"`
	Error  *llm.LlmFailure     `json:"error,omitempty"`
}

// EpochHeader is logged request state outside derived history: call config,
// adapter defaults and tools.
type EpochHeader struct {
	Config          llm.LlmCallConfig                 `json:"config"`
	AdapterDefaults *llm.LlmCallConfigAdapterDefaults `json:"adapterDefaults,omitempty"`
	Tools           []llm.ToolSchema                  `json:"tools,omitempty"`
}

// RequestContext is registration-bound metadata for one resolved model route
// (`request/context` data).
type RequestContext struct {
	Provider           string `json:"provider"`
	Model              string `json:"model"`
	ContextWindow      *int   `json:"contextWindow,omitempty"`
	SystemPromptUpdate string `json:"systemPromptUpdate,omitempty"`
}

// RequestHeaderReason says why a `request/header` snapshot was appended.
type RequestHeaderReason string

// Request header reasons.
const (
	HeaderInitial RequestHeaderReason = "initial"
	HeaderResume  RequestHeaderReason = "resume"
	HeaderChange  RequestHeaderReason = "change"
	HeaderSeries  RequestHeaderReason = "series"
)

// Core event types (DSH SessionEventMap keys declared by this package).
const (
	EventTurnStart        = "turn/start"
	EventTurnEnd          = "turn/end"
	EventStepStart        = "step/start"
	EventStepEnd          = "step/end"
	EventUserMessage      = "user/message"
	EventDeveloperMessage = "developer/message"
	EventSystemMessage    = "system/message"
	EventAssistantMessage = "assistant/message"
	EventAssistantAttempt = "assistant/attempt"
	EventToolCall         = "tool/call"
	EventToolResult       = "tool/result"
	EventRequestHeader    = "request/header"
	EventRequestContext   = "request/context"
	EventEndSeed          = "session/end-seed"
)

// TurnStartData is the `turn/start` payload.
type TurnStartData struct {
	Turn int `json:"turn"`
}

// TurnEndData is the `turn/end` payload.
type TurnEndData struct {
	Turn   int           `json:"turn"`
	Reason TurnEndReason `json:"reason"`
}

// StepData is the `step/start` and `step/end` payload.
type StepData struct {
	Turn int `json:"turn"`
	Step int `json:"step"`
}

// DeveloperMessageData is the `developer/message` payload. HeaderSeq is
// required exactly when tool additions are present.
type DeveloperMessageData struct {
	Turn      int         `json:"turn"`
	Step      int         `json:"step"`
	Message   llm.Message `json:"message"`
	HeaderSeq *SessionSeq `json:"headerSeq,omitempty"`
}

// SystemMessageData is the `system/message` payload.
type SystemMessageData struct {
	Turn    int         `json:"turn"`
	Step    int         `json:"step"`
	Message llm.Message `json:"message"`
}

// AssistantMessageData is the `assistant/message` payload.
type AssistantMessageData struct {
	Turn        int                         `json:"turn"`
	Step        int                         `json:"step"`
	Message     llm.Message                 `json:"message"`
	Stream      []llm.AssistantStreamRecord `json:"stream"`
	Usage       *llm.TokenUsage             `json:"usage,omitempty"`
	Interrupted bool                        `json:"interrupted,omitempty"`
}

// AssistantAttemptData is the `assistant/attempt` payload.
type AssistantAttemptData struct {
	Turn   int                         `json:"turn"`
	Step   int                         `json:"step"`
	Stream []llm.AssistantStreamRecord `json:"stream"`
}

// ToolCallData is the `tool/call` payload.
type ToolCallData struct {
	Turn      int            `json:"turn"`
	Step      int            `json:"step"`
	CallID    llm.ToolCallID `json:"callId"`
	Name      string         `json:"name"`
	Arguments string         `json:"arguments"`
}

// ToolResultError is the optional failure identity of a `tool/result`.
type ToolResultError struct {
	Name   string `json:"name"`
	Code   string `json:"code"`
	Reason string `json:"reason,omitempty"`
}

// ToolResultData is the `tool/result` payload. Meta is opaque tool-private
// JSON (nil = absent).
type ToolResultData struct {
	Turn    int              `json:"turn"`
	Step    int              `json:"step"`
	Message llm.Message      `json:"message"`
	Error   *ToolResultError `json:"error,omitempty"`
	Meta    json.RawMessage  `json:"meta,omitempty"`
}

// RequestHeaderData is the `request/header` payload.
type RequestHeaderData struct {
	Header       EpochHeader         `json:"header"`
	Reason       RequestHeaderReason `json:"reason"`
	StartsSeries bool                `json:"startsSeries,omitempty"`
}

// EndSeedData is the `session/end-seed` payload.
type EndSeedData struct {
	Inherited bool `json:"inherited,omitempty"`
}

// SurfaceEventTypes are the message-producing event types that may carry a
// SurfaceOp (DSH SurfaceEventType).
var SurfaceEventTypes = []string{EventSystemMessage, EventDeveloperMessage, EventUserMessage, EventAssistantMessage, EventToolResult}

// SurfaceOp says how a session event entered the ordered surface: Append
// (Replace == false) or a positional replacement of StartSeq..EndSeq
// (inclusive).
type SurfaceOp struct {
	Replace  bool
	StartSeq SessionSeq
	EndSeq   SessionSeq
}

// AppendOp is the `'append'` surface operation.
var AppendOp = SurfaceOp{}

// ReplaceOp builds a `{op:'replace', startSeq, endSeq}` operation.
func ReplaceOp(startSeq, endSeq SessionSeq) SurfaceOp {
	return SurfaceOp{Replace: true, StartSeq: startSeq, EndSeq: endSeq}
}

// IsAppend reports the `'append'` operation.
func (o SurfaceOp) IsAppend() bool { return !o.Replace }

// Value returns the JSON form: "append" or {op, startSeq, endSeq}.
func (o SurfaceOp) Value() sf.Value {
	if !o.Replace {
		return "append"
	}
	return sf.NewObject("op", "replace", "startSeq", float64(o.StartSeq), "endSeq", float64(o.EndSeq))
}

// MarshalJSON writes the DSH JSON form.
func (o SurfaceOp) MarshalJSON() ([]byte, error) { return sf.MarshalJS(o.Value()) }

// SurfaceIntent is the surface placement and cited source-event seqs for
// Session.Append, required on message-producing events and forbidden on
// log-only events. A nil SourceEventSeqs means absent.
type SurfaceIntent struct {
	SurfaceOp       SurfaceOp
	SourceEventSeqs []SessionSeq
}

// SessionEventInput is one event proposed for append, without assigned
// sequence or time. Surface is required exactly for surface event types.
type SessionEventInput struct {
	Type    string
	Data    any
	Surface *SurfaceIntent
}

// SessionEvent is one immutable entry in the session log. Data is the
// lossless JSON payload (see the package doc); SurfaceOp and SourceEventSeqs
// exist only on surface events (nil = absent). Events returned by a Session
// are shared: callers must treat them, including Data, as read-only.
type SessionEvent struct {
	Type string
	// Seq is the monotonic sequence number within the session.
	Seq SessionSeq
	// Time is Unix epoch milliseconds.
	Time int64
	Data sf.Value
	// SurfaceOp is how a surface event entered the surface; nil = absent.
	SurfaceOp *SurfaceOp
	// SourceEventSeqs lists earlier events this one derives from; nil = absent.
	SourceEventSeqs []SessionSeq
	// Ignorable marks an event a reader may safely skip when it does not
	// recognize Type.
	Ignorable bool

	// raw is the verbatim envelope an event was decoded from. Re-encoding a
	// decoded event reproduces it byte for byte (member order, and the opaque
	// surface metadata DSH retains on unknown ignorable records).
	raw *sf.Object
}

// DecodeData decodes the event payload into out (a pointer to a Go type with
// JSON tags, an llm.Message, ...).
func (e SessionEvent) DecodeData(out any) error {
	raw, err := sf.MarshalJS(e.Data)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// DecodeData decodes one event payload into a T.
func DecodeData[T any](e SessionEvent) (T, error) {
	var out T
	err := e.DecodeData(&out)
	return out, err
}

// ToObject returns the event envelope as an order-preserving JSON object. A
// decoded event returns its original envelope (shared, read-only); a
// constructed event uses DSH's live member order: type, seq, time, data,
// sourceEventSeqs, surfaceOp, ignorable.
func (e SessionEvent) ToObject() *sf.Object {
	if e.raw != nil {
		return e.raw
	}
	o := sf.NewObject("type", e.Type, "seq", float64(e.Seq), "time", float64(e.Time), "data", e.Data)
	if e.SourceEventSeqs != nil {
		o.Set("sourceEventSeqs", seqValues(e.SourceEventSeqs))
	}
	if e.SurfaceOp != nil {
		o.Set("surfaceOp", e.SurfaceOp.Value())
	}
	if e.Ignorable {
		o.Set("ignorable", true)
	}
	return o
}

// MarshalJSON writes the event exactly as DSH JSON.stringify would.
func (e SessionEvent) MarshalJSON() ([]byte, error) { return sf.MarshalJS(e.ToObject()) }

// UnmarshalJSON reads an event envelope, validating its shape like a seed
// event.
func (e *SessionEvent) UnmarshalJSON(data []byte) error {
	value, err := sf.ParseJSON(data)
	if err != nil {
		return err
	}
	ev, err := EventFromValue(value)
	if err != nil {
		return err
	}
	*e = ev
	return nil
}

func seqValues(seqs []SessionSeq) []sf.Value {
	out := make([]sf.Value, len(seqs))
	for i, s := range seqs {
		out[i] = float64(s)
	}
	return out
}

// PluginRecordType is the event type of an experimental plugin record:
// `plugin:` followed by slash-separated lowercase segments.
type PluginRecordType = string

// PluginRecord is one committed experimental plugin record.
type PluginRecord struct {
	Type PluginRecordType
	Seq  SessionSeq
	Time int64
	// Data is the JSON payload as committed; its owner validates it.
	Data sf.Value
}

// RemoteErrorSessionNotFound is the Remote error code produced by every layer
// that resolves a SessionId; details are {sessionId}.
const RemoteErrorSessionNotFound = "session/not-found"
