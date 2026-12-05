// Port of DSH packages/util/error/src/index.ts.
//
// Harness error base with a stable machine-routable code and chained cause.
// Package errors build on it so tool results and replay can retain failure
// class.

package dsherror

import "errors"

// HarnessError is the base for all harness errors. It carries a Code (stable,
// programmatic — e.g. `NO_ADAPTER`, `INVALID_ARGS`) distinct from the
// human-readable Message, and supports cause chaining through Unwrap.
//
// DSH's `name` defaults to the constructing subclass name; Go has no
// subclasses, so a package error embeds *HarnessError and sets Name to its own
// type name (New leaves it "HarnessError").
type HarnessError struct {
	// Name is the error class name (DSH `error.name`).
	Name string
	// Code is the stable machine-routable failure class (e.g. `RATE_LIMIT`);
	// route on this, never by parsing Message.
	Code string
	// Message is the human-readable message.
	Message string
	// Cause is the chained cause (DSH `ErrorOptions.cause`); may be nil.
	Cause error
}

// New builds a direct HarnessError (DSH `new HarnessError(message, code, { cause })`).
func New(message, code string, cause error) *HarnessError {
	return &HarnessError{Name: "HarnessError", Code: code, Message: message, Cause: cause}
}

// Named builds a HarnessError whose Name is a derived error class (DSH
// `class X extends HarnessError`, where `name` becomes `X`).
func Named(name, message, code string, cause error) *HarnessError {
	return &HarnessError{Name: name, Code: code, Message: message, Cause: cause}
}

// Error returns the message (JS `error.message`).
func (e *HarnessError) Error() string { return e.Message }

// Unwrap exposes the cause to errors.Is / errors.As.
func (e *HarnessError) Unwrap() error { return e.Cause }

// ErrorCode returns the stable code; it implements Coded.
func (e *HarnessError) ErrorCode() string { return e.Code }

// ErrorName returns the class name.
func (e *HarnessError) ErrorName() string { return e.Name }

// Coded is satisfied by *HarnessError and by every type embedding it, so
// callers can route on the code of a package error without knowing its type.
type Coded interface {
	error
	ErrorCode() string
}

// CodeOf returns the code of the first Coded error in err's chain (the Go
// spelling of DSH's `error instanceof HarnessError ? error.code : …`).
func CodeOf(err error) (string, bool) {
	var coded Coded
	if errors.As(err, &coded) {
		return coded.ErrorCode(), true
	}
	return "", false
}
