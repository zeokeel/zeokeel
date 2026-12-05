// Port of DSH session-persistence-sqlite/tests/initialization.spec.ts:
// concurrent schema initialization and WAL publication — a competing
// initializer's lock is retried and released, a lock that outlasts the wait
// budget is reported as locked (not damaged), non-busy WAL failures propagate,
// two providers may create Sessions at once, and WAL is enabled before the
// schema is published to a concurrent reader.
//
// DSH spies on `DatabaseSync.prototype.exec`; the Go peer is setExecSeams,
// which holds a statement's before/after hooks and the statement together.

package sessionpersistencesqlite

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

const walPragma = "PRAGMA journal_mode = WAL"

// busyFixtureError produces a real SQLITE_BUSY error from a locked database, so
// the store's busy classification is exercised rather than assumed.
func busyFixtureError(t *testing.T) error {
	t.Helper()
	path := filepath.Join(t.TempDir(), "blocked.sqlite")
	holder, err := sql.Open("sqlite", path)
	must(t, err)
	t.Cleanup(func() { _ = holder.Close() })
	_, err = holder.Exec("CREATE TABLE blocker (x)")
	must(t, err)
	_, err = holder.Exec("BEGIN EXCLUSIVE")
	must(t, err)
	other, err := sql.Open("sqlite", path)
	must(t, err)
	t.Cleanup(func() { _ = other.Close() })
	_, err = other.Exec(walPragma)
	if !isBusy(err) {
		t.Fatalf("fixture did not produce a busy error: %v", err)
	}
	_, _ = holder.Exec("ROLLBACK")
	return err
}

func TestInitializationRetriesWALAfterACompetingInitializer(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	must(t, store.ensureDirectory(filepath.Dir(store.Path)))
	// A second initializer holds the write lock until the first WAL attempt
	// fails, exactly like the spec's blocker transaction.
	blocker, err := sql.Open("sqlite", store.Path)
	must(t, err)
	defer func() { _ = blocker.Close() }()
	_, err = blocker.Exec("BEGIN IMMEDIATE")
	must(t, err)
	var mu sync.Mutex
	contention, released := 0, false
	setExecSeams(nil, func(query string) error {
		if query != walPragma {
			return nil
		}
		mu.Lock()
		defer mu.Unlock()
		if released {
			return nil
		}
		contention++
		released = true
		_, _ = blocker.Exec("ROLLBACK")
		return nil
	})
	t.Cleanup(func() { setExecSeams(nil, nil) })

	header := persistencetest.Meta("contended-initialization", "")
	writer, err := store.Create(bg, header, nil)
	must(t, err)
	must(t, writer.Append(bg, persistencetest.OneTurnLog(t)))
	must(t, writer.Close())
	mu.Lock()
	got := contention
	mu.Unlock()
	if got != 1 {
		t.Fatalf("WAL retries observed %d, want 1", got)
	}
	reader, err := store.Open(bg, "contended-initialization", sessionpersistence.AccessRead, nil)
	must(t, err)
	read, err := reader.Read(bg, 0, len(persistencetest.OneTurnLog(t)))
	must(t, err)
	if len(read.Events) != len(persistencetest.OneTurnLog(t)) {
		t.Fatalf("reopened events %d", len(read.Events))
	}
	must(t, reader.Close())
}

func TestInitializationReportsALockThatOutlastsTheBudget(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	busy := busyFixtureError(t)
	var mu sync.Mutex
	attempts := 0
	setExecSeams(func(query string) error {
		if query != walPragma {
			return nil
		}
		mu.Lock()
		attempts++
		mu.Unlock()
		return busy
	}, nil)
	t.Cleanup(func() { setExecSeams(nil, nil) })

	err := store.Start()
	if err == nil {
		t.Fatal("expected the lock report")
	}
	if HarnessCode(err) != "SESSION_STORAGE_LOCKED" {
		t.Fatalf("code %q (%v)", HarnessCode(err), err)
	}
	if !errors.Is(err, busy) && !strings.Contains(err.Error(), "locked") {
		t.Fatalf("cause lost: %v", err)
	}
	mu.Lock()
	if attempts < 2 {
		t.Fatalf("WAL attempts %d, want the retry loop", attempts)
	}
	mu.Unlock()
	// The database is usable once the lock is gone.
	setExecSeams(nil, nil)
	must(t, store.Start())
	writer, err := store.Create(bg, persistencetest.Meta("after-contention", ""), nil)
	must(t, err)
	must(t, writer.Append(bg, persistencetest.OneTurnLog(t)))
	must(t, writer.Close())
}

func TestInitializationPropagatesNonBusyWALFailures(t *testing.T) {
	for _, failure := range []error{
		errors.New("journal mode failed"),
	} {
		root := t.TempDir()
		store := newRawStore(t, root, nil)
		setExecSeams(func(query string) error {
			if query == walPragma {
				return failure
			}
			return nil
		}, nil)
		err := store.Start()
		setExecSeams(nil, nil)
		if err == nil || !errors.Is(err, failure) {
			t.Fatalf("got %v, want %v", err, failure)
		}
	}
}

func TestInitializationCreatesSessionsFromTwoProviders(t *testing.T) {
	root := t.TempDir()
	first := mount(t, root, nil)
	t.Cleanup(func() { _ = first.root.DisposeAll() })
	second := mount(t, root, nil)
	t.Cleanup(func() { _ = second.root.DisposeAll() })
	type created struct {
		writer sessionpersistence.SessionHandle
		id     string
	}
	results := make([]created, 2)
	var wg sync.WaitGroup
	ids := []string{"first-provider", "second-provider"}
	for index := 0; index < 2; index++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			persistence := first.persistence
			if index == 1 {
				persistence = second.persistence
			}
			writer, err := persistence.Create(bg, persistencetest.Meta(ids[index], ""), nil)
			if err != nil {
				t.Error(err)
				return
			}
			results[index] = created{writer: writer, id: ids[index]}
		}(index)
	}
	wg.Wait()
	for _, result := range results {
		must(t, result.writer.Append(bg, persistencetest.OneTurnLog(t)))
		must(t, result.writer.Close())
	}
	entries, err := first.persistence.List(bg)
	must(t, err)
	if len(entries) != 2 {
		t.Fatalf("listed %d Sessions", len(entries))
	}
}

func TestInitializationEnablesWALBeforePublishingTheSchema(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	var snapshot *sql.DB
	var pinned int
	var snapshotErr error
	var once sync.Once
	setExecSeams(nil, func(query string) error {
		if query != "COMMIT" {
			return nil
		}
		once.Do(func() {
			// The schema transaction just committed; a concurrent reader opened
			// now must see a WAL database whose pinned snapshot holds no rows.
			snapshot, snapshotErr = sql.Open("sqlite", store.Path)
			if snapshotErr != nil {
				return
			}
			if _, snapshotErr = snapshot.Exec("BEGIN"); snapshotErr != nil {
				return
			}
			var mode string
			if snapshotErr = snapshot.QueryRow("PRAGMA journal_mode").Scan(&mode); snapshotErr == nil && mode != "wal" {
				snapshotErr = errors.New("journal mode is " + mode)
			}
			if snapshotErr == nil {
				snapshotErr = snapshot.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&pinned)
			}
		})
		return nil
	})
	t.Cleanup(func() { setExecSeams(nil, nil) })
	header := persistencetest.Meta("wal-reader", "")
	writer, err := store.Create(bg, header, nil)
	must(t, err)
	must(t, writer.Append(bg, persistencetest.OneTurnLog(t)))
	must(t, writer.Close())
	if snapshotErr != nil {
		t.Fatal(snapshotErr)
	}
	if snapshot == nil {
		t.Fatal("no snapshot was taken at the schema commit")
	}
	defer func() { _ = snapshot.Close() }()
	if pinned != 0 {
		t.Fatalf("the concurrent snapshot saw %d Sessions", pinned)
	}
	var count int
	must(t, snapshot.QueryRow("SELECT COUNT(*) AS count FROM sessions").Scan(&count))
	if count != 0 {
		t.Fatalf("the pinned snapshot later saw %d Sessions", count)
	}
	stat, err := store.Stat(bg, "wal-reader")
	must(t, err)
	if stat == nil || stat.EventCount == nil || *stat.EventCount != len(persistencetest.OneTurnLog(t)) {
		t.Fatalf("stat %+v", stat)
	}
}
