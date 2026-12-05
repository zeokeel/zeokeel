// Port of DSH packages/team/agent-team/src/error.ts.
//
// Typed Agent Teams failures.

package agentteam

import dsherror "github.com/zeokeel/zeokeel/packages/util/error"

// Stable Team failure codes (DSH raises these as raw code strings).
const (
	CodeInvalidConfig              = "TEAM_INVALID_CONFIG"
	CodeLeadRequired               = "TEAM_LEAD_REQUIRED"
	CodeDisabled                   = "TEAM_DISABLED"
	CodeTaskLimit                  = "TEAM_TASK_LIMIT"
	CodeTaskNotFound               = "TEAM_TASK_NOT_FOUND"
	CodeTaskStaleRevision          = "TEAM_TASK_STALE_REVISION"
	CodeTaskDeleted                = "TEAM_TASK_DELETED"
	CodeTaskUnauthorized           = "TEAM_TASK_UNAUTHORIZED"
	CodeTaskAlreadyClaimed         = "TEAM_TASK_ALREADY_CLAIMED"
	CodeTaskBlocked                = "TEAM_TASK_BLOCKED"
	CodeTaskInvalidTransition      = "TEAM_TASK_INVALID_TRANSITION"
	CodeTaskHasDependents          = "TEAM_TASK_HAS_DEPENDENTS"
	CodeTaskDependencyCycle        = "TEAM_TASK_DEPENDENCY_CYCLE"
	CodeTaskPersistenceUnconfirmed = "TEAM_TASK_PERSISTENCE_UNCONFIRMED"
	CodeInvalidArgument            = "TEAM_INVALID_ARGUMENT"
	CodeInvalidWriteScope          = "TEAM_INVALID_WRITE_SCOPE"
	CodeMemberNotFound             = "TEAM_MEMBER_NOT_FOUND"
	CodeStateCorrupt               = "TEAM_STATE_CORRUPT"
)

// TeamError is the stable failure raised by the Team domain.
type TeamError struct {
	*dsherror.HarnessError
}

// Unwrap exposes the HarnessError so errors.As finds both layers.
func (e *TeamError) Unwrap() error { return e.HarnessError }

// NewTeamError builds a TeamError carrying a stable code.
func NewTeamError(message, code string) *TeamError {
	return &TeamError{dsherror.Named("TeamError", message, code, nil)}
}

// NewTeamErrorCause builds a TeamError chaining cause.
func NewTeamErrorCause(message, code string, cause error) *TeamError {
	return &TeamError{dsherror.Named("TeamError", message, code, cause)}
}
