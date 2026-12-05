// Port of DSH packages/experimental/speech-to-text/src/failure.ts.
//
// Classified provider failures that Consumers report without parsing provider
// messages.

package speechtotext

// SpeechTranscriptionError is an expected recognition failure; its Code
// selects localized guidance and Message stays a Host diagnostic.
type SpeechTranscriptionError struct {
	// Code is the failure class that Consumers localize.
	Code SpeechFailureCode
	// Message is a Host diagnostic without credentials or audio.
	Message string
	// Cause is the optional underlying cause.
	Cause error
}

// NewSpeechTranscriptionError builds a classified failure.
func NewSpeechTranscriptionError(code SpeechFailureCode, message string, cause error) *SpeechTranscriptionError {
	return &SpeechTranscriptionError{Code: code, Message: message, Cause: cause}
}

func (e *SpeechTranscriptionError) Error() string { return e.Message }

// Unwrap returns the underlying cause.
func (e *SpeechTranscriptionError) Unwrap() error { return e.Cause }

// ErrorName is the DSH error `name`.
func (e *SpeechTranscriptionError) ErrorName() string { return "SpeechTranscriptionError" }
