// Fixtures for the third batch of spec ports
// (session-fork / session-history-journal / session-cold / fork-source /
// controller). They are the Go shape of the DSH fixtures the specs share:
// `testSessionPersistence`, the async-iterator follow driver, a programmable
// Agent stub, and the cold-source event builders.

package sessioncontroller

import (
	"context"
	"encoding/json"
	"errors"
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
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// specStored is one Session a specPersistence serves.
type specStored struct {
	header    session.SessionHeader
	events    []session.SessionEvent
	inherited session.SessionLogOffset
	status    sessionpersistence.FormatStatus
	revision  sessionpersistence.SessionPersistenceRevision
}

// specPersistence is DSH's `testSessionPersistence`: a scripted
// session-persistence service. Hooks replace the default behaviour; every call
// is counted so the specs can assert which storage reads happened.
type specPersistence struct {
	mu       sync.Mutex
	sessions map[session.SessionID]*specStored
	order    []session.SessionID

	listHook   func(context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error)
	statHook   func(context.Context, session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error)
	openHook   func(context.Context, session.SessionID, sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error)
	createHook func(context.Context, session.SessionHeader, *sessionpersistence.SessionPersistenceCreateOptions) (sessionpersistence.SessionHandle, error)
	flushHook  func(context.Context) error

	listed   int
	statNs   int
	openNs   int
	createNs int
	flushes  int
	opens    []sessionpersistence.SessionAccess
}

// newSpecPersistence builds an empty scripted store.
func newSpecPersistence() *specPersistence {
	return &specPersistence{sessions: map[session.SessionID]*specStored{}}
}

// put stores one Session body the cold read path can serve.
func (p *specPersistence) put(header session.SessionHeader, events []session.SessionEvent) *specPersistence {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, seen := p.sessions[header.ID]; !seen {
		p.order = append(p.order, header.ID)
	}
	p.sessions[header.ID] = &specStored{
		header: header, events: append([]session.SessionEvent(nil), events...),
		status: sessionpersistence.FormatCurrent, revision: "test:" + sessionpersistence.SessionPersistenceRevision(header.ID),
	}
	return p
}

// setStatus overrides one stored Session's format status.
func (p *specPersistence) setStatus(id string, status sessionpersistence.FormatStatus) *specPersistence {
	p.mu.Lock()
	defer p.mu.Unlock()
	stored := p.sessions[session.SessionID(id)]
	if stored == nil {
		return p
	}
	stored.status = status
	return p
}

// stored returns one stored Session, or nil.
func (p *specPersistence) stored(id session.SessionID) *specStored {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sessions[id]
}

// appendTo appends events to one stored Session body.
func (p *specPersistence) appendTo(t *testing.T, id session.SessionID, events ...session.SessionEvent) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	stored := p.sessions[id]
	if stored == nil {
		t.Fatalf("specPersistence: no stored session %q", id)
	}
	stored.events = append(stored.events, events...)
}

// snapshotOf builds the list/stat snapshot of one stored Session.
func (p *specPersistence) snapshotOf(stored *specStored) sessionpersistence.SessionPersistenceSnapshot {
	return sessionpersistence.SessionPersistenceSnapshot{
		Header: stored.header, FormatStatus: stored.status, Revision: stored.revision,
	}
}

// Create implements sessionpersistence.SessionPersistence.
func (p *specPersistence) Create(
	ctx context.Context, header session.SessionHeader, options *sessionpersistence.SessionPersistenceCreateOptions,
) (sessionpersistence.SessionHandle, error) {
	p.mu.Lock()
	p.createNs++
	hook := p.createHook
	p.mu.Unlock()
	if hook != nil {
		return hook(ctx, header, options)
	}
	return p.createStored(header, options)
}

// createStored is the default Create: it records the child body.
func (p *specPersistence) createStored(
	header session.SessionHeader, options *sessionpersistence.SessionPersistenceCreateOptions,
) (sessionpersistence.SessionHandle, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, exists := p.sessions[header.ID]; exists {
		return nil, &sessionpersistence.SessionAlreadyExistsError{SessionID: header.ID}
	}
	stored := &specStored{
		header: header, status: sessionpersistence.FormatCurrent,
		revision: "test:" + sessionpersistence.SessionPersistenceRevision(header.ID),
	}
	if options != nil && options.ParentSource != nil {
		stored.events = append([]session.SessionEvent(nil), options.ParentSource.Events...)
	}
	if options != nil && options.InheritedEventCount != nil {
		stored.inherited = *options.InheritedEventCount
	}
	p.sessions[header.ID] = stored
	p.order = append(p.order, header.ID)
	return &specHandle{store: p, id: header.ID, access: sessionpersistence.AccessWrite}, nil
}

// Open implements sessionpersistence.SessionPersistence.
func (p *specPersistence) Open(
	ctx context.Context, id session.SessionID, access sessionpersistence.SessionAccess,
) (sessionpersistence.SessionHandle, error) {
	p.mu.Lock()
	p.openNs++
	p.opens = append(p.opens, access)
	hook := p.openHook
	p.mu.Unlock()
	if hook != nil {
		return hook(ctx, id, access)
	}
	p.mu.Lock()
	stored := p.sessions[id]
	p.mu.Unlock()
	if stored == nil {
		return nil, &sessionpersistence.SessionPersistenceNotFoundError{SessionID: id}
	}
	return &specHandle{store: p, id: id, access: access}, nil
}

// Flush implements sessionpersistence.SessionPersistence.
func (p *specPersistence) Flush(ctx context.Context) error {
	p.mu.Lock()
	p.flushes++
	hook := p.flushHook
	p.mu.Unlock()
	if hook != nil {
		return hook(ctx)
	}
	return nil
}

// Stat implements sessionpersistence.SessionPersistence.
func (p *specPersistence) Stat(
	ctx context.Context, id session.SessionID,
) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	p.mu.Lock()
	p.statNs++
	hook := p.statHook
	p.mu.Unlock()
	if hook != nil {
		return hook(ctx, id)
	}
	p.mu.Lock()
	stored := p.sessions[id]
	p.mu.Unlock()
	if stored == nil {
		return nil, nil
	}
	snapshot := p.snapshotOf(stored)
	return &snapshot, nil
}

// List implements sessionpersistence.SessionPersistence.
func (p *specPersistence) List(
	ctx context.Context,
) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
	p.mu.Lock()
	p.listed++
	hook := p.listHook
	order := append([]session.SessionID(nil), p.order...)
	p.mu.Unlock()
	if hook != nil {
		return hook(ctx)
	}
	out := make([]sessionpersistence.SessionPersistenceSnapshot, 0, len(order))
	for _, id := range order {
		p.mu.Lock()
		stored := p.sessions[id]
		p.mu.Unlock()
		if stored == nil {
			continue
		}
		out = append(out, p.snapshotOf(stored))
	}
	return out, nil
}

// calls reports the recorded call counts.
func (p *specPersistence) calls() (listed, statNs, openNs, createNs, flushes int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.listed, p.statNs, p.openNs, p.createNs, p.flushes
}

// specHandle is one handle onto a stored body.
type specHandle struct {
	store   *specPersistence
	id      session.SessionID
	access  sessionpersistence.SessionAccess
	closed  bool
	readOff int
	mu      sync.Mutex
}

// ID implements sessionpersistence.SessionHandle.
func (h *specHandle) ID() session.SessionID { return h.id }

// Header implements sessionpersistence.SessionHandle.
func (h *specHandle) Header() session.SessionHeader {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	if stored := h.store.sessions[h.id]; stored != nil {
		return stored.header
	}
	return session.SessionHeader{}
}

// InheritedEventCount implements sessionpersistence.SessionHandle.
func (h *specHandle) InheritedEventCount() session.SessionLogOffset {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	if stored := h.store.sessions[h.id]; stored != nil {
		return stored.inherited
	}
	return 0
}

// Access implements sessionpersistence.SessionHandle.
func (h *specHandle) Access() sessionpersistence.SessionAccess { return h.access }

// Read implements sessionpersistence.SessionHandle.
func (h *specHandle) Read(_ context.Context, offset, length int) (sessionpersistence.SessionHandleReadResult, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return sessionpersistence.SessionHandleReadResult{}, &sessionpersistence.SessionHandleClosedError{SessionID: h.id}
	}
	h.store.mu.Lock()
	stored := h.store.sessions[h.id]
	var events []session.SessionEvent
	if stored != nil {
		events = stored.events
	}
	h.store.mu.Unlock()
	if offset < 0 || length < 0 {
		return sessionpersistence.SessionHandleReadResult{}, errors.New("negative read window")
	}
	if offset > len(events) {
		offset = len(events)
	}
	end := offset + length
	if end > len(events) {
		end = len(events)
	}
	return sessionpersistence.SessionHandleReadResult{
		EventState: session.SeedDetached, Events: append([]session.SessionEvent(nil), events[offset:end]...),
	}, nil
}

// Append implements sessionpersistence.SessionHandle.
func (h *specHandle) Append(_ context.Context, events []session.SessionEvent) error {
	if h.access != sessionpersistence.AccessWrite {
		return &sessionpersistence.SessionReadOnlyError{SessionID: h.id}
	}
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	stored := h.store.sessions[h.id]
	if stored == nil {
		return &sessionpersistence.SessionPersistenceNotFoundError{SessionID: h.id}
	}
	stored.events = append(stored.events, events...)
	return nil
}

// Flush implements sessionpersistence.SessionHandle.
func (h *specHandle) Flush(context.Context) error { return nil }

// Close implements sessionpersistence.SessionHandle.
func (h *specHandle) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	return nil
}

// specSnapshot is DSH's `statSnapshot(meta)`: a header-only stored snapshot.
func specSnapshot(header session.SessionHeader, status sessionpersistence.FormatStatus) sessionpersistence.SessionPersistenceSnapshot {
	return sessionpersistence.SessionPersistenceSnapshot{
		Header:       header,
		FormatStatus: status,
		Revision:     "test:" + sessionpersistence.SessionPersistenceRevision(header.ID) + ":stat",
	}
}

// specHeader is DSH's `header(id, createdAt, extra)` fixture.
func specHeader(id string, createdAt int64, mutate ...func(*session.SessionHeader)) session.SessionHeader {
	header := session.SessionHeader{
		Version: session.SessionFormatVersion, ID: session.SessionID(id), CreatedAt: createdAt,
		Cwd: "/proj", IsSeeded: false,
	}
	for _, apply := range mutate {
		apply(&header)
	}
	return header
}

// specColdEvents is DSH's `conversationEvents()`: a stored log with one human
// prompt.
func specColdEvents(t *testing.T) []session.SessionEvent {
	t.Helper()
	return coldEvents(t,
		`{"type":"turn/start","seq":0,"time":800,"data":{"turn":1}}`,
		`{"type":"user/message","surfaceOp":"append","seq":1,"time":1200,"data":{"id":"user-1","role":"user",`+
			`"content":[{"type":"text","text":"worked"}],"source":{"kind":"user"}}}`,
	)
}

// coldEvents parses stored event lines through the session decoder.
func coldEvents(t *testing.T, lines ...string) []session.SessionEvent {
	t.Helper()
	out := make([]session.SessionEvent, len(lines))
	for i, line := range lines {
		value, err := sf.ParseJSON([]byte(line))
		if err != nil {
			t.Fatalf("parse event %d: %v", i, err)
		}
		event, err := session.EventFromValue(value)
		if err != nil {
			t.Fatalf("event %d: %v", i, err)
		}
		out[i] = event
	}
	return out
}

// providePersistence mounts the scripted store on one host.
func provideScriptedPersistence(t *testing.T, root cordis.Context, store *specPersistence) {
	t.Helper()
	if _, err := root.Provide(sessionpersistence.Key, sessionpersistence.SessionPersistence(store)); err != nil {
		t.Fatal(err)
	}
}

// specFollow drives one Follow call the way DSH's async iterator does: the
// blocking controller call runs on its own goroutine and every yielded frame
// crosses a channel.
type specFollow struct {
	frames chan any
	done   chan error
	cancel context.CancelFunc
}

// startFollow opens Follow with a fresh cancellation signal.
func startFollow(controller *SessionController, request SessionFollowRequest) *specFollow {
	signal, cancel := context.WithCancel(context.Background())
	follow := &specFollow{frames: make(chan any, 64), done: make(chan error, 1), cancel: cancel}
	go func() {
		follow.done <- controller.Follow(&gateway.Invocation{Signal: signal}, request, func(frame any) error {
			select {
			case follow.frames <- frame:
			case <-signal.Done():
			}
			return nil
		})
	}()
	return follow
}

// next returns the next frame, failing the test on timeout.
func (f *specFollow) next(t *testing.T) any {
	t.Helper()
	select {
	case frame := <-f.frames:
		return frame
	case err := <-f.done:
		t.Fatalf("follow ended before the next frame: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a follow frame")
	}
	return nil
}

// nextOrEnd returns the next frame, or the terminal error when the stream ends
// without another frame.
func (f *specFollow) nextOrEnd(t *testing.T) (any, error) {
	t.Helper()
	select {
	case frame := <-f.frames:
		return frame, nil
	case err := <-f.done:
		return nil, err
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a follow frame")
	}
	return nil, nil
}

// close cancels the follow and waits for its goroutine.
func (f *specFollow) close(t *testing.T) {
	t.Helper()
	f.cancel()
	select {
	case <-f.done:
	case <-time.After(5 * time.Second):
		t.Fatal("follow did not end after cancellation")
	}
}

// specAgent is a programmable Agent: identity and Session from the fixture,
// delivery verbs recorded, model access optional.
type specAgent struct {
	id      session.SessionID
	session *session.Session
	ctx     cordis.Context
	status  agent.AgentStatus
	model   agent.Model
	inbox   agent.Inbox
	// options is the Agent's Option record when a case installs one (the
	// agent-loop's model-selection fallback reads it live); nil answers an
	// empty record.
	options *agent.AgentOptions

	mu       sync.Mutex
	followup func(llm.Message) error
	steer    func(llm.Message) error
	send     func(llm.Message, agent.InboxTarget, bool) error
	cancels  []agent.CancelOptions
	injected []llm.Message
}

func (a *specAgent) ID() session.SessionID     { return a.id }
func (a *specAgent) Session() *session.Session { return a.session }
func (a *specAgent) Ctx() cordis.Context       { return a.ctx }
func (a *specAgent) Options() *agent.AgentOptions {
	if a.options != nil {
		return a.options
	}
	return &agent.AgentOptions{}
}
func (a *specAgent) Model() agent.Model             { return a.model }
func (a *specAgent) Inbox() agent.Inbox             { return a.inbox }
func (a *specAgent) Status() agent.AgentStatus      { return a.status }
func (a *specAgent) WhenIdle(context.Context) error { return nil }

func (a *specAgent) Cancel(_ session.AgentCancelCause, options *agent.CancelOptions) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	var value agent.CancelOptions
	if options != nil {
		value = *options
	}
	a.cancels = append(a.cancels, value)
	return nil
}

func (a *specAgent) RunMaintenance(func(context.Context) (any, error)) (any, error) {
	return nil, errors.New("unexpected maintenance")
}

func (a *specAgent) Send(message llm.Message, target agent.InboxTarget, wait bool) error {
	a.mu.Lock()
	hook := a.send
	a.mu.Unlock()
	if hook != nil {
		return hook(message, target, wait)
	}
	return nil
}

func (a *specAgent) Followup(message llm.Message) error {
	a.mu.Lock()
	hook := a.followup
	a.mu.Unlock()
	if hook != nil {
		return hook(message)
	}
	return nil
}

func (a *specAgent) Steer(message llm.Message) error {
	a.mu.Lock()
	hook := a.steer
	a.mu.Unlock()
	if hook != nil {
		return hook(message)
	}
	return nil
}

func (a *specAgent) Inject(message llm.Message) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.injected = append(a.injected, message)
	return nil
}

// cancelCount reports how many cancels this Agent recorded.
func (a *specAgent) cancelCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.cancels)
}

// specInbox is the testkit's createInboxStub: it records appends per target.
type specInbox struct {
	mu   sync.Mutex
	turn []llm.Message
	step []llm.Message
}

func newSpecInbox() *specInbox { return &specInbox{} }

func (i *specInbox) NextTurn() []llm.Message {
	i.mu.Lock()
	defer i.mu.Unlock()
	return append([]llm.Message(nil), i.turn...)
}

func (i *specInbox) NextStep() []llm.Message {
	i.mu.Lock()
	defer i.mu.Unlock()
	return append([]llm.Message(nil), i.step...)
}

func (i *specInbox) Clear() error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.turn, i.step = nil, nil
	return nil
}

func (i *specInbox) Append(target agent.InboxTarget, message llm.Message) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if target == agent.NextStep {
		i.step = append(i.step, message)
	} else {
		i.turn = append(i.turn, message)
	}
	return nil
}

func (i *specInbox) Prepend(target agent.InboxTarget, message llm.Message) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if target == agent.NextStep {
		i.step = append([]llm.Message{message}, i.step...)
	} else {
		i.turn = append([]llm.Message{message}, i.turn...)
	}
	return nil
}

func (i *specInbox) Replace(llm.MessageID, llm.Message) (bool, error) { return false, nil }
func (i *specInbox) Remove(llm.MessageID) (bool, error)               { return false, nil }

func (i *specInbox) Splice(agent.InboxTarget, int, int, []llm.Message) ([]llm.Message, error) {
	return nil, nil
}

// specModelFor builds the DSH `modelFor(ctx, session)` seam: an AgentModel over
// the registered model-selection projection.
func specModelFor(t *testing.T, h *testHost, s *session.Session) agent.Model {
	t.Helper()
	handle, err := sp.Register(h.root, agent.ModelSelectionProjectionDefinition())
	if err != nil {
		t.Fatal(err)
	}
	return agent.NewAgentModel(
		func() *agent.ModelSelectionProjectionState { return handle.StateOf(s) },
		s, &agent.AgentOptions{Provider: "p", Model: "m"},
	)
}

// specObservationSignal is DSH's `new AbortController().signal` argument the
// passive Remote calls receive in the spec.
func backgroundSignal() context.Context { return context.Background() }

// sessionpersistenceStatus converts one scripted format status.
func sessionpersistenceStatus(status string) sessionpersistence.FormatStatus {
	return sessionpersistence.FormatStatus(status)
}

// remoteErrorOf asserts that err is one Remote failure and returns it.
func remoteErrorOf(t *testing.T, err error) *gateway.RemoteError {
	t.Helper()
	if err == nil {
		t.Fatal("expected a Remote failure, got nil")
	}
	remote := gateway.RemoteErrorOf(err)
	if remote == nil {
		t.Fatalf("expected a Remote failure, got %v", err)
	}
	return remote
}

// errString is a plain error with one message.
func errString(message string) error { return errors.New(message) }

// mustValue parses one canonical event line into its structured value.
func mustValue(t *testing.T, line string) sf.Value {
	t.Helper()
	value, err := sf.ParseJSON([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// jsonOf renders one value the way the wire does, for structural assertions.
func jsonOf(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// ensure the fixture file's imports stay used as the specs grow.
var _ = sessionquery.ObservationPrepared

// loopHost is the loop-backed fixture: the ordinary Host plus the production
// harness the model-routing and compaction cases drive.
type loopHost struct {
	*testHost
	loop *agentlooptestkit.Harness
}

// newLoopHost composes the fixture around the production AgentLoop: the real
// registry factory (create, resume, fork storage) instead of the plain
// registry-only harness. DSH's `mountAgentLoopTestDependencies` +
// `mountAgentLoopTestHarness` pair.
func newLoopHost(
	t *testing.T,
	limits attachment.ImageAttachmentLimits,
	persistence sessionpersistence.SessionPersistence,
) *loopHost {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	h := &loopHost{testHost: &testHost{root: root, attachments: &testAttachmentStore{limits: limits}}}
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{}); err != nil {
		t.Fatal(err)
	}
	harness, err := agentlooptestkit.MountHarness(root)
	if err != nil {
		t.Fatal(err)
	}
	h.loop = harness
	mount(t, root, &commands.Plugin{}, nil)
	mount(t, root, fslocal.Plugin{}, nil)
	mount(t, root, connection.Plugin{}, nil)
	mount(t, root, &agentdefaultmodel.Plugin{}, map[string]any{
		"provider": defaultSelection.Provider, "model": defaultSelection.Model,
	})
	if _, err := root.Provide(attachment.Key, attachment.AttachmentStore(h.attachments)); err != nil {
		t.Fatal(err)
	}
	mount(t, root, fileupload.Plugin{}, nil)
	if persistence != nil {
		if _, err := root.Provide(sessionpersistence.Key, persistence); err != nil {
			t.Fatal(err)
		}
	}
	engine, err := sessionquery.NewSessionQueryEngine(root, sessionquery.Config{}, stubSearchBackend{})
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.Provide(); err != nil {
		t.Fatal(err)
	}
	h.query = engine
	controller, err := NewSessionController(root, Options{ListWorkSliceMs: DefaultListWorkSliceMs})
	if err != nil {
		t.Fatal(err)
	}
	h.controller = controller
	h.sessions, _ = cordis.Get(root, session.Key)
	h.projections, _ = cordis.Get(root, sp.Key)
	h.agents, _ = cordis.Get(root, agent.Key)
	h.llm, _ = cordis.Get(root, llm.Key)
	if h.sessions == nil || h.projections == nil || h.agents == nil || h.llm == nil {
		t.Fatal("fixture services were not provided")
	}
	return h
}

// specFactory is DSH's `composed()` creation factory (session-fork.host.spec.ts):
// a new Session is created from the options' seed and meta, its setup runs, and
// the Agent is published. `resumes` records every resume attempt for the cases
// that assert a fork path never resumes its source.
type specFactory struct {
	sessions *session.SessionStore
	agents   *agent.AgentRegistry
	root     cordis.Context

	// modelProjection, when set, installs the model-selection projection on
	// every Agent this factory creates, which is the agent-loop's
	// `installModelSelection` for the model-selection specs.
	modelProjection *sp.ProjectionHandle[*agent.ModelSelectionProjectionState]

	mu         sync.Mutex
	creates    []agent.CreateAgentOptions
	resumes    []agent.ResumeAgentOptions
	resumeFail error
	resumeHook func(cordis.Context, agent.ResumeAgentOptions) (*agent.AgentHandle, error)
}

// CreateAgent implements agent.AgentFactory.
func (f *specFactory) CreateAgent(owner cordis.Context, options agent.CreateAgentOptions) (*agent.AgentHandle, error) {
	f.mu.Lock()
	f.creates = append(f.creates, options)
	f.mu.Unlock()
	created, err := f.sessions.Create(owner, options.SessionID, &session.CreateSessionOptions{
		Seed: options.Seed, InheritedEventCount: options.InheritedEventCount, Meta: createMeta(options.Meta),
	})
	if err != nil {
		return nil, err
	}
	agentCtx := owner.Isolate("spec-agent")
	stub := &specAgent{
		id: created.ID(), session: created, ctx: agentCtx, status: agent.StatusIdle, inbox: newSpecInbox(),
	}
	if f.modelProjection != nil {
		// The step's own AgentOptions is the Agent's fallback route, exactly as
		// the agent-loop keeps the creation options (DSH `options.agentOptions`).
		stub.options = options.AgentOptions
		if stub.options == nil {
			stub.options = &agent.AgentOptions{}
		}
		stub.model = agent.NewAgentModel(f.modelProjection.ReaderFor(created), created, stub.options)
	}
	if options.Setup != nil {
		if _, err := options.Setup(agentCtx, stub); err != nil {
			return nil, err
		}
	}
	if _, err := f.agents.Register(owner, stub); err != nil {
		return nil, err
	}
	return &agent.AgentHandle{Agent: stub, Dispose: func() error { return nil }}, nil
}

// Resume implements agent.AgentFactory.
func (f *specFactory) Resume(owner cordis.Context, options agent.ResumeAgentOptions) (*agent.AgentHandle, error) {
	f.mu.Lock()
	f.resumes = append(f.resumes, options)
	failure := f.resumeFail
	hook := f.resumeHook
	f.mu.Unlock()
	if hook != nil {
		return hook(owner, options)
	}
	if failure != nil {
		return nil, failure
	}
	stored, ok := f.sessions.Get(options.ResumeSessionID)
	if !ok {
		return nil, &ApiSessionNotFound{SessionID: options.ResumeSessionID}
	}
	stub := &specAgent{id: stored.ID(), session: stored, ctx: owner, status: agent.StatusIdle, inbox: newSpecInbox()}
	if _, err := f.agents.Register(owner, stub); err != nil {
		return nil, err
	}
	return &agent.AgentHandle{Agent: stub, Dispose: func() error { return nil }}, nil
}

// createCount reports how many creations the factory performed.
func (f *specFactory) createCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.creates)
}

// createOptions reports the creation options of one creation.
func (f *specFactory) createOptions(index int) agent.CreateAgentOptions {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.creates[index]
}

// resumeCount reports how many resumptions the factory performed.
func (f *specFactory) resumeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.resumes)
}

// createMeta converts creation metadata to the Session header metadata.
func createMeta(meta *agent.CreateAgentMeta) *session.SessionHeaderMeta {
	if meta == nil {
		return nil
	}
	return &session.SessionHeaderMeta{
		Cwd: meta.Cwd, ParentSession: meta.ParentSession, IsSeeded: meta.IsSeeded,
		Origin: meta.Origin, DelegationDepth: meta.DelegationDepth, AgentPreset: meta.AgentPreset,
	}
}

// composeSpecFactory installs the spec creation factory on one host.
func composeSpecFactory(t *testing.T, h *testHost) *specFactory {
	t.Helper()
	factory := &specFactory{sessions: h.sessions, agents: h.agents, root: h.root}
	if _, err := h.agents.SetFactory(h.root, factory); err != nil {
		t.Fatal(err)
	}
	return factory
}
