// Port of DSH packages/experimental/worktree/tests/sandbox.spec.ts: the
// worktree service under the standing sandbox policy. The local sandbox's
// POSIX kernel runners are covered here; Windows ACL enforcement has its own
// native lane. Source-tree repositories stay outside the temporary
// directories independently writable under workspace-write.

package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
)

// sandboxUsable probes the local sandbox (DSH `describe.skipIf(!sandboxUsable)`).
func sandboxUsable(t *testing.T) {
	t.Helper()
	requireTools(t)
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("the local sandbox's POSIX runners apply on Linux and macOS")
	}
	probe := cordis.Root()
	defer func() { _ = probe.DisposeAll() }()
	mount(t, probe, &sandboxlocal.Plugin{}, nil)
	provider, _ := cordis.Get(probe, sandbox.Key)
	cwd, _ := os.Getwd()
	if _, err := provider.Confine(context.Background(), []string{"git", "--version"}, sandbox.SandboxPolicy{Mode: "read-only", WorkspaceRoot: cwd}); err != nil {
		var unavailable *sandbox.SandboxUnavailableError
		if errors.As(err, &unavailable) {
			t.Skipf("local sandbox unavailable: %v", err)
		}
		t.Fatal(err)
	}
}

// sourceRepository is a repository in the package directory.
func sourceRepository(t *testing.T) string {
	t.Helper()
	sandboxUsable(t)
	cwd, err := os.Getwd()
	must(t, err)
	return repository(t, cwd)
}

var deniedPattern = regexp.MustCompile(`(?i)permission denied|operation not permitted|read-only file system`)

// everyCall asserts at least one confinement and that each matches.
func everyCall(t *testing.T, calls []sandbox.SandboxPolicy, match func(sandbox.SandboxPolicy) bool) {
	t.Helper()
	if len(calls) == 0 {
		t.Fatal("no confinement")
	}
	for _, call := range calls {
		if !match(call) {
			t.Fatalf("confinement %+v", call)
		}
	}
}

func TestRefusesCreationUnderReadOnlyPolicyWithoutChangingTheSessionDirectory(t *testing.T) {
	root := sourceRepository(t)
	pool := filepath.Join(root, ".agents", "worktrees")
	must(t, os.MkdirAll(pool, 0o755))
	w := harness(t, root, nil, "read-only")
	agent := w.testAgent(root)
	w.sandbox.record()
	_, err := w.create(agent, named("denied"))
	if err == nil || !deniedPattern.MatchString(err.Error()) {
		t.Fatalf("err = %v", err)
	}
	eq(t, readdir(t, pool), []string{})
	eq(t, w.cwd(agent), root)
	eq(t, git(t, root, "branch", "--list", "denied"), "")
	everyCall(t, w.sandbox.recorded(), func(call sandbox.SandboxPolicy) bool {
		return call.Mode == "read-only" && call.WorkspaceRoot == root
	})
}

func TestCreatesAnUnfilteredCheckoutInTheDefaultPoolUnderTheSourceWorkspaceWriteGrant(t *testing.T) {
	root := sourceRepository(t)
	must(t, os.WriteFile(filepath.Join(root, ".gitattributes"), []byte("*.txt filter=configured -text\n"), 0o644))
	git(t, root, "add", ".gitattributes")
	git(t, root, "commit", "-m", "attributes")
	command, marker := filterCommand(t, root, false)
	git(t, root, "config", "filter.configured.smudge", command)
	git(t, root, "config", "filter.configured.required", "true")
	w := harness(t, root, nil, "workspace-write")
	agent := w.testAgent(root)
	w.sandbox.record()
	created := w.mustCreate(agent, named("allowed"))
	checkout := filepath.Join(root, ".agents", "worktrees", "allowed")

	eq(t, created.Path, checkout)
	eq(t, exists(marker), false)
	eq(t, contents(t, filepath.Join(checkout, "tracked.txt")), "initial\n")
	eq(t, git(t, checkout, "branch", "--show-current"), "allowed")
	eq(t, git(t, root, "branch", "--show-current"), "main")
	if !strings.Contains(git(t, root, "worktree", "list", "--porcelain"), "worktree "+checkout) {
		t.Fatal("checkout not registered")
	}
	eq(t, w.cwd(agent), checkout)
	everyCall(t, w.sandbox.recorded(), func(call sandbox.SandboxPolicy) bool {
		return call.Mode == "workspace-write" && call.WorkspaceRoot == root
	})
}

func TestEntersAnExistingWorktreeUnderReadOnlyPolicyAndTheBoundaryFollows(t *testing.T) {
	root := sourceRepository(t)
	checkout := filepath.Join(root, ".agents", "worktrees", "existing")
	git(t, root, "worktree", "add", "-b", "existing", checkout)
	before := git(t, root, "worktree", "list", "--porcelain")
	w := harness(t, root, nil, "read-only")
	agent := w.testAgent(root)
	w.sandbox.record()

	entered, err := w.enter(agent, "existing")
	must(t, err)
	eq(t, entered, EnteredWorktree{Path: checkout, Branch: ptr("existing"), RepositoryRoot: root})
	everyCall(t, w.sandbox.recorded(), func(call sandbox.SandboxPolicy) bool {
		return call.Mode == "read-only" && call.WorkspaceRoot == root
	})
	eq(t, w.resolvePolicy(agent).WorkspaceRoot, checkout)
	eq(t, git(t, root, "worktree", "list", "--porcelain"), before)
	left := w.mustExit(agent)
	eq(t, left.Path, checkout)
	eq(t, w.resolvePolicy(agent).WorkspaceRoot, root)
}

func TestCreatesAndRestoresFromALinkedCheckoutWhoseSharedAdministrationTheGrantCovers(t *testing.T) {
	root := sourceRepository(t)
	administration := filepath.Join(root, ".git")
	linked := filepath.Join(root, "linked")
	git(t, root, "worktree", "add", "-b", "linked", linked)
	w := harness(t, linked, nil, "workspace-write")
	agent := w.testAgent(linked)
	eq(t, w.resolvePolicy(agent).AdditionalWritableRoots, []string{administration})
	created := w.mustCreate(agent, named("shared-admin"))
	checkout := filepath.Join(linked, ".agents", "worktrees", "shared-admin")

	eq(t, created.Path, checkout)
	eq(t, git(t, checkout, "branch", "--show-current"), "shared-admin")
	if !strings.Contains(git(t, root, "worktree", "list", "--porcelain"), "worktree "+checkout) {
		t.Fatal("checkout not registered")
	}
	eq(t, w.cwd(agent), checkout)

	// The Session's root is now the removed checkout; restoration is bounded by the linked source checkout and keeps the grant.
	must(t, os.RemoveAll(checkout))
	w.sandbox.record()
	restored, err := w.restore(agent, created)
	must(t, err)
	eq(t, restored, RestoredWorktree{Path: checkout})
	eq(t, git(t, checkout, "branch", "--show-current"), "shared-admin")
	everyCall(t, w.sandbox.recorded(), func(call sandbox.SandboxPolicy) bool {
		return call.WorkspaceRoot == linked && containsString(call.AdditionalWritableRoots, administration)
	})
}

func containsString(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

func TestCommitsInsideTheWorktreeTheSessionCreatedAndHoldsNoGrantAfterLeavingIt(t *testing.T) {
	root := sourceRepository(t)
	w := harness(t, root, nil, "workspace-write")
	agent := w.testAgent(root)
	if roots := w.resolvePolicy(agent).AdditionalWritableRoots; roots != nil {
		t.Fatalf("roots = %v", roots)
	}
	created := w.mustCreate(agent, named("committing"))
	limits := ProcessConfig{TimeoutMs: 30_000, GraceMs: 1_000, MaxOutputBytes: 65_536}

	// The worktree's index and the repository's objects live in the source checkout's Git directory, outside the Session's root.
	policy := w.resolvePolicy(agent)
	eq(t, policy.WorkspaceRoot, created.Path)
	eq(t, policy.AdditionalWritableRoots, []string{filepath.Join(root, ".git")})
	_, err := RunCommand(w.root, limits, policy, created.Path,
		[]string{"git", "-c", "core.hooksPath=/dev/null", "-c", "user.name=Worktree fixture", "-c", "user.email=worktree@example.invalid",
			"commit", "--allow-empty", "-m", "from the worktree"}, context.Background(), nil, nil)
	must(t, err)
	eq(t, git(t, created.Path, "log", "-1", "--format=%s"), "from the worktree")

	w.mustExit(agent)
	after := w.resolvePolicy(agent)
	eq(t, after.WorkspaceRoot, root)
	if after.AdditionalWritableRoots != nil {
		t.Fatalf("roots = %v", after.AdditionalWritableRoots)
	}
}

func TestRestoresARemovedWorktreeUnderTheSourceCheckoutBoundary(t *testing.T) {
	root := sourceRepository(t)
	w := harness(t, root, nil, "workspace-write")
	agent := w.testAgent(root)
	created := w.mustCreate(agent, named("restored"))
	eq(t, w.cwd(agent), created.Path)
	must(t, os.RemoveAll(created.Path))
	w.sandbox.record()

	restored, err := w.restore(agent, created)
	must(t, err)
	eq(t, restored, RestoredWorktree{Path: created.Path})
	eq(t, git(t, created.Path, "branch", "--show-current"), "restored")
	everyCall(t, w.sandbox.recorded(), func(call sandbox.SandboxPolicy) bool {
		return call.Mode == "workspace-write" && call.WorkspaceRoot == root
	})
}
