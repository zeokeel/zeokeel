// Port of DSH packages/session-query/session-query/src/corpus.ts:
// live/persisted logical-corpus resolution for session-query.

package sessionquery

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	persistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// LogicalSession is the detached source selected for one exact read.
type LogicalSession struct {
	Header              session.SessionHeader
	InheritedEventCount session.SessionLogOffset
	Events              []session.SessionEvent
}

// LogicalSessionSource is a borrowed source visible only during one
// synchronous batch projection; callers must clone retained output.
type LogicalSessionSource struct {
	Header session.SessionHeader
	Events []session.SessionEvent
}

// LogicalProjectionResult is one source-projection result in a batch
// logical-corpus observation.
type LogicalProjectionResult[V any] struct {
	SessionID session.SessionID
	Status    string
	Value     V
	Reason    error
}

// SessionCorpus resolves a live-preferred corpus against the persistence
// service mounted now (looked up per call: the optional dependency).
type SessionCorpus struct {
	ctx                      cordis.Context
	persistedReadConcurrency int
}

func newSessionCorpus(ctx cordis.Context, persistedReadConcurrency int) *SessionCorpus {
	return &SessionCorpus{ctx: ctx, persistedReadConcurrency: persistedReadConcurrency}
}

func (c *SessionCorpus) sessions() *session.SessionStore {
	store, _ := c.ctx.Get(session.Key)
	return store
}

func (c *SessionCorpus) persistence() persistence.SessionPersistence {
	service, ok := c.ctx.Get(persistence.Key)
	if !ok {
		return nil
	}
	return service
}

func (c *SessionCorpus) live(id session.SessionID) *session.Session {
	store := c.sessions()
	if store == nil {
		return nil
	}
	s, ok := store.Get(id)
	if !ok {
		return nil
	}
	return s
}

// ListSessions lists the complete logical corpus with live precedence and
// cloned headers, in deterministic newest-first order.
func (c *SessionCorpus) ListSessions(signal context.Context) ([]SessionRecord, error) {
	if err := abortCause(signal); err != nil {
		return nil, err
	}
	var persisted []persistence.SessionPersistenceSnapshot
	if store := c.persistence(); store != nil {
		var err error
		if persisted, err = listPersisted(signal, store); err != nil {
			return nil, err
		}
	}
	if err := abortCause(signal); err != nil {
		return nil, err
	}
	order := []session.SessionID{}
	records := map[session.SessionID]SessionRecord{}
	for _, snapshot := range persisted {
		if _, ok := records[snapshot.Header.ID]; !ok {
			order = append(order, snapshot.Header.ID)
		}
		records[snapshot.Header.ID] = SessionRecord{Header: cloneHeader(snapshot.Header), Persisted: true, FormatStatus: string(snapshot.FormatStatus)}
	}
	if store := c.sessions(); store != nil {
		for _, live := range store.List() {
			durable, ok := records[live.ID()]
			if ok {
				if err := AssertSessionHeadersCompatible(live.Header(), durable.Header); err != nil {
					return nil, err
				}
			} else {
				order = append(order, live.ID())
			}
			records[live.ID()] = SessionRecord{Header: cloneHeader(live.Header()), Live: true, Persisted: ok, FormatStatus: string(persistence.FormatCurrent)}
		}
	}
	out := make([]SessionRecord, 0, len(order))
	for _, id := range order {
		out = append(out, records[id])
	}
	slices.SortStableFunc(out, compareSessions)
	return out, nil
}

// Load loads one logical source, preferring a detached live snapshot. A
// known live target never consults persistence.
func (c *SessionCorpus) Load(signal context.Context, sessionID session.SessionID) (*LogicalSession, error) {
	if err := abortCause(signal); err != nil {
		return nil, err
	}
	if live := c.live(sessionID); live != nil {
		snapshot, err := snapshotLive(live)
		if err != nil {
			return nil, err
		}
		return snapshot, abortCause(signal)
	}
	store := c.persistence()
	if store == nil {
		return nil, notFound(sessionID, nil)
	}
	listedAll, err := listPersisted(signal, store)
	if err != nil {
		return nil, err
	}
	if err := abortCause(signal); err != nil {
		return nil, err
	}
	index := slices.IndexFunc(listedAll, func(snapshot persistence.SessionPersistenceSnapshot) bool { return snapshot.Header.ID == sessionID })
	if index < 0 {
		return nil, notFound(sessionID, nil)
	}
	listed := listedAll[index]
	loaded, err := inspectPersisted(signal, store, sessionID)
	if err != nil {
		return nil, err
	}
	if err := abortCause(signal); err != nil {
		return nil, err
	}
	if attached := c.live(sessionID); attached != nil {
		snapshot, err := snapshotLive(attached)
		if err != nil {
			return nil, err
		}
		return snapshot, abortCause(signal)
	}
	if err := AssertSessionHeadersCompatible(loaded.Header, listed.Header); err != nil {
		return nil, err
	}
	events, err := snapshotEvents(loaded.Events)
	if err != nil {
		return nil, err
	}
	return &LogicalSession{Header: cloneHeader(loaded.Header), InheritedEventCount: loaded.InheritedEventCount, Events: events}, abortCause(signal)
}

// ProjectMany projects unique logical sources from one persistence listing.
// The synchronous projector runs before a persisted worker claims its next
// id; full logs are borrowed only for that call. Results follow first
// occurrence order; cancellation rejects the whole batch.
func ProjectMany[V any](signal context.Context, c *SessionCorpus, sessionIDs []session.SessionID, project func(LogicalSessionSource) (V, error)) ([]LogicalProjectionResult[V], error) {
	ids := []session.SessionID{}
	seen := map[session.SessionID]bool{}
	for _, id := range sessionIDs {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if err := abortCause(signal); err != nil {
		return nil, err
	}
	var mu sync.Mutex
	resolved := map[session.SessionID]LogicalProjectionResult[V]{}
	set := func(result LogicalProjectionResult[V]) {
		mu.Lock()
		resolved[result.SessionID] = result
		mu.Unlock()
	}
	unresolved := []session.SessionID{}
	for _, id := range ids {
		if live := c.live(id); live != nil {
			result, err := projectSource(signal, id, sourceLive(live), project)
			if err != nil {
				return nil, err
			}
			set(result)
		} else {
			unresolved = append(unresolved, id)
		}
	}
	ordered := func() []LogicalProjectionResult[V] {
		out := make([]LogicalProjectionResult[V], len(ids))
		for i, id := range ids {
			out[i] = resolved[id]
		}
		return out
	}
	if len(unresolved) == 0 {
		return ordered(), nil
	}
	store := c.persistence()
	if store == nil {
		for _, id := range unresolved {
			set(LogicalProjectionResult[V]{SessionID: id, Status: StatusRejected, Reason: notFound(id, nil)})
		}
		return ordered(), nil
	}
	persisted, err := listPersisted(signal, store)
	if err == nil {
		err = abortCause(signal)
	}
	if err != nil {
		if cause := abortCause(signal); cause != nil {
			return nil, cause
		}
		for _, id := range unresolved {
			set(LogicalProjectionResult[V]{SessionID: id, Status: StatusRejected, Reason: err})
		}
		return ordered(), nil
	}
	persistedByID := map[session.SessionID]session.SessionHeader{}
	for _, snapshot := range persisted {
		persistedByID[snapshot.Header.ID] = snapshot.Header
	}
	resolvePersisted := func(id session.SessionID) error {
		listed, ok := persistedByID[id]
		if !ok {
			if attached := c.live(id); attached != nil {
				result, err := projectSource(signal, id, sourceLive(attached), project)
				if err != nil {
					return err
				}
				set(result)
			} else {
				set(LogicalProjectionResult[V]{SessionID: id, Status: StatusRejected, Reason: notFound(id, nil)})
			}
			return nil
		}
		fail := func(err error) error {
			if cause := abortCause(signal); cause != nil {
				return cause
			}
			set(LogicalProjectionResult[V]{SessionID: id, Status: StatusRejected, Reason: err})
			return nil
		}
		if err := abortCause(signal); err != nil {
			return fail(err)
		}
		loaded, err := inspectPersisted(signal, store, id)
		if err == nil {
			err = abortCause(signal)
		}
		if err != nil {
			return fail(err)
		}
		if attached := c.live(id); attached != nil {
			result, err := projectSource(signal, id, sourceLive(attached), project)
			if err != nil {
				return fail(err)
			}
			set(result)
			return nil
		}
		if err := AssertSessionHeadersCompatible(loaded.Header, listed); err != nil {
			return fail(err)
		}
		result, err := projectSource(signal, id, LogicalSessionSource{Header: loaded.Header, Events: loaded.Events}, project)
		if err != nil {
			return fail(err)
		}
		set(result)
		return nil
	}
	var cursorMu sync.Mutex
	cursor := 0
	workerCount := min(c.persistedReadConcurrency, len(unresolved))
	failures := make([]error, workerCount)
	var wait sync.WaitGroup
	for w := range workerCount {
		wait.Go(func() {
			for {
				if err := abortCause(signal); err != nil {
					failures[w] = err
					return
				}
				cursorMu.Lock()
				index := cursor
				cursor++
				cursorMu.Unlock()
				if index >= len(unresolved) {
					return
				}
				if err := resolvePersisted(unresolved[index]); err != nil {
					failures[w] = err
					return
				}
			}
		})
	}
	wait.Wait()
	if err := abortCause(signal); err != nil {
		return nil, err
	}
	if err := errors.Join(failures...); err != nil {
		return nil, err
	}
	return ordered(), nil
}

// projectSource runs the synchronous projector; a projector failure is a
// rejected result, cancellation the batch failure.
func projectSource[V any](signal context.Context, id session.SessionID, source LogicalSessionSource, project func(LogicalSessionSource) (V, error)) (LogicalProjectionResult[V], error) {
	if err := abortCause(signal); err != nil {
		return LogicalProjectionResult[V]{}, err
	}
	value, err := project(source)
	if cause := abortCause(signal); cause != nil {
		return LogicalProjectionResult[V]{}, cause
	}
	if err != nil {
		return LogicalProjectionResult[V]{SessionID: id, Status: StatusRejected, Reason: err}, nil
	}
	return LogicalProjectionResult[V]{SessionID: id, Status: StatusFulfilled, Value: value}, nil
}

func sourceLive(live *session.Session) LogicalSessionSource {
	return LogicalSessionSource{Header: live.Header(), Events: live.Events()}
}

func listPersisted(signal context.Context, store persistence.SessionPersistence) ([]persistence.SessionPersistenceSnapshot, error) {
	snapshots, err := store.List(orBackground(signal))
	if err != nil {
		if cause := abortCause(signal); cause != nil {
			return nil, cause
		}
		return nil, NewSessionQueryError("session persistence listing failed: "+errorMessage(err), CodePersistenceFailed, err)
	}
	return snapshots, nil
}

func inspectPersisted(signal context.Context, store persistence.SessionPersistence, id session.SessionID) (*ColdSessionLog, error) {
	loaded, err := ReadColdSessionLog(signal, store, id)
	if err != nil {
		if cause := abortCause(signal); cause != nil {
			return nil, cause
		}
		var corruption *persistence.SessionPersistenceCorruptionError
		if errors.As(err, &corruption) {
			return nil, NewSessionQueryError(fmt.Sprintf("stored session \"%s\" is corrupt: %s", id, errorMessage(err)), CodeCorruptSession, err)
		}
		return nil, NewSessionQueryError(fmt.Sprintf("failed to read stored session \"%s\": %s", id, errorMessage(err)), CodePersistenceFailed, err)
	}
	return loaded, nil
}

func snapshotEvents(events []session.SessionEvent) ([]session.SessionEvent, error) {
	out := make([]session.SessionEvent, len(events))
	for i, event := range events {
		snapshot, err := cloneSessionEvent(event)
		if err != nil {
			return nil, err
		}
		out[i] = snapshot
	}
	return out, nil
}

// cloneSessionEvent detaches one event without semantic validation, like
// DSH's `structuredClone` in the corpus. Surface validity is the folded
// analyses' concern (`analyzeEventLog` reports SESSION_QUERY_INVALID_SURFACE);
// validating here would reject a log before a trace can report that its
// target seq does not exist, and would type errors DSH leaves untyped.
func cloneSessionEvent(event session.SessionEvent) (session.SessionEvent, error) {
	encoded, err := event.MarshalJSON()
	if err != nil {
		return session.SessionEvent{}, err
	}
	value, err := sf.ParseJSON(encoded)
	if err != nil {
		return session.SessionEvent{}, err
	}
	return session.EventFromValue(value)
}

func snapshotLive(live *session.Session) (*LogicalSession, error) {
	events, err := snapshotEvents(live.Events())
	if err != nil {
		return nil, err
	}
	return &LogicalSession{Header: cloneHeader(live.Header()), InheritedEventCount: live.InheritedEventCount(), Events: events}, nil
}

func compareSessions(a, b SessionRecord) int {
	if a.Header.CreatedAt != b.Header.CreatedAt {
		if b.Header.CreatedAt < a.Header.CreatedAt {
			return -1
		}
		return 1
	}
	return localeCompare(string(a.Header.ID), string(b.Header.ID))
}

func notFound(id session.SessionID, cause error) error {
	return NewSessionQueryError(fmt.Sprintf("session \"%s\" not found", id), CodeSessionNotFound, cause)
}

func errorMessage(err error) string {
	if err == nil {
		return "unknown error"
	}
	return err.Error()
}
