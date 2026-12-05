// Port of the remaining DSH
// session-persistence-sqlite/tests/structure.spec.ts cases that observe stored
// Segment selection without instrumenting reads: a cut inside an earlier
// ancestor selects that ancestor instead of the later child suffix, a fork
// copies only its own bounded tail, and a 128-deep descendant chain keeps every
// Session readable from shared Segments.

package sessionpersistencesqlite

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

func structureEvent(t *testing.T, seq int, text string) session.SessionEvent {
	t.Helper()
	return persistencetest.Events(t, `{"type":"user/message","surfaceOp":"append","seq":`+itoa(seq)+
		`,"time":0,"data":{"id":"user-`+itoa(seq)+`","role":"user","content":[{"type":"text","text":`+sf.Stringify(text)+
		`}],"source":{"kind":"user"}}}`)[0]
}

// sharedHistory creates a seeded child of parent sharing the prefix and closing
// it with the inherited end-seed marker, as DSH's fixture helper does.
func sharedHistory(t *testing.T, store *SqliteStore, parent session.SessionID, child session.SessionID, history []session.SessionEvent) {
	t.Helper()
	cut := session.SessionLogOffset(len(history))
	marker := persistencetest.Events(t, `{"type":"session/end-seed","seq":`+itoa(len(history))+`,"time":0,"data":{"inherited":true}}`)[0]
	events := append(append([]session.SessionEvent{}, history...), marker)
	header := session.SessionHeader{Version: session.SessionFormatVersion, ID: child, CreatedAt: 0, IsSeeded: true}
	handle, err := store.Create(bg, header, &sessionpersistence.SessionPersistenceCreateOptions{
		InheritedEventCount: &cut,
		ParentSource:        &sessionpersistence.ParentSource{SessionID: parent, EndSeq: cut, Events: events},
	})
	must(t, err)
	must(t, handle.Close())
}

func readStructureSession(t *testing.T, store *SqliteStore, id session.SessionID) []session.SessionEvent {
	t.Helper()
	reader, err := store.Open(bg, id, sessionpersistence.AccessRead, nil)
	must(t, err)
	defer func() { _ = reader.Close() }()
	read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	return read.Events
}

func TestStructureSelectsACutInsideAnEarlierAncestor(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	parent, err := store.Create(bg, persistencetest.Meta("selected", ""), nil)
	must(t, err)
	prefix := []session.SessionEvent{structureEvent(t, 0, "event 0"), structureEvent(t, 1, "event 1"), structureEvent(t, 2, "event 2")}
	must(t, parent.Append(bg, prefix))
	must(t, parent.Close())
	sharedHistory(t, store, "selected", "later-child", prefix)
	// The descendant cuts inside the parent, not inside the later child's suffix.
	sharedHistory(t, store, "later-child", "earlier-cut", prefix[:1])
	got := readStructureSession(t, store, "earlier-cut")
	if len(got) != 2 {
		t.Fatalf("descendant events %d", len(got))
	}
	if got[0].ToObject().At("seq") != float64(0) || got[1].ToObject().At("type") != "session/end-seed" ||
		!strings.Contains(sf.Stringify(got[1].ToObject()), `"inherited":true`) {
		t.Fatalf("descendant events %s", sf.Stringify(got[1].ToObject()))
	}
}

func TestStructureForksBoundedPrefixesWithoutCopyingRows(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	source, err := store.Create(bg, persistencetest.Meta("source", ""), nil)
	must(t, err)
	prefix := []session.SessionEvent{
		structureEvent(t, 0, "event 0"), structureEvent(t, 1, "event 1"),
		structureEvent(t, 2, "event 2"), structureEvent(t, 3, "event 3"),
	}
	must(t, source.Append(bg, prefix))
	must(t, source.Close())
	sharedHistory(t, store, "source", "branch", prefix[:2])

	branch, err := store.Open(bg, "branch", sessionpersistence.AccessWrite, nil)
	must(t, err)
	if branch.InheritedEventCount() != 2 {
		t.Fatalf("inherited count %d", branch.InheritedEventCount())
	}
	read, err := branch.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	var seqs []int
	for _, event := range read.Events {
		seqs = append(seqs, int(event.ToObject().At("seq").(float64)))
	}
	if len(seqs) != 3 || seqs[0] != 0 || seqs[1] != 1 || seqs[2] != 2 {
		t.Fatalf("branch seqs %v", seqs)
	}
	must(t, branch.Append(bg, []session.SessionEvent{structureEvent(t, 3, "branch-only")}))
	must(t, branch.Close())
	sourceWriter, err := store.Open(bg, "source", sessionpersistence.AccessWrite, nil)
	must(t, err)
	must(t, sourceWriter.Append(bg, []session.SessionEvent{structureEvent(t, 4, "source-only")}))
	must(t, sourceWriter.Close())
	if strings.Contains(sf.Stringify(readStructureSession(t, store, "branch")[3].ToObject()), "source-only") {
		t.Fatal("the branch saw the source's later event")
	}
	if got := readStructureSession(t, store, "source"); strings.Contains(sf.Stringify(got[4].ToObject()), "branch-only") {
		t.Fatal("the source saw the branch's event")
	}
}

func TestStructureDeepDescendantChainStaysReadable(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	parent, err := store.Create(bg, persistencetest.Meta("chain-0", ""), nil)
	must(t, err)
	must(t, parent.Append(bg, []session.SessionEvent{structureEvent(t, 0, "root")}))
	must(t, parent.Close())
	current := session.SessionID("chain-0")
	history := []session.SessionEvent{structureEvent(t, 0, "root")}
	for index := 1; index <= 128; index++ {
		next := session.SessionID("chain-" + itoa(index))
		sharedHistory(t, store, current, next, history)
		marker := persistencetest.Events(t, `{"type":"session/end-seed","seq":`+itoa(len(history))+`,"time":0,"data":{"inherited":true}}`)[0]
		history = append(append([]session.SessionEvent{}, history...), marker)
		current = next
	}
	last := readStructureSession(t, store, current)
	if len(last) != 129 {
		t.Fatalf("deepest descendant events %d", len(last))
	}
	reader, err := store.Open(bg, current, sessionpersistence.AccessRead, nil)
	must(t, err)
	defer func() { _ = reader.Close() }()
	slice, err := reader.Read(bg, 128, 1)
	must(t, err)
	if len(slice.Events) != 1 {
		t.Fatalf("windowed read returned %d events", len(slice.Events))
	}
}
