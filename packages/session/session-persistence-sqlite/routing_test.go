// Port of DSH session-persistence-sqlite/tests/routing.spec.ts (the cases
// that need no filesystem mocks): a routing read failure is validated rather
// than treated as absence, an unreadable routing record refuses, an orphan
// record refuses before admitting new Sessions, and a record whose identity
// or contents are wrong is refused.

package sessionpersistencesqlite

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

// routingFixture is a mounted provider over one root.
func routingFixture(t *testing.T, root string) mounted {
	t.Helper()
	m := mount(t, root, nil)
	return m
}

func TestRoutingValidatesReadFailuresRatherThanAbsence(t *testing.T) {
	root := t.TempDir()
	m := routingFixture(t, root)
	t.Cleanup(func() { _ = m.root.DisposeAll() })
	// A directory where the record should be makes the read fail with a real
	// filesystem error, which must propagate rather than read as absence.
	marker := filepath.Join(root, ".segments", markerName("present"))
	must(t, os.MkdirAll(marker, 0o700))
	if _, err := m.persistence.Stat(bg, "present"); err == nil {
		t.Fatal("unreadable routing record read as absence")
	}
}

func TestRoutingRejectsAnUnreadableRoutingDirectory(t *testing.T) {
	root := t.TempDir()
	m := routingFixture(t, root)
	t.Cleanup(func() { _ = m.root.DisposeAll() })
	// An empty routing directory without a database is explicitly absent.
	if snapshot, err := m.persistence.Stat(bg, "absent"); err != nil || snapshot != nil {
		t.Fatalf("absent routing: %+v %v", snapshot, err)
	}
	// The directory replaced by a file makes every scan fail.
	segments := filepath.Join(root, ".segments")
	must(t, os.RemoveAll(segments))
	must(t, os.WriteFile(segments, []byte("not a directory"), 0o600))
	if _, err := m.persistence.List(bg); err == nil {
		t.Fatal("unreadable routing directory listed")
	}
}

func TestRoutingRejectsAnOrphanRecord(t *testing.T) {
	root := t.TempDir()
	m := routingFixture(t, root)
	handle, err := m.persistence.Create(bg, persistencetest.Meta("selected", "/work"), nil)
	must(t, err)
	must(t, handle.Append(bg, persistencetest.OneTurnLog(t)))
	must(t, handle.Close())
	must(t, m.root.DisposeAll())
	// The database disappears; its routing record remains.
	database := filepath.Join(root, ".segments", "sessions.sqlite")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(database + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	next := mount(t, root, map[string]any{"recovery": "report"})
	t.Cleanup(func() { _ = next.root.DisposeAll() })
	if _, err := next.persistence.Stat(bg, "selected"); HarnessCode(err) != "SESSION_STORAGE_MISSING" {
		t.Fatalf("orphan stat: %v", err)
	}
	if _, err := next.persistence.List(bg); HarnessCode(err) != "SESSION_STORAGE_MISSING" {
		t.Fatalf("orphan list: %v", err)
	}
}

func TestRoutingRejectsACompetingPublicationWithADifferentIdentity(t *testing.T) {
	root := t.TempDir()
	m := routingFixture(t, root)
	t.Cleanup(func() { _ = m.root.DisposeAll() })
	writer, err := m.persistence.Create(bg, persistencetest.Meta("selected", "/work"), nil)
	must(t, err)
	must(t, writer.Append(bg, persistencetest.OneTurnLog(t)))
	must(t, writer.Close())
	marker := filepath.Join(root, ".segments", markerName("selected"))
	// A record that names a different database is an identity refusal.
	must(t, os.WriteFile(marker, []byte(`{"id":"selected","database":"/wrong"}`+"\n"), 0o600))
	if _, err := m.persistence.Stat(bg, "selected"); HarnessCode(err) != "SESSION_STORAGE_IDENTITY" {
		t.Fatalf("identity: %v", err)
	}
	// An unparsable record is corruption, not identity.
	must(t, os.WriteFile(marker, []byte("invalid"), 0o600))
	_, err = m.persistence.Stat(bg, "selected")
	if err == nil || !strings.Contains(err.Error(), "routing record is invalid") {
		t.Fatalf("parse: %v", err)
	}
	// DSH raises a HarnessError with SESSION_STORAGE_CORRUPT here.
	if HarnessCode(err) != "SESSION_STORAGE_CORRUPT" {
		t.Fatalf("parse error code: %v", err)
	}
}

func TestRoutingPublishesOnceAndIsIdempotent(t *testing.T) {
	root := t.TempDir()
	m := routingFixture(t, root)
	t.Cleanup(func() { _ = m.root.DisposeAll() })
	header := persistencetest.Meta("once", "/work")
	handle, err := m.persistence.Create(bg, header, nil)
	must(t, err)
	must(t, handle.Append(bg, persistencetest.OneTurnLog(t)))
	must(t, handle.Close())
	marker := filepath.Join(root, ".segments", markerName("once"))
	first, err := os.ReadFile(marker)
	must(t, err)
	// A later append republishes nothing: the record keeps its bytes.
	reopened, err := m.persistence.Open(bg, "once", sessionpersistence.AccessWrite)
	must(t, err)
	must(t, reopened.Append(bg, persistencetest.SecondTurn(t)))
	must(t, reopened.Close())
	again, err := os.ReadFile(marker)
	must(t, err)
	if string(first) != string(again) {
		t.Fatalf("routing record changed: %q -> %q", first, again)
	}
	var id session.SessionID = "once"
	snapshot, err := m.persistence.Stat(bg, id)
	must(t, err)
	if snapshot == nil || snapshot.EventCount == nil || *snapshot.EventCount != 8 {
		t.Fatalf("snapshot %+v", snapshot)
	}
}
