// Port of DSH session-persistence-sqlite/tests/recovery-regressions.spec.ts
// (the cases that run without vitest clock/module mocks): a lock is reported as
// locked and never replaces the database, an automatically rolled-back append
// stays retryable, a COMMIT that ends the transaction before reporting failure
// keeps the unknown-outcome classification, and a damaged database moves its
// routing records aside so listing works again.

package sessionpersistencesqlite

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

func TestRecoveryReportsALockAsLockedAndKeepsTheDatabase(t *testing.T) {
	store := newRawStore(t, t.TempDir(), nil)
	// A live writer holds BEGIN IMMEDIATE on the same file.
	blocker, err := sql.Open("sqlite", "file:"+store.Path)
	must(t, err)
	defer blocker.Close()
	blocker.SetMaxOpenConns(1)
	if _, err := blocker.Exec("BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	failure := store.Start()
	if HarnessCode(failure) != "SESSION_STORAGE_LOCKED" {
		t.Fatalf("start under a lock: %v", failure)
	}
	var corruption *sessionpersistence.SessionPersistenceCorruptionError
	if errors.As(failure, &corruption) {
		t.Fatalf("a lock was reported as corruption: %v", failure)
	}
	// Nothing was moved aside: a lock is a live writer, not damage.
	entries, err := os.ReadDir(filepath.Dir(store.Path))
	must(t, err)
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".unreadable-") {
			t.Fatalf("locked database moved aside: %s", entry.Name())
		}
	}
	if _, err := blocker.Exec("ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	// The same store retries successfully once the writer releases.
	must(t, store.Start())
	writer, err := store.Create(bg, persistencetest.Meta("retry", ""), nil)
	must(t, err)
	must(t, writer.Flush(bg))
	must(t, writer.Close())
	// A start() failure never poisons close.
	must(t, store.Close())
}

func TestRecoveryKeepsAnAppendRetryableAfterAnAutomaticRollback(t *testing.T) {
	store := newRawStore(t, t.TempDir(), nil)
	writer, err := store.Create(bg, persistencetest.Meta("source", ""), nil)
	must(t, err)
	must(t, writer.Flush(bg))
	trigger(t, store, "CREATE TRIGGER auto_rollback BEFORE INSERT ON events BEGIN SELECT RAISE(ROLLBACK, 'automatic rollback'); END")
	event := persistencetest.Events(t, `{"type":"turn/start","seq":0,"time":0,"data":{"turn":1}}`)
	err = writer.Append(bg, event)
	if err == nil || !strings.Contains(err.Error(), "automatic rollback") {
		t.Fatalf("append: %v", err)
	}
	snapshot, err := store.Stat(bg, "source")
	must(t, err)
	if snapshot == nil || snapshot.EventCount == nil || *snapshot.EventCount != 0 {
		t.Fatalf("stat after the rollback: %+v", snapshot)
	}
	trigger(t, store, "DROP TRIGGER auto_rollback")
	must(t, writer.Append(bg, event))
	read, err := writer.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if len(read.Events) != 1 || read.Events[0].Seq != 0 {
		t.Fatalf("retried history %d", len(read.Events))
	}
	must(t, writer.Close())
}

func TestRecoveryRetainsUnknownOutcomeWhenCommitEndedTheTransaction(t *testing.T) {
	store := newRawStore(t, t.TempDir(), nil)
	writer, err := store.Create(bg, persistencetest.Meta("commit-ended", ""), nil)
	must(t, err)
	must(t, writer.Flush(bg))
	// Fail only the appended group's COMMIT: a derived-table rebuild on the
	// shared connection may commit in the background, and its outcome is not
	// what this case exercises.
	inGroup := false
	setExecSeams(func(query string) error {
		if query == "SAVEPOINT batch" {
			inGroup = true
		}
		return nil
	}, func(query string) error {
		if query != "COMMIT" {
			return nil
		}
		fail := inGroup
		inGroup = false
		if fail {
			return errors.New("commit outcome unavailable")
		}
		return nil
	})
	t.Cleanup(func() { setExecSeams(nil, nil) })
	err = writer.Append(bg, persistencetest.Events(t, `{"type":"turn/start","seq":0,"time":0,"data":{"turn":1}}`))
	if HarnessCode(err) != "SESSION_STORAGE_UNKNOWN" {
		t.Fatalf("append: %v", err)
	}
	if _, err := store.Stat(bg, "commit-ended"); HarnessCode(err) != "SESSION_STORAGE_UNKNOWN" {
		t.Fatalf("stat: %v", err)
	}
	// The rows did commit before the failure: the unknown outcome is not a loss.
	if count := eventCount(t, store); count != 1 {
		t.Fatalf("event count %d, want 1", count)
	}
	must(t, writer.Close())
}

func TestRecoveryMovesRoutingRecordsWithADamagedDatabase(t *testing.T) {
	root := t.TempDir()
	m := mount(t, root, nil)
	writer, err := m.persistence.Create(bg, persistencetest.Meta("routed", "/work"), nil)
	must(t, err)
	must(t, writer.Append(bg, persistencetest.Events(t, `{"type":"turn/start","seq":0,"time":0,"data":{"turn":1}}`)))
	must(t, writer.Close())
	segments := filepath.Join(root, ".segments")
	records, err := os.ReadDir(segments)
	must(t, err)
	found := false
	for _, record := range records {
		if strings.HasSuffix(record.Name(), ".json") {
			found = true
		}
	}
	if !found {
		t.Fatal("no routing record published")
	}
	must(t, m.root.DisposeAll())
	// Damage the database as an interrupted write or failing disk does.
	must(t, os.WriteFile(filepath.Join(segments, "sessions.sqlite"), []byte("not a SQLite database"), 0o600))

	second := mount(t, root, map[string]any{"recovery": "replace"})
	t.Cleanup(func() { _ = second.root.DisposeAll() })
	list, err := second.persistence.List(bg)
	must(t, err)
	if len(list) != 0 {
		t.Fatalf("recovered store listed %d sessions", len(list))
	}
	records, err = os.ReadDir(segments)
	must(t, err)
	for _, record := range records {
		if strings.HasSuffix(record.Name(), ".json") {
			t.Fatalf("routing record left behind: %s", record.Name())
		}
	}
	var moved int
	for _, record := range records {
		if strings.Contains(record.Name(), ".unreadable-") {
			moved++
		}
	}
	if moved == 0 {
		t.Fatal("damaged database was not moved aside")
	}
}
