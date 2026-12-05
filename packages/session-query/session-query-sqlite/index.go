// Port of DSH packages/session-query/session-query-sqlite/src/index.ts: the
// concrete session-query service with SQLite FTS5 over the live-preferred
// corpus.

package sessionquerysqlite

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	persistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// SessionQuerySqlitePathKey is the boot-context slot for a launcher-owned
// absolute path to this process's derived query index.
const SessionQuerySqlitePathKey = "launcherSessionQueryPath"

// SessionQuerySqliteDefaultLimit is the default result page size.
const SessionQuerySqliteDefaultLimit = 20

// SessionQuerySqliteMaxLimit is the maximum accepted result page size.
const SessionQuerySqliteMaxLimit = 100

// SessionQuerySqliteSnippetChars is the default maximum snippet length in
// Unicode code points.
const SessionQuerySqliteSnippetChars = 240

// One transient source change gets a retry; repeated churn fails.
const stableObservationAttempts = 2

// OpenAt is the SQLite opening phase; "never" disables full-text search.
type OpenAt = string

// Open phases.
const (
	OpenAtStartup     OpenAt = "startup"
	OpenAtFirstSearch OpenAt = "first-search"
	OpenAtNever       OpenAt = "never"
)

// Config is the combined session-query configuration backed by SQLite
// full-text search (nil optional fields = DSH defaults).
type Config struct {
	// Path is the dedicated derived-index path; `:memory:` is supported.
	Path string `json:"path"`
	// OpenAt opens at activation ("startup", default), at the first search,
	// or "never" (search fails with SESSION_QUERY_SEARCH_DISABLED).
	OpenAt *string `json:"openAt,omitempty"`
	// JournalMode is the SQLite journal mode. Defaults to `wal`.
	JournalMode *string `json:"journalMode,omitempty"`
	// DefaultLimit is the page size when a request omits one. Defaults to 20.
	DefaultLimit *int `json:"defaultLimit,omitempty"`
	// MaxLimit is the largest accepted page size. Defaults to 100.
	MaxLimit *int `json:"maxLimit,omitempty"`
	// SnippetChars is the maximum snippet length in code points. Defaults to 240.
	SnippetChars *int `json:"snippetChars,omitempty"`
	// ReadWindowMax is the inherited raw read window maximum. Defaults to 50.
	ReadWindowMax *int `json:"readWindowMax,omitempty"`
	// PersistedReadConcurrency defaults to 4.
	PersistedReadConcurrency *int `json:"persistedReadConcurrency,omitempty"`
	// PreparedSessionCacheSize defaults to 5.
	PreparedSessionCacheSize *int `json:"preparedSessionCacheSize,omitempty"`
}

// ResolvedConfig is the validated and defaulted backend configuration.
type ResolvedConfig struct {
	Path                     string
	OpenAt                   OpenAt
	JournalMode              JournalMode
	DefaultLimit             int
	MaxLimit                 int
	SnippetChars             int
	ReadWindowMax            int
	PersistedReadConcurrency int
	PreparedSessionCacheSize int
}

// ConfigSchema is DSH's `SqliteSessionQueryEngine.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("path", schemastery.String().Required()),
	schemastery.Field("openAt", schemastery.Union("startup", "first-search", "never").Default("startup")),
	schemastery.Field("journalMode", schemastery.Union("wal", "delete", "truncate", "persist").Default("wal")),
	schemastery.Field("defaultLimit", schemastery.Number().Step(1).Min(1).Max(SqliteMaxPageLimit).Default(SessionQuerySqliteDefaultLimit)),
	schemastery.Field("maxLimit", schemastery.Number().Step(1).Min(1).Max(SqliteMaxPageLimit).Default(SessionQuerySqliteMaxLimit)),
	schemastery.Field("snippetChars", schemastery.Number().Step(1).Min(1).Default(SessionQuerySqliteSnippetChars)),
	schemastery.Field("readWindowMax", schemastery.Number().Step(1).Min(0).Default(sq.SessionQueryReadWindowMax)),
	schemastery.Field("persistedReadConcurrency", schemastery.Number().Step(1).Min(1).Max(session.MaxSafeInteger).Default(sq.SessionQueryDefaultPersistedInspectConcurrency)),
	schemastery.Field("preparedSessionCacheSize", schemastery.Number().Step(1).Min(1).Max(session.MaxSafeInteger).Default(sq.SessionQueryDefaultPreparedSessionCacheSize)),
)

type observedSession struct {
	header              session.SessionHeader
	inheritedEventCount session.SessionLogOffset
	documents           []sq.SessionEventSearchDocument
	fingerprint         string
}

type observedPersistedSession struct {
	header   session.SessionHeader
	revision persistence.SessionPersistenceRevision
	loaded   *observedSession
}

// bindingIdentity is the DSH per-mount `Symbol()`; it is never zero-sized so
// distinct allocations never compare equal.
type bindingIdentity struct{ _ byte }

// persistenceBinding is one observed mount of the optional persistence
// service (nil service = unmounted).
type persistenceBinding struct {
	identity *bindingIdentity
	service  persistence.SessionPersistence
}

type observation struct {
	binding        persistenceBinding
	persistedOrder []session.SessionID
	persisted      map[session.SessionID]*observedPersistedSession
	liveOrder      []session.SessionID
	live           map[session.SessionID]*observedSession
}

type cursorPayload struct {
	Version     int    `json:"version"`
	Instance    string `json:"instance"`
	Scope       string `json:"scope"`
	Fingerprint string `json:"fingerprint"`
	Generation  string `json:"generation"`
	Offset      int64  `json:"offset"`
}

type readiness struct {
	done chan struct{}
	err  error
}

// SqliteSessionQueryEngine is the concrete SQLite owner of the combined
// `ctx.sessionQuery` service; the embedded engine carries the inherited
// exact reads, filters, and traces.
type SqliteSessionQueryEngine struct {
	*sq.SessionQueryEngine
	ctx cordis.Context
	// Config is the validated and defaulted backend configuration.
	Config ResolvedConfig

	instance string
	gate     chan struct{}

	mu               sync.Mutex
	ready            *readiness
	db               *conn
	binding          persistenceBinding
	lastPersistence  *bindingIdentity
	persistenceEpoch int64
	globalGeneration int64
	localGeneration  int64
	closed           bool
	closeOnce        sync.Once
	closeErr         error
}

// NewSqliteSessionQueryEngine validates config and builds the engine (not
// yet initialized or provided; see Plugin).
func NewSqliteSessionQueryEngine(ctx cordis.Context, config Config) (*SqliteSessionQueryEngine, error) {
	resolved, err := resolveConfig(config)
	if err != nil {
		return nil, err
	}
	engine := &SqliteSessionQueryEngine{ctx: ctx, Config: resolved, instance: randomUUID(), gate: make(chan struct{}, 1), binding: persistenceBinding{identity: &bindingIdentity{}}}
	base, err := sq.NewSessionQueryEngine(ctx, sq.Config{
		ReadWindowMax: &resolved.ReadWindowMax, PersistedReadConcurrency: &resolved.PersistedReadConcurrency, PreparedSessionCacheSize: &resolved.PreparedSessionCacheSize,
	}, engine)
	if err != nil {
		return nil, err
	}
	engine.SessionQueryEngine = base
	return engine, nil
}

// bindOptionalPersistence is DSH's `ctx.inject(['sessionPersistence'])`
// child fiber: every mount gets a fresh binding identity, and its disposal
// clears only its own binding.
func (e *SqliteSessionQueryEngine) bindOptionalPersistence() (*cordis.Fiber, error) {
	return e.ctx.Inject([]string{persistence.ServiceName}, func(child cordis.Context) error {
		service, _ := child.Get(persistence.Key)
		binding := persistenceBinding{identity: &bindingIdentity{}, service: service}
		e.mu.Lock()
		e.binding = binding
		e.mu.Unlock()
		_, err := child.EffectLabeled("sessionQuerySqlite.persistenceBinding", func() cordis.Effect {
			return cordis.Effect{cordis.CleanupOf(func() {
				e.mu.Lock()
				defer e.mu.Unlock()
				// A stale optional-service disposer cannot clear a replacement.
				if e.binding.identity == binding.identity {
					e.binding = persistenceBinding{identity: &bindingIdentity{}}
				}
			})}
		})
		return err
	})
}

func randomUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// afterReconcile is a test seam: it runs once a search has captured its
// reconciled persistence binding and before anything touches SQLite (DSH's
// spec spies `_reconcile` to unmount the source at that exact boundary).
var afterReconcile func()

func runAfterReconcile() {
	if hook := afterReconcile; hook != nil {
		hook()
	}
}

// SearchSessions implements sq.SearchBackend.
func (e *SqliteSessionQueryEngine) SearchSessions(signal context.Context, request sq.SessionSearchRequest) (sq.SessionSearchPage[sq.SessionSearchHit], error) {
	var page sq.SessionSearchPage[sq.SessionSearchHit]
	if err := e.assertSearchEnabled(); err != nil {
		return page, err
	}
	normalized, err := NormalizeSessionRequest(request, e.limits())
	if err != nil {
		return page, err
	}
	err = e.serialized(signal, func() error {
		if err := e.ensureReady(signal); err != nil {
			return err
		}
		binding, err := e.reconcile(signal)
		if err != nil {
			return err
		}
		runAfterReconcile()
		if err := assertNotAborted(signal); err != nil {
			return err
		}
		generation := strconv.FormatInt(e.globalGeneration, 10)
		fingerprint := RequestFingerprintSessions(normalized)
		offset := int64(0)
		if normalized.Cursor != "" {
			if offset, err = decodeCursor(normalized.Cursor, e.instance, "sessions", fingerprint, generation); err != nil {
				return err
			}
		}
		rows, err := e.querySessions(normalized, offset, binding)
		if err != nil {
			return err
		}
		page.Items = []sq.SessionSearchHit{}
		for i, r := range rows {
			if i >= normalized.Limit {
				page.NextCursor = encodeCursor(cursorPayload{1, e.instance, "sessions", fingerprint, generation, offset + int64(normalized.Limit)})
				break
			}
			page.Items = append(page.Items, e.sessionHit(r))
		}
		return nil
	})
	return page, err
}

// SearchEvents implements sq.SearchBackend.
func (e *SqliteSessionQueryEngine) SearchEvents(signal context.Context, request sq.SessionEventSearchRequest) (sq.SessionEventSearchPage, error) {
	var page sq.SessionEventSearchPage
	if err := e.assertSearchEnabled(); err != nil {
		return page, err
	}
	normalized, err := NormalizeEventRequest(request, e.limits())
	if err != nil {
		return page, err
	}
	err = e.serialized(signal, func() error {
		if err := e.ensureReady(signal); err != nil {
			return err
		}
		binding, err := e.reconcile(signal)
		if err != nil {
			return err
		}
		runAfterReconcile()
		if err := assertNotAborted(signal); err != nil {
			return err
		}
		target, generation, err := e.targetObservation(normalized.SessionID, binding)
		if err != nil {
			return err
		}
		fingerprint := RequestFingerprintEvents(normalized)
		offset := int64(0)
		if normalized.Cursor != "" {
			if offset, err = decodeCursor(normalized.Cursor, e.instance, "events", fingerprint, generation); err != nil {
				return err
			}
		}
		rows, err := e.queryEvents(normalized, offset, binding)
		if err != nil {
			return err
		}
		page.Session = target
		page.Items = []sq.SessionEventSearchHit{}
		for i, r := range rows {
			if i >= normalized.Limit {
				page.NextCursor = encodeCursor(cursorPayload{1, e.instance, "events", fingerprint, generation, offset + int64(normalized.Limit)})
				break
			}
			page.Items = append(page.Items, e.eventHit(r))
		}
		return nil
	})
	return page, err
}

func (e *SqliteSessionQueryEngine) limits() QueryLimits {
	return QueryLimits{DefaultLimit: e.Config.DefaultLimit, MaxLimit: e.Config.MaxLimit}
}

// Close closes the database after every accepted operation reaches
// quiescence (idempotent).
func (e *SqliteSessionQueryEngine) Close() error {
	e.closeOnce.Do(func() {
		e.mu.Lock()
		e.closed = true
		e.mu.Unlock()
		e.gate <- struct{}{}
		defer func() { <-e.gate }()
		e.mu.Lock()
		ready := e.ready
		e.mu.Unlock()
		if ready != nil {
			<-ready.done
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.db != nil {
			e.closeErr = e.db.close()
			e.db = nil
		}
	})
	return e.closeErr
}

// assertSearchEnabled refuses full-text calls under openAt "never" before
// any request normalization or SQLite work.
func (e *SqliteSessionQueryEngine) assertSearchEnabled() error {
	if e.Config.OpenAt != OpenAtNever {
		return nil
	}
	return sq.NewSessionQueryError(`session search is disabled: this deployment configures the session-query index with openAt "never"`, sq.CodeSearchDisabled, nil)
}

func (e *SqliteSessionQueryEngine) open() error {
	db, err := openSearchDatabase(e.Config.Path, e.Config.JournalMode)
	if err != nil {
		return err
	}
	state, err := db.get("SELECT global_generation FROM search_state WHERE singleton = 1")
	if err != nil {
		_ = db.close()
		return err
	}
	e.mu.Lock()
	e.db = db
	e.globalGeneration = state.int("global_generation")
	e.localGeneration = e.globalGeneration
	e.mu.Unlock()
	return nil
}

func doneOf(signal context.Context) <-chan struct{} {
	if signal == nil {
		return nil
	}
	return signal.Done()
}

func (e *SqliteSessionQueryEngine) ensureReady(signal context.Context) error {
	e.mu.Lock()
	if e.ready == nil {
		ready := &readiness{done: make(chan struct{})}
		e.ready = ready
		go func() {
			ready.err = e.open()
			close(ready.done)
		}()
	}
	ready := e.ready
	e.mu.Unlock()
	if signal != nil && signal.Err() != nil {
		return abortedError()
	}
	select {
	case <-ready.done:
	case <-doneOf(signal):
		return abortedError()
	}
	if ready.err != nil {
		return sq.NewSessionQueryError("session-search SQLite index failed to open: "+ready.err.Error(), sq.CodeIndexFailed, ready.err)
	}
	return nil
}

func (e *SqliteSessionQueryEngine) isClosed() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.closed
}

// serialized runs operation after every previously accepted operation; a
// cancelled wait leaves the queue.
func (e *SqliteSessionQueryEngine) serialized(signal context.Context, operation func() error) error {
	if e.isClosed() {
		return indexClosed()
	}
	if signal != nil && signal.Err() != nil {
		return abortedError()
	}
	select {
	case e.gate <- struct{}{}:
	case <-doneOf(signal):
		return abortedError()
	}
	defer func() { <-e.gate }()
	if e.isClosed() {
		return indexClosed()
	}
	if err := assertNotAborted(signal); err != nil {
		return err
	}
	return operation()
}

func (e *SqliteSessionQueryEngine) currentBinding() persistenceBinding {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.binding
}

func (e *SqliteSessionQueryEngine) store() *session.SessionStore {
	store, _ := e.ctx.Get(session.Key)
	return store
}

type indexedPersistedRow struct {
	revision   string
	generation int64
}

type indexedLiveRow struct {
	fingerprint string
	persisted   int64
}

func (e *SqliteSessionQueryEngine) reconcile(signal context.Context) (persistenceBinding, error) {
	if err := assertNotAborted(signal); err != nil {
		return persistenceBinding{}, err
	}
	db := e.db
	persistedRows, err := db.all("SELECT id, revision, generation FROM persisted_sessions")
	if err != nil {
		return persistenceBinding{}, indexFailure(err)
	}
	liveRows, err := db.all("SELECT id, fingerprint, persisted, generation FROM temp.live_sessions")
	if err != nil {
		return persistenceBinding{}, indexFailure(err)
	}
	persistedByID := map[session.SessionID]indexedPersistedRow{}
	persistedIDs := []session.SessionID{}
	for _, r := range persistedRows {
		id := session.SessionID(r.str("id"))
		persistedIDs = append(persistedIDs, id)
		persistedByID[id] = indexedPersistedRow{revision: r.str("revision"), generation: r.int("generation")}
	}
	liveByID := map[session.SessionID]indexedLiveRow{}
	liveIDs := []session.SessionID{}
	for _, r := range liveRows {
		id := session.SessionID(r.str("id"))
		liveIDs = append(liveIDs, id)
		liveByID[id] = indexedLiveRow{fingerprint: r.str("fingerprint"), persisted: r.int("persisted")}
	}
	observed, err := e.observeStable(persistedByID, signal)
	if err != nil {
		return persistenceBinding{}, err
	}
	if err := assertNotAborted(signal); err != nil {
		return persistenceBinding{}, err
	}
	var persistentChanges []*observedPersistedSession
	var persistentDeletes []session.SessionID
	if observed.binding.service != nil {
		for _, id := range observed.persistedOrder {
			if entry := observed.persisted[id]; entry.loaded != nil {
				persistentChanges = append(persistentChanges, entry)
			}
		}
		for _, id := range persistedIDs {
			if _, ok := observed.persisted[id]; !ok {
				persistentDeletes = append(persistentDeletes, id)
			}
		}
	}
	var liveChanges []*observedSession
	for _, id := range observed.liveOrder {
		entry := observed.live[id]
		indexed, ok := liveByID[id]
		persisted := int64(0)
		if _, ok := observed.persisted[id]; ok {
			persisted = 1
		}
		if !ok || indexed.fingerprint != entry.fingerprint || indexed.persisted != persisted {
			liveChanges = append(liveChanges, entry)
		}
	}
	var liveDeletes []session.SessionID
	for _, id := range liveIDs {
		if _, ok := observed.live[id]; !ok {
			liveDeletes = append(liveDeletes, id)
		}
	}
	pointerChanged := e.lastPersistence != nil && e.lastPersistence != observed.binding.identity
	hasWrites := len(persistentChanges) > 0 || len(persistentDeletes) > 0 || len(liveChanges) > 0 || len(liveDeletes) > 0

	mainGeneration, err := e.mainGeneration()
	if err != nil {
		return persistenceBinding{}, indexFailure(err)
	}
	nextLocal := e.localGeneration
	if len(persistentChanges) > 0 || len(persistentDeletes) > 0 {
		mainGeneration++
	}
	type liveReplacement struct {
		entry      *observedSession
		generation int64
		persisted  bool
	}
	replacements := make([]liveReplacement, 0, len(liveChanges))
	for _, entry := range liveChanges {
		nextLocal = max(nextLocal, mainGeneration) + 1
		_, persisted := observed.persisted[entry.header.ID]
		replacements = append(replacements, liveReplacement{entry, nextLocal, persisted})
	}

	if hasWrites {
		began := false
		err := func() error {
			if err := db.exec("BEGIN IMMEDIATE"); err != nil {
				return err
			}
			began = true
			for _, id := range persistentDeletes {
				if err := e.deleteSession("persisted", id); err != nil {
					return err
				}
			}
			for _, entry := range persistentChanges {
				if err := e.replacePersistedSession(entry.loaded, entry.revision, mainGeneration); err != nil {
					return err
				}
			}
			if len(persistentChanges) > 0 || len(persistentDeletes) > 0 {
				if err := db.exec("UPDATE search_state SET global_generation = ? WHERE singleton = 1", mainGeneration); err != nil {
					return err
				}
			}
			for _, id := range liveDeletes {
				if err := e.deleteSession("live", id); err != nil {
					return err
				}
			}
			for _, replacement := range replacements {
				if err := e.replaceLiveSession(replacement.entry, replacement.generation, replacement.persisted); err != nil {
					return err
				}
			}
			return db.exec("COMMIT")
		}()
		if err != nil {
			if began {
				// The original SQLite failure remains the actionable cause.
				_ = db.exec("ROLLBACK")
			}
			return persistenceBinding{}, sq.NewSessionQueryError("session-search reconciliation failed: "+err.Error(), sq.CodeIndexFailed, err)
		}
	}
	if hasWrites || pointerChanged {
		e.globalGeneration++
	}
	if pointerChanged {
		e.persistenceEpoch++
	}
	e.localGeneration = nextLocal
	e.lastPersistence = observed.binding.identity
	return observed.binding, nil
}

func indexFailure(err error) error {
	return sq.NewSessionQueryError("session-search reconciliation failed: "+err.Error(), sq.CodeIndexFailed, err)
}

func (e *SqliteSessionQueryEngine) observeStable(indexed map[session.SessionID]indexedPersistedRow, signal context.Context) (*observation, error) {
	for range stableObservationAttempts {
		if err := assertNotAborted(signal); err != nil {
			return nil, err
		}
		binding := e.currentBinding()
		store := e.store()
		initiallyLive := map[session.SessionID]bool{}
		for _, s := range store.List() {
			initiallyLive[s.ID()] = true
		}
		result := &observation{binding: binding, persisted: map[session.SessionID]*observedPersistedSession{}, live: map[session.SessionID]*observedSession{}}
		if binding.service != nil {
			retry, err := func() (bool, error) {
				canReuseIndexed := e.lastPersistence == nil || e.lastPersistence == binding.identity
				before, err := binding.service.List(orBackground(signal))
				if err != nil {
					return false, err
				}
				if err := assertNotAborted(signal); err != nil {
					return false, err
				}
				order, persisted, err := materializePersistenceSnapshots(before)
				if err != nil {
					return false, err
				}
				result.persistedOrder, result.persisted = order, persisted
				for _, id := range order {
					entry := persisted[id]
					if row, ok := indexed[id]; canReuseIndexed && ok && row.revision == string(entry.revision) {
						continue
					}
					// Skip work already shadowed by a live owner.
					if initiallyLive[id] {
						continue
					}
					if _, live := store.Get(id); live {
						continue
					}
					if err := assertNotAborted(signal); err != nil {
						return false, err
					}
					loaded, err := sq.ReadColdSessionLog(signal, binding.service, id)
					if err != nil {
						return false, err
					}
					if err := assertNotAborted(signal); err != nil {
						return false, err
					}
					if err := sq.AssertSessionHeadersCompatible(entry.header, loaded.Header); err != nil {
						return false, err
					}
					observedLoaded, err := observeSession(loaded.Header, loaded.InheritedEventCount, loaded.Events)
					if err != nil {
						return false, err
					}
					entry.loaded = observedLoaded
				}
				if err := assertNotAborted(signal); err != nil {
					return false, err
				}
				afterSnapshots, err := binding.service.List(orBackground(signal))
				if err != nil {
					return false, err
				}
				if err := assertNotAborted(signal); err != nil {
					return false, err
				}
				_, after, err := materializePersistenceSnapshots(afterSnapshots)
				if err != nil {
					return false, err
				}
				if !samePersistenceSnapshots(persisted, after) {
					return true, nil
				}
				return e.currentBinding().identity != binding.identity, nil
			}()
			if err != nil {
				if isAbort(err) || (signal != nil && signal.Err() != nil) {
					return nil, sq.NewSessionQueryError("session-search aborted", sq.CodeAborted, err)
				}
				if e.currentBinding().identity != binding.identity {
					continue
				}
				var queryError *sq.SessionQueryError
				if errors.As(err, &queryError) {
					return nil, err
				}
				return nil, sq.NewSessionQueryError("session-search persistence observation failed: "+err.Error(), sq.CodePersistenceFailed, err)
			}
			if retry {
				continue
			}
		}
		for _, s := range store.List() {
			observedLive, err := observeSession(s.Header(), s.InheritedEventCount(), s.Events())
			if err != nil {
				return nil, err
			}
			if durable, ok := result.persisted[s.ID()]; ok {
				if err := sq.AssertSessionHeadersCompatible(observedLive.header, durable.header); err != nil {
					return nil, err
				}
			}
			result.liveOrder = append(result.liveOrder, s.ID())
			result.live[s.ID()] = observedLive
		}
		if !sameSessionIDs(initiallyLive, result.live) {
			continue
		}
		return result, nil
	}
	return nil, sq.NewSessionQueryError("session-search persistence observation did not stabilize after one retry", sq.CodePersistenceFailed, nil)
}

func (e *SqliteSessionQueryEngine) mainGeneration() (int64, error) {
	state, err := e.db.get("SELECT global_generation FROM search_state WHERE singleton = 1")
	if err != nil {
		return 0, err
	}
	return state.int("global_generation"), nil
}

func (e *SqliteSessionQueryEngine) deleteSession(source string, id session.SessionID) error {
	if source == "persisted" {
		if err := e.db.exec("DELETE FROM persisted_docs WHERE session_id = ?", string(id)); err != nil {
			return err
		}
		return e.db.exec("DELETE FROM persisted_sessions WHERE id = ?", string(id))
	}
	if err := e.db.exec("DELETE FROM temp.live_docs WHERE session_id = ?", string(id)); err != nil {
		return err
	}
	return e.db.exec("DELETE FROM temp.live_sessions WHERE id = ?", string(id))
}

func (e *SqliteSessionQueryEngine) insertDocuments(table string, documents []sq.SessionEventSearchDocument) error {
	statement := `
      INSERT INTO ` + table + ` (text, session_id, seq, type, time, surface, codepoint_length)
      VALUES (?, ?, ?, ?, ?, ?, ?)
    `
	for _, document := range documents {
		text := SanitizeFtsText(document.Text)
		if err := e.db.exec(statement, text, string(document.SessionID), int64(document.Seq), document.Type, document.Time, document.Surface, int64(utf8.RuneCountInString(text))); err != nil {
			return err
		}
	}
	return nil
}

func (e *SqliteSessionQueryEngine) replacePersistedSession(entry *observedSession, revision persistence.SessionPersistenceRevision, generation int64) error {
	if err := e.deleteSession("persisted", entry.header.ID); err != nil {
		return err
	}
	args := append(headerBindings(entry.header, entry.inheritedEventCount), string(revision), generation)
	if err := e.db.exec(`
      INSERT INTO persisted_sessions
        (id, version, created_at, cwd, parent_session, seed_length, delegation_depth, agent_preset, revision, generation)
      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
    `, args...); err != nil {
		return err
	}
	return e.insertDocuments("persisted_docs", entry.documents)
}

func (e *SqliteSessionQueryEngine) replaceLiveSession(entry *observedSession, generation int64, persisted bool) error {
	if err := e.deleteSession("live", entry.header.ID); err != nil {
		return err
	}
	flag := int64(0)
	if persisted {
		flag = 1
	}
	args := append(headerBindings(entry.header, entry.inheritedEventCount), entry.fingerprint, flag, generation)
	if err := e.db.exec(`
      INSERT INTO temp.live_sessions
        (id, version, created_at, cwd, parent_session, seed_length, delegation_depth, agent_preset, fingerprint, persisted, generation)
      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
    `, args...); err != nil {
		return err
	}
	return e.insertDocuments("temp.live_docs", entry.documents)
}

func (e *SqliteSessionQueryEngine) querySessions(request NormalizedSessionRequest, offset int64, binding persistenceBinding) ([]row, error) {
	sessionWhere, err := BuildSessionWhere(request.SessionFilters)
	if err != nil {
		return nil, err
	}
	eventWhere, err := BuildEventWhere(request.EventFilters)
	if err != nil {
		return nil, err
	}
	if err := AssertFts5OuterPredicateCount(sessionWhere.PredicateCount + eventWhere.PredicateCount); err != nil {
		return nil, err
	}
	where := joinNonEmpty(sessionWhere.SQL, eventWhere.SQL)
	bindings := selectedDocumentsParams(request.Query, binding.service != nil)
	bindings = append(bindings, sessionWhere.Params...)
	bindings = append(bindings, eventWhere.Params...)
	bindings = append(bindings, int64(request.Limit)+1, offset)
	if err := AssertPortableBindingCount(len(bindings)); err != nil {
		return nil, err
	}
	filter := ""
	if where != "" {
		filter = "WHERE " + where
	}
	rows, err := e.db.all(`
      `+selectedDocumentsSQL+`,
      filtered AS (
        SELECT * FROM matched `+filter+`
      ),
      ranked AS (
        SELECT *, ROW_NUMBER() OVER (
          PARTITION BY session_id
          ORDER BY match_count DESC, document_length ASC, time DESC, seq DESC
        ) AS event_rank
        FROM filtered
      )
      SELECT * FROM ranked
      WHERE event_rank = 1
      ORDER BY match_count DESC, document_length ASC, time DESC, session_id ASC, seq DESC
      LIMIT ? OFFSET ?
    `, bindings...)
	if err != nil {
		return nil, sq.NewSessionQueryError("session-search query failed: "+err.Error(), sq.CodeIndexFailed, err)
	}
	return rows, nil
}

func (e *SqliteSessionQueryEngine) queryEvents(request NormalizedEventRequest, offset int64, binding persistenceBinding) ([]row, error) {
	eventWhere, err := BuildEventWhere(request.Filters)
	if err != nil {
		return nil, err
	}
	if err := AssertFts5OuterPredicateCount(1 + eventWhere.PredicateCount); err != nil {
		return nil, err
	}
	where := joinNonEmpty("session_id = ?", eventWhere.SQL)
	bindings := selectedDocumentsParams(request.Query, binding.service != nil)
	bindings = append(bindings, string(request.SessionID))
	bindings = append(bindings, eventWhere.Params...)
	bindings = append(bindings, int64(request.Limit)+1, offset)
	if err := AssertPortableBindingCount(len(bindings)); err != nil {
		return nil, err
	}
	rows, err := e.db.all(`
      `+selectedDocumentsSQL+`
      SELECT * FROM matched
      WHERE `+where+`
      ORDER BY match_count DESC, document_length ASC, time DESC, seq DESC
      LIMIT ? OFFSET ?
    `, bindings...)
	if err != nil {
		return nil, sq.NewSessionQueryError("session-search query failed: "+err.Error(), sq.CodeIndexFailed, err)
	}
	return rows, nil
}

func joinNonEmpty(parts ...string) string {
	kept := []string{}
	for _, part := range parts {
		if part != "" {
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, " AND ")
}

func (e *SqliteSessionQueryEngine) targetObservation(sessionID session.SessionID, binding persistenceBinding) (session.SessionHeader, string, error) {
	live, err := e.db.get(`SELECT
        id AS session_id, version, created_at, cwd, parent_session, seed_length, delegation_depth, agent_preset, generation
      FROM temp.live_sessions
      WHERE id = ?`, string(sessionID))
	if err != nil {
		return session.SessionHeader{}, "", indexFailure(err)
	}
	if live != nil {
		return rowHeader(live), fmt.Sprintf("live:%d", live.int("generation")), nil
	}
	if binding.service != nil {
		persisted, err := e.db.get(`SELECT
          id AS session_id, version, created_at, cwd, parent_session, seed_length, delegation_depth, agent_preset, generation
        FROM persisted_sessions
        WHERE id = ?`, string(sessionID))
		if err != nil {
			return session.SessionHeader{}, "", indexFailure(err)
		}
		if persisted != nil {
			return rowHeader(persisted), fmt.Sprintf("persisted:%d:%d", e.persistenceEpoch, persisted.int("generation")), nil
		}
	}
	return session.SessionHeader{}, "", sq.NewSessionQueryError(fmt.Sprintf("session \"%s\" not found", sessionID), sq.CodeSessionNotFound, nil)
}

func (e *SqliteSessionQueryEngine) sessionHit(r row) sq.SessionSearchHit {
	return sq.SessionSearchHit{
		SessionRecord: sq.SessionRecord{Header: rowHeader(r), Live: r.int("live") == 1, Persisted: r.int("persisted") == 1},
		BestMatch:     e.eventHit(r),
	}
}

func (e *SqliteSessionQueryEngine) eventHit(r row) sq.SessionEventSearchHit {
	return sq.SessionEventSearchHit{
		SessionEventRecord: sq.SessionEventRecord{
			SessionID: session.SessionID(r.str("session_id")), Seq: session.SessionSeq(r.int("seq")),
			Type: r.str("type"), Time: r.int("time"), Surface: r.str("surface"),
		},
		Snippet: MakeSnippet(r.str("marked_text"), e.Config.SnippetChars),
	}
}

// headerBindings are the header columns both session upserts bind, in INSERT order.
func headerBindings(header session.SessionHeader, inherited session.SessionLogOffset) []any {
	nullable := func(value string) any {
		if value == "" {
			return nil
		}
		return value
	}
	var seedLength, depth any
	if header.IsSeeded {
		seedLength = int64(inherited)
	}
	if header.DelegationDepth != nil {
		depth = int64(*header.DelegationDepth)
	}
	return []any{string(header.ID), int64(header.Version), header.CreatedAt, nullable(header.Cwd), nullable(string(header.ParentSession)), seedLength, depth, nullable(header.AgentPreset)}
}

const selectedDocumentsSQL = `WITH candidates AS (
      SELECT
        pd.session_id AS session_id,
        ps.version AS version,
        ps.created_at AS created_at,
        ps.cwd AS cwd,
        ps.parent_session AS parent_session,
        ps.seed_length AS seed_length,
        ps.delegation_depth AS delegation_depth,
        ps.agent_preset AS agent_preset,
        0 AS live,
        1 AS persisted,
        CAST(pd.seq AS INTEGER) AS seq,
        pd.type AS type,
        CAST(pd.time AS INTEGER) AS time,
        pd.surface AS surface,
        highlight(persisted_docs, 0, ?, ?) AS marked_text,
        CAST(pd.codepoint_length AS INTEGER) AS document_length
      FROM persisted_docs AS pd
      JOIN persisted_sessions AS ps ON ps.id = pd.session_id
      WHERE persisted_docs MATCH ?
        AND ? = 1
        AND NOT EXISTS (SELECT 1 FROM temp.live_sessions AS ls WHERE ls.id = pd.session_id)
      UNION ALL
      SELECT
        ld.session_id AS session_id,
        ls.version AS version,
        ls.created_at AS created_at,
        ls.cwd AS cwd,
        ls.parent_session AS parent_session,
        ls.seed_length AS seed_length,
        ls.delegation_depth AS delegation_depth,
        ls.agent_preset AS agent_preset,
        1 AS live,
        CASE WHEN ? = 1 THEN ls.persisted ELSE 0 END AS persisted,
        CAST(ld.seq AS INTEGER) AS seq,
        ld.type AS type,
        CAST(ld.time AS INTEGER) AS time,
        ld.surface AS surface,
        highlight(live_docs, 0, ?, ?) AS marked_text,
        CAST(ld.codepoint_length AS INTEGER) AS document_length
      FROM temp.live_docs AS ld
      JOIN temp.live_sessions AS ls ON ls.id = ld.session_id
      WHERE live_docs MATCH ?
    ), matched AS (
      SELECT *,
        (
          length(CAST(marked_text AS BLOB))
          - length(CAST(replace(marked_text, ?, '') AS BLOB))
        ) / ? AS match_count
      FROM candidates
    )`

func selectedDocumentsParams(query string, persistenceVisible bool) []any {
	expression := QuoteFtsData(query)
	visible := int64(0)
	if persistenceVisible {
		visible = 1
	}
	return []any{FtsHighlightStart, FtsHighlightEnd, expression, visible, visible, FtsHighlightStart, FtsHighlightEnd, expression, FtsHighlightStart, int64(len(FtsHighlightStart))}
}

func observeSession(header session.SessionHeader, inherited session.SessionLogOffset, events []session.SessionEvent) (*observedSession, error) {
	documents, err := sq.BuildSessionEventSearchDocuments(header.ID, events)
	if err != nil {
		return nil, err
	}
	encodedEvents := make([]json.RawMessage, len(events))
	for i, event := range events {
		encoded, err := event.MarshalJSON()
		if err != nil {
			return nil, err
		}
		encodedEvents[i] = encoded
	}
	encodedHeader, err := json.Marshal(header)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(jsJSON(object("header", json.RawMessage(encodedHeader), "inheritedEventCount", int64(inherited), "events", encodedEvents))))
	return &observedSession{header: header, inheritedEventCount: inherited, documents: documents, fingerprint: base64.RawURLEncoding.EncodeToString(digest[:])}, nil
}

func materializePersistenceSnapshots(snapshots []persistence.SessionPersistenceSnapshot) ([]session.SessionID, map[session.SessionID]*observedPersistedSession, error) {
	order := []session.SessionID{}
	result := map[session.SessionID]*observedPersistedSession{}
	for _, snapshot := range snapshots {
		header := snapshot.Header
		if header.DelegationDepth != nil {
			depth := *header.DelegationDepth
			header.DelegationDepth = &depth
		}
		if _, ok := result[header.ID]; ok {
			return nil, nil, fmt.Errorf("persistence listed duplicate session \"%s\"", header.ID)
		}
		order = append(order, header.ID)
		result[header.ID] = &observedPersistedSession{header: header, revision: snapshot.Revision}
	}
	return order, result, nil
}

func samePersistenceSnapshots(before, after map[session.SessionID]*observedPersistedSession) bool {
	if len(before) != len(after) {
		return false
	}
	for id, first := range before {
		second, ok := after[id]
		if !ok || first.revision != second.revision || !sameHeader(first.header, second.header) {
			return false
		}
	}
	return true
}

func sameSessionIDs(before map[session.SessionID]bool, after map[session.SessionID]*observedSession) bool {
	if len(before) != len(after) {
		return false
	}
	for id := range before {
		if _, ok := after[id]; !ok {
			return false
		}
	}
	return true
}

func depthOf(header session.SessionHeader) int {
	if header.DelegationDepth == nil {
		return 0
	}
	return *header.DelegationDepth
}

func sameHeader(a, b session.SessionHeader) bool {
	return a.ID == b.ID && a.CreatedAt == b.CreatedAt && a.Cwd == b.Cwd && a.ParentSession == b.ParentSession &&
		a.IsSeeded == b.IsSeeded && depthOf(a) == depthOf(b) && a.AgentPreset == b.AgentPreset
}

func rowHeader(r row) session.SessionHeader {
	header := session.SessionHeader{Version: session.SessionFormatVersion, ID: session.SessionID(r.str("session_id")), CreatedAt: r.int("created_at")}
	if cwd, ok := r.nullableStr("cwd"); ok {
		header.Cwd = cwd
	}
	if parent, ok := r.nullableStr("parent_session"); ok {
		header.ParentSession = session.SessionID(parent)
	}
	header.IsSeeded = r["seed_length"] != nil
	if r["delegation_depth"] != nil {
		depth := int(r.int("delegation_depth"))
		header.DelegationDepth = &depth
	}
	if preset, ok := r.nullableStr("agent_preset"); ok {
		header.AgentPreset = preset
	}
	return header
}

func encodeCursor(payload cursorPayload) sq.SessionSearchCursor {
	return sq.SessionSearchCursor(base64.RawURLEncoding.EncodeToString([]byte(jsJSON(payload))))
}

func decodeCursor(cursor sq.SessionSearchCursor, instance, scope, fingerprint, generation string) (int64, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(string(cursor), "="))
	if err != nil {
		return 0, invalidCursor(err)
	}
	var decoded struct {
		Version     *int     `json:"version"`
		Instance    string   `json:"instance"`
		Scope       string   `json:"scope"`
		Fingerprint string   `json:"fingerprint"`
		Generation  string   `json:"generation"`
		Offset      *float64 `json:"offset"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return 0, invalidCursor(err)
	}
	if decoded.Version == nil || *decoded.Version != 1 || decoded.Instance != instance || decoded.Scope != scope ||
		decoded.Fingerprint != fingerprint || decoded.Offset == nil || *decoded.Offset < 0 ||
		*decoded.Offset != float64(int64(*decoded.Offset)) || *decoded.Offset > session.MaxSafeInteger {
		return 0, invalidCursor(errors.New("cursor does not belong to this normalized request"))
	}
	if decoded.Generation != generation {
		return 0, sq.NewSessionQueryError("session-search cursor is stale because its relevant corpus changed", sq.CodeStaleCursor, nil)
	}
	return int64(*decoded.Offset), nil
}

func invalidCursor(cause error) error {
	return sq.NewSessionQueryError("session-search cursor is invalid", sq.CodeInvalidCursor, cause)
}

func optional[T any](value *T, fallback T) T {
	if value == nil {
		return fallback
	}
	return *value
}

func resolveConfig(config Config) (ResolvedConfig, error) {
	resolved := ResolvedConfig{
		Path:                     config.Path,
		OpenAt:                   optional(config.OpenAt, OpenAtStartup),
		JournalMode:              optional(config.JournalMode, "wal"),
		DefaultLimit:             optional(config.DefaultLimit, SessionQuerySqliteDefaultLimit),
		MaxLimit:                 optional(config.MaxLimit, SessionQuerySqliteMaxLimit),
		SnippetChars:             optional(config.SnippetChars, SessionQuerySqliteSnippetChars),
		ReadWindowMax:            optional(config.ReadWindowMax, sq.SessionQueryReadWindowMax),
		PersistedReadConcurrency: optional(config.PersistedReadConcurrency, sq.SessionQueryDefaultPersistedInspectConcurrency),
		PreparedSessionCacheSize: optional(config.PreparedSessionCacheSize, sq.SessionQueryDefaultPreparedSessionCacheSize),
	}
	if strings.TrimSpace(resolved.Path) == "" {
		return resolved, invalidConfig("path must not be blank")
	}
	switch resolved.OpenAt {
	case OpenAtStartup, OpenAtFirstSearch, OpenAtNever:
	default:
		return resolved, invalidConfig("openAt is not supported")
	}
	if err := assertPageLimit("defaultLimit", resolved.DefaultLimit); err != nil {
		return resolved, err
	}
	if err := assertPageLimit("maxLimit", resolved.MaxLimit); err != nil {
		return resolved, err
	}
	if resolved.SnippetChars < 1 {
		return resolved, invalidConfig("snippetChars must be a positive integer")
	}
	if resolved.ReadWindowMax < 0 {
		return resolved, invalidConfig("readWindowMax must be a non-negative integer")
	}
	if resolved.PersistedReadConcurrency < 1 || resolved.PersistedReadConcurrency > session.MaxSafeInteger {
		return resolved, invalidConfig("persistedReadConcurrency must be a positive safe integer")
	}
	if resolved.PreparedSessionCacheSize < 1 || resolved.PreparedSessionCacheSize > session.MaxSafeInteger {
		return resolved, invalidConfig("preparedSessionCacheSize must be a positive safe integer")
	}
	if resolved.DefaultLimit > resolved.MaxLimit {
		return resolved, invalidConfig("defaultLimit must be less than or equal to maxLimit")
	}
	switch resolved.JournalMode {
	case "wal", "delete", "truncate", "persist":
	default:
		return resolved, invalidConfig("journalMode is not supported")
	}
	return resolved, nil
}

func assertPageLimit(name string, value int) error {
	if value < 1 || value > SqliteMaxPageLimit {
		return invalidConfig(fmt.Sprintf("%s must be an integer between 1 and %d", name, SqliteMaxPageLimit))
	}
	return nil
}

func invalidConfig(detail string) error {
	return sq.NewSessionQueryError("session-search SQLite config: "+detail, sq.CodeInvalidConfig, nil)
}

func indexClosed() error {
	return sq.NewSessionQueryError("session-search SQLite index is closed", sq.CodeIndexFailed, nil)
}

func abortedError() error {
	return sq.NewSessionQueryError("session-search aborted", sq.CodeAborted, nil)
}

func assertNotAborted(signal context.Context) error {
	if signal != nil && signal.Err() != nil {
		return abortedError()
	}
	return nil
}

func isAbort(err error) bool { return sq.QueryErrorCode(err) == sq.CodeAborted }

func orBackground(c context.Context) context.Context {
	if c == nil {
		return context.Background()
	}
	return c
}

var (
	collatorMu sync.Mutex
	collator   = collate.New(language.Und)
)

// localeCompare is `String.prototype.localeCompare` (ICU root collation).
func localeCompare(a, b string) int {
	collatorMu.Lock()
	defer collatorMu.Unlock()
	return collator.CompareString(a, b)
}

// Plugin mounts SqliteSessionQueryEngine as `ctx.sessionQuery` (inject
// sessions, sessionProjections; sessionPersistence is optional and bound
// through a child inject fiber).
type Plugin struct {
	// Engine is the mounted engine (Go-only test seam).
	Engine *SqliteSessionQueryEngine
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return PackageName }

// Inject implements the DSH `static inject`.
func (*Plugin) Inject() []string { return []string{session.ServiceName, sp.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	engine, err := NewSqliteSessionQueryEngine(ctx, config)
	if err != nil {
		return err
	}
	optional, err := engine.bindOptionalPersistence()
	if err != nil {
		return err
	}
	if _, err := ctx.EffectLabeled("sessionQuerySqlite.optionalPersistence", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() { _ = optional.Dispose() })}
	}); err != nil {
		return err
	}
	if _, err := ctx.EffectLabeled("sessionQuerySqlite.close", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() { _ = engine.Close() })}
	}); err != nil {
		return err
	}
	if err := engine.Init(); err != nil {
		return err
	}
	if engine.Config.OpenAt == OpenAtStartup {
		if err := engine.ensureReady(nil); err != nil {
			return err
		}
	}
	p.Engine = engine
	_, err = ctx.Provide(sq.Key, engine.SessionQueryEngine)
	return err
}
