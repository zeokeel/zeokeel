// Port of DSH packages/core/agent-loop/tests/contract-regressions.spec.ts
// (the "disposal and cancellation during pre-step assembly" block): an owner
// unload or caller cancel that lands while the prompt assembly or the pre-step
// waterfall is blocked must close a balanced, step-less turn and never reach
// the model.
//
// DSH waits 30–50 ms for the driver to reach the blocked listener; Go
// synchronizes on the listener itself (the blocked channel is closed when the
// listener is entered), so the cases are deterministic.

package agentloop

import (
	"context"
	"reflect"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
)

// ownerCreatePlugin is a disposable owner that creates one agent in Activate
// (DSH's `ctx.plugin(async inner => { agent = await inner.agentLoop.create(...) })`
// with `inject: ['agentLoop']`).
type ownerCreatePlugin struct {
	create func(cordis.Context) error
}

func (ownerCreatePlugin) Name() string { return "@test/owner-create" }

func (ownerCreatePlugin) Inject() []string { return []string{ServiceName} }

func (p ownerCreatePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	return p.create(ctx)
}

// turnEndReasons records every turn/end reason of one session.
func recordTurnEndReasons(t *testing.T, root cordis.Context, id session.SessionID) func() []session.TurnEndReason {
	t.Helper()
	var reasons []session.TurnEndReason
	if _, err := session.OnEvent(root, func(subject *session.Session, event session.SessionEvent) {
		if subject.ID() != id || event.Type != session.EventTurnEnd {
			return
		}
		data, err := session.DecodeData[session.TurnEndData](event)
		if err != nil {
			t.Errorf("turn/end decode: %v", err)
			return
		}
		reasons = append(reasons, data.Reason)
	}); err != nil {
		t.Fatal(err)
	}
	return func() []session.TurnEndReason { return append([]session.TurnEndReason{}, reasons...) }
}

// requireNoStepTurn asserts a balanced turn with no step and no model activity.
func requireNoStepTurn(t *testing.T, s *session.Session, adapter *mockAdapter, want session.TurnEndReason) {
	t.Helper()
	var boundaries []string
	for _, eventType := range eventTypes(s) {
		if eventType == session.EventTurnStart || eventType == session.EventTurnEnd {
			boundaries = append(boundaries, eventType)
		}
	}
	if wantBoundaries := []string{session.EventTurnStart, session.EventTurnEnd}; !reflect.DeepEqual(boundaries, wantBoundaries) {
		t.Fatalf("turn boundaries = %v", boundaries)
	}
	for _, forbidden := range []string{session.EventStepStart, session.EventStepEnd, session.EventAssistantAttempt} {
		for _, eventType := range eventTypes(s) {
			if eventType == forbidden {
				t.Fatalf("%s in %v", forbidden, eventTypes(s))
			}
		}
	}
	if adapter != nil && len(adapter.Requests()) != 0 {
		t.Fatalf("model requests = %d", len(adapter.Requests()))
	}
	ends := eventsOf(s, session.EventTurnEnd)
	if len(ends) != 1 {
		t.Fatalf("turn ends = %d", len(ends))
	}
	if got := decode[session.TurnEndData](t, ends[0]).Reason; !reflect.DeepEqual(got, want) {
		t.Fatalf("turn end = %+v, want %+v", got, want)
	}
}

// newBlockedHarness mounts the loop and one owner-created agent, and blocks
// the named point until the returned release channel is closed.
type blockedPoint struct {
	entered chan struct{}
	release chan struct{}
}

func newBlockedPoint() *blockedPoint {
	return &blockedPoint{entered: make(chan struct{}), release: make(chan struct{})}
}

func (p *blockedPoint) wait() {
	select {
	case <-p.entered:
	case <-time.After(5 * time.Second):
	}
}

// block waits until the calling test releases the point.
func (p *blockedPoint) block() {
	close(p.entered)
	select {
	case <-p.release:
	case <-time.After(10 * time.Second):
	}
}

// blockUntilAborted waits until the turn signal aborts (disposal or cancel),
// which makes the races deterministic instead of time-based.
func (p *blockedPoint) blockUntilAborted(c context.Context) {
	close(p.entered)
	select {
	case <-c.Done():
	case <-time.After(10 * time.Second):
	}
}

func TestContractDisposalDuringAssemblyClosesANoStepTurn(t *testing.T) {
	adapter := newMockAdapter()
	point := newBlockedPoint()
	env := newAdmissionEnv(t, adapter)
	if _, err := systemprompt.OnAssemble(env.root, func(c context.Context, _ *systemprompt.PromptPresentation, _ *systemprompt.AssembleContext, next func() (*systemprompt.PromptPresentation, error)) (*systemprompt.PromptPresentation, error) {
		point.blockUntilAborted(c)
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	// The owner outlives the agent: its unload disposes the agent.
	fiber, err := env.root.Plugin(ownerPlugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ownerCtx, ok := fiber.Context()
	if !ok {
		t.Fatal("owner context missing")
	}
	created, err := env.agents.Create(ownerCtx, coreagent.CreateAgentOptions{
		SessionID: session.SessionID("a-dispose-assemble"), AgentOptions: &coreagent.AgentOptions{Provider: "capable", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	agent := created.Agent.(*ReactLoopAgent)
	reasons := recordTurnEndReasons(t, env.root, "a-dispose-assemble")
	if err := agent.Followup(userMessage("go")); err != nil {
		t.Fatal(err)
	}
	point.wait()
	// Start disposal, then let the released assembly observe the abort:
	// disposal joins the blocked driver.
	disposalDone := make(chan error, 1)
	go func() { disposalDone <- fiber.Dispose() }()
	select {
	case err := <-disposalDone:
		if err != nil {
			t.Fatalf("dispose: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("disposal did not settle")
	}
	waitIdle(t, agent)
	want := session.TurnEndReason{Kind: session.TurnEndAborted, Reason: &session.TurnEndCancelCause{Kind: "disposed"}}
	requireNoStepTurn(t, agent.Session(), adapter, want)
	if got := reasons(); !reflect.DeepEqual(got, []session.TurnEndReason{want}) {
		t.Fatalf("reasons = %+v", got)
	}
}

func TestContractCancelDuringAssemblyClosesANoStepTurn(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("should not appear")))
	point := newBlockedPoint()
	env := newAdmissionEnv(t, adapter)
	if _, err := systemprompt.OnAssemble(env.root, func(c context.Context, _ *systemprompt.PromptPresentation, _ *systemprompt.AssembleContext, next func() (*systemprompt.PromptPresentation, error)) (*systemprompt.PromptPresentation, error) {
		point.blockUntilAborted(c)
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	agent := env.agent
	reasons := recordTurnEndReasons(t, env.root, "admission")
	if err := agent.Followup(userMessage("go")); err != nil {
		t.Fatal(err)
	}
	point.wait()
	if err := agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, agent)
	want := session.TurnEndReason{Kind: session.TurnEndAborted, Reason: &session.TurnEndCancelCause{Kind: "user"}}
	requireNoStepTurn(t, agent.Session(), adapter, want)
	for _, eventType := range eventTypes(agent.Session()) {
		if eventType == session.EventAssistantMessage {
			t.Fatalf("assistant/message in %v", eventTypes(agent.Session()))
		}
	}
	if got := reasons(); !reflect.DeepEqual(got, []session.TurnEndReason{want}) {
		t.Fatalf("reasons = %+v", got)
	}
}

func TestContractDisposalDuringPreStepClosesANoStepTurn(t *testing.T) {
	adapter := newMockAdapter()
	point := newBlockedPoint()
	env := newAdmissionEnv(t, adapter)
	env.onPreStep(func(c context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		point.blockUntilAborted(c)
		return next()
	})
	fiber, err := env.root.Plugin(ownerPlugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ownerCtx, ok := fiber.Context()
	if !ok {
		t.Fatal("owner context missing")
	}
	created, err := env.agents.Create(ownerCtx, coreagent.CreateAgentOptions{
		SessionID: session.SessionID("a-dispose-prestep"), AgentOptions: &coreagent.AgentOptions{Provider: "capable", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	agent := created.Agent.(*ReactLoopAgent)
	reasons := recordTurnEndReasons(t, env.root, "a-dispose-prestep")
	if err := agent.Followup(userMessage("go")); err != nil {
		t.Fatal(err)
	}
	point.wait()
	disposalDone := make(chan error, 1)
	go func() { disposalDone <- fiber.Dispose() }()
	select {
	case err := <-disposalDone:
		if err != nil {
			t.Fatalf("dispose: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("disposal did not settle")
	}
	waitIdle(t, agent)
	// The post-listener cancellation check catches disposal before any step.
	want := session.TurnEndReason{Kind: session.TurnEndAborted, Reason: &session.TurnEndCancelCause{Kind: "disposed"}}
	requireNoStepTurn(t, agent.Session(), adapter, want)
	if got := reasons(); !reflect.DeepEqual(got, []session.TurnEndReason{want}) {
		t.Fatalf("reasons = %+v", got)
	}
}

func TestContractCancelDuringPreStepClosesANoStepTurn(t *testing.T) {
	adapter := newMockAdapter()
	point := newBlockedPoint()
	env := newAdmissionEnv(t, adapter)
	env.onPreStep(func(c context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		point.blockUntilAborted(c)
		return next()
	})
	agent := env.agent
	reasons := recordTurnEndReasons(t, env.root, "admission")
	if err := agent.Followup(userMessage("go")); err != nil {
		t.Fatal(err)
	}
	point.wait()
	if err := agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, agent)
	want := session.TurnEndReason{Kind: session.TurnEndAborted, Reason: &session.TurnEndCancelCause{Kind: "user"}}
	requireNoStepTurn(t, agent.Session(), adapter, want)
	if got := reasons(); !reflect.DeepEqual(got, []session.TurnEndReason{want}) {
		t.Fatalf("reasons = %+v", got)
	}
}

func TestContractDisposalDuringAssemblyDoesNotLeakAnLlmCall(t *testing.T) {
	adapter := newMockAdapter(chunksEntry(textResponse("should not appear")))
	point := newBlockedPoint()
	env := newAdmissionEnv(t, adapter)
	if _, err := systemprompt.OnAssemble(env.root, func(c context.Context, _ *systemprompt.PromptPresentation, _ *systemprompt.AssembleContext, next func() (*systemprompt.PromptPresentation, error)) (*systemprompt.PromptPresentation, error) {
		point.blockUntilAborted(c)
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	fiber, err := env.root.Plugin(ownerPlugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ownerCtx, ok := fiber.Context()
	if !ok {
		t.Fatal("owner context missing")
	}
	created, err := env.agents.Create(ownerCtx, coreagent.CreateAgentOptions{
		SessionID: session.SessionID("a-dispose-no-leak"), AgentOptions: &coreagent.AgentOptions{Provider: "capable", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	agent := created.Agent.(*ReactLoopAgent)
	if err := agent.Followup(userMessage("go")); err != nil {
		t.Fatal(err)
	}
	point.wait()
	disposalDone := make(chan error, 1)
	go func() { disposalDone <- fiber.Dispose() }()
	select {
	case err := <-disposalDone:
		if err != nil {
			t.Fatalf("dispose: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("disposal did not settle")
	}
	waitIdle(t, agent)
	// The original bug report: after disposal no assistant/attempt or
	// assistant/message appears — the turn ends disposed before any model call.
	want := session.TurnEndReason{Kind: session.TurnEndAborted, Reason: &session.TurnEndCancelCause{Kind: "disposed"}}
	requireNoStepTurn(t, agent.Session(), adapter, want)
	for _, eventType := range eventTypes(agent.Session()) {
		if eventType == session.EventAssistantMessage {
			t.Fatalf("assistant/message in %v", eventTypes(agent.Session()))
		}
	}
}
