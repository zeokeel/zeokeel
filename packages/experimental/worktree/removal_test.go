// Port of DSH packages/experimental/worktree/tests/removal.spec.ts: safe
// worktree removal — the inspection-and-removal step archive cleanup runs.

package worktree

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
)

// fixtureRead is a Git runner over the fixture's unconfined git, as the
// service's danger-full-access runner behaves.
func fixtureRead(directory string, args []string) (CommandResult, error) {
	out, err := gitErr(directory, args...)
	if err != nil {
		return CommandResult{}, err
	}
	return CommandResult{Stdout: out, ExitCode: 0}, nil
}

// scanText passes each NUL-terminated field of text to onField as the
// streaming runner does; true when it stopped early.
func scanText(text string, onField func(string) bool) bool {
	fields := strings.Split(text, "\x00")
	for _, field := range fields[:len(fields)-1] {
		if !onField(field) {
			return true
		}
	}
	return false
}

// fixtureScan is a streaming runner over the same git; it reads the output
// whole, then passes its fields in order.
func fixtureScan(directory string, args []string, onField func(string) bool) (bool, error) {
	out, err := gitErr(directory, args...)
	if err != nil {
		return false, err
	}
	return scanText(out, onField), nil
}

var fixtureCommands = GitCommands{Read: fixtureRead, Scan: fixtureScan}

type removalFixture struct {
	w        *world
	agent    *agentStub
	worktree CreatedWorktree
	root     string
}

func newRemovalFixture(t *testing.T) *removalFixture {
	t.Helper()
	root := repository(t, "")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	return &removalFixture{w: w, agent: agent, worktree: w.mustCreate(agent, named("archive-me")), root: root}
}

func (f *removalFixture) fs() dshfs.FileSystem {
	fs, _ := cordis.Get(f.w.root, dshfs.Key)
	return fs
}

// remove is the inspection-and-removal step archive cleanup runs, with the
// pool the harness configures; admit nil admits.
func (f *removalFixture) remove(request CreatedWorktree, admit func() bool) (bool, error) {
	if admit == nil {
		admit = func() bool { return true }
	}
	return RemoveCheckout(context.Background(), f.fs(), ".agents/worktrees", RestoreWorktreeRequest(request), fixtureCommands, admit)
}

func (f *removalFixture) mustRemove(t *testing.T, request CreatedWorktree) bool {
	t.Helper()
	removed, err := f.remove(request, nil)
	must(t, err)
	return removed
}

func wantAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("%s still exists (%v)", path, err)
	}
}

func wantPresent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Fatal(err)
	}
}

func TestRemovalRemovesACleanCheckoutPreservesLocalCommitsAndRestoresTheRetainedBranch(t *testing.T) {
	f := newRemovalFixture(t)
	must(t, os.WriteFile(filepath.Join(f.worktree.Path, "local.txt"), []byte("not pushed\n"), 0o644))
	git(t, f.worktree.Path, "add", "local.txt")
	git(t, f.worktree.Path, "commit", "-m", "local commit")
	head := git(t, f.worktree.Path, "rev-parse", "HEAD")
	removed, err := f.remove(f.worktree, func() bool { return false })
	must(t, err)
	if removed {
		t.Fatal("removed without admission")
	}
	wantPresent(t, f.worktree.Path)
	if !f.mustRemove(t, f.worktree) {
		t.Fatal("not removed")
	}
	wantAbsent(t, f.worktree.Path)
	if got := git(t, f.root, "rev-parse", f.worktree.Branch); got != head {
		t.Fatalf("branch at %s", got)
	}
	if strings.Contains(git(t, f.root, "worktree", "list", "--porcelain"), f.worktree.Path) {
		t.Fatal("registration kept")
	}
	restored, err := f.w.restore(f.agent, f.worktree)
	must(t, err)
	if restored != (RestoredWorktree{Path: f.worktree.Path, BranchRecreated: false}) {
		t.Fatalf("restored %+v", restored)
	}
	if got := git(t, f.worktree.Path, "rev-parse", "HEAD"); got != head {
		t.Fatalf("HEAD %s", got)
	}
}

func TestRemovalRetainsChangedFiles(t *testing.T) {
	for _, kind := range []string{"modified", "staged", "untracked"} {
		t.Run(kind, func(t *testing.T) {
			f := newRemovalFixture(t)
			if kind == "untracked" {
				must(t, os.WriteFile(filepath.Join(f.worktree.Path, "new.txt"), []byte("keep"), 0o644))
			} else {
				must(t, os.WriteFile(filepath.Join(f.worktree.Path, "tracked.txt"), []byte("keep\n"), 0o644))
				if kind == "staged" {
					git(t, f.worktree.Path, "add", "tracked.txt")
				}
			}
			if f.mustRemove(t, f.worktree) {
				t.Fatal("removed")
			}
			wantPresent(t, f.worktree.Path)
		})
	}
}

func TestRemovalRemovesACheckoutWhoseOnlyEditsAreHiddenFromGitStatus(t *testing.T) {
	for _, flag := range []string{"assume-unchanged", "skip-worktree"} {
		t.Run(flag, func(t *testing.T) {
			f := newRemovalFixture(t)
			must(t, os.WriteFile(filepath.Join(f.worktree.Path, "tracked.txt"), []byte("hidden edit\n"), 0o644))
			git(t, f.worktree.Path, "update-index", "--"+flag, "tracked.txt")
			if got := git(t, f.worktree.Path, "status", "--porcelain"); got != "" {
				t.Fatalf("status %q", got)
			}
			if !f.mustRemove(t, f.worktree) {
				t.Fatal("not removed")
			}
			wantAbsent(t, f.worktree.Path)
		})
	}
}

var submoduleRefusal = "working trees containing submodules cannot be moved or removed"

func TestRemovalRetainsACheckoutHoldingASubmoduleRepository(t *testing.T) {
	f := newRemovalFixture(t)
	source := repository(t, "")
	git(t, f.worktree.Path, "-c", "protocol.file.allow=always", "submodule", "add", source, "nested")
	git(t, f.worktree.Path, "commit", "-m", "submodule")
	if got := git(t, f.worktree.Path, "status", "--porcelain"); got != "" {
		t.Fatalf("status %q", got)
	}
	if f.mustRemove(t, f.worktree) {
		t.Fatal("removed")
	}
	wantPresent(t, filepath.Join(f.worktree.Path, "nested", "tracked.txt"))
	if _, err := gitErr(f.root, "worktree", "remove", f.worktree.Path); err == nil || !strings.Contains(err.Error(), submoduleRefusal) {
		t.Fatalf("git worktree remove = %v", err)
	}
}

func TestRemovalRemovesACheckoutWhoseSubmoduleWasNeverInitializedThere(t *testing.T) {
	root := repository(t, "")
	source := repository(t, "")
	git(t, root, "-c", "protocol.file.allow=always", "submodule", "add", source, "nested")
	git(t, root, "commit", "-m", "submodule")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	worktree := w.mustCreate(agent, named("archive-me"))
	f := &removalFixture{w: w, agent: agent, worktree: worktree, root: root}
	if got := git(t, worktree.Path, "ls-files", "--stage", "nested"); !regexp.MustCompile(`^160000 `).MatchString(got) {
		t.Fatalf("ls-files %q", got)
	}
	if !f.mustRemove(t, worktree) {
		t.Fatal("not removed")
	}
	wantAbsent(t, worktree.Path)
}

func TestRemovalLeavesACommittedEmbeddedRepositoryToGit(t *testing.T) {
	f := newRemovalFixture(t)
	source := repository(t, "")
	git(t, f.worktree.Path, "clone", source, "nested")
	git(t, f.worktree.Path, "add", "-A")
	git(t, f.worktree.Path, "commit", "-m", "embedded repository")
	if got := git(t, f.worktree.Path, "status", "--porcelain"); got != "" {
		t.Fatalf("status %q", got)
	}
	if _, err := f.remove(f.worktree, nil); err == nil || !strings.Contains(err.Error(), submoduleRefusal) {
		t.Fatalf("remove = %v", err)
	}
	wantPresent(t, filepath.Join(f.worktree.Path, "nested", "tracked.txt"))
}

func TestRemovalRemovesACheckoutThatHoldsOnlyIgnoredFiles(t *testing.T) {
	f := newRemovalFixture(t)
	git(t, f.worktree.Path, "config", "core.excludesFile", filepath.Join(f.worktree.RepositoryRoot, "exclude"))
	must(t, os.WriteFile(filepath.Join(f.worktree.RepositoryRoot, "exclude"), []byte(".env\nnode_modules/\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(f.worktree.Path, ".env"), []byte("private fixture"), 0o644))
	must(t, os.MkdirAll(filepath.Join(f.worktree.Path, "node_modules", "dep"), 0o755))
	must(t, os.WriteFile(filepath.Join(f.worktree.Path, "node_modules", "dep", "index.js"), []byte("module.exports = 1"), 0o644))
	if !f.mustRemove(t, f.worktree) {
		t.Fatal("not removed")
	}
	wantAbsent(t, f.worktree.Path)
	if got := git(t, f.worktree.RepositoryRoot, "rev-parse", f.worktree.Branch); got != f.worktree.BaseCommit {
		t.Fatalf("branch at %s", got)
	}
}

func TestRemovalRetainsAnIneligibleCheckout(t *testing.T) {
	for _, kind := range []string{"locked", "detached", "branch-mismatch", "outside-pool", "missing", "nested-repository"} {
		t.Run(kind, func(t *testing.T) {
			f := newRemovalFixture(t)
			request := f.worktree
			switch kind {
			case "locked":
				git(t, f.root, "worktree", "lock", f.worktree.Path)
			case "detached":
				git(t, f.worktree.Path, "checkout", "--detach")
			case "branch-mismatch":
				git(t, f.worktree.Path, "checkout", "-b", "other-branch")
			case "outside-pool":
				request.Path = f.root
			case "missing":
				git(t, f.root, "worktree", "remove", f.worktree.Path)
			case "nested-repository":
				nested := filepath.Join(f.worktree.Path, "nested")
				must(t, os.Mkdir(nested, 0o755))
				git(t, nested, "init")
			}
			if f.mustRemove(t, request) {
				t.Fatal("removed")
			}
			if got := git(t, f.root, "rev-parse", f.worktree.Branch); got != f.worktree.BaseCommit {
				t.Fatalf("branch at %s", got)
			}
		})
	}
}

func TestRemovalRetainsACheckoutWhenItsStateChangesDuringInspection(t *testing.T) {
	for _, changed := range []string{"repository identity", "registration", "checked-out branch"} {
		t.Run(changed, func(t *testing.T) {
			f := newRemovalFixture(t)
			read := func(directory string, args []string) (CommandResult, error) {
				if changed == "repository identity" && args[0] == "rev-parse" {
					return CommandResult{Stdout: f.worktree.Path}, nil
				}
				if changed == "checked-out branch" && args[0] == "symbolic-ref" {
					return CommandResult{Stdout: "refs/heads/other"}, nil
				}
				return fixtureRead(directory, args)
			}
			listed := func(directory string, args []string, onField func(string) bool) (bool, error) {
				if changed == "registration" && args[0] == "worktree" {
					return scanText("worktree "+f.root+"\x00branch refs/heads/main\x00\x00", onField), nil
				}
				return fixtureScan(directory, args, onField)
			}
			eligible, err := InspectRemoval(context.Background(), f.fs(), ".agents/worktrees", RestoreWorktreeRequest(f.worktree), GitCommands{Read: read, Scan: listed})
			must(t, err)
			if eligible {
				t.Fatal("eligible")
			}
			wantPresent(t, f.worktree.Path)
		})
	}
}

func TestRemovalRestoresOverTheSharedIdentityChecksRejectingATargetOutsideThePool(t *testing.T) {
	f := newRemovalFixture(t)
	git(t, f.root, "worktree", "remove", f.worktree.Path)
	outside := f.worktree
	outside.Path = filepath.Join(f.root, "outside-pool")
	if _, err := f.w.restore(f.agent, outside); err == nil || !strings.Contains(err.Error(), "canonical directory inside the configured pool") {
		t.Fatalf("restore outside = %v", err)
	}
	restored, err := f.w.restore(f.agent, f.worktree)
	must(t, err)
	if restored != (RestoredWorktree{Path: f.worktree.Path, BranchRecreated: false}) {
		t.Fatalf("restored %+v", restored)
	}
}
