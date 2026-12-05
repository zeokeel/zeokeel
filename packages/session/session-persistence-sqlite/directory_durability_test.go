//go:build !windows

// Port of DSH session-persistence-sqlite/tests/directory-durability.spec.ts:
// SQLite directory entries settle before database creation (custom and default
// paths), a failed directory sync is not swallowed and is repeated on the
// initialization retry, a database creation failure after directory
// preparation is preserved and retryable, and existing storage is opened
// without synchronizing shared ancestor directories.
//
// DSH spies on `node:fs/promises` `open`/`sync`/`close`; the Go peer is
// setDirectorySyncSeam, which wraps the store's own directory synchronization.

package sessionpersistencesqlite

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// directoryEvents records what the store synchronized, in order.
type directoryEvents struct {
	mu     sync.Mutex
	events []string
}

func (e *directoryEvents) record(path string) {
	e.mu.Lock()
	e.events = append(e.events, path)
	e.mu.Unlock()
}

func (e *directoryEvents) reset() {
	e.mu.Lock()
	e.events = nil
	e.mu.Unlock()
}

func (e *directoryEvents) synced() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.events...)
}

// watchDirectories installs the synchronization observer for one case.
func watchDirectories(t *testing.T, events *directoryEvents, failAt string) {
	t.Helper()
	setDirectorySyncSeam(func(dir string, inner func() error) error {
		err := inner()
		if failAt != "" && dir == failAt {
			return &fixtureError{"fixture directory sync failed"}
		}
		if err == nil {
			events.record(dir)
		}
		return err
	})
	t.Cleanup(func() { setDirectorySyncSeam(nil) })
}

type fixtureError struct{ message string }

func (e *fixtureError) Error() string { return e.message }

// TestDirectoryDurabilitySyncsAncestorsBeforeCreation ports DSH "syncs new
// directory ancestors before creating SQLite (custom path: %s)".
func TestDirectoryDurabilitySyncsAncestorsBeforeCreation(t *testing.T) {
	for _, custom := range []bool{false, true} {
		base := t.TempDir()
		root := filepath.Join(base, "profiles", "sessions")
		path := filepath.Join(root, ".segments", "sessions.sqlite")
		if custom {
			path = filepath.Join(base, "databases", "nested", "sessions.sqlite")
		}
		events := &directoryEvents{}
		watchDirectories(t, events, "")
		store := newRawStore(t, root, func(options *SqliteStoreOptions) { options.Path = path })
		must(t, store.Start())
		synced := events.synced()
		want := []string{base, filepath.Join(base, "profiles"), root}
		if custom {
			want = []string{base, filepath.Join(base, "databases"), filepath.Join(base, "profiles"), root}
		}
		for _, dir := range want {
			if !containsString(synced, dir) {
				t.Fatalf("custom=%v: ancestor %q not synced (synced %v)", custom, dir, synced)
			}
		}
		// The parent of the sandbox already existed and needs no publication.
		if containsString(synced, filepath.Dir(base)) {
			t.Fatalf("custom=%v: synced an existing ancestor above the root (%v)", custom, synced)
		}
		must(t, store.Close())
	}
}

// TestDirectoryDurabilityRepeatsAFailedSync ports DSH "closes a failed
// directory sync and repeats ancestor sync on initialization retry": the
// failure reaches the caller, no database file is created, and the retained
// ancestor is synchronized again by the retry.
func TestDirectoryDurabilityRepeatsAFailedSync(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "profiles", "sessions")
	path := filepath.Join(base, "databases", "nested", "sessions.sqlite")
	events := &directoryEvents{}
	watchDirectories(t, events, base)
	store := newRawStore(t, root, func(options *SqliteStoreOptions) { options.Path = path })
	err := store.Start()
	if err == nil {
		t.Fatal("expected the directory synchronization failure")
	}
	if !strings.Contains(err.Error(), "fixture directory sync failed") {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("database created despite the failed directory sync: %v", statErr)
	}
	// The retry runs the same ancestor synchronization again.
	watchDirectories(t, events, "")
	events.reset()
	must(t, store.Start())
	if !containsString(events.synced(), base) {
		t.Fatalf("retry did not sync %q again (synced %v)", base, events.synced())
	}
	must(t, store.Close())
}

// TestDirectoryDurabilityPreservesACreationFailure ports DSH "preserves a
// database creation failure after directory preparation and permits retry":
// a database path that cannot be created leaves no rows behind and the same
// store opens once the obstacle is gone.
func TestDirectoryDurabilityPreservesACreationFailure(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "profiles", "sessions")
	path := filepath.Join(base, "databases", "nested", "sessions.sqlite")
	// A directory where the database file belongs makes creation fail with the
	// same shape as an unprivileged open refusal: the store cannot create it.
	must(t, os.MkdirAll(path, 0o700))
	store := newRawStore(t, root, func(options *SqliteStoreOptions) { options.Path = path })
	if err := store.Start(); err == nil {
		t.Fatal("expected the database creation failure")
	}
	if _, statErr := os.Stat(path); statErr != nil {
		t.Fatalf("the obstacle disappeared: %v", statErr)
	}
	must(t, os.Remove(path))
	must(t, store.Start())
	must(t, store.Close())
}

// TestDirectoryDurabilitySkipsExistingStorage ports DSH "opens existing
// storage without synchronizing shared ancestor directories".
func TestDirectoryDurabilitySkipsExistingStorage(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "profiles", "sessions")
	path := filepath.Join(base, "databases", "nested", "sessions.sqlite")
	events := &directoryEvents{}
	watchDirectories(t, events, "")
	first := newRawStore(t, root, func(options *SqliteStoreOptions) { options.Path = path })
	must(t, first.Start())
	must(t, first.Close())
	events.reset()
	second := newRawStore(t, root, func(options *SqliteStoreOptions) { options.Path = path })
	must(t, second.Start())
	if synced := events.synced(); len(synced) != 0 {
		t.Fatalf("existing storage synchronized ancestors again: %v", synced)
	}
	must(t, second.Close())
}
