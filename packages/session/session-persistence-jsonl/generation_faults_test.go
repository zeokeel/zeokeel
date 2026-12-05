// Port of the publication-failure cases of DSH
// session-persistence-jsonl/tests/generation.spec.ts. DSH drives them through
// the deterministic fs/platform/barrier runtime of src/testing/generation.ts;
// the Go peers inject through the generated-file seams of
// generation_seams.go, which cover the same failure points (stage fsync,
// exclusive publication, directory fsync, post-publication stat, forced stage
// name) with real files everywhere else. Each case runs a real write open, so
// the migration, verification and publication are the production ones.
//
// Ported here:
//   - removes an exclusively created stage when its sync fails;
//   - never overwrites a colliding exclusive stage name;
//   - propagates a non-collision publication failure and cleans the stage;
//   - retains the publication when the directory sync fails;
//   - retains a committed generation when the post-publication stat fails;
//   - leaves a crash-style staging file inert;
//   - accepts an identical target that wins the publication race;
//   - refuses a different target that wins the publication race.
//
// Not ported (each needs an fs override these seams do not model): streamed
// compressor/encoder write failures, the noncanonical case-insensitive
// collision, ENOENT of a vanished exclusive winner, the "does not reopen the
// target" readFile spy, and the Windows move-spy cases. They remain listed in
// PARITY.md.

package sessionpersistencejsonl

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// clearGenerationSeams restores the production runtime after a case that
// installed fs, platform or publication overrides.
func clearGenerationSeams() {
	generationSeams.open = nil
	generationSeams.writeStage = nil
	generationSeams.closeStage = nil
	generationSeams.readFile = nil
	generationSeams.readDir = nil
	generationSeams.lstat = nil
	generationSeams.stat = nil
	generationSeams.remove = nil
	generationSeams.publish = nil
	generationSeams.platform = ""
	generationSeams.publishNewWin32 = nil
	generationSeams.syncStage = nil
	generationSeams.stageToken = nil
	generationSeams.syncDir = nil
	generationSeams.statTarget = nil
}

// generationFixture lays out a settled V3 fixture with a clean runtime; the
// returned current path is where publication lands.
func generationFixture(t *testing.T) (sourcePath, currentPath string) {
	t.Helper()
	t.Cleanup(clearGenerationSeams)
	fixture := writeV3RestartFixture(t, t.TempDir(), CompressionNone, false)
	return fixture.path, filepath.Join(fixture.dir, logName(session.SessionFormatVersion, CompressionNone))
}

// publishViaWriteOpen runs the real write open that migrates and publishes.
func publishViaWriteOpen(t *testing.T, sourcePath string) error {
	t.Helper()
	root := rootOfTest(t, sourcePath)
	backend := newTestBackend(t, root, CompressionNone)
	defer backend.Dispose()
	handle, err := backend.Persistence.Open(bg, "restart", sessionpersistence.AccessWrite)
	if err != nil {
		return err
	}
	return handle.Close()
}

// rootOfTest recovers the fixture root from the artifact path
// (<root>/<project>/<session>/session.v3.jsonl).
func rootOfTest(t *testing.T, sourcePath string) string {
	t.Helper()
	return filepath.Dir(filepath.Dir(filepath.Dir(sourcePath)))
}

// stagedFiles lists the staging files left in dir.
func stagedFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	must(t, err)
	var out []string
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp") {
			out = append(out, entry.Name())
		}
	}
	return out
}

func TestGenerationFaultStageSyncRemovesTheStage(t *testing.T) {
	sourcePath, currentPath := generationFixture(t)
	failure := errors.New("simulated stage fsync failure")
	generationSeams.syncStage = func(*os.File, string) error { return failure }

	err := publishViaWriteOpen(t, sourcePath)
	if !errors.Is(err, failure) {
		t.Fatalf("write open error %v, want %v", err, failure)
	}
	if _, err := os.Stat(currentPath); !os.IsNotExist(err) {
		t.Fatalf("current generation survived a failed stage sync: %v", err)
	}
	if left := stagedFiles(t, filepath.Dir(currentPath)); len(left) != 0 {
		t.Fatalf("staging files left behind: %v", left)
	}
}

func TestGenerationFaultCollidingStageNameIsNeverOverwritten(t *testing.T) {
	sourcePath, currentPath := generationFixture(t)
	// The pre-created staging file is the colliding name the seam keeps
	// handing out; publication must pick a fresh one and leave this untouched.
	colliding := filepath.Join(filepath.Dir(currentPath), "session.migration.deadbeef.jsonl.tmp")
	occupied := []byte("not a session")
	must(t, os.WriteFile(colliding, occupied, 0o600))
	// First call collides with the pre-created file; later calls get fresh
	// names, like DSH's mockReturnValueOnce('collision')/mockReturnValue('stage').
	calls := 0
	generationSeams.stageToken = func(int) string {
		calls++
		if calls == 1 {
			return "deadbeef"
		}
		return randomToken(8)
	}

	must(t, publishViaWriteOpen(t, sourcePath))
	if calls != 2 {
		t.Fatalf("stage token requested %d times, want 2", calls)
	}
	after, err := os.ReadFile(colliding)
	must(t, err)
	if string(after) != string(occupied) {
		t.Fatalf("colliding staging file was overwritten: %q", after)
	}
	if _, err := os.Stat(currentPath); err != nil {
		t.Fatalf("current generation missing: %v", err)
	}
}

func TestGenerationFaultPublicationFailureCleansTheStage(t *testing.T) {
	sourcePath, currentPath := generationFixture(t)
	failure := errors.New("simulated publication failure")
	generationSeams.publish = func(string, string) error { return failure }

	err := publishViaWriteOpen(t, sourcePath)
	if !errors.Is(err, failure) {
		t.Fatalf("write open error %v, want %v", err, failure)
	}
	if _, err := os.Stat(currentPath); !os.IsNotExist(err) {
		t.Fatalf("current generation exists after a failed publication: %v", err)
	}
	if left := stagedFiles(t, filepath.Dir(currentPath)); len(left) != 0 {
		t.Fatalf("staging files left behind: %v", left)
	}
}

func TestGenerationFaultDirectorySyncFailureKeepsThePublication(t *testing.T) {
	sourcePath, currentPath := generationFixture(t)
	failure := errors.New("published directory sync failed")
	generationSeams.syncDir = func(string) error { return failure }

	err := publishViaWriteOpen(t, sourcePath)
	if !errors.Is(err, failure) {
		t.Fatalf("write open error %v, want %v", err, failure)
	}
	// The bytes are published; only the durability acknowledgement failed. A
	// later open therefore finds (and validates) the current generation.
	if _, err := os.Stat(currentPath); err != nil {
		t.Fatalf("publication was rolled back: %v", err)
	}
	if left := stagedFiles(t, filepath.Dir(currentPath)); len(left) != 0 {
		t.Fatalf("staging files left behind: %v", left)
	}
	data, err := os.ReadFile(currentPath)
	must(t, err)
	if !strings.Contains(string(data), `"version":4`) || !strings.Contains(string(data), `"id":"restart"`) {
		t.Fatalf("published generation %q", data)
	}
}

func TestGenerationFaultPostPublicationStatFailureKeepsTheGeneration(t *testing.T) {
	sourcePath, currentPath := generationFixture(t)
	failure := errors.New("published target stat failed")
	generationSeams.statTarget = func(string) (JsonlPhysicalIdentity, error) { return JsonlPhysicalIdentity{}, failure }

	err := publishViaWriteOpen(t, sourcePath)
	if !errors.Is(err, failure) {
		t.Fatalf("write open error %v, want %v", err, failure)
	}
	if _, err := os.Stat(currentPath); err != nil {
		t.Fatalf("committed generation was removed: %v", err)
	}
	if left := stagedFiles(t, filepath.Dir(currentPath)); len(left) != 0 {
		t.Fatalf("staging files left behind: %v", left)
	}
}

func TestGenerationFaultCrashStyleStageIsInert(t *testing.T) {
	sourcePath, currentPath := generationFixture(t)
	crashStage := filepath.Join(filepath.Dir(currentPath), "session.migration.crash.jsonl.tmp")
	junk := []byte(`{"type":"session","version":99,"id":"crash"}` + "\n")
	must(t, os.WriteFile(crashStage, junk, 0o600))

	must(t, publishViaWriteOpen(t, sourcePath))
	after, err := os.ReadFile(crashStage)
	must(t, err)
	if string(after) != string(junk) {
		t.Fatalf("crash-style staging file changed: %q", after)
	}
	if _, err := os.Stat(currentPath); err != nil {
		t.Fatalf("current generation missing: %v", err)
	}
}

// TestGenerationFaultIdenticalRacingTargetIsAccepted publishes the target
// inside the injected publication primitive and then reports EEXIST — the race
// DSH models with its link override. Identical bytes must be accepted.
func TestGenerationFaultIdenticalRacingTargetIsAccepted(t *testing.T) {
	sourcePath, currentPath := generationFixture(t)
	generationSeams.publish = func(staged, current string) error {
		// Another migration wins with the very same bytes.
		if err := os.Link(staged, current); err != nil {
			return err
		}
		return os.ErrExist
	}
	must(t, publishViaWriteOpen(t, sourcePath))
	if left := stagedFiles(t, filepath.Dir(currentPath)); len(left) != 0 {
		t.Fatalf("staging files left behind: %v", left)
	}
	data, err := os.ReadFile(currentPath)
	must(t, err)
	if !strings.Contains(string(data), `"version":4`) {
		t.Fatalf("published generation %q", data)
	}
}

// TestGenerationFaultDifferentRacingTargetIsRefused: another migration wins
// with different bytes, which must surface as the target-conflict error rather
// than silently adopting foreign content.
func TestGenerationFaultDifferentRacingTargetIsRefused(t *testing.T) {
	sourcePath, currentPath := generationFixture(t)
	generationSeams.publish = func(staged, current string) error {
		foreign := filepath.Join(filepath.Dir(current), "foreign.jsonl")
		other := []byte(`{"type":"session","version":4,"id":"intruder","createdAt":1,"cwd":"/work"}` + "\n")
		if err := os.WriteFile(foreign, other, 0o600); err != nil {
			return err
		}
		if err := os.Link(foreign, current); err != nil {
			return err
		}
		return os.ErrExist
	}
	err := publishViaWriteOpen(t, sourcePath)
	var conflict *JsonlGenerationTargetConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("racing different target: %v, want JsonlGenerationTargetConflictError", err)
	}
	after, err := os.ReadFile(currentPath)
	must(t, err)
	if !strings.Contains(string(after), `"id":"intruder"`) {
		t.Fatalf("foreign target content was replaced: %q", after)
	}
}
