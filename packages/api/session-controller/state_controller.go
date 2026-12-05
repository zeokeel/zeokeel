// Port of DSH packages/api/session-controller/src/state/controller.ts and
// src/state/listener.ts.
//
// Passive Session state, coalesced observations and quiescence waits. Nothing
// here activates or cancels Session execution.

package sessioncontroller

import (
	"context"
	"errors"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
)

// Wait bounds.
const (
	// DefaultWaitTimeoutMs is the fixed 30-second wait default.
	DefaultWaitTimeoutMs = 30_000
	// waitRefreshMs is the periodic idle recheck interval of a wait (one
	// second; the constant is a Duration, not a number of milliseconds).
	waitRefreshMs = 1_000 * time.Millisecond
)

// StateController reads and waits without activating or cancelling Session
// execution.
type StateController struct {
	ctx     cordis.Context
	history *HistoryController
	// newListener builds one coalescing listener. DSH's spec replaces
	// `StateListener.prototype.observeStates` to make a state stream end early;
	// a Go test replaces this factory with a listener that is already closed,
	// which is the same observable.
	newListener func(cordis.Context, session.SessionID, context.Context,
		func(context.Context) (SessionState, error)) (*StateListener, error)

	// lookupAgent and pendingEvents are the two boundaries DSH's spec replaces
	// with a stand-in (`agents.get` and `typertGateway.getPendingRemoteEvents`);
	// nil uses the live Agent registry and the composed Gateway.
	lookupAgent   func(session.SessionID) (agent.Agent, bool)
	pendingEvents func() []gateway.PendingRemoteEventInfo

	// readSample is the passive state reader a wait drives. DSH's spec replaces
	// `StateListener.prototype.observeStates`, which owns the same reads; nil
	// reads through `readState` (production behaviour).
	readSample func(context.Context, session.SessionID, bool) (SessionState, error)

	// isCurrent is the listener-currency predicate of one wait: DSH's spec
	// replaces `StateListener.prototype.isCurrent` to sequence a yielded state
	// against the invalidation that landed between its read and its acceptance.
	// nil reads the listener itself (production behaviour).
	isCurrent func(*StateListener, int) bool
}

// sampleState reads one passive state sample, through the wait's scripted
// reader when one is installed.
func (c *StateController) sampleState(
	signal context.Context, sessionID session.SessionID, retried bool,
) (SessionState, error) {
	if c.readSample != nil {
		return c.readSample(signal, sessionID, retried)
	}
	return c.readState(signal, sessionID, retried)
}

// listenerIsCurrent reports whether one completed read still represents the
// latest listener invalidation.
func (c *StateController) listenerIsCurrent(listener *StateListener, revision int) bool {
	if c.isCurrent != nil {
		return c.isCurrent(listener, revision)
	}
	return listener.isCurrent(revision)
}

// NewStateController builds the passive state owner.
func NewStateController(ctx cordis.Context, history *HistoryController) *StateController {
	return &StateController{ctx: ctx, history: history, newListener: newStateListener}
}

// State reads passive execution and pending-input state.
func (c *StateController) State(request SessionStateRequest, signal context.Context) (SessionState, error) {
	return c.readState(signal, request.SessionID, false)
}

// ObserveState streams complete passive state replacements, starting with the
// current state.
func (c *StateController) ObserveState(
	request SessionStateRequest,
	signal context.Context,
	yield func(SessionState) error,
) error {
	listener, err := c.newListener(c.ctx, request.SessionID, signal, func(readSignal context.Context) (SessionState, error) {
		return c.readState(readSignal, request.SessionID, false)
	})
	if err != nil {
		return err
	}
	defer listener.dispose()
	// lastRevision is the listener revision the last published state was read
	// at; DSH's `observeStates` only awaits the resolver when no invalidation
	// has arrived since (`lastRevision === this.revision`). Waiting
	// unconditionally dropped an invalidation that landed between the read and
	// the wait, and the observation then never published the newer state.
	lastRevision := -1
	for {
		if lastRevision == listener.currentRevision() && !listener.waitChanged(signal, 0, lastRevision) {
			// The listener closed, or the caller stopped observing: DSH's
			// generator ends instead of reporting the cancellation as a failure.
			return nil
		}
		state, revision, ok, err := listener.nextVersioned(signal, 0)
		if err != nil {
			if aborted(signal) != nil {
				return nil
			}
			return err
		}
		if !ok {
			return nil
		}
		if err := yield(state); err != nil {
			return err
		}
		lastRevision = revision
	}
}

// Wait waits for quiescence, pending input, or the deadline without
// cancelling execution.
func (c *StateController) Wait(request SessionWaitRequest, signal context.Context) (SessionWaitValue, error) {
	timeoutMs := DefaultWaitTimeoutMs
	if request.TimeoutMs != nil {
		timeoutMs = *request.TimeoutMs
	}
	afterSeq := -1
	if request.AfterSeq != nil {
		afterSeq = *request.AfterSeq
	}
	maxMessages := DefaultMaxMessages
	if request.MaxMessages != nil {
		maxMessages = *request.MaxMessages
	}
	if afterSeq < -1 {
		return SessionWaitValue{}, gateway.NewRemoteError("gateway/bad-request",
			"afterSeq must be an integer greater than or equal to -1", map[string]any{})
	}
	if maxMessages <= 0 {
		return SessionWaitValue{}, gateway.NewRemoteError("gateway/bad-request",
			"maxMessages must be a positive safe integer", map[string]any{})
	}
	if timeoutMs <= 0 {
		return SessionWaitValue{}, gateway.NewRemoteError("gateway/bad-request",
			"timeoutMs must be a positive supported timer delay", map[string]any{})
	}
	deadline, cancel := context.WithTimeout(signal, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	listener, err := c.newListener(c.ctx, request.SessionID, deadline, func(readSignal context.Context) (SessionState, error) {
		return c.readState(readSignal, request.SessionID, false)
	})
	if err != nil {
		if aborted(signal) != nil {
			return SessionWaitValue{}, aborted(signal)
		}
		return SessionWaitValue{}, err
	}
	defer listener.dispose()
	var current *SessionState
	var currentRevision int
	reason := "timeout"
	for {
		if aborted(signal) != nil {
			return SessionWaitValue{}, aborted(signal)
		}
		// A listener that stopped observing is DSH's state generator returning:
		// past the deadline it is the timeout path instead.
		if listener.isClosed() && deadline.Err() == nil {
			return SessionWaitValue{}, observationEnded()
		}
		if deadline.Err() != nil {
			reason = "timeout"
			break
		}
		revision := listener.currentRevision()
		state, err := c.sampleState(deadline, request.SessionID, false)
		if err != nil {
			if aborted(signal) != nil {
				return SessionWaitValue{}, aborted(signal)
			}
			// Only the deadline's own cancellation is the timeout path: a
			// structured read failure keeps its own error even when it lands
			// after the deadline (DSH `expired` compares the failure's cause
			// chain with the timer reason).
			if deadline.Err() != nil && deadlineCancelled(err) {
				reason = "timeout"
				break
			}
			return SessionWaitValue{}, err
		}
		if !c.listenerIsCurrent(listener, revision) {
			continue
		}
		current = &state
		currentRevision = revision
		action := computeWaitAction(state)
		switch action {
		case "input-required", "idle":
			reason = action
		case "continue":
			if !listener.waitChanged(deadline, waitRefreshMs, revision) {
				if listener.isClosed() && deadline.Err() == nil {
					return SessionWaitValue{}, observationEnded()
				}
				reason = "timeout"
			} else {
				continue
			}
		default: // check-idle
			live, found := c.liveAgent(request.SessionID)
			if !found {
				if !listener.waitChanged(deadline, waitRefreshMs, revision) {
					if listener.isClosed() && deadline.Err() == nil {
						return SessionWaitValue{}, observationEnded()
					}
					reason = "timeout"
				} else {
					continue
				}
				break
			}
			outcome, idleErr := waitForIdleOrStateChange(live, listener, deadline, waitRefreshMs)
			if idleErr != nil {
				return SessionWaitValue{}, idleErr
			}
			if outcome == "state-changed" {
				continue
			}
			if !c.listenerIsCurrent(listener, revision) || c.agentChanged(request.SessionID, live) {
				continue
			}
			reason = "idle"
		}
		break
	}
	if aborted(signal) != nil {
		return SessionWaitValue{}, aborted(signal)
	}
	if current == nil {
		return SessionWaitValue{}, gateway.NewRemoteError("session/wait-timeout",
			"No Session state arrived before the wait deadline", map[string]any{})
	}
	_ = currentRevision
	output, err := c.history.AssistantOutput(request.SessionID, afterSeq, current.Cursor, maxMessages, signal)
	if err != nil {
		return SessionWaitValue{}, err
	}
	return SessionWaitValue{Reason: reason, State: *current, Output: output}, nil
}

// deadlineCancelled reports whether one failed read is the deadline's own
// cancellation (DSH `expired(timer.signal, error)`).
func deadlineCancelled(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

// observationEnded is DSH's refusal when the state stream ends before a
// stopping observation; the caller should reread the state.
func observationEnded() error {
	return gateway.NewRemoteError("session/observation-ended",
		"Session observation ended before a stopping state", map[string]any{})
}

// readState samples one passive state; retried reports whether a live source
// already redirected this read once.
func (c *StateController) readState(signal context.Context, sessionID session.SessionID, retried bool) (SessionState, error) {
	if err := aborted(signal); err != nil {
		return SessionState{}, err
	}
	if live, found := c.liveAgent(sessionID); found {
		if live.Session().Header().Cwd == "" {
			return SessionState{}, rejectNotFound(SessionAddress{Kind: AddressSession, SessionID: sessionID})
		}
		state := SessionState{
			Cursor:       int(live.Session().Seq()) - 1,
			Active:       true,
			Running:      live.Status() == agent.StatusRunning,
			Queue:        queueItems(live),
			PendingInput: c.pendingInput(sessionID),
		}
		return state, nil
	}
	var state SessionState
	err := c.history.usingObservation(sessionID, false, signal, func(observation *sessionquery.SessionObservation) error {
		// A live source means the Session attached during this read; report
		// its live state rather than a live cursor paired with an inactive
		// sample.
		if !retried && observation.Source == sessionquery.ObservationLive {
			return errObservationSourceLive
		}
		if observation.Header.Cwd == "" {
			return rejectNotFound(SessionAddress{Kind: AddressSession, SessionID: sessionID})
		}
		state = SessionState{
			Cursor:       observation.Cursor,
			Active:       false,
			Queue:        nil,
			PendingInput: c.pendingInput(observation.Header.ID),
		}
		return nil
	})
	if err == errObservationSourceLive {
		return c.readState(signal, sessionID, true)
	}
	if err != nil {
		return SessionState{}, err
	}
	if err := aborted(signal); err != nil {
		return SessionState{}, err
	}
	return state, nil
}

// errObservationSourceLive redirects a cold read that observed a live source.
var errObservationSourceLive = &sourceLiveError{}

type sourceLiveError struct{}

func (*sourceLiveError) Error() string { return "session attached during the read" }

// pendingInput classifies the pending forwarded Remote events of one Session.
func (c *StateController) pendingInput(sessionID session.SessionID) []SessionPendingInput {
	kinds := []SessionPendingInput{}
	seen := map[SessionPendingInput]bool{}
	for _, pending := range c.pendingRemoteEvents() {
		if pending.AgentID != string(sessionID) {
			continue
		}
		kind := PendingOther
		switch pending.Event {
		case "approval/request":
			kind = PendingApproval
		case "user-questions/request":
			kind = PendingQuestion
		}
		if !seen[kind] {
			seen[kind] = true
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

// pendingRemoteEvents samples the Gateway's unsettled forwarded events.
func (c *StateController) pendingRemoteEvents() []gateway.PendingRemoteEventInfo {
	if c.pendingEvents != nil {
		return c.pendingEvents()
	}
	gatewayService, ok := cordis.Get(c.ctx, gateway.Key)
	if !ok || gatewayService == nil {
		return nil
	}
	return gatewayService.GetPendingRemoteEvents()
}

func (c *StateController) liveAgent(sessionID session.SessionID) (agent.Agent, bool) {
	if c.lookupAgent != nil {
		return c.lookupAgent(sessionID)
	}
	registry, ok := cordis.Get(c.ctx, agent.Key)
	if !ok || registry == nil {
		return nil, false
	}
	live, found := registry.Get(sessionID)
	if !found {
		return nil, false
	}
	if sessions, ok := sessionsOf(c.ctx).Get(sessionID); !ok || sessions != live.Session() {
		return nil, false
	}
	return live, true
}

func (c *StateController) agentChanged(sessionID session.SessionID, live agent.Agent) bool {
	current, found := c.liveAgent(sessionID)
	return !found || current != live
}

// computeWaitAction chooses the next wait action.
func computeWaitAction(state SessionState) string {
	if len(state.PendingInput) > 0 {
		return "input-required"
	}
	if state.Running {
		return "continue"
	}
	if !state.Active {
		return "idle"
	}
	return "check-idle"
}

// queueItems projects the live Agent's pending inbox items.
func queueItems(live agent.Agent) []SessionQueuedItem {
	inbox := live.Inbox()
	if inbox == nil {
		return []SessionQueuedItem{}
	}
	item := func(message llm.Message, placement string) SessionQueuedItem {
		entry := SessionQueuedItem{
			ID: message.ID, Placement: placement, Content: contentBlocksToWire(message.Content),
		}
		source := sourceOfMessage(message)
		if source.Kind == llm.SourceUser && source.RPCID != "" {
			entry.RPCID = source.RPCID
		}
		return entry
	}
	items := []SessionQueuedItem{}
	for _, message := range inbox.NextTurn() {
		items = append(items, item(message, "queued"))
	}
	for _, message := range inbox.NextStep() {
		placement := "context"
		if message.Source.Kind == llm.SourceUser {
			placement = "steering"
		}
		items = append(items, item(message, placement))
	}
	return items
}

// contentBlocksToWire renders content blocks as plain JSON values.
func contentBlocksToWire(blocks []llm.ContentBlock) []any {
	out := make([]any, 0, len(blocks))
	for _, block := range blocks {
		out = append(out, block)
	}
	return out
}

// waitForIdleOrStateChange races driver quiescence against the already-armed
// next state.
func waitForIdleOrStateChange(
	live agent.Agent,
	listener *StateListener,
	signal context.Context,
	refresh time.Duration,
) (string, error) {
	idle := make(chan error, 1)
	go func() {
		idle <- live.WhenIdle(signal)
	}()
	changed := make(chan struct{})
	go func() {
		listener.waitChanged(signal, refresh, listener.currentRevision())
		close(changed)
	}()
	select {
	case err := <-idle:
		// A driver failure is not quiescence: DSH's `Promise.race` rejects, so
		// the wait surfaces the failure instead of reporting idle.
		if err != nil {
			if signal.Err() != nil {
				return "state-changed", nil
			}
			return "", err
		}
		return "idle", nil
	case <-changed:
		return "state-changed", nil
	case <-signal.Done():
		return "state-changed", nil
	}
}

// StateListener coalesces Session/Agent invalidations with local revisions;
// pending events are sampled on reads.
type StateListener struct {
	readState func(context.Context) (SessionState, error)

	mu       sync.Mutex
	revision int
	waiters  []chan struct{}
	closed   bool
	disposes []func()
	cancel   context.CancelFunc
}

// VersionedSessionState is one complete state with its listener-local
// revision.
type VersionedSessionState struct {
	State    SessionState
	Revision int
}

// newStateListener subscribes to the lifecycle notifications of one Session.
func newStateListener(
	ctx cordis.Context,
	target session.SessionID,
	signal context.Context,
	readState func(context.Context) (SessionState, error),
) (*StateListener, error) {
	if err := aborted(signal); err != nil {
		return nil, err
	}
	listenerCtx, cancel := context.WithCancel(context.Background())
	l := &StateListener{readState: readState, cancel: cancel}
	stop := context.AfterFunc(signal, func() { l.dispose() })
	l.disposes = append(l.disposes, func() { stop() })
	notify := func(id session.SessionID) {
		if id != target {
			return
		}
		l.mu.Lock()
		if l.closed {
			l.mu.Unlock()
			return
		}
		l.revision++
		waiters := l.waiters
		l.waiters = nil
		l.mu.Unlock()
		for _, waiter := range waiters {
			close(waiter)
		}
	}
	registrations := []struct {
		name    string
		extract func(args []cordis.Value) (session.SessionID, bool)
	}{
		{session.EventSessionEvent, func(args []cordis.Value) (session.SessionID, bool) {
			if len(args) < 1 {
				return "", false
			}
			target, ok := args[0].(*session.Session)
			if !ok || target == nil {
				return "", false
			}
			return target.ID(), true
		}},
		{session.EventSessionCreated, func(args []cordis.Value) (session.SessionID, bool) {
			if len(args) < 1 {
				return "", false
			}
			target, ok := args[0].(*session.Session)
			if !ok || target == nil {
				return "", false
			}
			return target.ID(), true
		}},
		{session.EventSessionDisposed, func(args []cordis.Value) (session.SessionID, bool) {
			if len(args) < 1 {
				return "", false
			}
			target, ok := args[0].(*session.Session)
			if !ok || target == nil {
				return "", false
			}
			return target.ID(), true
		}},
		{agent.EventStatus, func(args []cordis.Value) (session.SessionID, bool) {
			if len(args) < 1 {
				return "", false
			}
			payload, ok := args[0].(agent.StatusPayload)
			if !ok {
				return "", false
			}
			return payload.Agent.ID(), true
		}},
		{agent.EventCreated, func(args []cordis.Value) (session.SessionID, bool) {
			if len(args) < 1 {
				return "", false
			}
			payload, ok := args[0].(agent.CreatedPayload)
			if !ok {
				return "", false
			}
			return payload.Agent.ID(), true
		}},
		{agent.EventDisposed, func(args []cordis.Value) (session.SessionID, bool) {
			if len(args) < 1 {
				return "", false
			}
			payload, ok := args[0].(agent.DisposedPayload)
			if !ok {
				return "", false
			}
			return payload.Agent.ID(), true
		}},
	}
	for _, registration := range registrations {
		extract := registration.extract
		dispose, err := globalOn(ctx, registration.name, func(args []cordis.Value) {
			if id, ok := extract(args); ok {
				notify(id)
			}
		})
		if err != nil {
			l.dispose()
			return nil, err
		}
		l.disposes = append(l.disposes, dispose)
	}
	if _, err := ctx.EffectLabeled("session-controller.state-listener", func() cordis.Effect {
		return cordis.Effect{func() { l.dispose() }}
	}); err != nil {
		l.dispose()
		return nil, err
	}
	_ = listenerCtx
	return l, nil
}

// currentRevision reads the current listener-local revision.
func (l *StateListener) currentRevision() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.revision
}

// isClosed reports whether the listener stopped observing: the state stream
// ended, which DSH's async generator reports by returning.
func (l *StateListener) isClosed() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closed
}

// isCurrent reports whether a completed read still represents the latest
// invalidation.
func (l *StateListener) isCurrent(revision int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.closed && revision == l.revision
}

// next reads one coalesced state replacement; ok is false once the listener
// closed. refresh, when positive, bounds the wait so a caller can recheck.
func (l *StateListener) next(signal context.Context, refresh time.Duration) (SessionState, bool, error) {
	state, _, ok, err := l.nextVersioned(signal, refresh)
	return state, ok, err
}

// nextVersioned is `next` plus the listener revision the returned state was
// read at, so a caller can tell whether a newer invalidation is still pending.
func (l *StateListener) nextVersioned(signal context.Context, refresh time.Duration) (SessionState, int, bool, error) {
	for {
		revision := l.currentRevision()
		l.mu.Lock()
		closed := l.closed
		l.mu.Unlock()
		if closed {
			return SessionState{}, revision, false, nil
		}
		state, err := l.readState(signal)
		if err != nil {
			if l.isCurrent(revision) {
				return SessionState{}, revision, false, err
			}
			continue
		}
		if !l.isCurrent(revision) {
			continue
		}
		if err := aborted(signal); err != nil {
			return SessionState{}, revision, false, err
		}
		return state, revision, true, nil
	}
}

// waitChanged blocks until the listener's revision changes or timeout elapses;
// it reports whether a change happened.
// `after` is the revision the caller already observed: a change that landed
// before this call reports immediately, so no invalidation is lost between a
// read and the wait that follows it.
func (l *StateListener) waitChanged(signal context.Context, refresh time.Duration, after int) bool {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return false
	}
	if l.revision != after {
		l.mu.Unlock()
		return true
	}
	startRevision := l.revision
	waiter := make(chan struct{})
	l.waiters = append(l.waiters, waiter)
	l.mu.Unlock()
	var timer <-chan time.Time
	if refresh > 0 {
		ticker := time.NewTimer(refresh)
		defer ticker.Stop()
		timer = ticker.C
	}
	select {
	case <-waiter:
		return true
	case <-timer:
		l.mu.Lock()
		changed := l.revision != startRevision
		l.mu.Unlock()
		if !changed {
			l.mu.Lock()
			l.revision++
			l.mu.Unlock()
		}
		return true
	case <-signal.Done():
		return false
	}
}

// dispose closes the listener once.
func (l *StateListener) dispose() {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	l.closed = true
	waiters := l.waiters
	l.waiters = nil
	disposes := l.disposes
	l.disposes = nil
	l.mu.Unlock()
	for _, waiter := range waiters {
		close(waiter)
	}
	for i := len(disposes) - 1; i >= 0; i-- {
		disposes[i]()
	}
	if l.cancel != nil {
		l.cancel()
	}
}
