// Port of DSH packages/experimental/api-speech-to-text/src/types.ts.
//
// JSON-safe inputs and results of the experimental speech Remote namespace.

package apispeechtotext

import (
	speechtotext "github.com/zeokeel/zeokeel/packages/experimental/speech-to-text"
)

// RemoteError codes of the speech namespace (DSH `RemoteErrorDetailsMap`).
const (
	// CodeInvalidAudio: audio encoding or intake limits prevented
	// transcription; details `{ reason }`.
	CodeInvalidAudio = "speech/invalid-audio"
	// CodeTranscriptionFailed: the selected provider rejected transcription;
	// details `{ reason, code? }`, `code` present when the provider
	// classified the failure.
	CodeTranscriptionFailed = "speech/transcription-failed"
)

// TranscriptionRequest is a complete recording submitted for transcription,
// separate from Session admission.
type TranscriptionRequest struct {
	AudioBase64 string `json:"audioBase64"`
	// ProviderID and Language are nil when omitted.
	ProviderID *string `json:"providerId,omitempty"`
	Language   *string `json:"language,omitempty"`
}

// SpeechCatalog is the current provider choices and audio intake limits.
type SpeechCatalog struct {
	speechtotext.SpeechSnapshot
	MaxAudioBytes      float64 `json:"maxAudioBytes"`
	MaxDurationSeconds float64 `json:"maxDurationSeconds"`
}
