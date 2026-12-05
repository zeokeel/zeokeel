// Port of DSH packages/experimental/worktree/tests/archive.spec.ts:
// archive-triggered worktree cleanup.

package worktree

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
)

// holdRemoval replaces the removal step with one that reports entry and waits
// for release, then runs body (nil runs the real step).
func holdRemoval(t *testing.T, body func() (bool, error)) (chan struct{}, func()) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once, releaseOnce sync.Once
	open := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(open)
	removeCheckoutStep = func(signal context.Context, fs dshfsFileSystem, directory string, request RestoreWorktreeRequest, git GitCommands, admit func() bool) (bool, error) {
		once.Do(func() { close(entered) })
		<-release
		if body != nil {
			return body()
		}
		return RemoveCheckout(signal, fs, directory, request, git, admit)
	}
	return entered, open
}

// countRemovals counts calls to the removal step and runs the real one.
func countRemovals() func() int {
	var mu sync.Mutex
	calls := 0
	removeCheckoutStep = func(signal context.Context, fs dshfsFileSystem, directory string, request RestoreWorktreeRequest, git GitCommands, admit func() bool) (bool, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		return RemoveCheckout(signal, fs, directory, request, git, admit)
	}
	return func() int {
		mu.Lock()
		defer mu.Unlock()
		return calls
	}
}

func TestArchiveRemovesTheCleanCheckoutTheArchivedSessionCreatedAndKeepsItsBranch(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{})
	must(t, os.WriteFile(filepath.Join(f.worktree.Path, "local.txt"), []byte("not pushed\n"), 0o644))
	git(t, f.worktree.Path, "add", "local.txt")
	git(t, f.worktree.Path, "commit", "-m", "local commit")
	head := git(t, f.worktree.Path, "rev-parse", "HEAD")
	var mu sync.Mutex
	var statuses []string
	_, err := OnCleanup(f.ctx, func(info CleanupInfo) {
		mu.Lock()
		statuses = append(statuses, info.Cleanup.Status)
		mu.Unlock()
	})
	must(t, err)
	f.archive(f.session.ID())
	if got := f.worktrees.CleanupOf(f.session.ID(), nil); got == nil || got.Status != CleanupScheduled {
		t.Fatalf("scheduled = %+v", got)
	}
	f.wantSettled(f.session, CleanupRemoved)
	mu.Lock()
	if !reflect.DeepEqual(statuses, []string{CleanupScheduled, CleanupRemoved}) {
		t.Fatalf("statuses %v", statuses)
	}
	mu.Unlock()
	wantAbsent(t, f.worktree.Path)
	if got := git(t, f.root, "rev-parse", f.worktree.Branch); got != head {
		t.Fatalf("branch at %s", got)
	}
	if !slices.Contains(f.registry.ArchivedSessionIDs(), f.session.ID()) {
		t.Fatal("not archived")
	}
	// The creator's root is the checkout being removed.
	if got := f.directories.Get(f.session); got != f.worktree.Path {
		t.Fatalf("cwd %s", got)
	}
}

func TestArchiveRemovesACleanCheckoutWhoseFileListingExceedsMaxOutputBytes(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{maxOutputBytes: 1_024})
	for index := range 64 {
		must(t, os.WriteFile(filepath.Join(f.worktree.Path, fmt.Sprintf("file-%03d-%s.txt", index, strings.Repeat("x", 24))), []byte(fmt.Sprintf("%d\n", index)), 0o644))
	}
	git(t, f.worktree.Path, "add", ".")
	git(t, f.worktree.Path, "commit", "-m", "many files")
	if len(git(t, f.worktree.Path, "ls-files", "-z")) <= 1_024 {
		t.Fatal("listing too small")
	}
	f.archive(f.session.ID())
	f.wantSettled(f.session, CleanupRemoved)
	wantAbsent(t, f.worktree.Path)
}

func TestArchiveRetainsACheckoutWhoseStatusOutputExceedsMaxOutputBytesInsteadOfFailing(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{maxOutputBytes: 1_024})
	for index := range 64 {
		must(t, os.WriteFile(filepath.Join(f.worktree.Path, fmt.Sprintf("untracked-%03d-%s.txt", index, strings.Repeat("x", 24))), []byte(fmt.Sprintf("%d\n", index)), 0o644))
	}
	if len(git(t, f.worktree.Path, "status", "--porcelain", "-z", "--untracked-files=all")) <= 1_024 {
		t.Fatal("status too small")
	}
	f.archive(f.session.ID())
	f.wantSettled(f.session, CleanupRetained)
	wantPresent(t, filepath.Join(f.worktree.Path, "untracked-000-xxxxxxxxxxxxxxxxxxxxxxxx.txt"))
}

func TestArchiveRemovesACleanCheckoutWhenTheWorktreeListingExceedsMaxOutputBytes(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{maxOutputBytes: 1_024})
	for index := range 8 {
		git(t, f.root, "worktree", "add", "--detach", filepath.Join(f.temporary, fmt.Sprintf("extra-%d", index)))
	}
	if len(git(t, f.root, "worktree", "list", "--porcelain", "-z")) <= 1_024 {
		t.Fatal("listing too small")
	}
	f.archive(f.session.ID())
	f.wantSettled(f.session, CleanupRemoved)
	wantAbsent(t, f.worktree.Path)
}

func TestArchiveReturnsFromAdmissionBeforeTheInspectionRuns(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{})
	release := make(chan struct{})
	var once sync.Once
	open := func() { once.Do(func() { close(release) }) }
	t.Cleanup(open)
	listSessions = func(engine *sessionquery.SessionQueryEngine, signal context.Context) ([]sessionquery.SessionRecord, error) {
		<-release
		return engine.ListSessions(signal)
	}
	f.archive(f.session.ID())
	if got := f.worktrees.CleanupOf(f.session.ID(), nil); got == nil || got.Status != CleanupScheduled {
		t.Fatalf("scheduled = %+v", got)
	}
	open()
	f.wantSettled(f.session, CleanupRemoved)
}

func TestArchiveRemovesTheCheckoutAfterTheSessionMovedElsewhere(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{})
	_, err := f.directories.Set(context.Background(), f.agent, f.root)
	must(t, err)
	f.archive(f.session.ID())
	f.wantSettled(f.session, CleanupRemoved)
	f.unarchive(f.session.ID())
	_, err = f.worktrees.Restore(f.agent, RestoreWorktreeRequest(f.worktree), context.Background(), nil)
	must(t, err)
	_, err = f.directories.Set(context.Background(), f.agent, f.worktree.Path)
	must(t, err)
	f.archive(f.session.ID())
	f.wantSettled(f.session, CleanupRemoved)
	f.unarchive(f.session.ID())
	// The directory is gone: ensure recovers the original project as it documents, with no cleanup-specific failure.
	cwd, err := f.directories.Ensure(context.Background(), f.agent)
	must(t, err)
	if cwd != f.root {
		t.Fatalf("ensure = %s", cwd)
	}
}

func TestArchiveRetainsAnUntrackedFileButNotIgnoredFiles(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{})
	must(t, os.WriteFile(filepath.Join(f.worktree.Path, "keep.txt"), []byte("keep"), 0o644))
	f.archive(f.session.ID())
	f.wantSettled(f.session, CleanupRetained)
	wantPresent(t, f.worktree.Path)
	f.unarchive(f.session.ID())
	must(t, os.Remove(filepath.Join(f.worktree.Path, "keep.txt")))
	git(t, f.worktree.Path, "config", "core.excludesFile", filepath.Join(f.root, "exclude"))
	must(t, os.WriteFile(filepath.Join(f.root, "exclude"), []byte(".env\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(f.worktree.Path, ".env"), []byte("private fixture"), 0o644))
	f.archive(f.session.ID())
	f.wantSettled(f.session, CleanupRemoved)
}

func TestArchiveRegistersNothingForASessionThatCreatedNoCheckoutOrOnlyInheritedOne(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{})
	other := f.create("no-checkout", &session.SessionHeaderMeta{Cwd: f.root})
	f.archive(other.ID())
	if got := f.worktrees.CleanupOf(other.ID(), nil); got != nil {
		t.Fatalf("cleanup %+v", got)
	}
	fork := f.fork("fork", f.session, &session.SessionHeaderMeta{IsSeeded: true, Cwd: f.root})
	f.archive(fork.ID())
	if got := f.worktrees.CleanupOf(fork.ID(), nil); got != nil {
		t.Fatalf("cleanup %+v", got)
	}
	wantPresent(t, f.worktree.Path)
}

func TestArchiveRetainsACheckoutWhileAForkOrADirectoryBorrowerIsUnarchived(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{})
	fork := f.fork("fork", f.session, &session.SessionHeaderMeta{IsSeeded: true, Cwd: f.root})
	f.archive(f.session.ID())
	f.wantSettled(f.session, CleanupRetained)
	wantPresent(t, f.worktree.Path)
	f.archive(fork.ID())
	if got := f.worktrees.CleanupOf(fork.ID(), nil); got != nil {
		t.Fatalf("cleanup %+v", got)
	}
	wantPresent(t, f.worktree.Path)
	f.unarchive(f.session.ID())
	borrower := f.create("borrower", &session.SessionHeaderMeta{Cwd: f.worktree.Path})
	f.archive(f.session.ID())
	f.wantSettled(f.session, CleanupRetained)
	f.archive(borrower.ID())
	wantPresent(t, f.worktree.Path)
}

func TestArchiveTreatsASubagentChildBeneathTheArchivedSessionAsArchived(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{})
	child := f.create("child", &session.SessionHeaderMeta{Cwd: f.worktree.Path, Origin: session.OriginSubagent, ParentSession: f.session.ID()})
	grandchild := f.create("grandchild", &session.SessionHeaderMeta{Cwd: f.worktree.Path, Origin: session.OriginSubagent, ParentSession: child.ID()})
	if slices.Contains(f.registry.ArchivedSessionIDs(), child.ID()) {
		t.Fatal("child archived")
	}
	f.archive(f.session.ID())
	f.wantSettled(f.session, CleanupRemoved)
	if slices.Contains(f.registry.ArchivedSessionIDs(), grandchild.ID()) {
		t.Fatal("grandchild archived")
	}
}

func TestArchiveRetainsACheckoutForAnUnrelatedSubagentChildThatWorksInsideIt(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{})
	other := f.create("other-parent", &session.SessionHeaderMeta{Cwd: f.root})
	f.create("other-child", &session.SessionHeaderMeta{Cwd: f.worktree.Path, Origin: session.OriginSubagent, ParentSession: other.ID()})
	f.archive(f.session.ID())
	f.wantSettled(f.session, CleanupRetained)
}

func TestArchiveRemovesAColdCreatorsCheckoutThroughOneObservationWithoutAttachingIt(t *testing.T) {
	for _, source := range []struct {
		name  string
		cache bool
	}{{"its log", false}, {"the projection cache", true}} {
		t.Run(source.name, func(t *testing.T) {
			f := archiveFixtureOf(t, archiveOptions{cache: source.cache})
			owner, worktree := f.coldCreator("cold-owner", "", source.cache)
			bystander, detach := f.detachable("cold-bystander", &session.SessionHeaderMeta{Cwd: f.root}, nil)
			if source.cache {
				f.writeCache(bystander)
			}
			f.persisted(bystander)
			detach()
			var mu sync.Mutex
			var attached, observed []session.SessionID
			_, err := session.OnCreated(f.ctx, func(s *session.Session) error {
				mu.Lock()
				attached = append(attached, s.ID())
				mu.Unlock()
				return nil
			})
			must(t, err)
			_, err = OnCleanup(f.ctx, func(CleanupInfo) {
				if _, ok := f.sessions.Get(owner.ID()); ok {
					mu.Lock()
					attached = append(attached, owner.ID())
					mu.Unlock()
				}
			})
			must(t, err)
			observeSession = func(engine *sessionquery.SessionQueryEngine, id session.SessionID, options sessionquery.SessionObservationOptions) (*sessionquery.SessionObservation, error) {
				mu.Lock()
				observed = append(observed, id)
				mu.Unlock()
				return engine.ObserveSession(id, options)
			}
			f.archive(owner.ID())
			f.wantSettled(owner, CleanupRemoved)
			// The creator is observed once for its creations. An uncached bystander is observed once by the
			// eligibility check and once by the locked recheck; a cached one never is.
			want := []session.SessionID{owner.ID()}
			if !source.cache {
				want = append(want, bystander.ID(), bystander.ID())
			}
			mu.Lock()
			if !reflect.DeepEqual(observed, want) {
				t.Fatalf("observed %v, want %v", observed, want)
			}
			if len(attached) != 0 {
				t.Fatalf("attached %v", attached)
			}
			mu.Unlock()
			if _, ok := f.sessions.Get(owner.ID()); ok {
				t.Fatal("owner attached")
			}
			for _, agent := range f.agents.List() {
				if agent.Session().ID() == owner.ID() {
					t.Fatal("owner agent registered")
				}
			}
			wantAbsent(t, worktree.Path)
		})
	}
}

func TestArchiveRemovesACreatorsCheckoutUnconfinedUnderAReadOnlyModeAndAConfinedDefault(t *testing.T) {
	for _, kind := range []struct {
		name string
		cold bool
	}{{"a live", false}, {"a cold", true}} {
		t.Run(kind.name, func(t *testing.T) {
			f := archiveFixtureOf(t, archiveOptions{mode: "read-only"})
			owner, worktree := f.session, f.worktree
			if kind.cold {
				owner, worktree = f.coldCreator("cold-read-only", "read-only", false)
			} else {
				_, err := f.session.Append("sandbox/mode", map[string]any{"mode": "read-only"}, nil)
				must(t, err)
			}
			f.confine.clear()
			f.archive(owner.ID())
			f.wantSettled(owner, CleanupRemoved)
			if calls := f.confine.count(); calls != 0 {
				t.Fatalf("confined %d times", calls)
			}
			wantAbsent(t, worktree.Path)
		})
	}
}

func TestArchiveRetainsACheckoutWhileAColdForkStillCarriesItsCreation(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{})
	fork, detach := f.detachable("cold-fork", &session.SessionHeaderMeta{Cwd: f.root, IsSeeded: true}, f.session)
	f.persisted(fork)
	detach()
	f.archive(f.session.ID())
	f.wantSettled(f.session, CleanupRetained)
	wantPresent(t, f.worktree.Path)
}

func TestArchiveRetainsACheckoutWhileALiveForkThatMovedElsewhereStillCarriesItsCreation(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{})
	removals := countRemovals()
	fork := f.fork("fork-elsewhere", f.session, &session.SessionHeaderMeta{IsSeeded: true, Cwd: f.root})
	agent := f.agentFor(fork)
	_, err := f.agents.Register(f.ctx, agent)
	must(t, err)
	_, err = f.directories.Set(context.Background(), agent, f.root)
	must(t, err)
	if got := f.directories.Get(fork); got != f.root {
		t.Fatalf("fork cwd %s", got)
	}
	f.archive(f.session.ID())
	f.wantSettled(f.session, CleanupRetained)
	if removals() != 0 {
		t.Fatal("removal step ran")
	}
}

func TestArchiveTreatsAColdSessionThatRecordedNoDirectoryAsWorkingNowhere(t *testing.T) {
	for _, source := range []struct {
		name  string
		cache bool
	}{{"cached", true}, {"uncached", false}} {
		t.Run(source.name, func(t *testing.T) {
			// The default directory lies inside the checkout, so reading it for an unrecorded directory would retain the checkout.
			f := archiveFixtureOf(t, archiveOptions{cache: source.cache, defaultInWorktree: true})
			if f.directories.DefaultDirectory != f.worktree.Path {
				t.Fatalf("default directory %s", f.directories.DefaultDirectory)
			}
			nowhere, detach := f.detachable("cold-nowhere", &session.SessionHeaderMeta{}, nil)
			if source.cache {
				f.writeCache(nowhere)
			}
			f.persisted(nowhere)
			detach()
			f.archive(f.session.ID())
			f.wantSettled(f.session, CleanupRemoved)
		})
	}
}

func TestArchiveReadsAColdSessionFromItsLogWithoutTheCache(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{})
	borrower, detach := f.detachable("cold-borrower", &session.SessionHeaderMeta{Cwd: f.worktree.Path}, nil)
	f.persisted(borrower)
	detach()
	if _, ok := f.sessions.Get(borrower.ID()); ok {
		t.Fatal("borrower still live")
	}
	f.archive(f.session.ID())
	f.wantSettled(f.session, CleanupRetained)
}

func TestArchiveDoesNotWaitForTheArchivedSessionsOwnStoppingWork(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{})
	_, err := workspace.OnSessionActivity(f.ctx, func(_ context.Context, _ workspace.SessionActivityRequest, next func() ([]workspace.SessionActivity, error)) ([]workspace.SessionActivity, error) {
		rest, err := next()
		return append([]workspace.SessionActivity{{Kind: "turn"}}, rest...), err
	})
	must(t, err)
	must(t, f.registry.ArchiveSession(f.session.ID(), workspace.ArchiveSessionOptions{StopActivity: true}))
	f.wantSettled(f.session, CleanupRemoved)
}

func TestArchiveKeepsTheArchiveAndReportsAFailedRemoval(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{})
	before := len(f.logs.warnings())
	removeCheckoutStep = func(context.Context, dshfsFileSystem, string, RestoreWorktreeRequest, GitCommands, func() bool) (bool, error) {
		return false, fmt.Errorf("checkout removal denied")
	}
	f.archive(f.session.ID())
	f.wantSettled(f.session, CleanupFailed)
	if !slices.Contains(f.registry.ArchivedSessionIDs(), f.session.ID()) {
		t.Fatal("archive withdrawn")
	}
	if warnings := f.logs.warnings()[before:]; len(warnings) != 1 {
		t.Fatalf("warnings %v", warnings)
	}
	wantPresent(t, f.worktree.Path)
}

func TestArchiveCancelsAnUnadmittedRemovalOnUnarchiveAndWaitsForAnAdmittedOne(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{})
	entered, release := holdRemoval(t, nil)
	f.archive(f.session.ID())
	<-entered
	unarchived := make(chan error, 1)
	go func() { unarchived <- f.registry.UnarchiveSession(f.session.ID()) }()
	time.Sleep(20 * time.Millisecond)
	if !slices.Contains(f.registry.ArchivedSessionIDs(), f.session.ID()) {
		t.Fatal("unarchived before the admitted removal settled")
	}
	release()
	must(t, <-unarchived)
	if slices.Contains(f.registry.ArchivedSessionIDs(), f.session.ID()) {
		t.Fatal("still archived")
	}
	if got := f.worktrees.CleanupOf(f.session.ID(), nil); got != nil {
		t.Fatalf("cleanup %+v", got)
	}
	wantPresent(t, f.worktree.Path)
	cwd, err := f.directories.Ensure(context.Background(), f.agent)
	must(t, err)
	if cwd != f.worktree.Path {
		t.Fatalf("ensure = %s", cwd)
	}
}

func TestArchiveHoldsDirectoryEntryIntoACheckoutBeingRemovedAndLeavesOtherPathsAlone(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{})
	entered, release := holdRemoval(t, nil)
	_, err := f.directories.Set(context.Background(), f.agent, f.root)
	must(t, err)
	f.archive(f.session.ID())
	<-entered
	other := f.create("elsewhere", &session.SessionHeaderMeta{Cwd: f.root})
	otherAgent := f.agentFor(other)
	_, err = f.agents.Register(f.ctx, otherAgent)
	must(t, err)
	cwd, err := f.directories.Ensure(context.Background(), otherAgent)
	must(t, err)
	if cwd != f.root {
		t.Fatalf("ensure = %s", cwd)
	}
	entering := make(chan struct{})
	go func() {
		_, _ = f.directories.Set(context.Background(), otherAgent, f.worktree.Path)
		close(entering)
	}()
	time.Sleep(20 * time.Millisecond)
	select {
	case <-entering:
		t.Fatal("entry settled while the checkout was being removed")
	default:
	}
	release()
	<-entering
	f.wantSettled(f.session, CleanupRemoved)
	// Entry ran after removal, against a directory that no longer exists.
	if got := f.directories.Get(other); got != f.root {
		t.Fatalf("other cwd %s", got)
	}
}

func TestArchiveRegistersNothingForAColdSessionWithoutCreationsAndIgnoresAnUnarchiveWithoutAnAttempt(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{})
	cold, detach := f.detachable("cold-empty", &session.SessionHeaderMeta{Cwd: f.root}, nil)
	f.persisted(cold)
	detach()
	f.archive(cold.ID())
	// A cold Session's creations are only known once its log or cache was read, so the placeholder settles to nothing.
	if got := f.settled(cold); got != nil {
		t.Fatalf("settled %+v", got)
	}
	if got := f.worktrees.CleanupOf(cold.ID(), nil); got != nil {
		t.Fatalf("cleanup %+v", got)
	}
	f.unarchive(cold.ID())
	if slices.Contains(f.registry.ArchivedSessionIDs(), cold.ID()) {
		t.Fatal("still archived")
	}
}

func TestArchiveRetainsACheckoutForABorrowerThatAppearedBeforeTheLockedRecheck(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{})
	removals := countRemovals()
	var once sync.Once
	listSessions = func(engine *sessionquery.SessionQueryEngine, signal context.Context) ([]sessionquery.SessionRecord, error) {
		records, err := engine.ListSessions(signal)
		once.Do(func() { f.create("late-borrower", &session.SessionHeaderMeta{Cwd: f.worktree.Path}) })
		return records, err
	}
	f.archive(f.session.ID())
	f.wantSettled(f.session, CleanupRetained)
	if removals() != 0 {
		t.Fatal("removal step ran")
	}
	wantPresent(t, f.worktree.Path)
}

func TestArchiveTreatsASubagentChildWhoseParentIsUnknownAsUnarchived(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{})
	f.create("orphan-child", &session.SessionHeaderMeta{Cwd: f.worktree.Path, Origin: session.OriginSubagent, ParentSession: "never-existed"})
	f.archive(f.session.ID())
	f.wantSettled(f.session, CleanupRetained)
}

func TestArchiveSkipsACreationRecordWhosePayloadFailsValidation(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{})
	handle := f.worktrees.projection
	before := handle.StateOf(f.session).Created
	_, err := session.AppendPluginRecord(f.session, CreatedRecord, map[string]any{"path": "", "branch": "x", "baseCommit": "y", "repositoryRoot": "z"})
	must(t, err)
	if got := handle.StateOf(f.session).Created; !reflect.DeepEqual(got, before) {
		t.Fatalf("created %+v", got)
	}
}

func TestArchiveKeepsOneEntryPerEnteredDirectoryAndReclaimsOnlyCreations(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{})
	handle := f.worktrees.projection
	visitor := f.create("visitor", &session.SessionHeaderMeta{Cwd: f.root})
	_, err := session.AppendPluginRecord(visitor, EnteredRecord, map[string]any{"path": f.worktree.Path, "branch": "first", "repositoryRoot": f.root})
	must(t, err)
	_, err = session.AppendPluginRecord(visitor, EnteredRecord, map[string]any{"path": f.worktree.Path, "repositoryRoot": f.root})
	must(t, err)
	state := handle.StateOf(visitor)
	if len(state.Created) != 0 || !reflect.DeepEqual(state.Entered, []EnteredWorktree{{Path: f.worktree.Path, RepositoryRoot: f.root}}) {
		t.Fatalf("state %+v", state)
	}
	_, err = session.AppendPluginRecord(visitor, EnteredRecord, map[string]any{"path": "", "repositoryRoot": f.root})
	must(t, err)
	if got := handle.StateOf(visitor); !reflect.DeepEqual(got, state) {
		t.Fatalf("state %+v", got)
	}
	snapshot, err := f.projections.Snapshot(visitor, sessionprojection.KeySelection(ProjectionKey))
	must(t, err)
	if view, ok := snapshot.Values[ProjectionKey].([]WorktreeCreation); !ok || len(view) != 0 {
		t.Fatalf("view %#v", snapshot.Values[ProjectionKey])
	}

	f.archive(visitor.ID())
	if got := f.worktrees.CleanupOf(visitor.ID(), nil); got != nil {
		t.Fatalf("cleanup %+v", got)
	}
	wantPresent(t, f.worktree.Path)
}

func TestArchiveRegistersNoAttemptWhileRetainOnArchiveIsSetAndResumesOnceCleared(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{retainOnArchive: true})
	f.archive(f.session.ID())
	if got := f.worktrees.CleanupOf(f.session.ID(), nil); got != nil {
		t.Fatalf("cleanup %+v", got)
	}
	wantPresent(t, f.worktree.Path)
	f.unarchive(f.session.ID())
	// DSH `fiber.update({ retainOnArchive: false })` of a volatile field
	// replaces the live reference's snapshot without restarting the row.
	cleared, err := cosmokit.CreateVolatile(false)
	must(t, err)
	cosmokit.UpdateVolatile(f.worktrees.config.RetainOnArchive, cleared)
	f.archive(f.session.ID())
	f.wantSettled(f.session, CleanupRemoved)
}

func TestArchiveWithdrawsListenersBeforeDrainingSoDisposalServesNoStaleResult(t *testing.T) {
	f := archiveFixtureOf(t, archiveOptions{})
	entered, release := holdRemoval(t, func() (bool, error) { return false, nil })
	f.archive(f.session.ID())
	<-entered
	scheduled := f.worktrees.CleanupOf(f.session.ID(), nil)
	if scheduled == nil {
		t.Fatal("no attempt")
	}
	f.worktrees.mu.Lock()
	reclamation := f.worktrees.reclamation
	f.worktrees.mu.Unlock()
	result := make(chan *WorktreeCleanup, 1)
	go func() { result <- f.worktrees.CleanupOf(f.session.ID(), &scheduled.Revision) }()
	disposed := make(chan struct{})
	go func() {
		_ = f.ctx.DisposeAll()
		close(disposed)
	}()
	// DSH's dispose aborts the reclamation synchronously before the test
	// releases the removal; wait for the same point.
	for deadline := time.Now().Add(10 * time.Second); reclamation.lifetime.Err() == nil; {
		if time.Now().After(deadline) {
			t.Fatal("disposal never stopped reclamation")
		}
		time.Sleep(time.Millisecond)
	}
	release()
	<-disposed
	if got := <-result; got != nil {
		t.Fatalf("cleanup %+v", got)
	}
	wantPresent(t, f.worktree.Path)
}
