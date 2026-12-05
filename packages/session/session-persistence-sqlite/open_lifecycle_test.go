// Port of DSH session-persistence-sqlite/tests/open-lifecycle.spec.ts:
// cancellation that arrives after a write lease is acquired, or during the
// write-open restore read, refuses the open and releases every acquired lease
// so the next open succeeds.

package sessionpersistencesqlite

import (
	"context"
	"errors"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

func lifecycleFixture(t *testing.T) (*SqliteStore, session.SessionHeader) {
	t.Helper()
	store := newRawStore(t, t.TempDir(), nil)
	header := persistencetest.Meta("lifecycle", "/work")
	writer, err := store.Create(bg, header, nil)
	must(t, err)
	must(t, writer.Append(bg, persistencetest.OneTurnLog(t)))
	must(t, writer.Close())
	return store, header
}

// openWrite opens a writable handle, acquiring its own lease.
func openWrite(ctx context.Context, store *SqliteStore, id session.SessionID) (sessionpersistence.SessionHandle, error) {
	return store.Open(ctx, id, sessionpersistence.AccessWrite, nil)
}

func TestOpenLifecycleCancellationAfterAcquisitionReleasesTheLease(t *testing.T) {
	store, header := lifecycleFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	leaseAcquiredHook = func(acquired session.SessionHeader) {
		if acquired.ID == header.ID {
			cancel()
		}
	}
	t.Cleanup(func() { leaseAcquiredHook = nil })
	handle, err := openWrite(ctx, store, header.ID)
	if err == nil {
		_ = handle.Close()
		t.Fatal("cancelled write open succeeded")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("write open: %v", err)
	}
	// Both leases were released: a fresh open succeeds.
	reopened, err := openWrite(bg, store, header.ID)
	must(t, err)
	read, err := reopened.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if len(read.Events) != len(persistencetest.OneTurnLog(t)) {
		t.Fatalf("reopened history %d", len(read.Events))
	}
	must(t, reopened.Close())
}

func TestOpenLifecycleCancellationDuringRestoreReadReleasesTheLease(t *testing.T) {
	store, header := lifecycleFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	restoreReadHook = func() { cancel() }
	t.Cleanup(func() { restoreReadHook = nil })
	handle, err := openWrite(ctx, store, header.ID)
	if err == nil {
		_ = handle.Close()
		t.Fatal("cancelled restore read succeeded")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("write open: %v", err)
	}
	restoreReadHook = nil
	reopened, err := openWrite(bg, store, header.ID)
	must(t, err)
	read, err := reopened.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if len(read.Events) != len(persistencetest.OneTurnLog(t)) {
		t.Fatalf("reopened history %d", len(read.Events))
	}
	must(t, reopened.Close())
}
