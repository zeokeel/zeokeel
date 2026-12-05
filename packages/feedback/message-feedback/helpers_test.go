// Port of DSH packages/feedback/message-feedback/tests/helpers.ts.

package messagefeedback

import (
	"context"
	"slices"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

type messageFixture struct {
	session             *session.Session
	userMessageID       llm.MessageID
	assistantMessageIDs [2]llm.MessageID
	emptyAssistantID    llm.MessageID
}

var appendOp = &session.SurfaceIntent{SurfaceOp: session.AppendOp}

// appendMessageFixture appends one deterministic transcript used by
// target-validation tests.
func appendMessageFixture(s *session.Session) messageFixture {
	must(s.Append(session.EventTurnStart, map[string]any{"turn": 1}, nil))
	must(s.Append(session.EventStepStart, map[string]any{"turn": 1, "step": 1}, nil))
	user := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Question")}, llm.MessageSource{Kind: "user"})
	must(s.Append(session.EventUserMessage, user, appendOp))
	assistant := func(content ...llm.ContentBlock) llm.MessageID {
		if content == nil {
			content = []llm.ContentBlock{}
		}
		message := llm.CreateAssistantMessage(content, llm.AssistantProviderMetadata{Provider: "test", Model: "test"})
		must(s.Append(session.EventAssistantMessage, map[string]any{"stream": []any{}, "turn": 1, "step": 1, "message": message}, appendOp))
		return message.ID
	}
	first := assistant(llm.TextBlock("First answer"))
	second := assistant(llm.TextBlock("Second answer"))
	empty := assistant()
	must(s.Append(session.EventStepEnd, map[string]any{"turn": 1, "step": 1}, nil))
	must(s.Append(session.EventTurnEnd, map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}, nil))
	return messageFixture{session: s, userMessageID: user.ID, assistantMessageIDs: [2]llm.MessageID{first, second}, emptyAssistantID: empty}
}

// newMessageFixture constructs one cold persistence fixture without
// publishing a live Session.
func newMessageFixture(rawID string, createdAt int64, cwd string) messageFixture {
	if createdAt == 0 {
		createdAt = 1_700_000_000_000
	}
	header := session.SessionHeader{Version: session.SessionFormatVersion, ID: session.SessionID(rawID), CreatedAt: createdAt, Cwd: cwd}
	return appendMessageFixture(must(session.NewSession(header.ID, []session.SessionEvent{}, &header, nil, nil)))
}

type storedSession struct {
	meta   session.SessionHeader
	events []session.SessionEvent
}

// testPersistence is a minimal controllable persistence provider.
type testPersistence struct {
	mu            sync.Mutex
	durable       map[session.SessionID]*storedSession
	readFailure   error
	appendFailure error
	flushFailure  error
	openCalls     []sessionpersistence.SessionAccess
	closeCalls    int
	appendCalls   int
	statCalls     int
	readCalls     int
	onRead        func()
	onStat        func()
}

func newTestPersistence() *testPersistence {
	return &testPersistence{durable: map[session.SessionID]*storedSession{}}
}

func (p *testPersistence) Create(_ context.Context, header session.SessionHeader, _ *sessionpersistence.SessionPersistenceCreateOptions) (sessionpersistence.SessionHandle, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.durable[header.ID]; ok {
		return nil, &sessionpersistence.SessionAlreadyExistsError{SessionID: header.ID}
	}
	stored := &storedSession{meta: header}
	p.durable[header.ID] = stored
	return &testHandle{p: p, stored: stored, access: sessionpersistence.AccessWrite}, nil
}

func (*testPersistence) Flush(context.Context) error { return nil }

func (p *testPersistence) Open(_ context.Context, id session.SessionID, access sessionpersistence.SessionAccess) (sessionpersistence.SessionHandle, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.openCalls = append(p.openCalls, access)
	stored, ok := p.durable[id]
	if !ok {
		return nil, &sessionpersistence.SessionPersistenceNotFoundError{SessionID: id}
	}
	return &testHandle{p: p, stored: stored, access: access}, nil
}

func (p *testPersistence) Stat(_ context.Context, id session.SessionID) (*sessionpersistence.SessionPersistenceSnapshot, error) {
	p.mu.Lock()
	p.statCalls++
	hook := p.onStat
	p.mu.Unlock()
	if hook != nil {
		hook()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	stored, ok := p.durable[id]
	if !ok {
		return nil, nil
	}
	return &sessionpersistence.SessionPersistenceSnapshot{Header: stored.meta}, nil
}

func (p *testPersistence) List(context.Context) ([]sessionpersistence.SessionPersistenceSnapshot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []sessionpersistence.SessionPersistenceSnapshot
	for _, stored := range p.durable {
		out = append(out, sessionpersistence.SessionPersistenceSnapshot{Header: stored.meta})
	}
	return out, nil
}

func (p *testPersistence) persist(s *session.Session) {
	p.setDurable(s.Header(), s.Events())
}

func (p *testPersistence) setDurable(meta session.SessionHeader, events []session.SessionEvent) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.durable[meta.ID] = &storedSession{meta: meta, events: slices.Clone(events)}
}

func (p *testPersistence) events(id session.SessionID) []session.SessionEvent {
	p.mu.Lock()
	defer p.mu.Unlock()
	if stored, ok := p.durable[id]; ok {
		return slices.Clone(stored.events)
	}
	return nil
}

type testHandle struct {
	p      *testPersistence
	stored *storedSession
	access sessionpersistence.SessionAccess
	closed bool
}

func (h *testHandle) ID() session.SessionID                         { return h.stored.meta.ID }
func (h *testHandle) Header() session.SessionHeader                 { return h.stored.meta }
func (h *testHandle) InheritedEventCount() session.SessionLogOffset { return 0 }
func (h *testHandle) Access() sessionpersistence.SessionAccess      { return h.access }
func (h *testHandle) closedError(op string) error {
	return &sessionpersistence.SessionHandleClosedError{SessionID: h.ID(), Operation: op}
}
func (h *testHandle) readOnly(op string) error {
	return &sessionpersistence.SessionReadOnlyError{SessionID: h.ID(), Operation: op}
}

func (h *testHandle) Read(_ context.Context, offset, length int) (sessionpersistence.SessionHandleReadResult, error) {
	if h.closed {
		return sessionpersistence.SessionHandleReadResult{}, h.closedError("read")
	}
	h.p.mu.Lock()
	h.p.readCalls++
	failure, hook := h.p.readFailure, h.p.onRead
	h.p.mu.Unlock()
	if failure != nil {
		return sessionpersistence.SessionHandleReadResult{}, failure
	}
	if hook != nil {
		hook()
	}
	h.p.mu.Lock()
	defer h.p.mu.Unlock()
	var events []session.SessionEvent
	for _, event := range h.stored.events {
		if int(event.Seq) >= offset && len(events) < length {
			events = append(events, event)
		}
	}
	return sessionpersistence.SessionHandleReadResult{EventState: session.SeedDetached, Events: events}, nil
}

func (h *testHandle) Append(_ context.Context, events []session.SessionEvent) error {
	if h.closed {
		return h.closedError("append")
	}
	if h.access != sessionpersistence.AccessWrite {
		return h.readOnly("append")
	}
	h.p.mu.Lock()
	defer h.p.mu.Unlock()
	if h.p.appendFailure != nil {
		return h.p.appendFailure
	}
	h.p.appendCalls++
	h.stored.events = append(slices.Clone(h.stored.events), events...)
	return nil
}

func (h *testHandle) Flush(context.Context) error {
	if h.closed {
		return h.closedError("flush")
	}
	if h.access != sessionpersistence.AccessWrite {
		return h.readOnly("flush")
	}
	h.p.mu.Lock()
	defer h.p.mu.Unlock()
	return h.p.flushFailure
}

func (h *testHandle) Close() error {
	h.closed = true
	h.p.mu.Lock()
	h.p.closeCalls++
	h.p.mu.Unlock()
	return nil
}

type testHarness struct {
	root        cordis.Context
	persistence *testPersistence
	sessions    *session.SessionStore
	service     *MessageFeedbackService
	fiber       *cordis.Fiber
}

// setupHarness composes feedback over a controllable persistence backend.
func setupHarness(t *testing.T, maxNoteBytes float64) *testHarness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	must(root.Plugin(session.Plugin{}, nil))
	persistence := newTestPersistence()
	must(root.Provide(sessionpersistence.Key, sessionpersistence.SessionPersistence(persistence)))
	fiber := must(root.Plugin(&Plugin{}, map[string]any{"maxNoteBytes": maxNoteBytes}))
	if fiber.State() != cordis.Active {
		t.Fatal(fiber.Error())
	}
	service, _ := root.Get(Key)
	sessions, _ := root.Get(session.Key)
	return &testHarness{root: root, persistence: persistence, sessions: sessions, service: service, fiber: fiber}
}
