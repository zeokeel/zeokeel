// Port of the remaining cold-tier cases of DSH
// session-persistence-sqlite/tests/cold.spec.ts: the archive byte cap and a
// short stream, a publication failure that leaves no staging file, the strict
// refusals of a malformed archive log, a candidate scan failure, writes
// buffered behind an accepted compaction, disposal joining that compaction, the
// warm lease timeout and a non-contention lease error, SQLITE_BUSY during the
// warm commit, a failing archive removal, and the held-reader fallbacks for a
// missing locator and a damaged archive.
//
// DSH reaches these through vitest spies (Date.now, SessionWriteLease.acquire,
// node:fs/promises, SqliteStore.prototype, vacuumStorage); the Go peer uses the
// package's test seams (setArchiveRemoveSeam, setCompactionSeam) and real
// cross-process faults (a held lease, a held write lock, an unwritable lock
// path), which is the same contract with a deterministic trigger.

package sessionpersistencesqlite

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

// rawArchive writes one archive file from raw JSONL text and returns its
// locator, as DSH's `writeRawArchive` helper does.
func rawArchive(t *testing.T, directory, text string) coldArchive {
	t.Helper()
	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderCRC(true))
	must(t, err)
	compressed := encoder.EncodeAll([]byte(text), nil)
	must(t, encoder.Close())
	archive := randomUUID()
	must(t, os.WriteFile(filepath.Join(directory, archive+".jsonl.zst"), compressed, 0o600))
	sum := sha256.Sum256(compressed)
	return coldArchive{Archive: archive, SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(compressed))}
}

// TestColdShortStreamIsNotArchived pins DSH's "short stream (< eventCount)
// returns undefined".
func TestColdShortStreamIsNotArchived(t *testing.T) {
	directory := t.TempDir()
	header := persistencetest.Meta("idle", "")
	archive, err := archiveSession(bg, directory, header, 0, func(func(session.SessionEvent) error) error {
		return nil
	}, 1)
	must(t, err)
	if archive != nil {
		t.Fatalf("a short stream produced %+v", archive)
	}
	if files := archiveFiles(t, directory); len(files) != 0 {
		t.Fatalf("a short stream wrote %v", files)
	}
}

// TestColdOversizedStreamIsNotArchived pins DSH's "oversized stream (> 256 MiB)
// returns undefined without writing files".
func TestColdOversizedStreamIsNotArchived(t *testing.T) {
	directory := t.TempDir()
	header := persistencetest.Meta("idle", "")
	megabyte := strings.Repeat("x", 1024*1024)
	event := persistencetest.Events(t, `{"type":"user/message","surfaceOp":"append","seq":0,"time":1,"data":{"id":"user-0","role":"user","content":[{"type":"text","text":"`+megabyte+`"}],"source":{"kind":"user"}}}`)[0]
	archive, err := archiveSession(bg, directory, header, 0, func(yield func(session.SessionEvent) error) error {
		for index := 0; index < 257; index++ {
			if err := yield(event); err != nil {
				return err
			}
		}
		return nil
	}, 257)
	must(t, err)
	if archive != nil {
		t.Fatalf("an oversized stream produced %+v", archive)
	}
	if files := archiveFiles(t, directory); len(files) != 0 {
		t.Fatalf("an oversized stream wrote %v", files)
	}
}

// TestColdPublishFailureLeavesNoStagingFile pins DSH's "post-publish error
// cleanup": a refused publication fails the archive and leaves no staging file.
func TestColdPublishFailureLeavesNoStagingFile(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "not-a-directory")
	must(t, os.WriteFile(directory, []byte("occupied"), 0o600))
	header := persistencetest.Meta("idle", "")
	event := persistencetest.Events(t, schemaEvent(0))[0]
	_, err := archiveSession(bg, directory, header, 0, func(yield func(session.SessionEvent) error) error {
		return yield(event)
	}, 1)
	if err == nil {
		t.Fatal("an archive published into a file path")
	}
	if entries, readErr := os.ReadDir(filepath.Dir(directory)); readErr == nil {
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".tmp") {
				t.Fatalf("a staging file survived: %s", entry.Name())
			}
		}
	}
}

// TestColdReadArchiveRefusesMalformedLogs pins DSH's "strict readArchive
// refusals: incomplete log, future format version, retired row, unknown event,
// invalid V4 marker".
func TestColdReadArchiveRefusesMalformedLogs(t *testing.T) {
	directory := t.TempDir()
	header := `{"version":4,"id":"idle","createdAt":0,"isSeeded":false,"delegationDepth":0}`
	cases := []struct {
		name        string
		text        string
		unsupported bool
		contains    string
	}{
		{"no newline", header, false, "not a complete JSONL log"},
		{"empty", "", false, "not a complete JSONL log"},
		{"future version", `{"version":99,"id":"idle","createdAt":0,"isSeeded":false,"delegationDepth":0}` + "\n", true, ""},
		{"retired row", header + "\n" + `{"type":"tool/code-dispatch","seq":0,"time":1,"data":{}}` + "\n", true, ""},
		{"bad envelope", header + "\n" + `{"bad":true}` + "\n", false, ""},
		{"unknown required", header + "\n" + `{"type":"future/required","seq":0,"time":1,"data":{}}` + "\n", true, ""},
		{"unseeded inheritance", header + "\n" + `{"type":"session/end-seed","seq":0,"time":1,"data":{"inherited":true}}` + "\n", false, "unseeded"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			locator := rawArchive(t, directory, test.text)
			_, err := readArchive(bg, directory, locator)
			if err == nil {
				t.Fatalf("%s was accepted", test.name)
			}
			var unsupported *sessionpersistence.SessionFormatUnsupportedError
			if test.unsupported && !errors.As(err, &unsupported) {
				t.Fatalf("%s: %v", test.name, err)
			}
			if !test.unsupported && errors.As(err, &unsupported) {
				t.Fatalf("%s: %v", test.name, err)
			}
			if test.contains != "" && !strings.Contains(err.Error(), test.contains) {
				t.Fatalf("%s: %v", test.name, err)
			}
		})
	}
}

// TestColdCandidateScanFailureIsReported pins DSH's "reports candidate scan
// failures": a store whose candidate query fails reports it instead of
// archiving.
func TestColdCandidateScanFailureIsReported(t *testing.T) {
	root := t.TempDir()
	reported := make(chan error, 4)
	store := newRawStore(t, root, func(options *SqliteStoreOptions) {
		options.ReportArchive = func(err error) { reported <- err }
	})
	seedColdSession(t, store, "idle", 1)
	db, err := store.database()
	must(t, err)
	_, err = db.exec("DROP TRIGGER events_no_update")
	must(t, err)
	_, err = db.exec("DROP TABLE cold_segments")
	must(t, err)
	archiveIdle(t, store, 0)
	select {
	case failure := <-reported:
		if !strings.Contains(failure.Error(), "cold_segments") {
			t.Fatalf("reported failure %v", failure)
		}
	case <-time.After(coldCaseTimeout):
		t.Fatal("the candidate scan failure was not reported")
	}
}

// TestColdCompactionHoldsWritesUntilItCompletes pins DSH's "leaves writes
// buffered until compaction completes, then commits them".
func TestColdCompactionHoldsWritesUntilItCompletes(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	writer, err := store.Create(bg, persistencetest.Meta("compacting", ""), nil)
	must(t, err)
	first := coldBatch(t, 1)
	must(t, writer.Append(bg, first))
	must(t, writer.Flush(bg))
	entered := make(chan struct{})
	release := make(chan struct{})
	setCompactionSeam(func(inner func() (SessionStorageCompaction, error)) (SessionStorageCompaction, error) {
		close(entered)
		<-release
		return inner()
	})
	t.Cleanup(func() { setCompactionSeam(nil) })
	compacted := make(chan error, 1)
	go func() {
		_, err := store.CompactStorage()
		compacted <- err
	}()
	select {
	case <-entered:
	case <-time.After(coldCaseTimeout):
		t.Fatal("compaction never started")
	}
	second := coldBatch(t, 2)[1]
	must(t, writer.receive(second))
	// The buffered batch cannot commit while compaction holds the write side.
	time.Sleep(150 * time.Millisecond)
	if count := storedEventCount(t, store.Path, "compacting"); count != 1 {
		t.Fatalf("a buffered write committed during compaction: %d events", count)
	}
	close(release)
	if err := <-compacted; err != nil {
		t.Fatalf("compaction: %v", err)
	}
	must(t, writer.Flush(bg))
	if count := storedEventCount(t, store.Path, "compacting"); count != 2 {
		t.Fatalf("the buffered write did not commit after compaction: %d events", count)
	}
	must(t, writer.Close())
}

// TestColdDisposalJoinsAnAcceptedCompaction pins DSH's "disposal joins an
// accepted compaction and refuses later requests".
func TestColdDisposalJoinsAnAcceptedCompaction(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	seedColdSession(t, store, "joined", 2)
	entered := make(chan struct{})
	release := make(chan struct{})
	setCompactionSeam(func(inner func() (SessionStorageCompaction, error)) (SessionStorageCompaction, error) {
		close(entered)
		<-release
		return inner()
	})
	t.Cleanup(func() { setCompactionSeam(nil) })
	compacted := make(chan error, 1)
	go func() {
		_, err := store.CompactStorage()
		compacted <- err
	}()
	<-entered
	closed := make(chan error, 1)
	go func() { closed <- store.Close() }()
	time.Sleep(150 * time.Millisecond)
	select {
	case err := <-closed:
		t.Fatalf("disposal finished before the compaction: %v", err)
	default:
	}
	close(release)
	if err := <-compacted; err != nil {
		t.Fatalf("compaction: %v", err)
	}
	if err := <-closed; err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := store.CompactStorage(); err == nil {
		t.Fatal("compaction succeeded after disposal")
	}
}

// TestColdWarmLeaseTimeoutYieldsLocked pins DSH's "lease timeout
// (> BUSY_TIMEOUT_MS)".
func TestColdWarmLeaseTimeoutYieldsLocked(t *testing.T) {
	root := t.TempDir()
	seed := newRawStore(t, root, nil)
	seedColdSession(t, seed, "idle", 2)
	archiveIdle(t, seed, 0)
	waitForLocator(t, seed)
	header := persistencetest.Meta("idle", "")
	holder := newRawStore(t, root, nil)
	lease, err := holder.AcquireSessionLease(header)
	must(t, err)
	defer func() { _ = lease.Release() }()
	opener := newRawStore(t, root, nil)
	_, err = opener.Open(bg, "idle", sessionpersistence.AccessRead, nil)
	if err == nil || HarnessCode(err) != "SESSION_STORAGE_LOCKED" {
		t.Fatalf("a read of a lease-held cold Session: %v", err)
	}
}

// TestColdWarmLeaseErrorPropagates pins DSH's "non-contention lease error":
// an acquisition failure that is not another owner's lease is reported instead
// of being retried as contention.
func TestColdWarmLeaseErrorPropagates(t *testing.T) {
	root := t.TempDir()
	seed := newRawStore(t, root, nil)
	seedColdSession(t, seed, "idle", 2)
	archiveIdle(t, seed, 0)
	waitForLocator(t, seed)
	// A regular file where the shared lock directory belongs: acquiring the
	// lease fails with ENOTDIR, which is not contention.
	lockDirectory := seed.Path + ".session-locks"
	must(t, os.RemoveAll(lockDirectory))
	must(t, os.WriteFile(lockDirectory, []byte("blocked"), 0o600))
	t.Cleanup(func() { _ = os.Remove(lockDirectory) })
	opener := newRawStore(t, root, nil)
	_, err := opener.Open(bg, "idle", sessionpersistence.AccessRead, nil)
	if err == nil {
		t.Fatal("a read whose lease acquisition failed succeeded")
	}
	if HarnessCode(err) == "SESSION_STORAGE_LOCKED" {
		t.Fatalf("a non-contention error was retried as contention: %v", err)
	}
}

// TestColdWarmBusyCommitMapsToLocked pins DSH's "SQLITE_BUSY during warm's
// commit maps to lockOutcome".
func TestColdWarmBusyCommitMapsToLocked(t *testing.T) {
	root := t.TempDir()
	seed := newRawStore(t, root, nil)
	seedColdSession(t, seed, "idle", 2)
	archiveIdle(t, seed, 0)
	waitForLocator(t, seed)
	blocker, err := sql.Open("sqlite", seed.Path)
	must(t, err)
	defer func() { _ = blocker.Close() }()
	blocker.SetMaxOpenConns(1)
	_, err = blocker.Exec("BEGIN IMMEDIATE")
	must(t, err)
	opener := newRawStore(t, root, nil)
	_, err = opener.Open(bg, "idle", sessionpersistence.AccessRead, nil)
	_, _ = blocker.Exec("ROLLBACK")
	if err == nil || HarnessCode(err) != "SESSION_STORAGE_LOCKED" {
		t.Fatalf("a warm commit under a held write lock: %v", err)
	}
}

// TestColdArchiveRemovalFailureIsReported pins DSH's "removeArchive error
// reporting when unlinking a restored archive fails".
func TestColdArchiveRemovalFailureIsReported(t *testing.T) {
	root := t.TempDir()
	reported := make(chan error, 4)
	store := newRawStore(t, root, func(options *SqliteStoreOptions) {
		options.ReportArchive = func(err error) { reported <- err }
	})
	events := seedColdSession(t, store, "idle", 3)
	archiveIdle(t, store, 0)
	waitForLocator(t, store)
	setArchiveRemoveSeam(func(func() error) error { return errors.New("rm blocked") })
	t.Cleanup(func() { setArchiveRemoveSeam(nil) })
	handle, err := store.Open(bg, "idle", sessionpersistence.AccessRead, nil)
	must(t, err)
	result, err := handle.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	if !persistencetest.EqualEvents(result.Events, events) {
		t.Fatal("the restore lost events")
	}
	must(t, handle.Close())
	select {
	case failure := <-reported:
		if !strings.Contains(failure.Error(), "rm blocked") {
			t.Fatalf("reported failure %v", failure)
		}
	case <-time.After(coldCaseTimeout):
		t.Fatal("the archive removal failure was not reported")
	}
}

// TestColdHeldReaderFallsBackOnADamagedLocator pins DSH's "held reader when
// cold_segments row is missing vs damaged archive": a reader opened before the
// archive reports corruption for both instead of losing events.
func TestColdHeldReaderFallsBackOnADamagedLocator(t *testing.T) {
	root := t.TempDir()
	seed := newRawStore(t, root, nil)
	seedColdSession(t, seed, "idle", 3)
	held, err := seed.Open(bg, "idle", sessionpersistence.AccessRead, nil)
	must(t, err)
	defer func() { _ = held.Close() }()
	// Another store evicts the payload while the first store holds a reader.
	other := newRawStore(t, root, nil)
	archiveIdle(t, other, 0)
	archivePath := waitForArchive(t, other)
	waitForLocator(t, other)
	good, err := os.ReadFile(archivePath)
	must(t, err)

	db, err := sql.Open("sqlite", seed.Path)
	must(t, err)
	defer func() { _ = db.Close() }()
	var locator coldArchive
	must(t, db.QueryRow("SELECT segment_id, archive, sha256, bytes FROM cold_segments").Scan(&locator.SegmentID, &locator.Archive, &locator.SHA256, &locator.Bytes))
	_, err = db.Exec("DELETE FROM cold_segments")
	must(t, err)
	if _, err := held.Read(bg, 0, sessionpersistence.ReadAll); err == nil || HarnessCode(err) != "SESSION_STORAGE_CORRUPT" {
		t.Fatalf("a read without its locator: %v", err)
	}
	_, err = db.Exec("INSERT INTO cold_segments VALUES (?, ?, ?, ?)", locator.SegmentID, locator.Archive, locator.SHA256, locator.Bytes)
	must(t, err)
	must(t, os.WriteFile(archivePath, []byte("corrupt-bytes"), 0o600))
	if _, err := held.Read(bg, 0, sessionpersistence.ReadAll); err == nil || !isCorruptionOrUnsupported(err) {
		t.Fatalf("a read of a damaged archive: %v", err)
	}
	must(t, os.WriteFile(archivePath, good, 0o600))
	if _, err := held.Read(bg, 0, sessionpersistence.ReadAll); err != nil {
		t.Fatalf("the restored archive: %v", err)
	}
}

// storedEventCount counts the inline rows of one Session.
func storedEventCount(t *testing.T, path, id string) int64 {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	must(t, err)
	defer func() { _ = db.Close() }()
	var count int64
	must(t, db.QueryRow(`SELECT COUNT(*) FROM events WHERE segment_id =
		(SELECT head_segment_id FROM sessions WHERE session_id = ?)`, id).Scan(&count))
	return count
}

// TestColdTouchRefusesANonBusyError pins DSH's "non-busy trigger rejects": a
// touch failure that is not SQLITE_BUSY fails the open instead of being
// reported and ignored.
func TestColdTouchRefusesANonBusyError(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, func(options *SqliteStoreOptions) { options.ColdAfterDays = 7 })
	seedColdSession(t, store, "touched", 1)
	db, err := sql.Open("sqlite", store.Path)
	must(t, err)
	_, err = db.Exec(`UPDATE sessions SET last_opened_at = 0`)
	must(t, err)
	_, err = db.Exec(`CREATE TRIGGER refuse_touch BEFORE UPDATE ON sessions BEGIN SELECT RAISE(ABORT, 'touch blocked'); END`)
	must(t, err)
	must(t, db.Close())
	_, err = store.Open(bg, "touched", sessionpersistence.AccessRead, nil)
	if err == nil || !strings.Contains(err.Error(), "touch blocked") {
		t.Fatalf("a refused touch: %v", err)
	}
}

// TestColdTouchReportsABusyFailure pins DSH's "SQLITE_BUSY reports via
// reportArchive": a busy touch is reported, not fatal.
func TestColdTouchReportsABusyFailure(t *testing.T) {
	root := t.TempDir()
	reported := make(chan error, 4)
	store := newRawStore(t, root, func(options *SqliteStoreOptions) {
		options.ColdAfterDays = 7
		options.ReportArchive = func(err error) { reported <- err }
	})
	seedColdSession(t, store, "busy-touch", 1)
	db, err := sql.Open("sqlite", store.Path)
	must(t, err)
	_, err = db.Exec(`UPDATE sessions SET last_opened_at = 0`)
	must(t, err)
	must(t, db.Close())
	blocker, err := sql.Open("sqlite", store.Path)
	must(t, err)
	defer func() { _ = blocker.Close() }()
	blocker.SetMaxOpenConns(1)
	_, err = blocker.Exec("BEGIN IMMEDIATE")
	must(t, err)
	handle, err := store.Open(bg, "busy-touch", sessionpersistence.AccessRead, nil)
	_, _ = blocker.Exec("ROLLBACK")
	if err != nil {
		t.Fatalf("a busy touch failed the open: %v", err)
	}
	must(t, handle.Close())
	select {
	case failure := <-reported:
		if !isBusy(failure) {
			t.Fatalf("reported failure %v", failure)
		}
	case <-time.After(coldCaseTimeout):
		t.Fatal("the busy touch was not reported")
	}
}

// TestColdRecoveryMovesTheArchiveDirectoryAside pins DSH's "damage database
// while .cold directory exists -> recovery='replace' moves .cold to
// .unreadable-<stamp>.cold".
func TestColdRecoveryMovesTheArchiveDirectoryAside(t *testing.T) {
	root := t.TempDir()
	store := newRawStore(t, root, nil)
	seedColdSession(t, store, "recovered", 2)
	archiveIdle(t, store, 0)
	waitForLocator(t, store)
	path := store.Path
	must(t, store.Close())
	must(t, os.WriteFile(path, []byte("damaged-sqlite-header"), 0o600))
	recovered := newRawStore(t, root, nil)
	_, err := recovered.database()
	must(t, err)
	entries, err := os.ReadDir(root)
	must(t, err)
	found := false
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".unreadable-") && strings.HasSuffix(entry.Name(), ".cold") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no moved archive directory among %v", entries)
	}
}

// TestColdWarmingRaceSharesOneRestore pins DSH's "Store A already restored
// while Store B waited for acquireWriteLease": both openers see the same
// history and exactly one restore consumes the archive.
func TestColdWarmingRaceSharesOneRestore(t *testing.T) {
	root := t.TempDir()
	seed := newRawStore(t, root, nil)
	events := seedColdSession(t, seed, "raced", 3)
	archiveIdle(t, seed, 0)
	waitForLocator(t, seed)
	header := persistencetest.Meta("raced", "")
	holder := newRawStore(t, root, nil)
	lease, err := holder.AcquireSessionLease(header)
	must(t, err)
	openers := make([]chan []session.SessionEvent, 2)
	failures := make([]chan error, 2)
	stores := []*SqliteStore{newRawStore(t, root, nil), newRawStore(t, root, nil)}
	for index := range stores {
		openers[index] = make(chan []session.SessionEvent, 1)
		failures[index] = make(chan error, 1)
	}
	read := func(index int) {
		handle, err := stores[index].Open(bg, "raced", sessionpersistence.AccessRead, nil)
		if err != nil {
			failures[index] <- err
			return
		}
		defer func() { _ = handle.Close() }()
		result, err := handle.Read(bg, 0, sessionpersistence.ReadAll)
		if err != nil {
			failures[index] <- err
			return
		}
		openers[index] <- result.Events
	}
	for index := range stores {
		go read(index)
		time.Sleep(100 * time.Millisecond)
	}
	must(t, lease.Release())
	for index := range stores {
		select {
		case failure := <-failures[index]:
			t.Fatalf("opener %d: %v", index, failure)
		case got := <-openers[index]:
			if !persistencetest.EqualEvents(got, events) {
				t.Fatalf("opener %d lost events", index)
			}
		case <-time.After(coldCaseTimeout):
			t.Fatalf("opener %d never finished", index)
		}
	}
	if locators := coldLocators(t, seed.Path); locators != 0 {
		t.Fatalf("the archive survived both openers: %d", locators)
	}
	if files := archiveFiles(t, seed.archiveDir); len(files) != 0 {
		t.Fatalf("archive files %v", files)
	}
}
