// Port of the read-count assertions of DSH
// session-persistence-sqlite/tests/structure.spec.ts ("forks bounded prefixes
// into private tails without copying historical event rows"): forking reads no
// stored event rows at all, and the Segment lookups that resolve a cut are
// indexed queries rather than scans.
//
// DSH wraps `DatabaseSync.prototype.prepare` to count `all()` rows and Segment
// query executions (structure.spec.ts's `countSqliteReads`); the Go peer is
// setQuerySeam, which reports each read with its row count.

package sessionpersistencesqlite

import (
	"strings"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

// readCounts counts event-row reads and Segment queries.
type readCounts struct {
	mu             sync.Mutex
	eventRows      int
	segmentQueries int
}

func (c *readCounts) snapshot() (eventRows, segmentQueries int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.eventRows, c.segmentQueries
}

// countReads installs the read observer for one store's SQL files.
func countReads(t *testing.T, store *SqliteStore) *readCounts {
	t.Helper()
	counts := &readCounts{}
	eventsInRange := store.sql("store/events-in-range")
	segmentQueries := map[string]bool{
		store.sql("store/segment-by-id"):     true,
		store.sql("store/segment-ancestors"): true,
		store.sql("store/fork-attachment"):   true,
	}
	setQuerySeam(func(query string, rows int) {
		if query == eventsInRange {
			counts.mu.Lock()
			counts.eventRows += rows
			counts.mu.Unlock()
			return
		}
		if segmentQueries[query] {
			counts.mu.Lock()
			counts.segmentQueries++
			counts.mu.Unlock()
		}
	})
	t.Cleanup(func() { setQuerySeam(nil) })
	return counts
}

func TestStructureForkingReadsNoEventRows(t *testing.T) {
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
	counts := countReads(t, store)

	current := session.SessionID("source")
	history := prefix[:2]
	for index := 0; index < 16; index++ {
		next := session.SessionID("descendant-" + itoa(index))
		sharedHistory(t, store, current, next, history)
		history = append(append([]session.SessionEvent{}, history...),
			persistencetest.Events(t, `{"type":"session/end-seed","seq":`+itoa(len(history))+`,"time":0,"data":{"inherited":true}}`)...)
		current = next
	}
	eventRows, segmentQueries := counts.snapshot()
	if eventRows != 0 {
		t.Fatalf("forking read %d stored event rows", eventRows)
	}
	if segmentQueries == 0 {
		t.Fatal("forking resolved no Segment ancestry at all")
	}
	// The chain stays readable and its inherited prefix is the shared one.
	reader, err := store.Open(bg, current, sessionpersistence.AccessRead, nil)
	must(t, err)
	defer func() { _ = reader.Close() }()
	read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if len(read.Events) < 2 {
		t.Fatalf("descendant events %d", len(read.Events))
	}
	// A sliced read still comes back from the indexed range query.
	sliced, err := reader.Read(bg, 0, 1)
	must(t, err)
	if len(sliced.Events) != 1 {
		t.Fatalf("sliced events %d", len(sliced.Events))
	}
	if !strings.Contains(sf.Stringify(read.Events[0].ToObject()), "event 0") {
		t.Fatalf("descendant prefix %s", sf.Stringify(read.Events[0].ToObject()))
	}
}

// TestStructureSegmentQueryCounts ports the Segment-query half of DSH
// "forks bounded prefixes into private tails without copying historical event
// rows": a warmed handle resolves a sliced read with one indexed Segment
// query, and a freshly opened handle resolves it with two (the chain is loaded
// by the first read in Go, where DSH loads it during `open`).
func TestStructureSegmentQueryCounts(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	source, err := store.Create(bg, persistencetest.Meta("source", ""), nil)
	must(t, err)
	prefix := []session.SessionEvent{
		structureEvent(t, 0, "event 0"), structureEvent(t, 1, "event 1"), structureEvent(t, 2, "event 2"),
	}
	must(t, source.Append(bg, prefix))
	must(t, source.Close())
	sharedHistory(t, store, "source", "chain", prefix[:2])
	counts := countReads(t, store)

	reader, err := store.Open(bg, "chain", sessionpersistence.AccessRead, nil)
	must(t, err)
	_, before := counts.snapshot()
	if _, err := reader.Read(bg, 0, 1); err != nil {
		t.Fatal(err)
	}
	_, first := counts.snapshot()
	if first-before != 2 {
		t.Fatalf("first read resolved the chain with %d Segment queries", first-before)
	}
	if _, err := reader.Read(bg, 0, 1); err != nil {
		t.Fatal(err)
	}
	_, warm := counts.snapshot()
	if warm-first != 1 {
		t.Fatalf("warm read resolved the chain with %d Segment queries", warm-first)
	}
	must(t, reader.Close())

	reopened, err := store.Open(bg, "chain", sessionpersistence.AccessRead, nil)
	must(t, err)
	_, beforeCold := counts.snapshot()
	if _, err := reopened.Read(bg, 0, 1); err != nil {
		t.Fatal(err)
	}
	_, cold := counts.snapshot()
	if cold-beforeCold != 2 {
		t.Fatalf("cold read resolved the chain with %d Segment queries", cold-beforeCold)
	}
	must(t, reopened.Close())
}
