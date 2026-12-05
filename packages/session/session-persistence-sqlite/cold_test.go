// Port of the core cases of DSH
// session-persistence-sqlite/tests/cold.spec.ts: one whole-Session archive is
// written for an idle Session, SQLite keeps only the locator with codec-254
// rows, a fresh storage instance restores the archive on its first read, a
// young Session is skipped, and a damaged archive is refused without losing the
// locator or the damaged file.
//
// DSH reaches the archiver through config timers and fs mocks; the Go peer
// drives scheduleArchive directly with an explicit age and then reopens the
// store, which is the same contract with a deterministic trigger.

package sessionpersistencesqlite

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

// coldCaseTimeout bounds the asynchronous archiver.
const coldCaseTimeout = 10 * time.Second

// coldBatch builds count contiguous events from seq 0.
func coldBatch(t *testing.T, count int) []session.SessionEvent {
	t.Helper()
	out := make([]session.SessionEvent, count)
	for seq := 0; seq < count; seq++ {
		out[seq] = groupEvent(t, seq)
	}
	return out
}

// archiveFiles lists the archive directory's files.
func archiveFiles(t *testing.T, directory string) []string {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if os.IsNotExist(err) {
		return nil
	}
	must(t, err)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// waitForArchive waits until the archiver published one archive.
func waitForArchive(t *testing.T, store *SqliteStore) string {
	t.Helper()
	deadline := time.Now().Add(coldCaseTimeout)
	for time.Now().Before(deadline) {
		for _, name := range archiveFiles(t, store.archiveDir) {
			if strings.HasSuffix(name, ".jsonl.zst") {
				return filepath.Join(store.archiveDir, name)
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no cold archive appeared in %s", store.archiveDir)
	return ""
}

// waitForLocator waits until the archiver committed one cold locator.
func waitForLocator(t *testing.T, store *SqliteStore) {
	t.Helper()
	db, err := sql.Open("sqlite", store.Path)
	must(t, err)
	defer func() { _ = db.Close() }()
	deadline := time.Now().Add(coldCaseTimeout)
	for time.Now().Before(deadline) {
		var locators int
		if err := db.QueryRow("SELECT COUNT(*) FROM cold_segments").Scan(&locators); err == nil && locators == 1 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no cold locator was committed")
}

// waitForRefusedArchive waits, bounded, until a refused archiver pass has
// settled: the Session is writer-held, so nothing may be published (no locator)
// and the staged archive must be removed. Unlike a fixed sleep it returns as
// soon as the state is exact, and when the bound expires it reports what is
// still there, which is the difference between "still staging" and "evicted".
func waitForRefusedArchive(t *testing.T, store *SqliteStore, budget time.Duration) {
	t.Helper()
	// The probe is a second connection, so it can land inside the archiver's own
	// transaction: a busy reply is "not settled yet", not a verdict.
	db, err := sql.Open("sqlite", store.Path)
	must(t, err)
	defer func() { _ = db.Close() }()
	locatorProbe := func() (int, error) {
		var locators int
		err := db.QueryRow("SELECT COUNT(*) FROM cold_segments").Scan(&locators)
		return locators, err
	}
	deadline := time.Now().Add(budget)
	for {
		names := archiveFiles(t, store.archiveDir)
		locators, probeErr := locatorProbe()
		if len(names) == 0 && probeErr == nil && locators == 0 {
			return
		}
		if !time.Now().Before(deadline) {
			if probeErr != nil {
				t.Fatalf("the archiver did not settle on a writer-held Session within %v: archive files %v (the locator probe kept failing: %v; want no files and 0 locators)", budget, names, probeErr)
			}
			t.Fatalf("the archiver did not settle on a writer-held Session within %v: %d locators, archive files %v (want 0 locators and no files: the Session must not be evicted and the refused archive must be cleaned up)", budget, locators, names)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// archiveIdle runs one archiver pass over Sessions idle for age.
func archiveIdle(t *testing.T, store *SqliteStore, age time.Duration) {
	t.Helper()
	db, err := store.database()
	must(t, err)
	store.scheduleArchive(db, age)
}

// coldSessionEvents reads one Session's stored event types and sequence.
func coldSessionEvents(t *testing.T, store *SqliteStore, id session.SessionID) []string {
	t.Helper()
	handle, err := store.Open(bg, id, sessionpersistence.AccessRead, nil)
	must(t, err)
	defer func() { _ = handle.Close() }()
	result, err := handle.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	types := make([]string, len(result.Events))
	for index, event := range result.Events {
		types[index] = event.Type
	}
	return types
}

// TestColdArchiveRestoresAcrossRestart pins DSH's "stores one complete archive
// and rehydrates on a read open after restart": the archive keeps the whole
// history, SQLite keeps only the locator with codec-254 rows, and a fresh store
// restores it on read.
func TestColdArchiveRestoresAcrossRestart(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	writer, err := store.Create(bg, persistencetest.Meta("cold", ""), nil)
	must(t, err)
	events := coldBatch(t, 5)
	must(t, writer.Append(bg, events))
	must(t, writer.Flush(bg))
	must(t, writer.Close())

	archiveIdle(t, store, 0)
	archivePath := waitForArchive(t, store)
	waitForLocator(t, store)
	info, err := os.Stat(archivePath)
	must(t, err)
	if info.Size() == 0 {
		t.Fatalf("archive %s is empty", archivePath)
	}
	// The locator is recorded and every stored payload moved to the cold codec.
	db, err := sql.Open("sqlite", store.Path)
	must(t, err)
	var archives int
	must(t, db.QueryRow("SELECT COUNT(*) FROM cold_segments").Scan(&archives))
	if archives != 1 {
		t.Fatalf("cold_segments rows %d, want 1", archives)
	}
	var wrongCodec int
	must(t, db.QueryRow("SELECT COUNT(*) FROM events WHERE codec != 254").Scan(&wrongCodec))
	if wrongCodec != 0 {
		t.Fatalf("%d inline payload rows survived the eviction", wrongCodec)
	}
	_ = db.Close()
	must(t, store.Close())

	// A fresh store sees only the locator and restores the archive on read.
	fresh := newRawStore(t, root, nil)
	if got := coldSessionEvents(t, fresh, "cold"); strings.Join(got, ",") != "turn/start,turn/end,turn/start,turn/end,turn/start" {
		t.Fatalf("restored events %v", got)
	}
	must(t, fresh.Close())
}

// TestColdArchiveSkipsYoungSessions pins DSH's "skips young Sessions": an age
// newer than the Session's last activity leaves it inline.
func TestColdArchiveSkipsYoungSessions(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	now := time.Now().UnixMilli()
	writer, err := store.Create(bg, session.SessionHeader{Version: session.SessionFormatVersion, ID: "young", CreatedAt: now}, nil)
	must(t, err)
	young := coldBatch(t, 2)
	for index := range young {
		young[index].Time = now
	}
	must(t, writer.Append(bg, young))
	must(t, writer.Flush(bg))
	must(t, writer.Close())

	archiveIdle(t, store, 30*24*time.Hour)
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if names := archiveFiles(t, store.archiveDir); len(names) > 0 {
			t.Fatalf("young Session was archived: %v", names)
		}
		time.Sleep(5 * time.Millisecond)
	}
	db, err := sql.Open("sqlite", store.Path)
	must(t, err)
	defer func() { _ = db.Close() }()
	var codec int
	must(t, db.QueryRow("SELECT codec FROM events LIMIT 1").Scan(&codec))
	if codec == EventCodecCold {
		t.Fatalf("young Session payload was evicted")
	}
	must(t, store.Close())
}

// TestColdArchiveRefusesADamagedArchive pins DSH's "refuses a damaged cold
// archive and preserves the locator and the damaged file".
func TestColdArchiveRefusesADamagedArchive(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	writer, err := store.Create(bg, persistencetest.Meta("damaged", ""), nil)
	must(t, err)
	must(t, writer.Append(bg, coldBatch(t, 3)))
	must(t, writer.Flush(bg))
	must(t, writer.Close())

	archiveIdle(t, store, 0)
	archivePath := waitForArchive(t, store)
	waitForLocator(t, store)
	must(t, store.Close())
	damaged := []byte("not a zstd archive")
	must(t, os.WriteFile(archivePath, damaged, 0o600))

	fresh := newRawStore(t, root, nil)
	handle, err := fresh.Open(bg, "damaged", sessionpersistence.AccessRead, nil)
	if err == nil {
		_, err = handle.Read(bg, 0, sessionpersistence.ReadAll)
		_ = handle.Close()
	}
	if err == nil {
		t.Fatal("a damaged cold archive was restored")
	}
	var corruption *sessionpersistence.SessionPersistenceCorruptionError
	var unsupported *sessionpersistence.SessionFormatUnsupportedError
	if !errors.As(err, &corruption) && !errors.As(err, &unsupported) {
		t.Fatalf("damaged archive error %v (%T)", err, err)
	}
	// Neither the locator nor the damaged file is discarded.
	after, readErr := os.ReadFile(archivePath)
	must(t, readErr)
	if string(after) != string(damaged) {
		t.Fatalf("damaged archive was rewritten")
	}
	db, dbErr := sql.Open("sqlite", fresh.Path)
	must(t, dbErr)
	var archives int
	must(t, db.QueryRow("SELECT COUNT(*) FROM cold_segments").Scan(&archives))
	if archives != 1 {
		t.Fatalf("cold_segments rows %d, want the locator retained", archives)
	}
	_ = db.Close()
	must(t, fresh.Close())
}
