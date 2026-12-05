// Port of DSH packages/experimental/sandbox-policy-git/tests/sandbox.spec.ts:
// the grant under the local process sandbox — Git in a linked worktree writes
// its repository, and a forged pointer gains nothing.

package sandboxpolicygit

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
)

// TestMain lets the test binary act as the Landlock launcher the way the
// zeokeel binary does (apps/cli Run → HiddenCommand).
func TestMain(m *testing.M) {
	if code, handled := sandboxlocal.HiddenCommand(os.Args[1:], os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

var denied = regexp.MustCompile(`(?i)permission denied|operation not permitted|read-only file system`)

// sandboxUsable probes the local sandbox once (DSH `describe.skipIf(!sandboxUsable)`).
func sandboxUsable(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("the process sandbox grant applies on Linux and macOS")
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

// sandboxMounted keeps repositories in the source tree: temporary directories
// are writable under `workspace-write` by themselves.
func sandboxMounted(t *testing.T, additional func(base string) []string) (*world, string, string) {
	t.Helper()
	sandboxUsable(t)
	cwd, err := os.Getwd()
	mustDo(t, err)
	base, repo := scratch(t, cwd)
	var roots []string
	if additional != nil {
		roots = additional(base)
	}
	w := compose(t, base, roots...)
	mount(t, w.root, &sandboxlocal.Plugin{}, nil)
	w.plugin()
	return w, base, repo
}

// confined runs argv in cwd confined by the Session's current policy.
func confined(t *testing.T, w *world, agent coreagent.Agent, cwd string, argv ...string) error {
	t.Helper()
	policy, err := w.policy.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: agent.Session()})
	mustDo(t, err)
	if policy.Mode != "workspace-write" {
		t.Fatalf("unexpected mode %s", policy.Mode)
	}
	provider, _ := cordis.Get(w.root, sandbox.Key)
	wrapped, err := provider.Confine(context.Background(), argv, policy)
	mustDo(t, err)
	command := exec.Command(wrapped.Argv[0], wrapped.Argv[1:]...)
	command.Dir = cwd
	command.Env = gitEnv()
	out, err := command.CombinedOutput()
	if err != nil {
		return errors.New(err.Error() + ": " + string(out))
	}
	return nil
}

var commitArgv = []string{"git", "-c", "core.hooksPath=/dev/null", "commit", "-q", "--allow-empty", "-m", "from the worktree"}

// writeArgv writes "written\n" to the path appended after it (DSH: a Node one-liner).
var writeArgv = []string{"sh", "-c", `printf 'written\n' > "$1"`, "sh"}

func TestLetsASessionCommitInItsWorktreeAndNoLongerOnceItWorksElsewhere(t *testing.T) {
	w, base, repo := sandboxMounted(t, nil)
	linked := worktree(t, repo, base, "linked")
	mustDo(t, os.Mkdir(filepath.Join(base, "elsewhere"), 0o755))
	agent, _ := w.announced(linked, "committing", false)

	mustDo(t, confined(t, w, agent, linked, commitArgv...))
	if got := runGit(t, linked, "log", "-1", "--format=%s"); got != "from the worktree" {
		t.Fatalf("log = %q", got)
	}

	_, err := w.set(agent, filepath.Join(base, "elsewhere"))
	mustDo(t, err)
	if err := confined(t, w, agent, linked, commitArgv...); err == nil || !denied.MatchString(err.Error()) {
		t.Fatalf("commit elsewhere = %v", err)
	}
	if got := runGit(t, linked, "rev-list", "--count", "HEAD"); got != "2" {
		t.Fatalf("count = %q", got)
	}
}

func TestLeavesARepositoryUnwritableForAForgedPointerToAnotherAdministrationDirectory(t *testing.T) {
	w, base, repo := sandboxMounted(t, nil)
	worktree(t, repo, base, "victim")
	thief := filepath.Join(base, "thief")
	mustDo(t, os.Mkdir(thief, 0o755))
	write(t, filepath.Join(thief, ".git"), "gitdir: "+filepath.Join(repo, ".git", "worktrees", "victim")+"\n")
	agent, _ := w.announced(thief, "forging", false)

	equalRoots(t, w.extraRoots(agent))
	mustDo(t, confined(t, w, agent, thief, append(append([]string{}, writeArgv...), filepath.Join(thief, "inside.txt"))...))
	if err := confined(t, w, agent, thief, append(append([]string{}, writeArgv...), filepath.Join(repo, ".git", "forged"))...); err == nil || !denied.MatchString(err.Error()) {
		t.Fatalf("forged write = %v", err)
	}
}

func TestLeavesTheParentUnwritableWhenThePointerFilesLieInAGrantedDirectory(t *testing.T) {
	w, base, _ := sandboxMounted(t, func(base string) []string {
		return []string{filepath.Join(base, "code", "worktrees", "granted")}
	})
	parent := filepath.Join(base, "code")
	granted := filepath.Join(parent, "worktrees", "granted")
	root := filepath.Join(base, "project")
	mkdirAll(t, granted)
	mustDo(t, os.Mkdir(root, 0o755))
	write(t, filepath.Join(root, ".git"), "gitdir: "+granted+"\n")
	write(t, filepath.Join(granted, "commondir"), "../..\n")
	write(t, filepath.Join(granted, "gitdir"), filepath.Join(root, ".git")+"\n")
	agent, _ := w.announced(root, "granted-elsewhere", false)

	equalRoots(t, w.extraRoots(agent), granted)
	mustDo(t, confined(t, w, agent, root, append(append([]string{}, writeArgv...), filepath.Join(granted, "inside.txt"))...))
	if err := confined(t, w, agent, root, append(append([]string{}, writeArgv...), filepath.Join(parent, "outside.txt"))...); err == nil || !denied.MatchString(err.Error()) {
		t.Fatalf("outside write = %v", err)
	}
}
