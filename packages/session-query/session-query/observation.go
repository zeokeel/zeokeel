// Port of DSH packages/session-query/session-query/src/observation.ts:
// shared live/prepared observations for Session page and lifecycle
// consumers.

package sessionquery

import (
	"context"
	"errors"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	persistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	projectioncache "github.com/zeokeel/zeokeel/packages/session/session-projection-cache"
)

// Observation sources.
const (
	ObservationLive     = "live"
	ObservationPrepared = "prepared"
)

// Projection modes for one observation.
const (
	ProjectionModeAll  = "all"
	ProjectionModeNone = "none"
)

// SessionObservationOptions is the projection work and cancellation
// requested for one exact observation.
type SessionObservationOptions struct {
	// Signal cancels while resolving a cold source (nil = none).
	Signal context.Context
	// ProjectionMode computes every projection ("all", the default) or
	// leaves projection state untouched ("none").
	ProjectionMode string
}

// SessionObservation is one exact immutable Session cut retained for the
// caller's read lifetime (DSH `Disposable`: call Dispose).
type SessionObservation struct {
	// Source is "live" or "prepared".
	Source string
	// Header is the immutable Session identity metadata.
	Header session.SessionHeader
	// InheritedEventCount is the exact fork-inherited event count.
	InheritedEventCount session.SessionLogOffset
	// PersistedEventCount (cold observations only) is how many of Events are
	// stored, before the in-memory interrupted-turn repairs; nil for live.
	PersistedEventCount *session.SessionLogOffset
	// Cursor is the last observed event seq, or -1 for an empty log.
	Cursor session.SessionSeqCursor
	// Revision is the durable source revision of a cold prepared observation.
	Revision persistence.SessionPersistenceRevision
	// Projections is the exact projection baseline at Cursor, when the
	// registry is mounted and projections were requested.
	Projections *sp.ProjectionSnapshot

	events   func() []session.SessionEvent
	retain   func() (*SessionObservation, error)
	dispose  func()
	disposed bool
	mu       sync.Mutex
}

// Events returns the immutable contiguous events at Cursor. A live
// observation materializes them on first read.
func (o *SessionObservation) Events() []session.SessionEvent { return o.events() }

// Retain retains the same immutable cut for another owner: an independently
// disposable lease.
func (o *SessionObservation) Retain() (*SessionObservation, error) {
	o.mu.Lock()
	disposed := o.disposed
	o.mu.Unlock()
	if disposed {
		return nil, fmt.Errorf("session observation \"%s\" is disposed", o.Header.ID)
	}
	return o.retain()
}

// Dispose releases this lease (idempotent).
func (o *SessionObservation) Dispose() {
	o.mu.Lock()
	if o.disposed {
		o.mu.Unlock()
		return
	}
	o.disposed = true
	o.mu.Unlock()
	if o.dispose != nil {
		o.dispose()
	}
}

// preparedEntry is one reusable cold observation: an unpublished restored
// Session plus the exact balanced log it represents, valid while the
// producing persistence instance still reports the same revision.
type preparedEntry struct {
	persistedEventCount session.SessionLogOffset
	persistenceIdentity any
	revision            persistence.SessionPersistenceRevision
	session             *session.Session
	events              []session.SessionEvent
	refs                int
}

// prepareRestored is the store's restore step for one cold observation. DSH's
// spec spies `ctx.sessions.prepare` to make the store reject a preparation for
// an owner that attached after the live check; the behaviour under test (retry
// the live path) is real, so the seam is a variable rather than a fake store.
var prepareRestored = (*session.SessionStore).PrepareRestored

// SessionObservationReader builds point observations without a corpus
// listing preflight. Cold reads are cached per session id, keyed by the
// persistence instance and the stat revision; the cache is bounded (LRU of
// unpinned entries) and entries pinned by active leases survive eviction and
// replacement.
type SessionObservationReader struct {
	ctx           cordis.Context
	cacheCapacity int

	mu    sync.Mutex
	order []session.SessionID
	cache map[session.SessionID]*preparedEntry
}

// NewSessionObservationReader builds a reader with the given capacity (<= 0
// = the default).
func NewSessionObservationReader(ctx cordis.Context, cacheCapacity int) *SessionObservationReader {
	if cacheCapacity <= 0 {
		cacheCapacity = SessionQueryDefaultPreparedSessionCacheSize
	}
	return &SessionObservationReader{ctx: ctx, cacheCapacity: cacheCapacity, cache: map[session.SessionID]*preparedEntry{}}
}

// Read observes one live-preferred Session and retains a cold preparation
// until disposal. Projection failures are SESSION_QUERY_CORRUPT_SESSION.
func (r *SessionObservationReader) Read(sessionID session.SessionID, options SessionObservationOptions) (*SessionObservation, error) {
	signal := options.Signal
	mode := options.ProjectionMode
	if mode == "" {
		mode = ProjectionModeAll
	}
	store, _ := r.ctx.Get(session.Key)
	liveOf := func() *session.Session {
		if store == nil {
			return nil
		}
		s, _ := store.Get(sessionID)
		return s
	}
	for {
		if err := observationAborted(signal); err != nil {
			return nil, err
		}
		if live := liveOf(); live != nil {
			return r.live(live, mode)
		}
		backend, ok := r.ctx.Get(persistence.Key)
		if !ok || backend == nil {
			return nil, notFound(sessionID, nil)
		}
		snapshot, err := r.statSource(signal, backend, sessionID)
		if err != nil {
			return nil, err
		}
		if attached := liveOf(); attached != nil {
			return r.live(attached, mode)
		}
		entry := r.cachedEntry(backend, sessionID, snapshot.Revision)
		if entry == nil {
			loaded, err := r.loadSource(signal, backend, sessionID)
			if err != nil {
				return nil, err
			}
			if err := observationAborted(signal); err != nil {
				return nil, err
			}
			if attached := liveOf(); attached != nil {
				return r.live(attached, mode)
			}
			seed := loaded.Events
			prepared, err := prepareRestored(store, sessionID, session.RestoredSessionOptions{
				Seed: seed, Meta: cloneHeader(loaded.Header), InheritedEventCount: loaded.InheritedEventCount, EventState: loaded.EventState,
			})
			if err != nil {
				// The store rejects an id with a live owner: that owner is the
				// fresher source, so retry the live path.
				if liveOf() != nil {
					continue
				}
				return nil, NewSessionQueryError(fmt.Sprintf("stored session \"%s\" is corrupt: %s", sessionID, errorMessage(err)), CodeCorruptSession, err)
			}
			entry = &preparedEntry{
				persistedEventCount: loaded.PersistedEventCount,
				persistenceIdentity: backend,
				revision:            snapshot.Revision,
				session:             prepared,
				events:              seed,
			}
			r.store(sessionID, entry)
		}
		var projections *sp.ProjectionSnapshot
		if mode != ProjectionModeNone {
			projections, err = r.preparedProjections(entry)
			if err != nil {
				return nil, NewSessionQueryError(fmt.Sprintf("failed to project session \"%s\": %s", sessionID, errorMessage(err)), CodeCorruptSession, err)
			}
		}
		return r.preparedLease(sessionID, entry, projections), nil
	}
}

func (r *SessionObservationReader) statSource(signal context.Context, backend persistence.SessionPersistence, sessionID session.SessionID) (*persistence.SessionPersistenceSnapshot, error) {
	snapshot, err := backend.Stat(orBackground(signal), sessionID)
	if err != nil {
		if aborted := observationAborted(signal); aborted != nil {
			return nil, aborted
		}
		return nil, mapPersistenceFailure(sessionID, err)
	}
	if aborted := observationAborted(signal); aborted != nil {
		return nil, aborted
	}
	if snapshot == nil {
		return nil, notFound(sessionID, nil)
	}
	if snapshot.Header.ID != sessionID {
		return nil, NewSessionQueryError(fmt.Sprintf("session persistence returned \"%s\" for \"%s\"", snapshot.Header.ID, sessionID), CodeSourceConflict, nil)
	}
	return snapshot, nil
}

func (r *SessionObservationReader) loadSource(signal context.Context, backend persistence.SessionPersistence, sessionID session.SessionID) (*ColdSessionLog, error) {
	loaded, err := ReadColdSessionLog(signal, backend, sessionID)
	if err != nil {
		if aborted := observationAborted(signal); aborted != nil {
			return nil, aborted
		}
		return nil, mapPersistenceFailure(sessionID, err)
	}
	return loaded, nil
}

func sameIdentity(a, b any) (same bool) {
	defer func() {
		if recover() != nil {
			same = false
		}
	}()
	return a == b
}

// cachedEntry returns a still-valid cached entry and marks it most recently used.
func (r *SessionObservationReader) cachedEntry(identity any, sessionID session.SessionID, revision persistence.SessionPersistenceRevision) *preparedEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	cached := r.cache[sessionID]
	if cached == nil || !sameIdentity(cached.persistenceIdentity, identity) || cached.revision != revision {
		return nil
	}
	r.touch(sessionID)
	return cached
}

func (r *SessionObservationReader) touch(sessionID session.SessionID) {
	for i, id := range r.order {
		if id == sessionID {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
	r.order = append(r.order, sessionID)
}

// store inserts or replaces the entry for one id, then evicts past the capacity.
func (r *SessionObservationReader) store(sessionID session.SessionID, entry *preparedEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cache[sessionID] = entry
	r.touch(sessionID)
	r.evictPastCapacity(entry)
}

// evictPastCapacity evicts the oldest unpinned entries until the cache fits;
// keep (the entry being stored, about to be leased) is never evicted.
func (r *SessionObservationReader) evictPastCapacity(keep *preparedEntry) {
	if len(r.cache) <= r.cacheCapacity {
		return
	}
	for _, id := range append([]session.SessionID{}, r.order...) {
		candidate := r.cache[id]
		if candidate == keep || candidate.refs > 0 {
			continue
		}
		delete(r.cache, id)
		for i, ordered := range r.order {
			if ordered == id {
				r.order = append(r.order[:i], r.order[i+1:]...)
				break
			}
		}
		if len(r.cache) <= r.cacheCapacity {
			return
		}
	}
}

// cachedIDs reports the cached ids in LRU order (Go-only test seam).
func (r *SessionObservationReader) cachedIDs() []session.SessionID {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]session.SessionID{}, r.order...)
}

func (r *SessionObservationReader) preparedLease(sessionID session.SessionID, entry *preparedEntry, projections *sp.ProjectionSnapshot) *SessionObservation {
	r.mu.Lock()
	entry.refs++
	r.mu.Unlock()
	var lease func() *SessionObservation
	lease = func() *SessionObservation {
		count := entry.persistedEventCount
		cursor := session.SessionSeqCursor(-1)
		if n := len(entry.events); n > 0 {
			cursor = session.SessionSeqCursor(entry.events[n-1].Seq)
		}
		observation := &SessionObservation{
			Source:              ObservationPrepared,
			Header:              entry.session.Header(),
			InheritedEventCount: entry.session.InheritedEventCount(),
			PersistedEventCount: &count,
			Cursor:              cursor,
			Revision:            entry.revision,
			Projections:         projections,
			events:              func() []session.SessionEvent { return entry.events },
		}
		observation.retain = func() (*SessionObservation, error) {
			r.mu.Lock()
			entry.refs++
			r.mu.Unlock()
			return lease(), nil
		}
		observation.dispose = func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			entry.refs--
			if entry.refs == 0 {
				r.evictPastCapacity(nil)
			}
		}
		return observation
	}
	_ = sessionID
	return lease()
}

func (r *SessionObservationReader) live(s *session.Session, mode string) (*SessionObservation, error) {
	// The cut is the log length now; the log only appends.
	seq := s.Seq()
	var projections *sp.ProjectionSnapshot
	if mode != ProjectionModeNone {
		if registry, ok := r.ctx.Get(sp.Key); ok && registry != nil {
			snapshot, err := safeSnapshot(registry, s)
			if err != nil {
				return nil, NewSessionQueryError(fmt.Sprintf("failed to project session \"%s\": %s", s.ID(), errorMessage(err)), CodeCorruptSession, err)
			}
			projections = &snapshot
		}
	}
	var once sync.Once
	var materialized []session.SessionEvent
	events := func() []session.SessionEvent {
		once.Do(func() { materialized = s.SnapshotEvents(0, seq) })
		return materialized
	}
	var lease func() *SessionObservation
	lease = func() *SessionObservation {
		observation := &SessionObservation{
			Source:              ObservationLive,
			Header:              s.Header(),
			InheritedEventCount: s.InheritedEventCount(),
			Cursor:              session.SessionSeqCursor(seq) - 1,
			Projections:         projections,
			events:              events,
		}
		observation.retain = func() (*SessionObservation, error) { return lease(), nil }
		return observation
	}
	return lease(), nil
}

// safeSnapshot contains a panicking unit (DSH: a thrown projection error).
func safeSnapshot(registry *sp.SessionProjectionRegistry, s *session.Session) (snapshot sp.ProjectionSnapshot, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = panicError(recovered)
		}
	}()
	return registry.Snapshot(s, nil)
}

func panicError(recovered any) error {
	if err, ok := recovered.(error); ok {
		return err
	}
	return fmt.Errorf("%v", recovered)
}

func (r *SessionObservationReader) preparedProjections(entry *preparedEntry) (snapshot *sp.ProjectionSnapshot, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			snapshot, err = nil, panicError(recovered)
		}
	}()
	registry, ok := r.ctx.Get(sp.Key)
	if !ok || registry == nil {
		return nil, nil
	}
	var result sp.ProjectionSnapshot
	if cache, ok := r.ctx.Get(projectioncache.Key); ok && cache != nil {
		result, err = cache.HydratePrepared(entry.session, entry.events)
	} else {
		result, err = registry.Hydrate(entry.session, sp.ProjectionCheckpoint{}, entry.events, 0)
	}
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func observationAborted(signal context.Context) error {
	if signal == nil || signal.Err() == nil {
		return nil
	}
	return NewSessionQueryError("session observation was aborted", CodeAborted, context.Cause(signal))
}

func mapPersistenceFailure(sessionID session.SessionID, err error) error {
	var missing *persistence.SessionPersistenceNotFoundError
	if errors.As(err, &missing) {
		return notFound(sessionID, err)
	}
	var corruption *persistence.SessionPersistenceCorruptionError
	if errors.As(err, &corruption) {
		return NewSessionQueryError(fmt.Sprintf("stored session \"%s\" is corrupt: %s", sessionID, corruption.Error()), CodeCorruptSession, err)
	}
	return NewSessionQueryError(fmt.Sprintf("failed to observe session \"%s\": %s", sessionID, errorMessage(err)), CodePersistenceFailed, err)
}
