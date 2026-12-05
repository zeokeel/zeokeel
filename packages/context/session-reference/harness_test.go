// Go-only test harness for the session-reference suite: synthetic surface
// snapshots, the DSH spec's sessionQuery/sessions/projections/cache/llm/spill
// fakes, and a ToolsService-free resolver built through New().

package sessionreference

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/spill/spill"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// event builds one session event with a JSON-shaped payload.
func event(t *testing.T, typ string, seq int, data any) session.SessionEvent {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	value, err := sf.ParseJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	return session.SessionEvent{Type: typ, Seq: session.SessionSeq(seq), Time: int64(seq), Data: value}
}

// userText is one user/message payload with a single text block.
func userText(text string) map[string]any {
	return map[string]any{
		"id": "m-" + text, "role": "user",
		"content": []any{map[string]any{"type": "text", "text": text}},
		"source":  map[string]any{"kind": "user"},
	}
}

// assistantText is one assistant/message payload with a single text block.
func assistantText(text string) map[string]any {
	return map[string]any{
		"id": "a-" + text, "role": "assistant",
		"content": []any{map[string]any{"type": "text", "text": text}},
		"source":  map[string]any{"kind": "model", "provider": "p", "model": "m"},
	}
}

// snapshotOf builds one surface snapshot for a session header and events.
func snapshotOf(header session.SessionHeader, events []session.SessionEvent) *sessionquery.SessionSurfaceSnapshot {
	captured := session.SessionSeq(0)
	if len(events) > 0 {
		captured = events[len(events)-1].Seq
	}
	return &sessionquery.SessionSurfaceSnapshot{Session: header, CapturedThroughSeq: &captured, Events: events}
}

// fakeQuery is the `sessionQuery` fake.
type fakeQuery struct {
	mu        sync.Mutex
	records   []sessionquery.SessionRecord
	surfaces  map[session.SessionID]*sessionquery.SessionSurfaceSnapshot
	readErr   error
	listErr   error
	readCalls int
}

func (f *fakeQuery) ListSessions(context.Context) ([]sessionquery.SessionRecord, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return append([]sessionquery.SessionRecord{}, f.records...), nil
}

func (f *fakeQuery) ReadSurface(id session.SessionID) (*sessionquery.SessionSurfaceSnapshot, error) {
	f.mu.Lock()
	f.readCalls++
	f.mu.Unlock()
	if f.readErr != nil {
		return nil, f.readErr
	}
	snapshot, ok := f.surfaces[id]
	if !ok {
		return nil, errors.New("session not found")
	}
	return snapshot, nil
}

// fakeSessions is the `sessions` fake.
type fakeSessions struct{ live []*session.Session }

func (f fakeSessions) List() []*session.Session { return f.live }

// fakeProjections answers Snapshot from a key -> value map per session.
type fakeProjections struct {
	values map[session.SessionID]sp.SessionProjectionValues
	err    error
}

func (f fakeProjections) Snapshot(s *session.Session, _ sp.ProjectionKeySelection) (sp.ProjectionSnapshot, error) {
	if f.err != nil {
		return sp.ProjectionSnapshot{}, f.err
	}
	return sp.ProjectionSnapshot{Values: f.values[s.ID()]}, nil
}

// fakeCache answers CachedSnapshot from a key -> value map per session id.
type fakeCache struct {
	values map[session.SessionID]sp.SessionProjectionValues
}

func (f fakeCache) CachedSnapshot(meta session.SessionHeader, _ sp.ProjectionKeySelection) (sp.ProjectionSnapshot, bool, error) {
	values, ok := f.values[meta.ID]
	return sp.ProjectionSnapshot{Values: values}, ok, nil
}

// fakeModelInfo is the `llm` fake.
type fakeModelInfo struct {
	info llm.LlmResolvedModelInfo
	err  error
	// block, when set, waits for it before answering.
	block chan struct{}
}

func (f *fakeModelInfo) ResolveModelInfo(context.Context, string, string) (llm.LlmResolvedModelInfo, error) {
	if f.block != nil {
		<-f.block
	}
	return f.info, f.err
}

// fakeSpill is the `spillStore` fake.
type fakeSpill struct {
	mu      sync.Mutex
	saved   []spill.SaveTextSpill
	locator string
	err     error
}

func (f *fakeSpill) SaveText(_ context.Context, input spill.SaveTextSpill) (spill.SpillRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return spill.SpillRef{}, f.err
	}
	f.saved = append(f.saved, input)
	locator := f.locator
	if locator == "" {
		locator = "/spill/" + input.SuggestedName
	}
	return spill.SpillRef{Locator: spill.SpillLocator(locator), Bytes: len(input.Content), RetrievalHint: "read it"}, nil
}

// resolverEnv is one resolver over fakes.
type resolverEnv struct {
	t       *testing.T
	root    cordis.Context
	resolve *Resolver
	query   *fakeQuery
	cache   fakeCache
	llm     *fakeModelInfo
	spill   *fakeSpill
}

// newResolver mounts a resolver over the given fakes.
func newResolver(t *testing.T, config Config, bound Bindings) *resolverEnv {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	resolved, err := New(root, config, bound)
	if err != nil {
		t.Fatal(err)
	}
	env := &resolverEnv{t: t, root: root, resolve: resolved}
	if query, ok := bound.Query.(*fakeQuery); ok {
		env.query = query
	}
	env.llm, _ = bound.LLM.(*fakeModelInfo)
	env.spill, _ = bound.Spill.(*fakeSpill)
	return env
}

// liveSessions builds attached sessions for the given ids.
func liveSessions(t *testing.T, ids ...string) fakeSessions {
	t.Helper()
	live := fakeSessions{}
	for _, id := range ids {
		header := &session.SessionHeader{Version: session.SessionFormatVersion, ID: session.SessionID(id)}
		s, err := session.NewSession(session.SessionID(id), nil, header, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		live.live = append(live.live, s)
	}
	return live
}

// titleValues wraps a title projection value.
func titleValues(title string) sp.SessionProjectionValues {
	return sp.SessionProjectionValues{"title": title}
}

// agentFor builds an agent stub over a fresh Session with the given cwd.
func agentFor(t *testing.T, root cordis.Context, id, cwd string) coreagent.Agent {
	t.Helper()
	header := &session.SessionHeader{Version: session.SessionFormatVersion, ID: session.SessionID(id), Cwd: cwd}
	s, err := session.NewSession(session.SessionID(id), nil, header, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return agentTestAgent{ctx: root, session: s}
}

// agentTestAgent is a minimal agent.Agent over one Session.
type agentTestAgent struct {
	ctx     cordis.Context
	session *session.Session
}

func (a agentTestAgent) ID() session.SessionID            { return a.session.ID() }
func (a agentTestAgent) Options() *coreagent.AgentOptions { return &coreagent.AgentOptions{} }
func (a agentTestAgent) Session() *session.Session        { return a.session }
func (a agentTestAgent) Model() coreagent.Model           { return nil }
func (a agentTestAgent) Inbox() coreagent.Inbox           { return nil }
func (a agentTestAgent) Status() coreagent.AgentStatus    { return coreagent.StatusIdle }
func (a agentTestAgent) Ctx() cordis.Context              { return a.ctx }
func (a agentTestAgent) Cancel(session.AgentCancelCause, *coreagent.CancelOptions) error {
	return nil
}
func (a agentTestAgent) WhenIdle(context.Context) error { return nil }
func (a agentTestAgent) RunMaintenance(task func(context.Context) (any, error)) (any, error) {
	return task(context.Background())
}
func (a agentTestAgent) Send(llm.Message, coreagent.InboxTarget, bool) error { return nil }
func (a agentTestAgent) Followup(llm.Message) error                          { return nil }
func (a agentTestAgent) Steer(llm.Message) error                             { return nil }
func (a agentTestAgent) Inject(llm.Message) error                            { return nil }

// codedError is a minimal coded error for the NO_ADAPTER case.
type codedError struct{ code string }

func (e codedError) Error() string     { return "coded failure" }
func (e codedError) ErrorCode() string { return e.code }
func (e codedError) ErrorName() string { return "LlmError" }
func (e codedError) Unwrap() error     { return nil }

// spValues aliases the projection values map.
type spValues = sp.SessionProjectionValues

// cordisActive aliases the kernel's Active state.
const cordisActive = cordis.Active

// newRoot builds a disposable root context.
func newRoot(t *testing.T) cordis.Context {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	return root
}

// resolverPlugin mounts the resolver over explicit bindings (the Go-only
// substitute for the DSH spec's `ctx.provide` fakes).
type resolverPlugin struct{ bound Bindings }

func (resolverPlugin) Name() string { return "session-reference-test" }

func (p resolverPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	resolver, err := New(ctx, Config{}, p.bound)
	if err != nil {
		return err
	}
	_, err = ctx.Provide(Key, resolver)
	return err
}

var _ = dsherror.New
