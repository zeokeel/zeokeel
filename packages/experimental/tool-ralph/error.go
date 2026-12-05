// Port of DSH packages/experimental/tool-ralph/src/error.ts.
//
// Machine-routable Ralph loop failures.

package toolralph

import dsherror "github.com/zeokeel/zeokeel/packages/util/error"

// RalphErrorCode is one code from RALPH_ERROR_CODES.
type RalphErrorCode = string

// Every RalphError code:
//   - RALPH_PROVIDER_UNAVAILABLE — the configured subagent provider is not
//     registered; load it or change `subagentProvider`.
//   - RALPH_PROVIDER_UNSUPPORTED — the configured provider lacks structured
//     output or inherits parent context; configure a fresh structured-output
//     provider.
//   - RALPH_WORKFLOW_FAILED — the fixed workflow ended with an error or was
//     cancelled without caller cancellation; report the message.
//   - RALPH_INVALID_RESULT — the fixed workflow returned a malformed report or
//     terminal value; do not trust the result.
//   - RALPH_ROUND_FAILED — a round's child failed before producing a
//     structured report; the message carries the last handoff.
const (
	RALPH_PROVIDER_UNAVAILABLE RalphErrorCode = "RALPH_PROVIDER_UNAVAILABLE"
	RALPH_PROVIDER_UNSUPPORTED RalphErrorCode = "RALPH_PROVIDER_UNSUPPORTED"
	RALPH_WORKFLOW_FAILED      RalphErrorCode = "RALPH_WORKFLOW_FAILED"
	RALPH_INVALID_RESULT       RalphErrorCode = "RALPH_INVALID_RESULT"
	RALPH_ROUND_FAILED         RalphErrorCode = "RALPH_ROUND_FAILED"
)

// RALPH_ERROR_CODES lists every RalphError code.
var RALPH_ERROR_CODES = []RalphErrorCode{
	RALPH_PROVIDER_UNAVAILABLE,
	RALPH_PROVIDER_UNSUPPORTED,
	RALPH_WORKFLOW_FAILED,
	RALPH_INVALID_RESULT,
	RALPH_ROUND_FAILED,
}

// RalphError is a Ralph loop failure carrying a stable RalphErrorCode.
type RalphError struct{ *dsherror.HarnessError }

// Unwrap exposes the HarnessError.
func (e *RalphError) Unwrap() error { return e.HarnessError }

// NewRalphError builds the error (cause may be nil).
func NewRalphError(message string, code RalphErrorCode, cause error) *RalphError {
	return &RalphError{dsherror.Named("RalphError", message, code, cause)}
}
