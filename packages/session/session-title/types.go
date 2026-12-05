// Port of DSH packages/session/session-title/src/types.ts.

package sessiontitle

import "github.com/zeokeel/zeokeel/packages/core/session"

// SessionTitleProviderId identifies one session-title provider registration.
type SessionTitleProviderId string

// SessionTitleModelIdentity is the exact auxiliary model route that produced
// a title.
type SessionTitleModelIdentity struct {
	// Provider is the registered LLM provider route.
	Provider string `json:"provider"`
	// Model is the provider model id.
	Model string `json:"model"`
}

// Title source kinds (SessionTitleSource discriminants).
const (
	SourceFallback = "fallback"
	SourceProvider = "provider"
	// SourceUser is an explicit user rename: it pins the title — automatic
	// generation stops scheduling.
	SourceUser = "user"
)

// SessionTitleSource is the durable ownership record for an accepted
// session title (a closed union on Kind; Provider/Model only for
// "provider"). JSON member order matches DSH: kind, provider, model.
type SessionTitleSource struct {
	Kind     string                     `json:"kind"`
	Provider SessionTitleProviderId     `json:"provider,omitempty"`
	Model    *SessionTitleModelIdentity `json:"model,omitempty"`
}

// SessionTitleEventData is the payload of the log-only `session/title`
// event.
type SessionTitleEventData struct {
	// Title is the normalized non-empty title text.
	Title string `json:"title"`
	// MessageSeqs are the exact human `user/message` seqs used to derive this
	// title; empty for an explicit user rename.
	MessageSeqs []session.SessionSeq `json:"messageSeqs"`
	// Source says whether the built-in fallback, a registered provider, or
	// the user supplied the title.
	Source SessionTitleSource `json:"source"`
}

// SessionTitleSnapshot is the latest folded title plus the title event's
// durable envelope facts.
type SessionTitleSnapshot struct {
	SessionTitleEventData
	// EventSeq is the seq of the latest `session/title` event.
	EventSeq session.SessionSeq `json:"eventSeq"`
	// UpdatedAt is the timestamp (epoch ms) of the latest `session/title` event.
	UpdatedAt int64 `json:"updatedAt"`
}

// TitleProjection is the host title projection value.
type TitleProjection = SessionTitleSnapshot

// SessionTitleUserMessage is one eligible human text message exposed to
// title providers.
type SessionTitleUserMessage struct {
	// Seq is the source `user/message` event seq.
	Seq session.SessionSeq `json:"seq"`
	// Text is the exact concatenated text-block content.
	Text string `json:"text"`
}

// TitleInputState is the eligible title input stored as a bounded
// aggregate.
type TitleInputState struct {
	// First is the oldest eligible message, or nil before any.
	First *SessionTitleUserMessage `json:"first"`
	// Count is the total eligible messages folded so far.
	Count int `json:"count"`
	// LastSeq is the seq of the newest eligible message, or nil before any.
	LastSeq *session.SessionSeq `json:"lastSeq"`
}
