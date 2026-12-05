// Port of DSH packages/experimental/worktree/tests/worktree.spec.ts:
// creating and entering retained worktrees, and fetching the remote base
// branch first. Restoration lives in restore_test.go.

package worktree

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
)

func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func readdir(t *testing.T, path string) []string {
	t.Helper()
	entries, err := os.ReadDir(path)
	must(t, err)
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func recordIndex(events []session.SessionEvent, kind string) int {
	return slices.IndexFunc(events, func(event session.SessionEvent) bool { return event.Type == kind })
}

func countRecords(events []session.SessionEvent, kind string) int {
	count := 0
	for _, event := range events {
		if event.Type == kind {
			count++
		}
	}
	return count
}

// recordData decodes a plugin record's data as plain JSON.
func recordData(t *testing.T, event session.SessionEvent) any {
	t.Helper()
	record, ok := session.PluginRecordOf(event)
	if !ok {
		t.Fatalf("event %s is not a plugin record", event.Type)
	}
	raw, err := json.Marshal(record.Data)
	must(t, err)
	var out any
	must(t, json.Unmarshal(raw, &out))
	return out
}

func asJSON(t *testing.T, value any) any {
	t.Helper()
	raw, err := json.Marshal(value)
	must(t, err)
	var out any
	must(t, json.Unmarshal(raw, &out))
	return out
}

func exited(created CreatedWorktree) ExitedWorktree {
	return ExitedWorktree{Path: created.Path, Branch: &created.Branch, BaseCommit: &created.BaseCommit, RepositoryRoot: created.RepositoryRoot}
}

func exitedEntry(entered EnteredWorktree) ExitedWorktree {
	return ExitedWorktree{Path: entered.Path, Branch: entered.Branch, RepositoryRoot: entered.RepositoryRoot}
}

func (w *world) exit(agent *agentStub) (ExitedWorktree, error) {
	return w.worktrees.Exit(agent, context.Background())
}

func (w *world) mustExit(agent *agentStub) ExitedWorktree {
	w.t.Helper()
	left, err := w.exit(agent)
	must(w.t, err)
	return left
}

func (w *world) enter(agent *agentStub, name string) (EnteredWorktree, error) {
	return w.worktrees.Enter(agent, EnterWorktreeRequest{Name: name}, context.Background())
}

func (w *world) set(agent *agentStub, path string) {
	w.t.Helper()
	_, err := w.directories.Set(context.Background(), agent, path)
	must(w.t, err)
}

// failSet makes the next Host move of agent to a directory other than its
// current one fail with failure (DSH `vi.spyOn(ctx.workingDirectory,
// 'set').mockRejectedValueOnce`); before runs first.
func (w *world) failSet(agent *agentStub, failure func() error, before func()) {
	w.t.Helper()
	var once sync.Once
	_, err := workingdirectory.OnAccess(w.root, func(c context.Context, request workingdirectory.AccessRequest, next func() (string, error)) (string, error) {
		fired := false
		if request.Agent == agent && request.Path != nil {
			once.Do(func() { fired = true })
		}
		if !fired {
			return next()
		}
		if before != nil {
			before()
		}
		return "", failure()
	})
	must(w.t, err)
}

func cancelled(cause error) context.Context {
	c, cancel := context.WithCancelCause(context.Background())
	cancel(cause)
	return c
}

func gitPath(path string) string { return filepath.ToSlash(path) }

func TestPinsHEADPreservesSourceEditsAndEntersTheNewBranch(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	baseCommit := git(t, root, "rev-parse", "HEAD")
	must(t, os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("staged\n"), 0o644))
	git(t, root, "add", "tracked.txt")
	must(t, os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("unstaged\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(root, "untracked.txt"), []byte("local\n"), 0o644))
	before := git(t, root, "status", "--porcelain")

	result := w.mustCreate(agent, named("topic"))
	eq(t, result, CreatedWorktree{Path: filepath.Join(root, ".agents/worktrees/topic"), Branch: "topic", BaseCommit: baseCommit, RepositoryRoot: root})
	eq(t, w.cwd(agent), result.Path)
	events := agent.Session().Events()
	created := recordIndex(events, CreatedRecord)
	if created <= recordIndex(events, workingdirectory.EventWorkspaceRootChange) {
		t.Fatalf("record %d before the directory change", created)
	}
	eq(t, recordData(t, events[created]), asJSON(t, result))
	eq(t, git(t, result.Path, "symbolic-ref", "--short", "HEAD"), "topic")
	eq(t, contents(t, filepath.Join(result.Path, "tracked.txt")), "initial\n")
	eq(t, git(t, root, "show", ":tracked.txt"), "staged")
	eq(t, contents(t, filepath.Join(root, "tracked.txt")), "unstaged\n")
	eq(t, git(t, root, "status", "--porcelain"), before)
	eq(t, contents(t, filepath.Join(root, ".agents/worktrees/.gitignore")), "*\n")
	eq(t, git(t, root, "check-ignore", ".agents/worktrees/.gitignore"), ".agents/worktrees/.gitignore")

	eq(t, w.mustExit(agent), exited(result))
	eq(t, w.cwd(agent), root)
	eq(t, git(t, root, "rev-parse", "topic"), baseCommit)
	eq(t, contents(t, filepath.Join(result.Path, "tracked.txt")), "initial\n")
}

func TestExitsANestedWorktreeToTheWorktreeItWasCreatedInThenToTheSource(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	outer := w.mustCreate(agent, named("outer"))
	inner := w.mustCreate(agent, named("inner"))
	eq(t, inner.RepositoryRoot, outer.Path)

	left, err := w.worktrees.Exit(agent, context.Background())
	must(t, err)
	eq(t, left, exited(inner))
	eq(t, w.cwd(agent), outer.Path)
	eq(t, w.mustExit(agent), exited(outer))
	eq(t, w.cwd(agent), root)
	_, err = w.exit(agent)
	wantCode(t, err, WORKTREE_NOT_ENTERED, "")
	eq(t, err.Error(), "cannot exit a worktree: no recorded worktree contains the working directory "+jsonString(root))
	eq(t, exists(inner.Path), true)
	eq(t, git(t, root, "rev-parse", "--verify", "refs/heads/inner"), inner.BaseCommit)
}

func TestExitsAWorktreeFromOneOfItsSubdirectories(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	created := w.mustCreate(agent, named("topic"))
	must(t, os.Mkdir(filepath.Join(created.Path, "src"), 0o755))
	w.set(agent, filepath.Join(created.Path, "src"))
	eq(t, w.mustExit(agent), exited(created))
	eq(t, w.cwd(agent), root)
}

func TestEntersAnExistingWorktreeOfThePoolByNameAndExitsToItsSource(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	path := filepath.Join(root, ".agents/worktrees/other")
	git(t, root, "worktree", "add", "-b", "other", path)
	must(t, os.WriteFile(filepath.Join(path, "local.txt"), []byte("kept\n"), 0o644))
	before := git(t, root, "worktree", "list", "--porcelain")

	entered, err := w.worktrees.Enter(agent, EnterWorktreeRequest{Name: "other"}, context.Background())
	must(t, err)
	eq(t, entered, EnteredWorktree{Path: path, Branch: ptr("other"), RepositoryRoot: root})
	eq(t, w.cwd(agent), path)
	events := agent.Session().Events()
	record := recordIndex(events, EnteredRecord)
	if record <= recordIndex(events, workingdirectory.EventWorkspaceRootChange) {
		t.Fatalf("record %d before the directory change", record)
	}
	eq(t, recordData(t, events[record]), asJSON(t, entered))
	eq(t, recordIndex(events, CreatedRecord), -1)
	eq(t, git(t, root, "worktree", "list", "--porcelain"), before)
	eq(t, contents(t, filepath.Join(path, "local.txt")), "kept\n")

	eq(t, w.mustExit(agent), exitedEntry(entered))
	eq(t, w.cwd(agent), root)
	_, err = w.exit(agent)
	wantCode(t, err, WORKTREE_NOT_ENTERED, "")
}

func TestEntersAWorktreeAgainAfterLeavingItAndLetsAnotherSessionEnterIt(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	created := w.mustCreate(agent, named("topic"))
	w.mustExit(agent)
	entered := EnteredWorktree{Path: created.Path, Branch: ptr("topic"), RepositoryRoot: root}
	again, err := w.enter(agent, "topic")
	must(t, err)
	eq(t, again, entered)
	_, err = w.enter(agent, "topic")
	wantCode(t, err, WORKTREE_NOT_FOUND, "")
	eq(t, w.cwd(agent), created.Path)
	eq(t, w.mustExit(agent), exited(created))

	other := w.testAgent(root, "second-session")
	_, err = w.enter(other, "topic")
	must(t, err)
	w.mustExit(other)
	_, err = w.enter(other, "topic")
	must(t, err)
	eq(t, countRecords(other.Session().Events(), EnteredRecord), 2)
	eq(t, w.mustExit(other), exitedEntry(entered))
	eq(t, w.cwd(other), root)
}

func TestEntersADetachedWorktreeAndANestedWorktreeOnlyFromItsCheckout(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	detached := filepath.Join(root, ".agents/worktrees/detached")
	git(t, root, "worktree", "add", "--detach", detached)
	entered, err := w.enter(agent, "detached")
	must(t, err)
	eq(t, entered, EnteredWorktree{Path: detached, RepositoryRoot: root})
	if raw, _ := json.Marshal(entered); strings.Contains(string(raw), "branch") {
		t.Fatalf("entry carries a branch: %s", raw)
	}
	w.mustExit(agent)

	outer := w.mustCreate(agent, named("outer"))
	inner := w.mustCreate(agent, named("inner"))
	w.mustExit(agent)
	_, err = w.enter(agent, "outer")
	wantCode(t, err, WORKTREE_NOT_FOUND, "")
	eq(t, err.Error(), `cannot enter worktree "outer": `+filepath.Join(outer.Path, ".agents/worktrees")+" holds no registered worktree of that name")
	nested, err := w.enter(agent, "inner")
	must(t, err)
	eq(t, nested, EnteredWorktree{Path: inner.Path, Branch: ptr("inner"), RepositoryRoot: outer.Path})
	eq(t, w.mustExit(agent), exited(inner))
	eq(t, w.cwd(agent), outer.Path)
}

func TestRefusesANameOutsideThePoolAnUnregisteredDirectoryAndALinkLeavingThePool(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	pool := filepath.Join(root, ".agents/worktrees")
	must(t, os.MkdirAll(filepath.Join(pool, "plain"), 0o755))
	outside := filepath.Join(root, "elsewhere")
	git(t, root, "worktree", "add", "-b", "elsewhere", outside)
	must(t, os.Symlink(outside, filepath.Join(pool, "redirect")))

	for _, name := range []string{"", ".", "..", "../elsewhere", "plain/../redirect", "/elsewhere", `a\b`, "c:d"} {
		_, err := w.enter(agent, name)
		wantCode(t, err, WORKTREE_INVALID_ARGUMENT, "")
		eq(t, err.Error(), "worktree name must be a relative path inside the worktree pool")
	}
	for _, name := range []string{"missing", "plain", "redirect"} {
		_, err := w.enter(agent, name)
		wantCode(t, err, WORKTREE_NOT_FOUND, "")
		eq(t, err.Error(), "cannot enter worktree "+jsonString(name)+": "+pool+" holds no registered worktree of that name")
	}
	eq(t, w.cwd(agent), root)
	for _, event := range agent.Session().Events() {
		if _, record := session.PluginRecordOf(event); record || event.Type == workingdirectory.EventWorkspaceRootChange {
			t.Fatalf("unexpected event %s", event.Type)
		}
	}
}

func TestRejectsAnEntryCancelledBeforeItStartsAndEveryEntryAfterDisposal(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	git(t, root, "worktree", "add", "-b", "other", filepath.Join(root, ".agents/worktrees/other"))
	_, err := w.worktrees.Enter(agent, EnterWorktreeRequest{Name: "other"}, cancelled(errors.New("caller left")))
	if err == nil || !strings.Contains(err.Error(), "caller left") {
		t.Fatalf("err = %v", err)
	}
	eq(t, w.cwd(agent), root)
	must(t, w.fiber.Dispose())
	_, err = w.enter(agent, "other")
	wantCode(t, err, WORKTREE_UNAVAILABLE, "")
	eq(t, err.Error(), "worktree service disposed")
}

func TestRejectsAnExitCancelledBeforeItStartsAndEveryExitAfterDisposal(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	created := w.mustCreate(agent, named("topic"))
	_, err := w.worktrees.Exit(agent, cancelled(errors.New("caller left")))
	if err == nil || !strings.Contains(err.Error(), "caller left") {
		t.Fatalf("err = %v", err)
	}
	eq(t, w.cwd(agent), created.Path)
	must(t, w.fiber.Dispose())
	_, err = w.exit(agent)
	wantCode(t, err, WORKTREE_UNAVAILABLE, "")
	eq(t, err.Error(), "worktree service disposed")
}

func TestReportsThePrepareStageThenTheCheckoutStageBeforeEachBegins(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	var phases []string
	result, err := w.worktrees.Create(agent, named("staged"), context.Background(), func(phase CreateWorktreePhase) {
		phases = append(phases, phase+":"+map[bool]string{true: "true", false: "false"}[w.cwd(agent) == root])
	})
	must(t, err)
	eq(t, phases, []string{"prepare:true", "checkout:true"})
	eq(t, w.cwd(agent), result.Path)
}

func TestUsesCurrentCwdForRepositoryDiscoveryAndAcceptsAnAnnotatedTag(t *testing.T) {
	original := repository(t, "")
	root := repository(t, "")
	must(t, os.Mkdir(filepath.Join(root, "nested"), 0o755))
	git(t, root, "tag", "-a", "baseline", "-m", "baseline")
	baseCommit := git(t, root, "rev-parse", "HEAD")
	must(t, os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("later\n"), 0o644))
	git(t, root, "commit", "-am", "later")
	w := harness(t, original, nil, "")
	agent := w.testAgent(original)
	w.set(agent, filepath.Join(root, "nested"))

	result := w.mustCreate(agent, CreateWorktreeRequest{Name: ptr("topic/nested"), From: ptr("baseline")})
	eq(t, result, CreatedWorktree{Path: filepath.Join(root, ".agents/worktrees/topic/nested"), Branch: "topic/nested", BaseCommit: baseCommit, RepositoryRoot: root})
	eq(t, contents(t, filepath.Join(result.Path, "tracked.txt")), "initial\n")
	eq(t, git(t, original, "branch", "--list", "topic/nested"), "")
}

func TestKeepsExistingPoolFilesAndHonorsConfiguredLocationAndPrefix(t *testing.T) {
	root := repository(t, "")
	must(t, os.Mkdir(filepath.Join(root, "checkouts"), 0o755))
	must(t, os.WriteFile(filepath.Join(root, "checkouts/.gitignore"), []byte("custom\n"), 0o644))
	w := harness(t, root, map[string]any{"directory": "checkouts", "namePrefix": "task-"}, "")
	agent := w.testAgent(root)
	created := w.mustCreate(agent, CreateWorktreeRequest{})
	if !regexp.MustCompile(`^task-[0-9a-f]{8}$`).MatchString(created.Branch) {
		t.Fatalf("branch %q", created.Branch)
	}
	eq(t, created.Path, filepath.Join(root, "checkouts", created.Branch))
	eq(t, contents(t, filepath.Join(root, "checkouts/.gitignore")), "custom\n")
}

func TestNamesAGeneratedWorktreeAfterTheUUIDInTheSessionID(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root, "session-6B1F02C4-61de-44ee-813f-1191894bc2c5")
	created := w.mustCreate(agent, CreateWorktreeRequest{})
	if !regexp.MustCompile(`^dsh-6b1f02c4-[0-9a-f]{4}$`).MatchString(created.Branch) {
		t.Fatalf("branch %q", created.Branch)
	}
	eq(t, created.Path, filepath.Join(root, ".agents/worktrees", created.Branch))
}

func TestCreatesFromALinkedCheckoutUsingItsOwnCommitAndDefaultPool(t *testing.T) {
	root := repository(t, "")
	linked := filepath.Join(root, "linked")
	git(t, root, "worktree", "add", "-b", "linked", linked)
	must(t, os.WriteFile(filepath.Join(linked, "tracked.txt"), []byte("linked revision\n"), 0o644))
	git(t, linked, "commit", "-am", "linked revision")
	baseCommit := git(t, linked, "rev-parse", "HEAD")
	w := harness(t, linked, nil, "")
	agent := w.testAgent(linked)

	result := w.mustCreate(agent, named("from-linked"))

	eq(t, result, CreatedWorktree{Path: filepath.Join(linked, ".agents/worktrees/from-linked"), Branch: "from-linked", BaseCommit: baseCommit, RepositoryRoot: linked})
	eq(t, contents(t, filepath.Join(result.Path, "tracked.txt")), "linked revision\n")
	eq(t, contents(t, filepath.Join(root, "tracked.txt")), "initial\n")
	eq(t, git(t, result.Path, "symbolic-ref", "--short", "HEAD"), "from-linked")
	eq(t, git(t, linked, "symbolic-ref", "--short", "HEAD"), "linked")
	if !strings.Contains(git(t, root, "worktree", "list", "--porcelain"), "worktree "+gitPath(result.Path)) {
		t.Fatal("checkout not registered")
	}
	eq(t, w.cwd(agent), result.Path)
}

func TestRefusesARegularFileAtThePoolPathWithoutReplacingItOrCreatingABranch(t *testing.T) {
	for _, stage := range []string{"preflight", "allocation"} {
		t.Run(stage, func(t *testing.T) {
			root := repository(t, "")
			pool := filepath.Join(root, "checkouts")
			w := harness(t, root, map[string]any{"directory": "checkouts"}, "")
			agent := w.testAgent(root)
			if stage == "preflight" {
				must(t, os.WriteFile(pool, []byte("retain this file\n"), 0o644))
			} else {
				// Other services inspect paths during creation too; only the service's check of the new checkout path is hooked.
				w.fs.onLstat(func(path string, _ *dshfs.FsPathInfo) {
					if filepath.Base(path) == "blocked" {
						_ = os.WriteFile(pool, []byte("retain this file\n"), 0o644)
					}
				})
			}
			want := map[string]string{"preflight": "a parent path segment is not a directory", "allocation": "EEXIST"}[stage]
			_, err := w.create(agent, named("blocked"))
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v", err)
			}
			eq(t, contents(t, pool), "retain this file\n")
			eq(t, git(t, root, "branch", "--list", "blocked"), "")
			var listed []string
			for _, line := range strings.Split(git(t, root, "worktree", "list", "--porcelain"), "\n") {
				if strings.HasPrefix(line, "worktree ") {
					listed = append(listed, line)
				}
			}
			eq(t, listed, []string{"worktree " + gitPath(root)})
			eq(t, w.cwd(agent), root)
		})
	}
}

func TestKeepsTheResolvedCommitWhenHEADAdvancesBeforeCheckoutAllocation(t *testing.T) {
	root := repository(t, "")
	baseCommit := git(t, root, "rev-parse", "HEAD")
	w := harness(t, root, nil, "")
	w.fs.onLstat(func(path string, _ *dshfs.FsPathInfo) {
		if filepath.Base(path) == "pinned" {
			_ = os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("advanced\n"), 0o644)
			_, _ = gitErr(root, "commit", "-am", "advance")
		}
	})
	result := w.mustCreate(w.testAgent(root), named("pinned"))
	eq(t, result.BaseCommit, baseCommit)
	if git(t, root, "rev-parse", "HEAD") == baseCommit {
		t.Fatal("HEAD did not advance")
	}
	eq(t, contents(t, filepath.Join(result.Path, "tracked.txt")), "initial\n")
}

func fileURL(path string) string {
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
}

func TestRefusesMissingPartialCloneObjectsWithoutFetching(t *testing.T) {
	source := repository(t, "")
	git(t, source, "config", "uploadpack.allowFilter", "true")
	partial := filepath.Join(source, "partial")
	git(t, source, "clone", "--filter=blob:none", "--no-checkout", fileURL(source), partial)
	missing := git(t, partial, "rev-list", "--objects", "--missing=print", "HEAD")
	count := 0
	for _, line := range strings.Split(missing, "\n") {
		if strings.HasPrefix(line, "?") {
			count++
		}
	}
	eq(t, count, 1)
	w := harness(t, partial, nil, "")
	agent := w.testAgent(partial)

	_, err := w.create(agent, named("local-only"))
	wantCode(t, err, WORKTREE_COMMAND_FAILED, "worktree command failed")

	eq(t, git(t, partial, "rev-list", "--objects", "--missing=print", "HEAD"), missing)
	eq(t, w.cwd(agent), partial)
}

func TestAbortsPendingCommandsAndWaitsForThemBeforeServiceDisposalCompletes(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	service := w.worktrees
	entered := make(chan context.Context, 1)
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	var first sync.Once
	w.subprocess.onResolve(func(c context.Context, command string, env map[string]string, next func() (string, error)) (string, error) {
		hooked := false
		first.Do(func() { hooked = true })
		if !hooked {
			return next()
		}
		if c == nil {
			return "", errors.New("worktree commands require cancellation")
		}
		entered <- c
		<-release
		if err := aborted(c); err != nil {
			return "", err
		}
		return next()
	})
	agent := w.testAgent(root)
	result := make(chan error, 1)
	go func() {
		_, err := service.Create(agent, named("cancelled"), context.Background(), nil)
		result <- err
	}()
	signal := <-entered
	disposed := make(chan struct{})
	go func() {
		_ = w.fiber.Dispose()
		close(disposed)
	}()
	select {
	case <-signal.Done():
	case <-disposed:
		t.Fatal("disposal completed before the command was aborted")
	case <-time.After(10 * time.Second):
		t.Fatal("command not aborted")
	}
	select {
	case <-disposed:
		t.Fatal("disposal completed before the command settled")
	case <-time.After(50 * time.Millisecond):
	}
	once.Do(func() { close(release) })
	err := <-result
	wantCode(t, err, WORKTREE_UNAVAILABLE, "")
	eq(t, err.Error(), "worktree service disposed")
	<-disposed
	eq(t, readdir(t, root), []string{".git", "tracked.txt"})
	_, err = service.Create(w.testAgent(root, "after-disposal"), CreateWorktreeRequest{}, context.Background(), nil)
	wantCode(t, err, WORKTREE_UNAVAILABLE, "")
	eq(t, err.Error(), "worktree service disposed")
}

func TestClaimsOneCheckoutWhenConcurrentCallersChooseTheSameNewName(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	first := w.testAgent(root, "first")
	second := w.testAgent(root, "second")
	var mu sync.Mutex
	observed := 0
	bothAbsent := make(chan struct{})
	w.fs.onLstat(func(path string, _ *dshfs.FsPathInfo) {
		if filepath.Base(path) != "shared" {
			return
		}
		mu.Lock()
		observed++
		if observed == 2 {
			close(bothAbsent)
		}
		mu.Unlock()
		<-bothAbsent
	})
	errs := make([]error, 2)
	var group sync.WaitGroup
	for index, agent := range []*agentStub{first, second} {
		group.Add(1)
		go func() {
			defer group.Done()
			_, errs[index] = w.create(agent, named("shared"))
		}()
	}
	group.Wait()
	if (errs[0] == nil) == (errs[1] == nil) {
		t.Fatalf("errors = %v", errs)
	}
	cwds := []string{w.cwd(first), w.cwd(second)}
	sort.Strings(cwds)
	want := []string{root, filepath.Join(root, ".agents/worktrees/shared")}
	sort.Strings(want)
	eq(t, cwds, want)
	eq(t, contents(t, filepath.Join(root, ".agents/worktrees/shared/tracked.txt")), "initial\n")
}

func TestLeavesAnExistingPoolWithoutAGitignoreUnchanged(t *testing.T) {
	root := repository(t, "")
	must(t, os.MkdirAll(filepath.Join(root, ".agents/worktrees"), 0o755))
	w := harness(t, root, nil, "")
	w.mustCreate(w.testAgent(root), named("topic"))
	eq(t, readdir(t, filepath.Join(root, ".agents/worktrees")), []string{"topic"})
}

func TestRefusesBranchOrDestinationReuseAndInvalidLocalRevisionsBeforeChangingCwd(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	git(t, root, "branch", "existing")
	must(t, os.MkdirAll(filepath.Join(root, ".agents/worktrees/occupied"), 0o755))
	_, err := w.create(agent, named("existing"))
	wantCode(t, err, WORKTREE_ALREADY_EXISTS, "branch already exists")
	_, err = w.create(agent, named("occupied"))
	wantCode(t, err, WORKTREE_ALREADY_EXISTS, "path already exists")
	_, err = w.create(agent, CreateWorktreeRequest{Name: ptr("missing"), From: ptr("unavailable")})
	wantCode(t, err, WORKTREE_COMMAND_FAILED, "")
	_, err = w.create(agent, named("../escape"))
	wantCode(t, err, WORKTREE_INVALID_ARGUMENT, "relative Git branch")
	_, err = w.create(agent, named("invalid name"))
	wantCode(t, err, WORKTREE_INVALID_ARGUMENT, "")
	eq(t, err.Error(), "worktree name must be a valid Git branch name")
	_, err = w.create(agent, CreateWorktreeRequest{From: ptr("")})
	wantCode(t, err, WORKTREE_INVALID_ARGUMENT, "from must name")
	eq(t, w.cwd(agent), root)
	if strings.Contains(git(t, root, "worktree", "list", "--porcelain"), "/occupied") {
		t.Fatal("occupied registered")
	}
	eq(t, readdir(t, filepath.Join(root, ".agents/worktrees")), []string{"occupied"})
}

func TestRetainsTheCheckoutAndBranchIfPublishingTheNewCwdFails(t *testing.T) {
	for _, tc := range []struct {
		label   string
		failure error
		check   func(t *testing.T, err error)
	}{
		{"an unclassified failure", errors.New("directory publication failed"), func(t *testing.T, err error) {
			var harnessError interface{ ErrorName() string }
			if errors.As(err, &harnessError) {
				t.Fatalf("classified %v", err)
			}
		}},
		{"a classified failure", dshfs.NewFsError("directory publication failed", "FS_NOT_FOUND", nil), func(t *testing.T, err error) {
			var named interface {
				ErrorName() string
				ErrorCode() string
			}
			if !errors.As(err, &named) || named.ErrorName() != "FsError" || named.ErrorCode() != "FS_NOT_FOUND" {
				t.Fatalf("identity of %v", err)
			}
		}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			root := repository(t, "")
			w := harness(t, root, nil, "")
			agent := w.testAgent(root)
			_, err := w.directories.Ensure(context.Background(), agent)
			must(t, err)
			w.failSet(agent, func() error { return tc.failure }, nil)
			_, err = w.create(agent, named("retained"))
			if err == nil || !strings.Contains(err.Error(), "Any created checkout and branch are retained") {
				t.Fatalf("err = %v", err)
			}
			tc.check(t, err)
			eq(t, w.cwd(agent), root)
			if !strings.Contains(git(t, root, "branch", "--list", "retained"), "retained") {
				t.Fatal("branch not retained")
			}
			eq(t, contents(t, filepath.Join(root, ".agents/worktrees/retained/tracked.txt")), "initial\n")
		})
	}
}

func TestDoesNotSpawnGitWhenTheSandboxRefusesTheStandingPolicy(t *testing.T) {
	sandboxUsable(t)
	root := repository(t, "")
	w := harness(t, root, nil, "workspace-write")
	agent := w.testAgent(root)
	failure := errors.New("fixture sandbox refused confinement")
	w.sandbox.record()
	w.sandbox.fail = failure
	spawned := w.subprocess.spawns()

	_, err := w.create(agent, named("denied-confinement"))
	if !errors.Is(err, failure) {
		t.Fatalf("err = %v", err)
	}
	calls := w.sandbox.recorded()
	eq(t, len(calls), 1)
	eq(t, string(calls[0].Mode), "workspace-write")
	eq(t, calls[0].WorkspaceRoot, root)
	eq(t, w.subprocess.spawns(), spawned)
	eq(t, w.cwd(agent), root)
	eq(t, readdir(t, root), []string{".git", "tracked.txt"})
}

func TestDoesNotResetTheDirtySourceWhenSharedGitConfigurationPointsAtIt(t *testing.T) {
	root := repository(t, "")
	git(t, root, "config", "core.worktree", root)
	must(t, os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("dirty source\n"), 0o644))
	config := contents(t, filepath.Join(root, ".git/config"))
	w := harness(t, root, nil, "")
	result := w.mustCreate(w.testAgent(root), named("configured"))
	eq(t, contents(t, filepath.Join(root, "tracked.txt")), "dirty source\n")
	eq(t, contents(t, filepath.Join(root, ".git/config")), config)
	eq(t, contents(t, filepath.Join(result.Path, "tracked.txt")), "initial\n")
	eq(t, git(t, result.Path, "rev-parse", "--show-toplevel"), gitPath(result.Path))
}

func TestRejectsCancellationAndInvalidDeploymentConfigBeforeAllocating(t *testing.T) {
	root := repository(t, "")
	for _, config := range []map[string]any{{"directory": "../escape"}, {"namePrefix": "-bad"}, {"gitCommand": ""}, {"timeoutMs": 0}} {
		w := base(t, root, "danger-full-access")
		_, err := mountErr(w.root, &Plugin{}, config)
		if err == nil || !strings.Contains(err.Error(), "worktree:") {
			t.Fatalf("%v: err = %v", config, err)
		}
	}
	w := harness(t, root, nil, "")
	_, err := w.worktrees.Create(w.testAgent(root), CreateWorktreeRequest{}, cancelled(errors.New("cancelled")), nil)
	if err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("err = %v", err)
	}
	eq(t, readdir(t, root), []string{".git", "tracked.txt"})
}

func TestRefusesTruncatedGitMetadataBeforeAllocatingACheckout(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, map[string]any{"maxOutputBytes": 1}, "")
	agent := w.testAgent(root)
	_, err := w.create(agent, named("bounded"))
	wantCode(t, err, WORKTREE_OUTPUT_TOO_LARGE, "")
	eq(t, err.Error(), "worktree command output exceeds maxOutputBytes")
	eq(t, w.cwd(agent), root)
	eq(t, readdir(t, root), []string{".git", "tracked.txt"})
}

func TestReportsAnElapsedCommandDeadlineAsATimeout(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, map[string]any{"timeoutMs": 20}, "")
	agent := w.testAgent(root)
	w.subprocess.onResolve(func(c context.Context, _ string, _ map[string]string, _ func() (string, error)) (string, error) {
		<-c.Done()
		return "", context.Cause(c)
	})
	_, err := w.create(agent, named("slow"))
	wantCode(t, err, WORKTREE_TIMEOUT, "")
	eq(t, err.Error(), "worktree command exceeded 20ms; inspect the repository before retrying")
	eq(t, readdir(t, root), []string{".git", "tracked.txt"})
}

// Go keeps a cancellation's identity on the error chain instead of a
// separate `AbortError` name: errors.Is reports the caller's reason.
func TestClassifiesAFailureThrownAfterCallerCancellation(t *testing.T) {
	for _, tc := range []struct {
		label     string
		failure   func(context.Context) error
		cancelled bool
	}{
		{"a separate AbortError", func(c context.Context) error { return context.Cause(c) }, true},
		{"a distinct failure", func(context.Context) error { return errors.New("publication failed during cancellation") }, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			root := repository(t, "")
			w := harness(t, root, nil, "")
			agent := w.testAgent(root)
			_, err := w.directories.Ensure(context.Background(), agent)
			must(t, err)
			reason := errors.New("caller stopped")
			control, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			w.failSet(agent, func() error { return tc.failure(control) }, func() { cancel(reason) })
			_, err = w.worktrees.Create(agent, named("cancelled-publication"), control, nil)
			if err == nil || !strings.Contains(err.Error(), "Any created checkout and branch are retained") {
				t.Fatalf("err = %v", err)
			}
			eq(t, errors.Is(err, reason), tc.cancelled)
		})
	}
}

func TestRetainsACallerCancellationReasonWhenAllocationIsCancelledBeforeItsChildStarts(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	agent := w.testAgent(root)
	reason := errors.New("caller stopped")
	control, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	w.subprocess.onResolve(func(_ context.Context, command string, _ map[string]string, next func() (string, error)) (string, error) {
		if command == "node" {
			cancel(reason)
		}
		return next()
	})
	_, err := w.worktrees.Create(agent, named("cancelled-allocation"), control, nil)
	if !errors.Is(err, reason) || !strings.Contains(err.Error(), "caller stopped") {
		t.Fatalf("err = %v", err)
	}
	eq(t, w.cwd(agent), root)
	eq(t, readdir(t, root), []string{".git", "tracked.txt"})
}

// behindClone is a clone of a new repository, which then gains a commit, a
// tag, and a branch that the clone has not fetched.
func behindClone(t *testing.T, origin string) (upstream, clone, fetched string) {
	t.Helper()
	upstream = repository(t, "")
	clone = filepath.Join(upstream, "clone")
	git(t, upstream, "clone", "--origin", origin, fileURL(upstream), clone)
	// As `repository` does: a runner's global newline conversion would otherwise rewrite the files a worktree checks out.
	git(t, clone, "config", "core.autocrlf", "false")
	must(t, os.WriteFile(filepath.Join(upstream, "tracked.txt"), []byte("remote\n"), 0o644))
	git(t, upstream, "commit", "-am", "remote")
	git(t, upstream, "tag", "v1")
	git(t, upstream, "branch", "other")
	return upstream, clone, git(t, upstream, "rev-parse", "HEAD")
}

func fetchRequest(name, from string) CreateWorktreeRequest {
	return CreateWorktreeRequest{Name: &name, From: &from, Fetch: ptr(true)}
}

func TestFetchesOnlyTheChosenBranchWithoutTagsThenPinsTheFetchedCommit(t *testing.T) {
	_, clone, fetched := behindClone(t, "origin")
	w := harness(t, clone, nil, "")
	agent := w.testAgent(clone)
	var phases []string
	result, err := w.worktrees.Create(agent, fetchRequest("fresh", "refs/remotes/origin/main"), context.Background(), func(phase CreateWorktreePhase) {
		phases = append(phases, phase)
	})
	must(t, err)
	eq(t, phases, []string{"fetch", "prepare", "checkout"})
	eq(t, result.BaseCommit, fetched)
	eq(t, git(t, clone, "rev-parse", "refs/remotes/origin/main"), fetched)
	eq(t, contents(t, filepath.Join(result.Path, "tracked.txt")), "remote\n")
	eq(t, git(t, clone, "tag", "--list"), "")
	eq(t, git(t, clone, "for-each-ref", "--format=%(refname)", "refs/remotes/origin/other"), "")
	eq(t, exists(filepath.Join(clone, ".git", "FETCH_HEAD")), false)
	if _, err := gitErr(clone, "config", "--get", "branch.fresh.merge"); err == nil {
		t.Fatal("upstream configured")
	}
}

func TestFetchesFromTheLongestConfiguredRemoteNameThatOwnsTheBranch(t *testing.T) {
	upstream, clone, fetched := behindClone(t, "team/fork")
	// Newer `git remote add` refuses a name nested with another remote's, but configuration written earlier or by hand
	// can hold both.
	git(t, clone, "config", "remote.team.url", filepath.Join(upstream, "missing.git"))
	git(t, clone, "config", "remote.team.fetch", "+refs/heads/*:refs/remotes/team/*")
	w := harness(t, clone, nil, "")
	result := w.mustCreate(w.testAgent(clone), fetchRequest("forked", "refs/remotes/team/fork/main"))
	eq(t, result.BaseCommit, fetched)
	eq(t, git(t, clone, "rev-parse", "refs/remotes/team/fork/main"), fetched)
}

func TestRefusesABaseThatIsNotARemoteTrackingBranchOfAConfiguredRemote(t *testing.T) {
	_, clone, _ := behindClone(t, "origin")
	w := harness(t, clone, nil, "")
	agent := w.testAgent(clone)
	var phases []string
	record := func(phase CreateWorktreePhase) { phases = append(phases, phase) }
	_, err := w.worktrees.Create(agent, fetchRequest("local", "main"), context.Background(), record)
	wantCode(t, err, WORKTREE_INVALID_ARGUMENT, "")
	eq(t, len(phases), 0)
	for _, from := range []string{"refs/remotes/gone/main", "refs/remotes/origin/"} {
		_, err := w.worktrees.Create(agent, fetchRequest("stray", from), context.Background(), record)
		wantCode(t, err, WORKTREE_INVALID_ARGUMENT, from)
	}
	eq(t, phases, []string{"fetch", "fetch"})
	eq(t, w.cwd(agent), clone)
	eq(t, git(t, clone, "branch", "--list", "stray"), "")
}

func TestReportsAFailedFetchWithoutCreatingABranchACheckoutOrThePool(t *testing.T) {
	upstream, clone, _ := behindClone(t, "origin")
	git(t, clone, "remote", "set-url", "origin", filepath.Join(upstream, "missing.git"))
	w := harness(t, clone, nil, "")
	agent := w.testAgent(clone)
	var phases []string
	_, err := w.worktrees.Create(agent, fetchRequest("offline", "refs/remotes/origin/main"), context.Background(), func(phase CreateWorktreePhase) {
		phases = append(phases, phase)
	})
	wantCode(t, err, WORKTREE_COMMAND_FAILED, "")
	eq(t, phases, []string{"fetch"})
	eq(t, git(t, clone, "branch", "--list", "offline"), "")
	eq(t, exists(filepath.Join(clone, ".agents")), false)
	eq(t, w.cwd(agent), clone)
}
