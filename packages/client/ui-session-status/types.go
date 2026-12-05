// Port of DSH packages/client/ui-session-status/src/types.ts and src/spec.ts.
//
// Browser-safe Session reading state and Remote requests.

package uisessionstatus

import (
	"bytes"
	"encoding/json"
	"errors"
)

// SessionReadState is the Host-confirmed reading state for one Session; turn
// numbers survive log-format migrations.
type SessionReadState struct {
	SessionID string `json:"sessionId"`
	// CompletedTurn is the latest turn that ended while this Host served the
	// Session; 0 when none did.
	CompletedTurn float64 `json:"completedTurn"`
	// Failed is whether CompletedTurn ended with an execution error.
	Failed       bool    `json:"failed"`
	ReadTurn     float64 `json:"readTurn"`
	ManualUnread bool    `json:"manualUnread"`
}

// SessionReadRecord is the reading fields stored per Session, without the
// map key (DSH src/spec.ts).
type SessionReadRecord struct {
	CompletedTurn float64
	Failed        bool
	ReadTurn      float64
	ManualUnread  bool
}

// SessionReadAction: explicit marks replace the manual reminder; automatic
// acknowledgements only advance the read position. Type is 'unread', 'read'
// or 'acknowledge' (the latter two carry ThroughTurn).
type SessionReadAction struct {
	Type        string  `json:"type"`
	ThroughTurn float64 `json:"throughTurn,omitempty"`
}

var errInvalidAction = errors.New("invalid SessionReadAction")

// UnmarshalJSON is the strict wire codec (`z.strictObject` union).
func (a *SessionReadAction) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return errInvalidAction
	}
	var kind string
	if err := json.Unmarshal(fields["type"], &kind); err != nil {
		return errInvalidAction
	}
	switch kind {
	case "unread":
		if len(fields) != 1 {
			return errInvalidAction
		}
		*a = SessionReadAction{Type: kind}
	case "read", "acknowledge":
		raw, ok := fields["throughTurn"]
		var through float64
		if !ok || len(fields) != 2 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || json.Unmarshal(raw, &through) != nil {
			return errInvalidAction
		}
		*a = SessionReadAction{Type: kind, ThroughTurn: through}
	default:
		return errInvalidAction
	}
	return nil
}

// SessionReadFrame is a reconnect baseline (Type 'baseline', Items) followed
// by complete replacement records (Type 'changed', State).
type SessionReadFrame struct {
	Type  string             `json:"type"`
	Items []SessionReadState `json:"items,omitempty"`
	State *SessionReadState  `json:"state,omitempty"`
}

// MarshalJSON keeps an empty baseline's `items: []`.
func (f SessionReadFrame) MarshalJSON() ([]byte, error) {
	if f.Type == "baseline" {
		items := f.Items
		if items == nil {
			items = []SessionReadState{}
		}
		return json.Marshal(struct {
			Type  string             `json:"type"`
			Items []SessionReadState `json:"items"`
		}{f.Type, items})
	}
	return json.Marshal(struct {
		Type  string            `json:"type"`
		State *SessionReadState `json:"state"`
	}{f.Type, f.State})
}

// Remote error codes (RemoteErrorDetailsMap).
const (
	// CodeNotFound: the requested Session does not exist; details `{ sessionId }`.
	CodeNotFound = "session-status/not-found"
	// CodeUnavailable: reading state could not be updated; details `{}`.
	CodeUnavailable = "session-status/unavailable"
)
