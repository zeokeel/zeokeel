// Port of DSH packages/core/agent/tests/agent.spec.ts.

package agent_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	typertregistry "github.com/zeokeel/zeokeel/packages/typert/registry"
)

type logSink struct {
	mu       sync.Mutex
	warnings []string
}

func (s *logSink) Export(record cordis.LogRecord) {
	if record.Level != cordis.LogWarn {
		return
	}
	s.mu.Lock()
	s.warnings = append(s.warnings, record.Message)
	s.mu.Unlock()
}

func (s *logSink) list() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.warnings...)
}

func root(t *testing.T) cordis.Context {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	return ctx
}

func harness(t *testing.T) (cordis.Context, *agent.AgentRegistry) {
	t.Helper()
	ctx := root(t)
	registry, err := agenttest.Mount(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, registry
}

func stub(ctx cordis.Context, id string) *agenttest.Stub { return agenttest.New(ctx, id, "") }

// must panics on err (a panic fails the test); Go cannot spread a
// multi-value call after another argument.
func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func wantErr(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error %v, want %q", err, want)
	}
}

func TestWaitsForItsProjectionOwnerAndReadsTurnPositionsWithoutALoop(t *testing.T) {
	ctx := root(t)
	fiber := must(ctx.Plugin(&agent.Plugin{}, nil))
	if _, ok := cordis.Get(ctx, agent.Key); ok {
		t.Fatal("agents is available before sessionProjections")
	}
	must(ctx.Plugin(sessionprojection.Plugin{}, nil))
	registry, ok := cordis.Get(ctx, agent.Key)
	if !ok || fiber.State() != cordis.Active {
		t.Fatalf("agents missing: %v", fiber.State())
	}
	s := must(session.NewSession("turn-positions", nil, nil, nil, nil))
	if got := *registry.TurnBoundaryOf(s); !reflect.DeepEqual(got, agent.TurnBoundaryProjection{}) {
		t.Fatalf("%+v", got)
	}
	turn := must(s.Append(session.EventTurnStart, session.TurnStartData{Turn: 3}, nil))
	step := must(s.Append(session.EventStepStart, session.StepData{Turn: 3, Step: 1}, nil))
	got := registry.TurnBoundaryOf(s)
	if *got.OpenTurnStartSeq != turn.Seq || *got.LastStepStartSeq != step.Seq || *got.LastStepBoundary != (agent.StepBoundary{Kind: "start", Seq: step.Seq}) || got.LastTurn != 3 {
		t.Fatalf("%+v", got)
	}
	must(s.Append(session.EventTurnEnd, session.TurnEndData{Turn: 3, Reason: session.TurnEndReason{Kind: "completed"}}, nil))
	got = registry.TurnBoundaryOf(s)
	if got.OpenTurnStartSeq != nil || got.LastTurn != 3 {
		t.Fatalf("%+v", got)
	}
	projections, _ := cordis.Get(ctx, sessionprojection.Key)
	rows := must(projections.Checkpoint(s))
	if _, ok := rows["turnBoundary"]; !ok {
		t.Fatalf("checkpoint rows %v", rows)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	fresh := must(session.NewSession("turn-positions-after-unload", nil, nil, nil, nil))
	if rows := must(projections.Checkpoint(fresh)); len(rows) != 0 {
		if _, ok := rows["turnBoundary"]; ok {
			t.Fatal("released unit still folds")
		}
	}
}

func TestContributesAgentLookupAndScopedContextProvidersWhileTypertIsLive(t *testing.T) {
	ctx := root(t)
	must(ctx.Plugin(sessionprojection.Plugin{}, nil))
	agentFiber := must(ctx.Plugin(&agent.Plugin{}, nil))
	must(ctx.Plugin(typertregistry.Plugin{}, nil))
	registry, _ := cordis.Get(ctx, agent.Key)
	a := stub(ctx, "remote-agent")
	dispose := must(registry.Register(ctx, a))

	lookups := typertregistry.Of(ctx).Lookups()
	lookup, ok := lookups.Get("agent")
	if !ok || lookup.Parameter != "agent" || lookup.Wire != "agentId" || lookup.Resource != "session" ||
		lookup.HostTypeSymbol != "@deepseek-ai/dsh-agent#Agent" || lookup.WireTypeSymbol != "@deepseek-ai/dsh-session/types#SessionId" {
		t.Fatalf("%+v %v", lookup, ok)
	}
	if resolved := must(lookup.Resolve(context.Background(), "remote-agent")); resolved != agent.Agent(a) {
		t.Fatalf("resolved %v", resolved)
	}
	contexts := typertregistry.Of(ctx).Contexts()
	host, ok := contexts.GetHost("agent")
	if !ok || host.Wire != "agentId" || host.Resource != "session" {
		t.Fatalf("%+v %v", host, ok)
	}
	scoped, found, err := host.Resolve(context.Background(), "remote-agent")
	if err != nil || !found || scoped.FiberID() != a.Ctx().FiberID() {
		t.Fatalf("context %v %v", found, err)
	}

	dispose()
	if resolved := must(lookup.Resolve(context.Background(), "remote-agent")); resolved != nil {
		t.Fatalf("resolved after dispose: %v", resolved)
	}
	if err := agentFiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := lookups.Get("agent"); ok {
		t.Fatal("lookup survives the registry")
	}
	if _, ok := contexts.GetHost("agent"); ok {
		t.Fatal("context survives the registry")
	}
}

func lifecycle(t *testing.T, ctx cordis.Context) *[]string {
	t.Helper()
	var mu sync.Mutex
	events := &[]string{}
	must(agent.OnCreated(ctx, func(_ context.Context, p agent.CreatedPayload) error {
		mu.Lock()
		*events = append(*events, "created:"+string(p.Agent.ID()))
		mu.Unlock()
		return nil
	}))
	must(agent.OnDisposed(ctx, func(p agent.DisposedPayload) error {
		mu.Lock()
		*events = append(*events, "disposed:"+string(p.Agent.ID()))
		mu.Unlock()
		return nil
	}))
	return events
}

func TestRegistersExactEntriesEmitsLifecycleEventsAndUnregistersOnOwnerDisposal(t *testing.T) {
	ctx, registry := harness(t)
	events := lifecycle(t, ctx)
	a := stub(ctx, "a1")
	dispose := must(registry.Register(ctx, a))
	if got, ok := registry.Get("a1"); !ok || got != agent.Agent(a) {
		t.Fatal("get")
	}
	if list := registry.List(); len(list) != 1 || list[0] != agent.Agent(a) {
		t.Fatalf("list %v", list)
	}
	_, err := registry.Register(ctx, stub(ctx, "a1"))
	wantErr(t, err, "already registered")
	dispose()
	if _, ok := registry.Get("a1"); ok {
		t.Fatal("still registered")
	}
	if !reflect.DeepEqual(*events, []string{"created:a1", "disposed:a1"}) {
		t.Fatalf("%v", *events)
	}
}

func TestRejectsAnAgentWhoseRegistryAndSessionIdentitiesDiffer(t *testing.T) {
	ctx, registry := harness(t)
	a := agenttest.WithSession(ctx, must(session.NewSession("session-id", nil, nil, nil, nil)))
	a.SetID("agent-id")
	_, err := registry.Enter(a)
	if err == nil || err.Error() != `agent id "agent-id" does not match session id "session-id"` {
		t.Fatal(err)
	}
	if len(registry.List()) != 0 {
		t.Fatal("entered")
	}
}

func TestRollsAnEntryBackAndPairsAPartiallyDeliveredCreationWhenAListenerThrows(t *testing.T) {
	ctx, registry := harness(t)
	events := lifecycle(t, ctx)
	must(agent.OnCreated(ctx, func(context.Context, agent.CreatedPayload) error { panic(errors.New("creation veto")) }))
	_, err := registry.Register(ctx, stub(ctx, "vetoed"))
	wantErr(t, err, "creation veto")
	if _, ok := registry.Get("vetoed"); ok {
		t.Fatal("registered")
	}
	// The disposed listener was registered before the veto, so it observes
	// the pairing edge.
	if !reflect.DeepEqual(*events, []string{"created:vetoed", "disposed:vetoed"}) {
		t.Fatalf("%v", *events)
	}
}

func TestRollsBackCreationRejectionAndContainsEveryDisposalListenerFailure(t *testing.T) {
	ctx, registry := harness(t)
	sink := &logSink{}
	must(ctx.LogExporter(sink))
	var heard []string
	must(agent.OnCreated(ctx, func(context.Context, agent.CreatedPayload) error { return errors.New("created async") }))
	must(agent.OnCreated(ctx, func(context.Context, agent.CreatedPayload) error { heard = append(heard, "unreachable"); return nil }))
	must(agent.OnDisposed(ctx, func(agent.DisposedPayload) error { panic(errors.New("disposed sync")) }))
	must(agent.OnDisposed(ctx, func(agent.DisposedPayload) error { return errors.New("disposed async") }))
	must(agent.OnDisposed(ctx, func(p agent.DisposedPayload) error { heard = append(heard, string(p.Agent.ID())); return nil }))

	_, err := registry.Register(ctx, stub(ctx, "contained"))
	wantErr(t, err, "created async")
	if !reflect.DeepEqual(heard, []string{"contained"}) || len(registry.List()) != 0 {
		t.Fatalf("%v %v", heard, registry.List())
	}
	want := []string{
		`agent "contained": agent/disposed listener threw: disposed sync`,
		`agent "contained": agent/disposed listener rejected: disposed async`,
	}
	if got := sink.list(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%q", got)
	}
}

func TestAwaitsEachCreationListenerBeforeTheNextListenerAndRegistrationCompletion(t *testing.T) {
	ctx, registry := harness(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	var mu sync.Mutex
	var order []string
	push := func(entry string) { mu.Lock(); order = append(order, entry); mu.Unlock() }
	must(agent.OnCreated(ctx, func(context.Context, agent.CreatedPayload) error {
		push("first:start")
		close(entered)
		<-release
		push("first:end")
		return nil
	}))
	must(agent.OnCreated(ctx, func(context.Context, agent.CreatedPayload) error { push("second"); return nil }))
	a := stub(ctx, "serial")
	done := make(chan func())
	go func() {
		dispose, err := registry.Register(ctx, a)
		if err != nil {
			t.Error(err)
		}
		push("ready")
		done <- dispose
	}()
	<-entered
	mu.Lock()
	if !reflect.DeepEqual(order, []string{"first:start"}) {
		t.Fatalf("%v", order)
	}
	mu.Unlock()
	wantErr(t, registry.Announce(nil, a, agent.SourceStartup), "already announced")
	close(release)
	dispose := <-done
	if !reflect.DeepEqual(order, []string{"first:start", "first:end", "second", "ready"}) {
		t.Fatalf("%v", order)
	}
	dispose()
}

func TestSeparatesEntryFromAnnouncementAndStaleDetachCannotRemoveAReplacement(t *testing.T) {
	ctx, registry := harness(t)
	events := lifecycle(t, ctx)
	first := stub(ctx, "split")
	detachFirst := must(registry.Enter(first))
	if len(*events) != 0 {
		t.Fatal("entry announced")
	}
	if err := registry.Announce(nil, first, agent.SourceStartup); err != nil {
		t.Fatal(err)
	}
	wantErr(t, registry.Announce(nil, first, agent.SourceStartup), "already announced")
	detachFirst()
	detachFirst()

	replacement := stub(ctx, "split")
	detachReplacement := must(registry.Enter(replacement))
	detachFirst()
	if got, _ := registry.Get("split"); got != agent.Agent(replacement) {
		t.Fatal("replacement removed")
	}
	wantErr(t, registry.Announce(nil, first, agent.SourceStartup), "not live")
	detachReplacement()
	if !reflect.DeepEqual(*events, []string{"created:split", "disposed:split"}) {
		t.Fatalf("%v", *events)
	}
}

func TestDefersDetachRequestedByACreationListenerUntilThatDispatchUnwinds(t *testing.T) {
	ctx, registry := harness(t)
	var order []string
	a := stub(ctx, "reentrant")
	var detach func()
	is := func() bool { got, _ := registry.Get(a.ID()); return got == agent.Agent(a) }
	must(agent.OnCreated(ctx, func(context.Context, agent.CreatedPayload) error {
		order = append(order, "first:"+boolText(is()))
		detach()
		order = append(order, "after-detach:"+boolText(is()))
		return nil
	}))
	must(agent.OnCreated(ctx, func(context.Context, agent.CreatedPayload) error {
		order = append(order, "second:"+boolText(is()))
		return nil
	}))
	must(agent.OnDisposed(ctx, func(agent.DisposedPayload) error { order = append(order, "disposed"); return nil }))
	detach = must(registry.Enter(a))
	if err := registry.Announce(nil, a, agent.SourceStartup); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(order, []string{"first:true", "after-detach:true", "second:true", "disposed"}) {
		t.Fatalf("%v", order)
	}
	if is() {
		t.Fatal("still live")
	}
}

func boolText(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

func TestAgentEventsContainsEachPanicAndReturnedError(t *testing.T) {
	ctx := root(t)
	sink := &logSink{}
	must(ctx.LogExporter(sink))
	var heard []agent.AgentStatus
	a := stub(ctx, "event")
	must(agent.OnStatus(ctx, func(agent.StatusPayload) error { panic(errors.New("sync listener")) }))
	must(agent.OnStatus(ctx, func(agent.StatusPayload) error { return errors.New("async listener") }))
	must(agent.OnStatus(ctx, func(p agent.StatusPayload) error { heard = append(heard, p.Status); return nil }))

	agent.AgentEvents(ctx, a, nil).Emit(agent.EventStatus, agent.StatusPayload{Status: agent.StatusRunning})
	if !reflect.DeepEqual(heard, []agent.AgentStatus{agent.StatusRunning}) {
		t.Fatalf("%v", heard)
	}
	want := []string{
		`agent event "agent/status" listener threw: sync listener`,
		`agent event "agent/status" listener rejected: async listener`,
	}
	if got := sink.list(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%q", got)
	}
}

func TestAgentEventsDispatchesSerialListenersWithTheFusedAgentSubject(t *testing.T) {
	ctx := root(t)
	a := stub(ctx, "serial-event")
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	type hit struct {
		agent  agent.Agent
		turn   int
		signal context.Context
	}
	var heard []hit
	must(agent.OnTurnStopping(ctx, func(c context.Context, p agent.TurnStoppingPayload) error {
		heard = append(heard, hit{p.Agent, p.Turn, c})
		return nil
	}))
	if err := agent.AgentEvents(ctx, a, nil).Serial(signal, agent.EventTurnStopping, agent.TurnStoppingPayload{Turn: 3}); err != nil {
		t.Fatal(err)
	}
	if len(heard) != 1 || heard[0].agent != agent.Agent(a) || heard[0].turn != 3 || heard[0].signal != signal {
		t.Fatalf("%+v", heard)
	}
}

func TestAgentEventsInjectsTheFusedSubjectOverAConflictingPayloadAgent(t *testing.T) {
	ctx := root(t)
	a := stub(ctx, "fused-subject")
	other := stub(ctx, "payload-agent")
	var heard []agent.Agent
	must(agent.OnStatus(ctx, func(p agent.StatusPayload) error { heard = append(heard, p.Agent); return nil }))
	agent.AgentEvents(ctx, a, nil).Emit(agent.EventStatus, agent.StatusPayload{Status: agent.StatusRunning, Agent: other})
	if len(heard) != 1 || heard[0] != agent.Agent(a) {
		t.Fatalf("%v", heard)
	}
}

func TestAgentEventsAreScopeFilteredToTheSubjectAgent(t *testing.T) {
	ctx := root(t)
	a := stub(ctx, "scoped-a")
	b := stub(ctx, "scoped-b")
	scopeA := must(scopeOf(ctx, a))
	var heard []string
	must(agent.OnStatus(scopeA, func(p agent.StatusPayload) error { heard = append(heard, "scoped:"+string(p.Agent.ID())); return nil }))
	must(agent.OnStatus(ctx, func(p agent.StatusPayload) error { heard = append(heard, "global:"+string(p.Agent.ID())); return nil }))
	agent.EmitAgentEvent(ctx, a, agent.EventStatus, agent.StatusPayload{Status: agent.StatusIdle})
	agent.EmitAgentEvent(ctx, b, agent.EventStatus, agent.StatusPayload{Status: agent.StatusIdle})
	if !reflect.DeepEqual(heard, []string{"scoped:scoped-a", "global:scoped-a", "global:scoped-b"}) {
		t.Fatalf("%v", heard)
	}
}

type stubFactory struct {
	mu     sync.Mutex
	create []cordis.Context
	resume []cordis.Context
}

func (f *stubFactory) CreateAgent(owner cordis.Context, options agent.CreateAgentOptions) (*agent.AgentHandle, error) {
	f.mu.Lock()
	f.create = append(f.create, owner)
	f.mu.Unlock()
	return &agent.AgentHandle{Agent: stub(owner, string(options.SessionID)), Dispose: func() error { return nil }}, nil
}

func (f *stubFactory) Resume(owner cordis.Context, options agent.ResumeAgentOptions) (*agent.AgentHandle, error) {
	f.mu.Lock()
	f.resume = append(f.resume, owner)
	f.mu.Unlock()
	return &agent.AgentHandle{Agent: stub(owner, string(options.ResumeSessionID)), Dispose: func() error { return nil }}, nil
}

type callerPlugin struct {
	run func(ctx cordis.Context) error
}

func (callerPlugin) Name() string                                        { return "caller" }
func (callerPlugin) Inject() []string                                    { return []string{agent.ServiceName} }
func (p callerPlugin) Activate(ctx cordis.Context, _ cordis.Value) error { return p.run(ctx) }

func TestFactorySeamRequiresAFactoryAndDelegatesThroughTheCallingContext(t *testing.T) {
	ctx, registry := harness(t)
	_, err := registry.Create(ctx, agent.CreateAgentOptions{SessionID: "s"})
	wantErr(t, err, "no agent factory")
	factory := &stubFactory{}
	must(registry.SetFactory(ctx, factory))
	var caller uint64
	fiber := must(ctx.Plugin(callerPlugin{run: func(inner cordis.Context) error {
		caller = inner.FiberID()
		agents, _ := cordis.Get(inner, agent.Key)
		if _, err := agents.Create(inner, agent.CreateAgentOptions{SessionID: "create-s"}); err != nil {
			return err
		}
		_, err := agents.Resume(inner, agent.ResumeAgentOptions{ResumeSessionID: "resume-s"})
		return err
	}}, nil))
	if fiber.State() != cordis.Active {
		t.Fatal(fiber.Error())
	}
	if factory.create[0].FiberID() != caller || factory.resume[0].FiberID() != caller {
		t.Fatal("owner is not the caller")
	}
}

func TestFactorySeamRejectsASecondFactoryAndClearsTheSlotWithItsOwner(t *testing.T) {
	ctx, registry := harness(t)
	owner := must(ctx.Plugin(callerPlugin{run: func(inner cordis.Context) error {
		if _, err := registry.SetFactory(inner, &stubFactory{}); err != nil {
			return err
		}
		_, err := registry.SetFactory(inner, &stubFactory{})
		if err == nil || !strings.Contains(err.Error(), "already registered") {
			return errors.New("second factory accepted")
		}
		return nil
	}}, nil))
	if owner.State() != cordis.Active {
		t.Fatal(owner.Error())
	}
	if _, err := registry.Create(ctx, agent.CreateAgentOptions{SessionID: "before-s"}); err != nil {
		t.Fatal(err)
	}
	if err := owner.Dispose(); err != nil {
		t.Fatal(err)
	}
	_, err := registry.Create(ctx, agent.CreateAgentOptions{SessionID: "after-s"})
	wantErr(t, err, "no agent factory")
}

func scopeOf(ctx cordis.Context, key agent.Agent) (cordis.Context, error) {
	s, err := scope.CreateScope(ctx, key, nil)
	if err != nil {
		return cordis.Context{}, err
	}
	return s.Ctx, nil
}
