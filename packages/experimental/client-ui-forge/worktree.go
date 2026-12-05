// Port of DSH packages/experimental/client-ui-forge/src/worktree.ts: the
// worktree a Session requests before it starts, its record, its projection, and
// its creation.

package clientuiforge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	worktree "github.com/zeokeel/zeokeel/packages/experimental/worktree"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// WORKTREE_RECORD is the plugin record type of worktree requests, withdrawals,
// and creations.
const WORKTREE_RECORD = "plugin:client-ui-forge/worktree"

// within reports whether path is root or lies below it.
func within(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return relative == "." || (relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative))
}

// messageOf is the text of a failure.
func messageOf(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// ForgeWorktreeProjection is the `forgeWorktree` projection unit.
func ForgeWorktreeProjection() sessionprojection.ProjectionDefinition[ForgeWorktreeState] {
	return sessionprojection.ProjectionDefinition[ForgeWorktreeState]{
		Key:          "forgeWorktree",
		StateVersion: 8,
		StateSchema:  sessionprojection.DecodeJSONState(validateWorktreeState),
		Init: func(header session.SessionHeader, _ session.SessionLogOffset) ForgeWorktreeState {
			state := ForgeWorktreeState{}
			if header.Cwd != "" {
				cwd := header.Cwd
				state.Cwd = &cwd
			}
			return state
		},
		Apply: applyWorktreeEvent,
		Wire: &sessionprojection.Wire[ForgeWorktreeState]{
			View: func(state ForgeWorktreeState) any {
				if state.Created == nil || state.Cwd == nil || !within(state.Created.Path, *state.Cwd) {
					return nil
				}
				return state.Created
			},
		},
	}
}

// validateWorktreeState is the persisted-state schema (zod `.strict()`).
func validateWorktreeState(state ForgeWorktreeState) error {
	if state.Created != nil && (state.Created.Path == "" || state.Created.Branch == "") {
		return errors.New("the created worktree needs a path and a branch")
	}
	return nil
}

// applyWorktreeEvent is the pure transition of one committed event.
func applyWorktreeEvent(state ForgeWorktreeState, event session.SessionEvent) ForgeWorktreeState {
	switch event.Type {
	case "turn/start":
		if state.Locked {
			return state
		}
		state.Locked = true
		return state
	case "step/start":
		if state.Stepped {
			return state
		}
		state.Stepped = true
		return state
	case "workspace-root/change":
		data, ok := asJSONObject(event.Data)
		if !ok {
			return state
		}
		cwd, ok := data["cwd"].(string)
		if !ok {
			return state
		}
		if state.Cwd != nil && *state.Cwd == cwd {
			return state
		}
		state.Cwd = &cwd
		return state
	default:
		return applyWorktreeRecord(state, event)
	}
}

// applyWorktreeRecord applies one plugin record.
func applyWorktreeRecord(state ForgeWorktreeState, event session.SessionEvent) ForgeWorktreeState {
	record, ok := session.PluginRecordOf(event)
	if !ok {
		return state
	}
	raw, err := json.Marshal(record.Data)
	if err != nil {
		return state
	}
	if record.Type == worktree.CreatedRecord {
		created, err := worktree.ParseCreatedWorktree(raw)
		if err != nil || state.Created != nil || state.Stepped || state.Request == nil {
			return state
		}
		state.Created = &ForgeSessionWorktree{
			Path: created.Path, Branch: created.Branch, From: state.Request.From,
			BaseCommit: created.BaseCommit, RepositoryRoot: created.RepositoryRoot,
		}
		return state
	}
	if record.Type != WORKTREE_RECORD {
		return state
	}
	var change WorktreeRecord
	if err := json.Unmarshal(raw, &change); err != nil {
		return state
	}
	settled := state.Created != nil
	switch change.Action {
	case WorktreeRequest:
		if state.Locked || settled {
			return state
		}
		state.Request = &ForgeWorktreeRequest{From: change.From, Name: change.Name}
		return state
	case WorktreeCancel:
		if state.Locked || settled || state.Request == nil {
			return state
		}
		state.Request = nil
		return state
	case WorktreeCreated:
		if settled || state.Stepped || state.Request == nil {
			return state
		}
		created := change.Worktree
		state.Created = &created
		return state
	case WorktreeRestoring:
		if !settled || state.Restoring {
			return state
		}
		state.Restoring = true
		return state
	case WorktreeRestored:
		if !state.Restoring {
			return state
		}
		state.Restoring = false
		return state
	default:
		return state
	}
}

// asJSONObject reads a JSON value as an object with plain Go values.
func asJSONObject(value any) (map[string]any, bool) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, false
	}
	var object map[string]any
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil, false
	}
	return object, true
}

// CreationFailure is a failed attempt to create a requested worktree.
type CreationFailure struct {
	Branch string
	Phase  string
	Reason string
	Exists bool
	Cause  error
}

// Error is `The requested worktree <branch> could not be created`.
func (e *CreationFailure) Error() string {
	return "The requested worktree " + e.Branch + " could not be created"
}

// Unwrap exposes the worktree service's error.
func (e *CreationFailure) Unwrap() error { return e.Cause }

// failureOfWorktree is the failure a waiting message shows for an attempt.
func failureOfWorktree(err error, from *string, fetch bool) ForgeWorktreeFailure {
	var creation *CreationFailure
	if errors.As(err, &creation) {
		branch := creation.Branch
		return ForgeWorktreeFailure{
			Branch: &branch, From: from, Fetch: fetch, Phase: creation.Phase,
			Message: creation.Reason, Exists: creation.Exists,
		}
	}
	phase := "prepare"
	if fetch {
		phase = "fetch"
	}
	return ForgeWorktreeFailure{Branch: nil, From: from, Fetch: fetch, Phase: phase, Message: messageOf(err)}
}

// CreationDecision is the next decision on a message that waits.
type CreationDecision struct {
	Kind string // `retry` or `recheck`
	// Fetch is whether another attempt fetches its base.
	Fetch bool
}

// HeldWork is work on a Session's checkout that runs as maintenance of its Agent.
type HeldWork func(agent coreagent.Agent, signal context.Context) error

type creationHold struct {
	kind string
	stop context.CancelCauseFunc
	next chan CreationDecision
}

type restorationHold struct {
	kind    string
	waiting bool
	next    chan restorationWork
}

type restorationWork struct {
	work HeldWork
	done chan error
}

// WorktreeCreations creates requested worktrees and holds the turn of a
// message while the Session's worktree is not ready.
type WorktreeCreations struct {
	ctx     cordis.Context
	states  *sessionprojection.ProjectionHandle[ForgeWorktreeState]
	prefix  string
	changed func(*session.Session)

	lifetime context.Context
	stop     context.CancelCauseFunc
	inflight *worktreeInflight

	mu           sync.Mutex
	live         map[*session.Session]*ForgeWorktreeCreation
	restorations map[*session.Session]*ForgeWorktreeRestoration
	failures     map[*session.Session]*ForgeWorktreeFailure
	holds        map[*session.Session]*holdState
}

// holdState is one message's wait.
type holdState struct {
	creation    *creationHold
	restoration *restorationHold
}

// worktreeInflight counts running operations a disposal waits for.
type worktreeInflight struct {
	mu     sync.Mutex
	count  int
	closed bool
	idle   *sync.Cond
}

func (f *worktreeInflight) add() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return false
	}
	f.count++
	return true
}

func (f *worktreeInflight) done() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.count--
	if f.count == 0 && f.idle != nil {
		f.idle.Broadcast()
	}
}

func (f *worktreeInflight) closeAndWait() {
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

// NewWorktreeCreations builds the creator and installs the `agent/pre-step`
// middleware.
func NewWorktreeCreations(
	ctx cordis.Context, states *sessionprojection.ProjectionHandle[ForgeWorktreeState], prefix string,
	changed func(*session.Session),
) (*WorktreeCreations, error) {
	lifetime, stop := context.WithCancelCause(context.Background())
	creations := &WorktreeCreations{
		ctx: ctx, states: states, prefix: prefix, changed: changed,
		lifetime: lifetime, stop: stop, inflight: &worktreeInflight{},
		live: map[*session.Session]*ForgeWorktreeCreation{}, restorations: map[*session.Session]*ForgeWorktreeRestoration{},
		failures: map[*session.Session]*ForgeWorktreeFailure{}, holds: map[*session.Session]*holdState{},
	}
	if _, err := coreagent.OnPreStep(ctx, func(signal context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		return creations.preStep(signal, payload, next)
	}); err != nil {
		stop(nil)
		return nil, err
	}
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{func() {
			stop(errors.New("The forge panel stopped"))
			creations.inflight.closeAndWait()
		}}
	}); err != nil {
		return nil, err
	}
	return creations, nil
}

// Of reads the running creation of a Session.
func (c *WorktreeCreations) Of(sess *session.Session) *ForgeWorktreeCreation {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.live[sess]
}

// RestorationOf reads the running restoration of a Session.
func (c *WorktreeCreations) RestorationOf(sess *session.Session) *ForgeWorktreeRestoration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.restorations[sess]
}

// FailureOf reads the failed attempt a waiting message saw last.
func (c *WorktreeCreations) FailureOf(sess *session.Session) *ForgeWorktreeFailure {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.failures[sess]
}

// WaitingOf reads what a message of a Session waits for.
func (c *WorktreeCreations) WaitingOf(sess *session.Session) *ForgeWorktreeWaiting {
	c.mu.Lock()
	defer c.mu.Unlock()
	hold := c.holds[sess]
	if hold == nil {
		return nil
	}
	if hold.creation != nil {
		kind := WorktreeWaitingCreation
		return &kind
	}
	if hold.restoration != nil && hold.restoration.waiting {
		kind := WorktreeWaitingRestoration
		return &kind
	}
	return nil
}

// Forget forgets the failure of a Session whose request changes or is withdrawn.
func (c *WorktreeCreations) Forget(sess *session.Session) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.failures, sess)
}

// HoldCreation holds the turn of a message entering the inbox of a Session
// whose requested worktree does not exist yet.
func (c *WorktreeCreations) HoldCreation(agent coreagent.Agent) {
	hold := &holdState{creation: &creationHold{kind: "creation", next: make(chan CreationDecision, 1)}}
	c.hold(agent, hold, func(hold *holdState, signal context.Context) { c.runCreation(agent, hold.creation, signal) })
}

// HoldRestoration holds the turn of a message while the Session's worktree is
// checked and, when gone, until it is restored or left.
func (c *WorktreeCreations) HoldRestoration(agent coreagent.Agent, check func(context.Context) (*ForgeMissingWorktree, error)) {
	hold := &holdState{restoration: &restorationHold{kind: "restoration", next: make(chan restorationWork, 1)}}
	c.hold(agent, hold, func(hold *holdState, signal context.Context) {
		c.runRestoration(agent, hold.restoration, check, signal)
	})
}

// Retry makes another attempt for the message that waits.
func (c *WorktreeCreations) Retry(sess *session.Session, fetch bool) bool {
	c.mu.Lock()
	hold := c.holds[sess]
	c.mu.Unlock()
	if hold == nil || hold.creation == nil {
		return false
	}
	select {
	case hold.creation.next <- CreationDecision{Kind: "retry", Fetch: fetch}:
		return true
	default:
		return false
	}
}

// Recheck reads the request again after it changed.
func (c *WorktreeCreations) Recheck(sess *session.Session) {
	c.mu.Lock()
	hold := c.holds[sess]
	c.mu.Unlock()
	if hold == nil || hold.creation == nil {
		return
	}
	state := c.states.StateOf(sess)
	if state.Request == nil || state.Created != nil || state.Locked {
		select {
		case hold.creation.next <- CreationDecision{Kind: "recheck"}:
		default:
		}
	}
}

// Within runs work on the removed worktree a message waits for.
func (c *WorktreeCreations) Within(sess *session.Session, work HeldWork) error {
	c.mu.Lock()
	hold := c.holds[sess]
	c.mu.Unlock()
	if hold == nil || hold.restoration == nil {
		return nil
	}
	done := make(chan error, 1)
	select {
	case hold.restoration.next <- restorationWork{work: work, done: done}:
		return <-done
	default:
		return nil
	}
}

// Stop stops the running attempt a message waits for.
func (c *WorktreeCreations) Stop(sess *session.Session) {
	c.mu.Lock()
	hold := c.holds[sess]
	c.mu.Unlock()
	if hold != nil && hold.creation != nil && hold.creation.stop != nil {
		hold.creation.stop(errors.New("The worktree creation was stopped"))
	}
}

// Restore checks the removed worktree out again through the worktree service.
func (c *WorktreeCreations) Restore(
	agent coreagent.Agent, worktrees *worktree.WorktreeService, created *ForgeSessionWorktree, signal context.Context,
	restored func(), available func(context.Context) (bool, error),
) error {
	operation := fuseContext(c.lifetime, signal)
	if err := abortedSignal(operation); err != nil {
		return err
	}
	return c.join(func() error {
		usable, err := available(operation)
		if err != nil {
			return err
		}
		if err := abortedSignal(operation); err != nil {
			return err
		}
		if usable {
			return nil
		}
		return c.restoreCheckout(agent, worktrees, created, operation, restored)
	})
}

func (c *WorktreeCreations) restoreCheckout(
	agent coreagent.Agent, worktrees *worktree.WorktreeService, created *ForgeSessionWorktree, signal context.Context, restored func(),
) error {
	sess := agent.Session()
	_, _ = session.AppendPluginRecord(sess, WORKTREE_RECORD, map[string]any{"action": WorktreeRestoring})
	defer func() {
		c.mu.Lock()
		delete(c.restorations, sess)
		c.mu.Unlock()
		c.changed(sess)
	}()
	_, err := worktrees.Restore(agent, worktree.RestoreWorktreeRequest{
		Path: created.Path, Branch: created.Branch, BaseCommit: created.BaseCommit, RepositoryRoot: created.RepositoryRoot,
	}, signal, func(phase worktree.CreateWorktreePhase) {
		c.mu.Lock()
		c.restorations[sess] = &ForgeWorktreeRestoration{Phase: string(phase)}
		c.mu.Unlock()
		c.changed(sess)
	})
	if err != nil {
		return err
	}
	if err := abortedSignal(signal); err != nil {
		return err
	}
	_, _ = session.AppendPluginRecord(sess, WORKTREE_RECORD, map[string]any{"action": WorktreeRestored})
	restored()
	return nil
}

// Create creates a Session's requested worktree and records it on the Session.
func (c *WorktreeCreations) Create(
	agent coreagent.Agent, request ForgeWorktreeRequest, signal context.Context, held, fetch bool,
) (worktree.CreatedWorktree, error) {
	operation := fuseContext(c.lifetime, signal)
	var created worktree.CreatedWorktree
	err := c.join(func() error {
		var err error
		created, err = c.createCheckout(agent, request, operation, held, fetch)
		return err
	})
	return created, err
}

func (c *WorktreeCreations) createCheckout(
	agent coreagent.Agent, request ForgeWorktreeRequest, signal context.Context, held, fetch bool,
) (worktree.CreatedWorktree, error) {
	worktrees, ok := ctxWorktrees(c.ctx)
	if !ok {
		return worktree.CreatedWorktree{}, errors.New("No worktree service is mounted")
	}
	sess := agent.Session()
	phase := "prepare"
	if fetch {
		phase = "fetch"
	}
	branch := ""
	if request.Name != nil {
		branch = *request.Name
	} else {
		branch = worktree.GeneratedWorktreeName(c.prefix, sess.ID())
	}
	status := &ForgeWorktreeCreation{Phase: phase, Branch: branch, From: request.From, Fetch: fetch, Held: held}
	c.mu.Lock()
	delete(c.failures, sess)
	c.live[sess] = status
	c.mu.Unlock()
	c.changed(sess)
	defer func() {
		c.mu.Lock()
		delete(c.live, sess)
		c.mu.Unlock()
		c.changed(sess)
	}()
	name := branch
	workRequest := worktree.CreateWorktreeRequest{Name: &name, From: request.From}
	if fetch {
		yes := true
		workRequest.Fetch = &yes
	}
	created, err := worktrees.Create(agent, workRequest, signal, func(next worktree.CreateWorktreePhase) {
		c.mu.Lock()
		status.Phase = string(next)
		c.mu.Unlock()
		c.changed(sess)
	})
	if err != nil {
		if abortErr := abortedSignal(signal); abortErr != nil {
			return worktree.CreatedWorktree{}, abortErr
		}
		var failure *worktree.WorktreeError
		exists := errors.As(err, &failure) && worktree.IsWorktreeError(err, worktree.WORKTREE_ALREADY_EXISTS)
		return worktree.CreatedWorktree{}, &CreationFailure{
			Branch: branch, Phase: status.Phase, Reason: messageOf(err), Exists: exists, Cause: err,
		}
	}
	if err := abortedSignal(signal); err != nil {
		return worktree.CreatedWorktree{}, err
	}
	return created, nil
}

// hold runs a hold as maintenance of the Agent.
func (c *WorktreeCreations) hold(agent coreagent.Agent, hold *holdState, body func(*holdState, context.Context)) {
	if c.lifetime.Err() != nil {
		return
	}
	sess := agent.Session()
	c.mu.Lock()
	if _, held := c.holds[sess]; held {
		c.mu.Unlock()
		return
	}
	c.holds[sess] = hold
	c.mu.Unlock()
	if !c.inflight.add() {
		c.mu.Lock()
		delete(c.holds, sess)
		c.mu.Unlock()
		return
	}
	go func() {
		defer c.inflight.done()
		defer func() {
			c.mu.Lock()
			if c.holds[sess] == hold {
				delete(c.holds, sess)
			}
			delete(c.failures, sess)
			c.mu.Unlock()
			c.changed(sess)
		}()
		_, err := agent.RunMaintenance(func(signal context.Context) (any, error) {
			// Leave the inbox mutation that announced the message before the hold
			// touches the Session.
			body(hold, fuseContext(c.lifetime, signal))
			return nil, nil
		})
		if err != nil {
			// A running turn or other maintenance owns the Agent.
			c.mu.Lock()
			if c.holds[sess] == hold {
				delete(c.holds, sess)
			}
			c.mu.Unlock()
		}
	}()
}

func (c *WorktreeCreations) join(body func() error) error {
	if !c.inflight.add() {
		return errors.New("The forge panel stopped")
	}
	defer c.inflight.done()
	return body()
}

// runCreation makes attempts until one creates the worktree or the request no
// longer asks for one.
func (c *WorktreeCreations) runCreation(agent coreagent.Agent, hold *creationHold, signal context.Context) {
	sess := agent.Session()
	skipFetch := false
	for {
		state := c.states.StateOf(sess)
		if state.Request == nil || state.Created != nil || state.Locked {
			return
		}
		stopContext, stopAttempt := context.WithCancelCause(context.Background())
		hold.stop = stopAttempt
		fetch := !skipFetch && state.Request.From != nil && IsRemoteRef(*state.Request.From)
		attempt, cancelAttempt := context.WithCancel(signal)
		go func() {
			select {
			case <-stopContext.Done():
				cancelAttempt()
			case <-attempt.Done():
			}
		}()
		_, err := c.Create(agent, *state.Request, attempt, true, fetch)
		cancelAttempt()
		hold.stop = nil
		stopAttempt(nil)
		if err != nil {
			if abortedSignal(signal) != nil {
				return
			}
			c.mu.Lock()
			if stopContext.Err() != nil {
				delete(c.failures, sess)
			} else {
				failure := failureOfWorktree(err, state.Request.From, fetch)
				c.failures[sess] = &failure
			}
			c.mu.Unlock()
			c.changed(sess)
		} else {
			return
		}
		decision, ok := c.waitDecision(hold.next, signal)
		if !ok || decision.Kind == "recheck" {
			return
		}
		skipFetch = !decision.Fetch
	}
}

// runRestoration checks the worktree the Session works in and, when it is
// gone, runs the work that restores or leaves it until one succeeds.
func (c *WorktreeCreations) runRestoration(
	agent coreagent.Agent, hold *restorationHold, check func(context.Context) (*ForgeMissingWorktree, error), signal context.Context,
) {
	missing, err := check(signal)
	if err != nil {
		return
	}
	if missing == nil {
		return
	}
	hold.waiting = true
	c.changed(agent.Session())
	for {
		select {
		case <-signal.Done():
			return
		case work := <-hold.next:
			workErr := work.work(agent, signal)
			work.done <- workErr
			if workErr != nil {
				if abortedSignal(signal) != nil {
					return
				}
				continue
			}
			return
		}
	}
}

// waitDecision waits for the next decision on a creation hold.
func (c *WorktreeCreations) waitDecision(next chan CreationDecision, signal context.Context) (CreationDecision, bool) {
	select {
	case decision := <-next:
		return decision, true
	case <-signal.Done():
		return CreationDecision{}, false
	}
}

// preStep creates the worktree at the first step proposal of a Session whose
// request is still open.
func (c *WorktreeCreations) preStep(
	signal context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error),
) (coreagent.PreStepDecision, error) {
	agent := payload.Agent
	state := c.states.StateOf(agent.Session())
	if payload.Step != 1 || state.Request == nil || state.Created != nil || state.Stepped {
		return next()
	}
	fetch := state.Request.From != nil && IsRemoteRef(*state.Request.From)
	if _, err := c.Create(agent, *state.Request, signal, false, fetch); err != nil {
		return coreagent.PreStepDecision{}, err
	}
	decision, err := next()
	if err != nil {
		return decision, err
	}
	if decision.Kind == "reject" || len(decision.Messages) == 0 {
		return decision, nil
	}
	notices := []llm.Message{}
	for _, message := range agent.Inbox().NextStep() {
		if message.Source.Kind == "working-directory" {
			notices = append(notices, message)
		}
	}
	for _, notice := range notices {
		_, _ = agent.Inbox().Remove(notice.ID)
	}
	if len(notices) == 0 {
		return decision, nil
	}
	decision.Messages = append(decision.Messages, notices...)
	return decision, nil
}

// fuseContext is AbortSignal.any for two contexts.
func fuseContext(left, right context.Context) context.Context {
	combined, stop := context.WithCancelCause(left)
	go func() {
		select {
		case <-right.Done():
			stop(context.Cause(right))
		case <-combined.Done():
		}
	}()
	return combined
}

// ctxWorktrees reads the mounted worktree service.
func ctxWorktrees(ctx cordis.Context) (*worktree.WorktreeService, bool) {
	return cordis.Get(ctx, worktree.Key)
}

// FormatWorktreePhase renders a creation phase for logs.
func FormatWorktreePhase(phase string) string { return fmt.Sprintf("%s", phase) }
