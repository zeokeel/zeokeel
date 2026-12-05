// Port of DSH packages/subagent/subagent/src/projection.ts.
//
// Pure session projections for subagent identity (mode/label) and active-turn
// duration.

package subagent

import (
	"encoding/json"
	"fmt"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// TimingState is the fold state for a subagent's latest timing snapshot.
type TimingState struct {
	// SettledMs is the milliseconds accumulated across completed
	// post-descriptor turns.
	SettledMs int64
	// Active is the current open interval kept paired inside the fold.
	Active *TimingInterval
	// PendingTurnStart is the latest pre-descriptor turn start, promoted when
	// the child's own descriptor arrives (nil = none).
	PendingTurnStart *int64
	// DescriptorSeen reports whether the fold has crossed a descriptor in this
	// logical log.
	DescriptorSeen bool
	// LastTurnCompleted reports whether the latest closed post-descriptor turn
	// completed normally; nil while a turn is open or before one closes.
	LastTurnCompleted *bool
}

// SubagentTimingProjectionDefinition folds turn boundaries around the child's
// own durable descriptor.
//
// A fork seed may contain an ancestor descriptor and completed turns. Every
// descriptor therefore resets the accumulated state; the healthy catalog
// admits only a child with exactly one descriptor in its own suffix, making
// the final reset the child's authoritative timing origin.
func SubagentTimingProjectionDefinition() sessionprojection.ProjectionDefinition[*TimingState] {
	return sessionprojection.ProjectionDefinition[*TimingState]{
		Key: TimingProjectionKey,
		StateSchema: func(raw json.RawMessage) (*TimingState, error) {
			var row struct {
				SettledMs         *int64          `json:"settledMs"`
				Active            *TimingInterval `json:"active"`
				PendingTurnStart  *int64          `json:"pendingTurnStart"`
				DescriptorSeen    *bool           `json:"descriptorSeen"`
				LastTurnCompleted *bool           `json:"lastTurnCompleted"`
			}
			if err := json.Unmarshal(raw, &row); err != nil {
				return nil, err
			}
			if row.SettledMs == nil || row.DescriptorSeen == nil {
				return nil, fmt.Errorf("subagentTiming state requires settledMs and descriptorSeen")
			}
			return &TimingState{
				SettledMs: *row.SettledMs, Active: row.Active, PendingTurnStart: row.PendingTurnStart,
				DescriptorSeen: *row.DescriptorSeen, LastTurnCompleted: row.LastTurnCompleted,
			}, nil
		},
		Init: func(session.SessionHeader, session.SessionLogOffset) *TimingState {
			return &TimingState{SettledMs: 0}
		},
		Apply: func(state *TimingState, event session.SessionEvent) *TimingState {
			switch event.Type {
			case session.EventTurnStart:
				next := *state
				next.LastTurnCompleted = nil
				if state.DescriptorSeen {
					next.Active = &TimingInterval{Since: event.Time, Through: event.Time}
				} else {
					since := event.Time
					next.PendingTurnStart = &since
				}
				return &next
			case EventDescriptor:
				var since *int64
				if state.Active != nil {
					value := state.Active.Since
					since = &value
				} else if state.PendingTurnStart != nil {
					value := *state.PendingTurnStart
					since = &value
				}
				next := &TimingState{DescriptorSeen: true, SettledMs: 0}
				if since != nil {
					next.Active = &TimingInterval{Since: *since, Through: event.Time}
				}
				return next
			case session.EventTurnEnd:
				if !state.DescriptorSeen {
					if state.PendingTurnStart == nil {
						return state
					}
					next := *state
					next.PendingTurnStart = nil
					return &next
				}
				if state.Active == nil {
					return state
				}
				elapsed := event.Time - state.Active.Since
				if elapsed < 0 {
					elapsed = 0
				}
				completed := false
				if data, err := session.DecodeData[session.TurnEndData](event); err == nil {
					completed = data.Reason.Kind == session.TurnEndCompleted
				}
				next := *state
				next.Active = nil
				next.SettledMs = state.SettledMs + elapsed
				next.LastTurnCompleted = &completed
				return &next
			}
			if state.Active == nil {
				return state
			}
			next := *state
			active := *state.Active
			active.Through = event.Time
			next.Active = &active
			return &next
		},
		Wire: &sessionprojection.Wire[*TimingState]{
			View: func(state *TimingState) any {
				return TimingProjection{
					SettledMs: state.SettledMs, Active: state.Active, LastTurnCompleted: state.LastTurnCompleted,
				}
			},
		},
		StateVersion: 3,
	}
}

// IdentityState is the descriptor identity retained by the subagent
// projection.
type IdentityState struct {
	// Identity is the identity from the last valid descriptor (nil before one,
	// and after an invalid one).
	Identity *IdentityProjection
}

// SubagentIdentityProjectionDefinition folds the durable mode/label identity
// from `subagent/descriptor` events, last-wins: a fork seed may replay an
// ancestor's descriptor, and the child's own descriptor must override it. A
// malformed or unknown-version payload resets to the no-value state instead of
// failing, so a fork of a healthy ancestor never inherits an identity its own
// descriptor failed to establish; the `null` wire value means no valid
// descriptor.
func SubagentIdentityProjectionDefinition() sessionprojection.ProjectionDefinition[*IdentityState] {
	return sessionprojection.ProjectionDefinition[*IdentityState]{
		Key: IdentityProjectionKey,
		StateSchema: func(raw json.RawMessage) (*IdentityState, error) {
			var row struct {
				Identity *IdentityProjection `json:"identity"`
			}
			if err := json.Unmarshal(raw, &row); err != nil {
				return nil, err
			}
			if row.Identity != nil && row.Identity.Mode != DescriptorOneShot && row.Identity.Mode != DescriptorContinuable {
				return nil, fmt.Errorf("subagent identity mode must be \"one-shot\" or \"continuable\"")
			}
			return &IdentityState{Identity: row.Identity}, nil
		},
		Init: func(session.SessionHeader, session.SessionLogOffset) *IdentityState { return &IdentityState{} },
		Apply: func(state *IdentityState, event session.SessionEvent) *IdentityState {
			if event.Type != EventDescriptor {
				return state
			}
			identity := descriptorIdentity(event)
			if identity == nil {
				return &IdentityState{}
			}
			return &IdentityState{Identity: identity}
		},
		Wire: &sessionprojection.Wire[*IdentityState]{
			// The no-value state is the serializable `null` arm, never a
			// dropped `undefined` field, so every JSON push frame replaces a
			// stale identity instead of preserving it.
			View: func(state *IdentityState) any {
				if state == nil || state.Identity == nil {
					return nil
				}
				return *state.Identity
			},
		},
		StateVersion: 2,
	}
}

// descriptorIdentity interprets one `subagent/descriptor` event's identity;
// nil when the payload cannot be trusted.
func descriptorIdentity(event session.SessionEvent) *IdentityProjection {
	descriptor, err := FoldSubagentDescriptor([]session.SessionEvent{event})
	if err != nil || descriptor == nil {
		// Only a malformed current-version payload errors in descriptor
		// parsing; a projection fold must never fail, so damage folds to no
		// value.
		return nil
	}
	return &IdentityProjection{Mode: descriptor.Mode, Label: descriptor.Label, Seq: event.Seq}
}
