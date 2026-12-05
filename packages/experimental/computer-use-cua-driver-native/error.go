// Port of DSH packages/experimental/computer-use-cua-driver-native/src/error.ts.

package computerusecuadrivernative

import (
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// Every CuaDriverError code:
//   - CodeDriverFailed: the native driver rejected the tool call; the message
//     carries the driver's text. Inspect fresh desktop state before retrying.
//   - CodeDriverInvalidResult: the driver returned a result that is not JSON;
//     report it rather than retrying unchanged.
const (
	CodeDriverFailed        = "CUA_DRIVER_FAILED"
	CodeDriverInvalidResult = "CUA_DRIVER_INVALID_RESULT"
)

// Codes is the closed error-code list (DSH `CUA_DRIVER_ERROR_CODES`).
var Codes = []string{CodeDriverFailed, CodeDriverInvalidResult}

// CuaDriverError is a Cua Driver failure carrying a stable code; the driver's
// own error is its cause (DSH `class CuaDriverError extends HarnessError`).
type CuaDriverError struct {
	*dsherror.HarnessError
}

// NewCuaDriverError builds the error with DSH's class name.
func NewCuaDriverError(message, code string, cause error) *CuaDriverError {
	return &CuaDriverError{HarnessError: dsherror.Named("CuaDriverError", message, code, cause)}
}

// ErrorCode is the failure class consumers route on.
func (e *CuaDriverError) ErrorCode() string { return e.Code }
