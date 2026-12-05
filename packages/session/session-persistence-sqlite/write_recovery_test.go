// Port of DSH session-persistence-sqlite/tests/write-recovery.spec.ts: a
// pre-cancelled flush never takes the first write lease and leaves no directory
// footprint, a live event admitted while the closing drain holds an earlier
// batch is still persisted, and a first lease that fails is reported with its
// event retained for the next flush. DSH pauses the batch through a
// `SessionWriteLease.acquire` spy; the Go peer uses `setAppendWriteSeam` (nil in
// production) and a lock path that cannot be opened.

package sessionpersistencesqlite

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	jsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

func TestWriteRecoveryPreCancelledFlushTakesNoLease(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	writer, err := store.Create(bg, persistencetest.Meta("cancelled-flush", ""), nil)
	must(t, err)
	defer func() { _ = writer.Close() }()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := writer.Flush(cancelled); err == nil {
		t.Fatal("a pre-cancelled flush succeeded")
	}
	dir, err := jsonl.SessionDir(root, "", "cancelled-flush")
	must(t, err)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the cancelled flush created %s", dir)
	}
}

// TestWriteRecoveryPersistsLiveEventsDuringACloseDrain pins DSH's "persists live
// events arriving while close drains an earlier batch": an event admitted while
// the closing drain holds an earlier batch is still persisted, so the reader
// sees both sequences.
func TestWriteRecoveryPersistsLiveEventsDuringACloseDrain(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	writer, err := store.Create(bg, persistencetest.Meta("close-live-events", ""), nil)
	must(t, err)
	events := coldBatch(t, 2)
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	setAppendWriteSeam(func(header session.SessionHeader, batch []session.SessionEvent, inner func() error) error {
		held := false
		once.Do(func() { held = true })
		if !held {
			return inner()
		}
		close(entered)
		<-release
		return inner()
	})
	t.Cleanup(func() { setAppendWriteSeam(nil) })
	must(t, writer.receive(events[0]))
	closed := make(chan error, 1)
	go func() { closed <- writer.Close() }()
	select {
	case <-entered:
	case <-time.After(coldCaseTimeout):
		t.Fatal("the closing drain never held its first batch")
	}
	// The event arrives while the earlier batch is still being written.
	must(t, writer.receive(events[1]))
	close(release)
	if err := <-closed; err != nil {
		t.Fatalf("close: %v", err)
	}
	reader, err := store.Open(bg, "close-live-events", sessionpersistence.AccessRead, nil)
	must(t, err)
	defer func() { _ = reader.Close() }()
	result, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if got := persistencetest.Seqs(result.Events); len(got) != 2 || got[0] != 0 || got[1] != 1 {
		t.Fatalf("stored sequences %v", got)
	}
}

// TestWriteRecoveryRetainsAPublishedEventWhenItsFirstLeaseFails pins DSH's
// "retains a published event when its first lease fails": the failure is
// reported, the event stays buffered, and a later flush persists it.
func TestWriteRecoveryRetainsAPublishedEventWhenItsFirstLeaseFails(t *testing.T) {
	root := t.TempDir()
	reported := make(chan error, 4)
	store := newRawStore(t, root, func(options *SqliteStoreOptions) {
		options.Report = func(_ session.SessionID, err error) { reported <- err }
	})
	writer, err := store.Create(bg, persistencetest.Meta("lease-retry", ""), nil)
	must(t, err)
	// A directory where the lock file belongs makes the first acquisition fail.
	digest := sha256.Sum256([]byte("lease-retry"))
	lockDirectory := filepath.Join(store.Path+".session-locks", hex.EncodeToString(digest[:]))
	must(t, os.MkdirAll(lockDirectory, 0o700))
	blocked := filepath.Join(lockDirectory, jsonl.LeaseFilename)
	must(t, os.Mkdir(blocked, 0o700))
	t.Cleanup(func() { _ = os.RemoveAll(lockDirectory) })
	events := coldBatch(t, 1)
	must(t, writer.receive(events[0]))
	select {
	case failure := <-reported:
		if failure == nil {
			t.Fatal("the first lease failure was reported as nil")
		}
	case <-time.After(coldCaseTimeout):
		t.Fatal("the first lease failure was never reported")
	}
	must(t, os.Remove(blocked))
	must(t, writer.Flush(bg))
	must(t, writer.Close())
	reader, err := store.Open(bg, "lease-retry", sessionpersistence.AccessRead, nil)
	must(t, err)
	defer func() { _ = reader.Close() }()
	result, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if got := persistencetest.Seqs(result.Events); len(got) != 1 || got[0] != 0 {
		t.Fatalf("stored sequences %v", got)
	}
}
