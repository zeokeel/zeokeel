// Port of DSH session-persistence-sqlite/tests/publication.spec.ts: a Session
// whose routing record failed to publish is still committed and served by a
// fresh provider, which publishes the missing record on its next commit; a live
// routing failure is reported once and retained as the durability checkpoint's
// rejection.

package sessionpersistencesqlite

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

// routeRecord reads the routing record of one Session ("sqlite", "jsonl", or
// "" when absent) the way DSH's routeOf does.
func routeRecord(t *testing.T, root string, id session.SessionID) string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, ".segments"))
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, ".segments", entry.Name()))
		must(t, err)
		if strings.Contains(string(data), `"id":"`+string(id)+`"`) {
			if strings.Contains(string(data), "sessions.sqlite") {
				return "sqlite"
			}
			return "jsonl"
		}
	}
	return ""
}

// failRouting makes the provider's routing publication fail until restored.
func failRouting(m mounted) func() {
	store := m.persistence.(*SqliteSessionPersistence).Store()
	original := store.opts.Publish
	store.opts.Publish = func(session.SessionID) error { return errors.New("routing directory refused") }
	return func() { store.opts.Publish = original }
}

func TestPublicationServesACommittedSessionWithoutItsRecord(t *testing.T) {
	root := t.TempDir()
	first := mount(t, root, map[string]any{"compression": "none"})
	writer, err := first.persistence.Create(bg, persistencetest.Meta("unpublished", ""), nil)
	must(t, err)
	restore := failRouting(first)
	event := persistencetest.Events(t, `{"type":"turn/start","seq":0,"time":0,"data":{"turn":1}}`)[0]
	failure := writer.Append(bg, []session.SessionEvent{event})
	if failure == nil || HarnessCode(failure) != "SESSION_STORAGE_PUBLICATION" {
		t.Fatalf("append failure %v", failure)
	}
	if closeErr := writer.Close(); closeErr == nil || !errors.Is(closeErr, failure) {
		t.Fatalf("close %v", closeErr)
	}
	restore()
	must(t, first.root.DisposeAll())
	if route := routeRecord(t, root, "unpublished"); route != "" {
		t.Fatalf("a routing record was published: %s", route)
	}

	// The committed row selects SQLite without a routing record.
	fresh := mount(t, root, map[string]any{"compression": "none"})
	snapshot, err := fresh.persistence.Stat(bg, "unpublished")
	must(t, err)
	if snapshot == nil || snapshot.EventCount == nil || *snapshot.EventCount != 1 {
		t.Fatalf("snapshot %+v", snapshot)
	}
	reopened, err := fresh.persistence.Open(bg, "unpublished", sessionpersistence.AccessWrite)
	must(t, err)
	read, err := reopened.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if !persistencetest.EqualEvents(read.Events, []session.SessionEvent{event}) {
		t.Fatalf("reopened history %d events", len(read.Events))
	}
	next := persistencetest.Events(t, `{"type":"turn/end","seq":1,"time":1,"data":{"turn":1,"reason":{"kind":"completed"}}}`)[0]
	must(t, reopened.Append(bg, []session.SessionEvent{next}))
	must(t, reopened.Close())
	if route := routeRecord(t, root, "unpublished"); route != "sqlite" {
		t.Fatalf("the missing routing record was not published: %q", route)
	}
	snapshot, err = fresh.persistence.Stat(bg, "unpublished")
	must(t, err)
	if snapshot.EventCount == nil || *snapshot.EventCount != 2 {
		t.Fatalf("event count %v", snapshot.EventCount)
	}
}

func TestPublicationReportsALiveRoutingFailureOnce(t *testing.T) {
	root := t.TempDir()
	m := mount(t, root, map[string]any{"compression": "none"})
	store := m.persistence.(*SqliteSessionPersistence).Store()
	var reported atomic.Int64
	store.opts.Report = func(session.SessionID, error) { reported.Add(1) }
	writer, err := m.persistence.Create(bg, persistencetest.Meta("live", ""), nil)
	must(t, err)
	restore := failRouting(m)
	defer restore()
	event := persistencetest.Events(t, `{"type":"turn/start","seq":0,"time":0,"data":{"turn":1}}`)[0]
	handle := writer.(*SqliteSessionHandle)
	must(t, handle.receive(event))
	waitUntil(t, 5*time.Second, func() bool { return reported.Load() > 0 })
	if failure := handle.Flush(bg); failure == nil || HarnessCode(failure) != "SESSION_STORAGE_PUBLICATION" {
		t.Fatalf("flush %v", failure)
	}
	if closeErr := handle.Close(); closeErr == nil || HarnessCode(closeErr) != "SESSION_STORAGE_PUBLICATION" {
		t.Fatalf("close %v", closeErr)
	}
	if reported.Load() != 1 {
		t.Fatalf("routing failure reported %d times", reported.Load())
	}
}

func TestPublicationReopensAnEmptyCommittedSession(t *testing.T) {
	root := t.TempDir()
	m := mount(t, root, map[string]any{"compression": "none"})
	writer, err := m.persistence.Create(bg, persistencetest.Meta("empty-publication", ""), nil)
	must(t, err)
	restore := failRouting(m)
	if failure := writer.Flush(bg); failure == nil || HarnessCode(failure) != "SESSION_STORAGE_PUBLICATION" {
		t.Fatalf("flush %v", failure)
	}
	if closeErr := writer.Close(); closeErr == nil || HarnessCode(closeErr) != "SESSION_STORAGE_PUBLICATION" {
		t.Fatalf("close %v", closeErr)
	}
	restore()
	fresh := mount(t, root, map[string]any{"compression": "none"})
	snapshot, err := fresh.persistence.Stat(bg, "empty-publication")
	must(t, err)
	if snapshot == nil || snapshot.EventCount == nil || *snapshot.EventCount != 0 {
		t.Fatalf("snapshot %+v", snapshot)
	}
	reader, err := fresh.persistence.Open(bg, "empty-publication", sessionpersistence.AccessRead)
	must(t, err)
	read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	must(t, reader.Close())
	if len(read.Events) != 0 {
		t.Fatalf("reopened %d events", len(read.Events))
	}
}

func TestPublicationUsesTheCommittedImportWhenRoutingFails(t *testing.T) {
	root := t.TempDir()
	header := persistencetest.Meta("import-publication", "/workspace")
	events := legacyEvents(t)
	writeLegacyFixture(t, root, header, session.SessionFormatVersion, "none", events)

	m := mount(t, root, map[string]any{"compression": "none"})
	initialization, err := m.persistence.Create(bg, persistencetest.Meta("initialize", ""), nil)
	must(t, err)
	must(t, initialization.Close())
	restore := failRouting(m)
	_, openErr := m.persistence.Open(bg, "import-publication", sessionpersistence.AccessRead)
	restore()
	if openErr == nil || HarnessCode(openErr) != "SESSION_STORAGE_PUBLICATION" {
		t.Fatalf("open after a routing failure %v", openErr)
	}
	must(t, m.root.DisposeAll())
	fresh := mount(t, root, map[string]any{"compression": "none"})
	reader, err := fresh.persistence.Open(bg, "import-publication", sessionpersistence.AccessRead)
	must(t, err)
	read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	must(t, reader.Close())
	if !persistencetest.EqualEvents(read.Events, events) {
		t.Fatalf("the committed import read %d events", len(read.Events))
	}
	snapshots, err := fresh.persistence.List(bg)
	must(t, err)
	found := 0
	for _, snapshot := range snapshots {
		if snapshot.Header.ID == "import-publication" {
			found++
		}
	}
	if found != 1 {
		t.Fatalf("listed %d import-publication rows", found)
	}
}

func waitUntil(t *testing.T, timeout time.Duration, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not reached")
}
