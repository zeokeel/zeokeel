// Port of DSH packages/context/session-reference/src/types.ts.
//
// Public session-reference request, candidate, and preparation records.

package sessionreference

import (
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// SessionReferenceSource is the durable source-session attribution of one
// prepared cross-session context (`recall` context form).
type SessionReferenceSource struct {
	Kind       string                    `json:"kind"`
	Form       string                    `json:"form"`
	Version    int                       `json:"version"`
	References []SessionReferenceCapture `json:"references"`
}

// SessionReferenceCapture is one source's snapshot facts.
type SessionReferenceCapture struct {
	SessionID string `json:"sessionId"`
	Label     string `json:"label"`
	// CapturedFormatVersion is the source Session's format generation; nil
	// identifies version 0.
	CapturedFormatVersion *int `json:"capturedFormatVersion,omitempty"`
	// CapturedThroughSeq is the highest included log seq; nil for an empty log.
	CapturedThroughSeq *session.SessionSeq `json:"capturedThroughSeq"`
	Compacted          bool                `json:"compacted"`
	OriginalMessages   int                 `json:"originalMessages"`
	RetainedMessages   int                 `json:"retainedMessages"`
	OmittedMessages    int                 `json:"omittedMessages"`
	OmittedBytes       int                 `json:"omittedBytes"`
	Truncated          bool                `json:"truncated"`
	InputIndex         int                 `json:"inputIndex"`
}

// SessionReferenceInput is one source session selected by a host; Label nil
// means the label defaults to the session id.
type SessionReferenceInput struct {
	SessionID session.SessionID `json:"sessionId"`
	Label     *string           `json:"label,omitempty"`
}

// SessionReferenceCandidate is one host-facing candidate from exact session
// metadata.
type SessionReferenceCandidate struct {
	SessionID string `json:"sessionId"`
	// Label is the latest log-backed title, falling back to the session id.
	Label string `json:"label"`
	// DisplayTitle prefers a subagent's durable creation label over Label.
	DisplayTitle *string `json:"displayTitle,omitempty"`
	// Cwd is the source session working directory, when recorded.
	Cwd *string `json:"cwd,omitempty"`
	// SameWorkspace is true when Cwd is recorded and equals the requesting
	// agent's.
	SameWorkspace bool `json:"sameWorkspace"`
	// CreatedAt is the source session creation time in Unix epoch ms.
	CreatedAt int64 `json:"createdAt"`
}

// SessionReferenceMentionCandidate is one discovery candidate carrying its
// canonical prompt mention.
type SessionReferenceMentionCandidate struct {
	SessionReferenceCandidate
	// Mention is the canonical `@[label](dsh-session:…)` mention serialized
	// into the prompt draft.
	Mention string `json:"mention"`
}

// PreparedReferencedMessage is direct message content and optional
// referenced-session context.
type PreparedReferencedMessage struct {
	// Content is the readable message content after host mention tokens are
	// removed.
	Content []llm.ContentBlock `json:"content"`
	// AdditionalContext is the aggregated untrusted snapshot, absent when the
	// message has no references.
	AdditionalContext *llm.Message `json:"additionalContext,omitempty"`
}

// ReferencedConversationItem is one text-only projected conversation item.
type ReferencedConversationItem struct {
	Role string `json:"role"`
	Text string `json:"text"`
}
