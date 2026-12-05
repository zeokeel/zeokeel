// Port of the remaining cases of tests/state-controller.host.spec.ts (the
// first twenty-three are in state_spec_test.go):
//
//	"propagates a structured read failure raised before the deadline"
//	"keeps a structured read failure raised after the deadline"
//	"reports timeout when its first cold read never yields a state"
//	"settles an already-armed failed read when the preceding observation stops
//	 the wait"
//	"ignores a yielded state invalidated before wait accepts it"
//	"times out with the last accepted state, not a later invalidated sample"
//	"retries active state when its owner is missing-agent"
//	"retries active state when its owner is different-session"
//	"rechecks revision after the idle promise settles"
//	"rechecks agent after the idle promise settles"
//	"rechecks session after the idle promise settles"
//	(not ported: the setup-failure half of "rejects cancelled construction and
//	 contains setup failure by removing abort listeners" — DSH injects the
//	 failure through `ctx.on`; the port's subscriptions are effect-owned, so
//	 there is no seam that fails one registration)
//
// Seams: DSH replaces `StateListener.prototype.observeStates`/`isCurrent` and
// drives the wait through the generator's yields. The Go wait reads on demand,
// so a scripted `StateController.newListener` supplies the same samples and
// `StateController.isCurrent` (nil = the listener) supplies the currency
// verdicts.

package sessioncontroller

import (
	"context"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
)

// stateStep is one scripted read.
type stateStep func(context.Context) (SessionState, error)

// stateScript serves one read per step and then blocks until the read's
// deadline, reporting its cancellation: the "first cold read never yields a
// state" shape.
type stateScript struct {
	mu    sync.Mutex
	calls int
	steps []stateStep
}

func (s *stateScript) read(ctx context.Context) (SessionState, error) {
	s.mu.Lock()
	index := s.calls
	s.calls++
	s.mu.Unlock()
	if index < len(s.steps) {
		return s.steps[index](ctx)
	}
	<-ctx.Done()
	return SessionState{}, ctx.Err()
}

// callCount reports how many reads the wait performed.
func (s *stateScript) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// scriptReads scripts the fixture's listener with the given reads and returns
// the listener the wait will drive.
func (h *stateHost) scriptReads(script *stateScript) *StateListener {
	listener := &StateListener{}
	h.state.newListener = func(cordis.Context, session.SessionID, context.Context,
		func(context.Context) (SessionState, error)) (*StateListener, error) {
		return listener, nil
	}
	h.state.readSample = func(signal context.Context, _ session.SessionID, _ bool) (SessionState, error) {
		return script.read(signal)
	}
	return listener
}

// stateOf builds one state sample.
func stateOf(cursor int, active, running bool) SessionState {
	return SessionState{Cursor: cursor, Active: active, Running: running, Queue: []SessionQueuedItem{}}
}

// waitError runs one wait in the background and returns its result.
type waitResult struct {
	value SessionWaitValue
	err   error
	done  chan struct{}
}

// startWait runs one wait on its own goroutine.
func startWait(h *stateHost, request SessionWaitRequest) *waitResult {
	result := &waitResult{done: make(chan struct{})}
	go func() {
		defer close(result.done)
		result.value, result.err = h.state.Wait(request, context.Background())
	}()
	return result
}

// await returns the wait's outcome, failing on timeout.
func (r *waitResult) await(t *testing.T) (SessionWaitValue, error) {
	t.Helper()
	select {
	case <-r.done:
		return r.value, r.err
	case <-time.After(5 * time.Second):
		t.Fatal("the wait never finished")
		return SessionWaitValue{}, nil
	}
}

// TestWaitKeepsAReadFailureRaisedBeforeTheDeadline ports "propagates a
// structured read failure raised before the deadline".
func TestWaitKeepsAReadFailureRaisedBeforeTheDeadline(t *testing.T) {
	h := newStateHost(t)
	release := make(chan struct{})
	script := &stateScript{steps: []stateStep{func(context.Context) (SessionState, error) {
		<-release
		return SessionState{}, gateway.NewRemoteError("gateway/internal", "persistent read failed", map[string]any{})
	}}}
	h.scriptReads(script)
	timeout := 5000
	result := startWait(h, SessionWaitRequest{SessionID: "state-target", TimeoutMs: &timeout})
	close(release)
	_, err := result.await(t)
	if failure := gateway.RemoteErrorOf(err); failure == nil || failure.Code != "gateway/internal" {
		t.Fatalf("wait error = %v, want gateway/internal", err)
	}
}

// TestWaitKeepsAReadFailureRaisedAfterTheDeadline ports "keeps a structured read
// failure raised after the deadline": only the deadline's own cancellation is a
// timeout.
func TestWaitKeepsAReadFailureRaisedAfterTheDeadline(t *testing.T) {
	h := newStateHost(t)
	release := make(chan struct{})
	script := &stateScript{steps: []stateStep{func(context.Context) (SessionState, error) {
		<-release
		return SessionState{}, gateway.NewRemoteError("gateway/internal", "persistent read failed", map[string]any{})
	}}}
	h.scriptReads(script)
	timeout := 20
	result := startWait(h, SessionWaitRequest{SessionID: "state-target", TimeoutMs: &timeout})
	time.Sleep(60 * time.Millisecond)
	close(release)
	_, err := result.await(t)
	if failure := gateway.RemoteErrorOf(err); failure == nil || failure.Code != "gateway/internal" {
		t.Fatalf("wait error = %v, want gateway/internal", err)
	}
}

// TestWaitReportsTimeoutWithoutAnyState ports "reports timeout when its first
// cold read never yields a state".
func TestWaitReportsTimeoutWithoutAnyState(t *testing.T) {
	h := newStateHost(t)
	script := &stateScript{}
	h.scriptReads(script)
	timeout := 20
	_, err := h.state.Wait(SessionWaitRequest{SessionID: "state-target", TimeoutMs: &timeout}, context.Background())
	if failure := gateway.RemoteErrorOf(err); failure == nil || failure.Code != "session/wait-timeout" {
		t.Fatalf("wait error = %v, want session/wait-timeout", err)
	}
}

// TestWaitSettlesOnTheStateBeforeAFailedRead ports "settles an already-armed
// failed read when the preceding observation stops the wait": the stopping state
// settles the wait, so the failure prepared for the next read never surfaces.
func TestWaitSettlesOnTheStateBeforeAFailedRead(t *testing.T) {
	h := newStateHost(t)
	script := &stateScript{steps: []stateStep{
		func(context.Context) (SessionState, error) { return stateOf(-1, false, false), nil },
		func(context.Context) (SessionState, error) { return SessionState{}, errString("next read failed") },
	}}
	h.scriptReads(script)
	value, err := h.state.Wait(SessionWaitRequest{SessionID: "state-target"}, context.Background())
	if err != nil {
		t.Fatalf("wait error = %v", err)
	}
	if value.Reason != "idle" {
		t.Fatalf("reason = %q, want idle", value.Reason)
	}
}

// TestWaitIgnoresAStateInvalidatedBeforeAcceptance ports "ignores a yielded
// state invalidated before wait accepts it": the invalidated sample never drives
// the wait, and the next current sample settles it.
func TestWaitIgnoresAStateInvalidatedBeforeAcceptance(t *testing.T) {
	h := newStateHost(t)
	script := &stateScript{steps: []stateStep{
		func(context.Context) (SessionState, error) { return stateOf(3, true, true), nil },
		func(context.Context) (SessionState, error) { return stateOf(-1, false, false), nil },
	}}
	h.scriptReads(script)
	checks := 0
	h.state.isCurrent = func(*StateListener, int) bool {
		checks++
		return checks > 1
	}
	value, err := h.state.Wait(SessionWaitRequest{SessionID: "state-target"}, context.Background())
	if err != nil {
		t.Fatalf("wait error = %v", err)
	}
	if value.Reason != "idle" || value.State.Active || value.State.Cursor != -1 {
		t.Fatalf("value = %+v, want the second (current) sample", value)
	}
}

// TestWaitTimesOutWithTheLastAcceptedState ports "times out with the last
// accepted state, not a later invalidated sample".
func TestWaitTimesOutWithTheAcceptedSampleNotALaterInvalidatedOne(t *testing.T) {
	h := newStateHost(t)
	script := &stateScript{steps: []stateStep{
		func(context.Context) (SessionState, error) { return stateOf(-1, true, true), nil },
		func(context.Context) (SessionState, error) { return stateOf(7, true, true), nil },
	}}
	h.scriptReads(script)
	checks := 0
	h.state.isCurrent = func(*StateListener, int) bool {
		checks++
		return checks == 1
	}
	timeout := 30
	value, err := h.state.Wait(SessionWaitRequest{SessionID: "state-target", TimeoutMs: &timeout}, context.Background())
	if err != nil {
		t.Fatalf("wait error = %v", err)
	}
	if value.Reason != "timeout" {
		t.Fatalf("reason = %q, want timeout", value.Reason)
	}
	if value.State.Cursor != -1 || !value.State.Running {
		t.Fatalf("state = %+v, want the accepted sample", value.State)
	}
}

// TestWaitRetriesActiveStateWhenItsOwnerIsMissing ports "retries active state
// when its owner is missing-agent": the accepted active sample is retried after
// an invalidation, and the Agent is never asked to become idle.
func TestWaitRetriesActiveStateWhenItsOwnerIsMissing(t *testing.T) {
	h := newStateHost(t)
	script := &stateScript{steps: []stateStep{
		func(context.Context) (SessionState, error) { return stateOf(-1, true, false), nil },
		func(context.Context) (SessionState, error) { return stateOf(-1, false, false), nil },
	}}
	_ = h.scriptReads(script)
	checks := 0
	h.state.isCurrent = func(l *StateListener, revision int) bool {
		checks++
		if checks == 1 {
			// The accepted sample is followed by the invalidation that retires it.
			l.revision++
			return true
		}
		return true
	}
	value, err := h.state.Wait(SessionWaitRequest{SessionID: "state-target"}, context.Background())
	if err != nil {
		t.Fatalf("wait error = %v", err)
	}
	if value.Reason != "idle" || value.State.Active {
		t.Fatalf("value = %+v, want the retried idle state", value)
	}
}

// TestWaitRetriesActiveStateWhenItsOwnerIsAnotherSession ports "retries active
// state when its owner is different-session": an Agent attached to another
// Session does not count as this Session's owner, so the wait retries.
func TestWaitRetriesActiveStateWhenItsOwnerIsAnotherSession(t *testing.T) {
	h := newStateHost(t)
	script := &stateScript{steps: []stateStep{
		func(context.Context) (SessionState, error) { return stateOf(-1, true, false), nil },
		func(context.Context) (SessionState, error) { return stateOf(-1, false, false), nil },
	}}
	h.scriptReads(script)
	replacement := h.createSession(t, "replacement", &session.SessionHeaderMeta{Cwd: "/workspace"})
	live := &stateStubAgent{
		id: "state-target", session: replacement, status: agent.StatusIdle, inbox: &queueInbox{},
	}
	// The seam mirrors the registry rule: an Agent whose Session is not this
	// identity is not this Session's owner.
	h.state.lookupAgent = func(id session.SessionID) (agent.Agent, bool) {
		if live.session.ID() != id {
			return nil, false
		}
		return live, true
	}
	checks := 0
	h.state.isCurrent = func(l *StateListener, revision int) bool {
		checks++
		if checks == 1 {
			l.revision++
		}
		return true
	}
	value, err := h.state.Wait(SessionWaitRequest{SessionID: "state-target"}, context.Background())
	if err != nil {
		t.Fatalf("wait error = %v", err)
	}
	if value.Reason != "idle" || value.State.Active {
		t.Fatalf("value = %+v, want the retried idle state", value)
	}
	if live.idleCalls != 0 {
		t.Fatalf("whenIdle calls = %d, want none for another Session's owner", live.idleCalls)
	}
}

// idleRecheckCase drives one "rechecks <x> after the idle promise settles" case.
func idleRecheckCase(t *testing.T, changed string) {
	t.Helper()
	h := newStateHost(t)
	h.createSession(t, "new-session", &session.SessionHeaderMeta{Cwd: "/workspace"})
	script := &stateScript{steps: []stateStep{
		func(context.Context) (SessionState, error) { return stateOf(-1, true, false), nil },
		func(context.Context) (SessionState, error) { return stateOf(-1, false, false), nil },
	}}
	h.scriptReads(script)
	entered := make(chan struct{})
	release := make(chan struct{})
	var enterOnce sync.Once
	live := &stateStubAgent{
		id: "state-target", session: h.session, status: agent.StatusIdle, inbox: &queueInbox{},
		whenIdle: func(context.Context) error {
			enterOnce.Do(func() { close(entered) })
			<-release
			return nil
		},
	}
	// The seam mirrors the registry rule: an Agent whose Session is not this
	// identity is not this Session's owner.
	h.state.lookupAgent = func(id session.SessionID) (agent.Agent, bool) {
		if live.session.ID() != id {
			return nil, false
		}
		return live, true
	}
	listener := h.scriptReads(script)
	_ = listener
	result := startWait(h, SessionWaitRequest{SessionID: "state-target"})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the wait never reached the idle driver")
	}
	switch changed {
	case "revision":
		// The sample the wait accepted is invalidated while it is parked.
		listener.mu.Lock()
		listener.revision++
		listener.mu.Unlock()
	case "agent":
		h.state.lookupAgent = func(session.SessionID) (agent.Agent, bool) { return nil, false }
	case "session":
		replacement, _ := h.sessions.Get("new-session")
		live.session = replacement
	}
	close(release)
	value, err := result.await(t)
	if err != nil {
		t.Fatalf("wait error = %v", err)
	}
	if value.Reason != "idle" || value.State.Active {
		t.Fatalf("value = %+v, want the retried idle state", value)
	}
}

// TestWaitRechecksItsOwnerAfterIdle ports "rechecks revision/agent/session after
// the idle promise settles".
func TestWaitRechecksItsOwnerAfterIdle(t *testing.T) {
	for _, changed := range []string{"revision", "agent", "session"} {
		t.Run(changed, func(t *testing.T) { idleRecheckCase(t, changed) })
	}
}
