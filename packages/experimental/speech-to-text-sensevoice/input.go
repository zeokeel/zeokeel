// Port of DSH packages/experimental/speech-to-text-sensevoice/src/input.ts.
//
// SenseVoice language support and input failures that leave native inference
// untouched.

package speechtotextsensevoice

import (
	"slices"

	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
)

// Languages are the language hints accepted by both provider metadata and
// native inference.
var Languages = []string{"auto", "zh", "en", "yue", "ja", "ko"}

// SpeechInputError is a request rejected before native inference; the loaded
// worker remains reusable.
type SpeechInputError struct {
	Message string
	Cause   error
}

func (e *SpeechInputError) Error() string { return e.Message }

// Unwrap returns the validation cause.
func (e *SpeechInputError) Unwrap() error { return e.Cause }

// ValidateInput validates a recording before touching the native recognizer
// and returns its duration in seconds; invalid inputs fail with
// SpeechInputError.
func ValidateInput(audio []byte, language string, maxAudioBytes float64) (float64, error) {
	if !slices.Contains(Languages, language) {
		return 0, &SpeechInputError{Message: "Unsupported SenseVoice language"}
	}
	if float64(len(audio)) > maxAudioBytes {
		return 0, &SpeechInputError{Message: "Speech audio exceeds the worker byte limit"}
	}
	seconds, err := speechtotext.ValidateWave(audio, maxAudioBytes/32000)
	if err != nil {
		return 0, &SpeechInputError{Message: "Invalid speech WAV", Cause: err}
	}
	return seconds, nil
}
