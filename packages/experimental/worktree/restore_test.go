// Port of DSH packages/experimental/worktree/tests/worktree.spec.ts, second
// half: restoring removed worktrees and restoration validation.

package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
)

// registered lists the checkout directories Git registers for root, in Git's notation.
func registered(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	for _, line := range strings.Split(git(t, root, "worktree", "list", "--porcelain"), "\n") {
		if rest, ok := strings.CutPrefix(line, "worktree "); ok {
			out = append(out, rest)
		}
	}
	return out
}

// commitIn commits one new file on the branch checked out at checkout.
func commitIn(t *testing.T, checkout, file string) string {
	t.Helper()
	must(t, os.WriteFile(filepath.Join(checkout, file), []byte(file+"\n"), 0o644))
	git(t, checkout, "add", file)
	git(t, checkout, "commit", "-m", file)
	return git(t, checkout, "rev-parse", "HEAD")
}

func TestChecksTheBranchOutAgainAtItsLatestCommitAfterRemovingOnlyItsStaleRegistration(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	created := w.mustCreate(agent, named("topic"))
	tip := commitIn(t, created.Path, "later.txt")
	abandoned := w.mustCreate(w.testAgent(root, "abandoned"), named("abandoned"))
	w.set(agent, root)
	must(t, os.RemoveAll(created.Path))
	must(t, os.RemoveAll(abandoned.Path))

	var phases []string
	restored, err := w.worktrees.Restore(agent, RestoreWorktreeRequest(created), context.Background(), func(phase CreateWorktreePhase) {
		phases = append(phases, phase+":"+map[bool]string{true: "true", false: "false"}[exists(created.Path)])
	})
	must(t, err)
	eq(t, phases, []string{"prepare:false", "checkout:true"})
	eq(t, restored, RestoredWorktree{Path: created.Path, BranchRecreated: false})
	eq(t, git(t, created.Path, "symbolic-ref", "--short", "HEAD"), "topic")
	eq(t, git(t, created.Path, "rev-parse", "HEAD"), tip)
	eq(t, contents(t, filepath.Join(created.Path, "later.txt")), "later.txt\n")
	eq(t, git(t, created.Path, "status", "--porcelain"), "")
	eq(t, registered(t, root), []string{gitPath(root), gitPath(abandoned.Path), gitPath(created.Path)})
	if !strings.Contains(git(t, root, "branch", "--list", "abandoned"), "abandoned") {
		t.Fatal("abandoned branch removed")
	}
	eq(t, w.cwd(agent), root)
}

func TestFindsTheStaleRegistrationWhenTheWorktreeListingExceedsMaxOutputBytes(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, map[string]any{"maxOutputBytes": 1_024}, "")
	agent := w.testAgent(root)
	created := w.mustCreate(agent, named("topic"))
	w.set(agent, root)
	for index := range 8 {
		git(t, root, "worktree", "add", "--detach", filepath.Join(root, ".agents/worktrees", "extra-"+string(rune('0'+index))))
	}
	if len(git(t, root, "worktree", "list", "--porcelain", "-z")) <= 1_024 {
		t.Fatal("listing too short")
	}
	must(t, os.RemoveAll(created.Path))

	restored, err := w.restore(agent, created)
	must(t, err)
	eq(t, restored, RestoredWorktree{Path: created.Path})
	eq(t, git(t, created.Path, "symbolic-ref", "--short", "HEAD"), "topic")
	found := false
	for _, path := range registered(t, root) {
		found = found || path == gitPath(created.Path)
	}
	eq(t, found, true)
}

func TestCreatesADeletedBranchAgainAtItsBaseCommitWithoutTheCommitsItHadGained(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	created := w.mustCreate(agent, named("topic"))
	commitIn(t, created.Path, "later.txt")
	commitIn(t, root, "advanced.txt")
	git(t, root, "worktree", "remove", "--force", created.Path)
	git(t, root, "branch", "-D", "topic")

	restored, err := w.restore(agent, created)
	must(t, err)
	eq(t, restored, RestoredWorktree{Path: created.Path, BranchRecreated: true})
	eq(t, git(t, root, "rev-parse", "topic"), created.BaseCommit)
	eq(t, git(t, created.Path, "symbolic-ref", "--short", "HEAD"), "topic")
	eq(t, contents(t, filepath.Join(created.Path, "tracked.txt")), "initial\n")
	eq(t, exists(filepath.Join(created.Path, "later.txt")), false)
	eq(t, exists(filepath.Join(created.Path, "advanced.txt")), false)
	eq(t, w.cwd(agent), created.Path)
}

func TestRefusesADirectoryThatExistsBeforeRunningAnyCommand(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	created := w.mustCreate(agent, named("topic"))
	spawned := w.subprocess.spawns()
	_, err := w.restore(agent, created)
	wantCode(t, err, WORKTREE_ALREADY_EXISTS, "")
	eq(t, err.Error(), "worktree path already exists: "+created.Path)
	eq(t, w.subprocess.spawns(), spawned)
}

func TestRejectsAnUnavailableRecordedBaseBeforeAllocatingFilesOrRemovingRegistrations(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	path := filepath.Join(root, ".agents/worktrees/vanished")
	request := RestoreWorktreeRequest{Path: path, Branch: "vanished", BaseCommit: strings.Repeat("f", 40), RepositoryRoot: root}
	_, err := w.worktrees.Restore(agent, request, context.Background(), nil)
	wantCode(t, err, WORKTREE_COMMAND_FAILED, "worktree command failed")
	eq(t, exists(path), false)
	eq(t, git(t, root, "branch", "--list", "vanished"), "")
	eq(t, w.cwd(agent), root)
}

// DSH also cancels with the plain string reason 'caller stopped'; a Go
// cancellation cause is always an error, so both variants are error causes.
func TestRetainsTheCancellationReasonWhenRestorationIsCancelledBeforeItsAllocationStarts(t *testing.T) {
	for _, reason := range []error{errors.New("caller stopped"), context.Canceled} {
		t.Run(reason.Error(), func(t *testing.T) {
			root := repository(t, "")
			w := harness(t, root, nil, "")
			agent := w.testAgent(root)
			created := w.mustCreate(agent, named("topic"))
			must(t, os.RemoveAll(created.Path))
			control, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			w.subprocess.onResolve(func(_ context.Context, command string, _ map[string]string, next func() (string, error)) (string, error) {
				if command == "node" {
					cancel(reason)
				}
				return next()
			})
			_, err := w.worktrees.Restore(agent, RestoreWorktreeRequest(created), control, nil)
			if !errors.Is(err, reason) {
				t.Fatalf("err = %v", err)
			}
			eq(t, err.Error(), "Could not restore worktree topic at "+created.Path+". Any created checkout and branch are retained. "+reason.Error())
			eq(t, exists(created.Path), false)
		})
	}
}

func TestRejectsACancelledRestorationAndEveryRestorationAfterDisposalBeforeRunningAnyCommand(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	request := RestoreWorktreeRequest{
		Path: filepath.Join(root, ".agents/worktrees/topic"), Branch: "topic", BaseCommit: git(t, root, "rev-parse", "HEAD"), RepositoryRoot: root,
	}
	service := w.worktrees
	spawned := w.subprocess.spawns()
	_, err := service.Restore(agent, request, cancelled(errors.New("cancelled")), nil)
	if err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("err = %v", err)
	}
	must(t, w.fiber.Dispose())
	_, err = service.Restore(agent, request, context.Background(), nil)
	wantCode(t, err, WORKTREE_UNAVAILABLE, "")
	eq(t, err.Error(), "worktree service disposed")
	eq(t, w.subprocess.spawns(), spawned)
	eq(t, readdir(t, root), []string{".git", "tracked.txt"})
}

func TestRejectsAnInvalidRestorationBeforeMutatingTheRepository(t *testing.T) {
	for _, kind := range []string{"outside", "traversal", "branch", "unsafe-branch", "commit", "root", "nested-root"} {
		t.Run(kind, func(t *testing.T) {
			root := repository(t, "")
			w := harness(t, root, nil, "")
			agent := w.testAgent(root)
			created := w.mustCreate(agent, named("topic"))
			must(t, os.RemoveAll(created.Path))
			before := git(t, root, "worktree", "list", "--porcelain")
			request := RestoreWorktreeRequest(created)
			switch kind {
			case "outside":
				request.Path = filepath.Join(root, "outside")
			case "traversal":
				request.Path = root + "/.agents/worktrees/../../outside"
			case "branch":
				request.Branch = "bad name"
			case "unsafe-branch":
				request.Branch = "../topic"
			case "commit":
				request.BaseCommit = "HEAD"
			case "root":
				request.RepositoryRoot = filepath.Join(root, ".agents")
			case "nested-root":
				request.RepositoryRoot = filepath.Join(root, ".agents")
				request.Path = filepath.Join(request.RepositoryRoot, ".agents/worktrees/topic")
			}
			_, err := w.worktrees.Restore(agent, request, context.Background(), nil)
			wantCode(t, err, WORKTREE_INVALID_ARGUMENT, "")
			eq(t, git(t, root, "worktree", "list", "--porcelain"), before)
			eq(t, exists(created.Path), false)
			eq(t, exists(filepath.Join(root, "outside")), false)
		})
	}
}

func TestPreservesALockedMissingWorktreeRegistration(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	created := w.mustCreate(agent, named("topic"))
	git(t, root, "worktree", "lock", created.Path)
	must(t, os.RemoveAll(created.Path))
	before := git(t, root, "worktree", "list", "--porcelain")
	_, err := w.restore(agent, created)
	wantCode(t, err, WORKTREE_LOCKED, "worktree is locked")
	eq(t, git(t, root, "worktree", "list", "--porcelain"), before)
}

func TestRejectsARestorePathRedirectedOutsideThePoolByASymlink(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	created := w.mustCreate(agent, named("topic"))
	must(t, os.RemoveAll(created.Path))
	outside := filepath.Join(root, "outside")
	link := filepath.Join(root, ".agents/worktrees/redirect")
	must(t, os.Mkdir(outside, 0o755))
	must(t, os.Symlink(outside, link))
	before := git(t, root, "worktree", "list", "--porcelain")
	request := created
	request.Path = filepath.Join(link, "topic")
	_, err := w.restore(agent, request)
	wantCode(t, err, WORKTREE_INVALID_ARGUMENT, "configured pool")
	eq(t, readdir(t, outside), []string{})
	eq(t, git(t, root, "worktree", "list", "--porcelain"), before)
}

func TestDoesNotRemoveARegistrationWhenItsDirectoryReappearsDuringRestorationValidation(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	created := w.mustCreate(agent, named("topic"))
	must(t, os.RemoveAll(created.Path))
	target, err := w.fs.FileSystem.Resolve(context.Background(), created.Path, dshfs.ResolveOptions{})
	must(t, err)
	var mu sync.Mutex
	targetReads := 0
	w.fs.onResolve(func(_ string, resolved dshfs.FsTarget) {
		mu.Lock()
		defer mu.Unlock()
		if resolved.TargetKey == target.TargetKey {
			targetReads++
			if targetReads == 2 {
				_ = os.Mkdir(created.Path, 0o755)
			}
		}
	})
	_, err = w.restore(agent, created)
	if err == nil || !strings.Contains(err.Error(), "worktree path already exists") {
		t.Fatalf("err = %v", err)
	}
	mu.Lock()
	eq(t, targetReads, 2)
	mu.Unlock()
	if !strings.Contains(git(t, root, "worktree", "list", "--porcelain"), "worktree "+gitPath(created.Path)) {
		t.Fatal("registration removed")
	}
}
