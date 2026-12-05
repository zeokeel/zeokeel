// Port of DSH packages/plan/plan-mode/src/error.ts: typed plan-mode failures.

package planmode

import dsherror "github.com/zeokeel/zeokeel/packages/util/error"

// PlanModeErrorName is the `name` of every PlanModeError.
const PlanModeErrorName = "PlanModeError"

// Machine-routable plan-mode failure codes.
const (
	// CodePlanNotActive: the caller's committed state is not plan mode.
	CodePlanNotActive = "PLAN_NOT_ACTIVE"
	// CodePlanReviewInterrupted: the service was reloaded during the review.
	CodePlanReviewInterrupted = "PLAN_REVIEW_INTERRUPTED"
	// CodePlanRevisionRequested: the user chose to keep planning.
	CodePlanRevisionRequested = "PLAN_REVISION_REQUESTED"
	// CodePlanStateUnavailable: the plan projection reader is not registered yet.
	CodePlanStateUnavailable = "PLAN_STATE_UNAVAILABLE"
)

// NewPlanModeError builds a PlanModeError (a HarnessError named
// PlanModeErrorName); code is one of the Code* constants.
func NewPlanModeError(message, code string, cause error) *dsherror.HarnessError {
	return dsherror.Named(PlanModeErrorName, message, code, cause)
}
