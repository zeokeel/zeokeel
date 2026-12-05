// Port of DSH packages/interaction/user-questions/tests/user-questions.spec.ts.
//
// Fake timers become short real durations; see PARITY.md for the cases that
// have no Go form.

package userquestions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// --- harness ---

func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(plugin, nil)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

// bare is `new Context()` + UserQuestionService.
func bare(t *testing.T) (cordis.Context, *UserQuestionService) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, &Plugin{})
	service, _ := cordis.Get(root, Key)
	return root, service
}

type timed struct {
	root    cordis.Context
	agents  *coreagent.AgentRegistry
	service *UserQuestionService
	fiber   *cordis.Fiber
}

// timedContext mounts session projections, the agent registry, and the
// service.
func timedContext(t *testing.T) *timed {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, sessionprojection.Plugin{})
	agents, err := agenttest.Mount(root)
	if err != nil {
		t.Fatal(err)
	}
	fiber := mount(t, root, &Plugin{})
	service, _ := cordis.Get(root, Key)
	return &timed{root: root, agents: agents, service: service, fiber: fiber}
}

func (h *timed) enter(t *testing.T, agent coreagent.Agent) {
	t.Helper()
	if _, err := h.agents.Enter(agent); err != nil {
		t.Fatal(err)
	}
}

// liveAgent is a stub Agent with mutable inbox queues that records steers.
type liveAgent struct {
	*agenttest.Stub
	mu          sync.Mutex
	nextTurn    []llm.Message
	nextStep    []llm.Message
	steered     []llm.Message
	failSteerAt int
}

type liveInbox struct{ agent *liveAgent }

func (i liveInbox) NextTurn() []llm.Message {
	i.agent.mu.Lock()
	defer i.agent.mu.Unlock()
	return append([]llm.Message{}, i.agent.nextTurn...)
}

func (i liveInbox) NextStep() []llm.Message {
	i.agent.mu.Lock()
	defer i.agent.mu.Unlock()
	return append([]llm.Message{}, i.agent.nextStep...)
}
func (liveInbox) Clear() error                                     { return nil }
func (liveInbox) Append(coreagent.InboxTarget, llm.Message) error  { return nil }
func (liveInbox) Prepend(coreagent.InboxTarget, llm.Message) error { return nil }
func (liveInbox) Replace(llm.MessageID, llm.Message) (bool, error) { return false, nil }
func (liveInbox) Remove(llm.MessageID) (bool, error)               { return false, nil }
func (liveInbox) Splice(coreagent.InboxTarget, int, int, []llm.Message) ([]llm.Message, error) {
	return nil, nil
}

func (a *liveAgent) Inbox() coreagent.Inbox { return liveInbox{a} }

func (a *liveAgent) Steer(message llm.Message) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.steered = append(a.steered, message)
	if a.failSteerAt == len(a.steered) {
		return errors.New("steer failed")
	}
	a.nextStep = append(a.nextStep, message)
	return nil
}

func (a *liveAgent) steers() []llm.Message {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]llm.Message{}, a.steered...)
}

func newLiveAgent(root cordis.Context, id string, origin session.SessionOrigin) *liveAgent {
	return &liveAgent{Stub: agenttest.New(root, id, origin)}
}

type answerer func(c context.Context, req AskUserQuestionRequestEvent) (AskUserQuestionAnswer, error)

func register(t *testing.T, ctx cordis.Context, ask answerer) *cordis.Disposer {
	t.Helper()
	disposer, err := OnRequest(ctx, func(c context.Context, req AskUserQuestionRequestEvent, _ func() (AskUserQuestionAnswer, error)) (AskUserQuestionAnswer, error) {
		return ask(c, req)
	})
	if err != nil {
		t.Fatal(err)
	}
	return disposer
}

type recorder struct {
	mu   sync.Mutex
	seen []AskUserQuestionRequestEvent
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.seen)
}

func provider(answer string) (*recorder, answerer) {
	r := &recorder{}
	return r, func(_ context.Context, req AskUserQuestionRequestEvent) (AskUserQuestionAnswer, error) {
		r.mu.Lock()
		r.seen = append(r.seen, req)
		r.mu.Unlock()
		out := AskUserQuestionAnswer{Answers: []AskUserQuestionAnswerItem{}}
		for _, q := range req.Questions {
			out.Answers = append(out.Answers, AskUserQuestionAnswerItem{ID: q.ID, Selected: []string{answer}})
		}
		return out, nil
	}
}

func q(id, question string, options ...string) AskUserQuestionItem {
	item := AskUserQuestionItem{ID: id, Question: question}
	for _, label := range options {
		item.Options = append(item.Options, AskUserQuestionOption{Label: label})
	}
	return item
}

func expectCode(t *testing.T, err error, code string) *dsherror.HarnessError {
	t.Helper()
	var harness *dsherror.HarnessError
	if !errors.As(err, &harness) || harness.Code != code {
		t.Fatalf("err = %v, want code %s", err, code)
	}
	return harness
}

func expectQuestionError(t *testing.T, err error, code, message string) *dsherror.HarnessError {
	t.Helper()
	harness, ok := AsUserQuestionError(err)
	if !ok || harness.Code != code {
		t.Fatalf("err = %#v, want UserQuestionError %s", err, code)
	}
	if message != "" && harness.Message != message {
		t.Fatalf("message = %q, want %q", harness.Message, message)
	}
	return harness
}

var confirm = []AskUserQuestionItem{q("confirm", "Proceed?")}

// --- UserQuestionService ---

func TestDelegatesAskToProvider(t *testing.T) {
	root, service := bare(t)
	p, ask := provider("yes")
	register(t, root, ask)
	questions := []AskUserQuestionItem{q("confirm", "Proceed?", "yes")}
	result, err := service.Ask(AskUserQuestionRequest{Questions: questions})
	if err != nil {
		t.Fatal(err)
	}
	jsonEq(t, result, `{"answers":[{"id":"confirm","selected":["yes"]}]}`)
	if p.count() != 1 || p.seen[0].Agent != nil || p.seen[0].Wait != nil {
		t.Fatalf("seen = %+v", p.seen)
	}
	jsonEq(t, p.seen[0].Questions, `[{"id":"confirm","question":"Proceed?","options":[{"label":"yes"}]}]`)
}

func TestRejectsWithoutProvider(t *testing.T) {
	_, service := bare(t)
	_, err := service.Ask(AskUserQuestionRequest{Questions: confirm})
	expectQuestionError(t, err, CodeNoProvider, "no user-questions answerer accepted the request")
}

func TestProviderDisposalIsIdempotent(t *testing.T) {
	root, service := bare(t)
	_, ask := provider("approved")
	disposer := register(t, root, ask)
	disposer.Dispose()
	disposer.Dispose()
	_, err := service.Ask(AskUserQuestionRequest{Questions: confirm})
	expectCode(t, err, CodeNoProvider)
}

func TestDelegatesThroughComposedAnswerers(t *testing.T) {
	root, service := bare(t)
	delegated := 0
	if _, err := OnRequest(root, func(_ context.Context, _ AskUserQuestionRequestEvent, next func() (AskUserQuestionAnswer, error)) (AskUserQuestionAnswer, error) {
		delegated++
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	_, ask := provider("second")
	register(t, root, ask)
	result, err := service.Ask(AskUserQuestionRequest{Questions: []AskUserQuestionItem{q("confirm", "Proceed?", "second")}})
	if err != nil {
		t.Fatal(err)
	}
	jsonEq(t, result, `{"answers":[{"id":"confirm","selected":["second"]}]}`)
	if delegated != 1 {
		t.Fatalf("delegated %d", delegated)
	}
}

func TestFailsBeforeProviderWhenSignalAborted(t *testing.T) {
	root, service := bare(t)
	p, ask := provider("too late")
	register(t, root, ask)
	signal, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := service.Ask(AskUserQuestionRequest{Questions: confirm, Signal: signal})
	expectCode(t, err, CodeAskAborted)
	if p.count() != 0 {
		t.Fatal("provider reached")
	}
}

func TestNormalizesInFlightCancellation(t *testing.T) {
	root, service := bare(t)
	abortReason := errors.New("This operation was aborted")
	signal, cancel := context.WithCancelCause(context.Background())
	register(t, root, func(c context.Context, _ AskUserQuestionRequestEvent) (AskUserQuestionAnswer, error) {
		cancel(abortReason)
		return AskUserQuestionAnswer{}, abortReason
	})
	_, err := service.Ask(AskUserQuestionRequest{Questions: confirm, Signal: signal})
	harness := expectQuestionError(t, err, CodeAskAborted, "ask_user_question was aborted before the user answered")
	if harness.Cause != abortReason {
		t.Fatalf("cause = %v", harness.Cause)
	}
}

func TestPreservesDomainRejectionWhenProviderAborts(t *testing.T) {
	root, service := bare(t)
	signal, cancel := context.WithCancel(context.Background())
	cancelled := NewUserQuestionError("the user cancelled ask_user_question", "ASK_CANCELLED", nil)
	register(t, root, func(context.Context, AskUserQuestionRequestEvent) (AskUserQuestionAnswer, error) {
		cancel()
		return AskUserQuestionAnswer{}, cancelled
	})
	_, err := service.Ask(AskUserQuestionRequest{Questions: confirm, Signal: signal})
	if err != error(cancelled) {
		t.Fatalf("err = %v", err)
	}
}

func TestRestoresTransportedRejection(t *testing.T) {
	root, service := bare(t)
	transported := fmt.Errorf("transport: %w", NewUserQuestionError("the user cancelled ask_user_question", "ASK_CANCELLED", nil))
	register(t, root, func(context.Context, AskUserQuestionRequestEvent) (AskUserQuestionAnswer, error) {
		return AskUserQuestionAnswer{}, transported
	})
	_, err := service.Ask(AskUserQuestionRequest{Questions: confirm})
	harness := expectQuestionError(t, err, "ASK_CANCELLED", "the user cancelled ask_user_question")
	if harness.Cause != transported {
		t.Fatal("cause lost")
	}
}

func TestClassifiesProviderFailureAsProviderError(t *testing.T) {
	root, service := bare(t)
	failure := errors.New("provider failed")
	register(t, root, func(context.Context, AskUserQuestionRequestEvent) (AskUserQuestionAnswer, error) {
		return AskUserQuestionAnswer{}, failure
	})
	_, err := service.Ask(AskUserQuestionRequest{Questions: confirm})
	harness := expectQuestionError(t, err, CodeProviderError, "provider failed")
	if harness.Cause != failure {
		t.Fatal("cause lost")
	}
}

func TestClassifiesProviderPanicAsProviderError(t *testing.T) {
	root, service := bare(t)
	register(t, root, func(context.Context, AskUserQuestionRequestEvent) (AskUserQuestionAnswer, error) {
		panic("provider crashed")
	})
	_, err := service.Ask(AskUserQuestionRequest{Questions: confirm})
	expectQuestionError(t, err, CodeProviderError, "provider crashed")
}

func TestRejectsEmptyBatches(t *testing.T) {
	root, service := bare(t)
	p, ask := provider("x")
	register(t, root, ask)
	_, err := service.Ask(AskUserQuestionRequest{Questions: nil})
	expectQuestionError(t, err, CodeEmptyQuestions, "ask_user_question requires at least one question")
	if p.count() != 0 {
		t.Fatal("provider reached")
	}
}

func TestRejectsLiveSubagent(t *testing.T) {
	h := timedContext(t)
	p, ask := provider("x")
	register(t, h.root, ask)
	h.enter(t, newLiveAgent(h.root, "root", ""))
	child := newLiveAgent(h.root, "child", session.OriginSubagent)
	h.enter(t, child)
	_, err := h.service.Ask(AskUserQuestionRequest{Questions: confirm, Agent: child})
	expectQuestionError(t, err, CodeDelegatedCaller, "human interaction is unavailable while the calling agent is owned by another live agent; include the unresolved question or decision in the child agent's final result")
	if p.count() != 0 {
		t.Fatal("provider reached")
	}
}

func TestReachesProviderForResumedRoot(t *testing.T) {
	h := timedContext(t)
	_, ask := provider("yes")
	register(t, h.root, ask)
	header := &session.SessionHeader{Version: session.SessionFormatVersion, ID: "resumed-root", DelegationDepth: new(int)}
	*header.DelegationDepth = 1
	s, err := session.NewSession("resumed-root", nil, header, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	agent := &liveAgent{Stub: agenttest.WithSession(h.root, s)}
	h.enter(t, agent)
	result, err := h.service.Ask(AskUserQuestionRequest{Questions: []AskUserQuestionItem{q("confirm", "Proceed?", "yes")}, Agent: agent})
	if err != nil {
		t.Fatal(err)
	}
	jsonEq(t, result, `{"answers":[{"id":"confirm","selected":["yes"]}]}`)
}

func TestRejectsUnattestedAgent(t *testing.T) {
	root, service := bare(t)
	p, ask := provider("x")
	register(t, root, ask)
	_, err := service.Ask(AskUserQuestionRequest{Questions: confirm, Agent: newLiveAgent(root, "unattested", "")})
	expectQuestionError(t, err, CodeCallerNotLive, "human interaction requires the exact live calling agent when an agent is supplied")
	if p.count() != 0 {
		t.Fatal("provider reached")
	}
}

func TestRejectsStaleAgentReusingLiveID(t *testing.T) {
	h := timedContext(t)
	p, ask := provider("x")
	register(t, h.root, ask)
	h.enter(t, newLiveAgent(h.root, "same-id", ""))
	_, err := h.service.Ask(AskUserQuestionRequest{Questions: confirm, Agent: newLiveAgent(h.root, "same-id", "")})
	expectCode(t, err, CodeCallerNotLive)
	if p.count() != 0 {
		t.Fatal("provider reached")
	}
}

func TestPreservesCodedProviderRejection(t *testing.T) {
	root, service := bare(t)
	failure := dsherror.New("provider failed", "PROVIDER_OFFLINE", nil)
	register(t, root, func(context.Context, AskUserQuestionRequestEvent) (AskUserQuestionAnswer, error) {
		return AskUserQuestionAnswer{}, failure
	})
	_, err := service.Ask(AskUserQuestionRequest{Questions: confirm})
	if err != error(failure) {
		t.Fatalf("err = %v", err)
	}
}

func intentPlanReview(approve string) *AskUserQuestionIntent {
	return &AskUserQuestionIntent{Kind: IntentPlanReview, Approve: approve}
}

func strp(s string) *string { return &s }

func TestRejectsIntentNamingNoOption(t *testing.T) {
	root, service := bare(t)
	p, ask := provider("x")
	register(t, root, ask)
	for _, options := range [][]string{{"Approve"}, nil} {
		item := q("plan-review", "Approve?", options...)
		item.Detail = strp("# Plan")
		item.Intent = intentPlanReview("Ship it")
		_, err := service.Ask(AskUserQuestionRequest{Questions: []AskUserQuestionItem{item}})
		expectQuestionError(t, err, CodeBadIntent, `question plan-review declares intent plan-review whose approve label "Ship it" names none of its options`)
	}
	if p.count() != 0 {
		t.Fatal("provider reached")
	}
}

func TestRejectsPlanReviewWithoutDetail(t *testing.T) {
	root, service := bare(t)
	p, ask := provider("x")
	register(t, root, ask)
	item := q("plan-review", "Approve?", "Approve", "Keep planning")
	item.Intent = intentPlanReview("Approve")
	_, err := service.Ask(AskUserQuestionRequest{Questions: []AskUserQuestionItem{item}})
	expectQuestionError(t, err, CodeBadIntent, "question plan-review declares intent plan-review without the detail it reviews")
	if p.count() != 0 {
		t.Fatal("provider reached")
	}
}

func TestPassesIntentThrough(t *testing.T) {
	root, service := bare(t)
	p, ask := provider("Approve")
	register(t, root, ask)
	review := q("plan-review", "Approve?", "Approve", "Keep planning")
	review.Detail = strp("# Plan")
	review.Intent = intentPlanReview("Approve")
	result, err := service.Ask(AskUserQuestionRequest{Questions: []AskUserQuestionItem{q("plain", "Proceed?", "Approve"), review}})
	if err != nil {
		t.Fatal(err)
	}
	jsonEq(t, result.Answers, `[{"id":"plain","selected":["Approve"]},{"id":"plan-review","selected":["Approve"]}]`)
	jsonEq(t, p.seen[0].Questions[1].Intent, `{"kind":"plan-review","approve":"Approve"}`)
}

// --- askTimed ---

var timedQuestions = []AskUserQuestionItem{q("scope", "Which scope?", "Tool only")}

const timedCallID = llm.ToolCallID("ask-timed")

type askResult struct {
	result TimedUserQuestionResult
	err    error
}

func askTimedAsync(service *UserQuestionService, request AskUserQuestionRequest, callID llm.ToolCallID, timeoutMs int64) <-chan askResult {
	out := make(chan askResult, 1)
	go func() {
		result, err := service.AskTimed(request, callID, timeoutMs)
		out <- askResult{result, err}
	}()
	return out
}

func await(t *testing.T, ch <-chan askResult) askResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("askTimed never settled")
		return askResult{}
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition never held")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func (s *UserQuestionService) hasWait(agent coreagent.Agent, callID llm.ToolCallID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.waits[agent][callID] != nil
}

func expectPending(t *testing.T, r askResult, callID llm.ToolCallID) {
	t.Helper()
	if r.err != nil || !r.result.Pending || r.result.CallID != callID {
		t.Fatalf("result = %+v, err = %v", r.result, r.err)
	}
	jsonEq(t, r.result, `{"pending":true,"callId":"`+string(callID)+`"}`)
}

type frames struct {
	ch    chan int64
	ended chan error
}

func attachAsync(service *UserQuestionService, signal context.Context, agent coreagent.Agent, callID llm.ToolCallID) frames {
	f := frames{ch: make(chan int64, 4), ended: make(chan error, 1)}
	go func() {
		f.ended <- service.AttachWait(signal, agent, callID, func(ms int64) error { f.ch <- ms; return nil })
		close(f.ch)
	}()
	return f
}

func TestAskTimedSiblingWaitsAndUnloadCancels(t *testing.T) {
	h := timedContext(t)
	agent := newLiveAgent(h.root, "timed-sibling-waits", "")
	h.enter(t, agent)
	laterCallID := llm.ToolCallID("ask-later")
	first := askTimedAsync(h.service, AskUserQuestionRequest{Agent: agent, Questions: timedQuestions}, timedCallID, 2*unit.Milliseconds())
	later := askTimedAsync(h.service, AskUserQuestionRequest{Agent: agent, Questions: timedQuestions}, laterCallID, 50*unit.Milliseconds())
	expectPending(t, await(t, first), timedCallID)
	waitFor(t, func() bool { return h.service.hasWait(agent, laterCallID) })
	claim := attachAsync(h.service, context.Background(), agent, laterCallID)
	if remaining := <-claim.ch; remaining <= 0 {
		t.Fatalf("remaining = %d", remaining)
	}
	h.fiber.Dispose()
	expectCode(t, await(t, later).err, CodeAskAborted)
	if err := <-claim.ended; err != nil {
		t.Fatal(err)
	}
}

func TestAskTimedExpiresForwardedRequestWithoutClient(t *testing.T) {
	h := timedContext(t)
	agent := newLiveAgent(h.root, "timed-no-client", "")
	h.enter(t, agent)
	turn, cancelTurn := context.WithCancel(context.Background())
	defer cancelTurn()
	var forwarded context.Context
	var mu sync.Mutex
	register(t, h.root, func(c context.Context, req AskUserQuestionRequestEvent) (AskUserQuestionAnswer, error) {
		mu.Lock()
		forwarded = req.Signal
		mu.Unlock()
		<-req.Signal.Done()
		return AskUserQuestionAnswer{}, fmt.Errorf("forwarded request aborted: %w", context.Cause(req.Signal))
	})
	result := askTimedAsync(h.service, AskUserQuestionRequest{Agent: agent, Questions: timedQuestions, Signal: turn}, timedCallID, 3*unit.Milliseconds())
	expectPending(t, await(t, result), timedCallID)
	mu.Lock()
	defer mu.Unlock()
	if forwarded == turn || forwarded.Err() == nil || turn.Err() != nil {
		t.Fatal("forwarded signal is not the wait's own")
	}
}

func TestAskTimedClaimedWaitStaysOpenUntilAnswer(t *testing.T) {
	h := timedContext(t)
	agent := newLiveAgent(h.root, "timed-claimed", "")
	h.enter(t, agent)
	answer := make(chan AskUserQuestionAnswer)
	register(t, h.root, func(c context.Context, _ AskUserQuestionRequestEvent) (AskUserQuestionAnswer, error) {
		return <-answer, nil
	})
	result := askTimedAsync(h.service, AskUserQuestionRequest{Agent: agent, Questions: timedQuestions}, timedCallID, 2*unit.Milliseconds())
	waitFor(t, func() bool { return h.service.hasWait(agent, timedCallID) })
	stream := attachAsync(h.service, context.Background(), agent, timedCallID)
	if remaining := <-stream.ch; remaining <= 0 || remaining > (2*unit).Milliseconds() {
		t.Fatalf("remaining = %d", remaining)
	}
	time.Sleep(4 * unit)
	select {
	case r := <-result:
		t.Fatalf("settled while claimed: %+v", r)
	default:
	}
	_, err := h.service.AskTimed(AskUserQuestionRequest{Agent: agent, Questions: timedQuestions}, timedCallID, 5000)
	expectCode(t, err, CodeDuplicateWait)
	answer <- AskUserQuestionAnswer{Answers: []AskUserQuestionAnswerItem{{ID: "scope", Selected: []string{"Tool only"}}}}
	r := await(t, result)
	if r.err != nil {
		t.Fatal(r.err)
	}
	jsonEq(t, r.result, `{"answers":[{"id":"scope","selected":["Tool only"]}]}`)
	if err := <-stream.ended; err != nil {
		t.Fatal(err)
	}
	yielded := false
	if err := h.service.AttachWait(context.Background(), agent, timedCallID, func(int64) error { yielded = true; return nil }); err != nil || yielded {
		t.Fatal("attached to a settled wait")
	}
}

func TestAskTimedReturnsAnswerInsideWindow(t *testing.T) {
	h := timedContext(t)
	agent := newLiveAgent(h.root, "timed-answered", "")
	h.enter(t, agent)
	p, ask := provider("Tool only")
	register(t, h.root, ask)
	result, err := h.service.AskTimed(AskUserQuestionRequest{Agent: agent, Questions: timedQuestions}, timedCallID, 120_000)
	if err != nil {
		t.Fatal(err)
	}
	jsonEq(t, result, `{"answers":[{"id":"scope","selected":["Tool only"]}]}`)
	if wait := p.seen[0].Wait; wait == nil || wait.CallID != timedCallID || !wait.Timed {
		t.Fatalf("wait = %+v", wait)
	}
}

func wireRejection(code string) error {
	return fmt.Errorf("remote: %w", NewUserQuestionError("client rejected with "+code, code, nil))
}

func TestAskTimedMapsClientDeadline(t *testing.T) {
	h := timedContext(t)
	agent := newLiveAgent(h.root, "timed-expired", "")
	h.enter(t, agent)
	code := CodeAskTimedOut
	register(t, h.root, func(context.Context, AskUserQuestionRequestEvent) (AskUserQuestionAnswer, error) {
		return AskUserQuestionAnswer{}, wireRejection(code)
	})
	result, err := h.service.AskTimed(AskUserQuestionRequest{Agent: agent, Questions: timedQuestions}, timedCallID, 120_000)
	expectPending(t, askResult{result, err}, timedCallID)
	code = "ASK_CANCELLED"
	_, err = h.service.AskTimed(AskUserQuestionRequest{Agent: agent, Questions: timedQuestions}, timedCallID, 120_000)
	expectQuestionError(t, err, "ASK_CANCELLED", "")
}

func TestAskTimedHoldsUnclaimedUntilDeadline(t *testing.T) {
	h := timedContext(t)
	agent := newLiveAgent(h.root, "timed-unclaimed", "")
	h.enter(t, agent)
	start := time.Now()
	result := askTimedAsync(h.service, AskUserQuestionRequest{Agent: agent, Questions: timedQuestions}, timedCallID, 3*unit.Milliseconds())
	time.Sleep(unit)
	select {
	case r := <-result:
		t.Fatalf("settled early: %+v", r)
	default:
	}
	expectPending(t, await(t, result), timedCallID)
	if time.Since(start) < 3*unit {
		t.Fatal("returned before the deadline")
	}
}

func TestAskTimedAbortsHoldWithTurnSignal(t *testing.T) {
	h := timedContext(t)
	agent := newLiveAgent(h.root, "timed-aborted-hold", "")
	h.enter(t, agent)
	turn, cancel := context.WithCancel(context.Background())
	result := askTimedAsync(h.service, AskUserQuestionRequest{Agent: agent, Questions: timedQuestions, Signal: turn}, timedCallID, 5000)
	time.Sleep(unit)
	cancel()
	expectCode(t, await(t, result).err, CodeAskAborted)
}

func TestAskTimedClassifiesProviderCrash(t *testing.T) {
	h := timedContext(t)
	agent := newLiveAgent(h.root, "timed-provider-crash", "")
	h.enter(t, agent)
	crash := errors.New("provider crashed")
	register(t, h.root, func(context.Context, AskUserQuestionRequestEvent) (AskUserQuestionAnswer, error) {
		return AskUserQuestionAnswer{}, crash
	})
	_, err := h.service.AskTimed(AskUserQuestionRequest{Agent: agent, Questions: timedQuestions}, timedCallID, 120_000)
	harness := expectQuestionError(t, err, CodeProviderError, "provider crashed")
	if harness.Cause != crash {
		t.Fatal("cause lost")
	}
}

func TestAskTimedSkipsHoldWhenTurnEndedUnclaimed(t *testing.T) {
	h := timedContext(t)
	agent := newLiveAgent(h.root, "timed-preaborted-hold", "")
	h.enter(t, agent)
	turn, cancel := context.WithCancelCause(context.Background())
	register(t, h.root, func(context.Context, AskUserQuestionRequestEvent) (AskUserQuestionAnswer, error) {
		cancel(errors.New("turn ended"))
		return AskUserQuestionAnswer{}, wireRejection(CodeNoProvider)
	})
	_, err := h.service.AskTimed(AskUserQuestionRequest{Agent: agent, Questions: timedQuestions, Signal: turn}, timedCallID, 5000)
	expectQuestionError(t, err, CodeAskAborted, "")
}

func TestAskTimedRejectsNonPositiveWaits(t *testing.T) {
	h := timedContext(t)
	agent := newLiveAgent(h.root, "timed-invalid", "")
	h.enter(t, agent)
	p, ask := provider("x")
	register(t, h.root, ask)
	for _, timeout := range []int64{0, -1, 2_147_483_648} {
		_, err := h.service.AskTimed(AskUserQuestionRequest{Agent: agent, Questions: timedQuestions}, timedCallID, timeout)
		expectQuestionError(t, err, CodeBadTimeout, "timeout must fit a positive platform timer")
	}
	if p.count() != 0 {
		t.Fatal("provider reached")
	}
}

// --- late replies ---

const timedToolSchema = timedSchema

func appendOrFail(t *testing.T, s *session.Session, typ string, data any, surface bool) session.SessionEvent {
	t.Helper()
	var intent *session.SurfaceIntent
	if surface {
		intent = &session.SurfaceIntent{SurfaceOp: session.AppendOp}
	}
	event, err := s.Append(typ, data, intent)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func askInLog(t *testing.T, agent coreagent.Agent, callID llm.ToolCallID, tools ...string) {
	t.Helper()
	if tools == nil {
		tools = []string{timedToolSchema}
	}
	s := agent.Session()
	appendOrFail(t, s, session.EventTurnStart, session.TurnStartData{Turn: 1}, false)
	appendOrFail(t, s, session.EventStepStart, session.StepData{Turn: 1, Step: 1}, false)
	appendOrFail(t, s, session.EventRequestHeader, json.RawMessage(`{"header":{"config":{"provider":"deepseek-official","model":"deepseek-v4-flash"},"tools":[`+strings.Join(tools, ",")+`]},"reason":"initial"}`), false)
	askToolCall(t, agent, callID)
}

func askToolCall(t *testing.T, agent coreagent.Agent, callID llm.ToolCallID) {
	t.Helper()
	arguments, _ := json.Marshal(map[string]any{"questions": timedQuestions})
	appendOrFail(t, agent.Session(), session.EventToolCall, session.ToolCallData{Turn: 1, Step: 1, CallID: callID, Name: ASK_USER_QUESTION_TOOL, Arguments: string(arguments)}, false)
}

func continueInLog(t *testing.T, agent coreagent.Agent, callID llm.ToolCallID) {
	t.Helper()
	text, _ := json.Marshal(map[string]any{"pending": true, "callId": callID})
	appendOrFail(t, agent.Session(), session.EventToolResult, session.ToolResultData{Turn: 1, Step: 1, Message: llm.CreateToolResultMessage(llm.ToolResultMessageInput{CallID: callID, Content: []llm.ContentBlock{llm.TextBlock(string(text))}})}, true)
}

var batch = AskUserQuestionAnswer{Answers: []AskUserQuestionAnswerItem{{ID: "scope", Selected: []string{"Tool only"}}}}

func (h *timed) emitEvent(s *session.Session, event session.SessionEvent) {
	h.root.Emit(session.EventSessionEvent, s, event)
}

func (h *timed) claimed(agent coreagent.Agent, message llm.Message, turn int) {
	coreagent.EmitAgentEvent(h.root, agent, coreagent.EventInboxClaimed, coreagent.InboxClaimedPayload{Message: message, Turn: turn})
}

func (h *timed) discarded(agent coreagent.Agent, message llm.Message) {
	coreagent.EmitAgentEvent(h.root, agent, coreagent.EventInboxDiscarded, coreagent.InboxDiscardedPayload{Message: message})
}

func mustAnswer(t *testing.T, h *timed, agent coreagent.Agent, callID llm.ToolCallID, answer AskUserQuestionAnswer, want bool) {
	t.Helper()
	got, err := h.service.Answer(agent, callID, answer)
	if err != nil || got != want {
		t.Fatalf("answer = %v, %v; want %v", got, err, want)
	}
}

func expectQueued(t *testing.T, h *timed, agent coreagent.Agent, callID llm.ToolCallID) {
	t.Helper()
	_, err := h.service.Answer(agent, callID, batch)
	expectQuestionError(t, err, CodeReplyQueued, "a reply is already queued for this question")
}

func TestLateAnswerSteersAndClosesOnAdmission(t *testing.T) {
	h := timedContext(t)
	agent := newLiveAgent(h.root, "late-answer", "")
	h.enter(t, agent)
	askInLog(t, agent, timedCallID)
	continueInLog(t, agent, timedCallID)
	mustAnswer(t, h, agent, timedCallID, batch, true)
	steers := agent.steers()
	if len(steers) != 1 {
		t.Fatalf("steers = %d", len(steers))
	}
	steered := steers[0]
	jsonEq(t, steered.Source, `{"kind":"user-question-reply","callId":"ask-timed","outcome":"answered"}`)
	if want := `{"kind":"answer_to_pending_question","tool":"ask_user_question","callId":"ask-timed","questions":[{"id":"scope","question":"Which scope?","options":[{"label":"Tool only"}]}],"answers":[{"id":"scope","selected":["Tool only"]}]}`; steered.Content[0].Text != want {
		t.Fatalf("reply text = %s", steered.Content[0].Text)
	}
	inserted, _ := json.Marshal(steered)
	appendOrFail(t, agent.Session(), coreagent.EventInboxSpliced, json.RawMessage(`{"target":"next-step","start":0,"inserted":[`+string(inserted)+`]}`), false)
	appendOrFail(t, agent.Session(), session.EventUserMessage, steered, true)
	mustAnswer(t, h, agent, timedCallID, batch, false)
}

func TestLateAnswersForDifferentBatches(t *testing.T) {
	h := timedContext(t)
	agent := newLiveAgent(h.root, "late-out-of-order", "")
	second := llm.ToolCallID("another-timed-batch")
	h.enter(t, agent)
	askInLog(t, agent, timedCallID)
	continueInLog(t, agent, timedCallID)
	askToolCall(t, agent, second)
	continueInLog(t, agent, second)
	mustAnswer(t, h, agent, second, batch, true)
	mustAnswer(t, h, agent, timedCallID, batch, true)
	sources := []llm.MessageSource{}
	for _, message := range agent.Inbox().NextStep() {
		sources = append(sources, message.Source)
	}
	jsonEq(t, sources, `[{"kind":"user-question-reply","callId":"another-timed-batch","outcome":"answered"},{"kind":"user-question-reply","callId":"ask-timed","outcome":"answered"}]`)
	if len(agent.Inbox().NextTurn()) != 0 {
		t.Fatal("queued a turn")
	}
}

func TestLateAnswerRetryAfterDiscard(t *testing.T) {
	h := timedContext(t)
	agent := newLiveAgent(h.root, "late-duplicate", "")
	h.enter(t, agent)
	askInLog(t, agent, timedCallID)
	continueInLog(t, agent, timedCallID)
	mustAnswer(t, h, agent, timedCallID, batch, true)
	expectQueued(t, h, agent, timedCallID)
	if len(agent.steers()) != 1 {
		t.Fatal("steered twice")
	}
	first := agent.steers()[0]
	agent.mu.Lock()
	agent.nextStep = agent.nextStep[1:]
	agent.mu.Unlock()
	h.discarded(agent, first)
	mustAnswer(t, h, agent, timedCallID, batch, true)
	if len(agent.steers()) != 2 {
		t.Fatal("retry not steered")
	}
}

func replyFor(callID llm.ToolCallID, text string) llm.Message {
	return replyMessage(callID, llm.TextBlock(text))
}

func TestLateAnswerRefusesReplyInDurableInbox(t *testing.T) {
	h := timedContext(t)
	agent := newLiveAgent(h.root, "late-inbox", "")
	h.enter(t, agent)
	askInLog(t, agent, timedCallID)
	continueInLog(t, agent, timedCallID)
	queued := replyFor(timedCallID, "queued reply")
	agent.nextStep = append(agent.nextStep, queued)
	expectQueued(t, h, agent, timedCallID)
	agent.nextStep = nil
	agent.nextTurn = append(agent.nextTurn, queued)
	expectQueued(t, h, agent, timedCallID)
	if len(agent.steers()) != 0 {
		t.Fatal("steered")
	}
}

func TestLateAnswerReservesClaimedRestoredReply(t *testing.T) {
	h := timedContext(t)
	agent := newLiveAgent(h.root, "late-restored-claim", "")
	h.enter(t, agent)
	askInLog(t, agent, timedCallID)
	continueInLog(t, agent, timedCallID)
	restored := replyFor(timedCallID, "restored reply")
	agent.nextStep = append(agent.nextStep, restored)
	expectQueued(t, h, agent, timedCallID)
	agent.nextStep = nil
	h.claimed(agent, restored, 1)
	expectQueued(t, h, agent, timedCallID)
	// An unexpected second claim for the same call must not replace the
	// first reservation.
	h.claimed(agent, replyFor(timedCallID, "another restored reply"), 2)
	ended := appendOrFail(t, agent.Session(), session.EventTurnEnd, json.RawMessage(`{"turn":1,"reason":{"kind":"aborted","reason":{"kind":"user"}}}`), false)
	h.emitEvent(agent.Session(), ended)
	mustAnswer(t, h, agent, timedCallID, batch, true)
}

func TestLateAnswerKeepsReservationThroughUnrelatedEvents(t *testing.T) {
	h := timedContext(t)
	agent := newLiveAgent(h.root, "late-unrelated", "")
	h.enter(t, agent)
	askInLog(t, agent, timedCallID)
	continueInLog(t, agent, timedCallID)
	other := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("other")}, llm.MessageSource{Kind: "user", Raw: json.RawMessage(`{"kind":"user"}`)})
	otherReply := replyFor("other-call", "other reply")
	otherSession := agenttest.New(h.root, "other-session", "").Session()
	otherEnd := appendOrFail(t, otherSession, session.EventTurnEnd, session.TurnEndData{Turn: 1, Reason: session.TurnEndReason{Kind: "completed"}}, false)
	h.emitEvent(otherSession, otherEnd)
	h.claimed(agent, otherReply, 1)

	mustAnswer(t, h, agent, timedCallID, batch, true)
	h.claimed(agent, other, 1)
	h.claimed(agent, otherReply, 1)
	h.discarded(agent, other)
	h.discarded(agent, otherReply)
	for _, message := range []llm.Message{other, otherReply} {
		h.emitEvent(agent.Session(), appendOrFail(t, agent.Session(), session.EventUserMessage, message, true))
	}
	h.emitEvent(agent.Session(), appendOrFail(t, agent.Session(), session.EventStepEnd, session.StepData{Turn: 1, Step: 1}, false))
	h.emitEvent(agent.Session(), appendOrFail(t, agent.Session(), session.EventTurnEnd, session.TurnEndData{Turn: 1, Reason: session.TurnEndReason{Kind: "completed"}}, false))
	agent.mu.Lock()
	agent.nextStep = nil
	agent.mu.Unlock()
	expectQueued(t, h, agent, timedCallID)
	if len(agent.steers()) != 1 {
		t.Fatal("steered twice")
	}
}

func TestLateAnswerRetryWhenClaimEndsWithoutAdmission(t *testing.T) {
	h := timedContext(t)
	agent := newLiveAgent(h.root, "late-claimed", "")
	h.enter(t, agent)
	askInLog(t, agent, timedCallID)
	continueInLog(t, agent, timedCallID)
	mustAnswer(t, h, agent, timedCallID, batch, true)
	first := agent.steers()[0]
	agent.mu.Lock()
	agent.nextStep = nil
	agent.mu.Unlock()
	h.claimed(agent, first, 1)
	expectQueued(t, h, agent, timedCallID)
	ended := appendOrFail(t, agent.Session(), session.EventTurnEnd, json.RawMessage(`{"turn":1,"reason":{"kind":"aborted","reason":{"kind":"user"}}}`), false)
	h.emitEvent(agent.Session(), ended)
	mustAnswer(t, h, agent, timedCallID, batch, true)
	if len(agent.steers()) != 2 {
		t.Fatal("retry not steered")
	}
}

func TestLateAnswerRetryWhenSteerFails(t *testing.T) {
	h := timedContext(t)
	agent := newLiveAgent(h.root, "late-steer-error", "")
	agent.failSteerAt = 1
	h.enter(t, agent)
	askInLog(t, agent, timedCallID)
	continueInLog(t, agent, timedCallID)
	if _, err := h.service.Answer(agent, timedCallID, batch); err == nil || err.Error() != "steer failed" {
		t.Fatalf("err = %v", err)
	}
	mustAnswer(t, h, agent, timedCallID, batch, true)
	if len(agent.steers()) != 2 {
		t.Fatal("steers")
	}
}

func TestLateAnswerRefusesOpenAndUnknownCalls(t *testing.T) {
	h := timedContext(t)
	agent := newLiveAgent(h.root, "late-open", "")
	h.enter(t, agent)
	askInLog(t, agent, timedCallID)
	empty := AskUserQuestionAnswer{Answers: []AskUserQuestionAnswerItem{}}
	mustAnswer(t, h, agent, timedCallID, empty, false)
	mustAnswer(t, h, agent, "never-asked", empty, false)
	if len(agent.steers()) != 0 {
		t.Fatal("steered")
	}
}

func TestLateAnswerRefusesMalformedBatch(t *testing.T) {
	h := timedContext(t)
	agent := newLiveAgent(h.root, "late-malformed", "")
	h.enter(t, agent)
	askInLog(t, agent, timedCallID)
	continueInLog(t, agent, timedCallID)
	item := func(id string, selected ...string) AskUserQuestionAnswerItem {
		if selected == nil {
			selected = []string{}
		}
		return AskUserQuestionAnswerItem{ID: id, Selected: selected}
	}
	for _, answers := range [][]AskUserQuestionAnswerItem{
		{},
		{item("other", "Tool only")},
		{item("scope", "Tool only"), item("scope")},
		{item("scope", "Tool only"), item("other")},
	} {
		_, err := h.service.Answer(agent, timedCallID, AskUserQuestionAnswer{Answers: answers})
		expectQuestionError(t, err, CodeBadAnswer, fmt.Sprintf("the answer batch for %s must name each of its 1 questions exactly once", timedCallID))
	}
	if len(agent.steers()) != 0 {
		t.Fatal("steered")
	}
	mustAnswer(t, h, agent, timedCallID, AskUserQuestionAnswer{Answers: []AskUserQuestionAnswerItem{item("scope")}}, true)
}

func TestBlockingApprovalAskStaysUnanswerable(t *testing.T) {
	h := timedContext(t)
	agent := newLiveAgent(h.root, "approval-blocking", "")
	h.enter(t, agent)
	answers := AskUserQuestionAnswer{Answers: []AskUserQuestionAnswerItem{{ID: "scope", Selected: []string{"Tool only"}}}}
	askInLog(t, agent, timedCallID)
	_, ask := provider("Tool only")
	answerer := register(t, h.root, ask)
	result, err := h.service.Ask(AskUserQuestionRequest{Agent: agent, Questions: timedQuestions})
	if err != nil {
		t.Fatal(err)
	}
	jsonEq(t, result, `{"answers":[{"id":"scope","selected":["Tool only"]}]}`)
	view := h.service.projection().StateOf(agent.Session()).Questions
	if len(view.Active) != 1 || view.Active[0].CallID != timedCallID || view.Active[0].State != StateOpen || len(view.Settled) != 0 {
		t.Fatalf("view = %+v", view)
	}
	mustAnswer(t, h, agent, timedCallID, answers, false)

	answerer.Dispose()
	callID := llm.ToolCallID("approval-cancelled")
	askInLog(t, agent, callID)
	turn, cancel := context.WithCancelCause(context.Background())
	register(t, h.root, func(context.Context, AskUserQuestionRequestEvent) (AskUserQuestionAnswer, error) {
		cancel(errors.New("turn ended"))
		return AskUserQuestionAnswer{}, errors.New("the answer UI closed")
	})
	_, err = h.service.Ask(AskUserQuestionRequest{Agent: agent, Questions: timedQuestions, Signal: turn})
	expectCode(t, err, CodeAskAborted)
	view = h.service.projection().StateOf(agent.Session()).Questions
	if len(view.Active) != 2 || view.Active[1].CallID != callID || view.Active[1].State != StateOpen {
		t.Fatalf("view = %+v", view)
	}
	mustAnswer(t, h, agent, callID, answers, false)
	if len(agent.steers()) != 0 {
		t.Fatal("steered")
	}
}

func TestLegacyInterruptedCallNeverListed(t *testing.T) {
	h := timedContext(t)
	agent := newLiveAgent(h.root, "legacy-interrupted", "")
	h.enter(t, agent)
	askInLog(t, agent, timedCallID, legacySchema)
	appendOrFail(t, agent.Session(), session.EventToolResult, session.ToolResultData{
		Turn: 1, Step: 1,
		Message: llm.CreateToolResultMessage(llm.ToolResultMessageInput{CallID: timedCallID, Content: []llm.ContentBlock{llm.TextBlock("The tool call was interrupted after it was recorded.")}, IsError: true}),
		Error:   &session.ToolResultError{Name: "SessionFormatError", Code: session.ToolOutcomeUnknown},
	}, true)
	jsonEq(t, h.service.projection().StateOf(agent.Session()).Questions, empty)
	mustAnswer(t, h, agent, timedCallID, AskUserQuestionAnswer{Answers: []AskUserQuestionAnswerItem{{ID: "scope", Selected: []string{}}}}, false)
}

// --- fixed approval presentation ---

func approvalQuestion() AskUserQuestionItem {
	return AskUserQuestionItem{
		ID: "access", Question: "Allow access?", Detail: strp("Scope of access"),
		Options: []AskUserQuestionOption{{Label: "Task"}, {Label: "Deny"}, {Label: "Always"}},
		Intent:  &AskUserQuestionIntent{Kind: IntentApproval, Approve: "Task", Reject: "Deny", Always: strp("Always")},
	}
}

func TestApprovalPreservesFixedChoices(t *testing.T) {
	for _, persistent := range []bool{true, false} {
		root, service := bare(t)
		selected := "Task"
		if persistent {
			selected = "Always"
		}
		p, ask := provider(selected)
		register(t, root, ask)
		item := approvalQuestion()
		if !persistent {
			item.Options = item.Options[:2]
			item.Intent = &AskUserQuestionIntent{Kind: IntentApproval, Approve: "Task", Reject: "Deny"}
		}
		result, err := service.Ask(AskUserQuestionRequest{Questions: []AskUserQuestionItem{item}})
		if err != nil {
			t.Fatal(err)
		}
		jsonEq(t, result, `{"answers":[{"id":"access","selected":["`+selected+`"]}]}`)
		if p.seen[0].Questions[0].Intent != item.Intent {
			t.Fatal("intent not passed through")
		}
	}
}

func TestApprovalRejectsMalformedActions(t *testing.T) {
	for _, tc := range []struct{ kind, message string }{
		{"unoffered", `question access declares intent approval whose action label "Unknown" names none of its options`},
		{"duplicate", `approval question access requires distinct action labels; received ["Task","Deny","Task"]`},
		{"extra", "approval question access requires 3 options matching its actions; received 4"},
		{"multiple", "approval presentation requires one question; received 2"},
		{"multiselect", "approval question access does not support multiSelect"},
		{"timed", "approval question access requires a blocking request without wait"},
		{"detail", "question access declares intent approval without the scope detail it requires"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			root, service := bare(t)
			p, ask := provider("x")
			register(t, root, ask)
			item := approvalQuestion()
			switch tc.kind {
			case "unoffered":
				item.Intent.Approve = "Unknown"
			case "duplicate":
				item.Intent.Always = strp("Task")
			case "extra":
				item.Options = append(item.Options, AskUserQuestionOption{Label: "Something else"})
			}
			request := AskUserQuestionRequest{Questions: []AskUserQuestionItem{item}}
			switch tc.kind {
			case "multiple":
				other := approvalQuestion()
				other.ID = "other"
				request.Questions = append(request.Questions, other)
			case "detail":
				request.Questions[0].Detail = nil
			case "multiselect":
				request.Questions[0].MultiSelect = new(bool)
				*request.Questions[0].MultiSelect = true
			case "timed":
				request.Wait = &RequestWait{CallID: "call"}
			}
			_, err := service.Ask(request)
			expectQuestionError(t, err, CodeBadIntent, tc.message)
			if p.count() != 0 {
				t.Fatal("provider reached")
			}
		})
	}
}
