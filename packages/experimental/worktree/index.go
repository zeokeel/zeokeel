// Port of DSH packages/experimental/worktree/src/index.ts.
//
// Creates a new Git branch and checkout, then changes the calling Session's
// working directory; moves the Session into an existing checkout of the pool;
// returns the Session to the source checkout; restores a removed checkout.

package worktree

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sandboxpolicygit "github.com/zeokeel/zeokeel/packages/experimental/sandbox-policy-git"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service name (`ctx.worktrees`).
const ServiceName = "worktrees"

// Key resolves `ctx.worktrees`.
var Key = cordis.NewServiceKey[*WorktreeService](ServiceName)

// Config is DSH `WorktreeService.Config`: worktree location, generated names,
// executables, subprocess resource limits, and the archive cleanup switch.
var Config = schemastery.Object(
	schemastery.Field("retainOnArchive", schemastery.Boolean().Default(false).Volatile()),
	schemastery.Field("directory", schemastery.String().Default(".agents/worktrees")),
	schemastery.Field("namePrefix", schemastery.String().Default("dsh-")),
	schemastery.Field("gitCommand", schemastery.String().Default("git")),
	schemastery.Field("nodeCommand", schemastery.String().Default("node")),
	schemastery.Field("timeoutMs", schemastery.Number().Default(float64(300_000))),
	schemastery.Field("graceMs", schemastery.Number().Default(float64(3_000))),
	schemastery.Field("maxOutputBytes", schemastery.Number().Default(float64(65_536))),
)

// WorktreeConfig is the decoded Config.
type WorktreeConfig struct {
	// RetainOnArchive keeps every checkout when its Session is archived;
	// editable live from the Plugins page. nil reads as false.
	RetainOnArchive *cosmokit.Volatile `json:"retainOnArchive"`
	// Directory is the relative checkout pool inside the source repository.
	Directory string `json:"directory"`
	// NamePrefix prefixes automatically generated branch and checkout names.
	NamePrefix string `json:"namePrefix"`
	// GitCommand is the executable name or absolute execution-world path of a
	// Git release that honors `GIT_NO_LAZY_FETCH`.
	GitCommand string `json:"gitCommand"`
	// NodeCommand is the Node executable used for sandboxed directory allocation.
	NodeCommand string `json:"nodeCommand"`
	// TimeoutMs is the deadline in milliseconds for one command.
	TimeoutMs float64 `json:"timeoutMs"`
	// GraceMs is the subprocess termination grace in milliseconds.
	GraceMs float64 `json:"graceMs"`
	// MaxOutputBytes is the maximum captured bytes per subprocess output
	// stream; archive inspection streams `git status`, and inspection and
	// restoration stream the worktree listing, so it bounds only their stderr.
	MaxOutputBytes float64 `json:"maxOutputBytes"`
}

func (c WorktreeConfig) retainOnArchive() bool {
	if c.RetainOnArchive == nil {
		return false
	}
	retain, _ := c.RetainOnArchive.Get().(bool)
	return retain
}

func (c WorktreeConfig) process() ProcessConfig {
	return ProcessConfig{TimeoutMs: c.TimeoutMs, GraceMs: c.GraceMs, MaxOutputBytes: c.MaxOutputBytes}
}

// remoteRefs prefixes the full names of remote-tracking branches.
const remoteRefs = "refs/remotes/"

const maxSafeInteger = 1<<53 - 1

// gitRun runs one confined Git command; output with an exit code outside
// allowedExitCodes (nil = [0]) fails.
type gitRun func(directory string, args []string, allowedExitCodes []int, env map[string]*string) (CommandResult, error)

// relativePath rejects path traversal independently of Git's branch-name grammar.
func relativePath(value string) bool {
	if value == "" || strings.Contains(value, `\`) || strings.Contains(value, ":") {
		return false
	}
	for _, part := range strings.Split(value, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// Plugin is the `@deepseek-ai/dsh-experimental-worktree` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return ServiceName }

// Inject is DSH `static inject = ['workingDirectory', 'fs', 'subprocess',
// 'sandbox', 'sandboxPolicy', 'sessionProjections']`.
func (*Plugin) Inject() []string {
	return []string{workingdirectory.ServiceName, dshfs.ServiceName, subprocess.ServiceName, sandbox.ServiceName,
		sandboxpolicy.ServiceName, sessionprojection.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// WorktreeService creates retained Git worktrees under the mounted filesystem
// and sandbox providers, moves Sessions into and out of them, records each
// creation and entry in the Session log, and reclaims a clean, unreferenced
// checkout when the Session that created it is archived.
type WorktreeService struct {
	ctx         cordis.Context
	config      WorktreeConfig
	fs          dshfs.FileSystem
	policies    *sandboxpolicy.SandboxPolicyService
	directories *workingdirectory.WorkingDirectoryService
	projection  *sessionprojection.ProjectionHandle[WorktreeProjectionState]
	lifetime    context.Context
	stop        context.CancelCauseFunc
	pending     inflight

	mu          sync.Mutex
	checkouts   map[string]chan struct{}
	reclamation *WorktreeReclamation
}

// Activate validates the configuration, registers the `worktree` projection,
// loads the linked-worktree grant, installs reclamation where the Workspace
// archive events and the Session corpus exist, and provides `ctx.worktrees`.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config WorktreeConfig
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	if !relativePath(config.Directory) {
		return errors.New("worktree: directory must be a relative directory without dot segments")
	}
	if !relativePath(config.NamePrefix+"name") || strings.HasPrefix(config.NamePrefix, "-") {
		return errors.New("worktree: namePrefix must produce a relative branch name")
	}
	for _, field := range []struct{ key, value string }{{"gitCommand", config.GitCommand}, {"nodeCommand", config.NodeCommand}} {
		if strings.TrimSpace(field.value) == "" {
			return fmt.Errorf("worktree: %s must not be empty", field.key)
		}
	}
	for _, field := range []struct {
		key   string
		value float64
	}{{"timeoutMs", config.TimeoutMs}, {"graceMs", config.GraceMs}, {"maxOutputBytes", config.MaxOutputBytes}} {
		if field.value != math.Trunc(field.value) || math.Abs(field.value) > maxSafeInteger || field.value <= 0 || field.value > timeout.MaxTimerDelayMs {
			return fmt.Errorf("worktree: %s must be a positive integer no greater than %d", field.key, timeout.MaxTimerDelayMs)
		}
	}
	fs, err := ctx.Require(dshfs.Key)
	if err != nil {
		return err
	}
	policies, err := ctx.Require(sandboxpolicy.Key)
	if err != nil {
		return err
	}
	directories, err := ctx.Require(workingdirectory.Key)
	if err != nil {
		return err
	}
	lifetime, stop := context.WithCancelCause(context.Background())
	s := &WorktreeService{
		ctx: ctx, config: config, fs: fs, policies: policies, directories: directories,
		lifetime: lifetime, stop: stop, checkouts: map[string]chan struct{}{},
	}
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{func() {
			stop(NewWorktreeError("worktree service disposed", WORKTREE_UNAVAILABLE, nil))
			s.pending.closeAndWait()
		}}
	}); err != nil {
		return err
	}
	// The Forge panel draws the retain switch on this row's Plugins page.
	if err := dshsettings.ConfigurePresentation(ctx, dshsettings.Presentation{Auto: dshsettings.Bool(false)}); err != nil {
		return err
	}
	if s.projection, err = sessionprojection.Register(ctx, WorktreeProjection()); err != nil {
		return err
	}
	// Git in a worktree writes the repository's Git directory, outside the Session's workspace root.
	if fiber, err := ctx.Plugin(&sandboxpolicygit.Plugin{}, nil); err != nil {
		return err
	} else if fiber.State() != cordis.Active && fiber.Error() != nil {
		return fiber.Error()
	}
	// Reclamation needs the Workspace archive events and the Session corpus; without
	// them the service only creates and restores, as a headless profile composes it.
	if _, err := ctx.Inject([]string{workspace.ServiceName, sessionquery.ServiceName, session.ServiceName, workingdirectory.ServiceName}, func(scope cordis.Context) error {
		reclamation, err := NewWorktreeReclamation(scope, reclamationHost{s}, s.projection)
		if err != nil {
			return err
		}
		s.mu.Lock()
		s.reclamation = reclamation
		s.mu.Unlock()
		_, err = scope.Effect(func() cordis.Effect {
			return cordis.Effect{func() {
				s.mu.Lock()
				if s.reclamation == reclamation {
					s.reclamation = nil
				}
				s.mu.Unlock()
			}}
		})
		return err
	}); err != nil {
		return err
	}
	_, err = ctx.Provide(Key, s)
	return err
}

// reclamationHost exposes the service operations reclamation runs through.
type reclamationHost struct{ s *WorktreeService }

func (h reclamationHost) RetainOnArchive() bool { return h.s.config.retainOnArchive() }

func (h reclamationHost) ExclusiveCheckout(path string, body func() error) error {
	_, err := exclusiveCheckout(h.s, path, func() (struct{}, error) { return struct{}{}, body() })
	return err
}

func (h reclamationHost) RemoveCheckout(request CreatedWorktree, signal context.Context, admit func() bool) (bool, error) {
	return h.s.removeCheckout(RestoreWorktreeRequest(request), signal, admit)
}

// operationSignal is `AbortSignal.any([lifetime, signal])`.
func (s *WorktreeService) operationSignal(signal context.Context) (context.Context, func()) {
	if signal == nil {
		signal = context.Background()
	}
	joined, cancel := context.WithCancelCause(signal)
	stop := context.AfterFunc(s.lifetime, func() { cancel(context.Cause(s.lifetime)) })
	if s.lifetime.Err() != nil {
		cancel(context.Cause(s.lifetime))
	}
	return joined, func() { stop(); cancel(nil) }
}

// track runs one operation the service's disposal waits for.
func track[T any](s *WorktreeService, signal context.Context, body func(signal context.Context) (T, error)) (T, error) {
	var zero T
	control, done := s.operationSignal(signal)
	defer done()
	if err := aborted(control); err != nil {
		return zero, err
	}
	if !s.pending.add() {
		return zero, context.Cause(s.lifetime)
	}
	defer s.pending.done()
	return body(control)
}

// Create creates a fresh branch and checkout at a pinned local revision,
// then enters it. A request that asks to fetch first fetches its
// remote-tracking branch, only that branch and without tags, then pins the
// fetched commit. Existing branches or checkout paths fail. Uncommitted files
// stay in the source checkout. Checkout disables configured clean, smudge,
// and process filters without changing Git config. Repository-local
// replacement refs still apply; BaseCommit reports the resolved object name.
// The new checkout becomes current only after Git setup succeeds. Failures
// may retain newly allocated Git/filesystem artifacts; no branch or checkout
// is removed automatically. onPhase (nil for none) receives each stage before
// it begins.
func (s *WorktreeService) Create(agent coreagent.Agent, request CreateWorktreeRequest, signal context.Context, onPhase func(phase CreateWorktreePhase)) (CreatedWorktree, error) {
	return track(s, signal, func(control context.Context) (CreatedWorktree, error) {
		spec, err := s.resolve(agent, request)
		if err != nil {
			return CreatedWorktree{}, err
		}
		return s.createCheckout(agent, spec, control, onPhase)
	})
}

// Restore checks out a removed worktree again at its recorded directory: its
// branch when the branch still exists, otherwise a new branch of the same
// name at BaseCommit. Only the missing target's unlocked registration is
// removed, and an existing directory fails. Changes that were never
// committed are not recovered. Checkout disables configured clean, smudge,
// and process filters, as creation does. The calling Session's working
// directory does not change. Failures may retain newly allocated
// Git/filesystem artifacts. onPhase never receives `fetch`.
func (s *WorktreeService) Restore(agent coreagent.Agent, request RestoreWorktreeRequest, signal context.Context, onPhase func(phase CreateWorktreePhase)) (RestoredWorktree, error) {
	return track(s, signal, func(control context.Context) (RestoredWorktree, error) {
		return exclusiveCheckout(s, request.Path, func() (RestoredWorktree, error) {
			return s.restoreCheckout(agent, request, control, onPhase)
		})
	})
}

// Enter moves the calling Session into an existing worktree in the pool of
// the checkout it works in. The directory the name selects must lie inside
// that pool and be a registered worktree of the repository; neither Git state
// nor files change. The Session's log records the entry, so Exit returns it
// to the checkout it entered from. Archiving the Session never removes a
// checkout it only entered.
func (s *WorktreeService) Enter(agent coreagent.Agent, request EnterWorktreeRequest, signal context.Context) (EnteredWorktree, error) {
	return track(s, signal, func(control context.Context) (EnteredWorktree, error) {
		return s.enterCheckout(agent, request, control)
	})
}

// ExitedWorktree is the worktree Exit left: a CreatedWorktree (BaseCommit
// set) or an EnteredWorktree, with their JSON shapes.
type ExitedWorktree struct {
	Path           string  `json:"path"`
	Branch         *string `json:"branch,omitempty"`
	BaseCommit     *string `json:"baseCommit,omitempty"`
	RepositoryRoot string  `json:"repositoryRoot"`
}

// Exit returns the calling Session from the worktree it works in to the
// checkout it entered that worktree from: the source checkout of a creation,
// or the checkout whose pool holds an entered worktree. The worktree is the
// recorded creation or entry, the Session's own or fork-inherited, with the
// longest directory containing the Session's current directory. Its checkout
// and branch remain.
func (s *WorktreeService) Exit(agent coreagent.Agent, signal context.Context) (ExitedWorktree, error) {
	control, done := s.operationSignal(signal)
	defer done()
	if err := aborted(control); err != nil {
		return ExitedWorktree{}, err
	}
	cwd, err := s.directories.Ensure(control, agent)
	if err != nil {
		return ExitedWorktree{}, err
	}
	state := s.projection.StateOf(agent.Session())
	var left *ExitedWorktree
	candidates := make([]ExitedWorktree, 0, len(state.Entered)+len(state.Created))
	for _, entered := range state.Entered {
		candidates = append(candidates, ExitedWorktree{Path: entered.Path, Branch: entered.Branch, RepositoryRoot: entered.RepositoryRoot})
	}
	for _, creation := range state.Created {
		created := creation.Worktree
		branch, base := created.Branch, created.BaseCommit
		candidates = append(candidates, ExitedWorktree{Path: created.Path, Branch: &branch, BaseCommit: &base, RepositoryRoot: created.RepositoryRoot})
	}
	// Among records of one directory the last wins: a creation, which carries the base commit, over an entry.
	for index := range candidates {
		worktree := &candidates[index]
		if Within(worktree.Path, cwd) && (left == nil || len(worktree.Path) >= len(left.Path)) {
			left = worktree
		}
	}
	if left == nil {
		return ExitedWorktree{}, NewWorktreeError("cannot exit a worktree: no recorded worktree contains the working directory "+jsonString(cwd), WORKTREE_NOT_ENTERED, nil)
	}
	if _, err := s.directories.Set(control, agent, left.RepositoryRoot); err != nil {
		return ExitedWorktree{}, err
	}
	return *left, nil
}

// CleanupOf reads the archive cleanup of a Session's created checkout;
// waiting never starts one. nil without the Workspace and query providers. A
// nil revision reads at once; a matching revision waits for that attempt to
// settle. It returns nil when none exists, the revision was superseded, or
// the service is stopping.
func (s *WorktreeService) CleanupOf(sessionID session.SessionID, revision *int) *WorktreeCleanup {
	s.mu.Lock()
	reclamation := s.reclamation
	s.mu.Unlock()
	if reclamation == nil {
		return nil
	}
	return reclamation.CleanupOf(sessionID, revision)
}

// removeCheckout inspects a recorded checkout and, when eligible and
// admitted, removes it and its registration without force or branch
// deletion. Archiving is the user's authorization, so Git runs unconfined by
// any Session's sandbox policy; the inspection bounds it to a clean checkout
// of the configured pool registered on the recorded branch. A failure can
// leave a partial directory; the branch stays.
func (s *WorktreeService) removeCheckout(request RestoreWorktreeRequest, signal context.Context, admit func() bool) (bool, error) {
	return track(s, signal, func(control context.Context) (bool, error) {
		policy := sandbox.SandboxExecutionPolicy{Mode: "danger-full-access", WorkspaceRoot: request.RepositoryRoot}
		run := s.gitRunner(policy, control)
		git := GitCommands{
			Read: func(directory string, args []string) (CommandResult, error) { return run(directory, args, nil, nil) },
			Scan: s.gitScanner(policy, control),
		}
		return removeCheckoutStep(control, s.fs, s.config.Directory, request, git, admit)
	})
}

// exclusiveCheckout runs body after every operation on path that was
// requested earlier, and before any requested later.
func exclusiveCheckout[T any](s *WorktreeService, path string, body func() (T, error)) (T, error) {
	s.mu.Lock()
	previous := s.checkouts[path]
	mine := make(chan struct{})
	s.checkouts[path] = mine
	s.mu.Unlock()
	defer func() {
		close(mine)
		s.mu.Lock()
		if s.checkouts[path] == mine {
			delete(s.checkouts, path)
		}
		s.mu.Unlock()
	}()
	if previous != nil {
		<-previous
	}
	return body()
}

type worktreeSpec struct {
	branch   string
	revision string
	// fetch reports whether the remote-tracking branch revision is fetched before it is resolved.
	fetch bool
}

func (s *WorktreeService) resolve(agent coreagent.Agent, request CreateWorktreeRequest) (worktreeSpec, error) {
	branch := ""
	if request.Name != nil {
		branch = *request.Name
	} else {
		branch = GeneratedWorktreeName(s.config.NamePrefix, agent.Session().ID())
	}
	if !relativePath(branch) || strings.HasPrefix(branch, "-") {
		return worktreeSpec{}, NewWorktreeError("worktree name must be a relative Git branch name", WORKTREE_INVALID_ARGUMENT, nil)
	}
	revision := "HEAD"
	if request.From != nil {
		revision = *request.From
	}
	if revision == "" {
		return worktreeSpec{}, NewWorktreeError("worktree from must name a local commit, branch, or tag", WORKTREE_INVALID_ARGUMENT, nil)
	}
	fetch := request.Fetch != nil && *request.Fetch
	if fetch && !strings.HasPrefix(revision, remoteRefs) {
		return worktreeSpec{}, NewWorktreeError("worktree fetch needs from to name a remote-tracking branch under refs/remotes/", WORKTREE_INVALID_ARGUMENT, nil)
	}
	return worktreeSpec{branch: branch, revision: revision, fetch: fetch}, nil
}

func phase(onPhase func(CreateWorktreePhase), value CreateWorktreePhase) {
	if onPhase != nil {
		onPhase(value)
	}
}

func (s *WorktreeService) resolvePolicy(sess *session.Session) (sandbox.SandboxExecutionPolicy, error) {
	return s.policies.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: sess})
}

func (s *WorktreeService) createCheckout(agent coreagent.Agent, spec worktreeSpec, signal context.Context, onPhase func(CreateWorktreePhase)) (CreatedWorktree, error) {
	branch, revision := spec.branch, spec.revision
	if spec.fetch {
		phase(onPhase, PhaseFetch)
	} else {
		phase(onPhase, PhasePrepare)
	}
	cwd, err := s.directories.Ensure(signal, agent)
	if err != nil {
		return CreatedWorktree{}, err
	}
	policy, err := s.resolvePolicy(agent.Session())
	if err != nil {
		return CreatedWorktree{}, err
	}
	run := s.gitRunner(policy, signal)
	if err := assertBranchName(run, cwd, branch, "worktree name"); err != nil {
		return CreatedWorktree{}, err
	}
	rootOutput, err := run(cwd, []string{"rev-parse", "--show-toplevel"}, nil, nil)
	if err != nil {
		return CreatedWorktree{}, err
	}
	rootTarget, err := s.fs.Resolve(signal, trimLineEnd(rootOutput.Stdout), dshfs.ResolveOptions{Cwd: cwd})
	if err != nil {
		return CreatedWorktree{}, err
	}
	repositoryRoot := s.fs.ProcessPath(rootTarget)
	if spec.fetch {
		if err := fetchRemoteBranch(run, repositoryRoot, revision); err != nil {
			return CreatedWorktree{}, err
		}
		phase(onPhase, PhasePrepare)
	}
	base, err := run(repositoryRoot, []string{"rev-parse", "--verify", "--end-of-options", revision + "^{commit}"}, nil, nil)
	if err != nil {
		return CreatedWorktree{}, err
	}
	baseCommit := strings.TrimSpace(base.Stdout)
	existing, err := run(repositoryRoot, []string{"show-ref", "--verify", "--quiet", "refs/heads/" + branch}, []int{0, 1}, nil)
	if err != nil {
		return CreatedWorktree{}, err
	}
	if existing.ExitCode == 0 {
		return CreatedWorktree{}, NewWorktreeError("worktree branch already exists: "+branch, WORKTREE_ALREADY_EXISTS, nil)
	}
	pool, err := s.fs.Resolve(signal, s.config.Directory, dshfs.ResolveOptions{Cwd: repositoryRoot})
	if err != nil {
		return CreatedWorktree{}, err
	}
	poolPath := s.fs.ProcessPath(pool)
	destination, err := s.fs.Resolve(signal, branch, dshfs.ResolveOptions{Cwd: poolPath})
	if err != nil {
		return CreatedWorktree{}, err
	}
	path := s.fs.ProcessPath(destination)
	if info, err := s.fs.Lstat(signal, path, dshfs.ResolveOptions{}); err != nil {
		return CreatedWorktree{}, err
	} else if info != nil {
		return CreatedWorktree{}, NewWorktreeError("worktree path already exists: "+path, WORKTREE_ALREADY_EXISTS, nil)
	}
	created, err := func() (CreatedWorktree, error) {
		if err := s.prepareDirectory(policy, repositoryRoot, poolPath, path, signal); err != nil {
			return CreatedWorktree{}, err
		}
		if _, err := run(repositoryRoot, []string{"--work-tree", repositoryRoot, "worktree", "add", "--no-checkout", "-b", branch, "--", path, baseCommit}, nil, nil); err != nil {
			return CreatedWorktree{}, err
		}
		overrides, err := filterOverrides(run, path)
		if err != nil {
			return CreatedWorktree{}, err
		}
		phase(onPhase, PhaseCheckout)
		if _, err := run(path, []string{"--work-tree", path, "reset", "--hard", "--no-recurse-submodules", baseCommit}, nil, overrides); err != nil {
			return CreatedWorktree{}, err
		}
		canonicalPath, err := s.directories.Set(signal, agent, path)
		if err != nil {
			return CreatedWorktree{}, err
		}
		created := CreatedWorktree{Path: canonicalPath, Branch: branch, BaseCommit: baseCommit, RepositoryRoot: repositoryRoot}
		if _, err := session.AppendPluginRecord(agent.Session(), CreatedRecord, created); err != nil {
			return CreatedWorktree{}, err
		}
		return created, nil
	}()
	if err != nil {
		return CreatedWorktree{}, retainedFailure(fmt.Sprintf("Could not finish worktree %s at %s. Any created checkout and branch are retained.", branch, path), err)
	}
	return created, nil
}

func (s *WorktreeService) enterCheckout(agent coreagent.Agent, request EnterWorktreeRequest, signal context.Context) (EnteredWorktree, error) {
	name := request.Name
	if !relativePath(name) {
		return EnteredWorktree{}, NewWorktreeError("worktree name must be a relative path inside the worktree pool", WORKTREE_INVALID_ARGUMENT, nil)
	}
	cwd, err := s.directories.Ensure(signal, agent)
	if err != nil {
		return EnteredWorktree{}, err
	}
	policy, err := s.resolvePolicy(agent.Session())
	if err != nil {
		return EnteredWorktree{}, err
	}
	rootOutput, err := s.gitRunner(policy, signal)(cwd, []string{"rev-parse", "--show-toplevel"}, nil, nil)
	if err != nil {
		return EnteredWorktree{}, err
	}
	rootTarget, err := s.fs.Resolve(signal, trimLineEnd(rootOutput.Stdout), dshfs.ResolveOptions{Cwd: cwd})
	if err != nil {
		return EnteredWorktree{}, err
	}
	repositoryRoot := s.fs.ProcessPath(rootTarget)
	pool, err := s.fs.Resolve(signal, s.config.Directory, dshfs.ResolveOptions{Cwd: repositoryRoot})
	if err != nil {
		return EnteredWorktree{}, err
	}
	poolPath := s.fs.ProcessPath(pool)
	target, err := s.fs.Resolve(signal, name, dshfs.ResolveOptions{Cwd: poolPath})
	if err != nil {
		return EnteredWorktree{}, err
	}
	// A link that leaves the pool resolves outside it; only a directory inside the pool may become the workspace.
	var fields []string
	if s.fs.Contains(pool, target) {
		if fields, err = Registration(signal, s.fs, repositoryRoot, target, s.gitScanner(policy, signal)); err != nil {
			return EnteredWorktree{}, err
		}
	}
	if fields == nil {
		return EnteredWorktree{}, NewWorktreeError(fmt.Sprintf("cannot enter worktree %s: %s holds no registered worktree of that name", jsonString(name), poolPath), WORKTREE_NOT_FOUND, nil)
	}
	var branch *string
	if index := slices.IndexFunc(fields, func(field string) bool { return strings.HasPrefix(field, "branch refs/heads/") }); index >= 0 {
		name := strings.TrimPrefix(fields[index], "branch refs/heads/")
		branch = &name
	}
	path, err := s.directories.Set(signal, agent, s.fs.ProcessPath(target))
	if err != nil {
		return EnteredWorktree{}, err
	}
	entered := EnteredWorktree{Path: path, Branch: branch, RepositoryRoot: repositoryRoot}
	if _, err := session.AppendPluginRecord(agent.Session(), EnteredRecord, entered); err != nil {
		return EnteredWorktree{}, err
	}
	return entered, nil
}

var fullObjectName = regexp.MustCompile(`(?i)^(?:[a-f\d]{40}|[a-f\d]{64})$`)

func (s *WorktreeService) restoreCheckout(agent coreagent.Agent, request RestoreWorktreeRequest, signal context.Context, onPhase func(CreateWorktreePhase)) (RestoredWorktree, error) {
	path, branch, baseCommit, repositoryRoot := request.Path, request.Branch, request.BaseCommit, request.RepositoryRoot
	phase(onPhase, PhasePrepare)
	policy, err := s.sourcePolicy(agent.Session(), repositoryRoot)
	if err != nil {
		return RestoredWorktree{}, err
	}
	run := s.gitRunner(policy, signal)
	exists := func() (bool, error) {
		info, err := s.fs.Lstat(signal, path, dshfs.ResolveOptions{})
		return info != nil, err
	}
	if present, err := exists(); err != nil {
		return RestoredWorktree{}, err
	} else if present {
		return RestoredWorktree{}, NewWorktreeError("worktree path already exists: "+path, WORKTREE_ALREADY_EXISTS, nil)
	}
	if !relativePath(branch) || strings.HasPrefix(branch, "-") {
		return RestoredWorktree{}, NewWorktreeError("worktree branch must be a relative Git branch name", WORKTREE_INVALID_ARGUMENT, nil)
	}
	if !fullObjectName.MatchString(baseCommit) {
		return RestoredWorktree{}, NewWorktreeError("worktree baseCommit must be a full commit object name", WORKTREE_INVALID_ARGUMENT, nil)
	}
	read := func(directory string, args []string) (CommandResult, error) { return run(directory, args, nil, nil) }
	identity, err := CheckoutIdentityOf(signal, s.fs, s.config.Directory, request, read)
	if err != nil {
		return RestoredWorktree{}, err
	}
	if identity == nil {
		return RestoredWorktree{}, NewWorktreeError("worktree restoration must use a canonical directory inside the configured pool of the source checkout root", WORKTREE_INVALID_ARGUMENT, nil)
	}
	if err := assertBranchName(run, repositoryRoot, branch, "worktree branch"); err != nil {
		return RestoredWorktree{}, err
	}
	if _, err := run(repositoryRoot, []string{"rev-parse", "--verify", "--end-of-options", baseCommit + "^{commit}"}, nil, nil); err != nil {
		return RestoredWorktree{}, err
	}
	fields, err := Registration(signal, s.fs, repositoryRoot, identity.Target, s.gitScanner(policy, signal))
	if err != nil {
		return RestoredWorktree{}, err
	}
	if fields != nil {
		if slices.ContainsFunc(fields, func(field string) bool { return field == "locked" || strings.HasPrefix(field, "locked ") }) {
			return RestoredWorktree{}, NewWorktreeError("worktree is locked: "+path, WORKTREE_LOCKED, nil)
		}
		if present, err := exists(); err != nil {
			return RestoredWorktree{}, err
		} else if present {
			return RestoredWorktree{}, NewWorktreeError("worktree path already exists: "+path, WORKTREE_ALREADY_EXISTS, nil)
		}
		if _, err := run(repositoryRoot, []string{"worktree", "remove", "--", path}, nil, nil); err != nil {
			return RestoredWorktree{}, err
		}
	}
	existing, err := run(repositoryRoot, []string{"show-ref", "--verify", "--quiet", "refs/heads/" + branch}, []int{0, 1}, nil)
	if err != nil {
		return RestoredWorktree{}, err
	}
	branchRecreated := existing.ExitCode != 0
	err = func() error {
		pool, err := s.fs.Resolve(signal, s.config.Directory, dshfs.ResolveOptions{Cwd: repositoryRoot})
		if err != nil {
			return err
		}
		if err := s.prepareDirectory(policy, repositoryRoot, s.fs.ProcessPath(pool), path, signal); err != nil {
			return err
		}
		args := []string{"--work-tree", repositoryRoot, "worktree", "add", "--no-checkout"}
		if branchRecreated {
			args = append(args, "-b", branch, "--", path, baseCommit)
		} else {
			args = append(args, "--", path, branch)
		}
		if _, err := run(repositoryRoot, args, nil, nil); err != nil {
			return err
		}
		overrides, err := filterOverrides(run, path)
		if err != nil {
			return err
		}
		phase(onPhase, PhaseCheckout)
		_, err = run(path, []string{"--work-tree", path, "reset", "--hard", "--no-recurse-submodules", "HEAD"}, nil, overrides)
		return err
	}()
	if err != nil {
		return RestoredWorktree{}, retainedFailure(fmt.Sprintf("Could not restore worktree %s at %s. Any created checkout and branch are retained.", branch, path), err)
	}
	return RestoredWorktree{Path: path, BranchRecreated: branchRecreated}, nil
}

// sourcePolicy is the policy restoration runs under: the Session's mode and
// grants, bounded by the source checkout of the recorded worktree instead of
// the Session's own root, which may be the worktree directory, removed or
// being removed.
func (s *WorktreeService) sourcePolicy(sess *session.Session, repositoryRoot string) (sandbox.SandboxExecutionPolicy, error) {
	policy, err := s.resolvePolicy(sess)
	if err != nil {
		return policy, err
	}
	policy.WorkspaceRoot = repositoryRoot
	return policy, nil
}

// gitRunner confines Git commands to the caller's sandbox policy, collecting bounded stdout.
func (s *WorktreeService) gitRunner(policy sandbox.SandboxExecutionPolicy, signal context.Context) gitRun {
	return func(directory string, args []string, allowedExitCodes []int, env map[string]*string) (CommandResult, error) {
		return RunCommand(s.ctx, s.config.process(), policy, directory, s.gitArgv(args), signal, allowedExitCodes, env)
	}
}

// gitScanner confines Git commands to the caller's sandbox policy, streaming stdout instead of collecting it.
func (s *WorktreeService) gitScanner(policy sandbox.SandboxExecutionPolicy, signal context.Context) GitScan {
	return func(directory string, args []string, onField func(string) bool) (bool, error) {
		return ScanCommand(s.ctx, s.config.process(), policy, directory, s.gitArgv(args), signal, onField)
	}
}

// gitArgv is the configured Git executable with hooks and the filesystem
// monitor disabled, followed by args.
func (s *WorktreeService) gitArgv(args []string) []string {
	return append([]string{s.config.GitCommand, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)
}

// prepareDirectory allocates the checkout directory exclusively inside the
// pool, creating a self-ignoring pool when it is new.
func (s *WorktreeService) prepareDirectory(policy sandbox.SandboxExecutionPolicy, repositoryRoot, poolPath, path string, signal context.Context) error {
	_, err := RunCommand(s.ctx, s.config.process(), policy, repositoryRoot,
		[]string{s.config.NodeCommand, "--input-type=module", "-e", PrepareDirectory, poolPath, path}, signal, nil, nil)
	return err
}

// assertBranchName rejects a name Git does not accept as a branch; field is
// the request field named in the failure.
func assertBranchName(run gitRun, directory, branch, field string) error {
	checked, err := run(directory, []string{"check-ref-format", "refs/heads/" + branch}, []int{0, 1}, nil)
	if err != nil {
		return err
	}
	if checked.ExitCode != 0 {
		return NewWorktreeError(field+" must be a valid Git branch name", WORKTREE_INVALID_ARGUMENT, nil)
	}
	return nil
}

var lineBreak = regexp.MustCompile(`\r?\n`)

// fetchRemoteBranch fetches one remote branch into its remote-tracking
// branch ref (`refs/remotes/<remote>/<branch>`), without tags, submodules,
// `FETCH_HEAD`, or automatic maintenance. It fails with
// `WORKTREE_INVALID_ARGUMENT` when no configured remote owns ref, and with
// the command's failure when listing the remotes or fetching fails.
func fetchRemoteBranch(run gitRun, repositoryRoot, ref string) error {
	rest := strings.TrimPrefix(ref, remoteRefs)
	listed, err := run(repositoryRoot, []string{"remote"}, nil, nil)
	if err != nil {
		return err
	}
	// A remote name may contain slashes, so the longest configured name that owns the ref wins.
	var names []string
	for _, name := range lineBreak.Split(listed.Stdout, -1) {
		if name != "" && strings.HasPrefix(rest, name+"/") {
			names = append(names, name)
		}
	}
	sort.SliceStable(names, func(i, j int) bool { return len(names[i]) > len(names[j]) })
	branch := ""
	if len(names) > 0 {
		branch = rest[len(names[0])+1:]
	}
	if len(names) == 0 || !relativePath(branch) {
		return NewWorktreeError("worktree from is not a remote-tracking branch of a configured remote: "+ref, WORKTREE_INVALID_ARGUMENT, nil)
	}
	_, err = run(repositoryRoot, []string{
		"fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", "--no-auto-maintenance",
		"--end-of-options", names[0], "+refs/heads/" + branch + ":" + ref,
	}, nil, nil)
	return err
}

// retainedError is a failure with retained-artifact context whose cause
// keeps its identity for errors.Is (a cancellation stays a cancellation).
type retainedError struct {
	message string
	cause   error
}

func (e *retainedError) Error() string { return e.message }
func (e *retainedError) Unwrap() error { return e.cause }

// retainedFailure adds retained-artifact context to a failure without
// changing its routable identity: a HarnessError keeps its name and code, and
// caller cancellation stays a cancellation. A HarnessError subtype other than
// WorktreeError is rebuilt as a plain HarnessError, so callers route on name
// and code rather than on the original type.
func retainedFailure(context string, err error) error {
	message := context + " " + err.Error()
	var worktreeError *WorktreeError
	if errors.As(err, &worktreeError) {
		return NewWorktreeError(message, worktreeError.Code, err)
	}
	var harness *dsherror.HarnessError
	if errors.As(err, &harness) {
		return &dsherror.HarnessError{Name: harness.Name, Code: harness.Code, Message: message, Cause: err}
	}
	return &retainedError{message: message, cause: err}
}

// filterOverrides builds the environment that disables every configured
// clean, smudge, and process filter of the checkout for one command, without
// changing Git config: `GIT_CONFIG_*` overrides.
func filterOverrides(run gitRun, path string) (map[string]*string, error) {
	configured, err := run(path, []string{"config", "--null", "--name-only", "--get-regexp", `^filter\.`}, []int{0, 1}, nil)
	if err != nil {
		return nil, err
	}
	attributes := []string{"clean", "smudge", "process", "required"}
	var drivers []string
	seen := map[string]bool{}
	for _, key := range strings.Split(configured.Stdout, "\x00") {
		separator := strings.LastIndex(key, ".")
		if separator > len("filter.") && slices.Contains(attributes, key[separator+1:]) {
			driver := key[len("filter."):separator]
			if !seen[driver] {
				seen[driver] = true
				drivers = append(drivers, driver)
			}
		}
	}
	overrides := map[string]*string{"GIT_CONFIG_COUNT": str(strconv.Itoa(len(drivers) * 4))}
	index := 0
	for _, driver := range drivers {
		for _, attribute := range attributes {
			value := ""
			if attribute == "required" {
				value = "false"
			}
			overrides["GIT_CONFIG_KEY_"+strconv.Itoa(index)] = str("filter." + driver + "." + attribute)
			overrides["GIT_CONFIG_VALUE_"+strconv.Itoa(index)] = str(value)
			index++
		}
	}
	return overrides, nil
}

// jsonString is `JSON.stringify(value)` for a string.
func jsonString(value string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, r := range value {
		switch r {
		case '"':
			out.WriteString(`\"`)
		case '\\':
			out.WriteString(`\\`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		case '\b':
			out.WriteString(`\b`)
		case '\f':
			out.WriteString(`\f`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&out, `\u%04x`, r)
			} else {
				out.WriteRune(r)
			}
		}
	}
	out.WriteByte('"')
	return out.String()
}
