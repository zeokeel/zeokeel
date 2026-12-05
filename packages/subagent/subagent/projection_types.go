// Port of DSH packages/subagent/subagent/src/projection-types.ts.
//
// Pure client-safe subagent projection vocabulary.

package subagent

import (
	"encoding/json"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

// CatalogEntry is one current direct-child discovery row materialized from
// parent facts (DSH `SubagentCatalogEntry`). Label is optional on one-shot and
// external children; Name is absent on historical entries.
type CatalogEntry struct {
	// ID is the durable child session id.
	ID session.SessionID
	// CreatedAt is the child's creation time (Unix epoch milliseconds).
	CreatedAt int64
	// Mode is `one-shot`, `continuable`, `external`, or `unknown`.
	Mode string
	// Label is the durable creation label ("" = absent).
	Label string
	// Name is the child's name, unique among its parent's children ("" =
	// absent).
	Name string
}

// catalogEntryWire is CatalogEntry's client view payload in DSH's member
// order: the mode-discriminated descriptor fields first, then the identity.
type catalogEntryWire struct {
	Mode      string `json:"mode"`
	Label     string `json:"label,omitempty"`
	ID        string `json:"id"`
	CreatedAt int64  `json:"createdAt"`
	Name      string `json:"name,omitempty"`
}

// MarshalJSON writes one catalog view row in DSH's literal member order.
func (e CatalogEntry) MarshalJSON() ([]byte, error) {
	return json.Marshal(catalogEntryWire{Mode: e.Mode, Label: e.Label, ID: string(e.ID), CreatedAt: e.CreatedAt, Name: e.Name})
}

// UnmarshalJSON reads one catalog view row.
func (e *CatalogEntry) UnmarshalJSON(data []byte) error {
	var wire catalogEntryWire
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*e = CatalogEntry{ID: session.SessionID(wire.ID), CreatedAt: wire.CreatedAt, Mode: wire.Mode, Label: wire.Label, Name: wire.Name}
	return nil
}

// TimingProjection is the durable active-turn timing for one
// descriptor-backed child session (DSH `SubagentTimingProjection`).
type TimingProjection struct {
	// SettledMs is the milliseconds accumulated across completed turns after
	// the child's own descriptor.
	SettledMs int64 `json:"settledMs"`
	// Active is the currently open turn's bounds (nil = none).
	Active *TimingInterval `json:"active,omitempty"`
	// LastTurnCompleted reports whether the latest closed turn after the
	// child's own descriptor completed normally; nil = no closed turn.
	LastTurnCompleted *bool `json:"lastTurnCompleted,omitempty"`
}

// TimingInterval is one active turn interval's same-cut bounds.
type TimingInterval struct {
	// Since is the start of the open turn.
	Since int64 `json:"since"`
	// Through is the latest event time folded into this projection cut.
	Through int64 `json:"through"`
}

// IdentityProjection is the durable identity of one descriptor-backed
// subagent session: lifecycle mode plus creation label, folded last-wins from
// `subagent/descriptor` events. Label is "" for a one-shot child without one.
type IdentityProjection struct {
	// Mode is `one-shot` or `continuable`.
	Mode string `json:"mode"`
	// Label is the durable creation label.
	Label string `json:"label"`
	// Seq is the seq of the folded `subagent/descriptor` event.
	Seq session.SessionSeq `json:"seq"`
}

// Projection keys this package declares (DSH `SessionProjectionMap` merge).
const (
	// TimingProjectionKey is the `subagentTiming` projection key.
	TimingProjectionKey = "subagentTiming"
	// IdentityProjectionKey is the `subagent` projection key.
	IdentityProjectionKey = "subagent"
)
