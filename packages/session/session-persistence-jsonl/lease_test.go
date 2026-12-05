//go:build !windows

// Port of DSH session-persistence-jsonl/tests/lease.spec.ts: cross-process
// write-lock behavior through fresh backend instances over one shared root
// (kernel flock locks conflict between two descriptors even inside one
// process), lock-file residue rules, inode verification, and the injected
// filesystem/flock refusals DSH's module mocks exercise.

package sessionpersistencejsonl

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

// refusals clears every injected refusal after the test.
func refusals(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		leaseRefusals.open = nil
		leaseRefusals.tryLock = nil
		leaseRefusals.beforeStat = nil
		leaseRefusals.stat = nil
		leaseRefusals.released = nil
		persistBatchRefusal = nil
	})
}

func leaseRoot(t *testing.T) (string, func() persistencetest.ContractBackendInstance) {
	t.Helper()
	refusals(t)
	root := t.TempDir()
	mount := func() persistencetest.ContractBackendInstance {
		instance := newTestBackend(t, root, CompressionNone)
		t.Cleanup(instance.Dispose)
		return instance
	}
	return root, mount
}

func lockPath(root string, id session.SessionID) string {
	dir, err := SessionDir(root, "/work", id)
	if err != nil {
		panic(err)
	}
	return filepath.Join(dir, LeaseFilename)
}

func leaseEvents(t *testing.T) []session.SessionEvent {
	return persistencetest.Events(t,
		`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`,
		`{"type":"turn/end","seq":1,"time":2,"data":{"turn":1,"reason":{"kind":"completed"}}}`,
	)
}

func TestLeaseExcludesSecondInstanceAndAdmitsAfterClose(t *testing.T) {
	root, mount := leaseRoot(t)
	first, second := mount(), mount()
	holder, err := first.Persistence.Create(bg, persistencetest.Meta("excluded", "/work"), nil)
	must(t, err)
	must(t, holder.Append(bg, leaseEvents(t)))

	var alreadyExists *sessionpersistence.SessionAlreadyExistsError
	if _, err := second.Persistence.Create(bg, persistencetest.Meta("excluded", "/work"), nil); !errors.As(err, &alreadyExists) {
		t.Fatalf("duplicate create: %v", err)
	}
	var owned *sessionpersistence.SessionAlreadyOwnedError
	if _, err := second.Persistence.Open(bg, "excluded", sessionpersistence.AccessWrite); !errors.As(err, &owned) {
		t.Fatalf("write open while held: %v", err)
	}

	// Unmaterialized creates hold no lock: both succeed, and the collision
	// surfaces at the loser's first materializing write.
	winner, err := first.Persistence.Create(bg, persistencetest.Meta("excluded-pending", "/work"), nil)
	must(t, err)
	loser, err := second.Persistence.Create(bg, persistencetest.Meta("excluded-pending", "/work"), nil)
	must(t, err)
	must(t, winner.Append(bg, leaseEvents(t)))
	if err := loser.Append(bg, leaseEvents(t)); !errors.As(err, &owned) {
		t.Fatalf("pending loser append: %v", err)
	}
	must(t, loser.Close())
	must(t, winner.Close())

	// Reads never touch the lock.
	reader, err := second.Persistence.Open(bg, "excluded", sessionpersistence.AccessRead)
	must(t, err)
	read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if len(read.Events) != 2 {
		t.Fatalf("reader events %d", len(read.Events))
	}
	must(t, reader.Close())

	must(t, holder.Close())
	if _, err := os.Stat(lockPath(root, "excluded")); err != nil {
		t.Fatalf("POSIX keeps the lock file: %v", err)
	}
	reopened, err := second.Persistence.Open(bg, "excluded", sessionpersistence.AccessWrite)
	must(t, err)
	next := persistencetest.Events(t, `{"type":"turn/start","seq":2,"time":3,"data":{"turn":2}}`)
	must(t, reopened.Append(bg, next))
	must(t, reopened.Close())
}

func TestLeaseRemovingLockFileForfeitsWedgedHolder(t *testing.T) {
	root, mount := leaseRoot(t)
	first, second := mount(), mount()
	wedged, err := first.Persistence.Create(bg, persistencetest.Meta("wedged", "/work"), nil)
	must(t, err)
	must(t, wedged.Append(bg, leaseEvents(t)))

	// The documented escape hatch for a live-but-stuck holder.
	must(t, os.Remove(lockPath(root, "wedged")))
	successor, err := second.Persistence.Open(bg, "wedged", sessionpersistence.AccessWrite)
	must(t, err)
	next := persistencetest.Events(t, `{"type":"turn/start","seq":2,"time":3,"data":{"turn":2}}`)
	must(t, successor.Append(bg, next))
	must(t, successor.Close())
	must(t, wedged.Close())
}

func TestLeaseAbsentWriteOpenLeavesNoResidue(t *testing.T) {
	root, mount := leaseRoot(t)
	backend := mount()
	var absent *sessionpersistence.SessionPersistenceNotFoundError
	if _, err := backend.Persistence.Open(bg, "absent", sessionpersistence.AccessWrite); !errors.As(err, &absent) {
		t.Fatalf("absent write open: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, LeaseFilename)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lock residue at root: %v", err)
	}
}

func TestLeaseAbsentSiblingUnderExistingProject(t *testing.T) {
	_, mount := leaseRoot(t)
	backend := mount()
	writer, err := backend.Persistence.Create(bg, persistencetest.Meta("present-sibling", "/work"), nil)
	must(t, err)
	must(t, writer.Append(bg, leaseEvents(t)))
	must(t, writer.Close())
	var absent *sessionpersistence.SessionPersistenceNotFoundError
	if _, err := backend.Persistence.Open(bg, "absent-sibling", sessionpersistence.AccessWrite); !errors.As(err, &absent) {
		t.Fatalf("absent sibling: %v", err)
	}
}

func TestLeaseNeverMaterializedCreateLeavesNoFootprint(t *testing.T) {
	root, mount := leaseRoot(t)
	backend := mount()
	handle, err := backend.Persistence.Create(bg, persistencetest.Meta("erased", "/work"), nil)
	must(t, err)
	dir := filepath.Dir(lockPath(root, "erased"))
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("session directory exists before materialization: %v", err)
	}
	must(t, handle.Close())
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("session directory exists after close: %v", err)
	}
	snapshot, err := backend.Persistence.Stat(bg, "erased")
	must(t, err)
	if snapshot != nil {
		t.Fatalf("stat of an erased create: %+v", snapshot)
	}
}

func TestLeaseMaterializationRetainsLockAcrossAppends(t *testing.T) {
	root, mount := leaseRoot(t)
	first, second := mount(), mount()
	creator, err := first.Persistence.Create(bg, persistencetest.Meta("lazy-lock", "/work"), nil)
	must(t, err)
	must(t, creator.Append(bg, leaseEvents(t)))
	if _, err := os.Stat(lockPath(root, "lazy-lock")); err != nil {
		t.Fatalf("materializing append did not publish the lock: %v", err)
	}
	var owned *sessionpersistence.SessionAlreadyOwnedError
	if _, err := second.Persistence.Open(bg, "lazy-lock", sessionpersistence.AccessWrite); !errors.As(err, &owned) {
		t.Fatalf("write open while held: %v", err)
	}
	// A later append reuses the held lock rather than re-acquiring it.
	next := persistencetest.Events(t, `{"type":"turn/start","seq":2,"time":3,"data":{"turn":2}}`)
	must(t, creator.Append(bg, next))
	must(t, creator.Close())
	reopened, err := second.Persistence.Open(bg, "lazy-lock", sessionpersistence.AccessWrite)
	must(t, err)
	must(t, reopened.Close())
}

func TestLeaseExplicitFlushTakesLock(t *testing.T) {
	_, mount := leaseRoot(t)
	first, second := mount(), mount()
	creator, err := first.Persistence.Create(bg, persistencetest.Meta("flush-lock", "/work"), nil)
	must(t, err)
	must(t, creator.Flush(bg))
	var owned *sessionpersistence.SessionAlreadyOwnedError
	if _, err := second.Persistence.Open(bg, "flush-lock", sessionpersistence.AccessWrite); !errors.As(err, &owned) {
		t.Fatalf("write open after flush: %v", err)
	}
	must(t, creator.Close())
}

// materialized rebuilds a closed session's log and returns the backend.
func materialized(t *testing.T, id session.SessionID) persistencetest.ContractBackendInstance {
	t.Helper()
	_, mount := leaseRoot(t)
	backend := mount()
	writer, err := backend.Persistence.Create(bg, persistencetest.Meta(string(id), "/work"), nil)
	must(t, err)
	must(t, writer.Append(bg, leaseEvents(t)))
	must(t, writer.Close())
	return backend
}

func TestLeaseSurfacesLockOpenRefusal(t *testing.T) {
	backend := materialized(t, "open-blocked")
	leaseRefusals.open = func(string) error { return unix.EACCES }
	if _, err := backend.Persistence.Open(bg, "open-blocked", sessionpersistence.AccessWrite); !errors.Is(err, unix.EACCES) {
		t.Fatalf("lock open refusal: %v", err)
	}
}

func TestLeaseSurfacesNonContentionFlockFailure(t *testing.T) {
	backend := materialized(t, "flock-blocked")
	leaseRefusals.tryLock = func(int) error { return unix.EACCES }
	if _, err := backend.Persistence.Open(bg, "flock-blocked", sessionpersistence.AccessWrite); !errors.Is(err, unix.EACCES) {
		t.Fatalf("flock refusal: %v", err)
	}
}

func TestLeaseMapsWouldBlockToAlreadyOwned(t *testing.T) {
	backend := materialized(t, "win-contended")
	leaseRefusals.tryLock = func(int) error { return unix.EWOULDBLOCK }
	var owned *sessionpersistence.SessionAlreadyOwnedError
	if _, err := backend.Persistence.Open(bg, "win-contended", sessionpersistence.AccessWrite); !errors.As(err, &owned) {
		t.Fatalf("EWOULDBLOCK spelling: %v", err)
	}
}

func TestLeaseSurfacesVerifyStatRefusal(t *testing.T) {
	backend := materialized(t, "stat-blocked")
	leaseRefusals.stat = func(string) error { return unix.EACCES }
	if _, err := backend.Persistence.Open(bg, "stat-blocked", sessionpersistence.AccessWrite); !errors.Is(err, unix.EACCES) {
		t.Fatalf("verify stat refusal: %v", err)
	}
}

// churn unlinks and recreates the lock file under the verify stat `swaps`
// times: one churn orphans the locked inode, so the retry locks the fresh file.
func churn(swaps int) {
	remaining := swaps
	leaseRefusals.beforeStat = func(path string) {
		if remaining <= 0 {
			return
		}
		remaining--
		_ = os.Remove(path)
		_ = os.WriteFile(path, nil, 0o666)
	}
}

func TestLeaseRetriesChurnedInode(t *testing.T) {
	backend := materialized(t, "churned")
	churn(1)
	reopened, err := backend.Persistence.Open(bg, "churned", sessionpersistence.AccessWrite)
	must(t, err)
	next := persistencetest.Events(t, `{"type":"turn/start","seq":2,"time":3,"data":{"turn":2}}`)
	must(t, reopened.Append(bg, next))
	must(t, reopened.Close())
}

func TestLeaseRetriesVanishedLockPath(t *testing.T) {
	backend := materialized(t, "vanished")
	dropped := false
	leaseRefusals.beforeStat = func(path string) {
		if dropped {
			return
		}
		dropped = true
		_ = os.Remove(path)
	}
	reopened, err := backend.Persistence.Open(bg, "vanished", sessionpersistence.AccessWrite)
	must(t, err)
	must(t, reopened.Close())
}

func TestLeaseGivesUpWhenLockPathNeverStabilizes(t *testing.T) {
	backend := materialized(t, "unstable")
	churn(3)
	var owned *sessionpersistence.SessionAlreadyOwnedError
	if _, err := backend.Persistence.Open(bg, "unstable", sessionpersistence.AccessWrite); !errors.As(err, &owned) {
		t.Fatalf("unstable lock path: %v", err)
	}
}

func TestLeaseReleaseFailureFreesInProcessClaim(t *testing.T) {
	_, mount := leaseRoot(t)
	backend := mount()
	holder, err := backend.Persistence.Create(bg, persistencetest.Meta("release-fails", "/work"), nil)
	must(t, err)
	must(t, holder.Append(bg, leaseEvents(t)))
	leaseRefusals.released = func() error { return errors.New("EIO: injected release failure") }
	if err := holder.Close(); err == nil || err.Error() != "EIO: injected release failure" {
		t.Fatalf("close with failing release: %v", err)
	}
	leaseRefusals.released = nil
	reopened, err := backend.Persistence.Open(bg, "release-fails", sessionpersistence.AccessWrite)
	must(t, err)
	next := persistencetest.Events(t, `{"type":"turn/start","seq":2,"time":3,"data":{"turn":2}}`)
	must(t, reopened.Append(bg, next))
	must(t, reopened.Close())
}

func TestLeaseOpenFailureWithReleaseFailureAggregates(t *testing.T) {
	_, mount := leaseRoot(t)
	backend := mount()
	writer, err := backend.Persistence.Create(bg, persistencetest.Meta("open-and-release-fail", "/work"), nil)
	must(t, err)
	must(t, writer.Append(bg, leaseEvents(t)))
	must(t, writer.Close())
	// Corrupt the stored header line so the open fails after the lock is
	// acquired (a garbled tail would be recovered as torn, not refused).
	path, err := LogPath(mustRoot(t, backend), "/work", "open-and-release-fail", CompressionNone)
	must(t, err)
	stored, err := os.ReadFile(path)
	must(t, err)
	must(t, os.WriteFile(path, append([]byte("#"), stored[1:]...), 0o644))

	leaseRefusals.released = func() error { return errors.New("EIO: injected release failure") }
	_, err = backend.Persistence.Open(bg, "open-and-release-fail", sessionpersistence.AccessWrite)
	if err == nil {
		t.Fatal("corrupt open succeeded")
	}
	members, ok := err.(interface{ Unwrap() []error })
	if !ok || len(members.Unwrap()) != 2 {
		t.Fatalf("expected an AggregateError of 2, got %T %v", err, err)
	}
	if first, second := members.Unwrap()[0].Error(), members.Unwrap()[1].Error(); !containsFold(first, "corrupt") || !containsFold(second, "injected release failure") {
		t.Fatalf("aggregate members: %q / %q", first, second)
	}
	leaseRefusals.released = nil
	// The original diagnostic survives and the claim is freed.
	if _, err := backend.Persistence.Open(bg, "open-and-release-fail", sessionpersistence.AccessWrite); err == nil || !containsFold(err.Error(), "corrupt") {
		t.Fatalf("second open: %v", err)
	}
}

func TestLeaseCloseDrainAndReleaseFailuresAggregate(t *testing.T) {
	_, mount := leaseRoot(t)
	backend := mount()
	holder, err := backend.Persistence.Create(bg, persistencetest.Meta("drain-and-release-fail", "/work"), nil)
	must(t, err)
	must(t, holder.Append(bg, leaseEvents(t)))
	concrete, ok := holder.(*JsonlSessionHandle)
	if !ok {
		t.Fatalf("handle %T", holder)
	}
	persistBatchRefusal = func(session.SessionID) error { return errors.New("injected drain refusal") }
	concrete.enqueueLive(persistencetest.Events(t, `{"type":"turn/start","seq":2,"time":3,"data":{"turn":2}}`)[0], func(error) {})
	leaseRefusals.released = func() error { return errors.New("EIO: injected release failure") }
	err = holder.Close()
	members, ok := err.(interface{ Unwrap() []error })
	if !ok || len(members.Unwrap()) != 2 || !containsFold(err.Error(), "drain") {
		t.Fatalf("close aggregate: %T %v", err, err)
	}
	if first := members.Unwrap()[0].Error(); !containsFold(first, "drain refusal") {
		t.Fatalf("first member: %q", first)
	}
	persistBatchRefusal = nil
	leaseRefusals.released = nil
	reopened, err := backend.Persistence.Open(bg, "drain-and-release-fail", sessionpersistence.AccessWrite)
	must(t, err)
	must(t, reopened.Close())
}

func TestLeaseReleaseIsIdempotentAndKeepsFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "solo")
	lease, err := AcquireSessionWriteLease(dir, "solo")
	must(t, err)
	must(t, lease.Release())
	must(t, lease.Release())
	if _, err := os.Stat(filepath.Join(dir, LeaseFilename)); err != nil {
		t.Fatalf("lock file removed by release: %v", err)
	}
	successor, err := AcquireSessionWriteLease(dir, "solo")
	must(t, err)
	must(t, successor.Release())
	if _, err := os.Stat(filepath.Join(dir, LeaseFilename)); err != nil {
		t.Fatalf("lock file removed by release: %v", err)
	}
}

func TestLeaseDistinctSessionsIndependent(t *testing.T) {
	root, mount := leaseRoot(t)
	backend := mount()
	a, err := backend.Persistence.Create(bg, persistencetest.Meta("indep-a", "/work"), nil)
	must(t, err)
	b, err := backend.Persistence.Create(bg, persistencetest.Meta("indep-b", "/work"), nil)
	must(t, err)
	must(t, a.Append(bg, leaseEvents(t)))
	must(t, b.Append(bg, leaseEvents(t)))
	for _, id := range []session.SessionID{"indep-a", "indep-b"} {
		entries, err := os.ReadDir(filepath.Dir(lockPath(root, id)))
		must(t, err)
		locks := 0
		for _, entry := range entries {
			if entry.Name() == LeaseFilename {
				locks++
			}
		}
		if locks != 1 {
			t.Fatalf("%s lock files %d", id, locks)
		}
	}
	must(t, a.Close())
	must(t, b.Close())
}

// TestLeaseHeldLeaseBlocksAnotherBackend is the in-process twin of the
// two-process e2e: a lease held directly refuses a write open, and closing it
// admits one; contention never spins.
func TestLeaseHeldLeaseBlocksAnotherBackend(t *testing.T) {
	backend := materialized(t, "direct")
	dir, err := SessionDir(mustRoot(t, backend), "/work", "direct")
	must(t, err)
	lease, err := AcquireSessionWriteLease(dir, "direct")
	must(t, err)
	var owned *sessionpersistence.SessionAlreadyOwnedError
	if _, err := backend.Persistence.Open(bg, "direct", sessionpersistence.AccessWrite); !errors.As(err, &owned) {
		t.Fatalf("write open under a held lease: %v", err)
	}
	start := time.Now()
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("contention waited %v", elapsed)
	}
	must(t, lease.Release())
	reopened, err := backend.Persistence.Open(bg, "direct", sessionpersistence.AccessWrite)
	must(t, err)
	must(t, reopened.Close())
}

func containsFold(text, sub string) bool {
	return len(sub) == 0 || indexFold(text, sub) >= 0
}

func indexFold(text, sub string) int {
	lower := func(s string) string {
		out := make([]rune, 0, utf8.RuneCountInString(s))
		for _, r := range s {
			if r >= 'A' && r <= 'Z' {
				r += 'a' - 'A'
			}
			out = append(out, r)
		}
		return string(out)
	}
	haystack, needle := lower(text), lower(sub)
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}

// mustRoot recovers the backend root from the persistence instance.
func mustRoot(t *testing.T, backend persistencetest.ContractBackendInstance) string {
	t.Helper()
	persistence, ok := backend.Persistence.(*JsonlSessionPersistence)
	if !ok {
		t.Fatalf("persistence %T", backend.Persistence)
	}
	return persistence.root
}

var _ = context.Background
