// Port of tests/controller.host.spec.ts (6 cases): the SessionController
// façade — Tools independence, Assistant-stream interleaving with list
// initialization, the plain controllers, Host service ownership and the
// background promotion of a prepared follow observation.
//
// The two Go seams this file drives are `sessionControllerSeams.beforeListInit`
// (during construction) and `SessionController.resolveObserved` (promotion);
// both default to production behaviour.

package sessioncontroller

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/client/file-upload"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentdefaultmodel "github.com/zeokeel/zeokeel/packages/core/agent-default-model"
	"github.com/zeokeel/zeokeel/packages/core/session"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// composeControllerHost composes the standard fixture without the controller,
// so a spec can construct it with explicit seams.
func composeControllerHost(t *testing.T, seams sessionControllerSeams) (*testHost, error) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	h := &testHost{root: root, attachments: &testAttachmentStore{limits: testImageLimits}}
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sp.Plugin{}, nil)
	mount(t, root, &agent.Plugin{}, nil)
	mount(t, root, llm.Plugin{}, nil)
	mount(t, root, &commands.Plugin{}, nil)
	mount(t, root, fslocal.Plugin{}, nil)
	mount(t, root, connection.Plugin{}, nil)
	mount(t, root, &agentdefaultmodel.Plugin{}, map[string]any{
		"provider": defaultSelection.Provider, "model": defaultSelection.Model,
	})
	if _, err := root.Provide(attachment.Key, attachment.AttachmentStore(h.attachments)); err != nil {
		return nil, err
	}
	mount(t, root, fileupload.Plugin{}, nil)
	engine, err := sessionquery.NewSessionQueryEngine(root, sessionquery.Config{}, stubSearchBackend{})
	if err != nil {
		return nil, err
	}
	if err := engine.Provide(); err != nil {
		return nil, err
	}
	h.query = engine
	controller, err := newSessionControllerWithSeams(root, Options{ListWorkSliceMs: DefaultListWorkSliceMs}, seams)
	if err != nil {
		return nil, err
	}
	h.controller = controller
	h.sessions, _ = cordis.Get(root, session.Key)
	h.projections, _ = cordis.Get(root, sp.Key)
	h.agents, _ = cordis.Get(root, agent.Key)
	h.llm, _ = cordis.Get(root, llm.Key)
	return h, nil
}

// TestControllerDoesNotRequireTheToolsService ports "does not require the
// Tools service".
func TestControllerDoesNotRequireTheToolsService(t *testing.T) {
	for _, service := range (&Plugin{}).Inject() {
		if service == "tools" {
			t.Fatal("the controller injects the Tools service")
		}
	}
}

// TestControllerKeepsAssistantObservationLiveDuringListInit ports "keeps
// assistant stream observation live while list initialization awaits": an
// Agent start racing the list read is retained by the opening snapshot.
func TestControllerKeepsAssistantStreamObservationLiveDuringListInit(t *testing.T) {
	h, err := composeControllerHostWithBarrier(t)
	if err != nil {
		t.Fatal(err)
	}
	built := h.built
	if built == nil {
		t.Fatal("the controller was not built")
	}
	follow := startFollow(built, SessionFollowRequest{
		Address:         SessionAddress{Kind: AddressSession, SessionID: "assistant-interleave"},
		AssistantStream: true,
	})
	defer follow.close(t)
	frame := follow.next(t)
	snapshot, ok := frame.(SessionFollowSnapshot)
	if !ok {
		t.Fatalf("opening frame = %#v", frame)
	}
	if snapshot.AssistantStream == nil || snapshot.AssistantStream.Revision != 1 {
		t.Fatalf("assistant baseline = %#v", snapshot.AssistantStream)
	}
}

// barrierHost is the composition result of the interleaving case.
type barrierHost struct {
	root  cordis.Context
	built *SessionController
}

// composeControllerHostWithBarrier composes the fixture, pauses list
// initialization, emits an Agent start while it is paused, and finishes
// construction.
func composeControllerHostWithBarrier(t *testing.T) (*barrierHost, error) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	h := &testHost{root: root, attachments: &testAttachmentStore{limits: testImageLimits}}
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sp.Plugin{}, nil)
	mount(t, root, &agent.Plugin{}, nil)
	mount(t, root, llm.Plugin{}, nil)
	mount(t, root, &commands.Plugin{}, nil)
	mount(t, root, fslocal.Plugin{}, nil)
	mount(t, root, connection.Plugin{}, nil)
	mount(t, root, &agentdefaultmodel.Plugin{}, map[string]any{
		"provider": defaultSelection.Provider, "model": defaultSelection.Model,
	})
	if _, err := root.Provide(attachment.Key, attachment.AttachmentStore(h.attachments)); err != nil {
		return nil, err
	}
	mount(t, root, fileupload.Plugin{}, nil)
	engine, err := sessionquery.NewSessionQueryEngine(root, sessionquery.Config{}, stubSearchBackend{})
	if err != nil {
		return nil, err
	}
	if err := engine.Provide(); err != nil {
		return nil, err
	}
	sessions, _ := cordis.Get(root, session.Key)
	created, err := sessions.Create(root, session.SessionID("assistant-interleave"),
		&session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: "/workspace"}})
	if err != nil {
		return nil, err
	}
	live := &specAgent{id: created.ID(), session: created, ctx: root, status: agent.StatusRunning, inbox: newSpecInbox()}
	entered := make(chan struct{})
	release := make(chan struct{})
	result := &barrierHost{root: root}
	done := make(chan error, 1)
	go func() {
		controller, err := newSessionControllerWithSeams(root,
			Options{ListWorkSliceMs: DefaultListWorkSliceMs},
			sessionControllerSeams{beforeListInit: func() {
				close(entered)
				<-release
			}})
		if err != nil {
			done <- err
			return
		}
		result.built = controller
		done <- nil
	}()
	<-entered
	// An Agent start racing the list read must not be lost before the
	// controller publishes.
	root.Emit(agent.EventAssistantStream, agent.AssistantStreamPayload{
		Agent: live,
		Frame: agent.AssistantStreamFrame{
			Type: agent.FrameStart, AttemptID: "boot-attempt", Revision: 1, Turn: 1, Step: 1,
		},
	})
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	return result, nil
}

// TestControllerServesPassiveReadsThroughItsControllers ports "serves passive
// reads, subscriptions and waits through its plain controllers".
func TestControllerServesPassiveReadsThroughItsControllers(t *testing.T) {
	h := newTestHost(t, Options{})
	h.createSession(t, "passive-facade", &session.SessionHeaderMeta{Cwd: "/workspace"})
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	address := SessionAddress{Kind: AddressSession, SessionID: "passive-facade"}
	page, err := h.controller.history.Events(SessionPageRequest{Address: address}, signal)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Records) != 0 || page.HasMore {
		t.Fatalf("page = %#v", page)
	}
	ready := make(chan struct{}, 1)
	gone := make(chan error, 1)
	go func() {
		gone <- h.controller.history.ObserveEvent(
			SessionObserveEventRequest{Address: address}, signal,
			func(frame SessionEventFrame) error {
				if frame.Type == "ready" {
					ready <- struct{}{}
				}
				return nil
			})
	}()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("observeEvent did not become ready")
	}
	cancel()
	<-gone
	projectionSignal, cancelProjections := context.WithCancel(context.Background())
	defer cancelProjections()
	projectionReady := make(chan struct{}, 1)
	projectionGone := make(chan error, 1)
	go func() {
		projectionGone <- h.controller.history.ObserveProjections(
			SessionProjectionsRequest{SessionID: "passive-facade"}, projectionSignal,
			func(frame SessionProjectionFrame) error {
				if frame.Type == "ready" {
					projectionReady <- struct{}{}
				}
				return nil
			})
	}()
	select {
	case <-projectionReady:
	case <-time.After(5 * time.Second):
		t.Fatal("observeProjections did not become ready")
	}
	cancelProjections()
	<-projectionGone
	state, err := h.controller.state.State(SessionStateRequest{SessionID: "passive-facade"}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if state.Active || state.Running {
		t.Fatalf("state = %#v", state)
	}
	stateSignal, cancelState := context.WithCancel(context.Background())
	defer cancelState()
	stateFrames := make(chan SessionState, 4)
	stateGone := make(chan error, 1)
	go func() {
		stateGone <- h.controller.state.ObserveState(
			SessionStateRequest{SessionID: "passive-facade"}, stateSignal,
			func(frame SessionState) error {
				stateFrames <- frame
				return nil
			})
	}()
	select {
	case first := <-stateFrames:
		if first.Active {
			t.Fatalf("first observed state = %#v", first)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("observeState produced no frame")
	}
	cancelState()
	<-stateGone
	afterSeq, maxMessages, timeoutMs := -1, 10, 50
	waited, err := h.controller.state.Wait(SessionWaitRequest{
		SessionID: "passive-facade", AfterSeq: &afterSeq, MaxMessages: &maxMessages, TimeoutMs: &timeoutMs,
	}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if waited.Reason != "idle" {
		t.Fatalf("wait reason = %q", waited.Reason)
	}
}

// TestControllerOwnsHostServicesAndPublishesLifecycle ports "owns Host service
// methods and publishes Agent lifecycle projections".
func TestControllerOwnsHostServicesAndPublishesLifecycle(t *testing.T) {
	h, err := composeControllerHost(t, sessionControllerSeams{})
	if err != nil {
		t.Fatal(err)
	}
	sessionID := session.SessionID("controller-session")
	header := specHeader("controller-session", 1, func(header *session.SessionHeader) {
		header.Cwd = "/workspace"
	})
	store := newSpecPersistence()
	store.put(header, nil)
	provideScriptedPersistence(t, h.root, store)
	if uploads, ok := cordis.Get(h.root, fileupload.Key); !ok || uploads == nil {
		t.Fatal("the file-upload service is unavailable")
	}
	uploadResolver := func(_ context.Context, id string) (agent.Agent, error) {
		found := h.controller.ResolveAgent(session.SessionID(id))
		if found.Error != nil {
			return nil, found.Error
		}
		return found.Agent, nil
	}
	if _, err := sp.Register(h.root, agent.ModelSelectionProjectionDefinition()); err != nil {
		t.Fatal(err)
	}
	created := h.createSession(t, "controller-session", &session.SessionHeaderMeta{Cwd: "/workspace"})
	live := h.registerAgent(t, created, agent.StatusIdle)
	_ = sessionID

	rs := &specAgent{id: created.ID(), session: created, ctx: h.root, status: agent.StatusIdle, inbox: newSpecInbox()}
	if rs.ID() != live.ID() {
		t.Fatalf("fixture agent = %q", rs.ID())
	}
	if resolved, err := uploadResolver(context.Background(), "controller-session"); err != nil || resolved == nil {
		t.Fatalf("upload resolver = %v, %v", resolved, err)
	}
	// The same resolver surfaces the Session domain's not-found shape.
	if _, err := uploadResolver(context.Background(), "missing-upload-session"); err == nil {
		t.Fatal("the upload resolver resolved an unknown Session")
	} else if remote := gateway.RemoteErrorOf(err); remote == nil || remote.Code != "session/not-found" {
		t.Fatalf("upload resolver error = %#v", err)
	}
	if found := h.controller.ResolveAgent(created.ID()); found.Error != nil || found.Agent != live {
		t.Fatalf("resolve = %#v", found)
	}

	type statusEvent struct {
		id      session.SessionID
		running bool
	}
	statuses := make(chan statusEvent, 4)
	failures := make(chan string, 4)
	activities := make(chan session.SessionID, 4)
	if _, err := globalOn(h.root, EventAPISessionStatus, func(args []cordis.Value) {
		if len(args) < 2 {
			return
		}
		id, _ := args[0].(session.SessionID)
		running, _ := args[1].(bool)
		statuses <- statusEvent{id, running}
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := globalOn(h.root, EventAPISessionError, func(args []cordis.Value) {
		if len(args) < 2 {
			return
		}
		id, _ := args[0].(session.SessionID)
		text, _ := args[1].(string)
		failures <- string(id) + "|" + text
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := globalOn(h.root, EventAPISessionActivity, func(args []cordis.Value) {
		if len(args) < 1 {
			return
		}
		if id, ok := args[0].(session.SessionID); ok {
			activities <- id
		}
	}); err != nil {
		t.Fatal(err)
	}
	h.root.Emit(agent.EventStatus, agent.StatusPayload{Agent: live, Status: agent.StatusRunning})
	h.root.Emit(agent.EventError, agent.ErrorPayload{Agent: live, Error: errString("fixture failure")})
	if _, err := created.Append("user/message", llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("hello")}, llm.MessageSource{Kind: llm.SourceUser},
	), &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-statuses:
		if event.id != created.ID() || !event.running {
			t.Fatalf("status event = %#v", event)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no api-session/status event")
	}
	select {
	case failure := <-failures:
		if !strings.Contains(failure, "fixture failure") {
			t.Fatalf("failure event = %q", failure)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no api-session/error event")
	}
	if _, err := created.Append("user/message", llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("browser prompt")},
		llm.MessageSource{Kind: llm.SourceUser, Raw: []byte(`{"kind":"user","rpcId":"controller-rpc"}`)},
	), &session.SurfaceIntent{SurfaceOp: session.AppendOp}); err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-activities:
		if id != created.ID() {
			t.Fatalf("activity event = %q", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no api-session/activity event")
	}
	if _, err := created.Append("request/header", map[string]any{
		"header": map[string]any{"config": map[string]any{
			"provider": "fixture", "model": "fixture-model",
		}},
		"reason": "initial",
	}, nil); err != nil {
		t.Fatal(err)
	}
	snapshot, err := h.projections.Snapshot(created, nil)
	if err != nil {
		t.Fatal(err)
	}
	selection, _ := snapshot.Values[agent.ModelSelectionProjectionKey]
	encoded := jsonOf(t, selection)
	if !strings.Contains(encoded, `"lastUsed":{"provider":"fixture","model":"fixture-model"}`) ||
		!strings.Contains(encoded, `"next":{"provider":"fixture","model":"fixture-model"}`) {
		t.Fatalf("modelSelection = %s", encoded)
	}
	unowned := h.createSession(t, "controller-unowned", &session.SessionHeaderMeta{Cwd: "/workspace"})
	if _, err := unowned.Append("request/header", map[string]any{
		"header": map[string]any{"config": map[string]any{
			"provider": "fixture", "model": "other-model",
		}},
		"reason": "initial",
	}, nil); err != nil {
		t.Fatal(err)
	}
	unownedSnapshot, err := h.projections.Snapshot(unowned, nil)
	if err != nil {
		t.Fatal(err)
	}
	unownedSelection, _ := unownedSnapshot.Values[agent.ModelSelectionProjectionKey]
	if !strings.Contains(jsonOf(t, unownedSelection), `"other-model"`) {
		t.Fatalf("unowned selection = %s", jsonOf(t, unownedSelection))
	}
	follow := startFollow(h.controller, SessionFollowRequest{
		Address: SessionAddress{Kind: AddressSession, SessionID: created.ID()},
	})
	opening := follow.next(t)
	snapshotFrame, ok := opening.(SessionFollowSnapshot)
	if !ok || snapshotFrame.Cursor != 2 {
		t.Fatalf("opening = %#v", opening)
	}
	follow.close(t)
}

// TestControllerPromotesAPreparedFollowObservation ports "promotes a prepared
// follow observation in the background" for the success and domain-error
// outcomes; a Go activation never rejects (it returns an error value), so the
// thrown branch surfaces through the same `api-session/error` publication
// (PARITY 偏差).
func TestControllerPromotesAPreparedFollowObservation(t *testing.T) {
	outcomes := []struct {
		name        string
		failure     error
		wantFailure bool
		message     string
	}{
		{"success", nil, false, ""},
		{"domain-error", gateway.NewRemoteError("gateway/internal", "activation unavailable", map[string]any{}), true, "activation unavailable"},
		{"error-value", errString("activation crashed"), true, "activation crashed"},
	}
	for _, outcome := range outcomes {
		t.Run(outcome.name, func(t *testing.T) {
			h := newTestHost(t, Options{})
			factory := composeSpecFactory(t, h)
			store := newSpecPersistence()
			store.put(specHeader("prepared-follow", 1), nil)
			provideScriptedPersistence(t, h.root, store)
			epoch := int64(1)
			h.controller.options.NativeOpen = nil
			_ = epoch
			failures := make(chan string, 4)
			if _, err := globalOn(h.root, EventAPISessionError, func(args []cordis.Value) {
				if len(args) < 2 {
					return
				}
				text, _ := args[1].(string)
				failures <- text
			}); err != nil {
				t.Fatal(err)
			}
			resumed := make(chan struct{}, 1)
			if outcome.failure != nil {
				factory.resumeHook = func(cordis.Context, agent.ResumeAgentOptions) (*agent.AgentHandle, error) {
					select {
					case resumed <- struct{}{}:
					default:
					}
					return nil, outcome.failure
				}
			} else {
				factory.resumeHook = func(owner cordis.Context, options agent.ResumeAgentOptions) (*agent.AgentHandle, error) {
					select {
					case resumed <- struct{}{}:
					default:
					}
					stored, ok := h.sessions.Get(options.ResumeSessionID)
					if !ok {
						record := store.stored(options.ResumeSessionID)
						if record == nil {
							return nil, &ApiSessionNotFound{SessionID: options.ResumeSessionID}
						}
						restored, err := h.sessions.Create(owner, options.ResumeSessionID, &session.CreateSessionOptions{
							Seed: append([]session.SessionEvent(nil), record.events...),
							Meta: &session.SessionHeaderMeta{
								Cwd: record.header.Cwd, CreatedAt: &record.header.CreatedAt,
								IsSeeded: record.header.IsSeeded, Origin: record.header.Origin,
								ParentSession: record.header.ParentSession,
							},
						})
						if err != nil {
							return nil, err
						}
						stored = restored
					}
					live := &specAgent{
						id: stored.ID(), session: stored, ctx: owner, status: agent.StatusIdle,
						inbox: newSpecInbox(),
					}
					if _, err := h.agents.Register(owner, live); err != nil {
						return nil, err
					}
					return &agent.AgentHandle{Agent: live, Dispose: func() error { return nil }}, nil
				}
			}
			follow := startFollow(h.controller, SessionFollowRequest{
				Address:  SessionAddress{Kind: AddressSession, SessionID: "prepared-follow"},
				Activate: true,
			})
			opening := follow.next(t)
			if _, ok := opening.(SessionFollowSnapshot); !ok {
				t.Fatalf("opening = %#v", opening)
			}
			select {
			case <-resumed:
			case <-time.After(5 * time.Second):
				t.Fatal("the activation was never attempted")
			}
			if outcome.wantFailure {
				select {
				case message := <-failures:
					if !strings.Contains(message, outcome.message) {
						t.Fatalf("failure message = %q", message)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("no api-session/error event")
				}
			} else {
				select {
				case message := <-failures:
					t.Fatalf("unexpected failure %q", message)
				case <-time.After(100 * time.Millisecond):
				}
			}
			follow.close(t)
		})
	}
}

// TestControllerWaitsForAdmittedPromotionDuringTeardown ports "waits for an
// admitted background promotion during teardown".
func TestControllerWaitsForAdmittedPromotionDuringTeardown(t *testing.T) {
	h := newTestHost(t, Options{})
	factory := composeSpecFactory(t, h)
	store := newSpecPersistence()
	store.put(specHeader("background-disposal", 1), nil)
	provideScriptedPersistence(t, h.root, store)
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	factory.resumeHook = func(owner cordis.Context, options agent.ResumeAgentOptions) (*agent.AgentHandle, error) {
		once.Do(func() { close(started) })
		<-release
		stored, ok := h.sessions.Get(options.ResumeSessionID)
		if !ok {
			return nil, &ApiSessionNotFound{SessionID: options.ResumeSessionID}
		}
		live := &specAgent{id: stored.ID(), session: stored, ctx: owner, status: agent.StatusIdle, inbox: newSpecInbox()}
		if _, err := h.agents.Register(owner, live); err != nil {
			return nil, err
		}
		return &agent.AgentHandle{Agent: live, Dispose: func() error { return nil }}, nil
	}
	follow := startFollow(h.controller, SessionFollowRequest{
		Address:  SessionAddress{Kind: AddressSession, SessionID: "background-disposal"},
		Activate: true,
	})
	if opening := follow.next(t); opening == nil {
		t.Fatal("no opening frame")
	}
	pending := make(chan struct {
		frame any
		err   error
	}, 1)
	go func() {
		frame, err := follow.nextOrEnd(t)
		pending <- struct {
			frame any
			err   error
		}{frame, err}
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the activation never started")
	}
	disposed := make(chan struct{})
	go func() {
		_ = h.root.DisposeAll()
		close(disposed)
	}()
	select {
	case <-disposed:
		t.Fatal("teardown completed while the promotion was still admitted")
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	select {
	case <-disposed:
	case <-time.After(10 * time.Second):
		t.Fatal("teardown did not complete after the promotion finished")
	}
	follow.cancel()
	<-pending
}
