// Port of DSH packages/core/agent-loop/tests/resume.spec.ts (the
// session-persistence transaction cases): seed/repair durability, rollback on
// create/resume failures, handle release, ownership, setup publication, and
// cancellation of a pending persistence open.
//
// DSH drives these against the real jsonl backend and spies on
// `sessionPersistence.create/open` and the handle methods; Go mounts the
// controllable backend in fake_persistence_test.go instead and injects the same
// failures through its hooks.

package agentloop

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// resumeEnv is the persistent harness: the real services and loop over the
// controllable backend.
type resumeEnv struct {
	*harness
	t       *testing.T
	backend *fakePersistence
}

func newResumeEnv(t *testing.T, adapter *mockAdapter) *resumeEnv {
	t.Helper()
	if adapter == nil {
		adapter = newMockAdapter()
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	h := mountHarnessServices(t, root, nil)
	if _, err := h.llm.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	backend := newFakePersistence()
	// The backend mounts before the loop so root teardown unwinds the loop
	// first: live agents drain their writers into still-open handles.
	mount(t, root, pluginEntry{fakePersistencePlugin{backend}, nil})
	mount(t, root, pluginEntry{&Plugin{}, map[string]any{
		"agents": []any{}, "maxParallelToolCalls": float64(DefaultMaxParallelToolCalls),
	}})
	h.loop, _ = cordis.Get(root, Key)
	if h.loop == nil {
		t.Fatal("agentLoop service missing")
	}
	return &resumeEnv{harness: h, t: t, backend: backend}
}

func (e *resumeEnv) create(t *testing.T, id string, options *coreagent.AgentOptions, seed []session.SessionEvent) (*coreagent.AgentHandle, error) {
	t.Helper()
	return e.agents.Create(e.root, coreagent.CreateAgentOptions{
		SessionID: session.SessionID(id), AgentOptions: options, Seed: seed,
	})
}

func (e *resumeEnv) resume(t *testing.T, id string) (*coreagent.AgentHandle, error) {
	t.Helper()
	return e.agents.Resume(e.root, coreagent.ResumeAgentOptions{ResumeSessionID: session.SessionID(id)})
}

// persistenceTestEvents parses event literals into SessionEvents.
func persistenceTestEvents(t *testing.T, literals ...string) []session.SessionEvent {
	t.Helper()
	events := make([]session.SessionEvent, 0, len(literals))
	for _, literal := range literals {
		value, err := sf.ParseJSON([]byte(literal))
		if err != nil {
			t.Fatal(err)
		}
		event, err := session.EventFromValue(value)
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	return events
}

func storedTurnLog(t *testing.T) []session.SessionEvent {
	t.Helper()
	return persistenceTestEvents(t,
		`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`,
		`{"type":"turn/end","seq":1,"time":2,"data":{"turn":1,"reason":{"kind":"completed"}}}`,
	)
}

func storedTypes(events []session.SessionEvent) []string {
	out := make([]string, len(events))
	for i, event := range events {
		out[i] = event.Type
	}
	return out
}

func hasCloseError(err error, fragment string) bool {
	return err != nil && strings.Contains(err.Error(), fragment)
}

// --- create: durability and rollback ---

func TestResumeCreateStoresTheSeedAndLiveTurnDurably(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter(chunksEntry(textResponse("stored"))))
	handle, err := env.create(t, "durable-create", &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, storedTurnLog(t))
	if err != nil {
		t.Fatal(err)
	}
	send(t, handle.Agent, "q")
	waitIdle(t, handle.Agent)
	if err := handle.Dispose(); err != nil {
		t.Fatal(err)
	}
	stored := env.backend.storedEvents("durable-create")
	types := storedTypes(stored)
	if len(stored) < 3 {
		t.Fatalf("stored %v", types)
	}
	if types[0] != session.EventTurnStart || types[1] != session.EventTurnEnd {
		t.Fatalf("seed prefix = %v", types[:2])
	}
	for index, event := range stored {
		if int(event.Seq) != index {
			t.Fatalf("seq %d at index %d", event.Seq, index)
		}
	}
	var turns []int
	for _, event := range stored {
		if event.Type == session.EventTurnStart {
			turns = append(turns, decode[session.TurnStartData](t, event).Turn)
		}
	}
	if len(turns) != 2 || turns[0] != 1 || turns[1] != 2 {
		t.Fatalf("turns = %v", turns)
	}
}

func TestResumeCreateFailureRollsTheFreshIdentityBack(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter())
	env.backend.setHooks(func(hooks *fakePersistHooks) { hooks.createErr = errors.New("backend create failed") })
	if _, err := env.create(t, "create-backend-fail", nil, nil); err == nil || err.Error() != "backend create failed" {
		t.Fatalf("err = %v", err)
	}
	if _, ok := env.agents.Get("create-backend-fail"); ok {
		t.Fatal("agent registered")
	}
	if _, ok := env.store.Get("create-backend-fail"); ok {
		t.Fatal("session registered")
	}
	// The identity was fully released: the same id creates cleanly afterwards.
	env.backend.setHooks(func(hooks *fakePersistHooks) { hooks.createErr = nil })
	retry, err := env.create(t, "create-backend-fail", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := retry.Dispose(); err != nil {
		t.Fatal(err)
	}
}

func TestResumeSeedAppendFailureClosesTheFreshHandleAndRethrows(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter())
	env.backend.setHooks(func(hooks *fakePersistHooks) { hooks.appendErr = errors.New("seed append failed") })
	if _, err := env.create(t, "seed-append-fail", nil, storedTurnLog(t)); err == nil || err.Error() != "seed append failed" {
		t.Fatalf("err = %v", err)
	}
	if _, ok := env.agents.Get("seed-append-fail"); ok {
		t.Fatal("agent registered")
	}
	if _, ok := env.store.Get("seed-append-fail"); ok {
		t.Fatal("session registered")
	}
	// The closed never-materialized creation left no stored session behind.
	_, err := env.backend.Open(context.Background(), "seed-append-fail", sessionpersistence.AccessWrite)
	var notFound *sessionpersistence.SessionPersistenceNotFoundError
	if !errors.As(err, &notFound) {
		t.Fatalf("open err = %v", err)
	}
}

func TestResumeSeedAppendFailureSwallowsARejectingClose(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter())
	env.backend.setHooks(func(hooks *fakePersistHooks) {
		hooks.appendErr = errors.New("seed append failed")
		hooks.closeErr = errors.New("close exploded")
	})
	_, err := env.create(t, "seed-append-close-fail", nil, storedTurnLog(t))
	if err == nil || err.Error() != "seed append failed" {
		t.Fatalf("err = %v, want the append failure", err)
	}
	if _, ok := env.agents.Get("seed-append-close-fail"); ok {
		t.Fatal("agent registered")
	}
}

func TestResumeRollbackSwallowsARejectingCloseAfterAValidationFailure(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter())
	env.backend.setHooks(func(hooks *fakePersistHooks) { hooks.closeErr = errors.New("close exploded") })
	// An invalid max-tokens option fails initialization validation after the
	// stored session exists; rollback must keep the validation error.
	bad := -1
	_, err := env.create(t, "init-validation-fail", &coreagent.AgentOptions{Provider: "mock", Model: "mock", MaxTokens: &bad}, nil)
	if err == nil || err.Error() == "close exploded" {
		t.Fatalf("err = %v", err)
	}
}

func TestResumeSetupFailureRetainsStoredHistoryAndReleasesTheHandle(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter())
	_, err := env.agents.Create(env.root, coreagent.CreateAgentOptions{
		SessionID: "setup-fail-history", Seed: storedTurnLog(t),
		Setup: func(cordis.Context, coreagent.Agent) (coreagent.AgentSetupCommit, error) {
			return nil, errors.New("setup refused")
		},
	})
	if err == nil || err.Error() != "setup refused" {
		t.Fatalf("err = %v", err)
	}
	if _, ok := env.store.Get("setup-fail-history"); ok {
		t.Fatal("session registered")
	}
	if _, ok := env.agents.Get("setup-fail-history"); ok {
		t.Fatal("agent registered")
	}
	stored := env.backend.storedEvents("setup-fail-history")
	if got := storedTypes(stored); len(got) != 3 || got[0] != session.EventTurnStart || got[1] != session.EventTurnEnd || got[2] != session.EventEndSeed {
		t.Fatalf("stored = %v", got)
	}
	// The identity is retained: a second create collides, a resume finds it.
	if _, err := env.create(t, "setup-fail-history", nil, nil); err == nil {
		t.Fatal("second create succeeded")
	}
	resumed, err := env.resume(t, "setup-fail-history")
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if got := len(resumed.Agent.Session().SnapshotEvents(0, -1)); got != len(stored) {
		t.Fatalf("resumed events = %d, want %d", got, len(stored))
	}
	if err := resumed.Dispose(); err != nil {
		t.Fatal(err)
	}
}

func TestResumeStoresSetupEventsExactlyOnce(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter())
	var mu sync.Mutex
	var seen []session.SessionEvent
	if _, err := session.OnEvent(env.root, func(subject *session.Session, event session.SessionEvent) {
		if subject.ID() != "setup-event-feed" {
			t.Errorf("event for %q", subject.ID())
		}
		mu.Lock()
		seen = append(seen, event)
		mu.Unlock()
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.OnCreated(env.root, func(*session.Session) error {
		mu.Lock()
		defer mu.Unlock()
		if len(seen) != 0 {
			t.Errorf("session/event before session/created: %d", len(seen))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	pending := userMessage("setup context")
	handle, err := env.agents.Create(env.root, coreagent.CreateAgentOptions{
		SessionID: "setup-event-feed",
		Setup: func(_ cordis.Context, a coreagent.Agent) (coreagent.AgentSetupCommit, error) {
			return nil, a.Inbox().Append(coreagent.NextStep, pending)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := handle.Agent.Inbox().NextStep(); len(got) != 1 {
		t.Fatalf("next-step = %d", len(got))
	}
	mu.Lock()
	seenNow := append([]session.SessionEvent{}, seen...)
	mu.Unlock()
	if len(seenNow) != 1 || seenNow[0].Type != "agent/inbox/spliced" {
		t.Fatalf("seen = %v", storedTypes(seenNow))
	}
	if err := handle.Dispose(); err != nil {
		t.Fatal(err)
	}
	stored := env.backend.storedEvents("setup-event-feed")
	if len(stored) != 2 {
		t.Fatalf("stored = %v", storedTypes(stored))
	}
	splice := decode[coreagent.InboxSplicedData](t, stored[1])
	if splice.RemovedCount == nil || *splice.RemovedCount != 1 || splice.Outcome != coreagent.InboxOutcomeCanceled {
		t.Fatalf("splice = %+v", splice)
	}
}

// --- dispose: ownership and collected failures ---

func TestResumeDisposeReleasesWriteOwnership(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter(chunksEntry(textResponse("hi"))))
	handle, err := env.create(t, "ownership-release", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.backend.Open(context.Background(), "ownership-release", sessionpersistence.AccessWrite); err == nil {
		t.Fatal("second write open succeeded")
	}
	send(t, handle.Agent, "q")
	waitIdle(t, handle.Agent)
	if err := handle.Dispose(); err != nil {
		t.Fatal(err)
	}
	reopened, err := env.backend.Open(context.Background(), "ownership-release", sessionpersistence.AccessWrite)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if reopened.Access() != sessionpersistence.AccessWrite {
		t.Fatalf("access = %q", reopened.Access())
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestResumeDisposeReleasesTheRegistriesBeforeACloseFailure(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter(chunksEntry(textResponse("hi"))))
	handle, err := env.create(t, "drain-close-fails", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	env.backend.setHooks(func(hooks *fakePersistHooks) { hooks.closeErr = errors.New("close exploded") })
	disposeErr := handle.Dispose()
	if !hasCloseError(disposeErr, "close exploded") {
		t.Fatalf("dispose err = %v", disposeErr)
	}
	if _, ok := env.agents.Get("drain-close-fails"); ok {
		t.Fatal("agent registered")
	}
	if _, ok := env.store.Get("drain-close-fails"); ok {
		t.Fatal("session registered")
	}
	// Write ownership was released; the never-flushed session reports absence.
	_, err = env.backend.Open(context.Background(), "drain-close-fails", sessionpersistence.AccessWrite)
	var notFound *sessionpersistence.SessionPersistenceNotFoundError
	if !errors.As(err, &notFound) {
		t.Fatalf("open err = %v", err)
	}
}

// --- resume: repair durability, rollback, cancellation ---

func TestResumeStoresTheRepairSuffixBeforePublication(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter(chunksEntry(textResponse("after"))))
	// Seed an interrupted turn through the backend (no closer for turn 1).
	header, err := env.store.Prepare("crashed", nil)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := env.backend.Create(context.Background(), header.Header(), nil)
	if err != nil {
		t.Fatal(err)
	}
	seed := persistenceTestEvents(t,
		`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`,
		`{"type":"step/start","seq":1,"time":1,"data":{"turn":1,"step":1}}`,
	)
	if err := handle.Append(context.Background(), seed); err != nil {
		t.Fatal(err)
	}
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}
	published := 0
	if _, err := session.OnCreated(env.root, func(subject *session.Session) error {
		if subject.ID() == "crashed" {
			stored := env.backend.storedEvents("crashed")
			if len(stored) <= len(seed) {
				return errors.New("repair suffix was not stored before publication")
			}
			published++
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	resumed, err := env.agents.Resume(env.root, coreagent.ResumeAgentOptions{
		ResumeSessionID: "crashed",
		AgentOptions:    &coreagent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if published != 1 {
		t.Fatalf("publications = %d", published)
	}
	send(t, resumed.Agent, "second")
	waitIdle(t, resumed.Agent)
	if err := resumed.Dispose(); err != nil {
		t.Fatal(err)
	}
	stored := env.backend.storedEvents("crashed")
	var turnEnds []session.TurnEndData
	for _, event := range stored {
		if event.Type == session.EventTurnEnd {
			turnEnds = append(turnEnds, decode[session.TurnEndData](t, event))
		}
	}
	if len(turnEnds) < 2 || turnEnds[0].Reason.Kind != session.TurnEndInterrupted || turnEnds[1].Turn != 2 {
		t.Fatalf("turn ends = %+v", turnEnds)
	}
	if turnEnds[1].Reason.Kind != session.TurnEndCompleted {
		t.Fatalf("second turn = %+v (%v)", turnEnds[1], turnEnds[1].Reason.Error)
	}
}

func TestResumeCannotRepairATurnOwnedByALiveAgent(t *testing.T) {
	adapter := newMockAdapter(hangEntry())
	env := newResumeEnv(t, adapter)
	handle, err := env.create(t, "live-owned", &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	send(t, handle.Agent, "hold") // the mock hangs until aborted
	<-adapter.streaming
	_, err = env.resume(t, "live-owned")
	var owned *sessionpersistence.SessionAlreadyOwnedError
	if !errors.As(err, &owned) {
		t.Fatalf("resume err = %v", err)
	}
	if err := handle.Agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, handle.Agent)
	if err := handle.Dispose(); err != nil {
		t.Fatal(err)
	}
}

func TestResumeReadFailureSwallowsARejectingClose(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter())
	header, err := env.store.Prepare("read-fails", nil)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := env.backend.Create(context.Background(), header.Header(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := handle.Append(context.Background(), storedTurnLog(t)); err != nil {
		t.Fatal(err)
	}
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}
	env.backend.setHooks(func(hooks *fakePersistHooks) {
		hooks.readErr = errors.New("read exploded")
		hooks.closeErr = errors.New("close exploded")
	})
	_, err = env.resume(t, "read-fails")
	if err == nil || err.Error() != "read exploded" {
		t.Fatalf("err = %v, want the read failure", err)
	}
	if _, ok := env.agents.Get("read-fails"); ok {
		t.Fatal("agent registered")
	}
}

func TestResumeOfASessionWithoutCwdCarriesNoCwdHeader(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter(chunksEntry(textResponse("ok"))))
	header, err := env.store.Prepare("no-cwd", nil)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := env.backend.Create(context.Background(), header.Header(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := handle.Append(context.Background(), storedTurnLog(t)); err != nil {
		t.Fatal(err)
	}
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}
	resumed, err := env.resume(t, "no-cwd")
	if err != nil {
		t.Fatal(err)
	}
	if cwd := resumed.Agent.Session().Header().Cwd; cwd != "" {
		t.Fatalf("cwd = %q", cwd)
	}
	if err := resumed.Dispose(); err != nil {
		t.Fatal(err)
	}
}

func TestResumeSetupRejectionDisposesTheAnnouncedSessionAndReleasesTheIdentity(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter())
	header, err := env.store.Prepare("setup-rejects", nil)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := env.backend.Create(context.Background(), header.Header(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := handle.Append(context.Background(), storedTurnLog(t)); err != nil {
		t.Fatal(err)
	}
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}
	disposed := 0
	if _, err := session.OnDisposed(env.root, func(subject *session.Session) {
		if subject.ID() == "setup-rejects" {
			disposed++
		}
	}); err != nil {
		t.Fatal(err)
	}
	_, err = env.agents.Resume(env.root, coreagent.ResumeAgentOptions{
		ResumeSessionID: "setup-rejects",
		Setup: func(cordis.Context, coreagent.Agent) (coreagent.AgentSetupCommit, error) {
			return nil, errors.New("setup refused")
		},
	})
	if err == nil || err.Error() != "setup refused" {
		t.Fatalf("err = %v", err)
	}
	if disposed != 1 {
		t.Fatalf("disposals = %d", disposed)
	}
	if _, ok := env.agents.Get("setup-rejects"); ok {
		t.Fatal("agent registered")
	}
	if _, ok := env.store.Get("setup-rejects"); ok {
		t.Fatal("session still announced")
	}
	// The identity is released: another resume succeeds.
	resumed, err := env.resume(t, "setup-rejects")
	if err != nil {
		t.Fatalf("second resume: %v", err)
	}
	if err := resumed.Dispose(); err != nil {
		t.Fatal(err)
	}
}

func TestResumeOwnerUnloadAbortsANeverSettlingOpen(t *testing.T) {
	env := newResumeEnv(t, newMockAdapter())
	header, err := env.store.Prepare("slow-open", nil)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := env.backend.Create(context.Background(), header.Header(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := handle.Append(context.Background(), storedTurnLog(t)); err != nil {
		t.Fatal(err)
	}
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}
	blocked := make(chan struct{})
	release := make(chan struct{})
	env.backend.setHooks(func(hooks *fakePersistHooks) {
		hooks.openBlocks = true
		hooks.openBlocked = blocked
		hooks.openRelease = release
	})
	// The owner is a child plugin whose disposal must abort the resume.
	ownerFiber, err := env.root.Plugin(ownerPlugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ownerCtx, ok := ownerFiber.Context()
	if !ok {
		t.Fatal("owner context missing")
	}
	result := make(chan error, 1)
	go func() {
		_, err := env.agents.Resume(ownerCtx, coreagent.ResumeAgentOptions{ResumeSessionID: "slow-open"})
		result <- err
	}()
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("open never started")
	}
	if err := ownerFiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("resume succeeded after owner disposal")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("hung resume did not settle promptly")
	}
	close(release)
	time.Sleep(20 * time.Millisecond)
	if _, ok := env.agents.Get("slow-open"); ok {
		t.Fatal("late publication after owner unload")
	}
}

// ownerPlugin is a bare plugin providing a disposable owner context.
type ownerPlugin struct{}

func (ownerPlugin) Name() string { return "@test/owner" }

func (ownerPlugin) Activate(cordis.Context, cordis.Value) error { return nil }
