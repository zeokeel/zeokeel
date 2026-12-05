// Port of DSH session-persistence-sqlite/tests/unknown-outcome.spec.ts: an
// unknown SQLite transaction result poisons the whole provider, every cached,
// primed or pending handle rejects with that one retained failure, a creation
// lease that completes after the store went unusable is refused and released,
// and a queued second Session never begins its own transaction.
//
// DSH spies on DatabaseSync.prototype.exec; the Go peer is setExecSeams, which
// lets one statement's hooks and the statement itself stay together.

package sessionpersistencesqlite

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	jsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

// assertLeaseFree proves no writer still holds the identity's write lease.
func assertLeaseFree(t *testing.T, root string, id session.SessionID) {
	t.Helper()
	dir, err := jsonl.SessionDir(root, "", id)
	must(t, err)
	lease, err := jsonl.AcquireSessionWriteLease(dir, id)
	must(t, err)
	must(t, lease.Release())
}

// failGroupCommit injects one unknown COMMIT for the next grouped append: only
// a COMMIT that follows a SAVEPOINT counts, because a derived-table rebuild may
// commit in the background on the same connection.
func failGroupCommit(t *testing.T, message string) {
	t.Helper()
	inGroup := false
	setExecSeams(func(query string) error {
		if query == "SAVEPOINT batch" {
			inGroup = true
		}
		return nil
	}, func(query string) error {
		if query != "COMMIT" {
			return nil
		}
		fail := inGroup
		inGroup = false
		if fail {
			return errors.New(message)
		}
		return nil
	})
	t.Cleanup(func() { setExecSeams(nil, nil) })
}

// TestUnknownOutcomeIsolatesEveryHandle pins DSH's "isolates every SQLite handle
// after an unknown %s result and still releases them": the same failure reaches
// cached, primed and pending handles, and closing them releases the leases.
func TestUnknownOutcomeIsolatesEveryHandle(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	source, err := store.Create(bg, persistencetest.Meta("unknown", ""), nil)
	must(t, err)
	must(t, source.Flush(bg))

	cached, err := store.Create(bg, persistencetest.Meta("cached", ""), nil)
	must(t, err)
	must(t, cached.Append(bg, []session.SessionEvent{groupEvent(t, 0)}))
	must(t, cached.Flush(bg))
	must(t, cached.Close())
	primed, err := store.Open(bg, "cached", sessionpersistence.AccessWrite, nil)
	must(t, err)
	pending, err := store.Create(bg, persistencetest.Meta("pending", ""), nil)
	must(t, err)
	pendingReader, err := store.Open(bg, "pending", sessionpersistence.AccessRead, nil)
	must(t, err)

	failGroupCommit(t, "commit result unavailable")
	failure := source.Append(bg, []session.SessionEvent{groupEvent(t, 0)})
	if HarnessCode(failure) != "SESSION_STORAGE_UNKNOWN" {
		t.Fatalf("append: %v", failure)
	}
	if err := source.Append(bg, nil); err != failure {
		t.Fatalf("later empty append %v, want the same retained failure", err)
	}
	if _, err := primed.Read(bg, 0, sessionpersistence.ReadAll); err != failure {
		t.Fatalf("primed read %v, want the same retained failure", err)
	}
	if _, err := pendingReader.Read(bg, 0, sessionpersistence.ReadAll); err != failure {
		t.Fatalf("pending reader %v, want the same retained failure", err)
	}
	if err := primed.receive(groupEvent(t, 1)); err != failure {
		t.Fatalf("primed receive %v, want the same retained failure", err)
	}
	if err := source.Flush(bg); err != failure {
		t.Fatalf("flush %v, want the same retained failure", err)
	}
	// An admission attempted after the failure is refused with the retained
	// failure and leaves the live buffer empty instead of retrying it.
	if err := primed.Append(bg, []session.SessionEvent{groupEvent(t, 1)}); err != failure {
		t.Fatalf("post-failure append %v, want the same retained failure", err)
	}
	if length := primed.buffer.length(); length != 0 {
		t.Fatalf("live buffer kept %d events after the unknown outcome", length)
	}

	must(t, source.Close())
	must(t, primed.Close())
	must(t, pendingReader.Close())
	must(t, pending.Close())
	// The late lease of the never-materialized Session is released: a fresh
	// acquisition of the same identity succeeds.
	assertLeaseFree(t, root, "pending")
	if err := store.Flush(bg); !errors.Is(err, failure) {
		t.Fatalf("final provider flush %v, want the retained failure", err)
	}
}

// TestLateCreationLeaseIsRefusedAfterTheStoreWentUnknown pins DSH's "rejects a
// created writer whose first lease completes after another Session makes the
// store unusable".
func TestLateCreationLeaseIsRefusedAfterTheStoreWentUnknown(t *testing.T) {
	root := t.TempDir()
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	store := newRawStore(t, root, func(options *SqliteStoreOptions) {
		inner := options.AcquireCreationLease
		options.AcquireCreationLease = func(header session.SessionHeader) (releaser, error) {
			if header.ID == "waiting" {
				once.Do(func() { close(entered) })
				<-release
			}
			return inner(header)
		}
	})
	first, err := store.Create(bg, persistencetest.Meta("first", ""), nil)
	must(t, err)
	waiting, err := store.Create(bg, persistencetest.Meta("waiting", ""), nil)
	must(t, err)
	must(t, first.Flush(bg))

	blocked := make(chan error, 1)
	go func() { blocked <- waiting.Append(bg, []session.SessionEvent{groupEvent(t, 0)}) }()
	<-entered
	failGroupCommit(t, "commit result unavailable")
	failure := first.Append(bg, []session.SessionEvent{groupEvent(t, 0)})
	if HarnessCode(failure) != "SESSION_STORAGE_UNKNOWN" {
		t.Fatalf("first append: %v", failure)
	}
	close(release)
	if err := <-blocked; err != failure {
		t.Fatalf("blocked append %v, want the same retained failure", err)
	}
	must(t, first.Close())
	must(t, waiting.Close())
	// The late creation lease was released rather than leaked.
	assertLeaseFree(t, root, "waiting")
}

// TestQueuedSessionIsRefusedBeforeItsTransaction pins DSH's "refuses a queued
// second Session before its transaction begins and rejects flush after all
// writers close": both appends in the failed group reject with one failure, no
// later transaction starts, and no event row lands.
func TestQueuedSessionIsRefusedBeforeItsTransaction(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "sessions.sqlite")
	store := newRawStore(t, root, nil)
	first, err := store.Create(bg, persistencetest.Meta("first", ""), nil)
	must(t, err)
	second, err := store.Create(bg, persistencetest.Meta("second", ""), nil)
	must(t, err)
	must(t, first.Flush(bg))
	must(t, second.Flush(bg))

	var failed atomic.Bool
	var laterTransactions atomic.Int64
	setExecSeams(func(query string) error {
		if failed.Load() && strings.HasPrefix(query, "BEGIN ") {
			laterTransactions.Add(1)
		}
		if query == "COMMIT" && !failed.Load() {
			failed.Store(true)
			return errors.New("commit result unavailable")
		}
		return nil
	}, nil)
	t.Cleanup(func() { setExecSeams(nil, nil) })

	var wg sync.WaitGroup
	results := make([]error, 2)
	for index, writer := range []*SqliteSessionHandle{first, second} {
		wg.Add(1)
		go func(index int, writer *SqliteSessionHandle) {
			defer wg.Done()
			results[index] = writer.Append(bg, []session.SessionEvent{groupEvent(t, 0)})
		}(index, writer)
	}
	wg.Wait()
	if HarnessCode(results[0]) != "SESSION_STORAGE_UNKNOWN" || results[1] != results[0] {
		t.Fatalf("queued results %v, want one unknown-outcome failure for both", results)
	}
	if got := laterTransactions.Load(); got != 0 {
		t.Fatalf("%d transactions started after the unknown outcome", got)
	}
	if count := eventCount(t, store); count != 0 {
		t.Fatalf("event rows %d, want none", count)
	}
	must(t, first.Close())
	must(t, second.Close())
	if err := store.Flush(bg); err != results[0] {
		t.Fatalf("provider flush %v, want the retained failure", err)
	}
	_ = path
}
