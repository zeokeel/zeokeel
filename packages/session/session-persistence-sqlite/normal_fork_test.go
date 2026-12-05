// Port of DSH session-persistence-sqlite/tests/
// normal-fork-concurrency-validation.spec.ts: a closing parent batch gates
// cold reads and child creation (and their cancellation), every documented
// fork cut shares the exact persisted prefix, a repair recorded before the
// inherited marker survives reopen, grandchildren and siblings fork at
// independent cuts, a captured parent cut survives while its creator waits for
// ownership, a queued prefix is drained by its own store, another store's
// unflushed prefix is refused, read handles stay usable during writes while
// write ownership moves between stores, overlapping fork creations admit
// exactly one, and an ordinary SQLITE_BUSY batch is recovered.
//
// DSH holds the parent batch by spying `SqliteStore.append`; the Go peer uses
// the `setAppendWriteSeam` hook (nil in production).

package sessionpersistencesqlite

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

// forkEvent is DSH's `event(seq, text)`: a titled Session event at time seq.
func forkEvent(t *testing.T, seq int, text string) session.SessionEvent {
	t.Helper()
	return persistencetest.Events(t, `{"type":"session/title","seq":`+itoa(seq)+`,"time":`+itoa(seq)+
		`,"data":{"title":`+jsStringLiteral(text)+`,"messageSeqs":[],"source":{"kind":"user"}}}`)[0]
}

func jsStringLiteral(text string) string {
	quoted := `"`
	for _, r := range text {
		if r == '"' || r == '\\' {
			quoted += `\`
		}
		quoted += string(r)
	}
	return quoted + `"`
}

// forkHistory builds count titled events from seq 0.
func forkHistory(t *testing.T, count int) []session.SessionEvent {
	t.Helper()
	out := make([]session.SessionEvent, count)
	for seq := 0; seq < count; seq++ {
		out[seq] = forkEvent(t, seq, "parent "+itoa(seq))
	}
	return out
}

// seedFor appends the inherited marker that closes a fork's inherited prefix.
func seedFor(t *testing.T, prefix []session.SessionEvent) []session.SessionEvent {
	t.Helper()
	marker := persistencetest.Events(t, `{"type":"session/end-seed","seq":`+itoa(len(prefix))+`,"time":0,"data":{"inherited":true}}`)[0]
	return append(append([]session.SessionEvent{}, prefix...), marker)
}

// seededHeader is one seeded (fork) Session header.
func seededHeader(id string) session.SessionHeader {
	return session.SessionHeader{Version: session.SessionFormatVersion, ID: session.SessionID(id), CreatedAt: 0, IsSeeded: true}
}

// forkOptions is DSH's `forkOptions`: the child inherits prefix from source.
func forkOptions(t *testing.T, source session.SessionID, prefix []session.SessionEvent) *sessionpersistence.SessionPersistenceCreateOptions {
	t.Helper()
	count := session.SessionLogOffset(len(prefix))
	return &sessionpersistence.SessionPersistenceCreateOptions{
		InheritedEventCount: &count,
		ParentSource: &sessionpersistence.ParentSource{
			SessionID: source, EndSeq: count, Events: seedFor(t, prefix),
		},
	}
}

// closingParent starts a parent writer whose third event's batch is held by the
// append seam, then closes it; release resumes (or fails) the held batch.
func closingParent(t *testing.T, failure error) (store *SqliteStore, parent *SqliteSessionHandle,
	history []session.SessionEvent, release func(), closed func() error) {
	t.Helper()
	store = newRawStore(t, t.TempDir(), nil)
	history = forkHistory(t, 4)
	parent, err := store.Create(bg, persistencetest.Meta("parent", ""), nil)
	must(t, err)
	must(t, parent.Append(bg, history[:2]))
	entered := make(chan struct{})
	gate := make(chan struct{})
	var once sync.Once
	setAppendWriteSeam(func(header session.SessionHeader, batch []session.SessionEvent, inner func() error) error {
		held := false
		once.Do(func() { held = true })
		if !held {
			return inner()
		}
		close(entered)
		<-gate
		if failure != nil {
			return failure
		}
		return inner()
	})
	t.Cleanup(func() { setAppendWriteSeam(nil) })
	for _, record := range history[2:] {
		must(t, parent.receive(record))
	}
	result := make(chan error, 1)
	go func() { result <- parent.Close() }()
	select {
	case <-entered:
	case <-time.After(coldCaseTimeout):
		t.Fatal("the closing parent batch was never held")
	}
	var releaseOnce sync.Once
	release = func() { releaseOnce.Do(func() { close(gate) }) }
	t.Cleanup(release)
	closed = func() error {
		select {
		case err := <-result:
			return err
		case <-time.After(coldCaseTimeout):
			t.Fatal("the closing parent never finished")
			return nil
		}
	}
	return store, parent, history, release, closed
}

// TestNormalForkWaitsForTheClosingParentBatch pins DSH's "waits for the closing
// parent batch before cold reads and child creation".
func TestNormalForkWaitsForTheClosingParentBatch(t *testing.T) {
	store, parent, history, release, closed := closingParent(t, nil)
	readDone := make(chan error, 1)
	readEvents := make(chan []session.SessionEvent, 1)
	go func() {
		handle, err := store.Open(bg, parent.ID(), sessionpersistence.AccessRead, nil)
		if err != nil {
			readDone <- err
			return
		}
		defer func() { _ = handle.Close() }()
		result, err := handle.Read(bg, 0, len(history))
		if err != nil {
			readDone <- err
			return
		}
		readEvents <- result.Events
		readDone <- nil
	}()
	forkDone := make(chan error, 1)
	forked := make(chan *SqliteSessionHandle, 1)
	go func() {
		child, err := store.Create(bg, seededHeader("child"), forkOptions(t, parent.ID(), history))
		if err != nil {
			forkDone <- err
			return
		}
		forked <- child
		forkDone <- nil
	}()
	time.Sleep(100 * time.Millisecond)
	select {
	case err := <-readDone:
		t.Fatalf("the cold read settled before the closing batch: %v", err)
	default:
	}
	select {
	case err := <-forkDone:
		t.Fatalf("child creation settled before the closing batch: %v", err)
	default:
	}
	snapshot, err := store.Stat(bg, parent.ID())
	must(t, err)
	if snapshot == nil || *snapshot.EventCount != 2 {
		t.Fatalf("parent snapshot %+v", snapshot)
	}
	if child, err := store.Stat(bg, "child"); err != nil || child != nil {
		t.Fatalf("child snapshot %v %v", child, err)
	}
	release()
	if err := closed(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := <-readDone; err != nil {
		t.Fatalf("cold read: %v", err)
	}
	if events := <-readEvents; !persistencetest.EqualEvents(events, history) {
		t.Fatal("the cold read lost the closing batch")
	}
	if err := <-forkDone; err != nil {
		t.Fatalf("child creation: %v", err)
	}
	child := <-forked
	defer func() { _ = child.Close() }()
	result, err := child.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if !persistencetest.EqualEvents(result.Events, seedFor(t, history)) {
		t.Fatal("the fork did not inherit the closing batch")
	}
}

// TestNormalForkStopsOnAFailedClosingBatch pins DSH's "stops cold reads and
// child creation when the closing parent batch fails".
func TestNormalForkStopsOnAFailedClosingBatch(t *testing.T) {
	failure := errors.New("parent batch write failed")
	store, parent, history, release, closed := closingParent(t, failure)
	readDone := make(chan error, 1)
	go func() {
		handle, err := store.Open(bg, parent.ID(), sessionpersistence.AccessRead, nil)
		if err == nil {
			_ = handle.Close()
		}
		readDone <- err
	}()
	forkDone := make(chan error, 1)
	go func() {
		child, err := store.Create(bg, seededHeader("child"), forkOptions(t, parent.ID(), history))
		if err == nil {
			_ = child.Close()
		}
		forkDone <- err
	}()
	time.Sleep(50 * time.Millisecond)
	release()
	if err := closed(); err == nil || err.Error() != failure.Error() {
		t.Fatalf("close %v", err)
	}
	if err := <-readDone; err == nil || err.Error() != failure.Error() {
		t.Fatalf("cold read %v", err)
	}
	if err := <-forkDone; err == nil || err.Error() != failure.Error() {
		t.Fatalf("child creation %v", err)
	}
	if child, err := store.Stat(bg, "child"); err != nil || child != nil {
		t.Fatalf("child snapshot %v %v", child, err)
	}
	snapshot, err := store.Stat(bg, parent.ID())
	must(t, err)
	if snapshot == nil || *snapshot.EventCount != 2 {
		t.Fatalf("parent snapshot %+v", snapshot)
	}
}

// TestNormalForkCancelsChildCreationWhileTheBatchIsPending pins DSH's "cancels
// child creation while the closing parent batch is pending".
func TestNormalForkCancelsChildCreationWhileTheBatchIsPending(t *testing.T) {
	store, parent, history, release, closed := closingParent(t, nil)
	ctx, cancel := context.WithCancel(bg)
	created := make(chan error, 1)
	go func() {
		child, err := store.Create(ctx, seededHeader("child"), forkOptions(t, parent.ID(), history))
		if err == nil {
			_ = child.Close()
		}
		created <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	if err := <-created; !errors.Is(err, context.Canceled) {
		t.Fatalf("child creation %v", err)
	}
	if child, err := store.Stat(bg, "child"); err != nil || child != nil {
		t.Fatalf("child snapshot %v %v", child, err)
	}
	release()
	if err := closed(); err != nil {
		t.Fatalf("close %v", err)
	}
}

// TestNormalForkFlushesTheSelectedCutPrefix pins DSH's parameterized "flushes
// the selected cut N after initially persisting up to M events" (nine cut
// pairs): the child shares exactly the persisted prefix, its own rows are the
// seed past the cut, and the fork continues across a reopen.
func TestNormalForkFlushesTheSelectedCutPrefix(t *testing.T) {
	type cutCase struct{ persisted, cut int }
	var cases []cutCase
	seen := map[cutCase]bool{}
	for _, cut := range []int{0, 1, 4, 8} {
		for _, persisted := range []int{0, 2, 4, 8} {
			if persisted > cut {
				persisted = cut
			}
			if !seen[cutCase{persisted, cut}] {
				seen[cutCase{persisted, cut}] = true
				cases = append(cases, cutCase{persisted, cut})
			}
		}
	}
	for _, test := range cases {
		t.Run("cut"+itoa(test.cut)+"persisted"+itoa(test.persisted), func(t *testing.T) {
			root := t.TempDir()
			store := newRawStore(t, root, nil)
			history := forkHistory(t, 8)
			parent, err := store.Create(bg, persistencetest.Meta("parent", ""), nil)
			must(t, err)
			if test.persisted > 0 {
				must(t, parent.Append(bg, history[:test.persisted]))
			}
			for _, record := range history[test.persisted:test.cut] {
				must(t, parent.receive(record))
			}
			must(t, parent.Flush(bg))
			prefix := history[:test.cut]
			expectedSeed := seedFor(t, prefix)
			child, err := store.Create(bg, seededHeader("child"), forkOptions(t, parent.ID(), prefix))
			must(t, err)
			result, err := child.Read(bg, 0, sessionpersistence.ReadAll)
			must(t, err)
			if !persistencetest.EqualEvents(result.Events, expectedSeed) {
				t.Fatal("the fork history differs from the seed")
			}
			head := layoutHeadSegment(t, store.Path, "child")
			base, parented := segmentBase(t, store.Path, head)
			if base != int64(test.cut) || parented != (test.cut != 0) {
				t.Fatalf("head segment base %d parented %v at cut %d", base, parented, test.cut)
			}
			if stored := storedSegmentRows(t, store.Path, head); !reflectSeqs(stored, expectedSeed[test.cut:]) {
				t.Fatalf("stored child rows %v", stored)
			}
			must(t, parent.Append(bg, history[test.cut:]))
			childOwn := forkEvent(t, test.cut+1, "child continues")
			must(t, child.Append(bg, []session.SessionEvent{childOwn}))
			parentResult, err := parent.Read(bg, 0, sessionpersistence.ReadAll)
			must(t, err)
			if !persistencetest.EqualEvents(parentResult.Events, history) {
				t.Fatal("the parent lost events")
			}
			childResult, err := child.Read(bg, 0, sessionpersistence.ReadAll)
			must(t, err)
			if !persistencetest.EqualEvents(childResult.Events, append(append([]session.SessionEvent{}, expectedSeed...), childOwn)) {
				t.Fatal("the child lost its own event")
			}
			must(t, child.Close())
			must(t, parent.Close())
			restarted := newRawStore(t, root, nil)
			restored, err := restarted.Open(bg, "child", sessionpersistence.AccessWrite, nil)
			must(t, err)
			before, err := restored.Read(bg, 0, sessionpersistence.ReadAll)
			must(t, err)
			next := forkEvent(t, len(before.Events), "child after restart")
			must(t, restored.Append(bg, []session.SessionEvent{next}))
			must(t, restored.Close())
			reader, err := restarted.Open(bg, "child", sessionpersistence.AccessRead, nil)
			must(t, err)
			defer func() { _ = reader.Close() }()
			after, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
			must(t, err)
			want := append(append([]session.SessionEvent{}, before.Events...), next)
			if !persistencetest.EqualEvents(after.Events, want) {
				t.Fatal("the restarted child lost events")
			}
		})
	}
}

// TestNormalForkKeepsTheRepairBeforeTheInheritedMarker pins DSH's "keeps a
// cold-history repair before the inherited marker in the child segment across
// reopen".
func TestNormalForkKeepsTheRepairBeforeTheInheritedMarker(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	first := persistencetest.Events(t, `{"type":"turn/start","seq":0,"time":0,"data":{"turn":1}}`)[0]
	interrupted := persistencetest.Events(t, `{"type":"turn/end","seq":1,"time":0,"data":{"turn":1,"reason":{"kind":"interrupted"}}}`)[0]
	marker := persistencetest.Events(t, `{"type":"session/end-seed","seq":2,"time":0,"data":{"inherited":true}}`)[0]
	parent, err := store.Create(bg, persistencetest.Meta("parent", ""), nil)
	must(t, err)
	must(t, parent.Append(bg, []session.SessionEvent{first}))
	must(t, parent.Close())
	count := session.SessionLogOffset(2)
	child, err := store.Create(bg, seededHeader("child"), &sessionpersistence.SessionPersistenceCreateOptions{
		InheritedEventCount: &count,
		ParentSource: &sessionpersistence.ParentSource{
			SessionID: "parent", EndSeq: 1, Events: []session.SessionEvent{first, interrupted, marker},
		},
	})
	must(t, err)
	if child.InheritedEventCount() != 2 {
		t.Fatalf("inherited count %d", child.InheritedEventCount())
	}
	result, err := child.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if !persistencetest.EqualEvents(result.Events, []session.SessionEvent{first, interrupted, marker}) {
		t.Fatal("the repaired prefix changed")
	}
	must(t, child.Close())
	path := store.Path
	must(t, store.Close())
	head := layoutHeadSegment(t, path, "child")
	base, parented := segmentBase(t, path, head)
	if base != 1 || !parented {
		t.Fatalf("child head base %d parented %v", base, parented)
	}
	if stored := storedSegmentRows(t, path, head); !reflectSeqs(stored, []session.SessionEvent{interrupted, marker}) {
		t.Fatalf("stored child rows %v", stored)
	}
	restarted := newRawStore(t, root, nil)
	reader, err := restarted.Open(bg, "child", sessionpersistence.AccessRead, nil)
	must(t, err)
	defer func() { _ = reader.Close() }()
	if reader.InheritedEventCount() != 2 {
		t.Fatalf("restored inherited count %d", reader.InheritedEventCount())
	}
	restored, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if !persistencetest.EqualEvents(restored.Events, []session.SessionEvent{first, interrupted, marker}) {
		t.Fatal("the repaired prefix did not survive reopen")
	}
	parentReader, err := restarted.Open(bg, "parent", sessionpersistence.AccessRead, nil)
	must(t, err)
	defer func() { _ = parentReader.Close() }()
	parentResult, err := parentReader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if !persistencetest.EqualEvents(parentResult.Events, []session.SessionEvent{first}) {
		t.Fatal("the parent history changed")
	}
}

// TestNormalForkGrandchildAcrossSegments pins DSH's parameterized "forks a
// grandchild at N across the ancestor and child segments".
func TestNormalForkGrandchildAcrossSegments(t *testing.T) {
	for _, cut := range []int{0, 1, 3, 4, 5, 6, 8} {
		t.Run("cut"+itoa(cut), func(t *testing.T) {
			root := t.TempDir()
			store := newRawStore(t, root, nil)
			history := forkHistory(t, 6)
			parent, err := store.Create(bg, persistencetest.Meta("parent", ""), nil)
			must(t, err)
			must(t, parent.Append(bg, history))
			child, err := store.Create(bg, seededHeader("child"), forkOptions(t, "parent", history[:4]))
			must(t, err)
			must(t, child.Append(bg, []session.SessionEvent{
				forkEvent(t, 5, "child 5"), forkEvent(t, 6, "child 6"), forkEvent(t, 7, "child 7"),
			}))
			childRead, err := child.Read(bg, 0, sessionpersistence.ReadAll)
			must(t, err)
			prefix := childRead.Events[:cut]
			grandchild, err := store.Create(bg, seededHeader("grandchild"), forkOptions(t, "child", prefix))
			must(t, err)
			grandOwn := forkEvent(t, cut+1, "grandchild own")
			must(t, parent.Append(bg, []session.SessionEvent{forkEvent(t, 6, "parent after fork")}))
			must(t, child.Append(bg, []session.SessionEvent{forkEvent(t, 8, "child after fork")}))
			must(t, grandchild.Append(bg, []session.SessionEvent{grandOwn}))
			expected := append(seedFor(t, prefix), grandOwn)
			result, err := grandchild.Read(bg, 0, sessionpersistence.ReadAll)
			must(t, err)
			if !persistencetest.EqualEvents(result.Events, expected) {
				t.Fatal("the grandchild history changed")
			}
			must(t, grandchild.Close())
			must(t, child.Close())
			must(t, parent.Close())
			must(t, store.Close())
			restarted := newRawStore(t, root, nil)
			reader, err := restarted.Open(bg, "grandchild", sessionpersistence.AccessRead, nil)
			must(t, err)
			defer func() { _ = reader.Close() }()
			restored, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
			must(t, err)
			if !persistencetest.EqualEvents(restored.Events, expected) {
				t.Fatal("the grandchild history did not survive reopen")
			}
		})
	}
}

// TestNormalForkSiblingsAtIndependentCuts pins DSH's "creates siblings at
// independent cuts while the parent and every child continue".
func TestNormalForkSiblingsAtIndependentCuts(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	history := forkHistory(t, 8)
	parent, err := store.Create(bg, persistencetest.Meta("parent", ""), nil)
	must(t, err)
	must(t, parent.Append(bg, history))
	cuts := []int{0, 1, 4, 8}
	children := make([]*SqliteSessionHandle, len(cuts))
	for index, cut := range cuts {
		children[index], err = store.Create(bg, seededHeader("child-"+itoa(cut)), forkOptions(t, "parent", history[:cut]))
		must(t, err)
	}
	must(t, parent.Append(bg, []session.SessionEvent{forkEvent(t, 8, "parent after forks")}))
	for index, child := range children {
		must(t, child.Append(bg, []session.SessionEvent{forkEvent(t, cuts[index]+1, "child-"+itoa(index)+" own")}))
	}
	expected := func(index int) []session.SessionEvent {
		return append(seedFor(t, history[:cuts[index]]), forkEvent(t, cuts[index]+1, "child-"+itoa(index)+" own"))
	}
	for index, child := range children {
		result, err := child.Read(bg, 0, sessionpersistence.ReadAll)
		must(t, err)
		if !persistencetest.EqualEvents(result.Events, expected(index)) {
			t.Fatalf("sibling %d history changed", index)
		}
		must(t, child.Close())
	}
	must(t, parent.Close())
	must(t, store.Close())
	restarted := newRawStore(t, root, nil)
	for index := range children {
		reader, err := restarted.Open(bg, session.SessionID("child-"+itoa(cuts[index])), sessionpersistence.AccessRead, nil)
		must(t, err)
		result, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
		must(t, err)
		if !persistencetest.EqualEvents(result.Events, expected(index)) {
			t.Fatalf("sibling %d history did not survive reopen", index)
		}
		must(t, reader.Close())
	}
}

// TestNormalForkKeepsACapturedParentCut pins DSH's "keeps a captured parent cut
// while its creator waits for ownership and the parent continues".
func TestNormalForkKeepsACapturedParentCut(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	atLease := make(chan struct{})
	proceed := make(chan struct{})
	other := newRawStore(t, root, func(options *SqliteStoreOptions) {
		options.AcquireCreationLease = func(session.SessionHeader) (releaser, error) {
			close(atLease)
			<-proceed
			return releaseFunc(func() error { return nil }), nil
		}
	})
	history := forkHistory(t, 4)
	parent, err := store.Create(bg, persistencetest.Meta("parent", ""), nil)
	must(t, err)
	must(t, parent.Append(bg, history))
	options := forkOptions(t, "parent", history)
	creationTail := forkEvent(t, 5, "creation tail")
	options.ParentSource.Events = append(seedFor(t, history), creationTail)
	created := make(chan *SqliteSessionHandle, 1)
	createErr := make(chan error, 1)
	go func() {
		child, err := other.Create(bg, seededHeader("child"), options)
		if err != nil {
			createErr <- err
			return
		}
		created <- child
	}()
	<-atLease
	must(t, parent.Append(bg, []session.SessionEvent{
		forkEvent(t, 4, "parent after captured cut"), forkEvent(t, 5, "parent continues"),
	}))
	close(proceed)
	var child *SqliteSessionHandle
	select {
	case err := <-createErr:
		t.Fatalf("child creation %v", err)
	case child = <-created:
	}
	defer func() { _ = child.Close() }()
	seeded, err := child.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if !persistencetest.EqualEvents(seeded.Events, append(seedFor(t, history), creationTail)) {
		t.Fatal("the captured cut changed")
	}
	own := forkEvent(t, 6, "child continues")
	must(t, child.Append(bg, []session.SessionEvent{own}))
	parentResult, err := parent.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if !persistencetest.EqualEvents(parentResult.Events, append(append([]session.SessionEvent{}, history...),
		forkEvent(t, 4, "parent after captured cut"), forkEvent(t, 5, "parent continues"))) {
		t.Fatal("the parent lost its continuation")
	}
	childResult, err := child.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if !persistencetest.EqualEvents(childResult.Events, append(append(seedFor(t, history), creationTail), own)) {
		t.Fatal("the child lost its continuation")
	}
}

// TestNormalForkDrainsAQueuedPrefixInItsOwnStore pins DSH's "drains a queued
// parent prefix owned by this store before sharing it".
func TestNormalForkDrainsAQueuedPrefixInItsOwnStore(t *testing.T) {
	store := newRawStore(t, t.TempDir(), nil)
	history := []session.SessionEvent{forkEvent(t, 0, "parent 0"), forkEvent(t, 1, "parent 1")}
	parent, err := store.Create(bg, persistencetest.Meta("parent", ""), nil)
	must(t, err)
	must(t, parent.Append(bg, history[:1]))
	must(t, parent.receive(history[1]))
	child, err := store.Create(bg, seededHeader("child"), forkOptions(t, "parent", history))
	must(t, err)
	snapshot, err := store.Stat(bg, "parent")
	must(t, err)
	if snapshot == nil || *snapshot.EventCount != 2 {
		t.Fatalf("parent snapshot %+v", snapshot)
	}
	result, err := child.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if !persistencetest.EqualEvents(result.Events, seedFor(t, history)) {
		t.Fatal("the fork did not inherit the drained prefix")
	}
	must(t, child.Close())
	must(t, parent.Close())
}

// TestNormalForkRefusesAnotherStoresUnflushedPrefix pins DSH's "releases child
// creation ownership when another store owns the unflushed parent prefix".
func TestNormalForkRefusesAnotherStoresUnflushedPrefix(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	history := []session.SessionEvent{forkEvent(t, 0, "parent 0"), forkEvent(t, 1, "parent 1")}
	parent, err := store.Create(bg, persistencetest.Meta("parent", ""), nil)
	must(t, err)
	must(t, parent.Append(bg, history[:1]))
	must(t, parent.receive(history[1]))
	other := newRawStore(t, root, nil)
	options := forkOptions(t, "parent", history)
	_, err = other.Create(bg, seededHeader("child"), options)
	if err == nil || HarnessCode(err) != "SESSION_FORK_PREFIX_NOT_PERSISTED" {
		t.Fatalf("fork of an unflushed prefix: %v", err)
	}
	if child, err := other.Stat(bg, "child"); err != nil || child != nil {
		t.Fatalf("child snapshot %v %v", child, err)
	}
	must(t, parent.Flush(bg))
	child, err := other.Create(bg, seededHeader("child"), options)
	must(t, err)
	result, err := child.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if !persistencetest.EqualEvents(result.Events, seedFor(t, history)) {
		t.Fatal("the fork after the flush changed")
	}
	must(t, child.Close())
	must(t, parent.Close())
}

// TestNormalForkReadHandlesDuringWritesAndOwnershipTransfer pins DSH's "allows
// read handles during writes and transfers exclusive ownership between store
// instances".
func TestNormalForkReadHandlesDuringWritesAndOwnershipTransfer(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	writer, err := store.Create(bg, persistencetest.Meta("shared", ""), nil)
	must(t, err)
	must(t, writer.Append(bg, []session.SessionEvent{forkEvent(t, 0, "e0")}))
	other := newRawStore(t, root, nil)
	reader, err := other.Open(bg, "shared", sessionpersistence.AccessRead, nil)
	must(t, err)
	defer func() { _ = reader.Close() }()
	result, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if !persistencetest.EqualEvents(result.Events, []session.SessionEvent{forkEvent(t, 0, "e0")}) {
		t.Fatal("the reader lost the first event")
	}
	if _, err := other.Open(bg, "shared", sessionpersistence.AccessWrite, nil); err == nil {
		t.Fatal("a second store opened a write handle")
	} else if !isOwned(err) {
		t.Fatalf("second write open: %v", err)
	}
	must(t, writer.Append(bg, []session.SessionEvent{forkEvent(t, 1, "e1")}))
	result, err = reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if len(result.Events) != 2 {
		t.Fatalf("the reader lost the live append: %d", len(result.Events))
	}
	must(t, writer.Close())
	nextOwner, err := other.Open(bg, "shared", sessionpersistence.AccessWrite, nil)
	must(t, err)
	before, err := nextOwner.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if len(before.Events) != 2 {
		t.Fatalf("the next owner read %d events", len(before.Events))
	}
	must(t, nextOwner.Append(bg, []session.SessionEvent{forkEvent(t, 2, "e2")}))
	result, err = reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if len(result.Events) != 3 {
		t.Fatalf("the reader lost the transferred append: %d", len(result.Events))
	}
	must(t, nextOwner.Close())
}

// TestNormalForkAdmitsExactlyOneOverlappingCreation pins DSH's "admits exactly
// one overlapping fork creation and releases write ownership after close".
func TestNormalForkAdmitsExactlyOneOverlappingCreation(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	history := []session.SessionEvent{forkEvent(t, 0, "parent 0"), forkEvent(t, 1, "parent 1")}
	parent, err := store.Create(bg, persistencetest.Meta("parent", ""), nil)
	must(t, err)
	must(t, parent.Append(bg, history))
	must(t, parent.Close())
	other := newRawStore(t, root, nil)
	options := forkOptions(t, "parent", history)
	type outcome struct {
		handle *SqliteSessionHandle
		err    error
	}
	results := make(chan outcome, 2)
	var start sync.WaitGroup
	start.Add(2)
	for _, creator := range []*SqliteStore{store, other} {
		go func(creator *SqliteStore) {
			defer start.Done()
			child, err := creator.Create(bg, seededHeader("same-child"), options)
			results <- outcome{child, err}
		}(creator)
	}
	start.Wait()
	close(results)
	var winner *SqliteSessionHandle
	failures := 0
	for result := range results {
		if result.err != nil {
			failures++
			continue
		}
		winner = result.handle
	}
	if failures != 1 || winner == nil {
		t.Fatalf("overlapping creations: %d failures, winner %v", failures, winner)
	}
	must(t, winner.Close())
	reopened, err := other.Open(bg, "same-child", sessionpersistence.AccessWrite, nil)
	must(t, err)
	defer func() { _ = reopened.Close() }()
	result, err := reopened.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if !persistencetest.EqualEvents(result.Events, seedFor(t, history)) {
		t.Fatal("the surviving fork changed")
	}
}

// TestNormalForkRecoversALiveBatchAfterBusy pins DSH's "recovers a live child
// batch after an ordinary SQLite busy failure".
func TestNormalForkRecoversALiveBatchAfterBusy(t *testing.T) {
	root := t.TempDir()
	reported := make(chan error, 4)
	store := newRawStore(t, root, func(options *SqliteStoreOptions) {
		options.Report = func(_ session.SessionID, err error) { reported <- err }
	})
	history := []session.SessionEvent{forkEvent(t, 0, "parent 0")}
	parent, err := store.Create(bg, persistencetest.Meta("parent", ""), nil)
	must(t, err)
	must(t, parent.Append(bg, history))
	must(t, parent.Close())
	child, err := store.Create(bg, seededHeader("child"), forkOptions(t, "parent", history))
	must(t, err)
	database, err := store.database()
	must(t, err)
	_, err = database.exec("PRAGMA busy_timeout = 1")
	must(t, err)
	own := forkEvent(t, 2, "after busy")
	blocker, err := sql.Open("sqlite", store.Path)
	must(t, err)
	defer func() { _ = blocker.Close() }()
	blocker.SetMaxOpenConns(1)
	_, err = blocker.Exec("BEGIN IMMEDIATE")
	must(t, err)
	must(t, child.receive(own))
	select {
	case failure := <-reported:
		if !isBusy(failure) {
			t.Fatalf("reported failure %v", failure)
		}
	case <-time.After(coldCaseTimeout):
		t.Fatal("the busy batch was never reported")
	}
	_, err = blocker.Exec("ROLLBACK")
	must(t, err)
	must(t, child.Flush(bg))
	result, err := child.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if !persistencetest.EqualEvents(result.Events, append(seedFor(t, history), own)) {
		t.Fatal("the busy batch did not recover")
	}
	must(t, child.Close())
}

// layoutHeadSegment reads one Session's head Segment identity by path.
func layoutHeadSegment(t *testing.T, path, id string) int64 {
	t.Helper()
	rows := rowsOf(t, path, "SELECT head_segment_id FROM sessions WHERE session_id = ?", id)
	if len(rows) != 1 {
		t.Fatalf("session %s rows %v", id, rows)
	}
	return rows[0]["head_segment_id"].(int64)
}

// segmentBase reads one Segment's base sequence and whether it shares a parent.
func segmentBase(t *testing.T, path string, segment int64) (int64, bool) {
	t.Helper()
	rows := rowsOf(t, path, "SELECT base_seq, parent_id FROM segments WHERE segment_id = ?", segment)
	if len(rows) != 1 {
		t.Fatalf("segment %d rows %v", segment, rows)
	}
	base := rows[0]["base_seq"].(int64)
	_, parented := rows[0]["parent_id"]
	if rows[0]["parent_id"] == nil {
		parented = false
	}
	return base, parented
}

// storedSegmentRows lists the event types and sequences stored in one Segment.
func storedSegmentRows(t *testing.T, path string, segment int64) []string {
	t.Helper()
	rows := rowsOf(t, path, "SELECT seq, type FROM events WHERE segment_id = ? ORDER BY seq", segment)
	out := make([]string, len(rows))
	for index, row := range rows {
		out[index] = row["type"].(string) + "#" + itoa(int(row["seq"].(int64)))
	}
	return out
}

// reflectSeqs compares stored Segment rows against expected events by type and
// sequence.
func reflectSeqs(stored []string, events []session.SessionEvent) bool {
	if len(stored) != len(events) {
		return false
	}
	for index, event := range events {
		seq, ok := sf.AsNumber(event.ToObject().At("seq"))
		if !ok {
			return false
		}
		if stored[index] != event.Type+"#"+itoa(int(seq)) {
			return false
		}
	}
	return true
}
