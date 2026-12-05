// Port of DSH packages/interaction/user-approval/tests/approval.spec.ts and
// tests/projection.spec.ts (selected cases; see PARITY.md).

package userapproval

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// liveAgent is a stub Agent over a real Session that records Inject.
type liveAgent struct {
	*agenttest.Stub
	mu       sync.Mutex
	injected []llm.Message
}

func (a *liveAgent) Inject(message llm.Message) error {
	a.mu.Lock()
	a.injected = append(a.injected, message)
	a.mu.Unlock()
	return nil
}

type harness struct {
	t        *testing.T
	root     cordis.Context
	sessions *session.SessionStore
	approval *ApprovalService
	n        int
}

func mountPlugin(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

func context0(t *testing.T) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mountPlugin(t, root, session.Plugin{}, nil)
	mountPlugin(t, root, sessionprojection.Plugin{}, nil)
	store, _ := root.Get(session.Key)
	return &harness{t: t, root: root, sessions: store}
}

func (h *harness) mountApproval(config cordis.Value) *cordis.Fiber {
	fiber := mountPlugin(h.t, h.root, &Plugin{}, config)
	h.approval, _ = h.root.Get(Key)
	return fiber
}

func mounted(t *testing.T) *harness {
	h := context0(t)
	h.mountApproval(nil)
	return h
}

type audit struct {
	Type string
	Data map[string]any
}

// fakeAgent seeds a real Session (an open turn by default) and records the
// approval audit events committed on it.
func (h *harness) fakeAgent(seed ...string) (*liveAgent, *[]audit) {
	h.t.Helper()
	h.n++
	s, err := h.sessions.Create(h.root, "", nil)
	if err != nil {
		h.t.Fatal(err)
	}
	if seed == nil {
		seed = []string{"turn/start"}
	}
	for _, kind := range seed {
		switch kind {
		case "turn/start":
			_, err = s.Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)
		case "turn/end":
			_, err = s.Append(session.EventTurnEnd, session.TurnEndData{Turn: 1, Reason: session.TurnEndReason{Kind: "completed"}}, nil)
		}
		if err != nil {
			h.t.Fatal(err)
		}
	}
	appended := &[]audit{}
	var mu sync.Mutex
	if _, err := session.OnEvent(h.root, func(subject *session.Session, event session.SessionEvent) {
		if subject == s && (event.Type == EventAsked || event.Type == EventDecided) {
			data, _ := session.DecodeData[map[string]any](event)
			mu.Lock()
			*appended = append(*appended, audit{event.Type, data})
			mu.Unlock()
		}
	}); err != nil {
		h.t.Fatal(err)
	}
	return &liveAgent{Stub: agenttest.WithSession(h.root, s)}, appended
}

func (h *harness) answer(ctx cordis.Context, listener func(c context.Context, req ApprovalRequestEvent, next func() (ApprovalOutcome, error)) (ApprovalOutcome, error)) {
	h.t.Helper()
	if _, err := OnRequest(ctx, listener); err != nil {
		h.t.Fatal(err)
	}
}

func fixed(outcome ApprovalOutcome) func(context.Context, ApprovalRequestEvent, func() (ApprovalOutcome, error)) (ApprovalOutcome, error) {
	return func(context.Context, ApprovalRequestEvent, func() (ApprovalOutcome, error)) (ApprovalOutcome, error) {
		return outcome, nil
	}
}

func (h *harness) request(req ApprovalRequest) ApprovalOutcome {
	h.t.Helper()
	outcome, err := h.approval.Request(req)
	if err != nil {
		h.t.Fatal(err)
	}
	return outcome
}

func strp(s string) *string { return &s }

func TestRequestFailsBeforeAppendingWhenNoTurnHasOpened(t *testing.T) {
	h := mounted(t)
	for _, seed := range [][]string{{}, {"turn/start", "turn/end"}} {
		agent, appended := h.fakeAgent(seed...)
		_, err := h.approval.Request(ApprovalRequest{Agent: agent, ToolName: "echo"})
		if err == nil || !strings.Contains(err.Error(), "outside an open turn") || len(*appended) != 0 {
			t.Fatal(err, *appended)
		}
	}
}

func TestFailsClosedToUnavailableWhenNobodyListens(t *testing.T) {
	h := mounted(t)
	agent, appended := h.fakeAgent()
	if got := h.request(ApprovalRequest{Agent: agent, ToolName: "echo", CallID: "call-1", Reason: strp("hook says ask")}); got != OutcomeUnavailable {
		t.Fatal(got)
	}
	a := *appended
	if len(a) != 2 || a[0].Type != EventAsked || a[1].Type != EventDecided {
		t.Fatal(a)
	}
	if a[0].Data["toolName"] != "echo" || a[0].Data["callId"] != "call-1" || a[0].Data["reason"] != "hook says ask" || a[1].Data["outcome"] != "unavailable" || a[1].Data["id"] != a[0].Data["id"] {
		t.Fatal(a)
	}
	raw, _ := json.Marshal(agent.Session().Events()[1].Data)
	if !strings.HasPrefix(string(raw), `{"id":"`) || !strings.HasSuffix(string(raw), `","toolName":"echo","callId":"call-1","reason":"hook says ask"}`) {
		t.Fatal(string(raw))
	}
}

func TestOmitsAbsentOptionalFieldsFromTheAskedAuditEvent(t *testing.T) {
	h := mounted(t)
	agent, appended := h.fakeAgent()
	h.request(ApprovalRequest{Agent: agent, ToolName: "echo"})
	if len((*appended)[0].Data) != 2 {
		t.Fatal((*appended)[0].Data)
	}
}

func TestScopedDispatchReceivesTheExactRequest(t *testing.T) {
	h := mounted(t)
	agent, appended := h.fakeAgent()
	sc, err := scope.CreateScope(h.root, agent, nil)
	if err != nil {
		t.Fatal(err)
	}
	var received ApprovalRequestEvent
	h.answer(sc.Ctx, func(_ context.Context, req ApprovalRequestEvent, _ func() (ApprovalOutcome, error)) (ApprovalOutcome, error) {
		received = req
		return OutcomeAllowedOnce, nil
	})
	got := h.request(ApprovalRequest{Agent: agent, ToolName: "scoped-tool", CallID: "scoped-call", Reason: strp("scoped reason")})
	if got != OutcomeAllowedOnce || received.Agent != coreagent.Agent(agent) || received.ToolName != "scoped-tool" || received.CallID != "scoped-call" {
		t.Fatal(got, received)
	}
	if len(*appended) != 2 || (*appended)[1].Data["outcome"] != "allowed-once" {
		t.Fatal(*appended)
	}
	_ = sc.Dispose()
}

func TestReturnsTheFirstAnsweringListenerOutcome(t *testing.T) {
	h := mounted(t)
	agent, _ := h.fakeAgent()
	secondRan := false
	h.answer(h.root, fixed(OutcomeAllowedOnce))
	h.answer(h.root, func(context.Context, ApprovalRequestEvent, func() (ApprovalOutcome, error)) (ApprovalOutcome, error) {
		secondRan = true
		return OutcomeRejected, nil
	})
	if got := h.request(ApprovalRequest{Agent: agent, ToolName: "echo"}); got != OutcomeAllowedOnce || secondRan {
		t.Fatal(got, secondRan)
	}
}

func TestDelegatingListenerFallsThroughToUnavailable(t *testing.T) {
	h := mounted(t)
	agent, _ := h.fakeAgent()
	h.answer(h.root, func(_ context.Context, _ ApprovalRequestEvent, next func() (ApprovalOutcome, error)) (ApprovalOutcome, error) {
		return next()
	})
	if got := h.request(ApprovalRequest{Agent: agent, ToolName: "echo"}); got != OutcomeUnavailable {
		t.Fatal(got)
	}
}

func TestDispatchesToGlobalAndMatchingScopedListenersNeverAForeignScope(t *testing.T) {
	h := mounted(t)
	agentA, _ := h.fakeAgent()
	agentB, _ := h.fakeAgent()
	scopeA, _ := scope.CreateScope(h.root, agentA, nil)
	scopeB, _ := scope.CreateScope(h.root, agentB, nil)
	var heard []string
	h.answer(h.root, func(_ context.Context, req ApprovalRequestEvent, next func() (ApprovalOutcome, error)) (ApprovalOutcome, error) {
		if req.Agent == coreagent.Agent(agentA) {
			heard = append(heard, "global:A")
		} else {
			heard = append(heard, "global:B")
		}
		return next()
	})
	for name, sc := range map[string]*scope.Scope{"A": scopeA, "B": scopeB} {
		name := name
		h.answer(sc.Ctx, func(_ context.Context, _ ApprovalRequestEvent, next func() (ApprovalOutcome, error)) (ApprovalOutcome, error) {
			heard = append(heard, "scoped:"+name)
			return next()
		})
	}
	h.request(ApprovalRequest{Agent: agentA, ToolName: "echo"})
	h.request(ApprovalRequest{Agent: agentB, ToolName: "echo"})
	if strings.Join(heard, ",") != "global:A,scoped:A,global:B,scoped:B" {
		t.Fatal(heard)
	}
}

func TestContainsFailingAndRogueAnswerersAsUnavailable(t *testing.T) {
	for name, listener := range map[string]func(context.Context, ApprovalRequestEvent, func() (ApprovalOutcome, error)) (ApprovalOutcome, error){
		"error": func(context.Context, ApprovalRequestEvent, func() (ApprovalOutcome, error)) (ApprovalOutcome, error) {
			return "", errors.New("transport died")
		},
		"panic": func(context.Context, ApprovalRequestEvent, func() (ApprovalOutcome, error)) (ApprovalOutcome, error) {
			panic("sync bug")
		},
		"rogue": fixed("yolo"),
	} {
		h := mounted(t)
		agent, appended := h.fakeAgent()
		h.answer(h.root, listener)
		if got := h.request(ApprovalRequest{Agent: agent, ToolName: "echo"}); got != OutcomeUnavailable || (*appended)[1].Data["outcome"] != "unavailable" {
			t.Fatal(name, got)
		}
	}
}

func TestSettlesCancelledOnAnAlreadyAbortedSignalWithoutAsking(t *testing.T) {
	h := mounted(t)
	agent, appended := h.fakeAgent()
	asked := false
	h.answer(h.root, func(context.Context, ApprovalRequestEvent, func() (ApprovalOutcome, error)) (ApprovalOutcome, error) {
		asked = true
		return OutcomeAllowedOnce, nil
	})
	signal, cancel := context.WithCancel(context.Background())
	cancel()
	if got := h.request(ApprovalRequest{Agent: agent, ToolName: "echo", Signal: signal}); got != OutcomeCancelled || asked {
		t.Fatal(got, asked)
	}
	if len(*appended) != 2 || (*appended)[1].Data["outcome"] != "cancelled" {
		t.Fatal(*appended)
	}
}

func TestResolvesCancelledMidQuestionAndDiscardsTheLateAnswer(t *testing.T) {
	h := mounted(t)
	agent, appended := h.fakeAgent()
	late := make(chan ApprovalOutcome)
	entered := make(chan struct{})
	h.answer(h.root, func(context.Context, ApprovalRequestEvent, func() (ApprovalOutcome, error)) (ApprovalOutcome, error) {
		close(entered)
		return <-late, nil
	})
	signal, cancel := context.WithCancel(context.Background())
	go func() {
		<-entered
		cancel()
	}()
	if got := h.request(ApprovalRequest{Agent: agent, ToolName: "echo", Signal: signal}); got != OutcomeCancelled {
		t.Fatal(got)
	}
	late <- OutcomeAllowedOnce
	time.Sleep(5 * time.Millisecond)
	if len(*appended) != 2 || (*appended)[1].Data["outcome"] != "cancelled" {
		t.Fatal(*appended)
	}
}

func TestResolvesTheAnswerWhenTheSignalNeverAborts(t *testing.T) {
	h := mounted(t)
	agent, _ := h.fakeAgent()
	h.answer(h.root, fixed(OutcomeRejected))
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	if got := h.request(ApprovalRequest{Agent: agent, ToolName: "echo", Signal: signal}); got != OutcomeRejected {
		t.Fatal(got)
	}
}

func TestIssuesAFreshIdPerRequest(t *testing.T) {
	h := mounted(t)
	agent, appended := h.fakeAgent()
	h.request(ApprovalRequest{Agent: agent, ToolName: "echo"})
	h.request(ApprovalRequest{Agent: agent, ToolName: "echo"})
	if (*appended)[0].Data["id"] == (*appended)[2].Data["id"] {
		t.Fatal(*appended)
	}
}

type answererPlugin struct{ outcome ApprovalOutcome }

func (answererPlugin) Name() string { return "answerer" }
func (p answererPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := OnRequest(ctx, fixed(p.outcome))
	return err
}

func TestDropsADisposedPluginListener(t *testing.T) {
	h := mounted(t)
	agent, _ := h.fakeAgent()
	fiber := mountPlugin(t, h.root, answererPlugin{OutcomeAllowedOnce}, nil)
	if got := h.request(ApprovalRequest{Agent: agent, ToolName: "echo"}); got != OutcomeAllowedOnce {
		t.Fatal(got)
	}
	_ = fiber.Dispose()
	if got := h.request(ApprovalRequest{Agent: agent, ToolName: "echo"}); got != OutcomeUnavailable {
		t.Fatal(got)
	}
}

// --- approval policy ---

func TestPolicyFoldsToTheLastEvent(t *testing.T) {
	h := mounted(t)
	agent, _ := h.fakeAgent()
	s := agent.Session()
	if _, ok := h.approval.OverrideOf(s); ok {
		t.Fatal("override")
	}
	_ = SetApprovalPolicy(s, PolicyNever)
	_ = SetApprovalPolicy(s, PolicyAsk)
	if p, ok := h.approval.OverrideOf(s); !ok || p != PolicyAsk {
		t.Fatal(p)
	}
	events := s.Events()
	raw, _ := json.Marshal(events[len(events)-1].Data)
	if events[len(events)-1].Type != EventPolicy || string(raw) != `{"policy":"ask"}` {
		t.Fatal(string(raw))
	}
	before := s.Seq()
	if err := SetApprovalPolicy(s, "sometimes"); err == nil || err.Error() != `approval policy must be one of "ask" or "never"` || s.Seq() != before {
		t.Fatal(err)
	}
}

func TestNeverConfigRejectsDeterministicallyWithoutConsultingAnyAnswerer(t *testing.T) {
	h := context0(t)
	// An answerer registered before the service mounts still never runs.
	consulted := false
	h.answer(h.root, func(context.Context, ApprovalRequestEvent, func() (ApprovalOutcome, error)) (ApprovalOutcome, error) {
		consulted = true
		return OutcomeAllowedOnce, nil
	})
	h.mountApproval(map[string]any{"policy": "never"})
	agent, appended := h.fakeAgent()
	if got := h.request(ApprovalRequest{Agent: agent, ToolName: "bash"}); got != OutcomeRejected || consulted {
		t.Fatal(got, consulted)
	}
	if len(*appended) != 2 {
		t.Fatal(*appended)
	}
}

func TestASessionOverrideOutranksTheConfiguredDefault(t *testing.T) {
	h := context0(t)
	h.mountApproval(map[string]any{"policy": "never"})
	h.answer(h.root, fixed(OutcomeAllowedOnce))
	agent, _ := h.fakeAgent()
	_ = SetApprovalPolicy(agent.Session(), PolicyAsk)
	if got := h.request(ApprovalRequest{Agent: agent, ToolName: "bash"}); got != OutcomeAllowedOnce {
		t.Fatal(got)
	}
	_ = SetApprovalPolicy(agent.Session(), PolicyNever)
	if got := h.request(ApprovalRequest{Agent: agent, ToolName: "bash"}); got != OutcomeRejected {
		t.Fatal(got)
	}
}

func TestRejectsAPolicyOutsideTheClosedVocabularyAtLoad(t *testing.T) {
	h := context0(t)
	fiber, err := h.root.Plugin(&Plugin{}, map[string]any{"policy": "sometimes"})
	if err == nil && fiber.State() == cordis.Active {
		t.Fatal("loaded")
	}
}

func TestQueuesALivePolicySwitchForTheNextModelStep(t *testing.T) {
	h := mounted(t)
	agent, _ := h.fakeAgent()
	_ = h.approval.SetPolicy(agent, PolicyNever)
	_ = h.approval.SetPolicy(agent, PolicyNever)
	if p, _ := h.approval.OverrideOf(agent.Session()); p != PolicyNever || len(agent.injected) != 1 {
		t.Fatal(p, agent.injected)
	}
	raw, _ := json.Marshal(agent.injected[0])
	if !strings.Contains(string(raw), `"content":[{"type":"text","text":"The user changed the approval policy from \"ask the user for approval\" to \"never ask the user for approval\"."}]`) ||
		!strings.Contains(string(raw), `"source":{"kind":"user-approval"}`) {
		t.Fatal(string(raw))
	}
	_ = h.approval.SetPolicy(agent, PolicyAsk)
	raw, _ = json.Marshal(agent.injected[1].Content)
	if !strings.Contains(string(raw), `from \"never ask the user for approval\" to \"ask the user for approval\".`) {
		t.Fatal(string(raw))
	}
}

func policyContext(t *testing.T, h *harness, agent coreagent.Agent) (string, bool) {
	t.Helper()
	prompt, _ := h.root.Get(systemprompt.Key)
	actx := &systemprompt.AssembleContext{}
	if agent != nil {
		actx = coreagent.AssembleContextFor(agent)
		actx.Session = nil
	}
	assembly, err := prompt.Assemble(context.Background(), actx)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range assembly.Contexts {
		if entry.Name == "approval:policy" {
			return entry.Text, true
		}
	}
	return "", false
}

func TestContributesTheCurrentPolicyAsCacheSafeContext(t *testing.T) {
	h := context0(t)
	mountPlugin(t, h.root, &systemprompt.Plugin{}, nil)
	fiber := h.mountApproval(nil)
	askAgent, _ := h.fakeAgent()
	neverAgent, _ := h.fakeAgent()
	_ = SetApprovalPolicy(neverAgent.Session(), PolicyNever)
	if text, _ := policyContext(t, h, askAgent); text != askSentence {
		t.Fatal(text)
	}
	if text, _ := policyContext(t, h, neverAgent); text != neverSentence {
		t.Fatal(text)
	}
	if text, ok := policyContext(t, h, nil); !ok || text != "" {
		t.Fatal(text, ok)
	}
	_ = SetApprovalPolicy(askAgent.Session(), PolicyNever)
	_ = SetApprovalPolicy(askAgent.Session(), PolicyAsk)
	_ = SetApprovalPolicy(askAgent.Session(), PolicyNever)
	if text, _ := policyContext(t, h, askAgent); text != neverSentence {
		t.Fatal(text)
	}
	_ = fiber.Dispose()
	if _, ok := policyContext(t, h, askAgent); ok {
		t.Fatal("context survived disposal")
	}
}

func TestKeepsOnlyTheCurrentPolicyAndTurnFlagAfterALongHistory(t *testing.T) {
	h := mounted(t)
	s, _ := h.sessions.Create(h.root, "", nil)
	_ = SetApprovalPolicy(s, PolicyAsk)
	_, _ = s.Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)
	for turn := 1; turn <= 1000; turn++ {
		_ = SetApprovalPolicy(s, PolicyNever)
		_, _ = s.Append(session.EventTurnEnd, session.TurnEndData{Turn: turn, Reason: session.TurnEndReason{Kind: "completed"}}, nil)
		_, _ = s.Append(session.EventTurnStart, session.TurnStartData{Turn: turn + 1}, nil)
		_ = SetApprovalPolicy(s, PolicyAsk)
	}
	registry, _ := h.root.Get(sessionprojection.Key)
	checkpoint, err := registry.Checkpoint(s)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(checkpoint[ApprovalStateKey].Val)
	if string(raw) != `{"policy":"ask","turnOpen":true}` {
		t.Fatal(string(raw))
	}
}

func TestRebuildsPolicyAndTurnStateForAReplacementService(t *testing.T) {
	h := context0(t)
	owner := h.mountApproval(nil)
	s, _ := h.sessions.Create(h.root, "", nil)
	agent := agenttest.WithSession(h.root, s)
	if _, err := h.approval.Request(ApprovalRequest{Agent: agent, ToolName: "echo"}); err == nil {
		t.Fatal("idle ask")
	}
	_, _ = s.Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)
	_ = SetApprovalPolicy(s, PolicyNever)
	_, _ = s.Append(session.EventTurnEnd, session.TurnEndData{Turn: 1, Reason: session.TurnEndReason{Kind: "completed"}}, nil)
	_ = SetApprovalPolicy(s, PolicyAsk)
	_ = owner.Dispose()
	asked := 0
	h.answer(h.root, func(context.Context, ApprovalRequestEvent, func() (ApprovalOutcome, error)) (ApprovalOutcome, error) {
		asked++
		return OutcomeAllowedOnce, nil
	})
	before := s.Seq()
	h.mountApproval(nil)
	if p, _ := h.approval.OverrideOf(s); p != PolicyAsk {
		t.Fatal(p)
	}
	if _, err := h.approval.Request(ApprovalRequest{Agent: agent, ToolName: "echo"}); err == nil || s.Seq() != before || asked != 0 {
		t.Fatal(err)
	}
	_, _ = s.Append(session.EventTurnStart, session.TurnStartData{Turn: 2}, nil)
	if got := h.request(ApprovalRequest{Agent: agent, ToolName: "echo"}); got != OutcomeAllowedOnce || asked != 1 {
		t.Fatal(got, asked)
	}
}

func TestWaitsForItsRequiredRegistryBeforeExposingTheService(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mountPlugin(t, root, session.Plugin{}, nil)
	if _, err := root.Plugin(&Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := root.Get(Key); ok {
		t.Fatal("exposed without sessionProjections")
	}
	registry := mountPlugin(t, root, sessionprojection.Plugin{}, nil)
	if _, ok := root.Get(Key); !ok {
		t.Fatal("not exposed")
	}
	_ = registry.Dispose()
	if _, ok := root.Get(Key); ok {
		t.Fatal("still exposed")
	}
}
