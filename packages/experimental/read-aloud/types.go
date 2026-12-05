// Port of DSH packages/experimental/read-aloud/src/types.ts.
//
// JSON-safe inputs and results of the experimental read-aloud Remote
// namespace (field names and shapes per lib/typert.remote-client.js).

package readaloud

// RemoteError codes (DSH RemoteErrorDetailsMap).
const (
	// ErrMessageNotFound: the Session holds no assistant message with the
	// requested identity.
	ErrMessageNotFound = "readAloud/message-not-found"
	// ErrStalePlan: the requested range is no segment of the message, or
	// the provider no longer offers the plan's voice, under the current
	// configuration; a new plan resolves it.
	ErrStalePlan = "readAloud/stale-plan"
	// ErrSynthesisFailed: synthesis did not complete; `code` is present when
	// the provider classified the failure.
	ErrSynthesisFailed = "readAloud/synthesis-failed"
)

// Read-aloud states.
const (
	StateReady          = "ready"
	StateSignInRequired = "sign-in-required"
	StateUnavailable    = "unavailable"
)

// ReadAloudStatus is whether a reading can start now, and the voices to
// choose from. `sign-in-required`: neither a DeepSeek account sign-in nor a
// DeepSeek API key is available. `unavailable`: the configured provider is
// not registered or its settings do not resolve.
type ReadAloudStatus struct {
	State string `json:"state"`
	// Synthesis is the voices and audio rate of the configured provider;
	// absent while it is not registered.
	Synthesis *SynthesisFacts `json:"synthesis,omitempty"`
}

// SynthesisFacts is what the configured provider speaks with.
type SynthesisFacts struct {
	// Voices are voice ids in menu order; never empty.
	Voices []string `json:"voices"`
	// Voice a reading started now uses; one of Voices.
	Voice string `json:"voice"`
	// SampleRate is samples per second of the 16-bit mono PCM that
	// `synthesize` and `sample` stream.
	SampleRate int `json:"sampleRate"`
}

// VoiceSelection is the saved voice preference; Voice is one of
// SynthesisFacts.Voices.
type VoiceSelection struct {
	Voice string `json:"voice"`
}

// SampleRequest is one audition of a voice.
type SampleRequest struct {
	// Voice is one of SynthesisFacts.Voices.
	Voice string `json:"voice"`
	// Language of the Host's sample sentence, such as `zh`; a language
	// without one hears the English sentence.
	Language string `json:"language"`
}

// ReadingTarget is one finalized assistant message.
type ReadingTarget struct {
	SessionID string `json:"sessionId"`
	MessageID string `json:"messageId"`
}

// ReadingSegment is a half-open range of UTF-16 code units in the message's
// read-aloud text; one synthesis request speaks it.
type ReadingSegment = TextRange

// ReadingPlan is how to read one message: its position in the Session log,
// its segments, and the pacing and audio facts.
type ReadingPlan struct {
	// Seq is the Session event sequence number of the message; `synthesize`
	// reads the message there.
	Seq int `json:"seq"`
	// Segments in reading order; empty when the message holds no readable
	// text.
	Segments []ReadingSegment `json:"segments"`
	// DispatchBelowMs: the next segment is requested once this many
	// milliseconds of received audio, or fewer, remain unplayed.
	DispatchBelowMs float64 `json:"dispatchBelowMs"`
	// SampleRate is samples per second of the 16-bit mono PCM that
	// `synthesize` streams.
	SampleRate int `json:"sampleRate"`
	// Voice that speaks every segment of this reading, fixed when the plan
	// is made.
	Voice string `json:"voice"`
}

// SegmentRequest is one segment of a plan.
type SegmentRequest struct {
	// Seq is ReadingPlan.Seq of the plan the segment came from.
	Seq float64 `json:"seq"`
	// Voice is ReadingPlan.Voice of that plan.
	Voice     string  `json:"voice"`
	SessionID string  `json:"sessionId"`
	MessageID string  `json:"messageId"`
	Start     float64 `json:"start"`
	End       float64 `json:"end"`
}

// AudioFrame is a run of whole 16-bit little-endian mono PCM samples.
type AudioFrame struct {
	// PCM is the base64 of the samples.
	PCM string `json:"pcm"`
}
