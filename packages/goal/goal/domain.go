// Port of DSH packages/goal/goal/src/domain.ts.
//
// Host-side vocabulary of the goal domain: live views, durable change
// payloads, message attribution, replay folds, and the scoped `goal/changed`
// event.

package goal

import (
	"encoding/json"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
)

// GoalOperation is a goal state-changing verb recorded in the durable change.
type GoalOperation = string

// Goal operations.
const (
	OpCreate   GoalOperation = "create"
	OpEdit     GoalOperation = "edit"
	OpPause    GoalOperation = "pause"
	OpResume   GoalOperation = "resume"
	OpComplete GoalOperation = "complete"
	OpBlock    GoalOperation = "block"
	OpClear    GoalOperation = "clear"
)

// EventGoalChange is the goal domain's own session event type.
const EventGoalChange = "goal/change"

// GoalChangeMeta is the durable change union carried by `goal/change`: a
// full-snapshot mutation (Operation != clear: Goal, RoundsStarted,
// CreatedAt, UpdatedAt) or a clear tombstone (Cleared, ClearedAt).
type GoalChangeMeta struct {
	Operation GoalOperation
	// Snapshot mutation fields.
	Goal          GoalSnapshot
	RoundsStarted int64
	CreatedAt     int64
	UpdatedAt     int64
	// Clear tombstone fields.
	Cleared   GoalRef
	ClearedAt int64
}

// MarshalJSON writes the change in DSH's literal field order.
func (c GoalChangeMeta) MarshalJSON() ([]byte, error) {
	if c.Operation == OpClear {
		return json.Marshal(struct {
			Kind      string  `json:"kind"`
			Version   int     `json:"version"`
			Operation string  `json:"operation"`
			Cleared   GoalRef `json:"cleared"`
			ClearedAt int64   `json:"clearedAt"`
		}{EventGoalChange, GOAL_CHANGE_VERSION, c.Operation, c.Cleared, c.ClearedAt})
	}
	return json.Marshal(struct {
		Kind          string       `json:"kind"`
		Version       int          `json:"version"`
		Operation     string       `json:"operation"`
		Goal          GoalSnapshot `json:"goal"`
		RoundsStarted int64        `json:"roundsStarted"`
		CreatedAt     int64        `json:"createdAt"`
		UpdatedAt     int64        `json:"updatedAt"`
	}{EventGoalChange, GOAL_CHANGE_VERSION, c.Operation, c.Goal, c.RoundsStarted, c.CreatedAt, c.UpdatedAt})
}

// GoalMessageSource is the message attribution for admitted continuation
// rounds (`{ kind: 'goal', goalId, revision, round }`).
type GoalMessageSource struct {
	Kind     string `json:"kind"`
	GoalID   GoalID `json:"goalId"`
	Revision int64  `json:"revision"`
	// Round is the positive admitted continuation round.
	Round int64 `json:"round"`
}

// SourceKind is the `goal` message source kind.
const SourceKind = "goal"

// FoldedGoal is the pure replay fold of durable goal facts.
type FoldedGoal struct {
	// Goal is the current goal; nil after a clear or before the first create.
	Goal          *GoalSnapshot
	RoundsStarted int64
	CreatedAt     *int64
	UpdatedAt     *int64
	// LastRef is the latest mutation ref, including a clear tombstone.
	LastRef *GoalRef
}

// GoalChanged is the live notification after one durable goal mutation
// commits.
type GoalChanged struct {
	Operation GoalOperation `json:"operation"`
	Ref       GoalRef       `json:"ref"`
	// Goal is absent for a clear tombstone.
	Goal *GoalView `json:"goal,omitempty"`
}

// GoalErrorCode is a stable error code for rejected goal reads and mutations.
type GoalErrorCode = string

// Goal error codes.
const (
	GOAL_AGENT_NOT_LIVE       GoalErrorCode = "GOAL_AGENT_NOT_LIVE"
	GOAL_NOT_FOUND            GoalErrorCode = "GOAL_NOT_FOUND"
	GOAL_ALREADY_EXISTS       GoalErrorCode = "GOAL_ALREADY_EXISTS"
	GOAL_STALE_REVISION       GoalErrorCode = "GOAL_STALE_REVISION"
	GOAL_INVALID_OBJECTIVE    GoalErrorCode = "GOAL_INVALID_OBJECTIVE"
	GOAL_INVALID_MAX_ROUNDS   GoalErrorCode = "GOAL_INVALID_MAX_ROUNDS"
	GOAL_INVALID_BLOCK_REASON GoalErrorCode = "GOAL_INVALID_BLOCK_REASON"
	GOAL_INVALID_EDIT         GoalErrorCode = "GOAL_INVALID_EDIT"
	GOAL_INVALID_TRANSITION   GoalErrorCode = "GOAL_INVALID_TRANSITION"
	GOAL_STATE_CORRUPT        GoalErrorCode = "GOAL_STATE_CORRUPT"
)

// EventGoalChanged is the scope-filtered agent event announcing an accepted
// goal mutation (`goal/changed`, emit; listener failures are contained).
const EventGoalChanged = "goal/changed"

// GoalChangedPayload is the `goal/changed` payload.
type GoalChangedPayload struct {
	// Agent is the agent whose session owns the goal.
	Agent coreagent.Agent
	// Change is the fresh current projection or clear tombstone.
	Change GoalChanged
}

// WithAgent implements coreagent.AgentSubjectPayload.
func (p GoalChangedPayload) WithAgent(agent coreagent.Agent) coreagent.AgentSubjectPayload {
	p.Agent = agent
	return p
}

// OnGoalChanged registers a scope-filtered `goal/changed` listener.
func OnGoalChanged(ctx cordis.Context, listener func(payload GoalChangedPayload) error) (*cordis.Disposer, error) {
	return coreagent.OnEmit(ctx, EventGoalChanged, listener)
}

// OnActivationChanged registers a `goal/activation-changed` listener.
func OnActivationChanged(ctx cordis.Context, listener func(payload GoalActivationChanged)) (*cordis.Disposer, error) {
	return ctx.On(EventActivationChanged, func(args []cordis.Value) cordis.EventResult {
		if len(args) > 0 {
			if payload, ok := args[0].(GoalActivationChanged); ok {
				listener(payload)
			}
		}
		return cordis.Continue()
	})
}
