// Port of DSH packages/goal/goal/src/runtime.ts.
//
// Runtime constructors and protocol constants for the goal domain.

package goal

import dsherror "github.com/zeokeel/zeokeel/packages/util/error"

// GOAL_CHANGE_VERSION is the version of the goal change embedded in a
// round-zero message source.
const GOAL_CHANGE_VERSION = 1

// GoalError is the error returned by the goal domain boundary.
type GoalError struct {
	*dsherror.HarnessError
}

// Unwrap exposes the HarnessError so errors.As finds both layers.
func (e *GoalError) Unwrap() error { return e.HarnessError }

// NewGoalError builds a GoalError with a stable GoalErrorCode.
func NewGoalError(message string, code GoalErrorCode) *GoalError {
	return &GoalError{dsherror.Named("GoalError", message, code, nil)}
}
