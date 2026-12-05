// Port of DSH packages/experimental/tool-ralph/tests/tool-ralph.spec.ts: the
// `ralph` tool over a stub workflow engine and stub subagent providers.

package toolralph_test

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	toolralph "github.com/zeokeel/zeokeel/packages/experimental/tool-ralph"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
	"github.com/zeokeel/zeokeel/packages/workflow/workflow"
)

// stubRun is one stub workflow run.
type stubRun struct {
	engine  *stubEngine
	id      string
	meta    workflow.WorkflowMeta
	once    sync.Once
	settled chan struct{}
	result  workflow.WorkflowResult
}

func (r *stubRun) ID() string                      { return r.id }
func (r *stubRun) Meta() workflow.WorkflowMeta     { return r.meta }
func (r *stubRun) Result() workflow.WorkflowResult { <-r.settled; return r.result }

func (r *stubRun) settle(result workflow.WorkflowResult) {
	r.once.Do(func() {
		r.result = result
		close(r.settled)
	})
}

func (r *stubRun) Cancel(reason string) {
	r.engine.mu.Lock()
	if reason == "" {
		reason = "cancelled"
	}
	r.engine.cancels = append(r.engine.cancels, reason)
	r.engine.mu.Unlock()
	result := workflow.WorkflowResult{StopReason: workflow.StopCancelled}
	if reason != "cancelled" {
		result.Error = reason
	}
	r.settle(result)
}

func (r *stubRun) Dispose() error {
	r.engine.mu.Lock()
	r.engine.disposed++
	r.engine.mu.Unlock()
	return nil
}

// stubEngine is DSH's StubEngine.
type stubEngine struct {
	mu         sync.Mutex
	requests   []workflow.WorkflowStartRequest
	runs       []*stubRun
	cancels    []string
	disposed   int
	startError error
	onStart    func()
}

func (e *stubEngine) Start(request workflow.WorkflowStartRequest) (workflow.WorkflowRun, error) {
	e.mu.Lock()
	if e.startError != nil {
		e.mu.Unlock()
		return nil, e.startError
	}
	e.requests = append(e.requests, request)
	run := &stubRun{engine: e, id: "ralph-" + itoa(len(e.requests)), meta: request.Meta, settled: make(chan struct{})}
	e.runs = append(e.runs, run)
	onStart := e.onStart
	e.mu.Unlock()
	if onStart != nil {
		onStart()
	}
	return run, nil
}

func (e *stubEngine) requestCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.requests)
}

func (e *stubEngine) settle(result workflow.WorkflowResult) {
	e.mu.Lock()
	run := e.runs[len(e.runs)-1]
	e.mu.Unlock()
	run.settle(result)
}

func (e *stubEngine) snapshot() (cancels []string, disposed int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string{}, e.cancels...), e.disposed
}

func itoa(value int) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

type provideEngine struct{ engine *stubEngine }

func (provideEngine) Name() string { return "tool-ralph-test-engine" }
func (p provideEngine) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := workflow.Provide(ctx, p.engine)
	return err
}

// stubProvider is DSH's StubProvider (named `fresh`).
type stubProvider struct {
	outputSchema bool
	inherits     bool
}

func (*stubProvider) Name() string { return "fresh" }
func (p *stubProvider) Capabilities() subagent.Capabilities {
	return subagent.Capabilities{AgentOptions: true, OutputSchema: p.outputSchema, DepthLimit: true}
}
func (p *stubProvider) InheritsParentContext() bool { return p.inherits }
func (*stubProvider) Start(subagent.ResolvedStartRequest) (*subagent.Run, error) {
	return nil, errors.New("StubProvider.start must not be reached behind StubEngine")
}

type setupOptions struct {
	config   map[string]any
	provider *stubProvider
	noneProv bool
}

type harness struct {
	ctx    cordis.Context
	engine *stubEngine
	parent agent.Agent
	fiber  *cordis.Fiber
}

func setup(t *testing.T, options setupOptions) *harness {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(ctx, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	mountPlugin(t, ctx, &subagent.Plugin{}, nil)
	if !options.noneProv {
		provider := options.provider
		if provider == nil {
			provider = &stubProvider{outputSchema: true}
		}
		subs, _ := cordis.Get(ctx, subagent.Key)
		if _, err := subs.RegisterProvider(provider); err != nil {
			t.Fatal(err)
		}
	}
	engine := &stubEngine{}
	mountPlugin(t, ctx, provideEngine{engine}, nil)
	loop, err := agentlooptestkit.MountHarness(ctx)
	if err != nil {
		t.Fatal(err)
	}
	config := map[string]any{"subagentProvider": "fresh"}
	for key, value := range options.config {
		config[key] = value
	}
	fiber := mountPlugin(t, ctx, &toolralph.Plugin{}, config)
	parent, err := loop.Create("caller", &agent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &harness{ctx: ctx, engine: engine, parent: parent, fiber: fiber}
}

func mountPlugin(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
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

// execute runs one `ralph` call; withAgent false omits the calling agent.
func (h *harness) execute(t *testing.T, arguments string, withAgent bool, signal context.Context) tools.ToolExecutionResult {
	t.Helper()
	if signal == nil {
		signal = context.Background()
	}
	input := tools.ToolExecutionInput{CallID: "ralph-call", Name: "ralph", Arguments: json.RawMessage(arguments), Signal: signal}
	if withAgent {
		input.Agent = h.parent
	}
	result, err := tooltestkit.ExecuteToolFixture(h.ctx, input)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	return result
}

// start runs one call in the background.
func (h *harness) start(t *testing.T, arguments string, signal context.Context) <-chan tools.ToolExecutionResult {
	done := make(chan tools.ToolExecutionResult, 1)
	go func() { done <- h.execute(t, arguments, true, signal) }()
	return done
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

// decode parses one JSON literal into plain JSON values.
func decode(t *testing.T, literal string) any {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(literal), &value); err != nil {
		t.Fatalf("decode %s: %v", literal, err)
	}
	return value
}

// settleCompleted waits for the start, settles it completed, and returns the result.
func (h *harness) settleCompleted(t *testing.T, pending <-chan tools.ToolExecutionResult, count int, value any, agentsStarted int) tools.ToolExecutionResult {
	t.Helper()
	waitFor(t, func() bool { return h.engine.requestCount() >= count })
	h.engine.settle(workflow.WorkflowResult{Value: value, StopReason: workflow.StopCompleted, AgentsStarted: agentsStarted})
	return <-pending
}

func text(result tools.ToolExecutionResult) string {
	if len(result.Content) == 0 {
		return ""
	}
	return result.Content[0].Text
}

func info(result tools.ToolExecutionResult) tools.ToolErrorInfo {
	if result.Error == nil || result.Error.Info == nil {
		return tools.ToolErrorInfo{}
	}
	return *result.Error.Info
}

const (
	continueReport = `{"status":"continue","summary":"Implemented the first slice.","evidence":["Focused tests pass."],"nextSteps":["Implement the second slice."],"blocker":""}`
	completeReport = `{"status":"complete","summary":"The objective is complete.","evidence":["All required gates pass."],"nextSteps":[],"blocker":""}`
	blockedReport  = `{"status":"blocked","summary":"No local work can progress.","evidence":["The required remote service is unavailable."],"nextSteps":["Retry after service recovery."],"blocker":"The required remote service is unavailable."}`
)

// withField returns report with one field replaced by a JSON literal.
func withField(t *testing.T, report, field, literal string) string {
	t.Helper()
	var value map[string]json.RawMessage
	if err := json.Unmarshal([]byte(report), &value); err != nil {
		t.Fatal(err)
	}
	value[field] = json.RawMessage(literal)
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func ralphError(code string) tools.ToolErrorInfo {
	return tools.ToolErrorInfo{Name: "RalphError", Code: code}
}

func TestStartsTheFixedWorkflowThroughTheConfiguredFreshProviderAndRendersCompletion(t *testing.T) {
	h := setup(t, setupOptions{config: map[string]any{"maxRounds": 9, "maxHandoffChars": 9000}})
	pending := h.start(t, `{"objective":"  Finish the migration.  ","maxRounds":4}`, nil)
	waitFor(t, func() bool { return h.engine.requestCount() == 1 })
	request := h.engine.requests[0]
	args, _ := request.Args.(map[string]any)
	if request.Meta.Name != "ralph-loop" || args["objective"] != "Finish the migration." || args["maxRounds"] != 4 ||
		args["maxHandoffChars"] != 9000 || request.SubagentProvider != "fresh" || request.MaxTotalAgents == nil ||
		*request.MaxTotalAgents != 4 || request.Parent != h.parent {
		t.Fatalf("request = %+v args = %v", request, args)
	}
	if !strings.Contains(request.Script, "status: 'budget-limited'") {
		t.Fatal("the fixed script is missing")
	}
	result := h.settleCompleted(t, pending, 1, decode(t, `{"status":"complete","roundsStarted":1,"report":`+completeReport+`}`), 1)
	if result.IsError {
		t.Fatalf("expected Ralph success: %s", text(result))
	}
	var value map[string]any
	if err := json.Unmarshal(result.Value, &value); err != nil {
		t.Fatal(err)
	}
	want := decode(t, `{"runId":"ralph-1","agentsStarted":1,"result":{"status":"complete","roundsStarted":1,"report":`+completeReport+`}}`)
	if got, _ := json.Marshal(value); string(got) != mustJSON(want) {
		t.Fatalf("value = %s", got)
	}
	if !strings.Contains(text(result), "Ralph worker reported completion after 1 round.") ||
		!strings.Contains(text(result), "All required gates pass.") {
		t.Fatalf("text = %s", text(result))
	}
	if _, disposed := h.engine.snapshot(); disposed != 1 {
		t.Fatalf("disposed = %d", disposed)
	}
}

func mustJSON(value any) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func TestRendersBlockedAndBudgetLimitedTerminalOutcomesAsBoundedSuccessfulResults(t *testing.T) {
	h := setup(t, setupOptions{config: map[string]any{"maxRounds": 2}})
	blocked := h.settleCompleted(t, h.start(t, `{"objective":"Ship it."}`, nil), 1,
		decode(t, `{"status":"blocked","roundsStarted":2,"report":`+blockedReport+`}`), 2)
	if !strings.Contains(text(blocked), "Ralph worker reported a blocker after 2 rounds.") {
		t.Fatalf("blocked = %s", text(blocked))
	}
	limited := h.settleCompleted(t, h.start(t, `{"objective":"Ship it."}`, nil), 2,
		decode(t, `{"status":"budget-limited","roundsStarted":2,"report":`+continueReport+`}`), 2)
	if !strings.Contains(text(limited), "Ralph reached its 2 rounds limit; the worker reported work remaining.") {
		t.Fatalf("limited = %s", text(limited))
	}
}

func TestBoundsTheCompleteParentResultAndLabelsWorkerReportedCompletion(t *testing.T) {
	h := setup(t, setupOptions{config: map[string]any{"maxResultChars": 160}})
	report := withField(t, completeReport, "evidence", `["`+strings.Repeat("x", 500)+`"]`)
	result := h.settleCompleted(t, h.start(t, `{"objective":"Ship it."}`, nil), 1,
		decode(t, `{"status":"complete","roundsStarted":1,"report":`+report+`}`), 1)
	output := text(result)
	if len([]rune(output)) != 160 || !strings.Contains(output, "Ralph worker reported completion after 1 round.") ||
		!regexp.MustCompile(`… \[truncated\]$`).MatchString(output) {
		t.Fatalf("text = %q", output)
	}
}

func TestHonorsAResultLimitShorterThanTheTruncationMarker(t *testing.T) {
	h := setup(t, setupOptions{config: map[string]any{"maxResultChars": 5}})
	result := h.settleCompleted(t, h.start(t, `{"objective":"Ship it."}`, nil), 1,
		decode(t, `{"status":"complete","roundsStarted":1,"report":`+completeReport+`}`), 1)
	if text(result) != "\n… [t" {
		t.Fatalf("text = %q", text(result))
	}
}

func TestReportsAnOrdinaryChildFailureWithTheFailedRoundAndLastDurableHandoff(t *testing.T) {
	h := setup(t, setupOptions{config: map[string]any{"maxRounds": 2}})
	first := h.settleCompleted(t, h.start(t, `{"objective":"Ship it.","maxRounds":2}`, nil), 1,
		decode(t, `{"status":"round-failed","roundsStarted":1,"lastReport":null}`), 1)
	if !first.IsError || !strings.Contains(text(first), "Ralph round 1 child failed") ||
		!strings.Contains(text(first), "No previous handoff was available.") || info(first) != ralphError("RALPH_ROUND_FAILED") {
		t.Fatalf("first = %s %+v", text(first), info(first))
	}
	later := h.settleCompleted(t, h.start(t, `{"objective":"Ship it.","maxRounds":2}`, nil), 2,
		decode(t, `{"status":"round-failed","roundsStarted":2,"lastReport":`+continueReport+`}`), 1)
	if !later.IsError || !strings.Contains(text(later), "Ralph round 2 child failed") ||
		!strings.Contains(text(later), "Implemented the first slice.") {
		t.Fatalf("later = %s", text(later))
	}
}

func TestMapsWorkflowErrorAndCancellationReasonsToToolErrorsAndAlwaysDisposes(t *testing.T) {
	h := setup(t, setupOptions{})
	settle := func(count int, result workflow.WorkflowResult) tools.ToolExecutionResult {
		pending := h.start(t, `{"objective":"Work."}`, nil)
		waitFor(t, func() bool { return h.engine.requestCount() == count })
		h.engine.settle(result)
		return <-pending
	}
	failed := settle(1, workflow.WorkflowResult{StopReason: workflow.StopError, Error: "child report malformed", AgentsStarted: 1})
	if !strings.Contains(text(failed), "Ralph workflow failed: child report malformed") || info(failed) != ralphError("RALPH_WORKFLOW_FAILED") {
		t.Fatalf("failed = %s %+v", text(failed), info(failed))
	}
	unknown := settle(2, workflow.WorkflowResult{StopReason: workflow.StopError})
	if !strings.Contains(text(unknown), "unknown error") {
		t.Fatalf("unknown = %s", text(unknown))
	}
	cancelled := settle(3, workflow.WorkflowResult{StopReason: workflow.StopCancelled, Error: "user stopped"})
	if !strings.Contains(text(cancelled), "cancelled (user stopped)") || info(cancelled) != ralphError("RALPH_WORKFLOW_FAILED") {
		t.Fatalf("cancelled = %s %+v", text(cancelled), info(cancelled))
	}
	bare := settle(4, workflow.WorkflowResult{StopReason: workflow.StopCancelled})
	if !strings.HasSuffix(text(bare), "cancelled") {
		t.Fatalf("bare = %s", text(bare))
	}
	if _, disposed := h.engine.snapshot(); disposed != 4 {
		t.Fatalf("disposed = %d", disposed)
	}
}

func TestBridgesMidFlightCancellationAndSkipsDispatchForAnAlreadyAbortedParentSignal(t *testing.T) {
	h := setup(t, setupOptions{})
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	pending := h.start(t, `{"objective":"Work."}`, signal)
	waitFor(t, func() bool { return h.engine.requestCount() == 1 })
	cancel()
	aborted := <-pending
	if !aborted.IsError || info(aborted) != (tools.ToolErrorInfo{Name: "AbortError", Code: "ABORTED"}) ||
		!strings.Contains(text(aborted), "Ralph workflow was cancelled (parent step aborted)") {
		t.Fatalf("aborted = %s %+v", text(aborted), info(aborted))
	}
	already, abort := context.WithCancel(context.Background())
	abort()
	skipped := h.execute(t, `{"objective":"Work."}`, true, already)
	if info(skipped).Code != tools.ToolAbortedBeforeDispatch || h.engine.requestCount() != 1 {
		t.Fatalf("skipped = %+v", info(skipped))
	}
	cancels, disposed := h.engine.snapshot()
	if len(cancels) != 1 || cancels[0] != "parent step aborted" || disposed != 1 {
		t.Fatalf("cancels = %v disposed = %d", cancels, disposed)
	}
}

func TestBridgesCancellationThatArrivesWhileTheWorkflowIsStarting(t *testing.T) {
	h := setup(t, setupOptions{})
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.engine.onStart = cancel
	result := h.execute(t, `{"objective":"Work."}`, true, signal)
	if !result.IsError {
		t.Fatal("expected an error")
	}
	if request := h.engine.requests[0]; request.Signal == nil || request.Signal.Err() == nil {
		t.Fatal("the request did not carry the caller signal")
	}
	cancels, disposed := h.engine.snapshot()
	if len(cancels) != 1 || cancels[0] != "parent step aborted" || disposed != 1 {
		t.Fatalf("cancels = %v disposed = %d", cancels, disposed)
	}
}

func TestRejectsAbsentAuthorityEmptyObjectivesBadRoundCapsAndSchemaInvalidCallsBeforeStart(t *testing.T) {
	h := setup(t, setupOptions{config: map[string]any{"maxRounds": 3}})
	if got := info(h.execute(t, `{"objective":"Work."}`, false, nil)); got != (tools.ToolErrorInfo{Name: "ToolContextUnavailableError", Code: "TOOL_CONTEXT_UNAVAILABLE"}) {
		t.Fatalf("no agent = %+v", got)
	}
	argsError := tools.ToolErrorInfo{Name: "ToolArgsError", Code: "INVALID_ARGS"}
	if got := info(h.execute(t, `{"objective":"   "}`, true, nil)); got != argsError {
		t.Fatalf("empty objective = %+v", got)
	}
	for _, maxRounds := range []string{"0", "1.5", "4"} {
		if got := info(h.execute(t, `{"objective":"Work.","maxRounds":`+maxRounds+`}`, true, nil)); got != argsError {
			t.Fatalf("maxRounds %s = %+v", maxRounds, got)
		}
	}
	if missing := h.execute(t, `{}`, true, nil); info(missing).Code != "INVALID_ARGS" {
		t.Fatalf("missing = %+v", info(missing))
	}
	if h.engine.requestCount() != 0 {
		t.Fatal("an invalid call reached the engine")
	}
}

func TestRejectsMissingUnstructuredAndParentContextInheritingProviderRoutes(t *testing.T) {
	missing := setup(t, setupOptions{noneProv: true})
	result := missing.execute(t, `{"objective":"Work."}`, true, nil)
	if !strings.Contains(text(result), "is not registered") || info(result) != ralphError("RALPH_PROVIDER_UNAVAILABLE") || missing.engine.requestCount() != 0 {
		t.Fatalf("missing = %s %+v", text(result), info(result))
	}
	unstructured := setup(t, setupOptions{provider: &stubProvider{}})
	result = unstructured.execute(t, `{"objective":"Work."}`, true, nil)
	if !strings.Contains(text(result), "does not support structured output") || info(result) != ralphError("RALPH_PROVIDER_UNSUPPORTED") {
		t.Fatalf("unstructured = %s %+v", text(result), info(result))
	}
	inherited := setup(t, setupOptions{provider: &stubProvider{outputSchema: true, inherits: true}})
	result = inherited.execute(t, `{"objective":"Work."}`, true, nil)
	if !strings.Contains(text(result), "inherits parent context") || info(result) != ralphError("RALPH_PROVIDER_UNSUPPORTED") {
		t.Fatalf("inherited = %s %+v", text(result), info(result))
	}
}

func TestRejectsInvalidDirectApplyConfigBeforeTouchingInjectedServices(t *testing.T) {
	blank, zero, fraction := " ", 0.0, 1.5
	for _, c := range []struct {
		config toolralph.Config
		want   string
	}{
		{toolralph.Config{SubagentProvider: &blank}, "non-empty normalized"},
		{toolralph.Config{MaxRounds: &zero}, "positive safe integer"},
		{toolralph.Config{MaxHandoffChars: &fraction}, "positive safe integer"},
		{toolralph.Config{MaxResultChars: &zero}, "positive safe integer"},
	} {
		root := cordis.Root()
		err := toolralph.Apply(root, c.config)
		_ = root.DisposeAll()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("apply(%+v) = %v", c.config, err)
		}
	}
}

func TestTurnsMalformedFixedWorkflowTerminalValuesAndReportsIntoErrors(t *testing.T) {
	type testCase struct {
		value   string
		message string
		config  map[string]any
	}
	cases := []testCase{
		{`null`, "malformed terminal result", nil},
		{`{"status":"complete","roundsStarted":0,"report":` + completeReport + `}`, "malformed terminal result", nil},
		{`{"status":"complete","roundsStarted":3,"report":` + completeReport + `}`, "malformed terminal result", map[string]any{"maxRounds": 2}},
		{`{"status":"mystery","roundsStarted":1,"report":` + completeReport + `}`, "unknown terminal status", nil},
		{`{"status":"budget-limited","roundsStarted":1,"report":` + continueReport + `}`, "before the round limit", map[string]any{"maxRounds": 2}},
		{`{"status":"complete","roundsStarted":1,"report":null}`, "malformed round report", nil},
		{`{"status":"complete","roundsStarted":1,"report":` + completeReport + `,"extra":true}`, "malformed terminal result", nil},
		{`{"status":"blocked","roundsStarted":1,"report":` + blockedReport + `,"extra":true}`, "malformed terminal result", nil},
		{`{"status":"budget-limited","roundsStarted":1,"report":` + continueReport + `,"extra":true}`, "malformed terminal result", map[string]any{"maxRounds": 1}},
		{`{"status":"complete","roundsStarted":1,"report":` + withField(t, completeReport, "status", `"continue"`) + `}`, "malformed round report", nil},
		{`{"status":"budget-limited","roundsStarted":1,"report":` + withField(t, continueReport, "nextSteps", `[]`) + `}`, "invalid continuing report", map[string]any{"maxRounds": 1}},
		{`{"status":"complete","roundsStarted":1,"report":` + withField(t, completeReport, "evidence", `[]`) + `}`, "invalid completion report", nil},
		{`{"status":"blocked","roundsStarted":1,"report":` + withField(t, blockedReport, "blocker", `""`) + `}`, "invalid blocked report", nil},
		{`{"status":"complete","roundsStarted":1,"report":` + withField(t, completeReport, "summary", `"`+strings.Repeat("x", 500)+`"`) + `}`, "oversized handoff", map[string]any{"maxHandoffChars": 100}},
		{`{"status":"round-failed","roundsStarted":1}`, "malformed terminal result", nil},
		{`{"status":"round-failed","roundsStarted":1,"lastReport":` + continueReport + `}`, "invalid first-round failure", nil},
		{`{"status":"round-failed","roundsStarted":2,"lastReport":null}`, "without its last handoff", map[string]any{"maxRounds": 2}},
		{`{"status":"round-failed","roundsStarted":2,"lastReport":` + withField(t, continueReport, "nextSteps", `[]`) + `}`, "invalid continuing report", map[string]any{"maxRounds": 2}},
	}
	for _, c := range cases {
		h := setup(t, setupOptions{config: c.config})
		arguments := `{"objective":"Work."}`
		if rounds, ok := c.config["maxRounds"]; ok {
			arguments = `{"objective":"Work.","maxRounds":` + mustJSON(rounds) + `}`
		}
		result := h.settleCompleted(t, h.start(t, arguments, nil), 1, decode(t, c.value), 1)
		if !result.IsError || !strings.Contains(text(result), c.message) || info(result) != ralphError("RALPH_INVALID_RESULT") {
			t.Fatalf("%s: %s %+v", c.value, text(result), info(result))
		}
	}
}

func TestSurfacesASynchronousEngineStartFailureWithoutInventingARun(t *testing.T) {
	h := setup(t, setupOptions{})
	h.engine.startError = errors.New("engine refused fixed script")
	result := h.execute(t, `{"objective":"Work."}`, true, nil)
	if !result.IsError || !strings.Contains(text(result), "engine refused fixed script") {
		t.Fatalf("result = %s", text(result))
	}
	if _, disposed := h.engine.snapshot(); disposed != 0 {
		t.Fatalf("disposed = %d", disposed)
	}
}

func TestRegistersScopedGuidanceAndPureReplaySafeGenericPresentation(t *testing.T) {
	h := setup(t, setupOptions{})
	prompt, _ := cordis.Get(h.ctx, systemprompt.Key)
	section := findSection(t, prompt)
	if section == nil || !strings.Contains(section.Text, "ONLY when the direct human explicitly asks") ||
		!strings.Contains(section.Text, "worker reports, not independent evaluation") {
		t.Fatalf("section = %+v", section)
	}
	registry, _ := cordis.Get(h.ctx, tools.Key)
	tool, _ := registry.Get("ralph", nil)
	if tool == nil || !strings.Contains(tool.Description, "worker reports completion") {
		t.Fatalf("tool = %+v", tool)
	}
	call := tool.PresentCall(json.RawMessage(`{"objective":"Finish it."}`))
	if got := mustJSON(call); got != `{"card":"generic","title":"ralph","rawInput":"Finish it."}` {
		t.Fatalf("presentCall = %s", got)
	}
	if got := mustJSON(tool.PresentResult(json.RawMessage(`{"objective":"Finish it."}`), tools.ToolResult{Content: nil})); got != `{"card":"generic"}` {
		t.Fatalf("presentResult = %s", got)
	}
	if view := tool.PresentCall(json.RawMessage(`{"nope":true}`)); view != nil {
		t.Fatalf("invalid presentCall = %v", view)
	}
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if definition, _ := registry.Get("ralph", nil); definition != nil {
		t.Fatal("the tool survived disposal")
	}
	if findSection(t, prompt) != nil {
		t.Fatal("the section survived disposal")
	}
}

func findSection(t *testing.T, prompt *systemprompt.SystemPrompt) *systemprompt.AssembledSection {
	t.Helper()
	assembly, err := prompt.Assemble(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for index := range assembly.Sections {
		if assembly.Sections[index].Name == "tool:ralph" && !assembly.Sections[index].Retire {
			return &assembly.Sections[index]
		}
	}
	return nil
}

func TestHasTheNamespacePluginExportShape(t *testing.T) {
	plugin := &toolralph.Plugin{}
	if plugin.Name() != "tool-ralph" || strings.Join(plugin.Inject(), ",") != "tools,workflowEngine,subagents,systemPrompt" {
		t.Fatalf("plugin = %s %v", plugin.Name(), plugin.Inject())
	}
}
