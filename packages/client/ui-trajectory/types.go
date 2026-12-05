// Port of DSH packages/client/ui-trajectory/src/types.ts.
//
// Ephemeral result inspection shared by Trajectory's Host and Client.

package uitrajectory

import (
	"encoding/json"
	"errors"
)

// SessionToolResultRequest is a live-only tool result inspection; never part
// of Session history or projections.
type SessionToolResultRequest struct {
	SessionID string  `json:"sessionId"`
	Seq       float64 `json:"seq"`
}

var errInvalidRequest = errors.New("invalid SessionToolResultRequest")

// UnmarshalJSON is the strict wire codec (`z.strictObject`).
func (r *SessionToolResultRequest) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil || len(fields) != 2 {
		return errInvalidRequest
	}
	var out SessionToolResultRequest
	if json.Unmarshal(fields["sessionId"], &out.SessionID) != nil || json.Unmarshal(fields["seq"], &out.Seq) != nil {
		return errInvalidRequest
	}
	if string(fields["sessionId"]) == "null" || string(fields["seq"]) == "null" {
		return errInvalidRequest
	}
	*r = out
	return nil
}

// SessionToolResultValue: availability distinguishes missing results from
// valid JSON null.
type SessionToolResultValue struct {
	Available bool
	Value     any
}

// MarshalJSON encodes `{ available: false }` or `{ available: true, value }`.
func (v SessionToolResultValue) MarshalJSON() ([]byte, error) {
	if !v.Available {
		return []byte(`{"available":false}`), nil
	}
	return json.Marshal(struct {
		Available bool `json:"available"`
		Value     any  `json:"value"`
	}{true, v.Value})
}
