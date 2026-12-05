// Port of DSH packages/experimental/sandbox-policy-git/tests/grants.spec.ts:
// when a Session's policy gains and loses the Git directory of the worktree it
// works in.

package sandboxpolicygit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
)

// countRegistrations replaces the registration seam with a counting one for
// the rest of the case (DSH `vi.spyOn(ctx.sandboxPolicy, 'registerWritableRoot')`).
func countRegistrations(t *testing.T) *atomic.Int32 {
	t.Helper()
	var calls atomic.Int32
	original := registerWritableRoot
	registerWritableRoot = func(policy *sandboxpolicy.SandboxPolicyService, owner cordis.Context, sess *session.Session, directory string) (*cordis.Disposer, error) {
		calls.Add(1)
		return original(policy, owner, sess, directory)
	}
	t.Cleanup(func() { registerWritableRoot = original })
	return &calls
}

type mountedFixture struct {
	*world
	base, repo, linked string
}

func mounted(t *testing.T, additional func(base, repo string) []string) *mountedFixture {
	t.Helper()
	base, repo := scratch(t, "")
	linked := worktree(t, repo, base, "linked")
	var roots []string
	if additional != nil {
		roots = additional(base, repo)
	}
	w := compose(t, base, roots...)
	w.plugin()
	return &mountedFixture{world: w, base: base, repo: repo, linked: linked}
}

func equalRoots(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(want) == 0 {
		if got != nil {
			t.Fatalf("additionalWritableRoots = %v, want undefined", got)
		}
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("additionalWritableRoots = %v, want %v", got, want)
	}
}

func mustDirectory(t *testing.T, got string, err error, want string) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("directory = %q, want %q", got, want)
	}
}

// a Session created in a linked worktree

func TestMayWriteTheRepositoryGitDirectoryWhichTheModelContextNames(t *testing.T) {
	f := mounted(t, nil)
	agent, _ := f.announced(f.linked, "in-worktree", false)
	main, _ := f.announced(f.repo, "in-main", false)

	policy, err := f.policy.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: agent.Session()})
	mustDo(t, err)
	want := sandbox.SandboxExecutionPolicy{
		Mode: "workspace-write", WorkspaceRoot: f.linked, AdditionalWritableRoots: []string{filepath.Join(f.repo, ".git")}, SessionID: "in-worktree",
	}
	if !reflect.DeepEqual(policy, want) {
		t.Fatalf("policy = %+v, want %+v", policy, want)
	}
	equalRoots(t, f.extraRoots(main))
	agentless, err := f.policy.Resolve(sandboxpolicy.SandboxPolicyRequest{})
	mustDo(t, err)
	equalRoots(t, agentless.AdditionalWritableRoots)
	assembly, err := f.prompt.Assemble(context.Background(), &systemprompt.AssembleContext{Extra: map[string]any{coreagent.ExtraAgent: agent}})
	mustDo(t, err)
	text, err := systemprompt.RenderContextSnapshot(assembly)
	mustDo(t, err)
	if wanted := "Additional writable directories: " + `["` + filepath.Join(f.repo, ".git") + `"]` + "."; !strings.Contains(text, wanted) {
		t.Fatalf("context %q lacks %q", text, wanted)
	}
}

func TestKeepsOneRegistrationAcrossRepeatedValidationsAndLosesItOnDisposal(t *testing.T) {
	f := mounted(t, nil)
	calls := countRegistrations(t)
	agent, dispose := f.announced(f.linked, "validated", false)
	_, err := f.ensure(nil, agent)
	mustDo(t, err)
	_, err = f.ensure(nil, agent)
	mustDo(t, err)
	equalRoots(t, f.extraRoots(agent), filepath.Join(f.repo, ".git"))
	if calls.Load() != 1 {
		t.Fatalf("registrations = %d", calls.Load())
	}

	dispose()

	equalRoots(t, f.extraRoots(agent))
}

func TestGrantsAgainForAnAgentAnnouncedAsAResumeClearOrCompact(t *testing.T) {
	for _, source := range []coreagent.SessionStartSource{coreagent.SourceResume, coreagent.SourceClear, coreagent.SourceCompact} {
		t.Run(string(source), func(t *testing.T) {
			f := mounted(t, nil)
			agent := f.agentIn(f.linked, "announced-"+string(source), false)
			leave, err := f.agents.Enter(agent)
			mustDo(t, err)
			mustDo(t, f.agents.Announce(context.Background(), agent, source))
			equalRoots(t, f.extraRoots(agent), filepath.Join(f.repo, ".git"))

			leave()

			equalRoots(t, f.extraRoots(agent))
		})
	}
}

func TestGetsNoGrantFromAReadThatFinishesAfterItsAgentWasDisposed(t *testing.T) {
	f := mounted(t, nil)
	agent, dispose := f.announced(f.linked, "disposed-during-read", false)
	held := f.holdNextLstat("read")
	type result struct {
		directory string
		err       error
	}
	validation := make(chan result, 1)
	go func() {
		directory, err := f.ensure(nil, agent)
		validation <- result{directory, err}
	}()
	<-held.entered.ch

	dispose()
	equalRoots(t, f.extraRoots(agent))
	held.release.open()

	got := <-validation
	mustDirectory(t, got.directory, got.err, f.linked)
	equalRoots(t, f.extraRoots(agent))
}

// a Host move of the Session directory

func TestGrantsOnEnteringReplacesInAnotherRepositoryAndRevokesOnLeaving(t *testing.T) {
	f := mounted(t, nil)
	other := repository(t, f.base, "other")
	otherLinked := worktree(t, other, f.base, "other-linked")
	agent, _ := f.announced(f.repo, "moving", false)
	equalRoots(t, f.extraRoots(agent))

	_, err := f.set(agent, f.linked)
	mustDo(t, err)
	equalRoots(t, f.extraRoots(agent), filepath.Join(f.repo, ".git"))
	_, err = f.set(agent, otherLinked)
	mustDo(t, err)
	equalRoots(t, f.extraRoots(agent), filepath.Join(other, ".git"))
	_, err = f.set(agent, f.repo)
	mustDo(t, err)
	equalRoots(t, f.extraRoots(agent))
}

func TestEndsTheGrantOfTheDirectoryLeftInTheCommittingStepBeforeAnEarlierObserver(t *testing.T) {
	base, repo := scratch(t, "")
	linked := worktree(t, repo, base, "linked")
	other := repository(t, base, "other")
	otherLinked := worktree(t, other, base, "other-linked")
	w := compose(t, base)
	var mu sync.Mutex
	var seen [][]string
	if _, err := scope.On(w.root, session.EventSessionEvent, func(args []cordis.Value) cordis.EventResult {
		sess, _ := args[0].(*session.Session)
		event, _ := args[1].(session.SessionEvent)
		if event.Type == workingdirectory.EventWorkspaceRootChange {
			policy, err := w.policy.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: sess})
			if err == nil {
				mu.Lock()
				seen = append(seen, policy.AdditionalWritableRoots)
				mu.Unlock()
			}
		}
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	w.plugin()
	agent, _ := w.announced(linked, "committing", false)
	snapshot := func() [][]string {
		mu.Lock()
		defer mu.Unlock()
		return append([][]string{}, seen...)
	}

	// Neither another event nor a recorded move to the directory the grant was read for ends it.
	mustDo(t, sandboxpolicy.SetSandboxMode(agent.Session(), "workspace-write"))
	_, err := agent.Session().Append(workingdirectory.EventWorkspaceRootChange, workingdirectory.WorkspaceRootChangeData{Cwd: linked}, nil)
	mustDo(t, err)
	if got := snapshot(); !reflect.DeepEqual(got, [][]string{{filepath.Join(repo, ".git")}}) {
		t.Fatalf("seen = %v", got)
	}

	_, err = w.set(agent, otherLinked)
	mustDo(t, err)

	if got := snapshot(); !reflect.DeepEqual(got, [][]string{{filepath.Join(repo, ".git")}, nil}) {
		t.Fatalf("seen = %v", got)
	}
	equalRoots(t, w.extraRoots(agent), filepath.Join(other, ".git"))
}

func TestEndsThatGrantBeforeReadingTheEnteredDirectoryForAnUnpublishedSession(t *testing.T) {
	f := mounted(t, nil)
	other := repository(t, f.base, "other")
	otherLinked := worktree(t, other, f.base, "other-linked")
	agent, _ := f.announced(f.linked, "unpublished", true)
	held := f.holdNextLstat("read")
	moving := make(chan error, 1)
	go func() {
		_, err := f.set(agent, otherLinked)
		moving <- err
	}()
	<-held.entered.ch

	policy, err := f.policy.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: agent.Session()})
	mustDo(t, err)
	if want := (sandbox.SandboxExecutionPolicy{Mode: "workspace-write", WorkspaceRoot: otherLinked, SessionID: "unpublished"}); !reflect.DeepEqual(policy, want) {
		t.Fatalf("policy = %+v, want %+v", policy, want)
	}
	held.release.open()
	mustDo(t, <-moving)

	equalRoots(t, f.extraRoots(agent), filepath.Join(other, ".git"))
}

func TestDiscardsAReadOfTheDirectoryTheSessionHasLeftMeanwhile(t *testing.T) {
	f := mounted(t, nil)
	agent := f.agentIn(f.linked, "overtaken", false)
	held := f.holdNextLstat("read")
	registration := make(chan error, 1)
	go func() {
		_, err := f.agents.Register(f.root, agent)
		registration <- err
	}()
	<-held.entered.ch

	_, err := f.set(agent, f.repo)
	mustDo(t, err)
	held.release.open()
	mustDo(t, <-registration)

	equalRoots(t, f.extraRoots(agent))
}

// a Git directory that changes under a Session

func TestIsRevokedOnceItDisappearedAndGrantedAgainOnceItIsBack(t *testing.T) {
	f := mounted(t, nil)
	agent, _ := f.announced(f.linked, "vanishing", false)
	mustDo(t, os.Rename(filepath.Join(f.repo, ".git"), filepath.Join(f.repo, ".git-away")))
	roots := func() ([]string, error) {
		policy, err := f.policy.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: agent.Session()})
		if err != nil {
			return nil, err
		}
		return sandbox.WorkspaceWritableRoots(policy)
	}
	// Until the next validation the stale grant fails every confined call of the Session.
	if _, err := roots(); err == nil || !regexp.MustCompile(`Invalid additional writable directory`).MatchString(err.Error()) {
		t.Fatalf("roots err = %v", err)
	}

	_, err := f.ensure(nil, agent)
	mustDo(t, err)
	equalRoots(t, f.extraRoots(agent))
	got, err := roots()
	mustDo(t, err)
	if !reflect.DeepEqual(got, []string{f.linked}) {
		t.Fatalf("roots = %v", got)
	}

	mustDo(t, os.Rename(filepath.Join(f.repo, ".git-away"), filepath.Join(f.repo, ".git")))
	_, err = f.ensure(nil, agent)
	mustDo(t, err)
	equalRoots(t, f.extraRoots(agent), filepath.Join(f.repo, ".git"))
}

func TestIsRevokedWhileItsLayoutCannotBeReadWithOneWarningPerDirectory(t *testing.T) {
	f := mounted(t, nil)
	second := worktree(t, f.repo, f.base, "second")
	agent, _ := f.announced(f.linked, "unreadable", false)
	f.fs.mu.Lock()
	f.fs.readBytes = func(context.Context, dshfs.FsTarget, int64) ([]byte, error) { return nil, errors.New("unreadable") }
	f.fs.mu.Unlock()

	got, err := f.ensure(nil, agent)
	mustDirectory(t, got, err, f.linked)
	got, err = f.ensure(nil, agent)
	mustDirectory(t, got, err, f.linked)
	equalRoots(t, f.extraRoots(agent))
	want := []string{`sandbox-policy-git: could not read the Git layout of "` + f.linked + `"; its Git directory is not writable: Error: unreadable`}
	if warnings := f.logs.warnings(); !reflect.DeepEqual(warnings, want) {
		t.Fatalf("warnings = %q, want %q", warnings, want)
	}
	got, err = f.set(agent, second)
	mustDirectory(t, got, err, second)
	if warnings := f.logs.warnings(); len(warnings) != 2 {
		t.Fatalf("warnings = %q", warnings)
	}

	f.fs.mu.Lock()
	f.fs.readBytes = nil
	f.fs.mu.Unlock()
	_, err = f.ensure(nil, agent)
	mustDo(t, err)
	equalRoots(t, f.extraRoots(agent), filepath.Join(f.repo, ".git"))
}

func TestIsNotGrantedThroughAPointerFileAboveTheByteCapWhichIsReportedOnce(t *testing.T) {
	f := mounted(t, nil)
	write(t, filepath.Join(f.linked, ".git"), strings.Repeat("x", 8193))

	agent, _ := f.announced(f.linked, "oversized", false)
	_, err := f.ensure(nil, agent)
	mustDo(t, err)

	equalRoots(t, f.extraRoots(agent))
	warnings := f.logs.warnings()
	if len(warnings) != 1 || !regexp.MustCompile(`could not read the Git layout of .* exceeds the 8192-byte limit`).MatchString(warnings[0]) {
		t.Fatalf("warnings = %q", warnings)
	}
}

// pointer files the Session can already write

func TestLeavesAConfiguredGrantOfTheAdministrationDirectoryAsNarrowAsConfigured(t *testing.T) {
	f := mounted(t, func(_, repository string) []string {
		return []string{filepath.Join(repository, ".git", "worktrees", "linked")}
	})
	calls := countRegistrations(t)

	agent, _ := f.announced(f.linked, "narrow", false)
	_, err := f.ensure(nil, agent)
	mustDo(t, err)

	equalRoots(t, f.extraRoots(agent), filepath.Join(f.repo, ".git", "worktrees", "linked"))
	if calls.Load() != 0 {
		t.Fatalf("registrations = %d", calls.Load())
	}
}

func TestRegistersNothingBesideAConfiguredGrantThatAlreadyCoversTheGitDirectory(t *testing.T) {
	f := mounted(t, func(_, repository string) []string { return []string{filepath.Join(repository, ".git")} })
	calls := countRegistrations(t)

	agent, _ := f.announced(f.linked, "covered", false)

	equalRoots(t, f.extraRoots(agent), filepath.Join(f.repo, ".git"))
	if calls.Load() != 0 {
		t.Fatalf("registrations = %d", calls.Load())
	}
}

func TestGrantsBesideConfiguredDirectoriesThatAreMissingOrLieElsewhere(t *testing.T) {
	f := mounted(t, func(base, _ string) []string {
		return []string{filepath.Join(base, "missing"), filepath.Join(base, "elsewhere")}
	})
	mustDo(t, os.Mkdir(filepath.Join(f.base, "elsewhere"), 0o755))

	agent, _ := f.announced(f.linked, "unrelated", false)

	equalRoots(t, f.extraRoots(agent), filepath.Join(f.base, "missing"), filepath.Join(f.base, "elsewhere"), filepath.Join(f.repo, ".git"))
}

func TestDoesNotWidenItsOwnGrantThroughABareRepositoryUnderWorktrees(t *testing.T) {
	base, repo := scratch(t, "")
	bare := filepath.Join(base, "srv", "worktrees", "repo.git")
	mkdirAll(t, filepath.Join(base, "srv", "worktrees"))
	runGit(t, base, "clone", "-q", "--bare", repo, bare)
	linked := filepath.Join(base, "from-bare")
	runGit(t, bare, "worktree", "add", "-q", "-b", "from-bare", linked)
	w := compose(t, base)
	w.plugin()
	agent, _ := w.announced(linked, "bare", false)
	equalRoots(t, w.extraRoots(agent), bare)

	// The pointer files below lie inside the Session's root and its grant. <base>/srv also gets a Git directory's
	// entries, so only the origin of the pointer files can refuse it.
	write(t, filepath.Join(linked, ".git"), "gitdir: "+bare+"\n")
	write(t, filepath.Join(bare, "commondir"), "../..\n")
	write(t, filepath.Join(bare, "gitdir"), filepath.Join(linked, ".git")+"\n")
	head, err := os.ReadFile(filepath.Join(bare, "HEAD"))
	mustDo(t, err)
	mustDo(t, os.WriteFile(filepath.Join(base, "srv", "HEAD"), head, 0o644))
	mustDo(t, os.Mkdir(filepath.Join(base, "srv", "objects"), 0o755))
	mustDo(t, os.Mkdir(filepath.Join(base, "srv", "refs"), 0o755))
	_, err = w.ensure(nil, agent)
	mustDo(t, err)

	equalRoots(t, w.extraRoots(agent))
}

// cancellation

func TestPassesTheCallersCancellationToTheReadACancelledReadKeepsTheGrant(t *testing.T) {
	f := mounted(t, nil)
	agent, _ := f.announced(f.linked, "cancelled", false)
	caller, cancel := context.WithCancelCause(context.Background())
	held := f.holdNextLstat("fail")
	type result struct {
		directory string
		err       error
	}
	validation := make(chan result, 1)
	go func() {
		directory, err := f.ensure(caller, agent)
		validation <- result{directory, err}
	}()
	<-held.entered.ch
	if held.signal().Err() != nil {
		t.Fatal("read signal aborted early")
	}

	cancel(errors.New("caller cancelled"))
	if held.signal().Err() == nil {
		t.Fatal("read signal not aborted")
	}
	held.release.open()

	got := <-validation
	mustDirectory(t, got.directory, got.err, f.linked)
	equalRoots(t, f.extraRoots(agent), filepath.Join(f.repo, ".git"))
	if warnings := f.logs.warnings(); len(warnings) != 0 {
		t.Fatalf("warnings = %q", warnings)
	}
}

func TestPassesTheCancellationOfAnAgentsCreationToTheRead(t *testing.T) {
	f := mounted(t, nil)
	agent := f.agentIn(f.linked, "creation-cancelled", false)
	creation, cancel := context.WithCancelCause(context.Background())
	held := f.holdNextLstat("read")
	_, err := f.agents.Enter(agent)
	mustDo(t, err)
	announcing := make(chan error, 1)
	go func() { announcing <- f.agents.Announce(creation, agent, coreagent.SourceStartup) }()
	<-held.entered.ch

	cancel(errors.New("creation cancelled"))
	if held.signal().Err() == nil {
		t.Fatal("read signal not aborted")
	}
	held.release.open()
	<-announcing

	equalRoots(t, f.extraRoots(agent))
}

// plugin lifetime

func TestRemovesEveryGrantWhenThePluginIsUnloaded(t *testing.T) {
	base, repo := scratch(t, "")
	linked := worktree(t, repo, base, "linked")
	w := compose(t, base)
	fiber := w.plugin()
	agent, _ := w.announced(linked, "unloaded", false)
	equalRoots(t, w.extraRoots(agent), filepath.Join(repo, ".git"))

	mustDo(t, fiber.Dispose())

	equalRoots(t, w.extraRoots(agent))
	got, err := w.ensure(nil, agent)
	mustDirectory(t, got, err, linked)
	equalRoots(t, w.extraRoots(agent))
}

func TestWaitsForAReadInFlightWhenItUnloads(t *testing.T) {
	for _, settle := range []string{"read", "fail"} {
		t.Run(settle, func(t *testing.T) {
			base, repo := scratch(t, "")
			linked := worktree(t, repo, base, "linked")
			w := compose(t, base)
			fiber := w.plugin()
			agent := w.agentIn(linked, "late-"+settle, false)
			held := w.holdNextLstat(settle)
			registration := make(chan error, 1)
			go func() {
				_, err := w.agents.Register(w.root, agent)
				registration <- err
			}()
			<-held.entered.ch

			var unloaded atomic.Bool
			unloading := make(chan struct{})
			go func() {
				_ = fiber.Dispose()
				unloaded.Store(true)
				close(unloading)
			}()
			time.Sleep(20 * time.Millisecond)
			if held.signal().Err() == nil {
				t.Fatal("read signal not aborted")
			}
			if unloaded.Load() {
				t.Fatal("unloaded before the read settled")
			}
			held.release.open()
			<-unloading
			<-registration

			equalRoots(t, w.extraRoots(agent))
			if warnings := w.logs.warnings(); len(warnings) != 0 {
				t.Fatalf("warnings = %q", warnings)
			}
		})
	}
}

func TestContainsARegistrationItsUnloadingFiberRefuses(t *testing.T) {
	base, repo := scratch(t, "")
	linked := worktree(t, repo, base, "linked")
	w := compose(t, base)
	fiber := w.plugin()
	agent, _ := w.announced(repo, "unloading", false)
	unloading := make(chan struct{})
	// The unload starts after the read saw its own lifetime still open, before it commits.
	beforeCommit = func() {
		beforeCommit = nil
		go func() {
			_ = fiber.Dispose()
			close(unloading)
		}()
		for fiber.State() == cordis.Active {
			time.Sleep(time.Millisecond)
		}
	}
	t.Cleanup(func() { beforeCommit = nil })

	got, err := w.set(agent, linked)
	mustDirectory(t, got, err, linked)
	<-unloading
	debugs := w.logs.debugs()
	matched := false
	for _, message := range debugs {
		if regexp.MustCompile(`^sandbox-policy-git: could not register .*inactive context`).MatchString(message) {
			matched = true
		}
	}
	if !matched {
		t.Fatalf("debug = %q", debugs)
	}
	equalRoots(t, w.extraRoots(agent))
}

func TestRegistersNothingOnWindows(t *testing.T) {
	base, repo := scratch(t, "")
	linked := worktree(t, repo, base, "linked")
	w := compose(t, base)
	platform = "windows"
	w.plugin()
	platform = runtimeGOOS
	agent, _ := w.announced(linked, "windows", false)
	_, err := w.ensure(nil, agent)
	mustDo(t, err)

	equalRoots(t, w.extraRoots(agent))
}
