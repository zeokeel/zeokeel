// Port of DSH packages/schedule/schedule/src/source-types.ts and
// src/source-error.ts.
//
// Automation observations and handling-relevant delivery failures.

package schedule

import (
	"fmt"
)

// AutomationCandidate is content produced by a source for delivery to an
// automation task.
type AutomationCandidate struct {
	// Text is the observed text accompanying the stored instruction. Schedule
	// rejects rather than truncates text whose JSON.stringify result exceeds
	// 10 MiB in UTF-8, including quotes and escapes.
	Text string
}

// SourceErrorCode is one handling-relevant failure of observation submission,
// task delivery, and cleanup.
type SourceErrorCode string

// Source failure codes.
const (
	SourceClosed                  SourceErrorCode = "SOURCE_CLOSED"
	SourceDisposalFailed          SourceErrorCode = "SOURCE_DISPOSAL_FAILED"
	SourceInputTooLarge           SourceErrorCode = "SOURCE_INPUT_TOO_LARGE"
	SourceTaskReceiverUnavailable SourceErrorCode = "SOURCE_TASK_RECEIVER_UNAVAILABLE"
	SourceTaskUnavailable         SourceErrorCode = "SOURCE_TASK_UNAVAILABLE"
	SourceTaskBusy                SourceErrorCode = "SOURCE_TASK_BUSY"
	SourceTaskInactive            SourceErrorCode = "SOURCE_TASK_INACTIVE"
)

// SourceError is a task-delivery or cleanup failure with its original cause
// (DSH `SourceError extends HarnessError`).
type SourceError struct {
	// Code is the stable machine-readable failure code.
	Code SourceErrorCode
	// Message is the stable diagnostic.
	Message string
	// Cause is the contained failure, when one exists.
	Cause error
	// Details carries the structured HarnessError details.
	Details map[string]any
}

// Error implements error.
func (e *SourceError) Error() string { return e.Message }

// ErrorName is the JavaScript `name`.
func (e *SourceError) ErrorName() string { return "SourceError" }

// ErrorCode is the stable machine-readable code.
func (e *SourceError) ErrorCode() string { return string(e.Code) }

// Unwrap exposes the contained failure.
func (e *SourceError) Unwrap() error { return e.Cause }

// newSourceError builds a SourceError.
func newSourceError(message string, code SourceErrorCode) *SourceError {
	return &SourceError{Code: code, Message: message}
}

// newSourceErrorCause builds a SourceError with a contained failure.
func newSourceErrorCause(message string, code SourceErrorCode, cause error) *SourceError {
	return &SourceError{Code: code, Message: message, Cause: cause, Details: map[string]any{"cause": cause}}
}

// sourceAggregate renders the joined cause of a cleanup failure the way DSH's
// AggregateError reads in a diagnostic.
type sourceAggregate struct {
	Errors []error
}

// Error implements error.
func (a *sourceAggregate) Error() string {
	return fmt.Sprintf("%v", a.Errors)
}

// Unwrap exposes every joined failure.
func (a *sourceAggregate) Unwrap() []error { return a.Errors }
