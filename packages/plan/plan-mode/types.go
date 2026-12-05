// Port of DSH packages/plan/plan-mode/src/types.ts (and src/client.ts, a
// type-only re-export with no Go counterpart).

package planmode

import "github.com/zeokeel/zeokeel/packages/interaction/commands"

// ProjectionKey is the `plan` SessionProjectionMap key.
const ProjectionKey = "plan"

// EventPlanMode is the `plan/mode` Session event: whether plan mode is in
// force from this point on (log-only, whole-value replace).
const EventPlanMode = "plan/mode"

// PlanModeData is the `plan/mode` payload.
type PlanModeData struct {
	Active bool `json:"active"`
}

// PlanProjection is the plan projection's wire value. Active is the logged
// state in force; Pending is true while a logged `/plan` selection targets a
// state other than Active, has not failed through its paired
// `command/done`, and no later `plan/mode` has recorded that state.
type PlanProjection struct {
	Active  bool `json:"active"`
	Pending bool `json:"pending"`
}

// RunningPlanCommand is the latest plan command awaiting its paired
// settlement.
type RunningPlanCommand struct {
	CommandID commands.CommandId `json:"commandId"`
	Wanted    bool               `json:"wanted"`
}

// PlanUnitState is the host state used to derive PlanProjection.
type PlanUnitState struct {
	// Active is the logged plan mode.
	Active bool `json:"active"`
	// Wanted is the selection's target mode; nil when no selection is
	// outstanding.
	Wanted *bool `json:"wanted"`
	// Running is the latest plan command awaiting its paired settlement.
	Running *RunningPlanCommand `json:"running"`
	// Entered says whether a logged `plan/mode` has ever activated plan mode.
	Entered bool `json:"entered"`
}
