// Port of DSH packages/spill/spill/src/types.ts.
//
// Vocabulary for the spill storage Service Definition.

package spill

import (
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// SpillLocator is the opaque model-facing handle for one spilled artifact.
// Consumers render it with SpillRef.RetrievalHint, but do not parse it.
type SpillLocator string

// SpillOwner is the save-time storage namespace for a spilled artifact.
type SpillOwner struct {
	SessionID session.SessionID `json:"sessionId"`
}

// Spill source kinds.
const (
	SourceTool             = "tool"
	SourceSessionReference = "session-reference"
)

// SpillSource is the producer of a spilled artifact: Kind "tool" (ToolName,
// CallID, Label) or "session-reference" (SessionID, Label). Descriptive
// only, never access control.
type SpillSource struct {
	Kind      string            `json:"kind"`
	ToolName  string            `json:"toolName,omitempty"`
	CallID    llm.ToolCallID    `json:"callId,omitempty"`
	SessionID session.SessionID `json:"sessionId,omitempty"`
	Label     string            `json:"label"`
}

// SaveTextSpill is one request to persist text to a spill artifact.
type SaveTextSpill struct {
	Owner  SpillOwner  `json:"owner"`
	Source SpillSource `json:"source"`
	// SuggestedName is a caller-suggested base name; the backend sanitizes it.
	SuggestedName string `json:"suggestedName"`
	// Content is the full text to persist (UTF-8).
	Content string `json:"content"`
}

// SpillRef is a saved spill artifact: its locator, byte length, and
// backend-specific retrieval guidance.
type SpillRef struct {
	Locator       SpillLocator `json:"locator"`
	Bytes         int          `json:"bytes"`
	RetrievalHint string       `json:"retrievalHint"`
}
