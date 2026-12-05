// Port of DSH packages/workspace/workspace/src/index.ts.
//
// Workspace entity registry (`ctx.workspaceRegistry`): durable workspace
// records, stable registry order, and header-validated session membership
// over the domain data form.

package workspace

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	"github.com/zeokeel/zeokeel/packages/util/crypto"
)

// ServiceName is the Cordis service name (`ctx.workspaceRegistry`).
const ServiceName = "workspaceRegistry"

// Key resolves the registry.
var Key = cordis.NewServiceKey[*WorkspaceRegistry](ServiceName)

// Event names, verbatim from DSH.
const (
	// EventSessionActivity is the async waterfall asking providers what still
	// runs for a session before it is archived (see OnSessionActivity).
	EventSessionActivity = "workspace/session-activity"
	// EventSessionStop asks providers to stop a session's work after an
	// archive with stopActivity (parallel; see OnSessionStop).
	EventSessionStop = "workspace/session-stop"
	// EventSessionArchived admits follow-up work after durable archival
	// (parallel; see OnSessionArchived).
	EventSessionArchived = "workspace/session-archived"
	// EventSessionUnarchiving settles archive follow-up work before a session
	// leaves the archive set (parallel; see OnSessionUnarchiving).
	EventSessionUnarchiving = "workspace/session-unarchiving"
)

// WorkspaceUnknownSessionError is an archive or pin request naming a session
// neither live nor in session persistence.
type WorkspaceUnknownSessionError struct {
	SessionID session.SessionID
	Verb      string
}

func (e *WorkspaceUnknownSessionError) Error() string {
	return fmt.Sprintf("cannot %s session '%s': live sessions and session persistence hold no such session", e.Verb, e.SessionID)
}

// ErrorName is the JavaScript `name`.
func (*WorkspaceUnknownSessionError) ErrorName() string { return "WorkspaceUnknownSessionError" }

// WorkspaceActiveSessionError is an archive request naming a session that at
// least one `workspace/session-activity` listener reported active.
type WorkspaceActiveSessionError struct {
	SessionID session.SessionID
	Activity  []SessionActivity
}

func (e *WorkspaceActiveSessionError) Error() string {
	kinds := make([]string, len(e.Activity))
	for i, entry := range e.Activity {
		kinds[i] = entry.Kind
	}
	return fmt.Sprintf("cannot archive session '%s': the session is active (%s)", e.SessionID, strings.Join(kinds, ", "))
}

// ErrorName is the JavaScript `name`.
func (*WorkspaceActiveSessionError) ErrorName() string { return "WorkspaceActiveSessionError" }

// WorkspaceArchivedSessionPinError is a pin request naming an archived session.
type WorkspaceArchivedSessionPinError struct{ SessionID session.SessionID }

func (e *WorkspaceArchivedSessionPinError) Error() string {
	return fmt.Sprintf("cannot pin session '%s': the session is archived", e.SessionID)
}

// ErrorName is the JavaScript `name`.
func (*WorkspaceArchivedSessionPinError) ErrorName() string {
	return "WorkspaceArchivedSessionPinError"
}

// WorkspaceOrderInvalidError is a reorder naming a source or anchor absent
// from the durable registry order.
type WorkspaceOrderInvalidError struct{ WorkspaceID WorkspaceID }

func (e *WorkspaceOrderInvalidError) Error() string {
	return fmt.Sprintf("cannot reorder unknown workspace '%s'", e.WorkspaceID)
}

// ErrorName is the JavaScript `name`.
func (*WorkspaceOrderInvalidError) ErrorName() string { return "WorkspaceOrderInvalidError" }

// SessionActivityRequest is the session an archive request is about to
// write into the archive set.
type SessionActivityRequest struct {
	SessionID session.SessionID `json:"sessionId"`
}

// ArchiveSessionOptions are the caller choices for ArchiveSession.
type ArchiveSessionOptions struct {
	// StopActivity asks the providers to stop the session's running work
	// instead of refusing the archive because of it.
	StopActivity bool
}

// --- events (Go-only registration helpers over the DSH event names) ---

type activityResult struct {
	activity []SessionActivity
	err      error
}

// OnSessionActivity registers a `workspace/session-activity` provider: it
// prepends its own entries to the result of next().
func OnSessionActivity(ctx cordis.Context, listener func(c context.Context, request SessionActivityRequest, next func() ([]SessionActivity, error)) ([]SessionActivity, error)) (*cordis.Disposer, error) {
	return ctx.OnWaterfallAsync(EventSessionActivity, func(c context.Context, args []cordis.Value, next *cordis.AsyncWaterfallNext) cordis.Value {
		request, _ := args[0].(SessionActivityRequest)
		activity, err := listener(c, request, func() ([]SessionActivity, error) {
			result, _ := next.Next().(activityResult)
			return result.activity, result.err
		})
		return activityResult{activity, err}
	})
}

// SessionActivityOf asks every provider what is active for sessionID, with the
// same `workspace/session-activity` waterfall archive admission uses.
//
// DSH callers (the Desktop Host quit inspector is one) dispatch that waterfall
// themselves and read the array; Go's dispatch result type is unexported, so
// this helper is the read path for consumers outside the package.
func SessionActivityOf(ctx cordis.Context, sessionID session.SessionID) ([]SessionActivity, error) {
	value := ctx.WaterfallAsync(context.Background(), EventSessionActivity,
		[]cordis.Value{SessionActivityRequest{SessionID: sessionID}},
		func(context.Context, []cordis.Value) cordis.Value {
			return activityResult{activity: []SessionActivity{}}
		})
	result, _ := value.(activityResult)
	return result.activity, result.err
}

// parallelCall collects the participants of one parallel dispatch (DSH
// `ctx.parallel`): every listener runs concurrently and every failure is
// reported.
type parallelCall struct {
	mu           sync.Mutex
	participants []func(context.Context) error
}

func onParallel(ctx cordis.Context, name string, listener func(c context.Context, request SessionActivityRequest) error) (*cordis.Disposer, error) {
	return ctx.On(name, func(args []cordis.Value) cordis.EventResult {
		if len(args) < 2 {
			return cordis.Continue()
		}
		request, _ := args[0].(SessionActivityRequest)
		if call, ok := args[1].(*parallelCall); ok {
			call.mu.Lock()
			call.participants = append(call.participants, func(c context.Context) error { return listener(c, request) })
			call.mu.Unlock()
		}
		return cordis.Continue()
	})
}

// OnSessionStop registers a `workspace/session-stop` listener.
func OnSessionStop(ctx cordis.Context, listener func(c context.Context, request SessionActivityRequest) error) (*cordis.Disposer, error) {
	return onParallel(ctx, EventSessionStop, listener)
}

// OnSessionArchived registers a `workspace/session-archived` listener.
func OnSessionArchived(ctx cordis.Context, listener func(c context.Context, request SessionActivityRequest) error) (*cordis.Disposer, error) {
	return onParallel(ctx, EventSessionArchived, listener)
}

// OnSessionUnarchiving registers a `workspace/session-unarchiving` listener.
func OnSessionUnarchiving(ctx cordis.Context, listener func(c context.Context, request SessionActivityRequest) error) (*cordis.Disposer, error) {
	return onParallel(ctx, EventSessionUnarchiving, listener)
}

// parallel dispatches name and settles every participant; it returns the
// failures in registration order (DSH: one AggregateError).
func (r *WorkspaceRegistry) parallel(name string, request SessionActivityRequest) []error {
	call := &parallelCall{}
	r.ctx.Emit(name, request, call)
	call.mu.Lock()
	participants := slices.Clone(call.participants)
	call.mu.Unlock()
	errs := make([]error, len(participants))
	var wg sync.WaitGroup
	for i, run := range participants {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					errs[i] = fmt.Errorf("%v", recovered)
				}
			}()
			errs[i] = run(context.Background())
		}()
	}
	wg.Wait()
	var failures []error
	for _, err := range errs {
		if err != nil {
			failures = append(failures, err)
		}
	}
	return failures
}

// --- registry ---

type bootstrapGroup struct {
	path     string
	headers  []session.SessionHeader
	newestAt int64
}

func compareHeaders(left, right session.SessionHeader) int {
	if d := right.CreatedAt - left.CreatedAt; d != 0 {
		if d < 0 {
			return -1
		}
		return 1
	}
	return strings.Compare(string(left.ID), string(right.ID))
}

// isoNow is `new Date().toISOString()`.
func isoNow() string { return isoTime(time.Now()) }

func isoTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// parseISO is `Date.parse` for the ISO strings this package writes.
func parseISO(text string) int64 {
	t, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

// Plugin mounts the registry.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return "workspace" }

// Inject is DSH `static inject = ['storageDomain', 'sessionPersistence']`.
func (Plugin) Inject() []string {
	return []string{storagedomain.ServiceName, sessionpersistence.ServiceName}
}

// Activate opens the domain, finishes bootstrap when required, rebuilds the
// ordered cache, and then provides the service (DSH `Service.init`).
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	registry, err := Start(ctx)
	if err != nil {
		return err
	}
	_, err = ctx.Provide(Key, registry)
	return err
}

// WorkspaceRegistry is the durable workspace registry. Startup waits for
// `sessionPersistence`, builds one canonical-cwd header index, and completes
// the one-time history bootstrap before the service becomes active.
type WorkspaceRegistry struct {
	ctx         cordis.Context
	persistence sessionpersistence.SessionPersistence

	workspaces *storagedomain.KvTable
	global     *storagedomain.DomainGlobal

	// opMu is the registry operation queue (DSH `operationTail`).
	opMu sync.Mutex
	// mu guards state, entities and the header index.
	mu                  sync.RWMutex
	state               *WorkspaceDomainState
	entities            map[WorkspaceID]*entity
	headers             map[session.SessionID]session.SessionHeader
	sessionPaths        map[session.SessionID]string
	missingSessionPaths map[session.SessionID]bool
	invalidSessionPaths map[session.SessionID]string
}

// Start is the registry's `Service.init` against ctx's storageDomain and
// sessionPersistence; the caller provides the result.
func Start(ctx cordis.Context) (*WorkspaceRegistry, error) {
	facility, err := ctx.Require(storagedomain.Key)
	if err != nil {
		return nil, err
	}
	persistence, err := ctx.Require(sessionpersistence.Key)
	if err != nil {
		return nil, err
	}
	r := &WorkspaceRegistry{
		ctx:                 ctx,
		persistence:         persistence,
		entities:            map[WorkspaceID]*entity{},
		headers:             map[session.SessionID]session.SessionHeader{},
		sessionPaths:        map[session.SessionID]string{},
		missingSessionPaths: map[session.SessionID]bool{},
		invalidSessionPaths: map[session.SessionID]string{},
	}
	domain, err := facility.Open(WorkspaceDomainSpec)
	if err != nil {
		return nil, err
	}
	if _, err := ctx.EffectLabeled("workspace.domainClose", func() cordis.Effect {
		return cordis.Effect{func() { _ = domain.Close() }}
	}); err != nil {
		_ = domain.Close()
		return nil, err
	}
	if r.workspaces, err = domain.Table("workspaces"); err != nil {
		return nil, err
	}
	if r.global, err = domain.Global(); err != nil {
		return nil, err
	}
	value, err := r.global.Get()
	if err != nil {
		return nil, err
	}
	state, _ := value.(WorkspaceDomainState)
	r.state = &state
	if err := r.init(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *WorkspaceRegistry) init() error {
	if err := r.recoverPendingMutation(); err != nil {
		return err
	}
	if err := r.validateStoredState(r.requireState()); err != nil {
		return err
	}
	size, err := r.workspaces.Size()
	if err != nil {
		return err
	}
	if !r.requireState().Initialized {
		headers, err := r.listStoredHeaders()
		if err != nil {
			return err
		}
		r.replaceHeaderIndex(headers)
		if err := r.bootstrap(headers); err != nil {
			return err
		}
	} else if size > 0 {
		headers, err := r.listStoredHeaders()
		if err != nil {
			return err
		}
		r.replaceHeaderIndex(headers)
	}
	r.indexLiveSessions()
	if err := r.validateStoredState(r.requireState()); err != nil {
		return err
	}
	if err := r.rebuildEntities(); err != nil {
		return err
	}
	r.reportFilteredCandidates()
	return nil
}

// Create creates or reuses a workspace for an existing directory. The fully
// qualified path is canonicalized through realpath; a relative, nonexistent,
// or non-directory path rejects. Repeated calls for the same canonical path
// return the existing entity without changing its title. A new workspace is
// prepended to the durable registry order. title "" means the default.
func (r *WorkspaceRegistry) Create(path string, title string) (Workspace, error) {
	canonical, err := RealpathNormalize(path)
	if err != nil {
		return nil, err
	}
	isDir, err := statDir(canonical)
	if err != nil {
		return nil, err
	}
	if !isDir {
		return nil, fmt.Errorf("cannot create a workspace at '%s': path is not a directory", canonical)
	}
	var created Workspace
	err = r.enqueueOperation(func() error {
		entity, err := r.createCanonical(canonical, title, false)
		if err == nil {
			created = entity
		}
		return err
	})
	return created, err
}

// InitializeDefault initializes the default Workspace only while both the
// registry and Session history are empty. Repeated requests reuse its
// durable identity; deleting that registration permanently disables
// automatic creation. resolveDirectory is called only for eligible
// creation, inside the registry mutation queue; missing directories are
// created recursively, and the initial title is the requested directory's
// own final segment. A nil Workspace means automatic creation is ineligible.
func (r *WorkspaceRegistry) InitializeDefault(resolveDirectory func() (string, error)) (Workspace, error) {
	var result Workspace
	err := r.enqueueOperation(func() error {
		state := r.requireState()
		if state.DefaultWorkspaceID != "" {
			if entity, ok := r.entity(state.DefaultWorkspaceID); ok {
				result = entity
			}
			return nil
		}
		sessions, ok := r.ctx.Get(session.Key)
		if !ok {
			return errors.New("default Workspace initialization requires the Session store")
		}
		if len(state.WorkspaceIDs) > 0 || len(state.ArchivedSessionIDs) > 0 || len(sessions.List()) > 0 {
			return nil
		}
		if headers, err := r.listStoredHeaders(); err != nil {
			return err
		} else if len(headers) > 0 {
			return nil
		}
		path, err := resolveDirectory()
		if err != nil {
			return err
		}
		if !FullyQualifiedWorkspacePath(path, "") {
			return fmt.Errorf("Workspace path is not fully qualified: '%s'", path)
		}
		if err := mkdirAll(path); err != nil {
			return err
		}
		canonical, err := RealpathNormalize(path)
		if err != nil {
			return err
		}
		// A Session can start outside the registry queue while directory preparation awaits I/O.
		if headers, err := r.listStoredHeaders(); err != nil {
			return err
		} else if len(headers) > 0 || len(sessions.List()) > 0 {
			return nil
		}
		entity, err := r.createCanonical(canonical, DefaultWorkspaceTitle(path, ""), true)
		if err == nil {
			result = entity
		}
		return err
	})
	return result, err
}

func (r *WorkspaceRegistry) entity(id WorkspaceID) (*entity, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.entities[id]
	return e, ok
}

// Get looks up a workspace by id; ok false when unknown.
func (r *WorkspaceRegistry) Get(id WorkspaceID) (Workspace, bool) {
	e, ok := r.entity(id)
	if !ok {
		return nil, false
	}
	return e, true
}

// List is the synchronous workspace projection in durable registry order.
func (r *WorkspaceRegistry) List() ([]Workspace, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Workspace, 0, len(r.state.WorkspaceIDs))
	for _, id := range r.state.WorkspaceIDs {
		e, ok := r.entities[id]
		if !ok {
			return nil, fmt.Errorf("workspace registry order references missing workspace '%s'", id)
		}
		out = append(out, e)
	}
	return out, nil
}

// Delete deletes one workspace registration while retaining its directory
// and every session log; it reports whether a record was deleted.
func (r *WorkspaceRegistry) Delete(id WorkspaceID) (bool, error) {
	deleted := false
	err := r.enqueueOperation(func() error {
		var err error
		deleted, err = r.deleteKnown(id)
		return err
	})
	return deleted, err
}

// InsertBefore moves one workspace within the durable display order,
// DOM-insertBefore-like; an empty beforeID appends. It returns the complete
// committed order.
func (r *WorkspaceRegistry) InsertBefore(id, beforeID WorkspaceID) ([]WorkspaceID, error) {
	var result []WorkspaceID
	err := r.enqueueOperation(func() error {
		state := r.requireState()
		if !slices.Contains(state.WorkspaceIDs, id) {
			return &WorkspaceOrderInvalidError{id}
		}
		if beforeID != "" && !slices.Contains(state.WorkspaceIDs, beforeID) {
			return &WorkspaceOrderInvalidError{beforeID}
		}
		result = slices.Clone(state.WorkspaceIDs)
		if beforeID == id {
			return nil
		}
		without := slices.DeleteFunc(slices.Clone(state.WorkspaceIDs), func(w WorkspaceID) bool { return w == id })
		at := len(without)
		if beforeID != "" {
			at = slices.Index(without, beforeID)
		}
		next := slices.Insert(without, at, id)
		if slices.Equal(next, state.WorkspaceIDs) {
			return nil
		}
		nextState := state.with(keyWorkspaceIDs)
		nextState.WorkspaceIDs = next
		if err := r.setState(nextState); err != nil {
			return err
		}
		result = slices.Clone(next)
		return nil
	})
	return result, err
}

// ArchivedSessionIDs is the registry-global archive set in archive order.
func (r *WorkspaceRegistry) ArchivedSessionIDs() []session.SessionID {
	return slices.Clone(r.requireState().ArchivedSessionIDs)
}

// PinnedSessionIDs is the registry-global pin set, most recently pinned first.
func (r *WorkspaceRegistry) PinnedSessionIDs() []session.SessionID {
	return slices.Clone(r.requireState().PinnedSessionIDs)
}

// ArchiveSession archives one session durably (see the DSH contract: the
// session must be known; without StopActivity it must be inactive; the pin
// is dropped in the same write; an archived id resolves without writing).
func (r *WorkspaceRegistry) ArchiveSession(sessionID session.SessionID, options ArchiveSessionOptions) error {
	return r.enqueueOperation(func() error {
		if slices.Contains(r.requireState().ArchivedSessionIDs, sessionID) {
			return nil
		}
		known, err := r.sessionKnown(sessionID)
		if err != nil {
			return err
		}
		if !known {
			return &WorkspaceUnknownSessionError{sessionID, "archive"}
		}
		request := SessionActivityRequest{SessionID: sessionID}
		if !options.StopActivity {
			value := r.ctx.WaterfallAsync(context.Background(), EventSessionActivity, []cordis.Value{request},
				func(context.Context, []cordis.Value) cordis.Value {
					return activityResult{activity: []SessionActivity{}}
				})
			result, _ := value.(activityResult)
			if result.err != nil {
				return result.err
			}
			if len(result.activity) > 0 {
				return &WorkspaceActiveSessionError{sessionID, result.activity}
			}
		}
		state := r.requireState()
		next := state.with(keyArchivedSessionIDs, keyPinnedSessionIDs)
		next.ArchivedSessionIDs = append(slices.Clone(state.ArchivedSessionIDs), sessionID)
		next.PinnedSessionIDs = slices.DeleteFunc(slices.Clone(state.PinnedSessionIDs), func(id session.SessionID) bool { return id == sessionID })
		if err := r.setState(next); err != nil {
			return err
		}
		if options.StopActivity {
			for _, failure := range r.parallel(EventSessionStop, request) {
				r.ctx.Logger().Warn(fmt.Sprintf("workspace: stopping session '%s' for archive failed: %v", sessionID, failure), nil)
			}
		}
		if failures := r.parallel(EventSessionArchived, request); len(failures) > 0 {
			r.ctx.Logger().Warn(fmt.Sprintf("Session archived, but archive follow-up admission failed: %v", errors.Join(failures...)), nil)
		}
		return nil
	})
}

// UnarchiveSession drops a session from the archive set durably; an id that
// is not archived resolves without writing.
func (r *WorkspaceRegistry) UnarchiveSession(sessionID session.SessionID) error {
	return r.enqueueOperation(func() error {
		state := r.requireState()
		if !slices.Contains(state.ArchivedSessionIDs, sessionID) {
			return nil
		}
		if failures := r.parallel(EventSessionUnarchiving, SessionActivityRequest{SessionID: sessionID}); len(failures) > 0 {
			return errors.Join(failures...)
		}
		next := state.with(keyArchivedSessionIDs)
		next.ArchivedSessionIDs = slices.DeleteFunc(slices.Clone(state.ArchivedSessionIDs), func(id session.SessionID) bool { return id == sessionID })
		return r.setState(next)
	})
}

// PinSession pins one known, unarchived session durably, prepending it.
func (r *WorkspaceRegistry) PinSession(sessionID session.SessionID) error {
	return r.enqueueOperation(func() error {
		if slices.Contains(r.requireState().PinnedSessionIDs, sessionID) {
			return nil
		}
		if slices.Contains(r.requireState().ArchivedSessionIDs, sessionID) {
			return &WorkspaceArchivedSessionPinError{sessionID}
		}
		known, err := r.sessionKnown(sessionID)
		if err != nil {
			return err
		}
		if !known {
			return &WorkspaceUnknownSessionError{sessionID, "pin"}
		}
		state := r.requireState()
		next := state.with(keyPinnedSessionIDs)
		next.PinnedSessionIDs = append([]session.SessionID{sessionID}, state.PinnedSessionIDs...)
		return r.setState(next)
	})
}

// UnpinSession drops a session from the pin set durably.
func (r *WorkspaceRegistry) UnpinSession(sessionID session.SessionID) error {
	return r.enqueueOperation(func() error {
		state := r.requireState()
		if !slices.Contains(state.PinnedSessionIDs, sessionID) {
			return nil
		}
		next := state.with(keyPinnedSessionIDs)
		next.PinnedSessionIDs = slices.DeleteFunc(slices.Clone(state.PinnedSessionIDs), func(id session.SessionID) bool { return id == sessionID })
		return r.setState(next)
	})
}

// sessionKnown reports whether a session is live, header-indexed, or present
// in a fresh persistence listing; a failing listing propagates.
func (r *WorkspaceRegistry) sessionKnown(id session.SessionID) (bool, error) {
	if sessions, ok := r.ctx.Get(session.Key); ok {
		if _, live := sessions.Get(id); live {
			return true, nil
		}
	}
	if r.hasHeader(id) {
		return true, nil
	}
	headers, err := r.listStoredHeaders()
	if err != nil {
		return false, err
	}
	r.indexHeaders(headers)
	return r.hasHeader(id), nil
}

func (r *WorkspaceRegistry) hasHeader(id session.SessionID) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.headers[id]
	return ok
}

// ResolveByPath resolves by canonical directory path without creating or
// mutating a workspace; a missing path rejects during realpath.
func (r *WorkspaceRegistry) ResolveByPath(path string) (Workspace, error) {
	canonical, err := RealpathNormalize(path)
	if err != nil {
		return nil, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, id := range r.state.WorkspaceIDs {
		if e, ok := r.entities[id]; ok && e.Path() == canonical {
			return e, nil
		}
	}
	for _, e := range r.entities {
		if e.Path() == canonical {
			return e, nil
		}
	}
	return nil, nil
}

func (r *WorkspaceRegistry) createCanonical(canonical, title string, firstUse bool) (*entity, error) {
	r.mu.RLock()
	for _, e := range r.entities {
		if e.Path() == canonical {
			r.mu.RUnlock()
			return e, nil
		}
	}
	r.mu.RUnlock()

	if title == "" {
		title = DefaultWorkspaceTitle(canonical, "")
	}
	state := r.requireState()
	id := WorkspaceID(crypto.RandomUUID())
	now := isoNow()
	record := WorkspaceRecord{Path: canonical, Title: title, SessionIDs: []session.SessionID{}, CreatedAt: now, UpdatedAt: now}
	e := newEntity(r, id, record)
	r.setEntity(id, e)
	pending := state.with(keyPendingMutation)
	pending.PendingMutation = &PendingMutation{Operation: OperationCreate, WorkspaceID: id}
	if err := r.setState(pending); err != nil {
		r.deleteEntity(id)
		return nil, err
	}
	if err := r.workspaces.Put(string(id), record); err != nil {
		r.deleteEntity(id)
		if rollbackErr := r.setState(state); rollbackErr != nil {
			return nil, fmt.Errorf("workspace '%s' record write and pending-marker rollback both failed: %w", id, errors.Join(err, rollbackErr))
		}
		return nil, err
	}
	keys := []string{keyPendingMutation, keyInitialized}
	if firstUse {
		keys = append(keys, keyDefaultWorkspaceID)
	}
	next := state.with(append(keys, keyWorkspaceIDs)...)
	next.PendingMutation = nil
	next.Initialized = true
	if firstUse {
		next.DefaultWorkspaceID = id
	}
	next.WorkspaceIDs = append([]WorkspaceID{id}, state.WorkspaceIDs...)
	if err := r.setState(next); err != nil {
		r.deleteEntity(id)
		if _, rollbackErr := r.workspaces.Delete(string(id)); rollbackErr != nil {
			return nil, fmt.Errorf("workspace '%s' order write and record rollback both failed; the pending marker remains recoverable: %w", id, errors.Join(err, rollbackErr))
		}
		if rollbackErr := r.setState(state); rollbackErr != nil {
			return nil, fmt.Errorf("workspace '%s' order write and pending-marker rollback both failed: %w", id, errors.Join(err, rollbackErr))
		}
		return nil, err
	}
	return e, nil
}

func (r *WorkspaceRegistry) setEntity(id WorkspaceID, e *entity) {
	r.mu.Lock()
	r.entities[id] = e
	r.mu.Unlock()
}

func (r *WorkspaceRegistry) deleteEntity(id WorkspaceID) {
	r.mu.Lock()
	delete(r.entities, id)
	r.mu.Unlock()
}

func (r *WorkspaceRegistry) deleteKnown(id WorkspaceID) (bool, error) {
	e, ok := r.entity(id)
	if !ok {
		return false, nil
	}
	state := r.requireState()
	nextState := state.with(keyPendingMutation, keyInitialized, keyWorkspaceIDs)
	nextState.PendingMutation = nil
	nextState.Initialized = true
	nextState.WorkspaceIDs = slices.DeleteFunc(slices.Clone(state.WorkspaceIDs), func(w WorkspaceID) bool { return w == id })
	marked := nextState.with(keyPendingMutation)
	marked.PendingMutation = &PendingMutation{Operation: OperationDelete, WorkspaceID: id}
	if err := r.setState(marked); err != nil {
		return false, err
	}
	r.deleteEntity(id)
	if _, err := r.workspaces.Delete(string(id)); err != nil {
		r.setEntity(id, e)
		if rollbackErr := r.setState(state); rollbackErr != nil {
			// The durable marker still says to finish deletion.
			r.deleteEntity(id)
			return false, fmt.Errorf("workspace '%s' record deletion and registry-order rollback both failed: %w", id, errors.Join(err, rollbackErr))
		}
		return false, err
	}
	if err := r.setState(nextState); err != nil {
		r.ctx.Logger().Warn(fmt.Sprintf("workspace '%s' was deleted but its pending marker could not be cleared: %v", id, err), nil)
	}
	return true, nil
}

// recoverPendingMutation completes the one mutation explicitly named by
// durable state.
func (r *WorkspaceRegistry) recoverPendingMutation() error {
	state := r.requireState()
	pending := state.PendingMutation
	if pending == nil {
		return nil
	}
	if slices.Contains(state.WorkspaceIDs, pending.WorkspaceID) {
		return fmt.Errorf("workspace domain is inconsistent: pending %s workspace '%s' is still present in registry order", pending.Operation, pending.WorkspaceID)
	}
	if _, err := r.workspaces.Delete(string(pending.WorkspaceID)); err != nil {
		return err
	}
	next := state.with(keyPendingMutation)
	next.PendingMutation = nil
	return r.setState(next)
}

func (r *WorkspaceRegistry) bootstrap(headers []session.SessionHeader) error {
	state := r.requireState()
	groupsByPath := map[string][]session.SessionHeader{}
	var pathOrder []string
	r.mu.RLock()
	for _, header := range headers {
		path, ok := r.sessionPaths[header.ID]
		if !ok {
			continue
		}
		if _, seen := groupsByPath[path]; !seen {
			pathOrder = append(pathOrder, path)
		}
		groupsByPath[path] = append(groupsByPath[path], header)
	}
	r.mu.RUnlock()
	groups := make([]bootstrapGroup, 0, len(pathOrder))
	for _, path := range pathOrder {
		groupHeaders := groupsByPath[path]
		slices.SortStableFunc(groupHeaders, compareHeaders)
		groups = append(groups, bootstrapGroup{path: path, headers: groupHeaders, newestAt: groupHeaders[0].CreatedAt})
	}
	slices.SortStableFunc(groups, func(left, right bootstrapGroup) int {
		if right.newestAt != left.newestAt {
			if right.newestAt > left.newestAt {
				return 1
			}
			return -1
		}
		return strings.Compare(left.path, right.path)
	})

	entries, err := r.workspaces.Entries()
	if err != nil {
		return err
	}
	byPath := map[string]WorkspaceID{}
	accounted := map[session.SessionID]WorkspaceID{}
	for _, entry := range entries {
		record := entry.Value.(WorkspaceRecord)
		byPath[record.Path] = WorkspaceID(entry.Key)
		for _, sessionID := range record.SessionIDs {
			accounted[sessionID] = WorkspaceID(entry.Key)
		}
	}

	for _, group := range groups {
		id, ok := byPath[group.path]
		if !ok {
			sessionIDs := []session.SessionID{}
			for _, header := range group.headers {
				if _, taken := accounted[header.ID]; !taken {
					sessionIDs = append(sessionIDs, header.ID)
				}
			}
			if len(sessionIDs) == 0 {
				continue
			}
			id = WorkspaceID(crypto.RandomUUID())
			createdAt := isoTime(time.UnixMilli(group.newestAt))
			record := WorkspaceRecord{Path: group.path, Title: DefaultWorkspaceTitle(group.path, ""), SessionIDs: sessionIDs, CreatedAt: createdAt, UpdatedAt: createdAt}
			if err := r.workspaces.Put(string(id), record); err != nil {
				return err
			}
			byPath[group.path] = id
			for _, sessionID := range sessionIDs {
				accounted[sessionID] = id
			}
			continue
		}
		value, _, err := r.workspaces.Get(string(id))
		if err != nil {
			return err
		}
		current := value.(WorkspaceRecord)
		historical := []session.SessionID{}
		for _, header := range group.headers {
			if owner, taken := accounted[header.ID]; !taken || owner == id {
				historical = append(historical, header.ID)
			}
		}
		sessionIDs := slices.Clone(historical)
		for _, sessionID := range current.SessionIDs {
			if !slices.Contains(historical, sessionID) {
				sessionIDs = append(sessionIDs, sessionID)
			}
		}
		if slices.Equal(current.SessionIDs, sessionIDs) {
			continue
		}
		if _, err := r.workspaces.Update(string(id), func(value any) any {
			record := value.(WorkspaceRecord)
			record.SessionIDs = sessionIDs
			record.UpdatedAt = isoNow()
			return record
		}); err != nil {
			return err
		}
		for _, sessionID := range historical {
			accounted[sessionID] = id
		}
	}

	groupRank := map[string]int64{}
	for _, group := range groups {
		groupRank[group.path] = group.newestAt
	}
	priorRank := map[WorkspaceID]int{}
	for index, id := range state.WorkspaceIDs {
		priorRank[id] = index
	}
	if entries, err = r.workspaces.Entries(); err != nil {
		return err
	}
	rank := func(id WorkspaceID) int {
		if index, ok := priorRank[id]; ok {
			return index
		}
		return int(^uint(0) >> 1)
	}
	timeOf := func(record WorkspaceRecord) int64 {
		if at, ok := groupRank[record.Path]; ok {
			return at
		}
		return parseISO(record.CreatedAt)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		left, right := entries[i].Value.(WorkspaceRecord), entries[j].Value.(WorkspaceRecord)
		if lt, rt := timeOf(left), timeOf(right); lt != rt {
			return lt > rt
		}
		li, ri := WorkspaceID(entries[i].Key), WorkspaceID(entries[j].Key)
		if rank(li) != rank(ri) {
			return rank(li) < rank(ri)
		}
		return entries[i].Key < entries[j].Key
	})
	workspaceIDs := make([]WorkspaceID, len(entries))
	for i, entry := range entries {
		workspaceIDs[i] = WorkspaceID(entry.Key)
	}

	fresh := func(initialized bool) WorkspaceDomainState {
		return WorkspaceDomainState{
			Initialized:        initialized,
			WorkspaceIDs:       workspaceIDs,
			ArchivedSessionIDs: state.ArchivedSessionIDs,
			PinnedSessionIDs:   state.PinnedSessionIDs,
			keys:               []string{keyInitialized, keyWorkspaceIDs, keyArchivedSessionIDs, keyPinnedSessionIDs},
		}
	}
	if !slices.Equal(state.WorkspaceIDs, workspaceIDs) {
		if err := r.setState(fresh(false)); err != nil {
			return err
		}
	}
	return r.setState(fresh(true))
}

func (r *WorkspaceRegistry) validateStoredState(state WorkspaceDomainState) error {
	entries, err := r.workspaces.Entries()
	if err != nil {
		return err
	}
	records := map[WorkspaceID]WorkspaceRecord{}
	for _, entry := range entries {
		records[WorkspaceID(entry.Key)] = entry.Value.(WorkspaceRecord)
	}
	order := map[WorkspaceID]bool{}
	for _, id := range state.WorkspaceIDs {
		if order[id] {
			return fmt.Errorf("workspace domain is inconsistent: registry order repeats workspace '%s'", id)
		}
		if _, ok := records[id]; !ok {
			return fmt.Errorf("workspace domain is inconsistent: registry order references missing workspace '%s'", id)
		}
		order[id] = true
	}
	if state.Initialized && len(order) != len(entries) {
		for _, entry := range entries {
			if !order[WorkspaceID(entry.Key)] {
				return fmt.Errorf("workspace domain is inconsistent: workspace '%s' is absent from registry order", entry.Key)
			}
		}
	}
	paths := map[string]WorkspaceID{}
	accounted := map[session.SessionID]WorkspaceID{}
	for _, entry := range entries {
		id := WorkspaceID(entry.Key)
		record := entry.Value.(WorkspaceRecord)
		if holder, ok := paths[record.Path]; ok {
			return fmt.Errorf("workspace domain is inconsistent: path '%s' is claimed by both workspace '%s' and workspace '%s'", record.Path, holder, id)
		}
		paths[record.Path] = id
		for _, sessionID := range record.SessionIDs {
			if holder, ok := accounted[sessionID]; ok {
				return fmt.Errorf("workspace domain is inconsistent: session '%s' is accounted by both workspace '%s' and workspace '%s'", sessionID, holder, id)
			}
			accounted[sessionID] = id
		}
	}
	return nil
}

func (r *WorkspaceRegistry) rebuildEntities() error {
	entities := map[WorkspaceID]*entity{}
	for _, id := range r.requireState().WorkspaceIDs {
		value, _, err := r.workspaces.Get(string(id))
		if err != nil {
			return err
		}
		entities[id] = newEntity(r, id, value.(WorkspaceRecord))
	}
	r.mu.Lock()
	r.entities = entities
	r.mu.Unlock()
	return nil
}

func (r *WorkspaceRegistry) replaceHeaderIndex(headers []session.SessionHeader) {
	r.mu.Lock()
	r.headers = map[session.SessionID]session.SessionHeader{}
	r.sessionPaths = map[session.SessionID]string{}
	r.missingSessionPaths = map[session.SessionID]bool{}
	r.invalidSessionPaths = map[session.SessionID]string{}
	r.mu.Unlock()
	r.indexHeaders(headers)
}

func (r *WorkspaceRegistry) indexHeaders(headers []session.SessionHeader) {
	for _, header := range headers {
		r.indexHeader(header)
	}
}

func (r *WorkspaceRegistry) indexHeader(header session.SessionHeader) {
	var path, invalid string
	missing := false
	if header.Cwd == "" {
		invalid = "header has no cwd"
	} else if canonical, err := RealpathNormalize(header.Cwd); err != nil {
		missing = FullyQualifiedWorkspacePath(header.Cwd, "") && isENOENT(err)
		invalid = fmt.Sprintf("cwd '%s' does not resolve", header.Cwd)
	} else if isDir, err := statDir(canonical); err != nil {
		missing = FullyQualifiedWorkspacePath(header.Cwd, "") && isENOENT(err)
		invalid = fmt.Sprintf("cwd '%s' does not resolve", header.Cwd)
	} else if !isDir {
		invalid = fmt.Sprintf("cwd '%s' is not a directory", header.Cwd)
	} else {
		path = canonical
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.headers[header.ID] = header
	delete(r.sessionPaths, header.ID)
	delete(r.missingSessionPaths, header.ID)
	if path != "" {
		r.sessionPaths[header.ID] = path
		delete(r.invalidSessionPaths, header.ID)
		return
	}
	if missing {
		r.missingSessionPaths[header.ID] = true
	}
	r.invalidSessionPaths[header.ID] = invalid
}

// listStoredHeaders projects every stored session's header from the
// persistence snapshot listing.
func (r *WorkspaceRegistry) listStoredHeaders() ([]session.SessionHeader, error) {
	snapshots, err := r.persistence.List(context.Background())
	if err != nil {
		return nil, err
	}
	headers := make([]session.SessionHeader, len(snapshots))
	for i, snapshot := range snapshots {
		headers[i] = snapshot.Header
	}
	return headers, nil
}

func (r *WorkspaceRegistry) indexLiveSessions() {
	sessions, ok := r.ctx.Get(session.Key)
	if !ok {
		return
	}
	for _, live := range sessions.List() {
		r.indexHeader(live.Header())
	}
}

func (r *WorkspaceRegistry) reportFilteredCandidates() {
	r.mu.RLock()
	entities := make([]*entity, 0, len(r.entities))
	for _, id := range r.state.WorkspaceIDs {
		entities = append(entities, r.entities[id])
	}
	r.mu.RUnlock()
	for _, e := range entities {
		record := e.snapshot()
		for _, sessionID := range record.SessionIDs {
			if r.candidateMatches(sessionID, record.Path) {
				continue
			}
			r.mu.RLock()
			path := r.sessionPaths[sessionID]
			reason, ok := r.invalidSessionPaths[sessionID]
			_, hasHeader := r.headers[sessionID]
			r.mu.RUnlock()
			if !ok {
				if hasHeader {
					reason = fmt.Sprintf("canonical cwd '%s' differs from workspace path '%s'", path, record.Path)
				} else {
					reason = "session header is missing"
				}
			}
			r.ctx.Logger().Warn(fmt.Sprintf("workspace '%s' filtered session '%s' from membership: %s", e.id, sessionID, reason), nil)
		}
	}
}

// --- entityHost ---

func (r *WorkspaceRegistry) table() (*storagedomain.KvTable, error) {
	if r.workspaces == nil {
		return nil, errors.New("workspace registry is not started yet")
	}
	return r.workspaces, nil
}

func (r *WorkspaceRegistry) candidateMatches(id session.SessionID, path string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.sessionPaths[id] == path || r.missingSessionPaths[id]
}

func (r *WorkspaceRegistry) sessionHeader(id session.SessionID) session.SessionHeader {
	r.mu.RLock()
	defer r.mu.RUnlock()
	header, ok := r.headers[id]
	if !ok {
		panic(fmt.Sprintf("workspace member '%s' has no indexed session header", id))
	}
	return header
}

func (r *WorkspaceRegistry) rememberSessionPath(id session.SessionID, path string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sessionPaths[id] = path
	delete(r.missingSessionPaths, id)
	delete(r.invalidSessionPaths, id)
}

func (r *WorkspaceRegistry) readSessionHeader(id session.SessionID) (session.SessionHeader, error) {
	if sessions, ok := r.ctx.Get(session.Key); ok {
		if live, ok := sessions.Get(id); ok {
			header := live.Header()
			r.mu.Lock()
			r.headers[id] = header
			r.mu.Unlock()
			return header, nil
		}
	}
	r.mu.RLock()
	cached, ok := r.headers[id]
	r.mu.RUnlock()
	if ok {
		return cached, nil
	}
	headers, err := r.listStoredHeaders()
	if err != nil {
		return session.SessionHeader{}, err
	}
	r.indexHeaders(headers)
	r.mu.RLock()
	header, ok := r.headers[id]
	r.mu.RUnlock()
	if !ok {
		return session.SessionHeader{}, fmt.Errorf("cannot validate session '%s': session persistence holds no such session", id)
	}
	return header, nil
}

// State returns the committed registry state (Go-only diagnostic accessor).
func (r *WorkspaceRegistry) State() WorkspaceDomainState { return r.requireState() }

func (r *WorkspaceRegistry) requireState() WorkspaceDomainState {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return *r.state
}

func (r *WorkspaceRegistry) setState(state WorkspaceDomainState) error {
	if err := r.global.Set(state); err != nil {
		return err
	}
	r.mu.Lock()
	r.state = &state
	r.mu.Unlock()
	return nil
}

// enqueueOperation serializes registry mutations. A committed delete may
// leave only its marker cleanup pending, so recovery is retried before
// another create/delete can overwrite that pending operation record.
func (r *WorkspaceRegistry) enqueueOperation(operation func() error) error {
	r.opMu.Lock()
	defer r.opMu.Unlock()
	if err := r.recoverPendingMutation(); err != nil {
		return err
	}
	return operation()
}
