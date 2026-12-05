// Port of DSH packages/experimental/translator/src/error.ts.
//
// Safe translation diagnostics that never include submitted text or response
// bodies.

package translator

import "errors"

// TranslationError is a provider failure or configured request/response limit
// rejection (DSH `TranslationError`, name `TranslationError`).
type TranslationError struct {
	// Code is the failure classification independent of localized UI wording.
	Code TranslationErrorCode
	// Message is the diagnostic without source text or provider response content.
	Message string
}

// NewTranslationError builds a TranslationError.
func NewTranslationError(code TranslationErrorCode, message string) *TranslationError {
	return &TranslationError{Code: code, Message: message}
}

// Name is the JS error name.
func (e *TranslationError) Name() string { return "TranslationError" }

// Error is the diagnostic message.
func (e *TranslationError) Error() string { return e.Message }

// AsTranslationError finds a *TranslationError in err's chain.
func AsTranslationError(err error) (*TranslationError, bool) {
	var target *TranslationError
	if errors.As(err, &target) {
		return target, true
	}
	return nil, false
}
