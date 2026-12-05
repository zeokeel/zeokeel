// Port of DSH packages/skill/tool-workspace-dependencies/src/error.ts.
//
// Typed `load_workspace_dependencies` payload preparation failures.

package toolworkspacedependencies

import (
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// WorkspaceDependencyErrorCode is one WorkspaceDependencyError code.
type WorkspaceDependencyErrorCode = string

// Every WorkspaceDependencyError code:
//   - WORKSPACE_DEPENDENCY_INVALID_PAYLOAD: `runtime.json` is missing, unreadable, malformed, or
//     inconsistent, or a payload entry or interpreter alias is missing or of the wrong kind; reinstall
//     or rebuild the payload.
//   - WORKSPACE_DEPENDENCY_UNSUPPORTED_PLATFORM: the payload targets another platform or architecture.
//   - WORKSPACE_DEPENDENCY_PREPARATION_FAILED: a filesystem operation failed while installing or
//     validating the payload, including an installation path that is a filesystem link; Cause is the
//     original error.
const (
	WORKSPACE_DEPENDENCY_INVALID_PAYLOAD      WorkspaceDependencyErrorCode = "WORKSPACE_DEPENDENCY_INVALID_PAYLOAD"
	WORKSPACE_DEPENDENCY_UNSUPPORTED_PLATFORM WorkspaceDependencyErrorCode = "WORKSPACE_DEPENDENCY_UNSUPPORTED_PLATFORM"
	WORKSPACE_DEPENDENCY_PREPARATION_FAILED   WorkspaceDependencyErrorCode = "WORKSPACE_DEPENDENCY_PREPARATION_FAILED"
)

// WORKSPACE_DEPENDENCY_ERROR_CODES lists every code (DSH order).
var WORKSPACE_DEPENDENCY_ERROR_CODES = []WorkspaceDependencyErrorCode{
	WORKSPACE_DEPENDENCY_INVALID_PAYLOAD,
	WORKSPACE_DEPENDENCY_UNSUPPORTED_PLATFORM,
	WORKSPACE_DEPENDENCY_PREPARATION_FAILED,
}

// WorkspaceDependencyError is a typed payload preparation failure.
type WorkspaceDependencyError struct {
	*dsherror.HarnessError
}

// NewWorkspaceDependencyError builds the error (DSH `new WorkspaceDependencyError(message, code, { cause })`).
func NewWorkspaceDependencyError(message string, code WorkspaceDependencyErrorCode, cause error) *WorkspaceDependencyError {
	return &WorkspaceDependencyError{HarnessError: dsherror.Named("WorkspaceDependencyError", message, code, cause)}
}

// Unwrap exposes the HarnessError (and through it the cause).
func (e *WorkspaceDependencyError) Unwrap() error { return e.HarnessError }
