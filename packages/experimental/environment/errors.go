// Port of DSH packages/experimental/environment/src/errors.ts.
//
// Failures of execution environment runs. Each code names one failure class;
// transports' own `HarnessError` failures pass through unwrapped.

package environment

import (
	"github.com/zeokeel/zeokeel/packages/util/error"
)

// Failure classes of a run, as DSH spells them.
const (
	// CodeUnreachable: the daemon could not be reached, refused the handshake
	// or did not connect in time; nothing ran remotely.
	CodeUnreachable = "ENVIRONMENT_UNREACHABLE"
	// CodeOutcomeUnknown: the connection closed after the run was sent; its
	// remote effects are unknown.
	CodeOutcomeUnknown = "ENVIRONMENT_OUTCOME_UNKNOWN"
	// CodeRequestRefused: the run was not sent: too many outstanding runs, or
	// its source, arguments and method names cannot be cloned or exceed
	// maxMessageBytes.
	CodeRequestRefused = "ENVIRONMENT_REQUEST_REFUSED"
	// CodeRunFailed: the remote function threw, its worker failed or exited, or
	// the daemon could not send its result; Remote describes which.
	CodeRunFailed = "ENVIRONMENT_RUN_FAILED"
	// CodeInvalidResult: the remote function's result failed the run's result
	// validation.
	CodeInvalidResult = "ENVIRONMENT_INVALID_RESULT"
	// CodeDisposed: the service was disposed.
	CodeDisposed = "ENVIRONMENT_DISPOSED"
)

// EnvironmentError is the failure of a run, classified by its code
// (DSH `class EnvironmentError extends HarnessError`).
type EnvironmentError struct {
	*dsherror.HarnessError
	// Remote, for CodeRunFailed, is the name, message and string code of the
	// error the remote function threw, or of the failure of its worker or of the
	// daemon to send its result; otherwise nil.
	Remote *RemoteFailure
}

// NewEnvironmentError builds a run failure.
func NewEnvironmentError(message, code string, cause error) *EnvironmentError {
	return &EnvironmentError{HarnessError: dsherror.Named("EnvironmentError", message, code, cause)}
}

// withRemote attaches the remote failure of a failed run.
func (e *EnvironmentError) withRemote(remote RemoteFailure) *EnvironmentError {
	e.Remote = &remote
	return e
}
