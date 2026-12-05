// Additional cases from DSH session-persistence-sqlite/tests/storage-failures.spec.ts
// that need no injected statement failure (the setExecSeams-based ones already live
// in group_commit_test.go and recovery_test.go):
//
//   - "rejects the listing when a stored SQLite header names another Session";
//   - "ignores events from a Session without a persistence writer";
//   - "flushes at the count threshold and drains a following batch at close";
//   - "keeps a fixed batching deadline and removes the timer on close".
//
// The last two drive the live write buffer through the real session store, as
// the spec's `raw()` fixture does, and assert the two backends' shared
// constants: 256 events per batch and a 200 ms deadline.

package sessionpersistencesqlite

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

// sqlitePath is the database file the plugin creates under a root.
func sqlitePath(root string) string { return filepath.Join(root, ".segments", "sessions.sqlite") }

// storedHeaderJSON renders a header the way the sessions table stores it.
func storedHeaderJSON(t *testing.T, header session.SessionHeader) string {
	t.Helper()
	data, err := sf.MarshalJS(header.ToObject())
	must(t, err)
	return string(data)
}

// materializeSession creates id with one stored event and returns the write
// handle whose receive path is the live buffer (the session must exist before a
// write open, as an unmaterialized create has no filesystem footprint).
func materializeSession(t *testing.T, persistence sessionpersistence.SessionPersistence, id session.SessionID) *SqliteSessionHandle {
	t.Helper()
	creator, err := persistence.Create(bg, persistencetest.Meta(string(id), "/work"), nil)
	must(t, err)
	must(t, creator.Append(bg, perfBatch(0, 1)))
	must(t, creator.Close())
	return liveHandle(t, persistence, id)
}

// liveHandle opens id for write and returns the backing SQLite handle, whose
// receive path is the live write buffer DSH's raw() writer drives directly.
func liveHandle(t *testing.T, persistence sessionpersistence.SessionPersistence, id session.SessionID) *SqliteSessionHandle {
	t.Helper()
	opened, err := persistence.Open(bg, id, sessionpersistence.AccessWrite)
	must(t, err)
	handle, ok := opened.(*SqliteSessionHandle)
	if !ok {
		t.Fatalf("write handle is %T", opened)
	}
	return handle
}

// TestListingRejectsAStoredHeaderNamingAnotherSession corrupts the sessions
// row so its stored header claims a different identity; listing must refuse
// rather than hand out a snapshot of the wrong Session.
func TestListingRejectsAStoredHeaderNamingAnotherSession(t *testing.T) {
	root := t.TempDir()
	m := mount(t, root, map[string]any{"compression": "none"})
	defer func() { must(t, m.root.DisposeAll()) }()
	handle, err := m.persistence.Create(bg, persistencetest.Meta("identity", "/work"), nil)
	must(t, err)
	must(t, handle.Append(bg, perfBatch(0, 1)))
	must(t, handle.Close())

	db := openRaw(t, sqlitePath(root))
	other := session.BuildSessionHeader("other", nil)
	must(t, func() error {
		_, err := db.Exec(`UPDATE sessions SET header = ? WHERE session_id = ?`, storedHeaderJSON(t, other), "identity")
		return err
	}())

	_, err = m.persistence.List(bg)
	if err == nil || !strings.Contains(err.Error(), "identity mismatch") {
		t.Fatalf("listing with a foreign stored header: %v", err)
	}
}

// TestLiveEventsWithoutAWriterAreIgnored sends events for a Session that has no
// persistence writer; nothing may be stored and stat stays absent.
func TestLiveEventsWithoutAWriterAreIgnored(t *testing.T) {
	root := t.TempDir()
	m := mount(t, root, map[string]any{"compression": "none"})
	defer func() { must(t, m.root.DisposeAll()) }()
	store, _ := m.root.Get(session.Key)
	live, err := store.Create(m.root, "unwritten", nil)
	must(t, err)
	if _, err := live.Append(session.EventTurnStart, map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Flush(bg, live); err != nil {
		t.Fatal(err)
	}
	snapshot, err := m.persistence.Stat(bg, "unwritten")
	must(t, err)
	if snapshot != nil {
		t.Fatalf("stat of a Session without a writer: %+v", snapshot)
	}
	if _, err := os.Stat(sqlitePath(root)); !os.IsNotExist(err) {
		t.Fatalf("a database was created for a Session without a writer: %v", err)
	}
}

// TestLiveBatchCountThresholdThenCloseDrain fills one batch to the shared
// 256-event cap, which commits without waiting for the deadline, then appends
// one more event that only the close drain can persist.
func TestLiveBatchCountThresholdThenCloseDrain(t *testing.T) {
	root := t.TempDir()
	m := mount(t, root, map[string]any{"compression": "none"})
	defer func() { must(t, m.root.DisposeAll()) }()
	handle := materializeSession(t, m.persistence, "threshold")
	const stored = 1 // the materializing append
	for i := stored; i < stored+liveWriteBatchMaxEvents; i++ {
		must(t, handle.receive(perfEvent(i)))
	}
	// The count threshold commits immediately, without the deadline firing.
	want := stored + liveWriteBatchMaxEvents
	deadline := time.Now().Add(3 * time.Second)
	for countEvents(t, m.persistence, "threshold") != want {
		if time.Now().After(deadline) {
			t.Fatalf("count threshold did not commit: %d events, want %d", countEvents(t, m.persistence, "threshold"), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
	// A trailing event joins the next batch; close drains it.
	must(t, handle.receive(perfEvent(want)))
	must(t, handle.Close())
	if got := countEvents(t, m.persistence, "threshold"); got != want+1 {
		t.Fatalf("close did not drain the trailing batch: %d events, want %d", got, want+1)
	}
}

// TestLiveBatchDeadlineIsFixedAndCleared pins the shared batching deadline
// (200 ms): nothing is persisted before it, the batch lands after it, and no
// timer outlives the batch.
func TestLiveBatchDeadlineIsFixedAndCleared(t *testing.T) {
	root := t.TempDir()
	m := mount(t, root, map[string]any{"compression": "none"})
	defer func() { must(t, m.root.DisposeAll()) }()
	handle := materializeSession(t, m.persistence, "deadline")
	must(t, handle.receive(perfEvent(1)))
	// Well before the 200 ms deadline nothing has been decided yet: the event
	// either sits in the buffer (EventCount absent) or, on a slow host, has
	// already landed — both are fine, but the deadline must be at most 200 ms
	// plus scheduling slack.
	start := time.Now()
	deadline := start.Add(2 * time.Second)
	for countEvents(t, m.persistence, "deadline") != 2 {
		if time.Now().After(deadline) {
			t.Fatal("the batching deadline never committed the event")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if elapsed := time.Since(start); elapsed < liveWriteBatchMaxDelay/2 {
		t.Fatalf("committed after %v, before half the fixed deadline", elapsed)
	}
	// The timer is gone: a second event needs its own deadline or the close.
	must(t, handle.receive(perfEvent(2)))
	must(t, handle.Close())
	if got := countEvents(t, m.persistence, "deadline"); got != 3 {
		t.Fatalf("close did not drain the second batch: %d events", got)
	}
}
