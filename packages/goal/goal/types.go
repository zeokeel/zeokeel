// Port of DSH packages/goal/goal/src/types.ts.
//
// Pure types of the goal domain: the `goal` projection value plus the
// durable payload vocabulary it carries.

package goal

import "github.com/zeokeel/zeokeel/packages/core/session"

// GoalID identifies one goal across its durable revisions.
type GoalID = string

// GoalRef is the compare-and-set identity for one exact goal revision.
type GoalRef struct {
	// ID is the stable goal identity.
	ID GoalID `json:"id"`
	// Revision is positive; every durable mutation increments it.
	Revision int64 `json:"revision"`
}

// CreateGoalRequest is create input; a nil MaxGoalRounds is resolved by the
// service configuration.
type CreateGoalRequest struct {
	Objective     string `json:"objective"`
	MaxGoalRounds *int64 `json:"maxGoalRounds,omitempty"`
}

// CreateGoalResult is the wire-safe acknowledgement of one created goal.
type CreateGoalResult struct {
	Ref GoalRef `json:"ref"`
}

// EditGoalRequest lists fields changed by an edit; at least one must be set.
type EditGoalRequest struct {
	Objective     *string `json:"objective,omitempty"`
	MaxGoalRounds *int64  `json:"maxGoalRounds,omitempty"`
}

// GoalPhase is the durable continuation phase.
type GoalPhase = string

// Goal phases.
const (
	PhaseActive   GoalPhase = "active"
	PhasePaused   GoalPhase = "paused"
	PhaseBlocked  GoalPhase = "blocked"
	PhaseComplete GoalPhase = "complete"
)

// GoalBlockReason is the machine-routable and human-readable explanation for
// a blocked goal.
type GoalBlockReason struct {
	// Code is a stable lower-kebab-case classification.
	Code string `json:"code"`
	// Message is a non-empty explanation shown to humans and models.
	Message string `json:"message"`
}

// GoalSnapshot is the full durable state written by every non-clear goal
// mutation (field order as DSH's decoded snapshot).
type GoalSnapshot struct {
	ID       GoalID `json:"id"`
	Revision int64  `json:"revision"`
	// Objective is the human-requested completion objective.
	Objective string    `json:"objective"`
	Phase     GoalPhase `json:"phase"`
	// MaxGoalRounds is the total admitted goal-round cap.
	MaxGoalRounds int64 `json:"maxGoalRounds"`
	// BlockedReason is present exactly while Phase is `blocked`.
	BlockedReason *GoalBlockReason `json:"blockedReason,omitempty"`
}

// Ref is the snapshot's compare-and-set identity.
func (g GoalSnapshot) Ref() GoalRef { return GoalRef{ID: g.ID, Revision: g.Revision} }

// GoalActivation is whether this live process may automatically continue an
// active goal.
type GoalActivation = string

// Activations.
const (
	Armed    GoalActivation = "armed"
	Disarmed GoalActivation = "disarmed"
)

// GoalActivationRef is the exact current goal activation.
type GoalActivationRef struct {
	ID         GoalID         `json:"id"`
	Revision   int64          `json:"revision"`
	Activation GoalActivation `json:"activation"`
}

// GoalActivationChanged is a live process-local activation update.
type GoalActivationChanged struct {
	SessionID session.SessionID `json:"sessionId"`
	// Goal is absent when no goal is current.
	Goal *GoalActivationRef `json:"goal,omitempty"`
}

// GoalView is the current goal projection, including values derived from the
// session log.
type GoalView struct {
	GoalSnapshot
	// RoundsStarted is the highest admitted round number for this goal.
	RoundsStarted int64 `json:"roundsStarted"`
	// CreatedAt is the epoch ms of the create mutation.
	CreatedAt int64 `json:"createdAt"`
	// UpdatedAt is the epoch ms of the latest mutation.
	UpdatedAt int64 `json:"updatedAt"`
	// Activation is process-local continuation eligibility; never persisted.
	Activation GoalActivation `json:"activation"`
}

// GoalProjection is the `goal` projection value: the current durable goal
// with its replay counters. Activation is deliberately absent.
type GoalProjection struct {
	Goal          GoalSnapshot `json:"goal"`
	RoundsStarted int64        `json:"roundsStarted"`
	CreatedAt     int64        `json:"createdAt"`
	UpdatedAt     int64        `json:"updatedAt"`
}

// GoalProjectionState is the strict checkpoint state used to derive the
// current goal client value.
type GoalProjectionState struct {
	// Current is the latest valid current goal, nil before creation and after clear.
	Current *GoalProjection `json:"current"`
	// SeenGoalIDs are goal identities already created in this Session.
	SeenGoalIDs []GoalID `json:"seenGoalIds"`
	// Failure is the first strict replay failure, nil while valid.
	Failure *string `json:"failure"`
}

// ProjectionKey is the `goal` projection key.
const ProjectionKey = "goal"

// EventActivationChanged is the Cordis event announcing a process-local goal
// activation change (`goal/activation-changed`, emit).
const EventActivationChanged = "goal/activation-changed"
