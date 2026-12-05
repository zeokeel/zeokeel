// Port of DSH packages/core/session/src/fork-error.ts.

package session

import "errors"

// SessionForkErrorCode is a rejection code for session forking.
type SessionForkErrorCode string

// Fork rejection codes.
const (
	ForkSessionNotFound      SessionForkErrorCode = "SESSION_NOT_FOUND"
	ForkSessionNotLive       SessionForkErrorCode = "SESSION_NOT_LIVE"
	ForkSessionAlreadyExists SessionForkErrorCode = "SESSION_ALREADY_EXISTS"
	ForkInvalidBoundary      SessionForkErrorCode = "INVALID_BOUNDARY"
)

// SessionForkError is the typed error for session fork rejections.
type SessionForkError struct {
	Message string
	Code    SessionForkErrorCode
}

func (e *SessionForkError) Error() string { return e.Message }

// Name is the DSH error class name.
func (e *SessionForkError) Name() string { return "SessionForkError" }

// AsSessionForkError extracts a *SessionForkError from err's chain.
func AsSessionForkError(err error) (*SessionForkError, bool) {
	var target *SessionForkError
	ok := errors.As(err, &target)
	return target, ok
}
