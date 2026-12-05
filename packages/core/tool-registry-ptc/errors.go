// Port of DSH packages/core/tool-registry-ptc/src/errors.ts.
//
// Program execution failures reported by PTC.

package toolregistryptc

import (
	"fmt"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// ToolCallLimitExceededError is the host-only abort reason for an exhausted
// tool-call allowance; the excess call is never dispatched. The registry
// recognizes it at settlement and reports CODE_RUN_FAILED to the model.
type ToolCallLimitExceededError struct {
	message string
}

// NewToolCallLimitExceededError describes the rejected call and how to
// correct the program: limit is the timeout-derived maximum attempts,
// callNumber the one-based rejected attempt, callsPerMinute the attempts
// granted per minute of timeout, and toolName the program tool name.
func NewToolCallLimitExceededError(limit, callNumber int, callsPerMinute int, toolName string) *ToolCallLimitExceededError {
	return &ToolCallLimitExceededError{message: fmt.Sprintf("%s exceeded its limit of %d tool calls (%d per minute of its timeout); ", toolName, limit, callsPerMinute) +
		fmt.Sprintf("call %d was not dispatched. The %s program may contain an infinite loop. ", callNumber, toolName) +
		fmt.Sprintf("Check loop termination or split the work into smaller %s calls.", toolName)}
}

func (e *ToolCallLimitExceededError) Error() string { return e.message }

// ErrorName is the DSH error class name.
func (e *ToolCallLimitExceededError) ErrorName() string { return "ToolCallLimitExceededError" }

// CodeRunErrorCode is one CodeRunFailedError code.
type CodeRunErrorCode = string

// Every CodeRunFailedError code:
//   - CODE_RUN_FAILED: the program run failed, or the runtime rejected it
//     without its own error code.
//   - CODE_RUN_UNAVAILABLE: the registry was disposed before the run started.
const (
	CODE_RUN_FAILED      CodeRunErrorCode = "CODE_RUN_FAILED"
	CODE_RUN_UNAVAILABLE CodeRunErrorCode = "CODE_RUN_UNAVAILABLE"
)

// CODE_RUN_ERROR_CODES lists every CodeRunFailedError code.
var CODE_RUN_ERROR_CODES = []CodeRunErrorCode{CODE_RUN_FAILED, CODE_RUN_UNAVAILABLE}

// CodeRunFailedError is returned by `run_code` when the program run itself
// failed — a program exception, a budget expiry, a runtime-local abort, or
// substrate death — or could not start. Caller cancellation uses the shared
// AbortError / ABORTED outcome. The registry's execution pipeline converts
// it into a structured isError result with the failure kind.
type CodeRunFailedError struct{ *dsherror.HarnessError }

// Unwrap exposes the HarnessError.
func (e *CodeRunFailedError) Unwrap() error { return e.HarnessError }

// NewCodeRunFailedError builds the error; code "" is CODE_RUN_FAILED and
// cause may be nil.
func NewCodeRunFailedError(message string, code CodeRunErrorCode, cause error) *CodeRunFailedError {
	if code == "" {
		code = CODE_RUN_FAILED
	}
	return &CodeRunFailedError{dsherror.Named("CodeRunFailedError", message, code, cause)}
}

// CodeResetFailedError is a host reset that is unsupported or failed;
// cleanup failures require an explicit retry.
type CodeResetFailedError struct{ *dsherror.HarnessError }

// Unwrap exposes the HarnessError.
func (e *CodeResetFailedError) Unwrap() error { return e.HarnessError }

// NewCodeResetFailedError builds the error.
func NewCodeResetFailedError(message string) *CodeResetFailedError {
	return &CodeResetFailedError{dsherror.Named("CodeResetFailedError", message, "CODE_RESET_FAILED", nil)}
}
