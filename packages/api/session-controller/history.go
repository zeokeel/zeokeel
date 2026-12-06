// Port of DSH packages/api/session-controller/src/history.ts and the wire
// vocabulary of src/types.ts the history, state and follow surface carries:
// Session-address validation, message-aligned pagination, and the journal
// entry shapes.

package sessioncontroller

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// DefaultMaxMessages is the message budget applied when a history request
// omits `maxMessages`.
const DefaultMaxMessages = 50

// Address kinds (`SessionAddress['kind']`).
const (
	AddressSession  = "session"
	AddressSubagent = "subagent"
)

// Subagent address modes.
const (
	SubagentModeUnknown     = "unknown"
	SubagentModeOneShot     = "one-shot"
	SubagentModeContinuable = "continuable"
)

// SessionAddress is a durable identity selecting an ordinary Session or one
// direct subagent child (DSH `SessionAddress`).
type SessionAddress struct {
	// Kind is `session` or `subagent`.
	Kind string `json:"kind"`
	// SessionID is the ordinary Session identity (kind `session`).
	SessionID session.SessionID `json:"sessionId,omitempty"`
	// ParentSessionID is the subagent's durable parent (kind `subagent`).
	ParentSessionID session.SessionID `json:"parentSessionId,omitempty"`
	// ChildSessionID is the subagent child identity (kind `subagent`).
	ChildSessionID session.SessionID `json:"childSessionId,omitempty"`
	// Mode is the subagent delivery mode (kind `subagent`).
	Mode string `json:"mode,omitempty"`
}

// AddressID selects the Session whose log an address names.
func AddressID(address SessionAddress) session.SessionID {
	if address.Kind == AddressSession {
		return address.SessionID
	}
	return address.ChildSessionID
}

// TurnWindow is the optional turn-boundary stop rule of a history window.
type TurnWindow struct {
	// MinMessages is the minimum append-origin user/assistant messages.
	MinMessages int `json:"minMessages"`
	// MinTurns is the minimum Turn starts crossed, including the partial
	// Turn at beforeSeq.
	MinTurns int `json:"minTurns"`
}

// SessionPageRequest is one message-aligned backwards-history request.
type SessionPageRequest struct {
	Address     SessionAddress `json:"address"`
	ThroughSeq  *int           `json:"throughSeq,omitempty"`
	BeforeSeq   *int           `json:"beforeSeq,omitempty"`
	MaxMessages *int           `json:"maxMessages,omitempty"`
	TurnWindow  *TurnWindow    `json:"turnWindow,omitempty"`
}

// SessionFollowRequest is one live event request for a durable address.
type SessionFollowRequest struct {
	Address         SessionAddress `json:"address"`
	MaxMessages     *int           `json:"maxMessages,omitempty"`
	TurnWindow      *TurnWindow    `json:"turnWindow,omitempty"`
	Activate        bool           `json:"activate,omitempty"`
	AssistantStream bool           `json:"assistantStream,omitempty"`
}

// SessionObserveEventRequest is an address for a passive event
// subscription.
type SessionObserveEventRequest struct {
	Address SessionAddress `json:"address"`
}

// SessionProjectionsRequest is one non-activating projection read.
type SessionProjectionsRequest struct {
	SessionID session.SessionID `json:"sessionId"`
}

// SessionEventEntry is one raw Session event in the Remote journal.
type SessionEventEntry struct {
	// Type is always `event`.
	Type string `json:"type"`
	// Event is the committed Session event envelope.
	Event session.SessionEvent `json:"event"`
}

// SessionEventsPage is one contiguous backwards page of a Session log with its
// inclusive cut.
type SessionEventsPage struct {
	Cursor  int                 `json:"cursor"`
	Records []SessionEventEntry `json:"records"`
	HasMore bool                `json:"hasMore"`
}

// SessionFollowSnapshot is the opening frame of a follow stream.
type SessionFollowSnapshot struct {
	// Type is always `snapshot`.
	Type string `json:"type"`
	// Header is the observed logical Session metadata.
	Header session.SessionHeader `json:"header"`
	// Cursor is the inclusive cut the opening covered.
	Cursor int `json:"cursor"`
	// Records are the page's event entries.
	Records []SessionEventEntry `json:"records"`
	// HasMore reports whether older records remain.
	HasMore bool `json:"hasMore"`
	// Projections is the exact projection baseline.
	Projections SessionProjectionBaseline `json:"projections"`
	// AssistantStream is the process-local assistant baseline when requested.
	AssistantStream *SessionAssistantStreamBaseline `json:"assistantStream,omitempty"`
}

// SessionProjectionValuesWire is the `sequenced` projection baseline result.
type SessionProjectionsSequenced struct {
	Kind    string                  `json:"kind"`
	AsOfSeq int                     `json:"asOfSeq"`
	Values  SessionProjectionValues `json:"values"`
}

// SessionProjectionsMigration is the sequence-free cache hints result.
type SessionProjectionsMigration struct {
	Kind   string                  `json:"kind"`
	Values SessionProjectionValues `json:"values"`
}

// validateHistoryWindow rejects an invalid message budget or turn window.
func validateHistoryWindow(request SessionPageRequest) error {
	if request.MaxMessages != nil && *request.MaxMessages <= 0 {
		return gateway.NewRemoteError("gateway/bad-request", "maxMessages must be a positive safe integer", map[string]any{})
	}
	if window := request.TurnWindow; window != nil {
		limit := DefaultMaxMessages
		if request.MaxMessages != nil {
			limit = *request.MaxMessages
		}
		if window.MinMessages <= 0 || window.MinMessages > limit {
			return gateway.NewRemoteError("gateway/bad-request",
				"turnWindow.minMessages must be a positive safe integer no greater than maxMessages", map[string]any{})
		}
		if window.MinTurns <= 0 {
			return gateway.NewRemoteError("gateway/bad-request",
				"turnWindow.minTurns must be a positive safe integer", map[string]any{})
		}
	}
	return nil
}

// ValidateAddress applies the `address` arm of the descriptor's discriminated
// union: `kind` is `session` or `subagent`, and the subagent arm's `mode`, when
// present, is one of its three values.
//
// Without this gate a misspelt `kind` travelled to the projection cache and
// failed as `cannot encode an empty path segment` under `gateway/internal` —
// a server fault reported for bad client input.
func ValidateAddress(address SessionAddress) error {
	switch address.Kind {
	case AddressSession, AddressSubagent:
	default:
		if address.Kind == "" {
			return gateway.NewRemoteError("gateway/bad-request", "address.kind is required", map[string]any{})
		}
		return gateway.NewRemoteError("gateway/bad-request",
			fmt.Sprintf("address.kind %q is not %q or %q", address.Kind, AddressSession, AddressSubagent),
			map[string]any{"kind": address.Kind})
	}
	if address.Kind == AddressSubagent && address.Mode != "" {
		switch address.Mode {
		case SubagentModeUnknown, SubagentModeOneShot, SubagentModeContinuable:
		default:
			return gateway.NewRemoteError("gateway/bad-request",
				fmt.Sprintf("address.mode %q is not %q, %q or %q",
					address.Mode, SubagentModeUnknown, SubagentModeOneShot, SubagentModeContinuable),
				map[string]any{"mode": address.Mode})
		}
	}
	return nil
}

// resolveHistoryRequest validates and resolves the history page window.
func resolveHistoryRequest(request SessionPageRequest) (SessionPageRequest, int, error) {
	if err := ValidateAddress(request.Address); err != nil {
		return request, 0, err
	}
	if request.ThroughSeq != nil && *request.ThroughSeq < -1 {
		return request, 0, gateway.NewRemoteError("gateway/bad-request",
			"throughSeq must be an integer greater than or equal to -1", map[string]any{})
	}
	if request.BeforeSeq != nil && *request.BeforeSeq < 0 {
		return request, 0, gateway.NewRemoteError("gateway/bad-request",
			"beforeSeq must be a non-negative safe integer", map[string]any{})
	}
	if err := validateHistoryWindow(request); err != nil {
		return request, 0, err
	}
	maxMessages := DefaultMaxMessages
	if request.MaxMessages != nil {
		maxMessages = *request.MaxMessages
	}
	return request, maxMessages, nil
}

// validateAddress rejects an address that does not match the observed
// Session.
func validateAddress(
	address SessionAddress,
	header session.SessionHeader,
	inheritedEventCount session.SessionLogOffset,
	projections *sp.ProjectionSnapshot,
) error {
	if address.Kind == AddressSession {
		if header.Origin == session.OriginSubagent {
			return gateway.NewRemoteError("session/agent-busy",
				"subagent Sessions require their durable parent address",
				map[string]any{"reason": "use subagent delivery for this child session"})
		}
		return nil
	}
	if header.Origin != session.OriginSubagent || header.ParentSession != address.ParentSessionID {
		return gateway.NewRemoteError("subagent/unauthorized", "subagent does not belong to the supplied parent",
			map[string]any{"childSessionId": string(address.ChildSessionID)})
	}
	// The registered `subagent` unit always writes its key, using `null` for
	// the no-value state; a missing key is DSH `undefined`. The two are
	// different answers: `null` is a corrupt descriptor, `undefined` is a
	// descriptor whose unit (or projection baseline) is unavailable.
	var identity any
	present := false
	if projections != nil {
		identity, present = projections.Values["subagent"]
	}
	if present && identity == nil {
		return gateway.NewRemoteError("subagent/catalog-diagnostic", "subagent descriptor is corrupt",
			map[string]any{
				"parentSessionId": string(address.ParentSessionID),
				"childSessionId":  string(address.ChildSessionID),
				"reason":          "corrupt",
			})
	}
	mode, seq, ok := subagentDescriptor(identity)
	if !ok || seq < inheritedEventCount {
		return gateway.NewRemoteError("subagent/catalog-diagnostic", "subagent descriptor is unavailable",
			map[string]any{
				"parentSessionId": string(address.ParentSessionID),
				"childSessionId":  string(address.ChildSessionID),
				"reason":          "unsupported",
			})
	}
	if address.Mode != SubagentModeUnknown && mode != address.Mode {
		return gateway.NewRemoteError("subagent/unauthorized", "subagent mode does not match the supplied address",
			map[string]any{"childSessionId": string(address.ChildSessionID)})
	}
	return nil
}

// subagentDescriptor reads a `subagent` projection value's mode and seq.
func subagentDescriptor(value any) (string, session.SessionLogOffset, bool) {
	switch typed := value.(type) {
	case map[string]any:
		mode, _ := typed["mode"].(string)
		seq, ok := typed["seq"].(float64)
		if !ok {
			return "", 0, false
		}
		return mode, session.SessionLogOffset(seq), true
	}
	// The projection registry projects a typed identity value (DSH reads
	// `descriptor.mode`/`descriptor.seq` off the projected object), so read the
	// same members through their JSON form.
	if encoded, err := json.Marshal(value); err == nil {
		var row struct {
			Mode string  `json:"mode"`
			Seq  float64 `json:"seq"`
		}
		if err := json.Unmarshal(encoded, &row); err == nil && row.Mode != "" {
			return row.Mode, session.SessionLogOffset(row.Seq), true
		}
	}
	return "", 0, false
}

// rejectNotFound rejects a missing Session using its address-specific error.
func rejectNotFound(address SessionAddress) error {
	if address.Kind == AddressSession {
		return gateway.NewRemoteError("session/not-found",
			fmt.Sprintf("session %q not found", address.SessionID),
			map[string]any{"sessionId": string(address.SessionID)})
	}
	return gateway.NewRemoteError("subagent/not-found", "subagent is unavailable", map[string]any{
		"parentSessionId": string(address.ParentSessionID),
		"childSessionId":  string(address.ChildSessionID),
	})
}

// messageTypes are the surface event types a page counts.
func isMessageType(eventType string) bool {
	return eventType == session.EventUserMessage || eventType == session.EventAssistantMessage
}

// paginate cuts one message-aligned backwards page from a contiguous event
// prefix.
func paginate(
	events []session.SessionEvent,
	beforeSeq *session.SessionLogOffset,
	maxMessages int,
	throughSeq int,
	turnWindow *TurnWindow,
) ([]session.SessionEvent, bool) {
	end := throughSeq + 1
	if beforeSeq != nil && int(*beforeSeq) < end {
		end = int(*beforeSeq)
	}
	count := 0
	turns := 0
	cut := 0
	for index := end - 1; index >= 0; index-- {
		event := events[index]
		if turnWindow != nil && event.Type == session.EventTurnStart {
			turns++
			if count >= turnWindow.MinMessages && turns >= turnWindow.MinTurns {
				cut = index
				break
			}
		}
		if !isMessageType(event.Type) || !session.IsAppendSurfaceEvent(event) {
			continue
		}
		count++
		groupStart := int(event.Seq)
		for _, source := range event.SourceEventSeqs {
			if int(source) < groupStart {
				groupStart = int(source)
			}
		}
		if count >= maxMessages {
			cut = groupStart
			break
		}
	}
	if cut > len(events) {
		cut = len(events)
	}
	return events[cut:end], cut > 0
}

// entryFor converts a committed event to its wire entry.
func entryFor(event session.SessionEvent) SessionEventEntry {
	return SessionEventEntry{Type: "event", Event: event}
}

// pageRecords converts the page events to their wire records.
func pageRecords(events []session.SessionEvent) []SessionEventEntry {
	records := make([]SessionEventEntry, len(events))
	for i, event := range events {
		records[i] = entryFor(event)
	}
	return records
}

// sourceRPCID reads a user or retry message source's `rpcId`.
func sourceRPCID(source llmSource) string {
	return source.RPCID
}

// llmSource is the subset of a message source the history and state surface
// reads.
type llmSource struct {
	Kind  string `json:"kind"`
	RPCID string `json:"rpcId"`
}

var _ = json.Marshal

// SessionEventFrame is one entry of the passive event stream: readiness, or
// one journal entry.
type SessionEventFrame struct {
	// Type is `ready` or `event`.
	Type string
	// Entry is the journal entry of an `event` frame.
	Entry *SessionEventEntry
}

// MarshalJSON writes `{type:"ready"}` or the event entry's own members.
func (f SessionEventFrame) MarshalJSON() ([]byte, error) {
	if f.Entry != nil && f.Type == "event" {
		return marshalJSValue(*f.Entry)
	}
	return marshalJSValue(struct {
		Type string `json:"type"`
	}{f.Type})
}

// SessionProjectionChangeFrame is one projection change set caused by a
// committed event of the observed Session.
type SessionProjectionChangeFrame struct {
	// Type is always `projection`.
	Type string `json:"type"`
	// Seq is the seq of the committed event that caused every listed change.
	Seq int `json:"seq"`
	// Changes are one entry per changed client-visible key, in registration
	// order.
	Changes []SessionProjectionUpdateChange `json:"changes"`
}

// SessionProjectionFrame is one frame of the passive projection stream:
// readiness or one change frame.
type SessionProjectionFrame struct {
	// Type is `ready` or `projection`.
	Type string
	// Seq is the committed event seq of a `projection` frame.
	Seq int
	// Changes are the changed keys of a `projection` frame.
	Changes []SessionProjectionUpdateChange
}

// MarshalJSON writes `{type:"ready"}` or `{type:"projection",seq,changes}`.
func (f SessionProjectionFrame) MarshalJSON() ([]byte, error) {
	if f.Type == "projection" {
		return marshalJSValue(SessionProjectionChangeFrame{
			Type: f.Type, Seq: f.Seq, Changes: f.Changes,
		})
	}
	return marshalJSValue(struct {
		Type string `json:"type"`
	}{f.Type})
}

// SessionWaitOutput is the bounded assistant output of one wait: assistant
// messages after afterSeq through the stopping state's cursor, newest first.
type SessionWaitOutput struct {
	Records   []SessionEventEntry `json:"records"`
	Truncated bool                `json:"truncated"`
}

// errorsAs is errors.As without importing errors into every port file.
func errorsAs(err error, target any) bool { return errors.As(err, target) }
