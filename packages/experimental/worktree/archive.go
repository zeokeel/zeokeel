// Port of DSH packages/experimental/worktree/src/archive.ts: archive-triggered
// reclamation of checkouts this service created. Installed by the service, as
// the job and Agent registries install their own archive-admission families,
// so it holds for every Session the Workspace archives.

package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	sessionprojectioncache "github.com/zeokeel/zeokeel/packages/session/session-projection-cache"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// Test seams (DSH's `vi.spyOn(ctx.sessionQuery, …)` and `vi.mock` of the
// removal step): the corpus listing, the cold observation, and the
// inspection-and-removal step reclamation runs.
var (
	listSessions       = (*sessionquery.SessionQueryEngine).ListSessions
	observeSession     = (*sessionquery.SessionQueryEngine).ObserveSession
	removeCheckoutStep = RemoveCheckout
)

// EventCleanup is `worktree/cleanup`: a cleanup attempt changed state. It
// fires once at admission with `scheduled` and once at settlement with the
// final status (emit mode); its one argument is a CleanupInfo.
const EventCleanup = "worktree/cleanup"

// CleanupInfo is the `worktree/cleanup` payload: the archived Session, the
// checkout, and the attempt state.
type CleanupInfo struct {
	SessionID session.SessionID `json:"sessionId"`
	Path      string            `json:"path"`
	Cleanup   WorktreeCleanup   `json:"cleanup"`
}

// OnCleanup registers a `worktree/cleanup` listener.
func OnCleanup(ctx cordis.Context, listener func(info CleanupInfo)) (*cordis.Disposer, error) {
	return ctx.On(EventCleanup, func(args []cordis.Value) cordis.EventResult {
		if len(args) > 0 {
			if info, ok := args[0].(CleanupInfo); ok {
				listener(info)
			}
		}
		return cordis.Continue()
	})
}

// ReclamationHost holds the service operations reclamation needs; kept narrow
// so the archive module never reaches Git directly.
type ReclamationHost interface {
	// RetainOnArchive reports whether the deployment keeps every checkout on
	// archive; read at each admission.
	RetainOnArchive() bool
	// ExclusiveCheckout runs body after every operation on path that was
	// requested earlier, and before any requested later.
	ExclusiveCheckout(path string, body func() error) error
	// RemoveCheckout inspects and, when eligible and admitted, removes the
	// checkout without force. It fails on Git failure.
	RemoveCheckout(request CreatedWorktree, signal context.Context, admit func() bool) (bool, error)
}

type attempt struct {
	worktree  CreatedWorktree
	revision  int
	status    string
	cancelled bool
	done      chan struct{}
}

// Within reports whether path is root or lies below it. Both are canonical
// absolute process paths without a trailing separator, so prefixing with the
// platform separator is exact.
func Within(root, path string) bool {
	return path == root || strings.HasPrefix(path, root+string(os.PathSeparator))
}

// WorktreeReclamation owns pending cleanup, gates directory entry into a
// checkout being removed, and drains before the service is released.
type WorktreeReclamation struct {
	ctx        cordis.Context
	host       ReclamationHost
	projection *sessionprojection.ProjectionHandle[WorktreeProjectionState]
	lifetime   context.Context
	stop       context.CancelCauseFunc

	mu       sync.Mutex
	attempts map[session.SessionID]*attempt
	removing map[string]struct{}
	revision int
	pending  inflight
}

// NewWorktreeReclamation installs reclamation on ctx, a scope injecting the
// Workspace registry, Session query, store, and working-directory providers;
// the projection cache is read when mounted.
func NewWorktreeReclamation(ctx cordis.Context, host ReclamationHost, projection *sessionprojection.ProjectionHandle[WorktreeProjectionState]) (*WorktreeReclamation, error) {
	lifetime, stop := context.WithCancelCause(context.Background())
	r := &WorktreeReclamation{
		ctx: ctx, host: host, projection: projection, lifetime: lifetime, stop: stop,
		attempts: map[session.SessionID]*attempt{}, removing: map[string]struct{}{},
	}
	directories, err := ctx.Require(workingdirectory.Key)
	if err != nil {
		return nil, err
	}
	// Listeners withdraw before the drain so a disposing service never fails
	// unrelated directory access or an unarchive with its own abort.
	if _, err := workingdirectory.OnAccess(ctx, func(c context.Context, request workingdirectory.AccessRequest, next func() (string, error)) (string, error) {
		target := ""
		if request.Path != nil {
			target = *request.Path
		} else {
			target = directories.Get(request.Agent.Session())
		}
		r.mu.Lock()
		blocked, found := "", false
		for root := range r.removing {
			if Within(root, target) {
				blocked, found = root, true
				break
			}
		}
		r.mu.Unlock()
		if !found {
			return next()
		}
		signal := request.Signal
		if signal == nil {
			signal = c
		}
		var directory string
		err := host.ExclusiveCheckout(blocked, func() error {
			if err := aborted(signal); err != nil {
				return err
			}
			var err error
			directory, err = next()
			return err
		})
		return directory, err
	}); err != nil {
		return nil, err
	}
	if _, err := workspace.OnSessionArchived(ctx, func(_ context.Context, request workspace.SessionActivityRequest) error {
		r.schedule(request.SessionID)
		return nil
	}); err != nil {
		return nil, err
	}
	if _, err := workspace.OnSessionUnarchiving(ctx, func(_ context.Context, request workspace.SessionActivityRequest) error {
		r.mu.Lock()
		current := r.attempts[request.SessionID]
		if current != nil {
			current.cancelled = true
		}
		r.mu.Unlock()
		if current == nil {
			return nil
		}
		<-current.done
		r.mu.Lock()
		if r.attempts[request.SessionID] == current {
			delete(r.attempts, request.SessionID)
		}
		r.mu.Unlock()
		return nil
	}); err != nil {
		return nil, err
	}
	if _, err := ctx.EffectLabeled("worktree: drain archive cleanup", func() cordis.Effect {
		return cordis.Effect{func() {
			stop(errors.New("worktree reclamation stopped"))
			r.mu.Lock()
			for _, current := range r.attempts {
				current.cancelled = true
			}
			r.mu.Unlock()
			r.pending.closeAndWait()
			r.mu.Lock()
			clear(r.attempts)
			r.mu.Unlock()
		}}
	}); err != nil {
		return nil, err
	}
	return r, nil
}

// CleanupOf reads the most recent cleanup attempt of a Session; waiting never
// starts one. A nil revision reads at once; a matching revision waits for
// that attempt to settle. It returns nil when none exists, the revision was
// superseded, or the service is stopping.
func (r *WorktreeReclamation) CleanupOf(sessionID session.SessionID, revision *int) *WorktreeCleanup {
	r.mu.Lock()
	current := r.attempts[sessionID]
	r.mu.Unlock()
	if current == nil || (revision != nil && *revision != current.revision) {
		return nil
	}
	if revision != nil {
		<-current.done
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// A cold Session without creations withdraws its placeholder while it settles.
	if r.lifetime.Err() != nil || r.attempts[sessionID] != current {
		return nil
	}
	return &WorktreeCleanup{Revision: current.revision, Status: current.status}
}

func (r *WorktreeReclamation) sessions() *session.SessionStore {
	store, _ := cordis.Get(r.ctx, session.Key)
	return store
}

// schedule registers attempts for the Session's own creations and returns;
// every inspection runs in the background.
func (r *WorktreeReclamation) schedule(sessionID session.SessionID) {
	if r.host.RetainOnArchive() {
		return
	}
	var owned []WorktreeCreation
	known := false
	// A cold Session is observed in the background, below.
	if store := r.sessions(); store != nil {
		if live, ok := store.Get(sessionID); ok && live != nil {
			owned, known = ownedOf(r.projection.StateOf(live).Created), true
		}
	}
	if known && len(owned) == 0 {
		return
	}
	current := &attempt{status: CleanupScheduled, done: make(chan struct{})}
	if len(owned) > 0 {
		current.worktree = owned[0].Worktree
	}
	if !r.pending.add() {
		return
	}
	r.mu.Lock()
	r.revision++
	current.revision = r.revision
	r.attempts[sessionID] = current
	r.mu.Unlock()
	// run settles every outcome into the attempt, so the task never fails.
	go func() {
		defer r.pending.done()
		defer close(current.done)
		r.run(sessionID, current, owned, known)
	}()
}

func (r *WorktreeReclamation) emit(sessionID session.SessionID, current *attempt) {
	r.mu.Lock()
	info := CleanupInfo{SessionID: sessionID, Path: current.worktree.Path, Cleanup: WorktreeCleanup{Revision: current.revision, Status: current.status}}
	r.mu.Unlock()
	r.ctx.Emit(EventCleanup, info)
}

func (r *WorktreeReclamation) setStatus(current *attempt, status string) {
	r.mu.Lock()
	current.status = status
	r.mu.Unlock()
}

func (r *WorktreeReclamation) isCancelled(current *attempt) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return current.cancelled
}

func (r *WorktreeReclamation) run(sessionID session.SessionID, current *attempt, owned []WorktreeCreation, known bool) {
	err := func() error {
		creations := owned
		if !known {
			observed, err := r.projected(sessionID)
			if err != nil {
				return err
			}
			creations = ownedOf(observed.worktree)
		}
		if len(creations) == 0 {
			r.mu.Lock()
			if r.attempts[sessionID] == current {
				delete(r.attempts, sessionID)
			}
			r.mu.Unlock()
			return errSkip
		}
		candidate := creations[0].Worktree
		r.mu.Lock()
		current.worktree = candidate
		r.mu.Unlock()
		r.emit(sessionID, current)
		if r.isCancelled(current) {
			r.setStatus(current, CleanupRetained)
			return nil
		}
		unused, err := r.unused(candidate, &sessionID)
		if err != nil {
			return err
		}
		if !unused {
			r.setStatus(current, CleanupRetained)
			return nil
		}
		removed, err := r.remove(candidate, current)
		if err != nil {
			return err
		}
		if removed {
			r.setStatus(current, CleanupRemoved)
		} else {
			r.setStatus(current, CleanupRetained)
		}
		return nil
	}()
	if errors.Is(err, errSkip) {
		return
	}
	if err != nil {
		r.setStatus(current, CleanupFailed)
		r.mu.Lock()
		path := current.worktree.Path
		r.mu.Unlock()
		r.ctx.Logger().Warn(fmt.Sprintf("Session %s archived; cleanup of its worktree %s failed and its branch was retained: %s",
			sessionID, path, errorString(err)), nil)
	}
	r.emit(sessionID, current)
}

var errSkip = errors.New("worktree: no owned creation")

// remove removes under the path lock; a second use check runs inside it,
// after competing operations settled. A Session has one attempt and
// unarchiving awaits it, so removals of one path never overlap.
func (r *WorktreeReclamation) remove(worktree CreatedWorktree, current *attempt) (bool, error) {
	r.mu.Lock()
	r.removing[worktree.Path] = struct{}{}
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.removing, worktree.Path)
		r.mu.Unlock()
	}()
	removed := false
	err := r.host.ExclusiveCheckout(worktree.Path, func() error {
		if r.isCancelled(current) {
			return nil
		}
		unused, err := r.unused(worktree, nil)
		if err != nil || !unused {
			return err
		}
		removed, err = r.host.RemoveCheckout(worktree, r.lifetime, func() bool { return !r.isCancelled(current) })
		return err
	})
	return removed, err
}

// unused reports whether no unarchived Session still refers to the checkout:
// by a recorded creation, inherited or own, or by a working directory inside
// it. A Session beneath an archived subagent ancestor counts as archived, as
// its own archive admission does. Processes are not consulted: Git refuses a
// removal that would discard changes, and an idle process in a removed
// directory fails its next command.
func (r *WorktreeReclamation) unused(worktree CreatedWorktree, archivingID *session.SessionID) (bool, error) {
	signal := r.lifetime
	if err := aborted(signal); err != nil {
		return false, err
	}
	query, err := r.ctx.Require(sessionquery.Key)
	if err != nil {
		return false, err
	}
	registry, err := r.ctx.Require(workspace.Key)
	if err != nil {
		return false, err
	}
	directories, err := r.ctx.Require(workingdirectory.Key)
	if err != nil {
		return false, err
	}
	records, err := listSessions(query, signal)
	if err != nil {
		return false, err
	}
	headers := map[session.SessionID]session.SessionHeader{}
	for _, record := range records {
		headers[record.Header.ID] = record.Header
	}
	archived := map[session.SessionID]bool{}
	for _, id := range registry.ArchivedSessionIDs() {
		archived[id] = true
	}
	if archivingID != nil {
		archived[*archivingID] = true
	}
	store := r.sessions()
	for _, record := range records {
		id := record.Header.ID
		if archived[id] || ancestorArchived(record.Header, headers, archived) {
			continue
		}
		var usage observed
		if live, ok := store.Get(id); ok && live != nil {
			cwd := directories.Get(live)
			usage = observed{workingDirectory: &cwd, worktree: r.projection.StateOf(live).Created}
		} else if usage, err = r.usageOf(record.Header); err != nil {
			return false, err
		}
		if usage.workingDirectory != nil && Within(worktree.Path, *usage.workingDirectory) {
			return false, nil
		}
		if slices.ContainsFunc(usage.worktree, func(creation WorktreeCreation) bool { return creation.Worktree.Path == worktree.Path }) {
			return false, nil
		}
		if err := aborted(signal); err != nil {
			return false, err
		}
	}
	return true, nil
}

// observed holds the wire values cleanup reads from an observation; the
// service injects every owner, so each is always present.
type observed struct {
	workingDirectory *string
	worktree         []WorktreeCreation
}

// usageOf is the recorded directory (nil when its log recorded none) and
// creations of a cold Session: the persisted cache when it holds both, else
// one observation of its log.
func (r *WorktreeReclamation) usageOf(header session.SessionHeader) (observed, error) {
	if cache, ok := cordis.Get(r.ctx, sessionprojectioncache.Key); ok && cache != nil {
		snapshot, found, err := cache.CachedSnapshot(header, sessionprojection.KeySelection(workingdirectory.ProjectionKey, ProjectionKey))
		if err == nil && found {
			if values, ok := valuesOf(snapshot.Values); ok {
				return values, nil
			}
		}
	}
	return r.projected(header.ID)
}

// valuesOf reads both wire values, reporting false when either is absent.
func valuesOf(values sessionprojection.SessionProjectionValues) (observed, bool) {
	directory, hasDirectory := values[workingdirectory.ProjectionKey]
	creations, hasCreations := values[ProjectionKey]
	if !hasDirectory || !hasCreations {
		return observed{}, false
	}
	var out observed
	switch value := directory.(type) {
	case *string:
		out.workingDirectory = value
	case string:
		out.workingDirectory = &value
	case nil:
	default:
		return observed{}, false
	}
	list, ok := creations.([]WorktreeCreation)
	if !ok {
		return observed{}, false
	}
	out.worktree = list
	return out, true
}

// projected reads the wire values of a Session at its log end; observing a
// cold Session neither attaches nor resumes it. It fails when an injected
// owner's value is missing, which a misassembled projection registry would
// cause.
func (r *WorktreeReclamation) projected(sessionID session.SessionID) (observed, error) {
	query, err := r.ctx.Require(sessionquery.Key)
	if err != nil {
		return observed{}, err
	}
	observation, err := observeSession(query, sessionID, sessionquery.SessionObservationOptions{Signal: r.lifetime})
	if err != nil {
		return observed{}, err
	}
	defer observation.Dispose()
	if observation.Projections != nil {
		if values, ok := valuesOf(observation.Projections.Values); ok {
			return values, nil
		}
	}
	return observed{}, fmt.Errorf("worktree: the observation of Session %s lacks a projected value", sessionID)
}

// ownedOf keeps the creations the Session made itself, not those a fork inherited.
func ownedOf(creations []WorktreeCreation) []WorktreeCreation {
	var owned []WorktreeCreation
	for _, creation := range creations {
		if creation.Owned {
			owned = append(owned, creation)
		}
	}
	return owned
}

// ancestorArchived reports whether any subagent ancestor of header, followed
// through the listed headers, is archived.
func ancestorArchived(header session.SessionHeader, headers map[session.SessionID]session.SessionHeader, archived map[session.SessionID]bool) bool {
	visited := map[session.SessionID]bool{header.ID: true}
	current := header
	for current.Origin == session.OriginSubagent && current.ParentSession != "" && !visited[current.ParentSession] {
		if archived[current.ParentSession] {
			return true
		}
		visited[current.ParentSession] = true
		parent, ok := headers[current.ParentSession]
		if !ok {
			return false
		}
		current = parent
	}
	return false
}

// errorString is JavaScript `String(error)` for a log line.
func errorString(err error) string {
	var named interface{ ErrorName() string }
	if errors.As(err, &named) && named.ErrorName() != "" {
		return named.ErrorName() + ": " + err.Error()
	}
	return "Error: " + err.Error()
}
