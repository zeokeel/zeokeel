// Port of DSH packages/compaction/compaction/src/types.ts.
//
// Compaction vocabulary: the result type and the `compaction/*` session
// events. Those events record the lock and summary inputs without entering
// the surface; a separate replacement `user/message` carries the summary.

package compaction

import (
	"encoding/json"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// The `compaction/*` Session events (log-only).
const (
	// EventStart marks the start of a compaction and holds the lock until
	// `compaction/end`.
	EventStart = "compaction/start"
	// EventSummary is the completed summary, its inputs and its model call
	// facts; the immediately following `user/message` shadows the range.
	EventSummary = "compaction/summary"
	// EventEnd marks the end of a compaction and releases the lock.
	EventEnd = "compaction/end"
	// EventPrune is the shadow price of one model-free prune replacement.
	EventPrune = "compaction/prune"
)

// ShadowedRange is the surface-boundary pair of a replaced range (a
// surface-position span, not a numeric seq interval).
type ShadowedRange struct {
	Start session.SessionSeq `json:"start"`
	End   session.SessionSeq `json:"end"`
}

// StartData is the `compaction/start` payload. Turn nil identifies a
// standalone manual transaction between turns.
type StartData struct {
	CompactionID    CompactionId       `json:"compactionId"`
	SourceCommandID commands.CommandId `json:"sourceCommandId,omitempty"`
	Turn            *int               `json:"turn"`
}

// SummaryData is the `compaction/summary` payload. LlmStreamCall true
// identifies exactly one call through this context's `ctx.llm.stream()` and
// then RawOutput is required.
type SummaryData struct {
	CompactionID       CompactionId         `json:"compactionId"`
	SourceCommandID    commands.CommandId   `json:"sourceCommandId,omitempty"`
	Summary            []llm.ContentBlock   `json:"summary"`
	ShadowedRange      ShadowedRange        `json:"shadowedRange"`
	ShadowedSeqs       []session.SessionSeq `json:"shadowedSeqs"`
	ShadowedTokenCount float64              `json:"shadowedTokenCount"`
	// Provider is the provider route that wrote the summary.
	Provider string `json:"provider"`
	// Model is the model that wrote the summary.
	Model string `json:"model"`
	// MaxTokens is the generation cap the summarize call sent, when one applied.
	MaxTokens *int `json:"maxTokens,omitempty"`
	// Usage is the provider-reported usage of the summarization request.
	Usage *llm.TokenUsage `json:"usage,omitempty"`
	// RawOutput is the complete provider output before the safe projection.
	//
	// DSH's discriminated union makes it non-optional when LlmStreamCall is
	// set, so MarshalJSON always writes the key in that arm: an `omitempty`
	// here would emit `llmStreamCall: true` with no `rawOutput`, which the
	// session-format validator rejects (the log would refuse its own replay).
	RawOutput []llm.ContentBlock `json:"rawOutput,omitempty"`
	// LlmStreamCall marks a call through this context's LLM seam. It is
	// omitted entirely on the unmarked arm (DSH `llmStreamCall?: never`).
	LlmStreamCall bool `json:"llmStreamCall,omitempty"`
}

// summaryDataWire is SummaryData with the union's arm chosen by LlmStreamCall.
type summaryDataWire struct {
	CompactionID       CompactionId         `json:"compactionId"`
	SourceCommandID    commands.CommandId   `json:"sourceCommandId,omitempty"`
	Summary            []llm.ContentBlock   `json:"summary"`
	ShadowedRange      ShadowedRange        `json:"shadowedRange"`
	ShadowedSeqs       []session.SessionSeq `json:"shadowedSeqs"`
	ShadowedTokenCount float64              `json:"shadowedTokenCount"`
	Provider           string               `json:"provider"`
	Model              string               `json:"model"`
	MaxTokens          *int                 `json:"maxTokens,omitempty"`
	Usage              *llm.TokenUsage      `json:"usage,omitempty"`
	// RawOutput has no omitempty: in the marked arm it is a required member
	// (DSH `rawOutput: ContentBlock[]`), and an empty ContentBlock[] must
	// still appear. MarshalJSON clears it in the unmarked arm instead.
	RawOutput *[]llm.ContentBlock `json:"rawOutput,omitempty"`
	// LlmStreamCall is *bool so the absent arm can be expressed.
	LlmStreamCall *bool `json:"llmStreamCall,omitempty"`
}

// MarshalJSON writes the `compaction/summary` payload as DSH's discriminated
// union: `llmStreamCall: true` always carries `rawOutput` (empty list is a
// value), and the unmarked arm omits `llmStreamCall` entirely.
func (s SummaryData) MarshalJSON() ([]byte, error) {
	wire := summaryDataWire{
		CompactionID:       s.CompactionID,
		SourceCommandID:    s.SourceCommandID,
		Summary:            s.Summary,
		ShadowedRange:      s.ShadowedRange,
		ShadowedSeqs:       s.ShadowedSeqs,
		ShadowedTokenCount: s.ShadowedTokenCount,
		Provider:           s.Provider,
		Model:              s.Model,
		MaxTokens:          s.MaxTokens,
		Usage:              s.Usage,
	}
	if s.LlmStreamCall {
		marked := true
		wire.LlmStreamCall = &marked
		// The marked arm's rawOutput is required; a nil slice is still a
		// ContentBlock[] (empty), never a missing key and never null.
		raw := s.RawOutput
		if raw == nil {
			raw = []llm.ContentBlock{}
		}
		wire.RawOutput = &raw
	} else if len(s.RawOutput) > 0 {
		// The unmarked arm allows optional output from a remote summarizer.
		raw := s.RawOutput
		wire.RawOutput = &raw
	}
	return json.Marshal(wire)
}

// UnmarshalJSON reads either arm; absent `llmStreamCall` stays false.
func (s *SummaryData) UnmarshalJSON(data []byte) error {
	var wire summaryDataWire
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*s = SummaryData{
		CompactionID:       wire.CompactionID,
		SourceCommandID:    wire.SourceCommandID,
		Summary:            wire.Summary,
		ShadowedRange:      wire.ShadowedRange,
		ShadowedSeqs:       wire.ShadowedSeqs,
		ShadowedTokenCount: wire.ShadowedTokenCount,
		Provider:           wire.Provider,
		Model:              wire.Model,
		MaxTokens:          wire.MaxTokens,
		Usage:              wire.Usage,
		LlmStreamCall:      wire.LlmStreamCall != nil && *wire.LlmStreamCall,
	}
	if wire.RawOutput != nil {
		s.RawOutput = *wire.RawOutput
	}
	return nil
}

// EndData is the `compaction/end` payload; Error records an unsuccessful
// attempt.
type EndData struct {
	CompactionID    CompactionId       `json:"compactionId"`
	SourceCommandID commands.CommandId `json:"sourceCommandId,omitempty"`
	Turn            *int               `json:"turn"`
	Error           *string            `json:"error,omitempty"`
}

// PruneData is the `compaction/prune` payload.
type PruneData struct {
	ShadowedRange      ShadowedRange        `json:"shadowedRange"`
	ShadowedSeqs       []session.SessionSeq `json:"shadowedSeqs"`
	ShadowedTokenCount float64              `json:"shadowedTokenCount"`
}

// CompactionResult is the result of a successful compaction operation.
type CompactionResult struct {
	// CompactionID is shared by this compaction's complete durable lifecycle.
	CompactionID CompactionId `json:"compactionId"`
	// SourceCommandID is the human command that initiated it, when manual.
	SourceCommandID commands.CommandId `json:"sourceCommandId,omitempty"`
	// StartSeq is the seq of the appended `compaction/start` event.
	StartSeq session.SessionSeq `json:"startSeq"`
	// SummarySeq is the seq of the appended `compaction/summary` event.
	SummarySeq session.SessionSeq `json:"summarySeq"`
	// EndSeq is the seq of the appended `compaction/end` event.
	EndSeq session.SessionSeq `json:"endSeq"`
	// Summary is the summary content produced by the backend.
	Summary []llm.ContentBlock `json:"summary"`
	// ShadowedRange is the surface-boundary pair that was shadowed.
	ShadowedRange ShadowedRange `json:"shadowedRange"`
	// ShadowedSeqs are all shadowed surface nodes, in surface order.
	ShadowedSeqs []session.SessionSeq `json:"shadowedSeqs"`
	// ShadowedTokenCount is the estimated token count of the shadowed content.
	ShadowedTokenCount float64 `json:"shadowedTokenCount"`
}
