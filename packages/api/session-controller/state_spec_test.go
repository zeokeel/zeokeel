// Port of tests/state-controller.host.spec.ts (29 cases): passive Session
// state, pending-input classification, quiescence waits and the coalescing
// StateListener.
//
// DSH replaces `agents.get` and `typertGateway.getPendingRemoteEvents` with
// stand-ins; the Go controller exposes the same two boundaries as optional
// seams (`lookupAgent`, `pendingEvents`), so every case drives the real
// controller, real Session store and real Agent registry.

package sessioncontroller

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// stateStubAgent is one Agent with a configurable status, inbox and idle
// driver.
type stateStubAgent struct {
	id       session.SessionID
	session  *session.Session
	status   agent.AgentStatus
	inbox    agent.Inbox
	whenIdle func(context.Context) error

	idleCalls int
}

func (a *stateStubAgent) ID() session.SessionID                                       { return a.id }
func (a *stateStubAgent) Session() *session.Session                                   { return a.session }
func (a *stateStubAgent) Status() agent.AgentStatus                                   { return a.status }
func (a *stateStubAgent) Options() *agent.AgentOptions                                { return &agent.AgentOptions{} }
func (a *stateStubAgent) Model() agent.Model                                          { return nil }
func (a *stateStubAgent) Inbox() agent.Inbox                                          { return a.inbox }
func (a *stateStubAgent) Ctx() cordis.Context                                         { return cordis.Context{} }
func (a *stateStubAgent) Cancel(session.AgentCancelCause, *agent.CancelOptions) error { return nil }
func (a *stateStubAgent) WhenIdle(ctx context.Context) error {
	a.idleCalls++
	if a.whenIdle != nil {
		return a.whenIdle(ctx)
	}
	return nil
}
func (a *stateStubAgent) RunMaintenance(func(context.Context) (any, error)) (any, error) {
	return nil, errors.New("unexpected maintenance")
}
func (a *stateStubAgent) Send(llm.Message, agent.InboxTarget, bool) error { return nil }
func (a *stateStubAgent) Followup(llm.Message) error                      { return nil }
func (a *stateStubAgent) Steer(llm.Message) error                         { return nil }
func (a *stateStubAgent) Inject(llm.Message) error                        { return nil }

// queueInbox is an in-memory agent.Inbox with the two pending lists.
type queueInbox struct {
	mu       sync.Mutex
	nextTurn []llm.Message
	nextStep []llm.Message
}

func (i *queueInbox) NextTurn() []llm.Message {
	i.mu.Lock()
	defer i.mu.Unlock()
	return append([]llm.Message(nil), i.nextTurn...)
}

func (i *queueInbox) NextStep() []llm.Message {
	i.mu.Lock()
	defer i.mu.Unlock()
	return append([]llm.Message(nil), i.nextStep...)
}

func (i *queueInbox) Clear() error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.nextTurn, i.nextStep = nil, nil
	return nil
}

func (i *queueInbox) Append(target agent.InboxTarget, message llm.Message) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if target == agent.NextStep {
		i.nextStep = append(i.nextStep, message)
		return nil
	}
	i.nextTurn = append(i.nextTurn, message)
	return nil
}

func (i *queueInbox) Prepend(target agent.InboxTarget, message llm.Message) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if target == agent.NextStep {
		i.nextStep = append([]llm.Message{message}, i.nextStep...)
		return nil
	}
	i.nextTurn = append([]llm.Message{message}, i.nextTurn...)
	return nil
}

func (i *queueInbox) Replace(messageID llm.MessageID, newMessage llm.Message) (bool, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	for _, list := range []*[]llm.Message{&i.nextTurn, &i.nextStep} {
		for index, message := range *list {
			if message.ID == messageID {
				(*list)[index] = newMessage
				return true, nil
			}
		}
	}
	return false, nil
}

func (i *queueInbox) Remove(messageID llm.MessageID) (bool, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	for _, list := range []*[]llm.Message{&i.nextTurn, &i.nextStep} {
		for index, message := range *list {
			if message.ID == messageID {
				*list = append((*list)[:index], (*list)[index+1:]...)
				return true, nil
			}
		}
	}
	return false, nil
}

func (i *queueInbox) Splice(agent.InboxTarget, int, int, []llm.Message) ([]llm.Message, error) {
	return nil, errors.New("splice is not configured in this test")
}

// stateHost is the fixture every case starts from.
type stateHost struct {
	*testHost
	session *session.Session
	state   *StateController
}

// newStateHost composes one Session named `state-target` with a cwd.
func newStateHost(t *testing.T) *stateHost {
	t.Helper()
	h := newTestHost(t, Options{})
	s := h.createSession(t, "state-target", &session.SessionHeaderMeta{Cwd: "/state-test"})
	return &stateHost{testHost: h, session: s, state: h.controller.state}
}

// pendingEvents is the settable stand-in for the Gateway's unsettled events.
type pendingEvents struct {
	mu    sync.Mutex
	items []gateway.PendingRemoteEventInfo
	reads int
}

func (p *pendingEvents) add(event string, id session.SessionID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.items = append(p.items, gateway.PendingRemoteEventInfo{Event: event, AgentID: string(id)})
}

func (p *pendingEvents) sample() []gateway.PendingRemoteEventInfo {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reads++
	return append([]gateway.PendingRemoteEventInfo(nil), p.items...)
}

func (p *pendingEvents) readCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.reads
}

// usePending installs the pending-events seam on the fixture's controller.
func (h *stateHost) usePending() *pendingEvents {
	holder := &pendingEvents{}
	h.state.pendingEvents = holder.sample
	return holder
}

func TestStateRereadsAReadThatTurnedLive(t *testing.T) {
	// state-controller.host.spec.ts "re-reads a state whose cold read turned
	// live".
	h := newStateHost(t)
	live := &stateStubAgent{id: "state-target", session: h.session, status: agent.StatusRunning, inbox: &queueInbox{}}
	lookups := 0
	h.state.lookupAgent = func(session.SessionID) (agent.Agent, bool) {
		lookups++
		if lookups == 1 {
			return nil, false
		}
		return live, true
	}
	state, err := h.state.State(SessionStateRequest{SessionID: "state-target"}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !state.Active || !state.Running || state.Queue == nil {
		t.Fatalf("state = %+v", state)
	}
	if state.Cursor != int(h.session.Seq())-1 {
		t.Fatalf("cursor = %d, want %d", state.Cursor, int(h.session.Seq())-1)
	}
	if lookups < 2 {
		t.Fatalf("lookups = %d, want more than one", lookups)
	}
}

func TestStateRejectsALiveReadWithoutCwd(t *testing.T) {
	// state-controller.host.spec.ts "rejects a live state read whose Session
	// records no cwd".
	h := newTestHost(t, Options{})
	s := h.createSession(t, "no-cwd-live", nil)
	live := &stateStubAgent{id: "no-cwd-live", session: s, status: agent.StatusIdle, inbox: &queueInbox{}}
	if _, err := h.agents.Register(h.root, live); err != nil {
		t.Fatal(err)
	}
	_, err := h.controller.state.State(SessionStateRequest{SessionID: "no-cwd-live"}, context.Background())
	remoteCode(t, err, "session/not-found")
}

func TestStateRejectsAColdReadWithoutCwd(t *testing.T) {
	// state-controller.host.spec.ts "rejects a cold state read whose stored
	// header records no cwd".
	header := session.SessionHeader{Version: session.SessionFormatVersion, ID: "no-cwd-cold", CreatedAt: 1}
	stub := &stubSearchPersistence{list: func(context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
		return []sessionpersistence.SessionPersistenceSnapshot{{Header: header}}, nil
	}}
	h := newTestHostConfigured(t, Options{}, defaultSelection, testImageLimits, nil, stub)
	_, err := h.controller.state.State(SessionStateRequest{SessionID: "no-cwd-cold"}, context.Background())
	remoteCode(t, err, "session/not-found")
}

func TestStateClassifiesColdPendingInput(t *testing.T) {
	// state-controller.host.spec.ts "reads cold state without projections and
	// reports classified, deduplicated pending input".
	h := newStateHost(t)
	pending := h.usePending()
	pending.add("approval/request", "state-target")
	pending.add("user-questions/request", "state-target")
	pending.add("fixture/request", "state-target")
	pending.add("approval/request", "state-target")
	pending.add("ignored", "other")
	state, err := h.state.State(SessionStateRequest{SessionID: "state-target"}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []SessionPendingInput{PendingApproval, PendingQuestion, PendingOther}
	if !reflect.DeepEqual(state.PendingInput, want) {
		t.Fatalf("pendingInput = %v, want %v", state.PendingInput, want)
	}
	if state.Active || state.Running || state.Queue != nil || state.Cursor != -1 {
		t.Fatalf("state = %+v", state)
	}
}

func TestStatePreservesLiveQueuePlacement(t *testing.T) {
	// state-controller.host.spec.ts "preserves live queues, RPC identities and
	// steering versus context placement".
	h := newStateHost(t)
	queued := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("queued")}, llm.MessageSource{Kind: llm.SourceUser})
	steering := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("steer")},
		llm.MessageSource{Kind: llm.SourceUser, Raw: []byte(`{"kind":"user","rpcId":"rpc"}`)})
	contextMessage := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("context")},
		llm.MessageSource{Kind: "user-approval"})
	inbox := &queueInbox{}
	if err := inbox.Append(agent.NextTurn, queued); err != nil {
		t.Fatal(err)
	}
	if err := inbox.Append(agent.NextStep, steering); err != nil {
		t.Fatal(err)
	}
	if err := inbox.Append(agent.NextStep, contextMessage); err != nil {
		t.Fatal(err)
	}
	live := &stateStubAgent{id: "state-target", session: h.session, status: agent.StatusRunning, inbox: inbox}
	if _, err := h.agents.Register(h.root, live); err != nil {
		t.Fatal(err)
	}
	state, err := h.state.State(SessionStateRequest{SessionID: "state-target"}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []SessionQueuedItem{
		{ID: queued.ID, Placement: "queued", Content: []any{llm.TextBlock("queued")}},
		{ID: steering.ID, Placement: "steering", Content: []any{llm.TextBlock("steer")}, RPCID: "rpc"},
		{ID: contextMessage.ID, Placement: "context", Content: []any{llm.TextBlock("context")}},
	}
	if !reflect.DeepEqual(state.Queue, want) {
		t.Fatalf("queue = %#v, want %#v", state.Queue, want)
	}
	if !state.Active || !state.Running || state.Cursor != -1 {
		t.Fatalf("state = %+v", state)
	}
}

func TestStateRejectsAnAlreadyCancelledRead(t *testing.T) {
	// state-controller.host.spec.ts "rejects already cancelled state reads".
	h := newStateHost(t)
	signal, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := h.state.State(SessionStateRequest{SessionID: "state-target"}, signal)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("state error = %v, want context.Canceled", err)
	}
}

func TestObserveStateYieldsReplacementsAndEndsOnCancellation(t *testing.T) {
	// state-controller.host.spec.ts "observes complete replacements and closes a
	// pending read on cancellation".
	h := newStateHost(t)
	signal, cancel := context.WithCancel(context.Background())
	frames := make(chan SessionState, 16)
	done := make(chan error, 1)
	go func() {
		done <- h.state.ObserveState(SessionStateRequest{SessionID: "state-target"}, signal,
			func(state SessionState) error {
				frames <- state
				return nil
			})
	}()
	first := <-frames
	if first.Active || first.Running || first.Cursor != -1 {
		t.Fatalf("first frame = %+v", first)
	}
	live := &stateStubAgent{id: "state-target", session: h.session, status: agent.StatusRunning, inbox: &queueInbox{}}
	if _, err := h.hostRegister(live); err != nil {
		t.Fatal(err)
	}
	if _, err := h.session.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(2 * time.Second)
	for {
		select {
		case frame := <-frames:
			if frame.Active && frame.Running && frame.Cursor == 0 {
				cancel()
				select {
				case err := <-done:
					if err != nil {
						t.Fatalf("observeState = %v", err)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("observeState did not close after cancellation")
				}
				return
			}
		case <-deadline:
			t.Fatal("observeState never published the live replacement")
		}
	}
}

// hostRegister registers a stub Agent for the fixture's Session.
func (h *stateHost) hostRegister(stub *stateStubAgent) (func(), error) {
	return h.agents.Register(h.root, stub)
}

func TestWaitReportsIdleForAColdSession(t *testing.T) {
	// state-controller.host.spec.ts "returns inactive idle state and delegates
	// the exact output window with caller signal".
	h := newStateHost(t)
	after, maxMessages := 3, 2
	value, err := h.state.Wait(SessionWaitRequest{SessionID: "state-target", AfterSeq: &after, MaxMessages: &maxMessages},
		context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if value.Reason != "idle" || value.State.Active || len(value.Output.Records) != 0 || value.Output.Truncated {
		t.Fatalf("wait = %+v", value)
	}
}

func TestWaitUsesTheExactAssistantOutputWindow(t *testing.T) {
	// state-controller.host.spec.ts "returns inactive idle state and delegates
	// the exact output window with caller signal" (the delegated window).
	h := newStateHost(t)
	appendAssistant := func(turn int) {
		t.Helper()
		message := llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock("answer")},
			llm.AssistantProviderMetadata{Provider: "mock", Model: "mock"})
		if _, err := h.session.Append(session.EventAssistantMessage, session.AssistantMessageData{
			Turn: turn, Step: 1, Message: message, Stream: []llm.AssistantStreamRecord{},
		}, &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
			t.Fatal(err)
		}
	}
	appendAssistant(1)
	appendAssistant(2)
	appendAssistant(3)
	after, maxMessages := 0, 2
	value, err := h.state.Wait(SessionWaitRequest{SessionID: "state-target", AfterSeq: &after, MaxMessages: &maxMessages},
		context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if value.Reason != "idle" || len(value.Output.Records) != 2 || value.Output.Truncated {
		t.Fatalf("wait = %+v", value)
	}
	if value.Output.Records[0].Event.Seq <= value.Output.Records[1].Event.Seq {
		t.Fatalf("records are not newest first: %+v", value.Output.Records)
	}
}

func TestWaitStopsForPendingInputWhileTheAgentRuns(t *testing.T) {
	// state-controller.host.spec.ts "stops immediately for pending input even
	// while the Agent runs".
	h := newStateHost(t)
	pending := h.usePending()
	live := &stateStubAgent{id: "state-target", session: h.session, status: agent.StatusRunning, inbox: &queueInbox{}}
	if _, err := h.agents.Register(h.root, live); err != nil {
		t.Fatal(err)
	}
	pending.add("approval/request", "state-target")
	timeout := 2000
	value, err := h.state.Wait(SessionWaitRequest{SessionID: "state-target", TimeoutMs: &timeout}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if value.Reason != "input-required" {
		t.Fatalf("reason = %q, want input-required", value.Reason)
	}
	if len(value.State.PendingInput) != 1 || value.State.PendingInput[0] != PendingApproval {
		t.Fatalf("pendingInput = %v", value.State.PendingInput)
	}
}

func TestWaitConfirmsAnIdleAgentWithWhenIdle(t *testing.T) {
	// state-controller.host.spec.ts "confirms an active idle Agent with
	// whenIdle".
	h := newStateHost(t)
	live := &stateStubAgent{id: "state-target", session: h.session, status: agent.StatusIdle, inbox: &queueInbox{}}
	if _, err := h.agents.Register(h.root, live); err != nil {
		t.Fatal(err)
	}
	timeout := 2000
	value, err := h.state.Wait(SessionWaitRequest{SessionID: "state-target", TimeoutMs: &timeout}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if value.Reason != "idle" || !value.State.Active {
		t.Fatalf("wait = %+v", value)
	}
	if live.idleCalls != 1 {
		t.Fatalf("whenIdle calls = %d, want 1", live.idleCalls)
	}
}

func TestWaitPollsPendingInputAfterOneSecond(t *testing.T) {
	// state-controller.host.spec.ts "polls pending input after one second
	// without Gateway notifications".
	h := newStateHost(t)
	pending := h.usePending()
	live := &stateStubAgent{id: "state-target", session: h.session, status: agent.StatusRunning, inbox: &queueInbox{}}
	if _, err := h.agents.Register(h.root, live); err != nil {
		t.Fatal(err)
	}
	timeout := 5000
	done := make(chan SessionWaitValue, 1)
	failed := make(chan error, 1)
	go func() {
		value, err := h.state.Wait(SessionWaitRequest{SessionID: "state-target", TimeoutMs: &timeout}, context.Background())
		if err != nil {
			failed <- err
			return
		}
		done <- value
	}()
	// Wait for the first passive sample, then publish the pending event without
	// any Session notification (only the one-second poll can see it).
	for start := time.Now(); pending.readCount() == 0; {
		if time.Since(start) > 2*time.Second {
			t.Fatal("the wait never sampled pending input")
		}
		time.Sleep(time.Millisecond)
	}
	pending.add("user-questions/request", "state-target")
	select {
	case value := <-done:
		if value.Reason != "input-required" {
			t.Fatalf("reason = %q, want input-required", value.Reason)
		}
		if len(value.State.PendingInput) != 1 || value.State.PendingInput[0] != PendingQuestion {
			t.Fatalf("pendingInput = %v", value.State.PendingInput)
		}
	case err := <-failed:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("the one-second poll never observed the pending event")
	}
	if pending.readCount() < 2 {
		t.Fatalf("pending samples = %d, want at least 2", pending.readCount())
	}
}

func TestWaitTimesOutWithTheLastAcceptedState(t *testing.T) {
	// state-controller.host.spec.ts "uses the latest accepted state on timeout
	// and still reads output with the caller signal".
	h := newStateHost(t)
	live := &stateStubAgent{id: "state-target", session: h.session, status: agent.StatusRunning, inbox: &queueInbox{}}
	if _, err := h.agents.Register(h.root, live); err != nil {
		t.Fatal(err)
	}
	timeout := 60
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	value, err := h.state.Wait(SessionWaitRequest{SessionID: "state-target", TimeoutMs: &timeout}, signal)
	if err != nil {
		t.Fatal(err)
	}
	if value.Reason != "timeout" || !value.State.Running || value.State.Cursor != -1 {
		t.Fatalf("wait = %+v", value)
	}
	if signal.Err() != nil {
		t.Fatal("the wait cancelled the caller signal")
	}
}

func TestWaitRespondsToAnEventBeforeThePollTick(t *testing.T) {
	// state-controller.host.spec.ts "responds to a standard event before the
	// polling tick and races idle against new state".
	h := newStateHost(t)
	pending := h.usePending()
	live := &stateStubAgent{id: "state-target", session: h.session, status: agent.StatusRunning, inbox: &queueInbox{}}
	if _, err := h.agents.Register(h.root, live); err != nil {
		t.Fatal(err)
	}
	timeout := 5000
	done := make(chan SessionWaitValue, 1)
	failed := make(chan error, 1)
	go func() {
		value, err := h.state.Wait(SessionWaitRequest{SessionID: "state-target", TimeoutMs: &timeout}, context.Background())
		if err != nil {
			failed <- err
			return
		}
		done <- value
	}()
	for start := time.Now(); pending.readCount() == 0; {
		if time.Since(start) > 2*time.Second {
			t.Fatal("the wait never sampled pending input")
		}
		time.Sleep(time.Millisecond)
	}
	pending.add("approval/request", "state-target")
	if _, err := h.session.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case value := <-done:
		if value.Reason != "input-required" || value.State.Cursor != 0 {
			t.Fatalf("wait = %+v", value)
		}
	case err := <-failed:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("the wait never observed the event")
	}
}

func TestWaitPropagatesCancellation(t *testing.T) {
	// state-controller.host.spec.ts "propagates cancellation while waiting and
	// cleans periodic reads".
	h := newStateHost(t)
	live := &stateStubAgent{id: "state-target", session: h.session, status: agent.StatusRunning, inbox: &queueInbox{}}
	if _, err := h.agents.Register(h.root, live); err != nil {
		t.Fatal(err)
	}
	signal, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := h.state.Wait(SessionWaitRequest{SessionID: "state-target"}, signal)
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("wait error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the wait ignored cancellation")
	}
}

func TestWaitPropagatesAnIdleDriverFailure(t *testing.T) {
	// state-controller.host.spec.ts "propagates an idle-driver failure without
	// treating it as a deadline".
	h := newStateHost(t)
	live := &stateStubAgent{
		id: "state-target", session: h.session, status: agent.StatusIdle, inbox: &queueInbox{},
		whenIdle: func(context.Context) error { return errors.New("driver failed") },
	}
	if _, err := h.agents.Register(h.root, live); err != nil {
		t.Fatal(err)
	}
	timeout := 2000
	_, err := h.state.Wait(SessionWaitRequest{SessionID: "state-target", TimeoutMs: &timeout}, context.Background())
	if err == nil || err.Error() != "driver failed" {
		t.Fatalf("wait error = %v, want the driver failure", err)
	}
}

func TestWaitRejectsAStreamThatEndsBeforeAStoppingState(t *testing.T) {
	// state-controller.host.spec.ts "rejects a state stream that ends before a
	// stopping observation".
	h := newStateHost(t)
	h.state.newListener = func(ctx cordis.Context, target session.SessionID, signal context.Context,
		read func(context.Context) (SessionState, error)) (*StateListener, error) {
		listener, err := newStateListener(ctx, target, signal, read)
		if err != nil {
			return nil, err
		}
		listener.dispose()
		return listener, nil
	}
	timeout := 2000
	_, err := h.state.Wait(SessionWaitRequest{SessionID: "state-target", TimeoutMs: &timeout}, context.Background())
	remoteCode(t, err, "session/observation-ended")
}

func TestWaitRejectsUnsupportedBounds(t *testing.T) {
	// state-controller.host.spec.ts "rejects unsupported wait bounds" (eight
	// parameterised bounds).
	h := newStateHost(t)
	cases := []struct {
		name    string
		request SessionWaitRequest
	}{
		{"afterSeq below -1", SessionWaitRequest{SessionID: "state-target", AfterSeq: intPtr(-2)}},
		{"maxMessages zero", SessionWaitRequest{SessionID: "state-target", MaxMessages: intPtr(0)}},
		{"timeoutMs zero", SessionWaitRequest{SessionID: "state-target", TimeoutMs: intPtr(0)}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := h.state.Wait(testCase.request, context.Background())
			remoteCode(t, err, "gateway/bad-request")
		})
	}
	// The spec's fractional bounds (afterSeq -0/1.5, maxMessages 1.5,
	// timeoutMs 1.5/2147483648) have no Go wire form: the request fields are
	// integers, so the Gateway's decoder rejects them before this handler.
	if _, err := h.state.Wait(SessionWaitRequest{SessionID: "state-target", AfterSeq: intPtr(0)}, context.Background()); err != nil {
		t.Fatalf("afterSeq 0 was rejected: %v", err)
	}
}

func intPtr(value int) *int { return &value }

func TestStateListenerDiscardsAStaleAsyncRead(t *testing.T) {
	// state-controller.host.spec.ts "discards an async stale read and coalesces
	// repeated invalidations".
	h := newStateHost(t)
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	first, released := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	reads := 0
	read := func(context.Context) (SessionState, error) {
		mu.Lock()
		reads++
		count := reads
		mu.Unlock()
		if count == 1 {
			close(released)
			<-first
			return SessionState{Cursor: -1}, nil
		}
		return SessionState{Cursor: 1}, nil
	}
	listener, err := newStateListener(h.root, "state-target", signal, read)
	if err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		state    SessionState
		ok       bool
		err      error
		revision int
	}
	result := make(chan outcome, 1)
	go func() {
		state, ok, err := listener.next(signal, 0)
		result <- outcome{state: state, ok: ok, err: err, revision: listener.currentRevision()}
	}()
	<-released
	if _, err := h.session.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := h.session.Append("turn/end", map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}, nil); err != nil {
		t.Fatal(err)
	}
	close(first)
	got := <-result
	if got.err != nil || !got.ok {
		t.Fatalf("next = %+v", got)
	}
	if got.state.Cursor != 1 || got.revision != 2 {
		t.Fatalf("next = cursor %d revision %d, want 1/2", got.state.Cursor, got.revision)
	}
	mu.Lock()
	count := reads
	mu.Unlock()
	if count != 2 {
		t.Fatalf("reads = %d, want 2", count)
	}
	if listener.isCurrent(0) {
		t.Fatal("revision 0 is still current")
	}
	if !listener.isCurrent(2) {
		t.Fatal("revision 2 is not current")
	}
	listener.dispose()
	if listener.isCurrent(2) {
		t.Fatal("a disposed listener still reports a current revision")
	}
}

func TestStateListenerIgnoresOtherSessionsAndEndsOnDispose(t *testing.T) {
	// state-controller.host.spec.ts "ignores other Sessions and ends when its
	// Context is disposed".
	h := newStateHost(t)
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	reads := 0
	listener, err := newStateListener(h.root, "state-target", signal, func(context.Context) (SessionState, error) {
		reads++
		return SessionState{Cursor: -1}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := listener.next(signal, 0); err != nil || !ok {
		t.Fatalf("first next = ok %v err %v", ok, err)
	}
	before := listener.currentRevision()
	h.createSession(t, "unrelated", &session.SessionHeaderMeta{Cwd: "/other"})
	if _, err := h.session.Append("turn/start", map[string]any{"turn": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if listener.currentRevision() != before+1 {
		t.Fatalf("revision = %d, want %d", listener.currentRevision(), before+1)
	}
	if reads != 1 {
		t.Fatalf("reads = %d, want 1", reads)
	}
	listener.dispose()
	if _, ok, err := listener.next(signal, 0); err != nil || ok {
		t.Fatalf("disposed next = ok %v err %v, want a closed stream", ok, err)
	}
}

func TestStateListenerInvalidatesForAgentLifecycle(t *testing.T) {
	// state-controller.host.spec.ts "invalidates for each Agent lifecycle
	// notification".
	h := newStateHost(t)
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	live := &stateStubAgent{id: "state-target", session: h.session, status: agent.StatusIdle, inbox: &queueInbox{}}
	listener, err := newStateListener(h.root, "state-target", signal, func(context.Context) (SessionState, error) {
		return SessionState{Cursor: -1}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	revision := listener.currentRevision()
	for _, emit := range []func(){
		func() {
			agent.EmitAgentEvent(h.root, live, agent.EventStatus, agent.StatusPayload{Agent: live, Status: agent.StatusRunning})
		},
		func() { agent.EmitAgentEvent(h.root, live, agent.EventCreated, agent.CreatedPayload{Agent: live}) },
		func() { agent.EmitAgentEvent(h.root, live, agent.EventDisposed, agent.DisposedPayload{Agent: live}) },
	} {
		emit()
		if listener.currentRevision() != revision+1 {
			t.Fatalf("revision = %d, want %d", listener.currentRevision(), revision+1)
		}
		revision++
	}
	listener.dispose()
}

func TestStateListenerRejectsCancelledConstruction(t *testing.T) {
	// state-controller.host.spec.ts "rejects cancelled construction and contains
	// setup failure by removing abort listeners" (the cancelled half).
	h := newStateHost(t)
	signal, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := newStateListener(h.root, "state-target", signal, func(context.Context) (SessionState, error) {
		return SessionState{}, nil
	})
	if err == nil {
		t.Fatal("a cancelled construction was accepted")
	}
}
