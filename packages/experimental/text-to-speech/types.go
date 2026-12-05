// Port of DSH packages/experimental/text-to-speech/src/types.ts.
//
// Provider-neutral speech synthesis inputs, audio facts, and registration
// metadata.

package texttospeech

import (
	"context"
	"encoding/json"
)

// SynthesisProviderID is the configured identity of one synthesis provider.
type SynthesisProviderID string

// SynthesisAudioFormat is the one audio encoding every provider streams:
// headerless signed 16-bit little-endian PCM, one channel.
type SynthesisAudioFormat struct {
	// Encoding is always `pcm-s16le`.
	Encoding string `json:"encoding"`
	// SampleRate is samples per second.
	SampleRate int `json:"sampleRate"`
}

// EncodingPCMS16LE is the only SynthesisAudioFormat encoding.
const EncodingPCMS16LE = "pcm-s16le"

// Provider locations.
const (
	LocationHostLocal = "host-local"
	LocationCloud     = "cloud"
)

// SynthesisProviderInfo are public provider facts; credentials and endpoints
// are excluded.
type SynthesisProviderInfo struct {
	ID   SynthesisProviderID `json:"id"`
	Name string              `json:"name"`
	// Location is `host-local` or `cloud`.
	Location string               `json:"location"`
	Audio    SynthesisAudioFormat `json:"audio"`
	// MaxCharacters is the longest text, in UTF-16 code units, that one
	// synthesis call accepts.
	MaxCharacters int `json:"maxCharacters"`
	// Voices are the ids of the voices the provider speaks with, in menu
	// order; never empty, and the first is its default.
	Voices []string `json:"voices"`
}

// SynthesisUnavailableReason is why a provider refuses text until the user
// acts. `sign-in-required`: neither a DeepSeek account sign-in nor a DeepSeek
// API key is available.
type SynthesisUnavailableReason = string

// ReasonSignInRequired is the only SynthesisUnavailableReason.
const ReasonSignInRequired SynthesisUnavailableReason = "sign-in-required"

// Availability phases.
const (
	PhaseReady       = "ready"
	PhaseUnavailable = "unavailable"
	PhaseFailed      = "failed"
)

// SynthesisAvailability is whether a provider synthesizes now; `failed`
// carries a Host diagnostic for a configuration that does not resolve. It is
// DSH's union: Reason is set for `unavailable`, Message for `failed`.
type SynthesisAvailability struct {
	Phase   string
	Reason  SynthesisUnavailableReason
	Message string
}

// Ready is `{ phase: 'ready' }`.
func Ready() SynthesisAvailability { return SynthesisAvailability{Phase: PhaseReady} }

// Unavailable is `{ phase: 'unavailable', reason }`.
func Unavailable(reason SynthesisUnavailableReason) SynthesisAvailability {
	return SynthesisAvailability{Phase: PhaseUnavailable, Reason: reason}
}

// Failed is `{ phase: 'failed', message }`.
func Failed(message string) SynthesisAvailability {
	return SynthesisAvailability{Phase: PhaseFailed, Message: message}
}

// MarshalJSON writes exactly the members of the union variant.
func (a SynthesisAvailability) MarshalJSON() ([]byte, error) {
	switch a.Phase {
	case PhaseUnavailable:
		return json.Marshal(struct {
			Phase  string `json:"phase"`
			Reason string `json:"reason"`
		}{a.Phase, a.Reason})
	case PhaseFailed:
		return json.Marshal(struct {
			Phase   string `json:"phase"`
			Message string `json:"message"`
		}{a.Phase, a.Message})
	}
	return json.Marshal(struct {
		Phase string `json:"phase"`
	}{a.Phase})
}

// SynthesisAvailabilitySource is provider-owned availability; a provider
// without one is always ready.
type SynthesisAvailabilitySource interface {
	// Snapshot returns the latest state.
	Snapshot() SynthesisAvailability
	// Subscribe registers a state invalidation callback and returns its
	// disposer.
	Subscribe(listener func()) func()
}

// SynthesisProviderView is provider facts, its current availability, and the
// voice preference applied to it.
type SynthesisProviderView struct {
	SynthesisProviderInfo
	Availability SynthesisAvailability `json:"availability"`
	// Voice of a synthesis through this provider that names none: the saved
	// voice while the provider offers it, else its default.
	Voice string `json:"voice"`
}

// SynthesisSnapshot is one consistent observation of the provider roster and
// the configured selection.
type SynthesisSnapshot struct {
	Providers []SynthesisProviderView `json:"providers"`
	// Selected is the configured provider id; it may name no registered
	// provider.
	Selected SynthesisProviderID `json:"selected"`
}

// SynthesisSelectionPatch is a saved preference change; the voice must be one
// the selected provider offers.
type SynthesisSelectionPatch struct {
	Voice string `json:"voice"`
}

// SynthesisFailureCode is a stable synthesis failure class that Consumers
// localize. `sign-in-required` needs a new sign-in; `api-key-invalid` needs
// another API key; `rate-limited`, `timeout` and `service-error` allow a later
// retry; `service-unavailable` and `quota-exceeded`, an exhausted balance or
// allowance, last until the service recovers or the balance is restored;
// `text-rejected` needs different text.
type SynthesisFailureCode = string

// Failure codes.
const (
	FailureSignInRequired     SynthesisFailureCode = "sign-in-required"
	FailureAPIKeyInvalid      SynthesisFailureCode = "api-key-invalid"
	FailureRateLimited        SynthesisFailureCode = "rate-limited"
	FailureQuotaExceeded      SynthesisFailureCode = "quota-exceeded"
	FailureServiceUnavailable SynthesisFailureCode = "service-unavailable"
	FailureTextRejected       SynthesisFailureCode = "text-rejected"
	FailureTimeout            SynthesisFailureCode = "timeout"
	FailureServiceError       SynthesisFailureCode = "service-error"
)

// SynthesisInput is plain text to speak and the voice that speaks it; markup
// is spoken as written.
type SynthesisInput struct {
	Text string
	// Voice is one of the provider's Info.Voices.
	Voice string
}

// AudioStream is the Go spelling of DSH's `AsyncIterator<Uint8Array>`: Next
// pulls the next chunk (done once the audio ended), Close is the iterator's
// `return()` that ends the stream early. Chunks split the byte stream at
// arbitrary positions, and audio already returned stays valid when a later
// pull fails.
type AudioStream interface {
	Next() (chunk []byte, done bool, err error)
	Close() error
}

// NewAudioStream builds an AudioStream from a pull function and an optional
// close function (nil: an iterator without `return`).
func NewAudioStream(next func() ([]byte, bool, error), close func() error) AudioStream {
	return &funcStream{next: next, close: close}
}

type funcStream struct {
	next  func() ([]byte, bool, error)
	close func() error
}

func (s *funcStream) Next() ([]byte, bool, error) { return s.next() }

func (s *funcStream) Close() error {
	if s.close == nil {
		return nil
	}
	return s.close()
}

// SynthesisProvider is one replaceable synthesizer. It owns its availability,
// execution, and cancellation. Its pointer is its identity: a spec pins the
// exact registered provider.
type SynthesisProvider struct {
	Info SynthesisProviderInfo
	// Availability is nil for a provider that is always ready.
	Availability SynthesisAvailabilitySource
	// Synthesize speaks one text as a stream of audio in Info.Audio. ctx is
	// the caller or registration cancellation; it ends the provider's I/O
	// even while no pull is waiting. A pull fails with a
	// *SpeechSynthesisError for a classified failure. The stream must not
	// start work before its first pull (DSH async generators are lazy).
	Synthesize func(ctx context.Context, input SynthesisInput) AudioStream
}

// SynthesisRequest is caller input before the configured provider and the
// saved voice are applied.
type SynthesisRequest struct {
	Text string
	// Voice of the configured provider; nil selects that provider's `voice`
	// in the snapshot.
	Voice *string
}

// SynthesisSpec is resolved input; it pins the exact registered provider,
// including its lifetime.
type SynthesisSpec struct {
	SynthesisInput
	Provider *SynthesisProvider
}
