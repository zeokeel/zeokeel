// Port of DSH packages/llm/llm-retry/tests/retry.spec.ts,
// initialization.spec.ts and persistence.spec.ts (selected cases; the agent
// loop is not ported, so the `agent/request-error` waterfall is dispatched
// directly on a stub agent the way the loop does — see PARITY.md).

package llmretry

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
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

// timers is a manual clock for backoff waits (DSH vi.useFakeTimers).
type timers struct {
	mu      sync.Mutex
	waits   []time.Duration
	pending []chan time.Time
	started chan struct{}
}

func newTimers() *timers { return &timers{started: make(chan struct{}, 16)} }

func (t *timers) after(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	t.mu.Lock()
	t.waits = append(t.waits, d)
	t.pending = append(t.pending, ch)
	t.mu.Unlock()
	t.started <- struct{}{}
	return ch
}

// fire releases every pending wait.
func (t *timers) fire() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, ch := range t.pending {
		ch <- time.Now()
	}
	t.pending = nil
}

func (t *timers) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.waits)
}

type env struct {
	ctx    cordis.Context
	fiber  *cordis.Fiber
	agent  *agenttest.Stub
	timers *timers
	logs   *logSink
}

func harness(t *testing.T, random func() float64, beforeRetry func(ctx cordis.Context)) *env {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	logs := &logSink{}
	if _, err := ctx.LogExporter(logs); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(session.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := agenttest.Mount(ctx); err != nil {
		t.Fatal(err)
	}
	if beforeRetry != nil {
		beforeRetry(ctx)
	}
	clock := newTimers()
	fiber, err := ctx.Plugin(&Plugin{Internals: RetryInternals{Random: random, After: clock.after}}, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("retry plugin %v: %v", fiber.State(), fiber.Error())
	}
	return &env{ctx: ctx, fiber: fiber, agent: agenttest.New(ctx, "retry-session", ""), timers: clock, logs: logs}
}

func policy(t *testing.T, config map[string]any) *llm.ResolvedRetryPolicy {
	t.Helper()
	resolved, err := llm.ResolveRetryPolicy(config, "retry test provider")
	if err != nil {
		t.Fatal(err)
	}
	return &resolved
}

func normalConfig(maxRetries int, codes []any, backoff map[string]any) map[string]any {
	merged := map[string]any{"initialDelayMs": 500.0, "maxDelayMs": 10_000.0, "jitterRatio": 0.0}
	for k, v := range backoff {
		merged[k] = v
	}
	config := map[string]any{"mode": "normal", "maxRetries": float64(maxRetries), "backoff": merged}
	if codes != nil {
		config["retryableCodes"] = codes
	}
	return config
}

func alwaysConfig(backoff map[string]any) map[string]any {
	merged := map[string]any{"initialDelayMs": 500.0, "maxDelayMs": 10_000.0, "jitterRatio": 0.0}
	for k, v := range backoff {
		merged[k] = v
	}
	return map[string]any{"mode": "always", "backoff": merged}
}

type outcome struct {
	action    *agent.RequestErrorAction
	err       error
	delegated bool
}

// requestError dispatches one `agent/request-error` waterfall as the loop
// does; the innermost default leaves the failure terminal and records that
// it was reached.
func (e *env) requestError(signal context.Context, turn, step int, provider string, failure llm.LlmFailure, retryPolicy *llm.ResolvedRetryPolicy) outcome {
	var out outcome
	out.action, out.err = agent.Waterfall(agent.AgentEvents(e.ctx, e.agent, nil), signal, agent.EventRequestError,
		agent.RequestErrorPayload{Turn: turn, Step: step, Provider: provider, Failure: failure, RetryPolicy: retryPolicy},
		func(context.Context) (*agent.RequestErrorAction, error) {
			out.delegated = true
			return nil, nil
		})
	return out
}

// async runs requestError in the background, waiting until its backoff
// timer is armed.
func (e *env) async(t *testing.T, signal context.Context, failure llm.LlmFailure, retryPolicy *llm.ResolvedRetryPolicy) <-chan outcome {
	t.Helper()
	done := make(chan outcome, 1)
	go func() { done <- e.requestError(signal, 1, 1, "mock", failure, retryPolicy) }()
	select {
	case <-e.timers.started:
	case result := <-done:
		t.Fatalf("settled without a backoff wait: %+v", result)
	case <-time.After(5 * time.Second):
		t.Fatal("backoff wait was not armed")
	}
	return done
}

func (e *env) events(eventType string) []session.SessionEvent {
	out := []session.SessionEvent{}
	for _, event := range e.agent.Session().Events() {
		if event.Type == eventType {
			out = append(out, event)
		}
	}
	return out
}

func dataJSON(t *testing.T, event session.SessionEvent) string {
	t.Helper()
	encoded, err := json.Marshal(event.ToObject())
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(encoded, &envelope); err != nil {
		t.Fatal(err)
	}
	return string(envelope.Data)
}

func retryIDOf(t *testing.T, event session.SessionEvent) string {
	t.Helper()
	data, err := session.DecodeData[LlmRetryEventData](event)
	if err != nil {
		t.Fatal(err)
	}
	return string(data.RetryID)
}

func status(code int) *int { return &code }

func after(ms float64) *float64 { return &ms }

func TestProjectionKeepsStateWhenRecordedRetryAppliesAgain(t *testing.T) {
	data, _ := json.Marshal(map[string]any{"provider": "mock", "policyKey": "policy", "retry": 1, "retryId": "retry-1"})
	var value any
	_ = json.Unmarshal(data, &value)
	event := session.SessionEvent{Type: EventRetry, Data: value}
	state := applyRetryState(LlmRetryState{}, event)
	if next := applyRetryState(state, event); reflect.ValueOf(next).Pointer() != reflect.ValueOf(state).Pointer() {
		t.Fatal("re-applied retry produced a new state")
	}
	if reset := applyRetryState(state, session.SessionEvent{Type: session.EventStepStart}); len(reset) != 0 {
		t.Fatal(reset)
	}
}

func TestRecordsScheduledDelayBeforeRetrying(t *testing.T) {
	e := harness(t, func() float64 { return 0.5 }, nil)
	done := e.async(t, context.Background(), llm.LlmFailure{Message: "busy", Code: "RATE_LIMIT", Status: status(429)},
		policy(t, normalConfig(2, []any{"SERVER", "RATE_LIMIT"}, nil)))
	retries := e.events(EventRetry)
	if len(retries) != 1 {
		t.Fatal(retries)
	}
	want := `{"retryId":"` + retryIDOf(t, retries[0]) + `","turn":1,"step":1,"provider":"mock","mode":"normal","policyKey":"[\"normal\",2,[\"RATE_LIMIT\",\"SERVER\"],500,10000,0]","retry":1,"maxRetries":2,"delayMs":500,"failure":{"message":"busy","code":"RATE_LIMIT","status":429}}`
	if got := dataJSON(t, retries[0]); got != want {
		t.Fatalf("%s\nwant %s", got, want)
	}
	if retryIDOf(t, retries[0]) == "" || len(e.events(EventRetryStarted)) != 0 || e.timers.waits[0] != 500*time.Millisecond {
		t.Fatal("retry started before its delay")
	}
	e.timers.fire()
	result := <-done
	if result.err != nil || result.delegated || result.action == nil || result.action.Kind != agent.RequestErrorRetry {
		t.Fatalf("%+v", result)
	}
	started := e.events(EventRetryStarted)
	if len(started) != 1 || dataJSON(t, started[0]) != `{"retryId":"`+retryIDOf(t, retries[0])+`","turn":1,"step":1,"retry":1}` {
		t.Fatal(started)
	}
	messages, err := e.agent.Session().DeriveMessages()
	if err != nil || len(messages) != 0 {
		t.Fatalf("retry events entered the model surface: %v %v", messages, err)
	}
}

func TestBoundedExponentialJitterStopsAfterBudget(t *testing.T) {
	e := harness(t, func() float64 { return 1 }, nil)
	retryPolicy := policy(t, normalConfig(2, nil, map[string]any{"jitterRatio": 0.5}))
	failure := llm.LlmFailure{Message: "server", Code: "SERVER"}
	for range 2 {
		done := e.async(t, context.Background(), failure, retryPolicy)
		e.timers.fire()
		if result := <-done; result.action == nil {
			t.Fatalf("%+v", result)
		}
	}
	if result := e.requestError(context.Background(), 1, 1, "mock", failure, retryPolicy); !result.delegated || result.action != nil {
		t.Fatalf("budget exhausted but %+v", result)
	}
	retries := e.events(EventRetry)
	if len(retries) != 2 || retryIDOf(t, retries[0]) != retryIDOf(t, retries[1]) {
		t.Fatal(retries)
	}
	if !reflect.DeepEqual(e.timers.waits, []time.Duration{750 * time.Millisecond, 1500 * time.Millisecond}) {
		t.Fatal(e.timers.waits)
	}
	// A new step starts a fresh budget and a fresh retry chain.
	if _, err := e.agent.Session().Append(session.EventStepStart, session.StepData{Turn: 1, Step: 2}, nil); err != nil {
		t.Fatal(err)
	}
	done := e.async(t, context.Background(), failure, retryPolicy)
	e.timers.fire()
	<-done
	retries = e.events(EventRetry)
	if len(retries) != 3 || retryIDOf(t, retries[2]) == retryIDOf(t, retries[0]) || !strings.Contains(dataJSON(t, retries[2]), `"retry":1,`) {
		t.Fatal(retries)
	}
}

func TestAcceptsZeroDelayLowerJitterBound(t *testing.T) {
	e := harness(t, func() float64 { return 0 }, nil)
	done := e.async(t, context.Background(), llm.LlmFailure{Message: "server", Code: "SERVER"},
		policy(t, normalConfig(1, nil, map[string]any{"jitterRatio": 1.0})))
	e.timers.fire()
	<-done
	if got := dataJSON(t, e.events(EventRetry)[0]); !strings.Contains(got, `"delayMs":0,`) {
		t.Fatal(got)
	}
}

func TestRetryAfterVerbatimAndOverCapDelegates(t *testing.T) {
	e := harness(t, func() float64 { return 0.5 }, nil)
	retryPolicy := policy(t, normalConfig(3, nil, map[string]any{"maxDelayMs": 2000.0}))
	done := e.async(t, context.Background(), llm.LlmFailure{Message: "slow", Code: "RATE_LIMIT", ProviderRetryAfterMs: after(1234)}, retryPolicy)
	e.timers.fire()
	<-done
	if e.timers.waits[0] != 1234*time.Millisecond {
		t.Fatal(e.timers.waits)
	}
	result := e.requestError(context.Background(), 1, 1, "mock", llm.LlmFailure{Message: "slow", Code: "RATE_LIMIT", ProviderRetryAfterMs: after(5000)}, retryPolicy)
	if !result.delegated || len(e.events(EventRetry)) != 1 {
		t.Fatalf("%+v", result)
	}
}

func TestAlwaysModeUsesLocalBackoffForOverCapRetryAfter(t *testing.T) {
	e := harness(t, func() float64 { return 0.5 }, nil)
	done := e.async(t, context.Background(), llm.LlmFailure{Message: "slow", Code: "RATE_LIMIT", ProviderRetryAfterMs: after(60_000)},
		policy(t, alwaysConfig(map[string]any{"maxDelayMs": 2000.0})))
	e.timers.fire()
	result := <-done
	if result.action == nil || e.timers.waits[0] != 500*time.Millisecond {
		t.Fatalf("%+v %v", result, e.timers.waits)
	}
	if got := dataJSON(t, e.events(EventRetry)[0]); strings.Contains(got, "maxRetries") || !strings.Contains(got, `"mode":"always","policyKey":"[\"always\",500,2000,0]","retry":1,"delayMs":500,`) {
		t.Fatal(got)
	}
}

func TestDelegatesNonTransientFailuresAndMissingPolicy(t *testing.T) {
	e := harness(t, nil, nil)
	if result := e.requestError(context.Background(), 1, 1, "mock", llm.LlmFailure{Message: "nope", Code: "AUTH"}, policy(t, normalConfig(2, nil, nil))); !result.delegated {
		t.Fatalf("%+v", result)
	}
	if result := e.requestError(context.Background(), 1, 1, "mock", llm.LlmFailure{Message: "server", Code: "SERVER"}, nil); !result.delegated {
		t.Fatalf("%+v", result)
	}
	if len(e.events(EventRetry)) != 0 || e.timers.count() != 0 {
		t.Fatal("scheduled a retry")
	}
}

func TestSelectsBudgetByFailedRequestProvider(t *testing.T) {
	e := harness(t, nil, nil)
	retryPolicy := policy(t, normalConfig(1, nil, nil))
	failure := llm.LlmFailure{Message: "server", Code: "SERVER"}
	done := e.async(t, context.Background(), failure, retryPolicy)
	e.timers.fire()
	<-done
	other := make(chan outcome, 1)
	go func() { other <- e.requestError(context.Background(), 1, 1, "other", failure, retryPolicy) }()
	<-e.timers.started
	e.timers.fire()
	if result := <-other; result.action == nil {
		t.Fatalf("%+v", result)
	}
	if result := e.requestError(context.Background(), 1, 1, "mock", failure, retryPolicy); !result.delegated {
		t.Fatalf("%+v", result)
	}
	retries := e.events(EventRetry)
	if len(retries) != 2 || !strings.Contains(dataJSON(t, retries[1]), `"provider":"other"`) {
		t.Fatal(retries)
	}
}

func TestDownstreamRecoveryRunsBeforeAlwaysFallback(t *testing.T) {
	var downstream func() (*agent.RequestErrorAction, error)
	e := harness(t, nil, nil)
	// Registered after llm-retry, so it runs downstream of it.
	if _, err := agent.OnRequestError(e.ctx, func(_ context.Context, _ agent.RequestErrorPayload, next func() (*agent.RequestErrorAction, error)) (*agent.RequestErrorAction, error) {
		if downstream != nil {
			return downstream()
		}
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	always := policy(t, alwaysConfig(nil))
	failure := llm.LlmFailure{Message: "server", Code: "SERVER"}
	downstream = func() (*agent.RequestErrorAction, error) {
		return &agent.RequestErrorAction{Kind: agent.RequestErrorRetry}, nil
	}
	if result := e.requestError(context.Background(), 1, 1, "mock", failure, always); result.action == nil || len(e.events(EventRetry)) != 0 {
		t.Fatalf("%+v", result)
	}
	downstream = func() (*agent.RequestErrorAction, error) { return nil, errors.New("specialized recovery failed") }
	done := e.async(t, context.Background(), failure, always)
	e.timers.fire()
	if result := <-done; result.action == nil {
		t.Fatalf("%+v", result)
	}
	if warnings := e.logs.list(); len(warnings) != 1 || !strings.Contains(warnings[0], `llm-retry: provider "mock" always policy ignored a downstream recovery failure: specialized recovery failed`) {
		t.Fatal(warnings)
	}
}

func TestDisposalAbortsAndDrainsBackoff(t *testing.T) {
	e := harness(t, nil, nil)
	done := e.async(t, context.Background(), llm.LlmFailure{Message: "server", Code: "SERVER"}, policy(t, normalConfig(2, nil, nil)))
	if err := e.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-done:
		if result.action != nil || result.delegated {
			t.Fatalf("%+v", result)
		}
	default:
		t.Fatal("disposal completed before the backoff drained")
	}
	if len(e.events(EventRetryStarted)) != 0 {
		t.Fatal("retry started after disposal")
	}
	// Recovery after disposal never schedules.
	if result := e.requestError(context.Background(), 1, 1, "mock", llm.LlmFailure{Message: "server", Code: "SERVER"}, policy(t, normalConfig(2, nil, nil))); !result.delegated {
		t.Fatalf("%+v", result)
	}
}

func TestTurnCancellationWinsDuringBackoff(t *testing.T) {
	e := harness(t, nil, nil)
	signal, cancel := context.WithCancel(context.Background())
	done := e.async(t, signal, llm.LlmFailure{Message: "server", Code: "SERVER"}, policy(t, alwaysConfig(nil)))
	cancel()
	if result := <-done; result.action != nil || result.err != nil {
		t.Fatalf("%+v", result)
	}
	if len(e.events(EventRetry)) != 1 || len(e.events(EventRetryStarted)) != 0 {
		t.Fatal("cancelled backoff started a retry")
	}
	// An already-cancelled turn schedules nothing.
	if result := e.requestError(signal, 1, 1, "mock", llm.LlmFailure{Message: "server", Code: "SERVER"}, policy(t, normalConfig(2, nil, nil))); result.action != nil || result.delegated {
		t.Fatalf("%+v", result)
	}
}

func TestRejectsExecutorConfig(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if err := Apply(ctx, map[string]any{"retryPolicy": map[string]any{"mode": "always"}}, RetryInternals{}); err == nil || !strings.Contains(err.Error(), "retryPolicy belongs under each provider") {
		t.Fatal(err)
	}
	if err := Apply(ctx, map[string]any{"retryPolciy": map[string]any{}}, RetryInternals{}); err == nil || !strings.Contains(err.Error(), `unknown key "retryPolciy"`) {
		t.Fatal(err)
	}
}
