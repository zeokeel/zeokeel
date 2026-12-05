// Shared harness for the port of DSH
// packages/experimental/tool-session-query/tests/tool-session-query.spec.ts:
// the five tools over the real session store, projections, agent registry,
// tool runtime, and a real SessionQueryEngine whose full-text backend and
// method spies are scripted (DSH `FakeQuery` plus `vi.spyOn`).

package toolsessionquery

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	timeoutpolicy "github.com/zeokeel/zeokeel/packages/guard/timeout-policy"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	sessiontitle "github.com/zeokeel/zeokeel/packages/session/session-title"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

// spy is one scripted method replacement: queued one-shot implementations
// (DSH `mock*Once`) take precedence over a persistent one.
type spy[F any] struct {
	mu    sync.Mutex
	once  []F
	impl  F
	set   bool
	calls int
}

func (s *spy[F]) next() (F, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if len(s.once) > 0 {
		f := s.once[0]
		s.once = s.once[1:]
		return f, true
	}
	return s.impl, s.set
}

func (s *spy[F]) always(f F) {
	s.mu.Lock()
	s.impl, s.set = f, true
	s.mu.Unlock()
}

func (s *spy[F]) onceDo(f F) {
	s.mu.Lock()
	s.once = append(s.once, f)
	s.mu.Unlock()
}

func (s *spy[F]) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

type (
	filterFn  = func(context.Context, []sq.SessionResultFilter) ([]sq.SessionRecord, error)
	traceFn   = func(context.Context, session.SessionID) (*sq.SessionLineageTrace, error)
	eventFn   = func(context.Context, sq.SessionEventTraceRequest) (*sq.SessionEventTraceObservation, error)
	readFn    = func(context.Context, sq.SessionEventReadRequest) (*sq.SessionEventWindow, error)
	titlesFn  = func(context.Context, []session.SessionID) ([]sq.SessionTitleObservationResult, error)
	searchFn  = func(sq.SessionSearchRequest, context.Context) (sq.SessionSearchPage[sq.SessionSearchHit], error)
	eSearchFn = func(sq.SessionEventSearchRequest, context.Context) (sq.SessionEventSearchPage, error)
)

// fakeState is DSH `FakeQuery`'s static state plus the method spies.
type fakeState struct {
	mu              sync.Mutex
	sessionSearch   searchFn
	eventSearch     eSearchFn
	sessionRequests []sq.SessionSearchRequest
	eventRequests   []sq.SessionEventSearchRequest
	searchSignals   []context.Context
	titles          map[session.SessionID]any

	filterSessions     spy[filterFn]
	filterSignals      []context.Context
	traceSession       spy[traceFn]
	traceEvent         spy[eventFn]
	readEvent          spy[readFn]
	readTitleSnapshots spy[titlesFn]
	titleCalls         [][]session.SessionID
	titleSignals       []context.Context
}

func newFakeState() *fakeState {
	state := &fakeState{titles: map[session.SessionID]any{}}
	state.sessionSearch = func(sq.SessionSearchRequest, context.Context) (sq.SessionSearchPage[sq.SessionSearchHit], error) {
		return sq.SessionSearchPage[sq.SessionSearchHit]{Items: []sq.SessionSearchHit{}}, nil
	}
	state.eventSearch = func(request sq.SessionEventSearchRequest, _ context.Context) (sq.SessionEventSearchPage, error) {
		return sq.SessionEventSearchPage{Session: header(string(request.SessionID), "/work", 1, ""),
			SessionSearchPage: sq.SessionSearchPage[sq.SessionEventSearchHit]{Items: []sq.SessionEventSearchHit{}}}, nil
	}
	return state
}

func (s *fakeState) setSessionSearch(f searchFn) { s.mu.Lock(); s.sessionSearch = f; s.mu.Unlock() }
func (s *fakeState) setEventSearch(f eSearchFn)  { s.mu.Lock(); s.eventSearch = f; s.mu.Unlock() }

func (s *fakeState) sessionReqs() []sq.SessionSearchRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sq.SessionSearchRequest{}, s.sessionRequests...)
}

func (s *fakeState) eventReqs() []sq.SessionEventSearchRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sq.SessionEventSearchRequest{}, s.eventRequests...)
}

// SearchSessions implements sq.SearchBackend (DSH `FakeQuery.searchSessions`).
func (s *fakeState) SearchSessions(signal context.Context, request sq.SessionSearchRequest) (sq.SessionSearchPage[sq.SessionSearchHit], error) {
	s.mu.Lock()
	s.sessionRequests = append(s.sessionRequests, request)
	s.searchSignals = append(s.searchSignals, signal)
	search := s.sessionSearch
	s.mu.Unlock()
	return search(request, signal)
}

// SearchEvents implements sq.SearchBackend (DSH `FakeQuery.searchEvents`).
func (s *fakeState) SearchEvents(signal context.Context, request sq.SessionEventSearchRequest) (sq.SessionEventSearchPage, error) {
	s.mu.Lock()
	s.eventRequests = append(s.eventRequests, request)
	s.searchSignals = append(s.searchSignals, signal)
	search := s.eventSearch
	s.mu.Unlock()
	return search(request, signal)
}

// fakeQuery is the per-call service view: the real engine behind the spies.
type fakeQuery struct {
	engine *sq.SessionQueryEngine
	state  *fakeState
}

func (q fakeQuery) FilterSessions(signal context.Context, filters []sq.SessionResultFilter) ([]sq.SessionRecord, error) {
	q.state.mu.Lock()
	q.state.filterSignals = append(q.state.filterSignals, signal)
	q.state.mu.Unlock()
	if f, ok := q.state.filterSessions.next(); ok {
		return f(signal, filters)
	}
	return q.engine.FilterSessions(signal, filters)
}

func (q fakeQuery) SearchSessions(signal context.Context, request sq.SessionSearchRequest) (sq.SessionSearchPage[sq.SessionSearchHit], error) {
	return q.engine.SearchSessions(signal, request)
}

func (q fakeQuery) SearchEvents(signal context.Context, request sq.SessionEventSearchRequest) (sq.SessionEventSearchPage, error) {
	return q.engine.SearchEvents(signal, request)
}

func (q fakeQuery) TraceSession(signal context.Context, id session.SessionID) (*sq.SessionLineageTrace, error) {
	if f, ok := q.state.traceSession.next(); ok {
		return f(signal, id)
	}
	return q.engine.TraceSession(signal, id)
}

func (q fakeQuery) TraceEvent(signal context.Context, request sq.SessionEventTraceRequest) (*sq.SessionEventTraceObservation, error) {
	if f, ok := q.state.traceEvent.next(); ok {
		return f(signal, request)
	}
	return q.engine.TraceEvent(signal, request)
}

func (q fakeQuery) ReadEvent(signal context.Context, request sq.SessionEventReadRequest) (*sq.SessionEventWindow, error) {
	if f, ok := q.state.readEvent.next(); ok {
		return f(signal, request)
	}
	return q.engine.ReadEvent(signal, request)
}

// ReadTitleSnapshots is DSH `FakeQuery.readTitleSnapshots`: the real batch
// with scripted titles and failures, unless a spy replaces it.
func (q fakeQuery) ReadTitleSnapshots(signal context.Context, ids []session.SessionID) ([]sq.SessionTitleObservationResult, error) {
	q.state.mu.Lock()
	q.state.titleCalls = append(q.state.titleCalls, append([]session.SessionID{}, ids...))
	q.state.titleSignals = append(q.state.titleSignals, signal)
	q.state.mu.Unlock()
	if f, ok := q.state.readTitleSnapshots.next(); ok {
		return f(signal, ids)
	}
	observations, err := q.engine.ReadTitleSnapshots(signal, ids)
	if err != nil {
		return nil, err
	}
	out := make([]sq.SessionTitleObservationResult, len(observations))
	for index, observation := range observations {
		q.state.mu.Lock()
		value, scripted := q.state.titles[observation.SessionID]
		q.state.mu.Unlock()
		switch typed := value.(type) {
		case error:
			out[index] = sq.SessionTitleObservationResult{SessionID: observation.SessionID, Status: sq.StatusRejected, Reason: typed}
			continue
		case string:
			if scripted && observation.Status != sq.StatusRejected {
				copied := *observation.Value
				copied.Title = &sessiontitle.SessionTitleSnapshot{
					SessionTitleEventData: sessiontitle.SessionTitleEventData{Title: typed, MessageSeqs: []session.SessionSeq{},
						Source: sessiontitle.SessionTitleSource{Kind: "fallback"}},
					UpdatedAt: 1,
				}
				observation.Value = &copied
			}
		}
		out[index] = observation
	}
	return out, nil
}

// provideFakeQuery provides a real SessionQueryEngine over the scripted
// backend as `ctx.sessionQuery` (DSH `ctx.plugin(FakeQuery)`).
type provideFakeQuery struct{ state *fakeState }

func (provideFakeQuery) Name() string { return "fake-session-query" }
func (provideFakeQuery) Inject() []string {
	return []string{session.ServiceName, sessionprojection.ServiceName}
}
func (p provideFakeQuery) Activate(ctx cordis.Context, _ cordis.Value) error {
	engine, err := sq.NewSessionQueryEngine(ctx, sq.Config{}, p.state)
	if err != nil {
		return err
	}
	return engine.Provide()
}

// fakeAgent is DSH's structural `{ id, session }` Agent.
type fakeAgent struct {
	agent.Agent
	session *session.Session
}

func (a *fakeAgent) ID() session.SessionID     { return a.session.ID() }
func (a *fakeAgent) Session() *session.Session { return a.session }

// mounted is one composed tool host.
type mounted struct {
	t      *testing.T
	ctx    cordis.Context
	fiber  *cordis.Fiber
	caller *session.Session
	state  *fakeState
	store  *session.SessionStore
	calls  int
}

type mountOptions struct {
	config         map[string]any
	callerCwd      *string
	noCallerCwd    bool
	enforceTimeout bool
}

func mustMount(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

// mount composes the host (DSH `mount`).
func mount(t *testing.T, options mountOptions) *mounted {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	mustMount(t, ctx, session.Plugin{}, nil)
	mustMount(t, ctx, sessionprojection.Plugin{}, nil)
	mustMount(t, ctx, &agent.Plugin{}, nil)
	mustMount(t, ctx, &systemprompt.Plugin{}, map[string]any{})
	mustMount(t, ctx, &tools.Plugin{}, nil)
	mustMount(t, ctx, toolregistrynative.Plugin{}, nil)
	if options.enforceTimeout {
		mustMount(t, ctx, &timeoutpolicy.Plugin{}, nil)
	}
	state := newFakeState()
	mustMount(t, ctx, provideFakeQuery{state}, nil)
	config := map[string]any{}
	for key, value := range options.config {
		config[key] = value
	}
	fiber := mustMount(t, ctx, &Plugin{wrap: func(engine *sq.SessionQueryEngine) queryService {
		return fakeQuery{engine: engine, state: state}
	}}, config)
	store, _ := cordis.Get(ctx, session.Key)
	m := &mounted{t: t, ctx: ctx, fiber: fiber, state: state, store: store}
	cwd := "/work"
	if options.callerCwd != nil {
		cwd = *options.callerCwd
	}
	if options.noCallerCwd {
		cwd = ""
	}
	m.caller = m.createSession("caller", cwd, 10, "")
	openStep(t, m.caller, "prior needle")
	return m
}

// createSession is DSH `createSession`.
func (m *mounted) createSession(id, cwd string, createdAt int64, parent session.SessionID) *session.Session {
	m.t.Helper()
	s, err := m.store.Create(m.ctx, session.SessionID(id), &session.CreateSessionOptions{
		Meta: &session.SessionHeaderMeta{CreatedAt: &createdAt, Cwd: cwd, ParentSession: parent},
	})
	if err != nil {
		m.t.Fatalf("create %s: %v", id, err)
	}
	return s
}

func appendUser(t *testing.T, s *session.Session, text string) session.SessionEvent {
	t.Helper()
	event, err := s.Append("user/message", llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)},
		llm.MessageSource{Kind: llm.SourceUser}), &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func appendRaw(t *testing.T, s *session.Session, eventType string, data any) session.SessionEvent {
	t.Helper()
	event, err := s.Append(eventType, data, nil)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

// openStep is DSH `openStep`.
func openStep(t *testing.T, s *session.Session, text string) {
	t.Helper()
	appendRaw(t, s, "turn/start", map[string]any{"turn": 1})
	appendUser(t, s, text)
	appendRaw(t, s, "step/start", map[string]any{"turn": 1, "step": 1})
}

func header(id, cwd string, createdAt int64, parent session.SessionID) session.SessionHeader {
	return session.SessionHeader{Version: session.SessionFormatVersion, ID: session.SessionID(id), CreatedAt: createdAt, Cwd: cwd, ParentSession: parent}
}

func sessionHit(id, cwd, text string, parent session.SessionID) sq.SessionSearchHit {
	if text == "" {
		text = "needle excerpt"
	}
	return sq.SessionSearchHit{
		SessionRecord: sq.SessionRecord{Header: header(id, cwd, 100, parent), Live: true},
		BestMatch: sq.SessionEventSearchHit{
			SessionEventRecord: sq.SessionEventRecord{SessionID: session.SessionID(id), Seq: 4, Type: "assistant/message", Time: 200, Surface: "current"},
			Snippet:            text,
		},
	}
}

func eventHit(id session.SessionID, seq session.SessionSeq, text string) sq.SessionEventSearchHit {
	if text == "" {
		text = "needle excerpt"
	}
	return sq.SessionEventSearchHit{
		SessionEventRecord: sq.SessionEventRecord{SessionID: id, Seq: seq, Type: "user/message", Time: 200 + int64(seq), Surface: "current"},
		Snippet:            text,
	}
}

func hitPage(items ...sq.SessionSearchHit) sq.SessionSearchPage[sq.SessionSearchHit] {
	return sq.SessionSearchPage[sq.SessionSearchHit]{Items: items}
}

// call executes one tool for the caller (or the given agent).
func (m *mounted) call(name, arguments string) tools.ToolExecutionResult {
	return m.callWith(name, arguments, nil, nil)
}

func (m *mounted) callWith(name, arguments string, as agent.Agent, signal context.Context) tools.ToolExecutionResult {
	m.t.Helper()
	m.calls++
	if as == nil {
		as = &fakeAgent{session: m.caller}
	}
	if signal == nil {
		signal = context.Background()
	}
	result, err := tooltestkit.ExecuteToolFixture(m.ctx, tools.ToolExecutionInput{
		Name: name, Arguments: json.RawMessage(arguments), CallID: llm.ToolCallID("call-" + itoa(m.calls)), Signal: signal, Agent: as,
	})
	if err != nil {
		m.t.Fatalf("execute %s: %v", name, err)
	}
	return result
}

// start runs one call in the background.
func (m *mounted) start(name, arguments string, signal context.Context) <-chan tools.ToolExecutionResult {
	done := make(chan tools.ToolExecutionResult, 1)
	m.calls++
	callID := llm.ToolCallID("call-" + itoa(m.calls))
	caller := &fakeAgent{session: m.caller}
	go func() {
		result, err := tooltestkit.ExecuteToolFixture(m.ctx, tools.ToolExecutionInput{
			Name: name, Arguments: json.RawMessage(arguments), CallID: callID, Signal: signal, Agent: caller,
		})
		if err != nil {
			result = tools.ToolExecutionResult{IsError: true, Content: []llm.ContentBlock{llm.TextBlock("fixture: " + err.Error())}}
		}
		done <- result
	}()
	return done
}

func itoa(value int) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func text(result tools.ToolExecutionResult) string {
	parts := []string{}
	for _, block := range result.Content {
		if block.Type == llm.BlockText {
			parts = append(parts, block.Text)
		} else {
			parts = append(parts, "")
		}
	}
	return strings.Join(parts, "\n")
}

func errorCodeOf(result tools.ToolExecutionResult) string {
	if !result.IsError || result.Error == nil || result.Error.Info == nil {
		return ""
	}
	return result.Error.Info.Code
}

func asJSON(value any) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

// warnings lists the warning records the tool logged.
func (m *mounted) warnings() []string {
	out := []string{}
	for _, record := range m.ctx.Logger().Service().Records() {
		if record.Level == cordis.LogWarn && strings.HasPrefix(record.Message, "tool-session-query:") {
			out = append(out, record.Message)
		}
	}
	return out
}

func (m *mounted) warned(fragment string) bool {
	for _, warning := range m.warnings() {
		if strings.Contains(warning, fragment) {
			return true
		}
	}
	return false
}

// record reads one live session record from the real engine.
func (m *mounted) record(id session.SessionID) sq.SessionRecord {
	m.t.Helper()
	engine, _ := cordis.Get(m.ctx, sq.Key)
	value := string(id)
	records, err := engine.FilterSessions(nil, []sq.SessionResultFilter{{Kind: sq.FilterID, Values: []*string{&value}}})
	if err != nil || len(records) != 1 {
		m.t.Fatalf("record %s: %v %v", id, records, err)
	}
	return records[0]
}

func (m *mounted) engine() *sq.SessionQueryEngine {
	engine, _ := cordis.Get(m.ctx, sq.Key)
	return engine
}

func waitFor(t *testing.T, predicate func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !predicate() {
		if time.Now().After(deadline) {
			t.Fatal("condition never held")
		}
		time.Sleep(time.Millisecond)
	}
}

func str(value string) *string { return &value }

func titleSnapshot(value string) *sessiontitle.SessionTitleSnapshot {
	return &sessiontitle.SessionTitleSnapshot{
		SessionTitleEventData: sessiontitle.SessionTitleEventData{Title: value, MessageSeqs: []session.SessionSeq{},
			Source: sessiontitle.SessionTitleSource{Kind: "fallback"}},
		UpdatedAt: 1,
	}
}
