// Port of DSH packages/terminal/terminal/src/error.ts.
//
// Machine-routable PTY service and backend failures.

package terminal

import (
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// TerminalErrorCode is a machine-routable PTY service or backend failure.
// Backends use NO_SANDBOX when a confined mode has no sandbox provider,
// SESSION_CLOSING and SESSION_EXITED for an operation on a closing or exited
// session, STARTUP_EXITED or STARTUP_TIMEOUT when the shell exits or misses
// readiness during startup, and CLEANUP_FAILED (always as
// TerminalBackendCleanupError) when startup failed and its partial resources
// could not be cleaned. INIT_REJECTED: the shell rejected a consumer's setup.
type TerminalErrorCode = string

// Terminal error codes.
const (
	CLEANUP_FAILED    TerminalErrorCode = "CLEANUP_FAILED"
	DUPLICATE_BACKEND TerminalErrorCode = "DUPLICATE_BACKEND"
	DUPLICATE_NAME    TerminalErrorCode = "DUPLICATE_NAME"
	FOREIGN_SESSION   TerminalErrorCode = "FOREIGN_SESSION"
	INIT_REJECTED     TerminalErrorCode = "INIT_REJECTED"
	NO_BACKEND        TerminalErrorCode = "NO_BACKEND"
	NO_SANDBOX        TerminalErrorCode = "NO_SANDBOX"
	NO_SESSION        TerminalErrorCode = "NO_SESSION"
	OWNER_NOT_LIVE    TerminalErrorCode = "OWNER_NOT_LIVE"
	SEND_ACTIVE       TerminalErrorCode = "SEND_ACTIVE"
	SERVICE_DISPOSING TerminalErrorCode = "SERVICE_DISPOSING"
	SESSION_CLOSING   TerminalErrorCode = "SESSION_CLOSING"
	SESSION_EXITED    TerminalErrorCode = "SESSION_EXITED"
	STARTUP_EXITED    TerminalErrorCode = "STARTUP_EXITED"
	STARTUP_TIMEOUT   TerminalErrorCode = "STARTUP_TIMEOUT"
)

// TerminalError is a harness error carrying a stable TerminalErrorCode.
type TerminalError struct {
	*dsherror.HarnessError
}

// Unwrap exposes the HarnessError so errors.As finds both layers.
func (e *TerminalError) Unwrap() error { return e.HarnessError }

// NewTerminalError builds a TerminalError; cause may be nil.
func NewTerminalError(message string, code TerminalErrorCode, cause error) *TerminalError {
	return &TerminalError{dsherror.Named("TerminalError", message, code, cause)}
}

// TerminalBackendCleanupError is a backend-reported failure to clean partial
// resources after unpublished setup failed; code CLEANUP_FAILED. Its cause
// aggregates the setup failure, then the cleanup failure.
type TerminalBackendCleanupError struct {
	*TerminalError
	// SpawnError is the original setup or cancellation failure.
	SpawnError error
	// CleanupError may leave backend-owned resources alive.
	CleanupError error
}

// Unwrap exposes the TerminalError layer.
func (e *TerminalBackendCleanupError) Unwrap() error { return e.TerminalError }

// Errors lists the setup failure followed by the cleanup failure.
func (e *TerminalBackendCleanupError) Errors() []error { return []error{e.SpawnError, e.CleanupError} }

// NewTerminalBackendCleanupError builds the CLEANUP_FAILED error.
func NewTerminalBackendCleanupError(spawnError, cleanupError error) *TerminalBackendCleanupError {
	const message = "PTY backend startup and cleanup both failed"
	base := NewTerminalError(message, CLEANUP_FAILED, &AggregateError{Message: message, Errors: []error{spawnError, cleanupError}})
	base.Name = "TerminalBackendCleanupError"
	return &TerminalBackendCleanupError{TerminalError: base, SpawnError: spawnError, CleanupError: cleanupError}
}

// AggregateError is JavaScript's AggregateError: a message over several
// failures.
type AggregateError struct {
	Message string
	Errors  []error
}

// Error returns the message.
func (e *AggregateError) Error() string { return e.Message }

// Unwrap exposes the aggregated failures to errors.Is / errors.As.
func (e *AggregateError) Unwrap() []error { return e.Errors }

// ErrorName is the JavaScript `name`.
func (*AggregateError) ErrorName() string { return "AggregateError" }
