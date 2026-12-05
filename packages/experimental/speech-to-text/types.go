// Port of DSH packages/experimental/speech-to-text/src/types.ts (subpath
// export `@deepseek-ai/dsh-experimental-speech-to-text/types`).
//
// Provider-neutral speech transcription inputs and registration metadata.

package speechtotext

import (
	"bytes"
	"context"
	"encoding/json"
)

// SpeechProviderID is the configured identity of one transcription provider.
type SpeechProviderID = string

// SpeechSetupEstimate holds provider-specific planning estimates, not measured
// progress or guaranteed resource limits.
type SpeechSetupEstimate struct {
	RecommendedDiskBytes float64 `json:"recommendedDiskBytes"`
	ExpectedMemoryBytes  float64 `json:"expectedMemoryBytes"`
	MinimumMinutes       float64 `json:"minimumMinutes"`
	MaximumMinutes       float64 `json:"maximumMinutes"`
}

// SpeechProviderInfo is the public provider facts; credentials and filesystem
// paths are excluded.
type SpeechProviderInfo struct {
	ID       SpeechProviderID `json:"id"`
	Name     string           `json:"name"`
	Location string           `json:"location"`
	// Languages are the accepted language hints; must include `auto`, which a
	// provider receives for any other hint it does not list.
	Languages     []string             `json:"languages"`
	SetupEstimate *SpeechSetupEstimate `json:"setupEstimate,omitempty"`
	// DownloadSources are origins offered for an explicit preparation
	// download; omitted or empty when no choice applies.
	DownloadSources []string `json:"downloadSources,omitempty"`
}

// Provider locations.
const (
	LocationHostLocal = "host-local"
	LocationCloud     = "cloud"
)

// SpeechPreparationStepKind is one ordered resource-preparation operation:
// `check` | `model` | `vad` | `verify` | `load`.
type SpeechPreparationStepKind = string

// SpeechPreparationStep is one Host-owned operation; only its running state
// has a live elapsed clock.
type SpeechPreparationStep struct {
	Kind SpeechPreparationStepKind `json:"kind"`
	// Status is `pending` | `running` | `complete` | `failed` | `cancelled`.
	Status    string   `json:"status"`
	StartedAt *float64 `json:"startedAt,omitempty"`
}

// SpeechDownloadFailure is safe download diagnostics for localized
// preparation guidance; URLs omit credentials and query strings.
type SpeechDownloadFailure struct {
	Resource string `json:"resource"`
	Source   string `json:"source"`
	// Reason is `network` | `dns` | `timeout` | `certificate` | `http` |
	// `integrity` | `storage` | `unknown`.
	Reason string `json:"reason"`
	Code   string `json:"code,omitempty"`
	Status *int   `json:"status,omitempty"`
}

// SpeechUnavailableReason says why a provider refuses recordings until the
// user acts: `sign-in-required`.
type SpeechUnavailableReason = string

// ReasonSignInRequired: neither a DeepSeek account sign-in nor a DeepSeek API
// key is available.
const ReasonSignInRequired SpeechUnavailableReason = "sign-in-required"

// SpeechPreparationState is the Host-owned preparation state (DSH's
// phase-discriminated union); byte totals describe downloads, never
// estimated installation percentages. Only the fields of Phase's variant are
// serialized.
type SpeechPreparationState struct {
	// Phase is `unprepared` | `ready` | `standby` | `cancelled` |
	// `unavailable` | `downloading` | `checking` | `loading` | `waking` |
	// `cancelling` | `failed`.
	Phase string
	// Reason (unavailable).
	Reason SpeechUnavailableReason
	// Resource, CompletedBytes, TotalBytes (downloading).
	Resource       string
	CompletedBytes float64
	TotalBytes     *float64
	// StartedAt (checking, loading, waking, cancelling), epoch milliseconds.
	StartedAt float64
	// Message and Download (failed).
	Message  string
	Download *SpeechDownloadFailure
	Step     SpeechPreparationStepKind
	Steps    []SpeechPreparationStep
}

// Preparation phases.
const (
	PhaseUnprepared  = "unprepared"
	PhaseReady       = "ready"
	PhaseStandby     = "standby"
	PhaseCancelled   = "cancelled"
	PhaseUnavailable = "unavailable"
	PhaseDownloading = "downloading"
	PhaseChecking    = "checking"
	PhaseLoading     = "loading"
	PhaseWaking      = "waking"
	PhaseCancelling  = "cancelling"
	PhaseFailed      = "failed"
)

// HasStartedAt reports whether phase carries a startedAt clock.
func HasStartedAt(phase string) bool {
	return phase == PhaseChecking || phase == PhaseLoading || phase == PhaseWaking || phase == PhaseCancelling
}

// MarshalJSON writes the variant of Phase.
func (s SpeechPreparationState) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	field := func(name string, value any) {
		if b.Len() > 1 {
			b.WriteByte(',')
		}
		key, _ := json.Marshal(name)
		data, _ := json.Marshal(value)
		b.Write(key)
		b.WriteByte(':')
		b.Write(data)
	}
	field("phase", s.Phase)
	switch {
	case s.Phase == PhaseUnavailable:
		field("reason", s.Reason)
	case s.Phase == PhaseDownloading:
		field("resource", s.Resource)
		field("completedBytes", s.CompletedBytes)
		if s.TotalBytes != nil {
			field("totalBytes", *s.TotalBytes)
		}
	case HasStartedAt(s.Phase):
		field("startedAt", s.StartedAt)
	case s.Phase == PhaseFailed:
		field("message", s.Message)
		if s.Download != nil {
			field("download", s.Download)
		}
	}
	if s.Step != "" {
		field("step", s.Step)
	}
	if s.Steps != nil {
		field("steps", s.Steps)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// UnmarshalJSON reads any variant.
func (s *SpeechPreparationState) UnmarshalJSON(data []byte) error {
	var raw struct {
		Phase          string                  `json:"phase"`
		Reason         string                  `json:"reason"`
		Resource       string                  `json:"resource"`
		CompletedBytes float64                 `json:"completedBytes"`
		TotalBytes     *float64                `json:"totalBytes"`
		StartedAt      float64                 `json:"startedAt"`
		Message        string                  `json:"message"`
		Download       *SpeechDownloadFailure  `json:"download"`
		Step           string                  `json:"step"`
		Steps          []SpeechPreparationStep `json:"steps"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*s = SpeechPreparationState{Phase: raw.Phase, Reason: raw.Reason, Resource: raw.Resource,
		CompletedBytes: raw.CompletedBytes, TotalBytes: raw.TotalBytes, StartedAt: raw.StartedAt,
		Message: raw.Message, Download: raw.Download, Step: raw.Step, Steps: raw.Steps}
	return nil
}

// SpeechProviderView is the provider facts and its current resource
// readiness; independent of plugin activation.
type SpeechProviderView struct {
	SpeechProviderInfo
	Preparation SpeechPreparationState `json:"preparation"`
}

// SpeechAutomaticChoice is the reserved preference value selecting the first
// available provider of the configured automatic order.
const SpeechAutomaticChoice = "auto"

// SpeechSelection is the Host-persisted default selection captured when a
// recording starts.
type SpeechSelection struct {
	// Mode: `auto` follows the configured order; `explicit` keeps the user's
	// exact provider.
	Mode string `json:"mode"`
	// ProviderID is the provider that a recording started now uses.
	ProviderID SpeechProviderID `json:"providerId"`
	// Language is the saved language hint; a provider accepting only `auto`
	// receives `auto` instead.
	Language string `json:"language"`
}

// SpeechSelectionPatch is user intent: it updates only the preference fields
// explicitly changed (nil = unchanged).
type SpeechSelectionPatch struct {
	ProviderID *string `json:"providerId,omitempty"`
	Language   *string `json:"language,omitempty"`
}

// SpeechFailureCode is a stable recognition failure class Consumers localize:
// `sign-in-required` | `api-key-invalid` | `rate-limited` | `quota-exceeded` |
// `service-unavailable` | `invalid-audio` | `timeout` | `service-error`.
type SpeechFailureCode = string

// SpeechSnapshot is one consistent provider roster and default-selection
// observation.
type SpeechSnapshot struct {
	Providers []SpeechProviderView `json:"providers"`
	Selection SpeechSelection      `json:"selection"`
}

// SpeechPreparationOptions is the download choice for one preparation task;
// an empty DownloadSource keeps the provider's configured selection policy.
type SpeechPreparationOptions struct {
	// DownloadSource is one advertised origin; providers reject unavailable
	// sources and use a manual choice without fallback.
	DownloadSource string `json:"downloadSource,omitempty"`
}

// SpeechPreparation is the optional resource preparation controls. Providers
// without them are immediately usable.
type SpeechPreparation interface {
	// Snapshot returns the latest Host-owned state.
	Snapshot() SpeechPreparationState
	// Subscribe registers a state invalidation callback and returns its
	// disposer.
	Subscribe(listener func()) func()
	// Prepare starts or joins the current preparation task; page and
	// transport lifetimes do not own it. Providers reject changing the source
	// of active work.
	Prepare(options SpeechPreparationOptions) error
	// Cancel cancels preparation and returns after its resources settle.
	Cancel() error
}

// SpeechInput is a complete audio recording and an explicit language hint.
type SpeechInput struct {
	Audio []byte
	// Language is a hint the provider lists in `languages`.
	Language string
}

// Transcript is a final transcription; an empty text means no speech was
// recognized.
type Transcript struct {
	Text             string  `json:"text"`
	AudioSeconds     float64 `json:"audioSeconds"`
	InferenceSeconds float64 `json:"inferenceSeconds"`
}

// SpeechProvider is one replaceable recognizer. It owns preparation,
// execution, and cancellation. Its pointer is its registration identity.
type SpeechProvider struct {
	Info        SpeechProviderInfo
	Preparation SpeechPreparation
	// Transcribe recognizes one complete recording without submitting an
	// Agent message; signal is caller or registration cancellation, and
	// rejection follows resource cleanup.
	Transcribe func(input SpeechInput, signal context.Context) (Transcript, error)
}

// SpeechRequest is the caller selection before composition defaults are
// resolved; empty fields are omitted.
type SpeechRequest struct {
	Audio      []byte
	ProviderID SpeechProviderID
	Language   *string
}

// SpeechSpec is a resolved selection that pins the exact registered provider,
// including its lifetime.
type SpeechSpec struct {
	SpeechInput
	Provider *SpeechProvider
}
