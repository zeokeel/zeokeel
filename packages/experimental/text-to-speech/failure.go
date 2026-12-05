// Port of DSH packages/experimental/text-to-speech/src/failure.ts.
//
// Classified provider failures that Consumers report without parsing provider
// messages.

package texttospeech

// SpeechSynthesisError is an expected synthesis failure; its Code selects
// localized guidance and Message stays a Host diagnostic.
type SpeechSynthesisError struct {
	// Code is the failure class that Consumers localize.
	Code SynthesisFailureCode
	// Message is the Host diagnostic without credentials or the spoken text.
	Message string
	// Cause is the optional underlying cause.
	Cause error
}

// NewSpeechSynthesisError builds a classified failure (DSH
// `new SpeechSynthesisError(code, message, { cause })`).
func NewSpeechSynthesisError(code SynthesisFailureCode, message string, cause error) *SpeechSynthesisError {
	return &SpeechSynthesisError{Code: code, Message: message, Cause: cause}
}

// ErrorName is the JavaScript `name` of the error.
func (*SpeechSynthesisError) ErrorName() string { return "SpeechSynthesisError" }

func (e *SpeechSynthesisError) Error() string { return e.Message }

// Unwrap exposes the cause.
func (e *SpeechSynthesisError) Unwrap() error { return e.Cause }
