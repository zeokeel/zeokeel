// Port of the remaining feasible cases of DSH
// session-persistence-sqlite/tests/cold.spec.ts: the idle-period config, a
// held remote reader that must not promote an archive, a refused eviction that
// keeps the inline payload, an archive preserved when the stored envelope
// changed, a writer-held Session that is not evicted, compaction keeping the
// archive, candidate paging past one batch, the default 30-day window with its
// warning log, and compaction on an unopened store.

package sessionpersistencesqlite

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// seedColdSession writes one Session with count events.
func seedColdSession(t *testing.T, store *SqliteStore, id session.SessionID, count int) []session.SessionEvent {
	t.Helper()
	writer, err := store.Create(bg, persistencetest.Meta(string(id), ""), nil)
	must(t, err)
	events := coldBatch(t, count)
	must(t, writer.Append(bg, events))
	must(t, writer.Flush(bg))
	must(t, writer.Close())
	return events
}

func coldLocators(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	must(t, err)
	defer func() { _ = db.Close() }()
	var locators int
	must(t, db.QueryRow("SELECT COUNT(*) FROM cold_segments").Scan(&locators))
	return locators
}

func waitForColdLocators(t *testing.T, path string, want int) {
	t.Helper()
	deadline := time.Now().Add(coldCaseTimeout)
	for time.Now().Before(deadline) {
		if coldLocators(t, path) == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("cold locators %d, want %d", coldLocators(t, path), want)
}

func TestColdConfigIdlePeriod(t *testing.T) {
	config, err := schemastery.Parse[Config](ConfigSchema, map[string]any{"root": "/unused"})
	must(t, err)
	if config.ColdAfterDays == nil || *config.ColdAfterDays != 30 {
		t.Fatalf("default idle period %v", config.ColdAfterDays)
	}
	for _, days := range []int{0, 7} {
		config, err := schemastery.Parse[Config](ConfigSchema, map[string]any{"root": "/unused", "coldAfterDays": days})
		must(t, err)
		if *config.ColdAfterDays != days {
			t.Fatalf("idle period %d read back as %d", days, *config.ColdAfterDays)
		}
	}
	if _, err := schemastery.Parse[Config](ConfigSchema, map[string]any{"root": "/unused", "coldAfterDays": -1}); err == nil {
		t.Fatal("a negative idle period was accepted")
	}
}

func TestColdHeldRemoteReaderDoesNotPromote(t *testing.T) {
	root := t.TempDir()
	seed := newRawStore(t, root, nil)
	events := seedColdSession(t, seed, "held", 3)
	held, err := seed.Open(bg, "held", sessionpersistence.AccessRead, nil)
	must(t, err)
	defer func() { _ = held.Close() }()
	heldRead, err := held.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if !persistencetest.EqualEvents(heldRead.Events, events) {
		t.Fatal("the held reader lost events")
	}

	other := newRawStore(t, root, nil)
	archiveIdle(t, other, 0)
	waitForArchive(t, other)
	waitForLocator(t, other)
	// The previously opened reader keeps reading the same events.
	again, err := held.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if !persistencetest.EqualEvents(again.Events, events) {
		t.Fatal("the held reader changed after archiving")
	}
	if coldLocators(t, other.Path) != 1 {
		t.Fatal("the held reader promoted the archive")
	}
	// Two fresh stores restore the archive concurrently; the locator is spent.
	first := newRawStore(t, root, nil)
	second := newRawStore(t, root, nil)
	readers := make([]*SqliteSessionHandle, 2)
	for index, store := range []*SqliteStore{first, second} {
		readers[index], err = store.Open(bg, "held", sessionpersistence.AccessRead, nil)
		must(t, err)
	}
	for _, reader := range readers {
		read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
		must(t, err)
		if !persistencetest.EqualEvents(read.Events, events) {
			t.Fatal("a restoring reader lost events")
		}
		must(t, reader.Close())
	}
	if locators := coldLocators(t, first.Path); locators != 0 {
		t.Fatalf("the locator survived both restores: %d", locators)
	}
}

func TestColdRefusedEvictionKeepsInlinePayload(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	events := seedColdSession(t, store, "refused", 3)
	reported := make(chan error, 4)
	store.opts.ReportArchive = func(err error) { reported <- err }
	db, err := sql.Open("sqlite", store.Path)
	must(t, err)
	_, err = db.Exec(`CREATE TRIGGER refuse_archive BEFORE UPDATE ON events WHEN NEW.codec = 254
		BEGIN SELECT RAISE(ABORT, 'fixture refused eviction'); END`)
	must(t, err)
	must(t, db.Close())

	archiveIdle(t, store, 0)
	select {
	case <-reported:
	case <-time.After(coldCaseTimeout):
		t.Fatal("the refused eviction was not reported")
	}
	if locators := coldLocators(t, store.Path); locators != 0 {
		t.Fatalf("cold locators %d", locators)
	}
	if names := archiveFiles(t, store.archiveDir); len(names) != 0 {
		t.Fatalf("archive files %v", names)
	}
	reader, err := store.Open(bg, "refused", sessionpersistence.AccessRead, nil)
	must(t, err)
	defer reader.Close()
	read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if !persistencetest.EqualEvents(read.Events, events) {
		t.Fatal("the inline payload was lost")
	}
}

func TestColdArchivePreservedWhenEnvelopeChanged(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	seedColdSession(t, store, "changed", 3)
	archiveIdle(t, store, 0)
	archivePath := waitForArchive(t, store)
	waitForLocator(t, store)
	archiveBytes, err := os.ReadFile(archivePath)
	must(t, err)
	db, err := sql.Open("sqlite", store.Path)
	must(t, err)
	_, err = db.Exec(`DROP TRIGGER events_no_update`)
	must(t, err)
	_, err = db.Exec(`UPDATE events SET time = time + 1`)
	must(t, err)
	must(t, db.Close())

	handle, err := store.Open(bg, "changed", sessionpersistence.AccessRead, nil)
	if err == nil {
		_, err = handle.Read(bg, 0, sessionpersistence.ReadAll)
		_ = handle.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "Cold Segment is incomplete") {
		t.Fatalf("changed envelope read: %v", err)
	}
	if locators := coldLocators(t, store.Path); locators != 1 {
		t.Fatalf("locator count %d", locators)
	}
	if names := archiveFiles(t, store.archiveDir); len(names) != 1 {
		t.Fatalf("archive files %v", names)
	}
	if after, _ := os.ReadFile(archivePath); string(after) != string(archiveBytes) {
		t.Fatal("the archive was rewritten")
	}
}

func TestColdDoesNotEvictAWriterHeldSession(t *testing.T) {
	root := t.TempDir()
	writerStore := newRawStore(t, root, nil)
	writer, err := writerStore.Create(bg, persistencetest.Meta("held-writer", ""), nil)
	must(t, err)
	events := coldBatch(t, 3)
	must(t, writer.Append(bg, events))

	other := newRawStore(t, root, nil)
	archiveIdle(t, other, 0)
	// The archiver may stage the history before it takes the write lease; the
	// settled state is what matters: no locator and no archive file. A fixed
	// wait cannot express "settled": staging is a wall-clock window (the history
	// is compressed into a .tmp, the lease probe runs, the refused archive is
	// removed), and under -race that window stretches past any budget small
	// enough to keep the case fast. Poll the settled state instead, bounded, and
	// report what is still there when the bound expires.
	waitForRefusedArchive(t, other, scaledWallClock(5*time.Second))
	must(t, writer.Flush(bg))
	must(t, writer.Close())
	archiveIdle(t, other, 0)
	waitForLocator(t, other)
}

func TestColdCompactionKeepsTheArchive(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	events := seedColdSession(t, store, "compacted", 3)
	archiveIdle(t, store, 0)
	archivePath := waitForArchive(t, store)
	waitForLocator(t, store)
	archiveBytes, err := os.ReadFile(archivePath)
	must(t, err)
	result, err := store.CompactStorage()
	must(t, err)
	if result.AfterBytes < 0 {
		t.Fatalf("compaction result %+v", result)
	}
	if after, _ := os.ReadFile(archivePath); string(after) != string(archiveBytes) {
		t.Fatal("compaction rewrote the archive")
	}
	if locators := coldLocators(t, store.Path); locators != 1 {
		t.Fatalf("locator count %d", locators)
	}
	reader, err := store.Open(bg, "compacted", sessionpersistence.AccessRead, nil)
	must(t, err)
	defer reader.Close()
	read, err := reader.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if !persistencetest.EqualEvents(read.Events, events) {
		t.Fatal("the archive did not restore after compaction")
	}
}

func TestColdCompactionRefusedUnderWriteLock(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	seedColdSession(t, store, "locked", 2)
	blocker, err := sql.Open("sqlite", store.Path)
	must(t, err)
	defer func() { _ = blocker.Close() }()
	blocker.SetMaxOpenConns(1)
	_, err = blocker.Exec(`BEGIN IMMEDIATE`)
	must(t, err)
	if _, err := store.CompactStorage(); err == nil {
		t.Fatal("compaction succeeded while another connection held the write lock")
	}
	_, err = blocker.Exec(`ROLLBACK`)
	must(t, err)
}

func TestColdCompactionDoesNotCreateADatabase(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	if _, err := store.CompactStorage(); err == nil {
		t.Fatal("an unopened store compacted its database")
	}
	if _, err := os.Stat(store.Path); !os.IsNotExist(err) {
		t.Fatalf("compaction created %s", store.Path)
	}
}

func TestColdPagesMoreThanOneCandidateBatch(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	const sessions = archiveBatch + 8
	for index := 0; index < sessions; index++ {
		seedColdSession(t, store, session.SessionID("paged-"+itoa(index)), 1)
	}
	archiveIdle(t, store, 0)
	waitForColdLocators(t, store.Path, sessions)
	if names := archiveFiles(t, store.archiveDir); len(names) != sessions {
		t.Fatalf("archive files %d", len(names))
	}
	db, err := sql.Open("sqlite", store.Path)
	must(t, err)
	defer func() { _ = db.Close() }()
	var inline int
	must(t, db.QueryRow("SELECT COUNT(*) FROM events WHERE codec != 254").Scan(&inline))
	if inline != 0 {
		t.Fatalf("%d inline rows survived paging", inline)
	}
}

func TestColdDefaultThirtyDaysAndWarningLog(t *testing.T) {
	root := t.TempDir()
	var collected warningLog
	logger := testLogger{t, collected.add}
	persistence, err := NewSqliteSessionPersistence(Config{Root: root}, nopJsonl{}, logger)
	must(t, err)
	old := time.Now().Add(-31 * 24 * time.Hour).UnixMilli()
	meta := persistencetest.Meta("old", "")
	meta.CreatedAt = old
	writer, err := persistence.Create(bg, meta, nil)
	must(t, err)
	stale := coldBatch(t, 2)
	for index := range stale {
		stale[index].Time = old
	}
	must(t, writer.Append(bg, stale))
	must(t, writer.Flush(bg))
	must(t, writer.Close())
	db, err := sql.Open("sqlite", filepath.Join(root, ".segments", "sessions.sqlite"))
	must(t, err)
	_, err = db.Exec(`UPDATE sessions SET last_opened_at = ?`, old)
	must(t, err)
	must(t, db.Close())
	// A restart starts the archiver with the default 30-day window.
	restarted, err := NewSqliteSessionPersistence(Config{Root: root}, nopJsonl{}, logger)
	must(t, err)
	must(t, restarted.Start())
	deadline := time.Now().Add(coldCaseTimeout)
	path := filepath.Join(root, ".segments", "sessions.sqlite")
	for time.Now().Before(deadline) {
		if coldLocators(t, path) == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if locators := coldLocators(t, path); locators != 1 {
		t.Fatalf("the default window did not archive: %d", locators)
	}
	for _, warning := range collected.snapshot() {
		if strings.Contains(warning, "SQLite Session archive maintenance failed") {
			t.Fatalf("unexpected failure warning %q", warning)
		}
	}
}

func mustJSONObject(t *testing.T, text string) *sf.Object {
	t.Helper()
	value, err := sf.ParseJSON([]byte(text))
	must(t, err)
	object, ok := sf.AsObject(value)
	if !ok {
		t.Fatalf("not an object: %s", text)
	}
	return object
}

func TestColdArchiveFailureIsReportedAsAWarning(t *testing.T) {
	root := t.TempDir()
	old := time.Now().Add(-31 * 24 * time.Hour).UnixMilli()
	var collected warningLog
	logger := testLogger{t, collected.add}
	persistence, err := NewSqliteSessionPersistence(Config{Root: root}, nopJsonl{}, logger)
	must(t, err)
	meta := persistencetest.Meta("warned", "")
	meta.CreatedAt = old
	writer, err := persistence.Create(bg, meta, nil)
	must(t, err)
	must(t, writer.Append(bg, coldBatch(t, 2)))
	must(t, writer.Flush(bg))
	must(t, writer.Close())
	db, err := sql.Open("sqlite", filepath.Join(root, ".segments", "sessions.sqlite"))
	must(t, err)
	_, err = db.Exec(`UPDATE sessions SET last_opened_at = ?`, old)
	must(t, err)
	_, err = db.Exec(`CREATE TRIGGER refuse_archive BEFORE UPDATE ON events WHEN NEW.codec = 254
		BEGIN SELECT RAISE(ABORT, 'fixture refused eviction'); END`)
	must(t, err)
	must(t, db.Close())
	restarted, err := NewSqliteSessionPersistence(Config{Root: root}, nopJsonl{}, logger)
	must(t, err)
	must(t, restarted.Start())
	deadline := time.Now().Add(coldCaseTimeout)
	for time.Now().Before(deadline) {
		found := false
		for _, warning := range collected.snapshot() {
			if strings.Contains(warning, "SQLite Session archive maintenance failed") {
				found = true
			}
		}
		if found {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no archive failure warning in %v", collected.snapshot())
}

// warningLog collects warnings from the archiver goroutine.
type warningLog struct {
	mu      sync.Mutex
	entries []string
}

func (w *warningLog) add(message string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.entries = append(w.entries, message)
}

func (w *warningLog) snapshot() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.entries...)
}
