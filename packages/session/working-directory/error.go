// Port of DSH packages/session/working-directory/src/error.ts.
//
// Machine-routable Session working-directory failures.

package workingdirectory

import (
	"errors"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// WorkingDirectoryErrorCode is one code from WORKING_DIRECTORY_ERROR_CODES.
type WorkingDirectoryErrorCode = string

// The WorkingDirectoryError codes:
//   - WORKING_DIRECTORY_INVALID — a requested directory is empty or otherwise malformed.
//   - WORKING_DIRECTORY_NOT_FOUND — the requested directory does not exist or is not a directory; the caller picks another path.
//   - WORKING_DIRECTORY_UNAVAILABLE — neither the current directory nor the original project exists, or the owning service was disposed.
const (
	CodeInvalid     WorkingDirectoryErrorCode = "WORKING_DIRECTORY_INVALID"
	CodeNotFound    WorkingDirectoryErrorCode = "WORKING_DIRECTORY_NOT_FOUND"
	CodeUnavailable WorkingDirectoryErrorCode = "WORKING_DIRECTORY_UNAVAILABLE"
)

// WORKING_DIRECTORY_ERROR_CODES is every WorkingDirectoryError code.
var WORKING_DIRECTORY_ERROR_CODES = []WorkingDirectoryErrorCode{CodeInvalid, CodeNotFound, CodeUnavailable}

// ErrorName is the `name` of every WorkingDirectoryError.
const ErrorName = "WorkingDirectoryError"

// NewWorkingDirectoryError builds a working-directory failure carrying a
// stable code (a HarnessError named ErrorName).
func NewWorkingDirectoryError(message string, code WorkingDirectoryErrorCode, cause error) *dsherror.HarnessError {
	return dsherror.Named(ErrorName, message, code, cause)
}

// AsWorkingDirectoryError finds a WorkingDirectoryError in err's chain.
func AsWorkingDirectoryError(err error) (*dsherror.HarnessError, bool) {
	var harness *dsherror.HarnessError
	if errors.As(err, &harness) && harness.Name == ErrorName {
		return harness, true
	}
	return nil, false
}
