//go:build !windows

// Port of DSH session-persistence-jsonl/tests/segment-fork-source.spec.ts for
// the JSONL backend: an explicit fork source is copied from the supplied
// history without consulting the parent artifact, competing child creation is
// refused, an abandoned (cancelled or closed) child leaves no artifact, and a
// fork creation failure retains both the creation and cleanup failures.

package sessionpersistencejsonl

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

var (
	parentID = session.SessionID("parent")
	childID  = session.SessionID("child")
)

func forkOptions(t *testing.T) *sessionpersistence.SessionPersistenceCreateOptions {
	t.Helper()
	events := persistencetest.Events(t,
		`{"type":"turn/start","seq":0,"time":0,"data":{"turn":1}}`,
		`{"type":"session/end-seed","seq":1,"time":0,"data":{"inherited":true}}`,
	)
	inherited := session.SessionLogOffset(1)
	return &sessionpersistence.SessionPersistenceCreateOptions{
		InheritedEventCount: &inherited,
		ParentSource:        &sessionpersistence.ParentSource{SessionID: parentID, EndSeq: inherited, Events: events},
	}
}

func seededHeader(id session.SessionID) session.SessionHeader {
	header := persistencetest.Meta(string(id), "/work")
	header.IsSeeded = true
	return header
}

func TestForkCopiesSuppliedHistoryWithoutTheParentArtifact(t *testing.T) {
	root := t.TempDir()
	backend := newTestBackend(t, root, CompressionNone)
	defer backend.Dispose()
	// No parent artifact exists at all: the fork copies the supplied history.
	child, err := backend.Persistence.Create(bg, seededHeader(childID), forkOptions(t))
	must(t, err)
	must(t, child.Close())
	reader, err := backend.Persistence.Open(bg, childID, sessionpersistence.AccessRead)
	must(t, err)
	defer reader.Close()
	read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if len(read.Events) != 2 || read.Events[1].ToObject().At("type") != "session/end-seed" {
		t.Fatalf("fork events %d", len(read.Events))
	}
	snapshot, err := backend.Persistence.Stat(bg, childID)
	must(t, err)
	if snapshot == nil || snapshot.Header.ID != childID || !snapshot.Header.IsSeeded {
		t.Fatalf("fork snapshot %+v", snapshot)
	}
}

func TestForkRefusesCompetingChildCreation(t *testing.T) {
	_, mount := leaseRoot(t)
	backend := mount()
	type result struct {
		handle sessionpersistence.SessionHandle
		err    error
	}
	first := make(chan result, 1)
	go func() {
		handle, err := backend.Persistence.Create(bg, seededHeader(childID), forkOptions(t))
		first <- result{handle, err}
	}()
	second, err := backend.Persistence.Create(bg, seededHeader(childID), forkOptions(t))
	winner := <-first
	if second != nil && winner.err == nil {
		t.Fatal("both competing creations succeeded")
	}
	// Exactly one attempt wins; the loser reports the committed duplicate.
	losing, winning := err, winner.handle
	if second != nil {
		losing, winning = winner.err, second
	}
	var duplicate *sessionpersistence.SessionAlreadyExistsError
	if !errors.As(losing, &duplicate) {
		t.Fatalf("losing create: %T %v", losing, losing)
	}
	must(t, winning.Close())
	// The committed fork stays committed: another create is refused.
	_, err = backend.Persistence.Create(bg, seededHeader(childID), forkOptions(t))
	var exists *sessionpersistence.SessionAlreadyExistsError
	if !errors.As(err, &exists) || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("recreate: %v", err)
	}
	reader, err := backend.Persistence.Open(bg, childID, sessionpersistence.AccessRead)
	must(t, err)
	read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if len(read.Events) != 2 {
		t.Fatalf("fork events %d", len(read.Events))
	}
	must(t, reader.Close())
}

func TestForkCancelledBeforeItsFirstWriteLeavesNothing(t *testing.T) {
	_, mount := leaseRoot(t)
	backend := mount()
	// Go spells DSH's abort reason as context.Canceled (PARITY: cancellation is
	// a context.Context, so the reason does not cross the boundary).
	cancelled, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("fork cancelled"))
	options := forkOptions(t)
	if _, err := backend.Persistence.Create(cancelled, seededHeader(childID), options); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled fork: %v", err)
	}
	if snapshot, err := backend.Persistence.Stat(bg, childID); err != nil || snapshot != nil {
		t.Fatalf("cancelled child visible: %+v %v", snapshot, err)
	}
	child, err := backend.Persistence.Create(bg, seededHeader(childID), options)
	must(t, err)
	must(t, child.Close())
}

func TestForkCreationWithFailingBatchRetainsBothFailures(t *testing.T) {
	_, mount := leaseRoot(t)
	backend := mount()
	persistBatchRefusal = func(session.SessionID) error { return errors.New("injected fork write refusal") }
	leaseRefusals.released = func() error { return errors.New("EIO: injected release failure") }
	_, err := backend.Persistence.Create(bg, seededHeader(childID), forkOptions(t))
	if err == nil {
		t.Fatal("fork creation with a refused write succeeded")
	}
	members, ok := err.(interface{ Unwrap() []error })
	if !ok || len(members.Unwrap()) != 2 {
		t.Fatalf("expected both failures, got %T %v", err, err)
	}
	if first := members.Unwrap()[0].Error(); !strings.Contains(first, "fork write refusal") {
		t.Fatalf("first member %q", first)
	}
	if second := members.Unwrap()[1].Error(); !strings.Contains(second, "release failure") {
		t.Fatalf("second member %q", second)
	}
	persistBatchRefusal = nil
	leaseRefusals.released = nil
	// Owned cleanup: the id is not wedged.
	child, err := backend.Persistence.Create(bg, seededHeader(childID), forkOptions(t))
	must(t, err)
	must(t, child.Close())
}

// TestForkReadsAClosingParentOnlyAfterItsFinalDrain is DSH's "reads a closing
// JSONL parent only after its final drain": while a writer drains its last
// live batch, a read open for the same Session waits for the close to finish
// instead of observing the half-written artifact.
func TestForkReadsAClosingParentOnlyAfterItsFinalDrain(t *testing.T) {
	_, mount := leaseRoot(t)
	backend := mount()
	persistence := backend.Persistence.(*JsonlSessionPersistence)
	const id = session.SessionID("closing-parent")
	header := persistencetest.Meta(string(id), "/work")
	writer, err := persistence.Create(bg, header, nil)
	must(t, err)
	handle := writer.(*JsonlSessionHandle)
	events := persistencetest.Events(t,
		`{"type":"turn/start","seq":0,"time":0,"data":{"turn":1}}`,
		`{"type":"turn/end","seq":1,"time":0,"data":{"turn":1,"reason":{"kind":"completed"}}}`,
	)
	handle.enqueueLive(events[0], func(error) {})
	handle.enqueueLive(events[1], func(error) {})

	entered := make(chan struct{})
	release := make(chan struct{})
	persistBatchRefusal = func(target session.SessionID) error {
		if target != id {
			return nil
		}
		select {
		case <-entered:
			return nil
		default:
		}
		close(entered)
		<-release
		return nil
	}
	defer func() { persistBatchRefusal = nil }()

	closed := make(chan error, 1)
	go func() { closed <- handle.Close() }()
	<-entered

	readDone := make(chan struct{})
	var readErr error
	var readEvents []session.SessionEvent
	go func() {
		defer close(readDone)
		reader, err := persistence.Open(bg, id, sessionpersistence.AccessRead)
		if err != nil {
			readErr = err
			return
		}
		defer reader.Close()
		result, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
		readErr = err
		readEvents = result.Events
	}()
	select {
	case <-readDone:
		t.Fatal("the read open observed a parent that is still draining")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	must(t, <-closed)
	<-readDone
	must(t, readErr)
	if !persistencetest.EqualEvents(readEvents, events) {
		t.Fatalf("read events %d", len(readEvents))
	}
}
