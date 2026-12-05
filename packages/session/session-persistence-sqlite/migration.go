// Port of DSH packages/session/session-persistence-sqlite/src/migration.ts.
//
// Exclusive legacy Session import with same-provider open sequencing.

package sessionpersistencesqlite

import (
	"context"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	jsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
)

// LegacySessionMigration owns pending legacy opens until import, ownership
// handoff, and cleanup finish.
type LegacySessionMigration struct {
	jsonl    JsonlBackend
	sqlite   *SqliteStore
	selected func(id session.SessionID) (bool, error)
	publish  func(id session.SessionID) error

	mu      sync.Mutex
	pending map[session.SessionID]*sync.Mutex
	active  sync.WaitGroup
	closing bool
	stopped context.Context
	stop    context.CancelFunc
}

func newLegacySessionMigration(backend JsonlBackend, store *SqliteStore, selected func(session.SessionID) (bool, error), publish func(session.SessionID) error) *LegacySessionMigration {
	ctx, cancel := context.WithCancel(context.Background())
	return &LegacySessionMigration{jsonl: backend, sqlite: store, selected: selected, publish: publish,
		pending: map[session.SessionID]*sync.Mutex{}, stopped: ctx, stop: cancel}
}

// legacyImportSeams are Go-only test seams standing in for the vitest method
// spies legacy-open.two-process.e2e.ts installs on the JSONL reader's
// `prepare` and on the SQLite store's `acquireSessionLease`. A test that
// re-executes itself as a second process installs them in the child, so the
// child can report that it is inside an import and pause there without the
// production path knowing anything about tests. They are nil in production.
var legacyImportSeams struct {
	// beforePrepare runs inside the import, with the ownership lease already
	// held and before the JSONL source is read; a non-nil error aborts.
	beforePrepare func(id session.SessionID) error
	// contended reports an ownership refusal from AcquireSessionLease.
	contended func(id session.SessionID, err error)
}

// open serializes legacy opens within this provider. Readers wait for
// another provider's import; writers reject contention.
func (m *LegacySessionMigration) open(ctx context.Context, id session.SessionID, access sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error) {
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return nil, harness("Session migration is closing", "SESSION_STORAGE_CLOSED", nil)
	}
	gate := m.pending[id]
	if gate == nil {
		gate = &sync.Mutex{}
		m.pending[id] = gate
	}
	m.active.Add(1)
	m.mu.Unlock()
	defer m.active.Done()
	gate.Lock()
	defer gate.Unlock()
	return m.migrate(ctx, id, access)
}

func (m *LegacySessionMigration) migrate(ctx context.Context, id session.SessionID, access sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	meta, err := m.jsonl.Stat(ctx, id)
	if err != nil {
		return nil, err
	}
	openSqlite := func(ownership releaser) (sessionpersistence.SessionHandle, error) {
		handle, err := m.sqlite.Open(ctx, id, access, ownership)
		if err != nil {
			return nil, err
		}
		return handle, nil
	}
	if meta == nil {
		if ok, err := m.selected(id); err != nil {
			return nil, err
		} else if ok {
			return openSqlite(nil)
		}
		if _, err := m.jsonl.Prepare(ctx, id); err != nil {
			return nil, err
		}
		return nil, harness("Legacy Session has no readable metadata", "SESSION_STORAGE_CORRUPT", nil)
	}
	var lease releaser
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := m.stopped.Err(); err != nil {
			return nil, harness("Session migration is closing", "SESSION_STORAGE_CLOSED", nil)
		}
		if ok, err := m.selected(id); err != nil {
			return nil, err
		} else if ok {
			return openSqlite(nil)
		}
		lease, err = m.sqlite.AcquireSessionLease(meta.Header)
		if err == nil {
			break
		}
		if hook := legacyImportSeams.contended; hook != nil && isOwned(err) {
			hook(id, err)
		}
		if access != sessionpersistence.AccessRead || !isOwned(err) {
			return nil, err
		}
		select {
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-m.stopped.Done():
			return nil, harness("Session migration is closing", "SESSION_STORAGE_CLOSED", nil)
		}
	}
	var handle sessionpersistence.SessionHandle
	fail := func(err error) (sessionpersistence.SessionHandle, error) {
		var failures []error
		if handle != nil {
			if closeErr := handle.Close(); closeErr != nil {
				failures = append(failures, closeErr)
			}
		}
		if lease != nil {
			if releaseErr := lease.Release(); releaseErr != nil {
				failures = append(failures, releaseErr)
			}
		}
		if len(failures) > 0 {
			return nil, aggregate("Session migration and cleanup failed", append([]error{err}, failures...)...)
		}
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	selected, err := m.selected(id)
	if err != nil {
		return fail(err)
	}
	if !selected {
		if hook := legacyImportSeams.beforePrepare; hook != nil {
			if err := hook(id); err != nil {
				return fail(err)
			}
		}
		commit, err := m.jsonl.Prepare(ctx, id)
		if err != nil {
			return fail(err)
		}
		if err := commit(func(snapshot jsonl.LegacySessionSnapshot) error {
			return m.sqlite.ImportLegacy(ctx, snapshot.Header, snapshot.InheritedEventCount, snapshot.Events)
		}); err != nil {
			return fail(err)
		}
	} else if err := m.publish(id); err != nil {
		return fail(err)
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	var ownership releaser
	if access == sessionpersistence.AccessWrite {
		ownership = lease
	}
	handle, err = openSqlite(ownership)
	if err != nil {
		if access == sessionpersistence.AccessWrite {
			// A failed write open released nothing it was handed; release here.
			return fail(err)
		}
		return fail(err)
	}
	if access == sessionpersistence.AccessWrite {
		lease = nil
	} else {
		imported := lease
		lease = nil
		if err := imported.Release(); err != nil {
			return fail(err)
		}
	}
	return handle, nil
}

// close stops admission and settles accepted imports before SQLite closes.
func (m *LegacySessionMigration) close() {
	m.mu.Lock()
	m.closing = true
	m.mu.Unlock()
	m.stop()
	m.active.Wait()
}
