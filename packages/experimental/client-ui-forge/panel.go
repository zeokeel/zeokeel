// Port of DSH packages/experimental/client-ui-forge/src/panel.ts: live panel
// state of one followed Session, shared by all of its followers.

package clientuiforge

import (
	"context"
	"encoding/json"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
	forgesession "github.com/zeokeel/zeokeel/packages/experimental/forge-session"
	worktree "github.com/zeokeel/zeokeel/packages/experimental/worktree"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// PanelConfig is Git and diff limits plus the sign-in probe deadline.
type PanelConfig struct {
	DiffConfig
	// ReadinessTimeoutMs is the deadline for one provider sign-in probe.
	ReadinessTimeoutMs float64
	// StatusMaxAgeMs is the age past which the status is read at once.
	StatusMaxAgeMs float64
	// WorktreePrefix is the prefix of generated worktree branch names.
	WorktreePrefix string
}

// KeptPanel is what the panel of a Session leaves when its last follower left.
type KeptPanel struct {
	State      ForgePanelState
	Snapshots  map[string]forge.ChangeRequestSnapshot
	Blocker    *ForgeWorktreeBlocker
	Missing    *ForgeMissingWorktree
	Discovered *string
}

// upstream is the checkout's upstream branch and the remote URL it is looked
// up at.
type upstream struct {
	remote string
	branch string
}

// CreationAccessor reads the worktree operations a panel shows.
type CreationAccessor interface {
	Of(*session.Session) *ForgeWorktreeCreation
	RestorationOf(*session.Session) *ForgeWorktreeRestoration
	FailureOf(*session.Session) *ForgeWorktreeFailure
	WaitingOf(*session.Session) *ForgeWorktreeWaiting
}

// SessionPanel is the panel state of one Session.
type SessionPanel struct {
	ctx       cordis.Context
	config    PanelConfig
	session   *session.Session
	states    *sessionprojection.ProjectionHandle[ForgeWorktreeState]
	creations CreationAccessor
	revision  func(forge.ChangeRequestRef) int
	onIdle    func()

	lifetime context.Context
	stop     context.CancelCauseFunc

	mu           sync.Mutex
	current      ForgePanelState
	snapshots    map[string]forge.ChangeRequestSnapshot
	blocker      *ForgeWorktreeBlocker
	missing      *ForgeMissingWorktree
	followers    map[chan struct{}]bool
	discovered   *string
	unconfirmed  bool
	questioned   bool
	inspecting   bool
	rerun        bool
	busy         panelInflight
	stopWatching func()
}

// panelInflight counts running inspections and probes; once closed it admits
// no more.
type panelInflight struct {
	mu     sync.Mutex
	count  int
	closed bool
	idle   *sync.Cond
}

func (f *panelInflight) add() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return false
	}
	f.count++
	return true
}

func (f *panelInflight) done() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.count--
	if f.count == 0 && f.idle != nil {
		f.idle.Broadcast()
	}
}

func (f *panelInflight) closeAndWait() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	if f.idle == nil {
		f.idle = sync.NewCond(&f.mu)
	}
	for f.count > 0 {
		f.idle.Wait()
	}
}

// NewSessionPanel builds the panel and starts the first inspection.
func NewSessionPanel(
	ctx cordis.Context, config PanelConfig, sess *session.Session,
	states *sessionprojection.ProjectionHandle[ForgeWorktreeState], creations CreationAccessor,
	revision func(forge.ChangeRequestRef) int, kept *KeptPanel, onIdle func(),
) (*SessionPanel, error) {
	directories, ok := cordis.Get(ctx, workingdirectory.Key)
	if !ok {
		return nil, errNoWorkingDirectory
	}
	lifetime, stop := context.WithCancelCause(context.Background())
	panel := &SessionPanel{
		ctx: ctx, config: config, session: sess, states: states, creations: creations, revision: revision,
		onIdle: onIdle, lifetime: lifetime, stop: stop,
		snapshots: map[string]forge.ChangeRequestSnapshot{}, followers: map[chan struct{}]bool{},
	}
	directory := directories.Get(sess)
	start := (*KeptPanel)(nil)
	if kept != nil && kept.State.Directory == directory {
		start = kept
	}
	if start != nil {
		for url, snapshot := range start.Snapshots {
			panel.snapshots[url] = snapshot
		}
		panel.blocker = start.Blocker
		panel.missing = start.Missing
		panel.unconfirmed = start.State.Readiness == nil || start.State.Readiness.State != forge.ReadinessReady
	}
	changeRequests := panel.entries(sessionChangeRequests(ctx, sess))
	if start != nil && len(changeRequests) > 0 {
		panel.discovered = start.Discovered
	}
	if start == nil {
		panel.current = ForgePanelState{
			Directory: directory, Checkout: ForgeCheckoutState{State: CheckoutPending}, ChangeRequests: changeRequests,
			Worktree: panel.worktree(),
		}
	} else {
		panel.current = start.State
		panel.current.ChangeRequests = changeRequests
		panel.current.Worktree = panel.worktree()
	}
	sessions, ok := cordis.Get(ctx, forgesession.Key)
	if !ok {
		return nil, errNoForgeSession
	}
	disposer, err := sessions.Watch(ctx, sess, func(latest []forgesession.SessionChangeRequest) {
		panel.publishChangeRequests(panel.entries(latest))
		panel.confirmSignIn(latest)
	}, &forge.ChangeRequestWatchOptions{MaxAgeMs: int64Ptr(int64(config.StatusMaxAgeMs))})
	if err != nil {
		return nil, err
	}
	if disposer != nil {
		panel.stopWatching = func() { disposer.Dispose() }
	}
	panel.inspect()
	return panel, nil
}

var (
	errNoWorkingDirectory = errorString("forge-panel: the workingDirectory service is not available")
	errNoForgeSession     = errorString("forge-panel: the forgeSession service is not available")
	errNoForge            = errorString("forge-panel: the forge service is not available")
)

type errorString string

func (e errorString) Error() string { return string(e) }

// Keep names what the next panel of the Session starts from.
func (p *SessionPanel) Keep() *KeptPanel {
	p.mu.Lock()
	defer p.mu.Unlock()
	snapshots := map[string]forge.ChangeRequestSnapshot{}
	for url, snapshot := range p.snapshots {
		snapshots[url] = snapshot
	}
	return &KeptPanel{
		State: p.current, Snapshots: snapshots, Blocker: p.blocker, Missing: p.missing, Discovered: p.discovered,
	}
}

// Follow yields the current state, then each later state.
func (p *SessionPanel) Follow(signal context.Context, yield func(ForgePanelState) error) error {
	change := make(chan struct{})
	p.mu.Lock()
	p.followers[change] = true
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.followers, change)
		last := len(p.followers) == 0
		p.mu.Unlock()
		if last && p.onIdle != nil {
			p.onIdle()
		}
	}()
	var delivered *ForgePanelState
	for {
		if p.lifetime.Err() != nil {
			return nil
		}
		p.mu.Lock()
		current := p.current
		p.mu.Unlock()
		if delivered == nil || !sameJSON(*delivered, current) {
			snapshot := current
			delivered = &snapshot
			if err := yield(current); err != nil {
				return err
			}
			continue
		}
		select {
		case <-signal.Done():
			return context.Cause(signal)
		case <-p.lifetime.Done():
			return nil
		case <-change:
			next := make(chan struct{})
			p.mu.Lock()
			delete(p.followers, change)
			p.followers[next] = true
			p.mu.Unlock()
			change = next
		}
	}
}

// Observe reacts to one committed event of the Session.
func (p *SessionPanel) Observe(event session.SessionEvent) {
	switch event.Type {
	case "workspace-root/change":
		data, ok := asJSONObject(event.Data)
		if !ok {
			return
		}
		cwd, _ := data["cwd"].(string)
		p.publish(func(state ForgePanelState) ForgePanelState {
			state.Directory = cwd
			state.Checkout = ForgeCheckoutState{State: CheckoutPending}
			state.Local = nil
			return state
		})
		p.inspect()
	case "tool/result", "sandbox/mode":
		p.inspect()
	case "turn/start", "step/start":
		p.UpdateWorktree()
	default:
		if record, ok := session.PluginRecordOf(event); ok && record.Type == WORKTREE_RECORD {
			p.UpdateWorktree()
		}
	}
}

// UpdateWorktree republishes the worktree facts when they changed.
func (p *SessionPanel) UpdateWorktree() {
	worktreeFacts := p.worktree()
	p.publish(func(state ForgePanelState) ForgePanelState {
		state.Worktree = worktreeFacts
		return state
	})
}

// Restored forgets the missing worktree once it was checked out again.
func (p *SessionPanel) Restored() {
	p.mu.Lock()
	p.missing = nil
	p.mu.Unlock()
}

// Reinspect inspects the checkout again.
func (p *SessionPanel) Reinspect() { p.inspect() }

// CheckMissing checks again whether the worktree the Session works in is gone.
func (p *SessionPanel) CheckMissing(signal context.Context) (*ForgeMissingWorktree, error) {
	p.mu.Lock()
	directory := p.current.Directory
	p.mu.Unlock()
	missing, err := MissingWorktree(p.ctx, p.config.GitConfig, p.session, p.states.StateOf(p.session), directory,
		fuseContext(p.lifetime, signal))
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	same := p.current.Directory == directory
	if same {
		p.missing = missing
	}
	p.mu.Unlock()
	if same {
		p.UpdateWorktree()
	}
	return missing, nil
}

// Refresh reinspects the checkout, probes sign-in again, and polls every bound
// change request at once.
func (p *SessionPanel) Refresh() {
	p.mu.Lock()
	p.discovered = nil
	repository := p.current.Repository
	changeRequests := p.current.ChangeRequests
	p.mu.Unlock()
	done := make(chan struct{})
	if p.busy.add() {
		go func() {
			defer close(done)
			defer p.busy.done()
			p.inspectOnce()
		}()
	} else {
		close(done)
	}
	if repository != nil {
		p.probe(*repository)
	}
	for _, entry := range changeRequests {
		if entry.Ref != nil {
			if service, ok := cordis.Get(p.ctx, forge.Key); ok {
				service.Refresh(*entry.Ref, nil)
			}
		}
	}
	<-done
}

// Revisit brings the panel up to date after its surface showed again.
func (p *SessionPanel) Revisit() {
	p.mu.Lock()
	if len(p.current.ChangeRequests) == 0 {
		p.discovered = nil
	}
	repository, readiness := p.current.Repository, p.current.Readiness
	changeRequests := p.current.ChangeRequests
	p.mu.Unlock()
	done := make(chan struct{})
	if p.busy.add() {
		go func() {
			defer close(done)
			defer p.busy.done()
			p.inspectOnce()
		}()
	} else {
		close(done)
	}
	if repository != nil && readiness != nil && readiness.State != forge.ReadinessReady {
		p.probe(*repository)
	}
	for _, entry := range changeRequests {
		if entry.Ref != nil {
			if service, ok := cordis.Get(p.ctx, forge.Key); ok {
				service.Refresh(*entry.Ref, &forge.ChangeRequestWatchOptions{MaxAgeMs: int64Ptr(int64(p.config.StatusMaxAgeMs))})
			}
		}
	}
	<-done
}

// ReviewChanged publishes the review revisions after a review change.
func (p *SessionPanel) ReviewChanged() {
	p.publishChangeRequests(p.entries(sessionChangeRequests(p.ctx, p.session)))
}

// Dispose stops inspections, probes, and the watch, and ends every follower.
func (p *SessionPanel) Dispose() {
	p.stop(nil)
	if p.stopWatching != nil {
		p.stopWatching()
	}
	p.busy.closeAndWait()
}

// entries maps DSH's session change requests to panel entries.
func (p *SessionPanel) entries(changeRequests []forgesession.SessionChangeRequest) []ForgePanelChangeRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	entries := make([]ForgePanelChangeRequest, 0, len(changeRequests))
	service, hasForge := cordis.Get(p.ctx, forge.Key)
	for _, entry := range changeRequests {
		if entry.Update != nil && entry.Update.Snapshot != nil {
			p.snapshots[entry.URL] = *entry.Update.Snapshot
		}
		revision := 0
		var description *forge.ForgeDescription
		if entry.Ref != nil {
			revision = p.revision(*entry.Ref)
			if hasForge {
				if described, ok := service.Describe(entry.Ref.Repository.Forge); ok {
					description = &described
				}
			}
		}
		var snapshot *forge.ChangeRequestSnapshot
		if held, ok := p.snapshots[entry.URL]; ok {
			snapshot = &held
		}
		entries = append(entries, ForgePanelChangeRequest{
			SessionChangeRequest: entry, Forge: description, Snapshot: snapshot, ReviewRevision: revision,
		})
	}
	return entries
}

func (p *SessionPanel) worktree() ForgePanelWorktree {
	state := p.states.StateOf(p.session)
	_, hasWorktrees := ctxWorktrees(p.ctx)
	p.mu.Lock()
	blocker, missing := p.blocker, p.missing
	p.mu.Unlock()
	editable := hasWorktrees && !state.Locked && state.Created == nil
	return ForgePanelWorktree{
		Editable: editable, Blocker: blocker, NamePrefix: p.config.WorktreePrefix, Request: state.Request,
		Created: state.Created, Creation: p.creations.Of(p.session), Failure: p.creations.FailureOf(p.session),
		Missing: missing, Restoration: p.creations.RestorationOf(p.session), Waiting: p.creations.WaitingOf(p.session),
	}
}

// publish replaces the state when it changed and wakes every follower.
func (p *SessionPanel) publish(change func(ForgePanelState) ForgePanelState) {
	p.mu.Lock()
	next := change(p.current)
	if sameJSON(next, p.current) {
		p.mu.Unlock()
		return
	}
	p.current = next
	followers := make([]chan struct{}, 0, len(p.followers))
	for follower := range p.followers {
		followers = append(followers, follower)
	}
	p.mu.Unlock()
	for _, follower := range followers {
		close(follower)
	}
}

func (p *SessionPanel) publishChangeRequests(entries []ForgePanelChangeRequest) {
	p.publish(func(state ForgePanelState) ForgePanelState {
		state.ChangeRequests = entries
		return state
	})
}

// inspect runs one inspection at a time, with one trailing rerun.
func (p *SessionPanel) inspect() {
	if p.lifetime.Err() != nil {
		return
	}
	if !p.busy.add() {
		return
	}
	go func() {
		defer p.busy.done()
		p.inspectOnce()
	}()
}

func (p *SessionPanel) inspectOnce() {
	p.mu.Lock()
	p.rerun = false
	p.mu.Unlock()
	p.inspectPass()
	p.mu.Lock()
	again := p.rerun
	p.mu.Unlock()
	if again {
		p.inspectPass()
	}
}

// inspectPass inspects the checkout and publishes the result.
func (p *SessionPanel) inspectPass() {
	p.mu.Lock()
	directory := p.current.Directory
	p.mu.Unlock()
	checkout := ForgeCheckoutState{State: CheckoutNone}
	var repository *forge.ForgeRepository
	var blocker *ForgeWorktreeBlocker
	var local *ForgeLocalChanges
	var tracked *upstream
	inspection, err := InspectCheckout(p.ctx, p.config.GitConfig, p.session, directory, p.lifetime)
	if err != nil {
		checkout = ForgeCheckoutState{State: CheckoutFailed, Message: messageOf(err)}
	} else if inspection == nil {
		notGit := WorktreeBlockerNotGit
		blocker = &notGit
	} else {
		checkout = ForgeCheckoutState{State: CheckoutReady, Checkout: inspection.Checkout}
		repository = p.recognize(inspection)
		tracked = p.upstreamOf(inspection)
		blocker = p.blockerOf(inspection)
		local = p.localOf(inspection)
	}
	var missing *ForgeMissingWorktree
	if found, missingErr := MissingWorktree(p.ctx, p.config.GitConfig, p.session, p.states.StateOf(p.session), directory, p.lifetime); missingErr == nil {
		missing = found
	}
	if p.lifetime.Err() != nil {
		return
	}
	p.mu.Lock()
	if p.current.Directory != directory {
		p.mu.Unlock()
		return
	}
	sameHost := repository != nil && p.current.Repository != nil && hostOf(*repository) == hostOf(*p.current.Repository)
	readiness := p.current.Readiness
	if !sameHost {
		readiness = nil
	}
	unconfirmed := p.unconfirmed
	p.blocker, p.missing = blocker, missing
	p.unconfirmed = false
	p.mu.Unlock()
	p.publish(func(state ForgePanelState) ForgePanelState {
		state.Checkout = checkout
		state.Repository = repository
		state.Readiness = readiness
		state.Worktree = p.worktree()
		state.Local = local
		return state
	})
	if repository != nil && (!sameHost || unconfirmed) {
		p.probe(*repository)
	}
	if tracked != nil {
		p.discover(*tracked)
	}
}

// upstreamOf is the upstream branch with the first URL a provider recognizes.
func (p *SessionPanel) upstreamOf(inspection *Inspection) *upstream {
	if inspection.Upstream == nil {
		return nil
	}
	owner := upstreamBranch(*inspection.Upstream, inspection.Remotes)
	if owner == nil {
		return nil
	}
	service, ok := cordis.Get(p.ctx, forge.Key)
	if !ok {
		return nil
	}
	for _, url := range owner.Remote.URLs {
		if _, recognized := service.RepositoryFromRemote(url); recognized {
			return &upstream{remote: url, branch: owner.Branch}
		}
	}
	return nil
}

// discover binds the open change requests of the upstream branch, once per
// remote and branch until a refresh.
func (p *SessionPanel) discover(found upstream) {
	key := found.remote + "\n" + found.branch
	p.mu.Lock()
	if p.discovered != nil && *p.discovered == key {
		p.mu.Unlock()
		return
	}
	p.discovered = &key
	p.mu.Unlock()
	sessions, ok := cordis.Get(p.ctx, forgesession.Key)
	if !ok {
		return
	}
	if !p.busy.add() {
		return
	}
	go func() {
		defer p.busy.done()
		_ = sessions.DiscoverBranch(p.session, found.remote, found.branch)
	}()
}

// blockerOf decides whether the Session's sandbox lets the worktree service
// write the checkout and its shared Git directory.
func (p *SessionPanel) blockerOf(inspection *Inspection) *ForgeWorktreeBlocker {
	policies, ok := cordis.Get(p.ctx, sandboxpolicy.Key)
	if !ok {
		return nil
	}
	policy, err := policies.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: p.session})
	if err != nil {
		readOnly := WorktreeBlockerReadOnly
		return &readOnly
	}
	if policy.Mode == "danger-full-access" {
		return nil
	}
	if policy.Mode == "read-only" {
		readOnly := WorktreeBlockerReadOnly
		return &readOnly
	}
	fileSystem, ok := cordis.Get(p.ctx, dshfs.Key)
	if !ok {
		return nil
	}
	target, err := fileSystem.Resolve(p.lifetime, policy.WorkspaceRoot, dshfs.ResolveOptions{})
	if err != nil {
		return nil
	}
	root := fileSystem.ProcessPath(target)
	writable := append([]string{root}, policy.AdditionalWritableRoots...)
	granted := false
	for _, directory := range writable {
		if within(directory, inspection.CommonDir) {
			granted = true
			break
		}
	}
	if within(root, inspection.Checkout.Root) && granted {
		return nil
	}
	outside := WorktreeBlockerOutsideWritableRoot
	return &outside
}

// localOf measures the `branch` scope; a failure only hides the row.
func (p *SessionPanel) localOf(inspection *Inspection) *ForgeLocalChanges {
	p.mu.Lock()
	created := p.states.StateOf(p.session).Created
	p.mu.Unlock()
	changes, err := LocalChanges(p.ctx, p.config.DiffConfig, p.session, inspection, created, p.lifetime)
	if err != nil {
		return nil
	}
	return changes
}

func (p *SessionPanel) recognize(inspection *Inspection) *forge.ForgeRepository {
	service, ok := cordis.Get(p.ctx, forge.Key)
	if !ok {
		return nil
	}
	for _, remote := range RemoteOrder(inspection.Upstream, inspection.Remotes) {
		for _, url := range remote.URLs {
			if repository, recognized := service.RepositoryFromRemote(url); recognized {
				return &repository
			}
		}
	}
	return nil
}

// confirmSignIn probes sign-in again when a status read on a host shown as
// ready was refused as unauthenticated.
func (p *SessionPanel) confirmSignIn(changeRequests []forgesession.SessionChangeRequest) {
	p.mu.Lock()
	repository, readiness := p.current.Repository, p.current.Readiness
	questioned := p.questioned
	p.mu.Unlock()
	if repository == nil {
		return
	}
	refused := false
	for _, entry := range changeRequests {
		if entry.Ref == nil || hostOf(entry.Ref.Repository) != hostOf(*repository) {
			continue
		}
		if entry.Update != nil && entry.Update.Failure != nil && entry.Update.Failure.Code == forge.FailureUnauthenticated {
			refused = true
			break
		}
	}
	if !refused {
		p.mu.Lock()
		p.questioned = false
		p.mu.Unlock()
		return
	}
	if questioned || readiness == nil || readiness.State != forge.ReadinessReady {
		return
	}
	p.mu.Lock()
	p.questioned = true
	p.mu.Unlock()
	p.publish(func(state ForgePanelState) ForgePanelState {
		state.Readiness = nil
		return state
	})
	p.probe(*repository)
}

// probe probes sign-in on the repository's host.
func (p *SessionPanel) probe(repository forge.ForgeRepository) {
	host := hostOf(repository)
	service, ok := cordis.Get(p.ctx, forge.Key)
	if !ok {
		return
	}
	if !p.busy.add() {
		return
	}
	go func() {
		defer p.busy.done()
		deadline, err := timeout.NewDeadline(p.lifetime, p.config.ReadinessTimeoutMs, "FORGE_PANEL_READINESS_TIMEOUT")
		if err != nil {
			return
		}
		defer deadline.Dispose()
		readiness, err := service.Readiness(deadline.Signal, repository.Forge, repository.Host)
		if err != nil {
			message := messageOf(err)
			readiness = forge.ForgeReadiness{State: forge.ReadinessUnavailable, Message: &message}
		}
		p.mu.Lock()
		same := p.current.Repository != nil && hostOf(*p.current.Repository) == host
		p.mu.Unlock()
		if p.lifetime.Err() != nil || !same {
			return
		}
		p.publish(func(state ForgePanelState) ForgePanelState {
			state.Readiness = &readiness
			return state
		})
	}()
}

func int64Ptr(value int64) *int64 { return &value }

func hostOf(repository forge.ForgeRepository) string {
	return repository.Forge + ":" + repository.Host
}

// MissingWorktree decides whether a Session works inside the worktree it
// created while that worktree's directory is gone.
func MissingWorktree(
	ctx cordis.Context, config GitConfig, sess *session.Session, state ForgeWorktreeState, directory string,
	signal context.Context,
) (*ForgeMissingWorktree, error) {
	created := state.Created
	if created == nil || !within(created.Path, directory) {
		return nil, nil
	}
	fileSystem, ok := cordis.Get(ctx, dshfs.Key)
	if !ok {
		return nil, errNoWorkingDirectory
	}
	if !state.Restoring {
		entry, err := fileSystem.Lstat(signal, created.Path, dshfs.ResolveOptions{})
		if err != nil {
			return nil, err
		}
		if entry != nil {
			git, err := GitIn(ctx, config, sess, created.Path, signal, nil)
			if err != nil {
				return nil, err
			}
			top, err := git("rev-parse", []string{"rev-parse", "--show-toplevel"}, []int{0, 128}, nil)
			if err != nil {
				return nil, err
			}
			if top.ExitCode == 0 {
				target, err := fileSystem.Resolve(signal, created.Path, dshfs.ResolveOptions{})
				if err != nil {
					return nil, err
				}
				root, err := fileSystem.Resolve(signal, TrimLineEnd(top.Stdout), dshfs.ResolveOptions{Cwd: created.Path})
				if err != nil {
					return nil, err
				}
				if string(root.TargetKey) == string(target.TargetKey) {
					common, err := git("common-dir", []string{"rev-parse", "--path-format=absolute", "--git-common-dir"}, nil, nil)
					if err != nil {
						return nil, err
					}
					sourceGit, err := GitIn(ctx, config, sess, created.RepositoryRoot, signal, &created.RepositoryRoot)
					if err != nil {
						return nil, err
					}
					source, err := sourceGit("common-dir", []string{"rev-parse", "--path-format=absolute", "--git-common-dir"}, nil, nil)
					if err != nil {
						return nil, err
					}
					actual, err := fileSystem.Resolve(signal, TrimLineEnd(common.Stdout), dshfs.ResolveOptions{Cwd: created.Path})
					if err != nil {
						return nil, err
					}
					expected, err := fileSystem.Resolve(signal, TrimLineEnd(source.Stdout), dshfs.ResolveOptions{Cwd: created.RepositoryRoot})
					if err != nil {
						return nil, err
					}
					if string(actual.TargetKey) == string(expected.TargetKey) {
						return nil, nil
					}
				}
			}
		}
	}
	branchExists, err := HasBranch(ctx, config, sess, created.RepositoryRoot, created.Branch, signal)
	if err != nil {
		if abortedSignal(signal) != nil {
			return nil, err
		}
		if !state.Restoring {
			return nil, err
		}
		return &ForgeMissingWorktree{}, nil
	}
	return &ForgeMissingWorktree{BranchExists: &branchExists}, nil
}

// TrimLineEnd removes one trailing line break, as DSH's
// `stdout.replace(/\r?\n$/, ”)`.
func TrimLineEnd(text string) string {
	text = trimSuffix(text, "\n")
	return trimSuffix(text, "\r")
}

func trimSuffix(text, suffix string) string {
	if len(text) >= len(suffix) && text[len(text)-len(suffix):] == suffix {
		return text[:len(text)-len(suffix)]
	}
	return text
}

// sameJSON compares two values as DSH's isDeepStrictEqual compares them.
func sameJSON(left, right any) bool {
	leftJSON, leftErr := json.Marshal(left)
	rightJSON, rightErr := json.Marshal(right)
	return leftErr == nil && rightErr == nil && string(leftJSON) == string(rightJSON)
}

// sessionChangeRequests reads the visible bindings of a Session.
func sessionChangeRequests(ctx cordis.Context, sess *session.Session) []forgesession.SessionChangeRequest {
	sessions, ok := cordis.Get(ctx, forgesession.Key)
	if !ok {
		return nil
	}
	return sessions.ChangeRequests(sess)
}

var _ = worktree.Key
