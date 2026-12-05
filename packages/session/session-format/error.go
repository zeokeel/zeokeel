// Port of DSH packages/session/session-format/src/error.ts.

package sessionformat

import (
	"errors"
	"fmt"
)

// Error is raised when a durable Session artifact cannot be restored or
// migrated losslessly (`SessionFormatError`).
type Error struct {
	Message string
	Cause   error
}

func (e *Error) Error() string { return e.Message }

// Unwrap returns the cause.
func (e *Error) Unwrap() error { return e.Cause }

// Name returns the DSH error name.
func (e *Error) Name() string { return "SessionFormatError" }

// UnsupportedMigrationError is a readable artifact whose released source policy
// has no supported migration (`SessionFormatUnsupportedMigrationError`, a
// subclass of SessionFormatError in DSH; see IsSessionFormatError).
type UnsupportedMigrationError struct {
	Message string
	Cause   error
}

func (e *UnsupportedMigrationError) Error() string { return e.Message }

// Unwrap returns the cause.
func (e *UnsupportedMigrationError) Unwrap() error { return e.Cause }

// Name returns the DSH error name.
func (e *UnsupportedMigrationError) Name() string { return "SessionFormatUnsupportedMigrationError" }

// Errorf builds a SessionFormatError.
func Errorf(format string, args ...any) *Error {
	return &Error{Message: fmt.Sprintf(format, args...)}
}

// Unsupportedf builds a SessionFormatUnsupportedMigrationError.
func Unsupportedf(format string, args ...any) *UnsupportedMigrationError {
	return &UnsupportedMigrationError{Message: fmt.Sprintf(format, args...)}
}

// IsSessionFormatError reports `error instanceof SessionFormatError` (true for
// both error classes).
func IsSessionFormatError(err error) bool {
	var a *Error
	var b *UnsupportedMigrationError
	return errors.As(err, &a) || errors.As(err, &b)
}

// IsUnsupportedMigration reports `error instanceof SessionFormatUnsupportedMigrationError`.
func IsUnsupportedMigration(err error) bool {
	var b *UnsupportedMigrationError
	return errors.As(err, &b)
}

// asSessionFormatError keeps a SessionFormatError (either class) as is.
func asSessionFormatError(err error) (error, bool) {
	var a *Error
	if errors.As(err, &a) && error(a) == err {
		return err, true
	}
	var b *UnsupportedMigrationError
	if errors.As(err, &b) && error(b) == err {
		return err, true
	}
	return nil, false
}
