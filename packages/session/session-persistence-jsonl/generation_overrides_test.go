// Port of the remaining publication-failure cases of DSH
// session-persistence-jsonl/tests/generation.spec.ts that need the
// deterministic runtime of src/testing/generation.ts.
//
// generation_seams.go is that runtime's Go peer: a partial
// GenerationFileSystem (open/writeStage/closeStage/readFile/readDir/lstat/
// stat/remove/link), a platform switch and the Windows no-overwrite move.
// Each case below installs only the operations it overrides and leaves the
// rest on the real filesystem, so migration, verification and publication are
// the production ones.
//
// Ported here (DSH case name in the comment above each test):
//   - propagates a streamed compressor/encoder write failure through stage
//     cleanup (write + close failure aggregation);
//   - rejects a noncanonical case-insensitive collision instead of accepting
//     its bytes;
//   - preserves ENOENT when an exclusive-publication winner disappears;
//   - does not reopen a target after exclusive publication;
//   - publishes through, accepts, and fails through the Windows no-overwrite
//     path (three cases);
//   - fails publication without rerunning migration when the source changes;
//   - surfaces stage cleanup failure when a changed source discards an attempt.

package sessionpersistencejsonl

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	catalog "github.com/zeokeel/zeokeel/packages/session/session-format-catalog"
)

// prepareGenerationForTest prepares the real migration of a v3 fixture the way
// a write open does, without publishing it.
func prepareGenerationForTest(t *testing.T, fixture v3RestartFixture) *PreparedJsonlMigration {
	t.Helper()
	prepared, err := PrepareJsonlMigration(context.Background(), PrepareJsonlMigrationOptions{
		SourcePath:    fixture.path,
		SourceVersion: 3,
		CurrentPath:   filepath.Join(fixture.dir, logName(4, CompressionNone)),
		Compression:   CompressionNone,
		CreateRestore: func(header *sf.Object) (sf.Restore, error) {
			childFacts, err := catalog.CreateSessionFormatCatalogWithChildren([]sf.Value{})
			if err != nil {
				return nil, err
			}
			return childFacts.CreateRestore(header, sf.RestoreOptions{
				Recovery:   sf.RecoveryRecoverable,
				Validation: sf.ValidationTransformed,
			})
		},
	})
	must(t, err)
	return prepared
}

// TestGenerationFaultStreamedStageWriteFailureAggregatesCloseFailure is DSH's
// "propagates a streamed compressor write failure through stage cleanup": the
// stage write fails and the close fails too, so the stage failure must surface
// as an aggregate carrying both, with no stage left behind.
func TestGenerationFaultStreamedStageWriteFailureAggregatesCloseFailure(t *testing.T) {
	sourcePath, currentPath := generationFixture(t)
	writeFailure := errors.New("stage write failed")
	closeFailure := errors.New("stage close failed")
	generationSeams.writeStage = func(*os.File, []byte) error { return writeFailure }
	generationSeams.closeStage = func(file *os.File) error {
		_ = file.Close()
		return closeFailure
	}

	err := publishViaWriteOpen(t, sourcePath)
	var aggregate interface{ Unwrap() []error }
	if !errors.As(err, &aggregate) {
		t.Fatalf("write open error %v (%T), want an AggregateError", err, err)
	}
	members := aggregate.Unwrap()
	if len(members) != 2 || !errors.Is(members[0], writeFailure) || !errors.Is(members[1], closeFailure) {
		t.Fatalf("aggregate members %v, want [%v %v]", members, writeFailure, closeFailure)
	}
	if !strings.Contains(err.Error(), "failed to write and close migration stage") {
		t.Fatalf("aggregate message %q", err.Error())
	}
	if _, err := os.Stat(currentPath); !os.IsNotExist(err) {
		t.Fatalf("current generation exists after a failed stage write: %v", err)
	}
	if left := stagedFiles(t, filepath.Dir(currentPath)); len(left) != 0 {
		t.Fatalf("staging files left behind: %v", left)
	}
}

// TestGenerationFaultNoncanonicalCaseInsensitiveCollision is DSH's "rejects a
// noncanonical case-insensitive collision instead of accepting its bytes": the
// exclusive publication collides and the directory listing only holds a
// differently-cased name, which must surface as a target conflict rather than
// being read as the target.
func TestGenerationFaultNoncanonicalCaseInsensitiveCollision(t *testing.T) {
	sourcePath, currentPath := generationFixture(t)
	generationSeams.platform = "darwin"
	generationSeams.publish = func(string, string) error { return errnoError("link", currentPath, fs.ErrExist) }
	// The listing names only the differently-cased entry; the check must see it
	// and refuse to read the target instead of accepting its bytes.
	generationSeams.readDir = func(dir string) ([]os.DirEntry, error) {
		if dir == filepath.Dir(currentPath) {
			return []os.DirEntry{fakeDirEntry{name: "SESSION.V4.JSONL"}}, nil
		}
		return os.ReadDir(dir)
	}
	generationSeams.lstat = func(path string) (os.FileInfo, error) {
		if path == currentPath {
			t.Fatalf("lstat ran before the noncanonical directory entry was reported")
		}
		return os.Lstat(path)
	}

	err := publishViaWriteOpen(t, sourcePath)
	var conflict *JsonlGenerationTargetConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("write open error %v (%T), want JsonlGenerationTargetConflictError", err, err)
	}
	if !strings.Contains(conflict.Reason.Error(), `noncanonical directory entry "SESSION.V4.JSONL"`) {
		t.Fatalf("conflict reason %q", conflict.Reason.Error())
	}
	if left := stagedFiles(t, filepath.Dir(currentPath)); len(left) != 0 {
		t.Fatalf("staging files left behind: %v", left)
	}
}

// TestGenerationFaultVanishedWinnerPreservesENOENT is DSH's "preserves ENOENT
// when an exclusive-publication winner disappears": the collision happened but
// the target is gone by the time it is inspected, and the ENOENT must reach the
// caller unchanged instead of being wrapped as a conflict.
func TestGenerationFaultVanishedWinnerPreservesENOENT(t *testing.T) {
	sourcePath, currentPath := generationFixture(t)
	generationSeams.platform = "darwin"
	generationSeams.publish = func(string, string) error { return errnoError("link", currentPath, fs.ErrExist) }
	generationSeams.readDir = func(dir string) ([]os.DirEntry, error) {
		if dir == filepath.Dir(currentPath) {
			return nil, nil
		}
		return os.ReadDir(dir)
	}
	generationSeams.lstat = func(path string) (os.FileInfo, error) {
		if path == currentPath {
			return nil, errnoError("lstat", currentPath, fs.ErrNotExist)
		}
		return os.Lstat(path)
	}

	err := publishViaWriteOpen(t, sourcePath)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("write open error %v, want the preserved ENOENT", err)
	}
	var conflict *JsonlGenerationTargetConflictError
	if errors.As(err, &conflict) {
		t.Fatalf("ENOENT was wrapped as a target conflict: %v", err)
	}
	var pathErr *fs.PathError
	if !errors.As(err, &pathErr) || pathErr.Path != currentPath {
		t.Fatalf("error %v does not carry the vanished target path", err)
	}
}

// TestGenerationFaultDoesNotReopenPublishedTarget is DSH's "does not reopen a
// target after exclusive publication": verification reads the stage, so the
// published target is never read back.
func TestGenerationFaultDoesNotReopenPublishedTarget(t *testing.T) {
	sourcePath, currentPath := generationFixture(t)
	var reads []string
	generationSeams.readFile = func(path string) ([]byte, error) {
		reads = append(reads, path)
		return os.ReadFile(path)
	}

	must(t, publishViaWriteOpen(t, sourcePath))
	for _, path := range reads {
		if path == currentPath {
			t.Fatalf("publication read the published target back: %v", reads)
		}
	}
	data, err := os.ReadFile(currentPath)
	must(t, err)
	if !strings.Contains(string(data), `"version":4`) {
		t.Fatalf("published generation %q", data)
	}
}

// TestGenerationFaultWindowsPublicationUsesTheMove is DSH's "publishes a
// prepared stage through the Windows no-overwrite path": the Win32 move runs
// once, there is no POSIX link and no directory sync, and the source is intact.
func TestGenerationFaultWindowsPublicationUsesTheMove(t *testing.T) {
	sourcePath, currentPath := generationFixture(t)
	source, err := os.ReadFile(sourcePath)
	must(t, err)
	var moves [][2]string
	generationSeams.platform = "win32"
	generationSeams.publish = func(string, string) error {
		t.Fatalf("POSIX publication ran on the Windows branch")
		return nil
	}
	generationSeams.syncDir = func(string) error {
		t.Fatalf("Windows publication synced the directory")
		return nil
	}
	generationSeams.publishNewWin32 = func(staged, current string) error {
		moves = append(moves, [2]string{staged, current})
		return os.Rename(staged, current)
	}

	must(t, publishViaWriteOpen(t, sourcePath))
	if len(moves) != 1 {
		t.Fatalf("Windows publication calls %v, want exactly one", moves)
	}
	if moves[0][1] != currentPath {
		t.Fatalf("Windows publication moved to %q, want %q", moves[0][1], currentPath)
	}
	after, err := os.ReadFile(sourcePath)
	must(t, err)
	if string(after) != string(source) {
		t.Fatalf("source changed during Windows publication")
	}
	published, err := os.ReadFile(currentPath)
	must(t, err)
	if !strings.Contains(string(published), `"version":4`) {
		t.Fatalf("published generation %q", published)
	}
	if left := stagedFiles(t, filepath.Dir(currentPath)); len(left) != 0 {
		t.Fatalf("staging files left behind: %v", left)
	}
}

// TestGenerationFaultWindowsIdenticalWinnerIsAccepted is DSH's "accepts an
// identical target that wins Windows publication": the move loses to a winner
// with the same bytes, which must be accepted.
func TestGenerationFaultWindowsIdenticalWinnerIsAccepted(t *testing.T) {
	sourcePath, currentPath := generationFixture(t)
	generationSeams.platform = "win32"
	generationSeams.publishNewWin32 = func(staged, current string) error {
		if err := os.Link(staged, current); err != nil {
			return err
		}
		return errnoError("rename", current, fs.ErrExist)
	}

	must(t, publishViaWriteOpen(t, sourcePath))
	if left := stagedFiles(t, filepath.Dir(currentPath)); len(left) != 0 {
		t.Fatalf("staging files left behind: %v", left)
	}
	published, err := os.ReadFile(currentPath)
	must(t, err)
	if !strings.Contains(string(published), `"version":4`) {
		t.Fatalf("published generation %q", published)
	}
}

// TestGenerationFaultWindowsNonCollisionFailurePropagates is DSH's
// "propagates non-collision Windows and POSIX publication failures" for the
// Windows branch (the POSIX branch is generation_faults_test.go's publication
// failure case): an arbitrary Win32 failure propagates unchanged.
func TestGenerationFaultWindowsNonCollisionFailurePropagates(t *testing.T) {
	fixture := writeV3RestartFixture(t, t.TempDir(), CompressionNone, false)
	t.Cleanup(clearGenerationSeams)
	currentPath := filepath.Join(fixture.dir, logName(4, CompressionNone))
	failure := errors.New("win32 publication failed")
	generationSeams.platform = "win32"
	generationSeams.publishNewWin32 = func(string, string) error { return failure }

	prepared := prepareGenerationForTest(t, fixture)
	_, err := prepared.Publish()
	if err != failure {
		t.Fatalf("publish error %v, want %v unchanged", err, failure)
	}
	if _, err := os.Stat(currentPath); !os.IsNotExist(err) {
		t.Fatalf("current generation exists after a failed Windows publication: %v", err)
	}
	if left := stagedFiles(t, filepath.Dir(currentPath)); len(left) != 0 {
		t.Fatalf("staging files left behind: %v", left)
	}
}

// TestGenerationFaultChangedSourceDoesNotRerunMigration is DSH's "fails
// publication without rerunning migration when the source changes": the
// prepared artifact is published once, so the source identity check refuses
// publication and no second migration attempt happens.
func TestGenerationFaultChangedSourceDoesNotRerunMigration(t *testing.T) {
	fixture := writeV3RestartFixture(t, t.TempDir(), CompressionNone, false)
	prepared := prepareGenerationForTest(t, fixture)
	currentPath := filepath.Join(fixture.dir, logName(4, CompressionNone))

	source, err := os.ReadFile(fixture.path)
	must(t, err)
	must(t, os.WriteFile(fixture.path, append(source, []byte(`{"seq":99,"time":99,"type":"turn/start","data":{"turn":9}}`)...), 0o600))

	_, err = prepared.Publish()
	var changed *JsonlGenerationSourceChangedError
	if !errors.As(err, &changed) {
		t.Fatalf("publish error %v (%T), want JsonlGenerationSourceChangedError", err, err)
	}
	if _, err := os.Stat(currentPath); !os.IsNotExist(err) {
		t.Fatalf("current generation exists after a changed source: %v", err)
	}
	if left := stagedFiles(t, fixture.dir); len(left) != 0 {
		t.Fatalf("staging files left behind: %v", left)
	}
	// A second publication attempt returns the same settled failure instead of
	// rerunning the migration.
	_, again := prepared.Publish()
	if again != err {
		t.Fatalf("second publish error %v, want the settled %v", again, err)
	}
}

// TestGenerationFaultChangedSourceCleanupFailureIsAggregated is DSH's "surfaces
// stage cleanup failure when a changed source discards an attempt".
func TestGenerationFaultChangedSourceCleanupFailureIsAggregated(t *testing.T) {
	fixture := writeV3RestartFixture(t, t.TempDir(), CompressionNone, false)
	t.Cleanup(clearGenerationSeams)
	prepared := prepareGenerationForTest(t, fixture)
	cleanup := errors.New("discarded stage cleanup failed")
	generationSeams.remove = func(path string) error {
		if strings.Contains(path, ".tmp") {
			return cleanup
		}
		return os.Remove(path)
	}

	source, err := os.ReadFile(fixture.path)
	must(t, err)
	must(t, os.WriteFile(fixture.path, append(source, []byte(`{"seq":99,"time":99,"type":"turn/start","data":{"turn":9}}`)...), 0o600))

	_, err = prepared.Publish()
	var aggregate interface{ Unwrap() []error }
	if !errors.As(err, &aggregate) {
		t.Fatalf("publish error %v (%T), want an AggregateError", err, err)
	}
	members := aggregate.Unwrap()
	var changed *JsonlGenerationSourceChangedError
	if len(members) != 2 || !errors.As(members[0], &changed) || !errors.Is(members[1], cleanup) {
		t.Fatalf("aggregate members %v, want the source change and %v", members, cleanup)
	}
	if !strings.Contains(err.Error(), "failed to clean migration temporary") {
		t.Fatalf("aggregate message %q", err.Error())
	}
	if _, err := os.Stat(filepath.Join(fixture.dir, logName(4, CompressionNone))); !os.IsNotExist(err) {
		t.Fatalf("current generation exists: %v", err)
	}
}

// errnoError is one filesystem error with DSH's errno code and path shape.
func errnoError(op, path string, errno error) error {
	return &fs.PathError{Op: op, Path: path, Err: errno}
}

// fakeDirEntry is one directory entry name the runtime only reads a name from.
type fakeDirEntry struct{ name string }

func (e fakeDirEntry) Name() string               { return e.name }
func (e fakeDirEntry) IsDir() bool                { return false }
func (e fakeDirEntry) Type() fs.FileMode          { return 0 }
func (e fakeDirEntry) Info() (fs.FileInfo, error) { return nil, errors.New("no stat for a fake entry") }
