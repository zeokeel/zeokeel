// Port of DSH packages/experimental/liveshare/src/host/fork-errors.ts.
//
// Structured refusals of tool use by a forked or shared Session's
// viewer-driven turns. DSH builds these on `HarnessError`; Go embeds the same
// base so a tool runtime records the stable code.

package liveshare

import (
	"fmt"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// The liveshare fork-denied codes.
const (
	ForkDeniedLimitsUninstalled = "FORK_LIMITS_UNINSTALLED"
	ForkDeniedChildUnknown      = "FORK_CHILD_UNKNOWN"
	ForkDeniedChildMismatch     = "FORK_CHILD_MISMATCH"
	ForkDeniedToolNotPermitted  = "FORK_TOOL_NOT_PERMITTED"
	ForkDeniedPathsUnknown      = "FORK_PATHS_UNKNOWN"
)

// liveshareForkDeniedCodes lists every code in the order DSH declares them.
var liveshareForkDeniedCodes = []string{ForkDeniedLimitsUninstalled, ForkDeniedChildUnknown,
	ForkDeniedChildMismatch, ForkDeniedToolNotPermitted, ForkDeniedPathsUnknown}

// LiveshareForkDeniedErrorName is the error name recorded on every liveshare
// grant refusal.
const LiveshareForkDeniedErrorName = "LiveshareForkDeniedError"

// LiveshareForkDeniedError is a tool use the fork's execution limit or the
// share's grant refused inside a tool body.
type LiveshareForkDeniedError struct {
	*dsherror.HarnessError
}

// NewLiveshareForkDeniedError builds one refusal.
func NewLiveshareForkDeniedError(message, code string) *LiveshareForkDeniedError {
	return &LiveshareForkDeniedError{HarnessError: dsherror.Named(LiveshareForkDeniedErrorName, message, code, nil)}
}

// ForkToolDenialInfo is the structured identity a tool runtime records for one
// guard refusal.
type ForkToolDenialInfo struct {
	Name string
	Code string
}

// ForkToolDenial is a guard refusal: the model-facing reason and the structured
// identity the tool runtime records.
type ForkToolDenial struct {
	Reason string
	Info   ForkToolDenialInfo
}

// ForkToolDenialOf builds a guard refusal of the grant.
func ForkToolDenialOf(reason, code string) *ForkToolDenial {
	return &ForkToolDenial{Reason: reason, Info: ForkToolDenialInfo{Name: LiveshareForkDeniedErrorName, Code: code}}
}

// OutsideWorkspaceDenial builds a guard refusal of a path outside the granted
// workspace, with the identity the confined tools throw.
func OutsideWorkspaceDenial(reason string) *ForkToolDenial {
	return &ForkToolDenial{Reason: reason, Info: ForkToolDenialInfo{Name: "FsError", Code: "FS_SANDBOX_DENIED"}}
}

// formatForkRefusal renders one model-facing refusal (test and log helper).
func formatForkRefusal(message string, code string) string {
	return fmt.Sprintf("%s (%s)", message, code)
}
