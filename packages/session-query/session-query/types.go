// Port of DSH packages/session-query/session-query/src/types.ts: public
// records for exact reads and relationship traces over the live-preferred
// logical session corpus.

package sessionquery

import (
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessiontitle "github.com/zeokeel/zeokeel/packages/session/session-title"
)

// SessionListMetadata is the persisted hints used to summarize a cold
// Session (`sessionListMetadata` projection value).
type SessionListMetadata struct {
	// Blank reports whether the folded prefix contains no turn.
	Blank bool `json:"blank"`
	// LastPromptAt is the latest human-authored prompt time in the folded
	// prefix (nil = null).
	LastPromptAt *int64 `json:"lastPromptAt"`
}

// SessionEventSurface says whether an event is current model context,
// replaced context, or raw-log-only.
type SessionEventSurface = string

// Event surface placements.
const (
	SurfaceCurrent  SessionEventSurface = "current"
	SurfaceShadowed SessionEventSurface = "shadowed"
	SurfaceLogOnly  SessionEventSurface = "log-only"
)

// SessionRecord is the lightweight identity and source availability for one
// logical session.
type SessionRecord struct {
	// Header is the cloned session header selected from the live-preferred corpus.
	Header session.SessionHeader `json:"header"`
	// Live reports whether the id currently exists in `ctx.sessions`.
	Live bool `json:"live"`
	// Persisted reports whether the active persistence backend currently
	// lists the id, including a created-but-unmaterialized session it
	// already observes.
	Persisted bool `json:"persisted"`
	// FormatStatus is "current" for live Sessions; otherwise the persistence
	// format status when reported ("" = absent).
	FormatStatus string `json:"formatStatus,omitempty"`
}

// SessionSurfaceSnapshot is one atomic live-preferred observation of a
// session's current model surface.
type SessionSurfaceSnapshot struct {
	Session             session.SessionHeader    `json:"session"`
	InheritedEventCount session.SessionLogOffset `json:"inheritedEventCount"`
	// CapturedThroughSeq is the highest raw-log seq included, nil for an empty log.
	CapturedThroughSeq *session.SessionSeq `json:"capturedThroughSeq"`
	// Events are cloned current surface events in model-history order.
	Events []session.SessionEvent `json:"events"`
}

// SessionLogSnapshot is one validated detached observation of a logical
// session's complete raw log.
type SessionLogSnapshot struct {
	Session             session.SessionHeader    `json:"session"`
	InheritedEventCount session.SessionLogOffset `json:"inheritedEventCount"`
	Events              []session.SessionEvent   `json:"events"`
}

// SessionEventRecord is lightweight metadata for one event within a logical
// session.
type SessionEventRecord struct {
	SessionID session.SessionID   `json:"sessionId"`
	Seq       session.SessionSeq  `json:"seq"`
	Type      string              `json:"type"`
	Time      int64               `json:"time"`
	Surface   SessionEventSurface `json:"surface"`
}

// SessionLineageNode is a recursive descendant node in a session-lineage trace.
type SessionLineageNode struct {
	Session     SessionRecord         `json:"session"`
	Descendants []*SessionLineageNode `json:"descendants"`
}

// SessionLineageTrace is the known ancestry and descendants for one logical
// session. Complete selects the variant: Root when the complete parent chain
// is present, UnresolvedParentID (the first parent outside the corpus)
// otherwise.
type SessionLineageTrace struct {
	Target             SessionRecord         `json:"target"`
	Ancestors          []SessionRecord       `json:"ancestors"`
	Descendants        []*SessionLineageNode `json:"descendants"`
	Complete           bool                  `json:"complete"`
	Root               *SessionRecord        `json:"root,omitempty"`
	UnresolvedParentID session.SessionID     `json:"unresolvedParentId,omitempty"`
}

// SessionEventTraceRequest asks for direct surface replacements and cited
// source relationships around one event.
type SessionEventTraceRequest struct {
	SessionID session.SessionID  `json:"sessionId"`
	Seq       session.SessionSeq `json:"seq"`
}

// SessionEventTrace is the direct surface replacements and relationships to
// cited source events for one event.
type SessionEventTrace struct {
	Target SessionEventRecord `json:"target"`
	// ReplacedBy is the immediate positional replacement event (nil = absent).
	ReplacedBy        *session.SessionSeq  `json:"replacedBy,omitempty"`
	ReplacementChain  []session.SessionSeq `json:"replacementChain"`
	ReplacedEventSeqs []session.SessionSeq `json:"replacedEventSeqs"`
	SourceEventSeqs   []session.SessionSeq `json:"sourceEventSeqs"`
	DerivedEventSeqs  []session.SessionSeq `json:"derivedEventSeqs"`
}

// SessionEventTraceObservation is event relationships bound to the same
// session-header observation.
type SessionEventTraceObservation struct {
	SessionEventTrace
	Session session.SessionHeader `json:"session"`
}

// SessionEventReadRequest asks for one event plus raw neighboring log
// context (nil Before/After = 0).
type SessionEventReadRequest struct {
	SessionID session.SessionID  `json:"sessionId"`
	Seq       session.SessionSeq `json:"seq"`
	Before    *int               `json:"before,omitempty"`
	After     *int               `json:"after,omitempty"`
}

// SessionEventWindow is the full target event and a bounded raw-log window.
type SessionEventWindow struct {
	Session             session.SessionHeader    `json:"session"`
	InheritedEventCount session.SessionLogOffset `json:"inheritedEventCount"`
	Target              session.SessionEvent     `json:"target"`
	Events              []session.SessionEvent   `json:"events"`
	StartSeq            session.SessionSeq       `json:"startSeq"`
	EndSeq              session.SessionSeq       `json:"endSeq"`
}

// SessionTitleObservation is the latest folded title bound to the same
// session-header observation.
type SessionTitleObservation struct {
	Session session.SessionHeader `json:"session"`
	// Title is nil when the observed log has no title.
	Title *sessiontitle.SessionTitleSnapshot `json:"title,omitempty"`
}

// Batch observation result statuses.
const (
	StatusFulfilled = "fulfilled"
	StatusRejected  = "rejected"
)

// SessionTitleObservationResult is one ordered result from a batch title
// observation: Value when fulfilled, Reason when rejected.
type SessionTitleObservationResult struct {
	SessionID session.SessionID
	Status    string
	Value     *SessionTitleObservation
	Reason    error
}

// SessionResultRange is an inclusive numeric interval used by time and
// sequence filters (nil = unbounded).
type SessionResultRange struct {
	From *float64 `json:"from,omitempty"`
	To   *float64 `json:"to,omitempty"`
}

// SessionAvailability is a source availability predicate value.
type SessionAvailability = string

// Session filter kinds.
const (
	FilterID           = "id"
	FilterCwd          = "cwd"
	FilterCreatedAt    = "created-at"
	FilterParent       = "parent"
	FilterAvailability = "availability"
)

// SessionResultFilter is one logical-session predicate (a union on Kind). A
// filter array is ANDed; Values within a clause are ORed. Values entries are
// nil for JSON null (allowed for cwd and parent only); a nil Values slice is
// "not an array". Range kinds use SessionResultRange.
type SessionResultFilter struct {
	Kind   string    `json:"kind"`
	Values []*string `json:"values,omitempty"`
	SessionResultRange
}

// Event filter kinds.
const (
	FilterSeq     = "seq"
	FilterTime    = "time"
	FilterType    = "type"
	FilterSurface = "surface"
	FilterText    = "text"
)

// SessionEventResultFilter is one event predicate (a union on Kind). A
// filter array is ANDed; list-valued clauses are ORed. Text is a literal,
// case-insensitive, whitespace-flexible semantic-text scan (nil = missing).
type SessionEventResultFilter struct {
	Kind   string   `json:"kind"`
	Values []string `json:"values,omitempty"`
	SessionResultRange
	Text *string `json:"text,omitempty"`
}

// SessionEventMetadataFilter is an event predicate a full-text provider can
// apply before relevance ranking (every kind but "text").
type SessionEventMetadataFilter = SessionEventResultFilter

// SessionEventSearchDocument is a searchable semantic document derived from
// one session event.
type SessionEventSearchDocument struct {
	SessionEventRecord
	// Text is the first-party semantic text used by scan filters and indexes.
	Text string `json:"text"`
}

// SessionSearchPage is one cursor-paginated result page.
type SessionSearchPage[T any] struct {
	Items []T `json:"items"`
	// NextCursor is absent ("") on the final page.
	NextCursor SessionSearchCursor `json:"nextCursor,omitempty"`
}

// SessionEventSearchPage is event-search results bound to the indexed
// target-session observation.
type SessionEventSearchPage struct {
	SessionSearchPage[SessionEventSearchHit]
	Session session.SessionHeader `json:"session"`
}

// SessionSearchRequest is a cross-session full-text search request (nil
// Limit = default; "" Cursor = absent).
type SessionSearchRequest struct {
	Query          string                       `json:"query"`
	SessionFilters []SessionResultFilter        `json:"sessionFilters,omitempty"`
	EventFilters   []SessionEventMetadataFilter `json:"eventFilters,omitempty"`
	Limit          *int                         `json:"limit,omitempty"`
	Cursor         SessionSearchCursor          `json:"cursor,omitempty"`
}

// SessionEventSearchRequest is a within-session full-text search request.
type SessionEventSearchRequest struct {
	SessionID session.SessionID            `json:"sessionId"`
	Query     string                       `json:"query"`
	Filters   []SessionEventMetadataFilter `json:"filters,omitempty"`
	Limit     *int                         `json:"limit,omitempty"`
	Cursor    SessionSearchCursor          `json:"cursor,omitempty"`
}

// SessionEventSearchHit is one event full-text search hit with a bounded
// plain-text excerpt.
type SessionEventSearchHit struct {
	SessionEventRecord
	Snippet string `json:"snippet"`
}

// SessionSearchHit is one grouped cross-session hit, ranked by its strongest
// matching event.
type SessionSearchHit struct {
	SessionRecord
	BestMatch SessionEventSearchHit `json:"bestMatch"`
}
