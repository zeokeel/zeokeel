// Port of DSH packages/compaction/compaction-tool-result-pruner/src/types.ts.

package compactiontoolresultpruner

import (
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// ToolResultPruneConfig is the character-budget policy for deterministic
// tool-result pruning (nil fields take the defaults).
type ToolResultPruneConfig struct {
	// ThresholdChars prunes when total text exceeds this many Unicode code
	// points (default 8192).
	ThresholdChars *int `json:"thresholdChars"`
	// HeadChars is the maximum leading Unicode code points retained
	// (default 4096).
	HeadChars *int `json:"headChars"`
	// TailChars is the maximum trailing Unicode code points retained
	// (default 1024).
	TailChars *int `json:"tailChars"`
}

// ResolvedConfig is the validated, detached pruning configuration.
type ResolvedConfig struct {
	ThresholdChars int
	HeadChars      int
	TailChars      int
}

// PrunedEntry is the cited source event and size accounting for one landed
// surface replacement.
type PrunedEntry struct {
	// OriginalSeq is the full-fidelity tool-result event shadowed by the
	// replacement.
	OriginalSeq session.SessionSeq
	// ReplacementSeq is the newly appended pruned tool-result event.
	ReplacementSeq session.SessionSeq
	// CallID is the tool call shared by the original and replacement.
	CallID llm.ToolCallID
	// CharsBefore is the original text size in Unicode code points.
	CharsBefore int
	// CharsAfter is the replacement text size in Unicode code points.
	CharsAfter int
}

// PruneResult is the aggregate outcome of one stable-surface pruning pass.
type PruneResult struct {
	// Pruned are the replacements in the snapshotted surface order.
	Pruned []PrunedEntry
	// CharsRemoved is the total Unicode code points removed.
	CharsRemoved int
}
