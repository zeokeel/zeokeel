// Port of DSH packages/compaction/compaction/src/types.ts.
//
// Compaction vocabulary: the result type and the `compaction/*` session
// events. Those events record the lock and summary inputs without entering
// the surface; a separate replacement `user/message` carries the summary.

package compaction

import (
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
	RawOutput []llm.ContentBlock `json:"rawOutput,omitempty"`
	// LlmStreamCall marks a call through this context's LLM seam.
	LlmStreamCall bool `json:"llmStreamCall,omitempty"`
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
