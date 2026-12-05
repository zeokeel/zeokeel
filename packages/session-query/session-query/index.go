// Port of DSH packages/session-query/session-query/src/index.ts: the
// service definition for combined session-history reads, traces, filters,
// and full-text search.

package sessionquery

import (
	"context"
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	catalog "github.com/zeokeel/zeokeel/packages/session/session-format-catalog"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	sessiontitle "github.com/zeokeel/zeokeel/packages/session/session-title"
)

// ServiceName is the Cordis service name (`ctx.sessionQuery`).
const ServiceName = "sessionQuery"

// Key is the `sessionQuery` service: the concrete engine a backend mounts.
var Key = cordis.NewServiceKey[*SessionQueryEngine](ServiceName)

// Inject is DSH's `static inject` of every session-query engine.
var Inject = []string{session.ServiceName, sp.ServiceName}

// SearchBackend is the abstract full-text half a backend implements:
// observation, reconciliation, ranking, cursor generations, and query
// execution on the same `ctx.sessionQuery` service.
type SearchBackend interface {
	// SearchSessions searches the live-preferred logical corpus and groups
	// by session, ranked by each session's strongest matching event.
	SearchSessions(signal context.Context, request SessionSearchRequest) (SessionSearchPage[SessionSearchHit], error)
	// SearchEvents searches events within one live-preferred logical session.
	SearchEvents(signal context.Context, request SessionEventSearchRequest) (SessionEventSearchPage, error)
}

// SessionQueryEngine is the unified live-preferred session query service.
// Exact reads, filters, and traces are backend-independent concrete
// behavior; full-text search delegates to the backend.
type SessionQueryEngine struct {
	ctx           cordis.Context
	readWindowMax int
	listMetadata  *sp.ProjectionHandle[*SessionListMetadata]
	corpus        *SessionCorpus
	observations  *SessionObservationReader
	backend       SearchBackend
}

func optionalInt(value *int, fallback int) int {
	if value == nil {
		return fallback
	}
	return *value
}

// NewSessionQueryEngine validates the shared configuration and builds the
// engine around backend (the DSH constructor). Call Init to register the
// list-metadata projection.
func NewSessionQueryEngine(ctx cordis.Context, config Config, backend SearchBackend) (*SessionQueryEngine, error) {
	readWindowMax := optionalInt(config.ReadWindowMax, SessionQueryReadWindowMax)
	if readWindowMax < 0 {
		return nil, NewSessionQueryError("session-query: readWindowMax must be a non-negative integer", CodeInvalidConfig, nil)
	}
	concurrency := optionalInt(config.PersistedReadConcurrency, SessionQueryDefaultPersistedInspectConcurrency)
	if concurrency < 1 || concurrency > session.MaxSafeInteger {
		return nil, NewSessionQueryError("session-query: persistedReadConcurrency must be a positive safe integer", CodeInvalidConfig, nil)
	}
	cacheSize := optionalInt(config.PreparedSessionCacheSize, SessionQueryDefaultPreparedSessionCacheSize)
	if cacheSize < 1 || cacheSize > session.MaxSafeInteger {
		return nil, NewSessionQueryError("session-query: preparedSessionCacheSize must be a positive safe integer", CodeInvalidConfig, nil)
	}
	return &SessionQueryEngine{
		ctx:           ctx,
		readWindowMax: readWindowMax,
		corpus:        newSessionCorpus(ctx, concurrency),
		observations:  NewSessionObservationReader(ctx, cacheSize),
		backend:       backend,
	}, nil
}

// Init registers the Session-list metadata projection for this service's
// lifetime (DSH `Service.init`).
func (e *SessionQueryEngine) Init() error {
	handle, err := sp.Register(e.ctx, SessionListMetadataDefinition)
	if err != nil {
		return err
	}
	e.listMetadata = handle
	return nil
}

// Provide runs Init and publishes e as `ctx.sessionQuery` on its context.
func (e *SessionQueryEngine) Provide() error {
	if err := e.Init(); err != nil {
		return err
	}
	_, err := e.ctx.Provide(Key, e)
	return err
}

// Name implements cordis.Service-like naming.
func (e *SessionQueryEngine) Name() string { return ServiceName }

// GetListMetadata reads the metadata that summarizes one live or prepared
// Session in a Session list.
func (e *SessionQueryEngine) GetListMetadata(s *session.Session) *SessionListMetadata {
	return e.listMetadata.StateOf(s)
}

// ObserveSession observes one exact live or prepared Session without a
// persistence listing preflight; the caller owns (disposes) the lease.
func (e *SessionQueryEngine) ObserveSession(sessionID session.SessionID, options SessionObservationOptions) (*SessionObservation, error) {
	return e.observations.Read(sessionID, options)
}

// SearchSessions searches the live-preferred logical corpus and groups by
// session (the backend's implementation).
func (e *SessionQueryEngine) SearchSessions(signal context.Context, request SessionSearchRequest) (SessionSearchPage[SessionSearchHit], error) {
	return e.backend.SearchSessions(signal, request)
}

// SearchEvents searches events within one live-preferred logical session
// (the backend's implementation).
func (e *SessionQueryEngine) SearchEvents(signal context.Context, request SessionEventSearchRequest) (SessionEventSearchPage, error) {
	return e.backend.SearchEvents(signal, request)
}

// ListSessions lists the complete logical corpus using live-preferred
// records, newest first.
func (e *SessionQueryEngine) ListSessions(signal context.Context) ([]SessionRecord, error) {
	return e.corpus.ListSessions(signal)
}

// ReadSession reads and replay-validates one complete logical session log
// without making it live.
func (e *SessionQueryEngine) ReadSession(sessionID session.SessionID) (*SessionLogSnapshot, error) {
	loaded, err := e.corpus.Load(nil, sessionID)
	if err != nil {
		return nil, err
	}
	inherited := loaded.InheritedEventCount
	if err := session.ValidateSessionLog(loaded.Header, loaded.Events, session.ValidateSessionLogOptions{
		HasEvents: true, InheritedEventCount: &inherited, Projections: catalog.CurrentSessionMessageProjections,
	}); err != nil {
		return nil, err
	}
	events, err := snapshotEvents(loaded.Events)
	if err != nil {
		return nil, err
	}
	return &SessionLogSnapshot{Session: cloneHeader(loaded.Header), InheritedEventCount: loaded.InheritedEventCount, Events: events}, nil
}

// FilterSessions filters the complete logical corpus with
// provider-independent predicates, newest first.
func (e *SessionQueryEngine) FilterSessions(signal context.Context, filters []SessionResultFilter) ([]SessionRecord, error) {
	owned, err := MaterializeSessionResultFilters(filters)
	if err != nil {
		return nil, err
	}
	records, err := e.corpus.ListSessions(signal)
	if err != nil {
		return nil, err
	}
	return FilterSessionResults(records, owned)
}

// ReadTitle folds the latest log-backed title from one live-preferred
// logical session (nil when the log has no title event).
func (e *SessionQueryEngine) ReadTitle(signal context.Context, sessionID session.SessionID) (*sessiontitle.SessionTitleSnapshot, error) {
	observation, err := e.ReadTitleSnapshot(signal, sessionID)
	if err != nil {
		return nil, err
	}
	return observation.Title, nil
}

// ReadTitleSnapshot folds the latest title and returns its source header
// from one corpus observation.
func (e *SessionQueryEngine) ReadTitleSnapshot(signal context.Context, sessionID session.SessionID) (*SessionTitleObservation, error) {
	results, err := e.ReadTitleSnapshots(signal, []session.SessionID{sessionID})
	if err != nil {
		return nil, err
	}
	if results[0].Status == StatusRejected {
		return nil, results[0].Reason
	}
	return results[0].Value, nil
}

// ReadTitleSnapshots folds titles for unique sessions from one cancellable
// corpus observation. Results preserve first-occurrence input order;
// operational failures stay isolated per session, while cancellation
// rejects the complete operation.
func (e *SessionQueryEngine) ReadTitleSnapshots(signal context.Context, sessionIDs []session.SessionID) ([]SessionTitleObservationResult, error) {
	results, err := ProjectMany(signal, e.corpus, sessionIDs, func(source LogicalSessionSource) (*SessionTitleObservation, error) {
		return &SessionTitleObservation{Session: cloneHeader(source.Header), Title: sessiontitle.FoldSessionTitle(source.Events)}, nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]SessionTitleObservationResult, len(results))
	for i, result := range results {
		out[i] = SessionTitleObservationResult{SessionID: result.SessionID, Status: result.Status, Value: result.Value, Reason: result.Reason}
	}
	return out, nil
}

// ListEvents lists lightweight raw-log event records for one logical
// session in ascending seq order.
func (e *SessionQueryEngine) ListEvents(sessionID session.SessionID) ([]SessionEventRecord, error) {
	loaded, err := e.corpus.Load(nil, sessionID)
	if err != nil {
		return nil, err
	}
	return eventRecords(sessionID, loaded.Events)
}

// FilterEvents scans first-party semantic event documents with
// provider-independent filters, in ascending seq order.
func (e *SessionQueryEngine) FilterEvents(sessionID session.SessionID, filters []SessionEventResultFilter) ([]SessionEventSearchDocument, error) {
	owned, err := MaterializeSessionEventResultFilters(filters)
	if err != nil {
		return nil, err
	}
	loaded, err := e.corpus.Load(nil, sessionID)
	if err != nil {
		return nil, err
	}
	documents, err := BuildSessionEventSearchDocuments(sessionID, loaded.Events)
	if err != nil {
		return nil, err
	}
	return FilterSessionEventDocuments(documents, owned)
}

// ReadSurface reads one session's complete current model surface from one
// corpus observation.
func (e *SessionQueryEngine) ReadSurface(sessionID session.SessionID) (*SessionSurfaceSnapshot, error) {
	loaded, err := e.corpus.Load(nil, sessionID)
	if err != nil {
		return nil, err
	}
	events, err := currentSurfaceEvents(sessionID, loaded.Events)
	if err != nil {
		return nil, err
	}
	snapshot := &SessionSurfaceSnapshot{Session: cloneHeader(loaded.Header), InheritedEventCount: loaded.InheritedEventCount, Events: events}
	if n := len(loaded.Events); n > 0 {
		seq := loaded.Events[n-1].Seq
		snapshot.CapturedThroughSeq = &seq
	}
	return snapshot, nil
}

// TraceSession traces known ancestry and descendants from one corpus
// observation.
func (e *SessionQueryEngine) TraceSession(signal context.Context, sessionID session.SessionID) (*SessionLineageTrace, error) {
	records, err := e.corpus.ListSessions(signal)
	if err != nil {
		return nil, err
	}
	if err := abortCause(signal); err != nil {
		return nil, err
	}
	trace, err := traceSession(records, sessionID)
	if err != nil {
		return nil, err
	}
	return &trace, nil
}

// TraceEvent traces one event's direct positional replacements and cited
// source events.
func (e *SessionQueryEngine) TraceEvent(signal context.Context, request SessionEventTraceRequest) (*SessionEventTraceObservation, error) {
	loaded, err := e.corpus.Load(signal, request.SessionID)
	if err != nil {
		return nil, err
	}
	if err := abortCause(signal); err != nil {
		return nil, err
	}
	trace, err := traceEvent(request.SessionID, loaded.Events, request.Seq)
	if err != nil {
		return nil, err
	}
	return &SessionEventTraceObservation{SessionEventTrace: trace, Session: loaded.Header}, nil
}

// ReadEvent reads one full event plus a bounded raw-log context window.
func (e *SessionQueryEngine) ReadEvent(signal context.Context, request SessionEventReadRequest) (*SessionEventWindow, error) {
	before, err := e.readWindow("before", request.Before)
	if err != nil {
		return nil, err
	}
	after, err := e.readWindow("after", request.After)
	if err != nil {
		return nil, err
	}
	loaded, err := e.corpus.Load(signal, request.SessionID)
	if err != nil {
		return nil, err
	}
	if err := abortCause(signal); err != nil {
		return nil, err
	}
	seq := request.Seq
	if seq < 0 || int(seq) >= len(loaded.Events) || loaded.Events[seq].Seq != seq {
		return nil, eventNotFound(request.SessionID, seq)
	}
	startSeq := max(0, int(seq)-before)
	endSeq := min(len(loaded.Events)-1, int(seq)+after)
	target, err := session.SnapshotSessionEvent(loaded.Events[seq])
	if err != nil {
		return nil, err
	}
	events := make([]session.SessionEvent, 0, endSeq-startSeq+1)
	for index := startSeq; index <= endSeq; index++ {
		if index == int(seq) {
			events = append(events, target)
			continue
		}
		snapshot, err := session.SnapshotSessionEvent(loaded.Events[index])
		if err != nil {
			return nil, err
		}
		events = append(events, snapshot)
	}
	return &SessionEventWindow{
		Session: cloneHeader(loaded.Header), InheritedEventCount: loaded.InheritedEventCount,
		Target: target, Events: events, StartSeq: session.SessionSeq(startSeq), EndSeq: session.SessionSeq(endSeq),
	}, nil
}

func (e *SessionQueryEngine) readWindow(name string, value *int) (int, error) {
	if value == nil {
		return 0, nil
	}
	if *value < 0 || *value > e.readWindowMax {
		return 0, NewSessionQueryError(fmt.Sprintf("%s must be an integer between 0 and %d", name, e.readWindowMax), CodeInvalidWindow, nil)
	}
	return *value, nil
}
