// Port of DSH packages/compaction/compaction/src/checkpoint.ts.
//
// Compaction checkpoint source: the correlated constructor and type every
// backend uses for its replacement user message, plus the predicate that
// recognizes persisted checkpoints.

package compaction

import (
	"encoding/json"

	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// SourceCompactCheckpoint is the checkpoint MessageSource kind.
const SourceCompactCheckpoint = "compact-checkpoint"

// CompactionCheckpointSource is the message source carried by a concrete
// compaction checkpoint.
type CompactionCheckpointSource struct {
	Kind            string             `json:"kind"`
	CompactionID    CompactionId       `json:"compactionId"`
	SourceCommandID commands.CommandId `json:"sourceCommandId,omitempty"`
}

// CompactCheckpointSource creates a checkpoint source correlated with one
// compaction transaction; sourceCommandID "" means none.
func CompactCheckpointSource(compactionID CompactionId, sourceCommandID commands.CommandId) llm.MessageSource {
	raw, _ := json.Marshal(CompactionCheckpointSource{Kind: SourceCompactCheckpoint, CompactionID: compactionID, SourceCommandID: sourceCommandID})
	return llm.MessageSource{Kind: SourceCompactCheckpoint, Raw: raw}
}

// IsCompactCheckpointSource tests whether a persisted message source
// identifies a compaction checkpoint.
func IsCompactCheckpointSource(source llm.MessageSource) bool {
	return source.Kind == SourceCompactCheckpoint
}

// DecodeCompactCheckpointSource reads a checkpoint source's fields; ok false
// when source is not a checkpoint.
func DecodeCompactCheckpointSource(source llm.MessageSource) (CompactionCheckpointSource, bool) {
	if !IsCompactCheckpointSource(source) {
		return CompactionCheckpointSource{}, false
	}
	var out CompactionCheckpointSource
	if err := json.Unmarshal(source.Raw, &out); err != nil {
		return CompactionCheckpointSource{}, false
	}
	return out, true
}
