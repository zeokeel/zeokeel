// Port of DSH packages/llm/llm-retry/tests/retry.spec.ts — the
// loop-observable cases (the rest of the file, which drives the
// `agent/request-error` waterfall directly, lives in retry_test.go).
//
// Only the model is scripted (agent-loop-testkit.MockAdapter, DSH's
// `core/agent-loop/tests/mock-adapter.ts`); the retry plugin, the loop and the
// session log are real. The plugin's backoff clock is the test hook DSH gets
// from `vi.useFakeTimers`: retry_test.go's manual clock is not needed here
// because the loop waits on the real timer, so the cases use a 1ms policy.

package llmretry

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// partialToolFailure is DSH's `partialToolFailure(error)`: a text block and a
// tool call are delivered, then the request fails. The partial output must
// never reach a retried model context.
func partialToolFailure(err error) agentlooptestkit.ScriptEntry {
	return agentlooptestkit.ScriptEntry{
		Chunks: []llm.StreamChunk{
			llm.BlockStartChunk(0, llm.BlockText),
			llm.TextDeltaChunk(0, "discarded partial output"),
			llm.BlockEndChunk(0, llm.TextBlock("discarded partial output")),
			llm.BlockStartChunk(1, llm.BlockToolCall),
			llm.ToolCallDeltaChunk(1, "discarded-call", ptr("danger"), "{}"),
			llm.BlockEndChunk(1, llm.ToolCallBlock("discarded-call", "danger", "{}")),
		},
		Err: err,
	}
}

// ptr returns a pointer to value.
func ptr[T any](value T) *T { return &value }

// retryLoop is one loop with the retry plugin and a scripted adapter.
type retryLoop struct {
	t       *testing.T
	root    cordis.Context
	adapter *agentlooptestkit.MockAdapter
	harness *agentlooptestkit.Harness
	// fiber is the retry plugin's own fiber, so a test can unload it.
	fiber *cordis.Fiber
}

// newRetryLoop mounts the shared dependencies, the retry plugin (with a 1ms
// bounded policy on `mock` when policyConfig is non-nil), the real loop and the
// adapter.
func newRetryLoop(t *testing.T, policyConfig map[string]any, entries ...agentlooptestkit.ScriptEntry) *retryLoop {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, nil); err != nil {
		t.Fatal(err)
	}
	return mountRetryLoop(t, root, policyConfig, entries...)
}

// newRetryLoopWithInternals is newRetryLoop with the plugin's timing hooks, so
// jitter samples are deterministic without a fake clock.
func newRetryLoopWithInternals(t *testing.T, policyConfig map[string]any, internals RetryInternals, entries ...agentlooptestkit.ScriptEntry) *retryLoop {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, nil); err != nil {
		t.Fatal(err)
	}
	return mountRetryLoopWith(t, root, policyConfig, internals, entries...)
}

// newRetryLoopWithBefore mounts a listener before the retry row, the order DSH's
// `harness(..., patch)` produces for an "earlier recovery listener".
func newRetryLoopWithBefore(t *testing.T, policyConfig map[string]any, before func(cordis.Context), entries ...agentlooptestkit.ScriptEntry) *retryLoop {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, nil); err != nil {
		t.Fatal(err)
	}
	before(root)
	return mountRetryLoopWith(t, root, policyConfig, RetryInternals{}, entries...)
}

// mountRetryLoop finishes newRetryLoop on a foreign context so the caller can
// add consumers before the loop starts.
func mountRetryLoop(t *testing.T, root cordis.Context, policyConfig map[string]any, entries ...agentlooptestkit.ScriptEntry) *retryLoop {
	t.Helper()
	return mountRetryLoopWith(t, root, policyConfig, RetryInternals{}, entries...)
}

// mountRetryLoopWith mounts the retry plugin with explicit timing hooks.
func mountRetryLoopWith(t *testing.T, root cordis.Context, policyConfig map[string]any, internals RetryInternals, entries ...agentlooptestkit.ScriptEntry) *retryLoop {
	t.Helper()
	fiber, err := root.Plugin(&Plugin{Internals: internals}, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if fiber.State() != cordis.Active {
		t.Fatal(fiber.Error())
	}
	harness, err := agentlooptestkit.MountHarness(root)
	if err != nil {
		t.Fatal(err)
	}
	adapter := agentlooptestkit.NewMockAdapter(entries...)
	if policyConfig != nil {
		resolved, err := llm.ResolveRetryPolicy(policyConfig, `retry test provider "mock" retryPolicy`)
		if err != nil {
			t.Fatal(err)
		}
		adapter.RetryPolicies = map[string]*llm.ResolvedRetryPolicy{"mock": &resolved}
	}
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	return &retryLoop{t: t, root: root, adapter: adapter, harness: harness, fiber: fiber}
}

// run sends one user message and waits for idle.
func (r *retryLoop) run(id, text string) coreagent.Agent {
	r.t.Helper()
	agent, err := r.harness.Create(session.SessionID(id), &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		r.t.Fatal(err)
	}
	r.waitIdle(agent)
	return agent
}

// waitIdle blocks until the agent settles.
func (r *retryLoop) waitIdle(agent coreagent.Agent) {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := agent.WhenIdle(ctx); err != nil {
		r.t.Fatalf("agent did not become idle: %v", err)
	}
}

// events keeps the events of one type.
func events(s *session.Session, eventType string) []session.SessionEvent {
	out := []session.SessionEvent{}
	for _, event := range s.SnapshotEvents(0, -1) {
		if event.Type == eventType {
			out = append(out, event)
		}
	}
	return out
}

// TestLeavesPartialFailedChunksOnTheirStepWithoutCommitting is DSH's `leaves
// partial failed chunks on their step without committing a message or tool side
// effect`.
func TestLeavesPartialFailedChunksOnTheirStepWithoutCommitting(t *testing.T) {
	r := newRetryLoop(t, normalConfig(2, []any{"SERVER", "RATE_LIMIT", "TRANSPORT"}, map[string]any{"initialDelayMs": 1.0, "maxDelayMs": 1.0}),
		partialToolFailure(llm.NewLlmError("stream interrupted", "TRANSPORT", nil)),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("recovered")),
	)
	executions := 0
	danger, err := tooltestkit.DefineContentToolFixture(tooltestkit.ContentToolFixtureOptions[map[string]any]{
		Name: "danger", Description: "must not run for a failed provider attempt", Parameters: tools.ParameterSchemaSpec{},
		Execute: func(map[string]any, *tools.ToolExecution) ([]llm.ContentBlock, error) {
			executions++
			return []llm.ContentBlock{llm.TextBlock("unexpected")}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	service, _ := cordis.Get(r.root, tools.Key)
	if _, err := service.Register(r.root, danger); err != nil {
		t.Fatal(err)
	}

	agent := r.run("retry-partial", "go")

	log := agent.Session().SnapshotEvents(0, -1)
	retries := events(agent.Session(), EventRetry)
	if len(retries) != 1 {
		t.Fatalf("llm/retry events = %d", len(retries))
	}
	retrySeq := retries[0].Seq
	failed := []session.AssistantAttemptData{}
	for _, event := range events(agent.Session(), session.EventAssistantAttempt) {
		if event.Seq < retrySeq {
			data, err := session.DecodeData[session.AssistantAttemptData](event)
			if err != nil {
				t.Fatal(err)
			}
			failed = append(failed, data)
		}
	}
	if len(failed) != 1 {
		t.Fatalf("failed attempts = %d", len(failed))
	}
	expanded, err := llm.ExpandAssistantStream(failed[0].Stream)
	if err != nil {
		t.Fatal(err)
	}
	if len(expanded) != 7 {
		t.Fatalf("failed attempt chunks = %d", len(expanded))
	}
	assistants := []map[string]int{}
	for _, event := range events(agent.Session(), session.EventAssistantMessage) {
		data, err := session.DecodeData[session.AssistantMessageData](event)
		if err != nil {
			t.Fatal(err)
		}
		if event.SourceEventSeqs != nil {
			t.Fatalf("assistant message carries source events: %v", event.SourceEventSeqs)
		}
		assistants = append(assistants, map[string]int{"turn": data.Turn, "step": data.Step})
	}
	if len(assistants) != 1 || assistants[0]["turn"] != 1 || assistants[0]["step"] != 1 {
		t.Fatalf("assistant messages = %v", assistants)
	}
	if got := events(agent.Session(), session.EventToolCall); len(got) != 0 {
		t.Fatalf("tool/call events = %d", len(got))
	}
	if executions != 0 {
		t.Fatalf("the discarded tool call ran %d time(s)", executions)
	}
	if len(log) == 0 {
		t.Fatal("empty session log")
	}
	messages, err := agent.Session().DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	last := messages[len(messages)-1]
	if last.Role != llm.RoleAssistant || len(last.Content) != 1 || last.Content[0].Text != "recovered" {
		t.Fatalf("last derived message = %+v", last)
	}
	if last.Source.Provider != "mock" || last.Source.Model != "mock" {
		t.Fatalf("last message source = %+v", last.Source)
	}
}

// TestDrainsDelegatedRecoveryBeforeTurnCancellationReachesIdle is DSH's `drains
// delegated recovery before turn cancellation reaches idle`: idle must not be
// reported while a downstream `agent/request-error` recovery is still running.
func TestDrainsDelegatedRecoveryBeforeTurnCancellationReachesIdle(t *testing.T) {
	r := newRetryLoop(t, alwaysConfig(nil),
		agentlooptestkit.ThrowEntry(llm.NewLlmError("bad key", "AUTH", nil)),
	)
	entered := make(chan struct{})
	release := make(chan struct{})
	order := []string{}
	if _, err := coreagent.OnRequestError(r.root, func(context.Context, coreagent.RequestErrorPayload, func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
		close(entered)
		<-release
		order = append(order, "downstream")
		return &coreagent.RequestErrorAction{Kind: coreagent.RequestErrorRetry}, nil
	}); err != nil {
		t.Fatal(err)
	}
	agent, err := r.harness.Create("retry-delegated-cancel", &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("go")}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	<-entered

	if err := agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil); err != nil {
		t.Fatal(err)
	}
	blocked, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := agent.WhenIdle(blocked); err == nil {
		t.Fatal("idle was reported while delegated recovery was still running")
	}

	close(release)
	waitCtx, waitCancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer waitCancel()
	if err := agent.WhenIdle(waitCtx); err != nil {
		t.Fatalf("agent did not become idle after the recovery settled: %v", err)
	}
	order = append(order, "idle")
	if len(order) != 2 || order[0] != "downstream" || order[1] != "idle" {
		t.Fatalf("order = %v", order)
	}
	if got := len(r.adapter.Requests()); got != 1 {
		t.Fatalf("requests = %d", got)
	}
	log := agent.Session().SnapshotEvents(0, -1)
	end, err := session.DecodeData[session.TurnEndData](log[len(log)-1])
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason.Kind != "aborted" {
		t.Fatalf("turn end = %+v", end.Reason)
	}
}

// TestKeepsFailedErrorTextAndPartialOutputOutOfRetriedContext is DSH's `keeps
// failed error text and partial output out of every retried model context`.
func TestKeepsFailedErrorTextAndPartialOutputOutOfRetriedContext(t *testing.T) {
	const diagnostic = "private provider diagnostic must not enter context"
	r := newRetryLoop(t, alwaysConfig(map[string]any{"initialDelayMs": 1.0, "maxDelayMs": 1.0}),
		partialToolFailure(llm.NewLlmError(diagnostic, "AUTH", nil)),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("recovered without leaked context")),
	)
	agent := r.run("retry-always-context-isolation", "safe input")

	requests := r.adapter.Requests()
	if len(requests) != 2 {
		t.Fatalf("requests = %d", len(requests))
	}
	first, err := json.Marshal(requests[0].Messages)
	if err != nil {
		t.Fatal(err)
	}
	second, err := json.Marshal(requests[1].Messages)
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) {
		t.Fatalf("retried context changed:\n%s\n%s", first, second)
	}
	retried := string(second)
	for _, forbidden := range []string{diagnostic, "discarded partial output"} {
		if strings.Contains(retried, forbidden) {
			t.Fatalf("retried context leaked %q: %s", forbidden, retried)
		}
	}
	found := false
	for _, event := range events(agent.Session(), EventRetry) {
		data, err := session.DecodeData[LlmRetryEventData](event)
		if err != nil {
			t.Fatal(err)
		}
		if data.Failure.Message == diagnostic {
			found = true
		}
	}
	if !found {
		t.Fatal("the retry event does not record the failure message")
	}
	if got := events(agent.Session(), session.EventToolCall); len(got) != 0 {
		t.Fatalf("tool/call events = %d", len(got))
	}
	end, err := session.DecodeData[session.TurnEndData](events(agent.Session(), session.EventTurnEnd)[0])
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason.Kind != "completed" {
		t.Fatalf("turn end = %+v", end.Reason)
	}
}

// TestAppliesBoundedExponentialJitterAndStopsAfterTheConfiguredBudget is DSH's
// case of the same name: two jittered delays (450 then 1100 ms from a 500 ms
// base) and a third failure ending the turn.
func TestAppliesBoundedExponentialJitterAndStopsAfterTheConfiguredBudget(t *testing.T) {
	samples := []float64{0, 1}
	random := func() float64 {
		if len(samples) == 0 {
			return 0.5
		}
		value := samples[0]
		samples = samples[1:]
		return value
	}
	r := newRetryLoopWithInternals(t,
		normalConfig(2, nil, map[string]any{"jitterRatio": 0.1}),
		RetryInternals{Random: random},
		agentlooptestkit.ThrowEntry(llm.NewLlmError("busy one", "SERVER", nil)),
		agentlooptestkit.ThrowEntry(llm.NewLlmError("busy two", "SERVER", nil)),
		agentlooptestkit.ThrowEntry(llm.NewLlmError("busy three", "SERVER", nil)),
	)
	agent := r.run("retry-exhausted", "go")

	delays := []float64{}
	for _, event := range events(agent.Session(), EventRetry) {
		data, err := session.DecodeData[LlmRetryEventData](event)
		if err != nil {
			t.Fatal(err)
		}
		if data.MaxRetries == nil || *data.MaxRetries != 2 {
			t.Fatalf("maxRetries = %v", data.MaxRetries)
		}
		delays = append(delays, data.DelayMs)
	}
	if len(delays) != 2 || delays[0] != 450 || delays[1] != 1_100 {
		t.Fatalf("delays = %v", delays)
	}
	if got := len(r.adapter.Requests()); got != 3 {
		t.Fatalf("requests = %d", got)
	}
	end, err := session.DecodeData[session.TurnEndData](events(agent.Session(), session.EventTurnEnd)[0])
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason.Kind != "error" || end.Reason.Error == nil ||
		end.Reason.Error.Message != "busy three" || end.Reason.Error.Code != "SERVER" {
		t.Fatalf("turn end = %+v", end.Reason)
	}
}

// TestKeepsAlwaysModeUnboundedWhilePreservingJitteredBackoff is DSH's case of
// the same name: always mode never adds a budget, the delay doubles up to the
// cap, and the turn recovers.
func TestKeepsAlwaysModeUnboundedWhilePreservingJitteredBackoff(t *testing.T) {
	r := newRetryLoopWithInternals(t,
		alwaysConfig(map[string]any{"initialDelayMs": 1.0, "maxDelayMs": 4.0, "jitterRatio": 0.1}),
		RetryInternals{Random: func() float64 { return 1 }},
		agentlooptestkit.ThrowEntry(llm.NewLlmError("auth one", "AUTH", nil)),
		agentlooptestkit.ThrowEntry(llm.NewLlmError("auth two", "AUTH", nil)),
		agentlooptestkit.ThrowEntry(llm.NewLlmError("auth three", "AUTH", nil)),
		agentlooptestkit.ThrowEntry(llm.NewLlmError("auth four", "AUTH", nil)),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("eventually recovered")),
	)
	agent := r.run("retry-always-unbounded", "keep trying")

	type record struct {
		provider string
		mode     string
		retry    int
		delayMs  float64
		hasMax   bool
	}
	got := []record{}
	for _, event := range events(agent.Session(), EventRetry) {
		data, err := session.DecodeData[LlmRetryEventData](event)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, record{data.Provider, data.Mode, data.Retry, data.DelayMs, data.MaxRetries != nil})
	}
	want := []record{
		{"mock", "always", 1, 1.1, false},
		{"mock", "always", 2, 2.2, false},
		{"mock", "always", 3, 4, false},
		{"mock", "always", 4, 4, false},
	}
	if len(got) != len(want) {
		t.Fatalf("retry events = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("retry %d = %+v want %+v", i, got[i], want[i])
		}
	}
	if got := len(r.adapter.Requests()); got != 5 {
		t.Fatalf("requests = %d", got)
	}
	messages, err := agent.Session().DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	last := messages[len(messages)-1]
	if last.Role != llm.RoleAssistant || len(last.Content) != 1 || last.Content[0].Text != "eventually recovered" {
		t.Fatalf("last derived message = %+v", last)
	}
}

// TestLoaderComposition is DSH's `loader-composition.spec.ts`: the retry row
// composed by the shipping Loader (DSH loads it from `cordis.yml`; the Go port
// composes the same patch list through third_party/loader) supplies the
// provider policy and the shipping loop records the recovery.
func TestLoaderComposition(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, nil); err != nil {
		t.Fatal(err)
	}
	l, _, err := loader.Start(root, loader.Options{
		Lookup: func(name string) (registry.Factory, bool) {
			if name == PackageName {
				return func() cordis.Plugin { return &Plugin{} }, true
			}
			return nil, false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := include.ParsePatchList("cordis.yml", "- id: llm-retry\n  name: '"+PackageName+"'\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %d", len(entries))
	}
	if err := l.Mount([]loader.EntryOptions{loader.EntryOptions(entries[0])}); err != nil {
		t.Fatal(err)
	}
	entry, _ := l.Store("llm-retry")
	if entry == nil || !entry.Active() {
		t.Fatalf("row not active: %v", entry)
	}
	harness, err := agentlooptestkit.MountHarness(root)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := llm.ResolveRetryPolicy(normalConfig(1, []any{"RATE_LIMIT", "SERVER"},
		map[string]any{"initialDelayMs": 1.0, "maxDelayMs": 1.0}), `loader test provider retryPolicy`)
	if err != nil {
		t.Fatal(err)
	}
	adapter := agentlooptestkit.NewMockAdapter(
		agentlooptestkit.ThrowEntry(llm.NewLlmError("temporary outage", "SERVER", nil)),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("recovered")),
	)
	adapter.RetryPolicies = map[string]*llm.ResolvedRetryPolicy{"mock": &resolved}
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	agent, err := harness.Create("loader-retry", &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("recover")},
		llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := agent.WhenIdle(ctx); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}
	if got := len(adapter.Requests()); got != 2 {
		t.Fatalf("requests = %d", got)
	}
	if got := len(events(agent.Session(), EventRetry)); got != 1 {
		t.Fatalf("llm/retry events = %d", got)
	}
	messages, err := agent.Session().DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	last := messages[len(messages)-1]
	if last.Role != llm.RoleAssistant || len(last.Content) != 1 || last.Content[0].Text != "recovered" {
		t.Fatalf("last derived message = %+v", last)
	}
}

// waitRetry waits until the session records the given retry number.
func waitRetry(t *testing.T, agent coreagent.Agent, retry int) LlmRetryEventData {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		for _, event := range events(agent.Session(), EventRetry) {
			data, err := session.DecodeData[LlmRetryEventData](event)
			if err != nil {
				t.Fatal(err)
			}
			if data.Retry == retry {
				return data
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("retry %d never recorded", retry)
		}
		time.Sleep(time.Millisecond)
	}
}

// startPrompt creates one agent and sends the prompt without waiting.
func (r *retryLoop) startPrompt(id string) coreagent.Agent {
	r.t.Helper()
	agent, err := r.harness.Create(session.SessionID(id), &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("go")},
		llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		r.t.Fatal(err)
	}
	return agent
}

// TestLetsDownstreamSpecializedRecoveryRunBeforeAlwaysFallback is DSH's case of
// the same name: a downstream retry decision wins and this plugin records
// nothing.
func TestLetsDownstreamSpecializedRecoveryRunBeforeAlwaysFallback(t *testing.T) {
	r := newRetryLoop(t, alwaysConfig(nil),
		agentlooptestkit.ThrowEntry(llm.NewLlmError("requires specialized recovery", "AUTH", nil)),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("specialized recovery won")),
	)
	if _, err := coreagent.OnRequestError(r.root, func(context.Context, coreagent.RequestErrorPayload, func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
		return &coreagent.RequestErrorAction{Kind: coreagent.RequestErrorRetry}, nil
	}); err != nil {
		t.Fatal(err)
	}
	agent := r.run("retry-always-composition", "recover")

	if got := len(r.adapter.Requests()); got != 2 {
		t.Fatalf("requests = %d", got)
	}
	if got := len(events(agent.Session(), EventRetry)); got != 0 {
		t.Fatalf("llm/retry events = %d", got)
	}
	messages, err := agent.Session().DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	last := messages[len(messages)-1]
	if last.Role != llm.RoleAssistant || last.Content[0].Text != "specialized recovery won" {
		t.Fatalf("last derived message = %+v", last)
	}
}

// TestFallsBackToAlwaysRetryWhenDownstreamRecoveryFails is DSH's
// "falls back to always retry when downstream recovery throws".
func TestFallsBackToAlwaysRetryWhenDownstreamRecoveryFails(t *testing.T) {
	r := newRetryLoop(t, alwaysConfig(map[string]any{"initialDelayMs": 1.0, "maxDelayMs": 1.0}),
		agentlooptestkit.ThrowEntry(llm.NewLlmError("requires fallback", "AUTH", nil)),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("always recovered")),
	)
	if _, err := coreagent.OnRequestError(r.root, func(context.Context, coreagent.RequestErrorPayload, func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
		return nil, errors.New("downstream recovery failed")
	}); err != nil {
		t.Fatal(err)
	}
	agent := r.run("retry-always-downstream-error", "recover")

	if got := len(r.adapter.Requests()); got != 2 {
		t.Fatalf("requests = %d", got)
	}
	if got := len(events(agent.Session(), EventRetry)); got != 1 {
		t.Fatalf("llm/retry events = %d", got)
	}
	messages, err := agent.Session().DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	if last := messages[len(messages)-1]; last.Content[0].Text != "always recovered" {
		t.Fatalf("last derived message = %+v", last)
	}
}

// TestAbortsACapturedBackoffBeforePluginDisposalCompletes is DSH's case of the
// same name: disposing the row cancels the wait and opens no further step.
func TestAbortsACapturedBackoffBeforePluginDisposalCompletes(t *testing.T) {
	r := newRetryLoop(t, alwaysConfig(map[string]any{"initialDelayMs": 60_000.0, "maxDelayMs": 60_000.0}),
		agentlooptestkit.ThrowEntry(llm.NewLlmError("temporary", "TRANSPORT", nil)),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("must not run")),
	)
	agent := r.startPrompt("retry-hmr")
	waitRetry(t, agent, 1)
	done := make(chan error, 1)
	go func() { done <- agent.WhenIdle(context.Background()) }()
	if err := r.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := agent.WhenIdle(ctx); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}
	if got := len(r.adapter.Requests()); got != 1 {
		t.Fatalf("requests = %d", got)
	}
	if got := len(events(agent.Session(), session.EventStepStart)); got != 1 {
		t.Fatalf("step/start events = %d", got)
	}
}

// TestHandlesSynchronousCancellationWhileEnteringDelegatedRecovery is DSH's
// case of the same name: idle stays blocked until the delegated recovery
// settles, then the turn ends aborted without another request.
func TestHandlesSynchronousCancellationWhileEnteringDelegatedRecovery(t *testing.T) {
	r := newRetryLoop(t, alwaysConfig(nil),
		agentlooptestkit.ThrowEntry(llm.NewLlmError("bad key", "AUTH", nil)),
	)
	downstream := make(chan *coreagent.RequestErrorAction, 1)
	entered := make(chan struct{})
	if _, err := coreagent.OnRequestError(r.root, func(_ context.Context, payload coreagent.RequestErrorPayload, _ func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
		_ = payload.Agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
		close(entered)
		return <-downstream, nil
	}); err != nil {
		t.Fatal(err)
	}
	agent := r.startPrompt("retry-delegated-sync-cancel")
	<-entered
	blocked, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	if err := agent.WhenIdle(blocked); err == nil {
		cancel()
		t.Fatal("idle was reported before the delegated recovery settled")
	}
	cancel()
	downstream <- &coreagent.RequestErrorAction{Kind: coreagent.RequestErrorRetry}
	ctx, waitCancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer waitCancel()
	if err := agent.WhenIdle(ctx); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}
	if got := len(r.adapter.Requests()); got != 1 {
		t.Fatalf("requests = %d", got)
	}
	log := agent.Session().SnapshotEvents(0, -1)
	end, err := session.DecodeData[session.TurnEndData](log[len(log)-1])
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason.Kind != "aborted" {
		t.Fatalf("turn end = %+v", end.Reason)
	}
}

// TestCancelsBeforeRetryPolicyRunsWhenAnEarlierListenerCancels is DSH's "lets an
// earlier recovery listener cancel before %s retry policy runs" table.
func TestCancelsBeforeRetryPolicyRunsWhenAnEarlierListenerCancels(t *testing.T) {
	for _, policy := range []map[string]any{normalConfig(2, []any{"SERVER"}, nil), alwaysConfig(nil)} {
		r := newRetryLoopWithBefore(t, policy, func(ctx cordis.Context) {
			if _, err := coreagent.OnRequestError(ctx, func(_ context.Context, payload coreagent.RequestErrorPayload, next func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
				_ = payload.Agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
				return next()
			}); err != nil {
				t.Fatal(err)
			}
		},
			agentlooptestkit.ThrowEntry(llm.NewLlmError("temporary", "SERVER", nil)),
			agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("must not run")),
		)
		agent := r.run("retry-pre-cancel", "go")
		if got := len(r.adapter.Requests()); got != 1 {
			t.Fatalf("requests = %d", got)
		}
		if got := len(events(agent.Session(), EventRetry)); got != 0 {
			t.Fatalf("llm/retry events = %d", got)
		}
		log := agent.Session().SnapshotEvents(0, -1)
		end, err := session.DecodeData[session.TurnEndData](log[len(log)-1])
		if err != nil {
			t.Fatal(err)
		}
		if end.Reason.Kind != "aborted" {
			t.Fatalf("turn end = %+v", end.Reason)
		}
	}
}

// TestHandlesSynchronousCancellationFromTheRetryStatusEvent is DSH's case of the
// same name: cancelling from the `llm/retry` listener opens no further step.
func TestHandlesSynchronousCancellationFromTheRetryStatusEvent(t *testing.T) {
	r := newRetryLoop(t, alwaysConfig(nil),
		agentlooptestkit.ThrowEntry(llm.NewLlmError("temporary", "SERVER", nil)),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("must not run")),
	)
	agent, err := r.harness.Create("retry-event-cancel", &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Subscribe before the prompt so the retry event cannot precede the listener.
	disposer, err := session.OnEvent(r.root, func(target *session.Session, event session.SessionEvent) {
		if target == agent.Session() && event.Type == EventRetry {
			_ = agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer disposer.Dispose()
	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("go")},
		llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := agent.WhenIdle(ctx); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}
	if got := len(r.adapter.Requests()); got != 1 {
		t.Fatalf("requests = %d", got)
	}
	if got := len(events(agent.Session(), EventRetry)); got != 1 {
		t.Fatalf("llm/retry events = %d", got)
	}
}

// TestFailsACapturedCallbackAfterDisposal is DSH's "fails a captured callback
// after disposal without entering downstream policy": a callback the waterfall
// captured before disposal settles without reaching a later listener.
func TestFailsACapturedCallbackAfterDisposal(t *testing.T) {
	captured := make(chan func() error, 1)
	entered := make(chan struct{})
	r := newRetryLoopWithBefore(t, alwaysConfig(map[string]any{"initialDelayMs": 1.0, "maxDelayMs": 1.0}),
		func(ctx cordis.Context) {
			if _, err := coreagent.OnRequestError(ctx, func(_ context.Context, _ coreagent.RequestErrorPayload, next func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
				captured <- func() error { _, err := next(); return err }
				close(entered)
				return nil, errors.New("no decision")
			}); err != nil {
				t.Fatal(err)
			}
		},
		agentlooptestkit.ThrowEntry(llm.NewLlmError("bad key", "AUTH", nil)),
	)
	downstreamCalls := 0
	if _, err := coreagent.OnRequestError(r.root, func(_ context.Context, _ coreagent.RequestErrorPayload, next func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
		downstreamCalls++
		return next()
	}); err != nil {
		t.Fatal(err)
	}
	agent := r.startPrompt("retry-captured-disposal")
	<-entered
	invoke := <-captured
	if err := r.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if err := invoke(); err != nil {
		t.Fatalf("the captured callback failed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := agent.WhenIdle(ctx); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}
	if downstreamCalls != 0 {
		t.Fatalf("downstream calls = %d", downstreamCalls)
	}
	if got := len(r.adapter.Requests()); got != 1 {
		t.Fatalf("requests = %d", got)
	}
}

// TestDrainsDelegatedRecoveryBeforePluginDisposalCompletes is DSH's case of the
// same name: disposal waits for the downstream recovery to settle.
func TestDrainsDelegatedRecoveryBeforePluginDisposalCompletes(t *testing.T) {
	r := newRetryLoop(t, alwaysConfig(nil),
		agentlooptestkit.ThrowEntry(llm.NewLlmError("bad key", "AUTH", nil)),
	)
	release := make(chan struct{})
	entered := make(chan struct{})
	order := []string{}
	var orderMu sync.Mutex
	record := func(value string) {
		orderMu.Lock()
		order = append(order, value)
		orderMu.Unlock()
	}
	if _, err := coreagent.OnRequestError(r.root, func(context.Context, coreagent.RequestErrorPayload, func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
		close(entered)
		<-release
		record("downstream")
		return &coreagent.RequestErrorAction{Kind: coreagent.RequestErrorRetry}, nil
	}); err != nil {
		t.Fatal(err)
	}
	agent := r.startPrompt("retry-delegated-disposal")
	<-entered

	disposed := make(chan struct{})
	go func() {
		_ = r.fiber.Dispose()
		record("disposed")
		close(disposed)
	}()
	select {
	case <-disposed:
		t.Fatal("disposal completed while the delegated recovery was running")
	case <-time.After(100 * time.Millisecond):
	}

	close(release)
	select {
	case <-disposed:
	case <-time.After(20 * time.Second):
		t.Fatal("disposal did not complete")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := agent.WhenIdle(ctx); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}
	record("idle")
	orderMu.Lock()
	defer orderMu.Unlock()
	if len(order) == 0 || order[0] != "downstream" {
		t.Fatalf("order = %v", order)
	}
	found := map[string]bool{}
	for _, value := range order {
		found[value] = true
	}
	if !found["disposed"] || !found["idle"] {
		t.Fatalf("order = %v", order)
	}
	if got := len(r.adapter.Requests()); got != 1 {
		t.Fatalf("requests = %d", got)
	}
	if got := len(events(agent.Session(), EventRetry)); got != 0 {
		t.Fatalf("llm/retry events = %d", got)
	}
}
