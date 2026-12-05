// Port of DSH packages/api/session-controller/src/list.ts.
//
// Cold-safe Session list projection: the projection reader for `imageLimits`,
// bounded cold summaries, and the work-slice scheduling DSH uses to yield
// between complete rows.

package sessioncontroller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"sort"
	"strings"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	sessionprojectioncache "github.com/zeokeel/zeokeel/packages/session/session-projection-cache"
)

// ProjectionKeyImageLimits is the boot-constant image-intake limits unit. It
// is excluded from Session summary payloads: every Session shares it, so a
// list row would repeat one host-wide fact.
const ProjectionKeyImageLimits sp.ProjectionKey = "imageLimits"

// ProjectionKeySessionListMetadata is the list-metadata unit owned by
// `sessionQuery`; the list reads it out of a cold row's cached block.
const ProjectionKeySessionListMetadata sp.ProjectionKey = "sessionListMetadata"

// ApiSessionList owns list projection registration, bounded cold summaries
// and the authorized list read.
type ApiSessionList struct {
	ctx         cordis.Context
	workSliceMs int

	// now and yield are the scheduling seams (DSH `performance.now()` and
	// `timers/promises.scheduler.yield()`); tests substitute them.
	now   func() float64
	yield func()

	limits *attachment.ImageAttachmentLimits

	// initializeBarrier runs once at the start of Initialize, before the list
	// projection reader is registered; nil = no barrier. Tests substitute it to
	// interleave an Agent start with list initialization (PARITY: the Go seam
	// for DSH's `vi.spyOn(ctx.sessionProjections, 'register')` in
	// controller.host.spec.ts).
	initializeBarrier func()

	// projectionCache reads cold-row projection hints; nil = the composed
	// sessionProjectionCache service. Tests substitute it to script a cache hit
	// (PARITY: DSH's `ctx.provide('sessionProjectionCache', ...)` fixture in
	// session-cold.host.spec.ts).
	projectionCache projectionCachePort
}

// projectionCachePort is the projection-cache surface a cold list row reads.
type projectionCachePort interface {
	CachedSnapshot(session.SessionHeader, sp.ProjectionKeySelection) (sp.ProjectionSnapshot, bool, error)
	CachedPredecessorTitle(session.SessionHeader) (sp.ProjectionSnapshot, bool, error)
}

// NewApiSessionList builds the list owner.
func NewApiSessionList(ctx cordis.Context, workSliceMs int) *ApiSessionList {
	if workSliceMs < 1 {
		workSliceMs = DefaultListWorkSliceMs
	}
	return &ApiSessionList{
		ctx:         ctx,
		workSliceMs: workSliceMs,
		now:         func() float64 { return float64(time.Now().UnixNano()) / 1e6 },
		yield:       runtime.Gosched,
	}
}

// Initialize acquires the projection reader before exposing dependent
// operations (DSH `ApiSessionList.initialize`).
func (l *ApiSessionList) Initialize() error {
	if l.initializeBarrier != nil {
		l.initializeBarrier()
	}
	service, ok := cordis.Get(l.ctx, attachment.Key)
	if !ok || service == nil {
		return fmt.Errorf("session-controller: attachments service is unavailable")
	}
	limits := service.ImageLimits()
	l.limits = &limits
	_, err := sp.Register(l.ctx, sp.ProjectionDefinition[*attachment.ImageAttachmentLimits]{
		Key:         ProjectionKeyImageLimits,
		StateSchema: decodeNullState,
		Init: func(session.SessionHeader, session.SessionLogOffset) *attachment.ImageAttachmentLimits {
			return nil
		},
		Apply: func(state *attachment.ImageAttachmentLimits, _ session.SessionEvent) *attachment.ImageAttachmentLimits {
			return state
		},
		Wire: &sp.Wire[*attachment.ImageAttachmentLimits]{
			ViewSchema: validateImageLimits,
			View:       func(*attachment.ImageAttachmentLimits) any { return l.limits },
			NoSummary:  true,
		},
		StateVersion: 1,
	})
	return err
}

// decodeNullState is the `z.null()` state schema: only JSON null.
func decodeNullState(raw json.RawMessage) (*attachment.ImageAttachmentLimits, error) {
	if string(bytes.TrimSpace(raw)) != "null" {
		return nil, fmt.Errorf("imageLimits state must be null")
	}
	return nil, nil
}

// validateImageLimits is the `imageLimitsSchema` view check: positive integral
// counts and a media-type list.
func validateImageLimits(view any) error {
	limits, ok := view.(*attachment.ImageAttachmentLimits)
	if !ok || limits == nil {
		return fmt.Errorf("imageLimits view is not a limits object")
	}
	if limits.MaxImageBytes < 1 || limits.MaxImagesPerMessage < 1 || limits.MaxMessageImageBytes < 1 ||
		limits.MaxImagePixels < 1 || limits.MaxImageDimension < 1 {
		return fmt.Errorf("imageLimits view carries a non-positive limit")
	}
	if limits.MediaTypes == nil {
		return fmt.Errorf("imageLimits view carries no media type list")
	}
	return nil
}

// SummaryFor builds one current attached-Session summary. Blankness and
// recency come from `sessionQuery.getListMetadata`; projection hints carry
// every summary key computed through `snapshot`.
func (l *ApiSessionList) SummaryFor(s *session.Session) (SessionSummary, error) {
	if s == nil {
		return SessionSummary{}, fmt.Errorf("session-controller: nil Session summary")
	}
	query, ok := cordis.Get(l.ctx, sessionquery.Key)
	if !ok || query == nil {
		return SessionSummary{}, fmt.Errorf("session-controller: sessionQuery service is unavailable")
	}
	metadata := query.GetListMetadata(s)
	projections := l.projectionsFor(s.Header(), s)
	summary := SessionSummary{
		SessionID: s.ID(),
		UpdatedAt: updatedAt(s.Header(), metadata),
		// A live row reports the current persistence format.
		FormatStatus:    string(sessionpersistence.FormatCurrent),
		Blank:           metadata != nil && metadata.Blank,
		ParentSessionID: s.Header().ParentSession,
		Origin:          s.Header().Origin,
		Cwd:             s.Header().Cwd,
		Projections:     projections,
	}
	if agents, ok := cordis.Get(l.ctx, agent.Key); ok && agents != nil {
		if live, found := agents.Get(s.ID()); found {
			summary.AgentAvailable = live.Session() == s
			summary.Running = live.Status() == agent.StatusRunning
		}
	}
	return summary, nil
}

// List reads every visible attached and persisted Session without activating
// an Agent.
func (l *ApiSessionList) List(signal context.Context) ([]SessionSummary, error) {
	if err := aborted(signal); err != nil {
		return nil, err
	}
	query, ok := cordis.Get(l.ctx, sessionquery.Key)
	if !ok || query == nil {
		return nil, fmt.Errorf("session-controller: sessionQuery service is unavailable")
	}
	records, err := query.ListSessions(signal)
	if err != nil {
		return nil, err
	}
	if err := aborted(signal); err != nil {
		return nil, err
	}
	sessions, _ := cordis.Get(l.ctx, session.Key)
	items := make([]SessionSummary, 0, len(records))
	cold := make([]sessionquery.SessionRecord, 0, len(records))
	deadline := l.now() + float64(l.workSliceMs)
	yieldIfDue := func() error {
		if l.now() < deadline {
			return nil
		}
		l.yield()
		if err := aborted(signal); err != nil {
			return err
		}
		deadline = l.now() + float64(l.workSliceMs)
		return nil
	}
	for _, record := range records {
		if err := aborted(signal); err != nil {
			return nil, err
		}
		var attached *session.Session
		if sessions != nil {
			if found, ok := sessions.Get(record.Header.ID); ok {
				attached = found
			}
		}
		if attached != nil {
			summary, err := l.SummaryFor(attached)
			if err != nil {
				return nil, err
			}
			items = append(items, summary)
		} else if record.Header.Cwd != "" {
			cold = append(cold, record)
		}
		if err := yieldIfDue(); err != nil {
			return nil, err
		}
	}
	for _, record := range cold {
		if err := aborted(signal); err != nil {
			return nil, err
		}
		summary, err := l.summarizeCold(record)
		if err != nil {
			return nil, err
		}
		items = append(items, summary)
		if err := yieldIfDue(); err != nil {
			return nil, err
		}
	}
	if err := aborted(signal); err != nil {
		return nil, err
	}
	// DSH `items.sort((l, r) => r.updatedAt - l.updatedAt)`: Array.prototype.sort
	// is stable, so equal rows keep live-before-cold query order.
	sort.SliceStable(items, func(i, j int) bool { return items[i].UpdatedAt > items[j].UpdatedAt })
	return items, nil
}

// summarizeCold is one persisted Session row served from the header-only
// listing and the persisted projection cache.
func (l *ApiSessionList) summarizeCold(record sessionquery.SessionRecord) (SessionSummary, error) {
	projections := l.projectionsFor(record.Header, nil)
	var metadata *sessionquery.SessionListMetadata
	if projections != nil {
		if value, ok := projections.Values.Get(ProjectionKeySessionListMetadata); ok {
			metadata = asListMetadata(value)
		}
	}
	return SessionSummary{
		SessionID:    record.Header.ID,
		UpdatedAt:    updatedAt(record.Header, metadata),
		FormatStatus: record.FormatStatus,
		// A large, metadata-less, or inaccessible cache miss remains unknown
		// and visible.
		Blank:           metadata != nil && metadata.Blank,
		ParentSessionID: record.Header.ParentSession,
		Origin:          record.Header.Origin,
		Cwd:             record.Header.Cwd,
		Projections:     projections,
	}, nil
}

// projectionsFor reads the summary projection block for one Session header,
// from the live registry when the Session is attached and from the persisted
// cache otherwise. A failure serves the row without the block, as DSH logs
// and drops it.
func (l *ApiSessionList) projectionsFor(header session.SessionHeader, s *session.Session) *SessionProjectionHints {
	projections, ok := cordis.Get(l.ctx, sp.Key)
	if !ok || projections == nil {
		return nil
	}
	keys := projections.SummaryKeys()
	order := projections.Keys()
	// A unit whose view throws must degrade this row, never the listing: the
	// registry reports such a throw as a panic (DSH's `viewSchema.parse`
	// throwing inside the guarded block).
	hints, err := func() (hints *SessionProjectionHints, err error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				hints, err = nil, fmt.Errorf("projection view failed: %v", recovered)
			}
		}()
		if s != nil {
			snapshot, err := projections.Snapshot(s, keys)
			if err != nil {
				return nil, err
			}
			return hintsOf(HintsSequenced, snapshot, order), nil
		}
		cache := l.projectionCache
		if cache == nil {
			service, ok := cordis.Get(l.ctx, sessionprojectioncache.Key)
			if !ok || service == nil {
				return nil, nil
			}
			cache = service
		}
		snapshot, found, err := cache.CachedSnapshot(header, keys)
		if err != nil {
			return nil, err
		}
		if found {
			return hintsOf(HintsCached, snapshot, order), nil
		}
		predecessor, found, err := cache.CachedPredecessorTitle(header)
		if err != nil {
			return nil, err
		}
		if found {
			return hintsOf(HintsCached, predecessor, order), nil
		}
		return nil, nil
	}()
	if err != nil {
		l.ctx.Logger().Warn(
			fmt.Sprintf("api-session.list: projection column for %q failed; serving the row without it: %v", header.ID, err),
			nil)
		return nil
	}
	return hints
}

// hintsOf wraps one summary projection block as Session-list hints of the
// named sequence space, or nil when the block is absent or carries no value.
func hintsOf(kind ProjectionHintsKind, block sp.ProjectionSnapshot, order []sp.ProjectionKey) *SessionProjectionHints {
	if len(block.Values) == 0 {
		return nil
	}
	return &SessionProjectionHints{
		Kind:    kind,
		AsOfSeq: block.AsOfSeq,
		Values:  mapSessionProjectionValues(block.Values, order),
	}
}

// asListMetadata reads a live or JSON-decoded list-metadata projection value.
func asListMetadata(value any) *sessionquery.SessionListMetadata {
	switch typed := value.(type) {
	case *sessionquery.SessionListMetadata:
		return typed
	case sessionquery.SessionListMetadata:
		copied := typed
		return &copied
	}
	return nil
}

// updatedAt is max(createdAt, lastPromptAt).
func updatedAt(header session.SessionHeader, metadata *sessionquery.SessionListMetadata) int64 {
	updated := header.CreatedAt
	if metadata != nil && metadata.LastPromptAt != nil && *metadata.LastPromptAt > updated {
		updated = *metadata.LastPromptAt
	}
	return updated
}

// aborted reports the caller's cancellation reason (DSH
// `signal.throwIfAborted()`).
func aborted(signal context.Context) error {
	if signal == nil {
		return nil
	}
	if err := signal.Err(); err != nil {
		if cause := context.Cause(signal); cause != nil {
			return cause
		}
		return err
	}
	return nil
}

// Search limits.
const (
	// SessionSearchResultLimit is the maximum number of Sessions one search
	// returns.
	SessionSearchResultLimit = 20
	// SessionSearchSnippetMaxCodePoints is the maximum snippet length in
	// Unicode code points.
	SessionSearchSnippetMaxCodePoints = 240
	// searchProviderCallLimit is the bounded provider work budget.
	searchProviderCallLimit = 100
	// sessionSearchQueryMaxChars is the maximum query length in UTF-16 code
	// units.
	sessionSearchQueryMaxChars = 500
)

// TruncateUnicodeCodePoints returns the longest prefix containing at most
// maximum Unicode code points.
func TruncateUnicodeCodePoints(value string, maximum int) string {
	count := 0
	for index, r := range value {
		if count == maximum {
			return value[:index]
		}
		count++
		_ = r
	}
	return value
}

// normalizeSearchQuery validates and trims one literal search query.
func normalizeSearchQuery(query string) (string, error) {
	normalized := strings.TrimSpace(query)
	if normalized == "" {
		return "", gateway.NewRemoteError("gateway/bad-request", "session search query must not be empty", map[string]any{})
	}
	if utf16Length(normalized) > sessionSearchQueryMaxChars {
		return "", gateway.NewRemoteError("gateway/bad-request", fmt.Sprintf(
			"session search query must contain at most %d UTF-16 code units", sessionSearchQueryMaxChars), map[string]any{})
	}
	if strings.ContainsRune(normalized, 0) {
		return "", gateway.NewRemoteError("gateway/bad-request", "session search query must not contain NUL", map[string]any{})
	}
	return normalized, nil
}

// utf16Length counts the UTF-16 code units of one string.
func utf16Length(value string) int {
	count := 0
	for _, r := range value {
		if r > 0xFFFF {
			count += 2
			continue
		}
		count++
	}
	return count
}

// Search searches current visible message content without activating any
// matching Session.
func (l *ApiSessionList) Search(query string, signal context.Context) (SessionSearchValue, error) {
	normalized, err := normalizeSearchQuery(query)
	if err != nil {
		return SessionSearchValue{}, err
	}
	if err := aborted(signal); err != nil {
		return SessionSearchValue{}, err
	}
	provider, ok := cordis.Get(l.ctx, sessionquery.Key)
	if !ok || provider == nil {
		return SessionSearchValue{}, gateway.NewRemoteError("gateway/internal",
			"session search is unavailable: this deployment does not mount @deepseek-ai/dsh-session-query", map[string]any{})
	}
	visible, listErr := provider.ListSessions(signal)
	if listErr != nil {
		return SessionSearchValue{}, searchFailure(signal, listErr)
	}
	if err := aborted(signal); err != nil {
		return SessionSearchValue{}, err
	}
	// Subagent children and side conversations are not sidebar rows, so they
	// take no result slot.
	visibleIDs := map[session.SessionID]bool{}
	for _, record := range visible {
		if record.Header.Cwd != "" && record.Header.Origin == "" {
			visibleIDs[record.Header.ID] = true
		}
	}
	if len(visibleIDs) == 0 {
		return SessionSearchValue{Items: []SessionSearchItem{}, HasMore: false}, nil
	}
	authorized := []SessionSearchItem{}
	acceptedIDs := map[session.SessionID]bool{}
	seenCursors := map[sessionquery.SessionSearchCursor]bool{}
	cursor := sessionquery.SessionSearchCursor("")
	providerCalls := 0
	pageLimit := SessionSearchResultLimit
	messageTypes := map[string]bool{session.EventUserMessage: true, session.EventAssistantMessage: true}
	for len(authorized) <= SessionSearchResultLimit {
		if err := aborted(signal); err != nil {
			return SessionSearchValue{}, err
		}
		if providerCalls >= searchProviderCallLimit {
			return SessionSearchValue{}, searchFailure(signal, fmt.Errorf(
				"session search provider exceeded the %d-call work budget", searchProviderCallLimit))
		}
		providerCalls++
		requestedCursor := cursor
		requestedLimit := pageLimit
		limit := requestedLimit
		page, searchErr := provider.SearchSessions(signal, sessionquery.SessionSearchRequest{
			Query: normalized,
			EventFilters: []sessionquery.SessionEventMetadataFilter{
				{Kind: "type", Values: []string{session.EventUserMessage, session.EventAssistantMessage}},
				{Kind: "surface", Values: []string{"current"}},
			},
			Limit:  &limit,
			Cursor: requestedCursor,
		})
		if searchErr != nil {
			if err := aborted(signal); err != nil {
				return SessionSearchValue{}, err
			}
			code := sessionquery.QueryErrorCode(searchErr)
			if requestedCursor == "" && code == sessionquery.CodeInvalidLimit && requestedLimit > 1 {
				pageLimit = maxInt(1, requestedLimit/2)
				continue
			}
			if requestedCursor != "" && code == sessionquery.CodeStaleCursor {
				authorized = nil
				acceptedIDs = map[session.SessionID]bool{}
				seenCursors = map[sessionquery.SessionSearchCursor]bool{}
				cursor = ""
				continue
			}
			return SessionSearchValue{}, searchFailure(signal, searchErr)
		}
		if err := aborted(signal); err != nil {
			return SessionSearchValue{}, err
		}
		if len(page.Items) > requestedLimit {
			return SessionSearchValue{}, searchFailure(signal, fmt.Errorf(
				"session search provider returned %d items; maximum is %d", len(page.Items), requestedLimit))
		}
		for _, hit := range page.Items {
			if len(authorized) > SessionSearchResultLimit {
				continue
			}
			if !visibleIDs[hit.Header.ID] ||
				hit.BestMatch.SessionID != hit.Header.ID ||
				hit.BestMatch.Surface != "current" ||
				!messageTypes[hit.BestMatch.Type] ||
				acceptedIDs[hit.Header.ID] {
				continue
			}
			acceptedIDs[hit.Header.ID] = true
			authorized = append(authorized, SessionSearchItem{
				SessionID: hit.Header.ID,
				Snippet:   TruncateUnicodeCodePoints(hit.BestMatch.Snippet, SessionSearchSnippetMaxCodePoints),
			})
		}
		if page.NextCursor != "" {
			if seenCursors[page.NextCursor] {
				return SessionSearchValue{}, searchFailure(signal, errors.New(
					"session search provider repeated a continuation cursor"))
			}
			seenCursors[page.NextCursor] = true
		}
		if len(authorized) > SessionSearchResultLimit || page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	items := authorized
	hasMore := false
	if len(authorized) > SessionSearchResultLimit {
		items = authorized[:SessionSearchResultLimit]
		hasMore = true
	}
	return SessionSearchValue{Items: items, HasMore: hasMore}, nil
}

// searchFailure maps one search failure to its Remote error.
func searchFailure(signal context.Context, cause error) error {
	if aborted(signal) != nil {
		return aborted(signal)
	}
	if sessionquery.QueryErrorCode(cause) == sessionquery.CodeAborted {
		return gateway.NewRemoteError("gateway/cancelled", "session search was aborted", map[string]any{})
	}
	// DSH builds this message from `String(error)`, so the query layer's class
	// name stays in the text (`session search failed: SessionQueryError: ...`).
	return gateway.NewRemoteError("gateway/internal", "session search failed: "+stringOfError(cause), map[string]any{})
}

// maxInt returns the larger of two ints.
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
