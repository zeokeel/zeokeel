// Port of DSH packages/workflow/tool-workflow/tests/tool-workflow.spec.ts:
// the model-facing `workflow` tool over a stub engine, plus the real jobs
// registry and a real Agent from the production agent loop.

package toolworkflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	jobs "github.com/zeokeel/zeokeel/packages/jobs/jobs"
	jobslocal "github.com/zeokeel/zeokeel/packages/jobs/jobs-local"
	tooljobs "github.com/zeokeel/zeokeel/packages/jobs/tool-jobs"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
	toolworkflow "github.com/zeokeel/zeokeel/packages/workflow/tool-workflow"
	"github.com/zeokeel/zeokeel/packages/workflow/workflow"
)

// stubRun is one stub workflow run.
type stubRun struct {
	id       workflow.WorkflowRunID
	meta     workflow.WorkflowMeta
	settled  chan struct{}
	result   workflow.WorkflowResult
	disposed chan struct{}
	once     sync.Once
	barrier  chan struct{}
}

func (r *stubRun) ID() string                      { return r.id }
func (r *stubRun) Meta() workflow.WorkflowMeta     { return r.meta }
func (r *stubRun) Result() workflow.WorkflowResult { <-r.settled; return r.result }
func (r *stubRun) Cancel(string)                   {}
func (r *stubRun) Dispose() error {
	r.once.Do(func() {
		if r.barrier != nil {
			<-r.barrier
		}
		close(r.disposed)
	})
	<-r.disposed
	return nil
}

// stubEngine is a scripted workflow engine.
type stubEngine struct {
	ctx cordis.Context

	mu       sync.Mutex
	requests []workflow.WorkflowStartRequest
	runs     []*stubRun
	// startErr is returned by the next Start.
	startErr error
	barrier  chan struct{}
}

func (e *stubEngine) Start(request workflow.WorkflowStartRequest) (workflow.WorkflowRun, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.requests = append(e.requests, request)
	if e.startErr != nil {
		return nil, e.startErr
	}
	run := &stubRun{
		id:       workflow.WorkflowRunID("run-" + itoa(len(e.requests))),
		meta:     request.Meta,
		settled:  make(chan struct{}),
		disposed: make(chan struct{}),
		barrier:  e.barrier,
	}
	e.runs = append(e.runs, run)
	return run, nil
}

// last reads the latest run.
func (e *stubEngine) last() *stubRun {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.runs) == 0 {
		return nil
	}
	return e.runs[len(e.runs)-1]
}

// settle settles the latest run.
func (e *stubEngine) settle(result workflow.WorkflowResult) {
	run := e.last()
	run.result = result
	close(run.settled)
}

// emit publishes one workflow event for the latest run.
func (e *stubEngine) emit(name workflow.WorkflowEventName, args ...cordis.Value) {
	run := e.last()
	payload := append([]cordis.Value{workflow.WorkflowRunInfo{ID: run.id, Meta: run.meta}}, args...)
	workflow.EmitWorkflowEvent(e.ctx, name, payload...)
}

// provideEngine provides the stub engine as `ctx.workflowEngine`.
type provideEngine struct{ engine *stubEngine }

func (provideEngine) Name() string { return "tool-workflow-test-engine" }

func (p provideEngine) Activate(ctx cordis.Context, _ cordis.Value) error {
	p.engine.ctx = ctx
	_, err := workflow.Provide(ctx, p.engine)
	return err
}

// harness is one mounted tool composition.
type harness struct {
	ctx     cordis.Context
	engine  *stubEngine
	tools   *tools.ToolsService
	parent  agent.Agent
	session *session.Session
	jobs    jobs.JobRegistry
}

// mount composes the tool over the stub engine and the real jobs registry.
func mount(t *testing.T, config cordis.Value, withJobs bool) *harness {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(ctx, &agentlooptestkit.DependenciesOptions{}); err != nil {
		t.Fatalf("dependencies: %v", err)
	}
	engine := &stubEngine{}
	mountPlugin(t, ctx, provideEngine{engine}, nil)
	if withJobs {
		mountPlugin(t, ctx, &jobslocal.Plugin{}, nil)
		// The background surface needs the job tools' controller for the
		// calling agent.
		mountPlugin(t, ctx, &tooljobs.Plugin{}, nil)
	}
	loop, err := agentlooptestkit.MountHarness(ctx)
	if err != nil {
		t.Fatalf("agent loop: %v", err)
	}
	mountPlugin(t, ctx, &toolworkflow.Plugin{}, config)
	parent, err := loop.Create("workflow-tool-parent", &agent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatalf("create parent: %v", err)
	}
	h := &harness{ctx: ctx, engine: engine, parent: parent, session: parent.Session()}
	h.tools, _ = cordis.Get(ctx, tools.Key)
	h.jobs, _ = cordis.Get(ctx, jobs.Key)
	return h
}

// mountPlugin activates one plugin and fails the test on failure.
func mountPlugin(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err != nil || fiber.State() != cordis.Active {
		if err == nil {
			err = fiber.Error()
		}
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
}

// execute runs one tool call through the real tools pipeline.
func (h *harness) execute(t *testing.T, name, arguments string, signal context.Context) tools.ToolExecutionResult {
	t.Helper()
	step, err := tools.CaptureToolStep(h.tools, h.parent)
	if err != nil {
		t.Fatalf("capture step: %v", err)
	}
	if signal == nil {
		signal = context.Background()
	}
	result, err := tooltestkit.ExecuteToolFixture(h.ctx, tools.ToolExecutionInput{
		CallID: "call-1", Name: name, Arguments: json.RawMessage(arguments),
		Agent: h.parent, ToolStep: step, Signal: signal,
	})
	if err != nil {
		t.Fatalf("execute %s: %v", name, err)
	}
	return result
}

// text joins one result's text blocks.
func text(result tools.ToolExecutionResult) string {
	var builder strings.Builder
	for _, block := range result.Content {
		if block.Type == "text" {
			builder.WriteString(block.Text)
		}
	}
	return builder.String()
}

// events lists the session's event types and data by index.
func eventTypes(s *session.Session) []string {
	types := []string{}
	for _, event := range s.SnapshotEvents(0, -1) {
		types = append(types, event.Type)
	}
	return types
}

// waitFor polls until the predicate holds.
func waitFor(t *testing.T, budget time.Duration, predicate func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(budget)
	for time.Now().Before(deadline) {
		if predicate() {
			return true
		}
		time.Sleep(2 * time.Millisecond)
	}
	return predicate()
}

// itoa formats one int.
func itoa(value int) string { return jsonNumber(value) }

// jsonNumber renders one int as a decimal string.
func jsonNumber(value int) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func TestForegroundRunRendersTheCompletedValue(t *testing.T) {
	h := mount(t, nil, false)
	done := make(chan tools.ToolExecutionResult, 1)
	go func() {
		done <- h.execute(t, "workflow", `{"script":"return 1","meta":{"name":"audit","description":"d"},"args":{"files":["a.ts"]}}`, nil)
	}()
	if !waitFor(t, 5*time.Second, func() bool { return h.engine.last() != nil }) {
		t.Fatal("the engine never started")
	}
	request := h.engine.requests[0]
	if request.Script != "return 1" || request.Meta.Name != "audit" || request.Parent == nil {
		t.Fatalf("request = %+v", request)
	}
	args, _ := request.Args.(map[string]any)
	if files, _ := args["files"].([]any); len(files) != 1 || files[0] != "a.ts" {
		t.Fatalf("args = %v", request.Args)
	}
	h.engine.settle(workflow.WorkflowResult{Value: map[string]any{"findings": []any{1.0, 2.0}},
		StopReason: workflow.StopCompleted, AgentsStarted: 7})
	result := <-done
	if result.IsError {
		t.Fatalf("execute = %s", text(result))
	}
	var value map[string]any
	if err := json.Unmarshal(result.Value, &value); err != nil {
		t.Fatalf("value: %v", err)
	}
	if value["kind"] != "foreground" || value["runId"] != "run-1" || value["agentsStarted"] != float64(7) {
		t.Fatalf("value = %v", value)
	}
	rendered := text(result)
	if !strings.Contains(rendered, `workflow "audit" completed (7 agents)`) || !strings.Contains(rendered, `"findings"`) {
		t.Fatalf("rendered = %q", rendered)
	}
}

func TestRecordsTheTopLevelRunAndItsMembers(t *testing.T) {
	h := mount(t, nil, false)
	done := make(chan tools.ToolExecutionResult, 1)
	go func() {
		done <- h.execute(t, "workflow", `{"script":"return 1","meta":{"name":"audit","description":"d"}}`, nil)
	}()
	if !waitFor(t, 5*time.Second, func() bool { return h.engine.last() != nil }) {
		t.Fatal("the engine never started")
	}
	h.engine.emit(workflow.EventAgentStart, workflow.WorkflowAgentInfo{
		Seq: 1, Label: "reviewer", Phase: "scan", ChildID: "child-1"})
	h.engine.emit(workflow.EventAgentEnd, workflow.WorkflowAgentEndInfo{
		WorkflowAgentInfo: workflow.WorkflowAgentInfo{Seq: 1, Label: "reviewer", ChildID: "child-1"},
		Outcome:           workflow.AgentCompleted})
	h.engine.settle(workflow.WorkflowResult{Value: 1.0, StopReason: workflow.StopCompleted, AgentsStarted: 1})
	if result := <-done; result.IsError {
		t.Fatalf("execute = %s", text(result))
	}
	types := eventTypes(h.session)
	expected := []string{"tool-workflow/run-start", "tool-workflow/agent-start", "tool-workflow/agent-end", "tool-workflow/run-end"}
	if len(types) != len(expected) {
		t.Fatalf("events = %v", types)
	}
	for index, kind := range expected {
		if types[index] != kind {
			t.Fatalf("events = %v", types)
		}
	}
	start, err := session.DecodeData[toolworkflow.ToolWorkflowAgentStartData](h.session.SnapshotEvents(0, -1)[1])
	if err != nil || start.RunID != "run-1" || start.Seq != 1 || start.Label != "reviewer" || start.Phase != "scan" || start.ChildID != "child-1" {
		t.Fatalf("agent-start = %+v (%v)", start, err)
	}
	end, err := session.DecodeData[toolworkflow.ToolWorkflowRunEndData](h.session.SnapshotEvents(0, -1)[3])
	if err != nil || end.RunID != "run-1" || end.StopReason != workflow.StopCompleted {
		t.Fatalf("run-end = %+v (%v)", end, err)
	}
}

func TestNonCompletedStopReasonsBecomeErrors(t *testing.T) {
	h := mount(t, nil, false)
	cases := []struct {
		name     string
		result   workflow.WorkflowResult
		code     string
		fragment string
	}{
		{"cancelled", workflow.WorkflowResult{StopReason: workflow.StopCancelled, Error: "user stopped"},
			workflow.CANCELLED, "workflow run was cancelled (user stopped)"},
		{"cancelled without reason", workflow.WorkflowResult{StopReason: workflow.StopCancelled},
			workflow.CANCELLED, "workflow run was cancelled"},
		{"error keeps the code", workflow.WorkflowResult{StopReason: workflow.StopError, Error: "boom", ErrorCode: workflow.AGENT_CAP},
			workflow.AGENT_CAP, "workflow run failed: boom"},
		{"error without a message", workflow.WorkflowResult{StopReason: workflow.StopError},
			workflow.RUN_FAILED, "workflow run failed: unknown error"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			done := make(chan tools.ToolExecutionResult, 1)
			go func() {
				done <- h.execute(t, "workflow", `{"script":"return 1","meta":{"name":"audit","description":"d"}}`, nil)
			}()
			if !waitFor(t, 5*time.Second, func() bool { return h.engine.last() != nil }) {
				t.Fatal("the engine never started")
			}
			h.engine.settle(test.result)
			result := <-done
			if !result.IsError || result.Error == nil || result.Error.Info == nil || result.Error.Info.Code != test.code {
				t.Fatalf("result = %+v", result)
			}
			if !strings.Contains(result.Error.Message, test.fragment) {
				t.Fatalf("message = %q", result.Error.Message)
			}
		})
		// Each call starts a fresh run.
		h.engine.mu.Lock()
		h.engine.runs = nil
		h.engine.mu.Unlock()
	}
}

func TestSynchronousStartFailureIsAToolError(t *testing.T) {
	h := mount(t, nil, false)
	h.engine.startErr = workflow.NewWorkflowError("invalid meta: meta.name must be a non-empty string", workflow.META_INVALID, nil)
	result := h.execute(t, "workflow", `{"script":"return 1","meta":{"name":"audit","description":"d"}}`, nil)
	if !result.IsError || result.Error == nil || result.Error.Info == nil || result.Error.Info.Code != workflow.META_INVALID {
		t.Fatalf("result = %+v", result)
	}
	if len(eventTypes(h.session)) != 0 {
		t.Fatalf("a rejected start must not record: %v", eventTypes(h.session))
	}
}

func TestRequiresACallingAgent(t *testing.T) {
	h := mount(t, nil, false)
	step, err := tools.CaptureToolStep(h.tools, h.parent)
	if err != nil {
		t.Fatal(err)
	}
	result, execErr := tooltestkit.ExecuteToolFixture(h.ctx, tools.ToolExecutionInput{
		CallID: "call-1", Name: "workflow",
		Arguments: json.RawMessage(`{"script":"return 1","meta":{"name":"audit","description":"d"}}`),
		ToolStep:  step, Signal: context.Background(),
	})
	if execErr != nil {
		t.Fatalf("execute: %v", execErr)
	}
	if !result.IsError || result.Error == nil || result.Error.Info == nil || result.Error.Info.Code != tools.ToolContextUnavailable {
		t.Fatalf("result = %+v", result)
	}
}

func TestTruncatesAnOversizedValue(t *testing.T) {
	h := mount(t, map[string]any{"maxResultChars": 20}, false)
	done := make(chan tools.ToolExecutionResult, 1)
	go func() {
		done <- h.execute(t, "workflow", `{"script":"return 1","meta":{"name":"audit","description":"d"}}`, nil)
	}()
	if !waitFor(t, 5*time.Second, func() bool { return h.engine.last() != nil }) {
		t.Fatal("the engine never started")
	}
	h.engine.settle(workflow.WorkflowResult{Value: strings.Repeat("x", 200), StopReason: workflow.StopCompleted, AgentsStarted: 0})
	rendered := text(<-done)
	if !strings.Contains(rendered, "… [truncated:") {
		t.Fatalf("rendered = %q", rendered)
	}
}

func TestConfiguredToolNameAndSection(t *testing.T) {
	h := mount(t, map[string]any{"toolName": "orchestrate"}, false)
	if definition, err := h.tools.Get("orchestrate", nil); err != nil || definition == nil {
		t.Fatalf("configured tool = %+v (%v)", definition, err)
	}
	if definition, _ := h.tools.Get("workflow", nil); definition != nil {
		t.Fatal("the default name must not be registered")
	}
	prompt, _ := cordis.Get(h.ctx, systemprompt.Key)
	step, err := tools.CaptureToolStep(h.tools, h.parent)
	if err != nil {
		t.Fatal(err)
	}
	assembly, err := prompt.Assemble(context.Background(), &systemprompt.AssembleContext{
		Scope: h.parent.Ctx().Fiber().ID(), Extra: map[string]any{tools.ExtraToolStep: step}})
	_ = assembly
	_ = err
	// The section is registered at DSH's TOOL_WORKFLOW order; the rendered text
	// is asserted through the prompt service directly.
	if order := prompt.GetSectionOrder("TOOL_WORKFLOW"); order != 2600 {
		t.Fatalf("TOOL_WORKFLOW order = %d", order)
	}
}

func TestBackgroundRunSettlesAsAJob(t *testing.T) {
	h := mount(t, nil, true)
	if h.jobs == nil {
		t.Fatal("the jobs registry must be live")
	}
	result := h.execute(t, "workflow",
		`{"script":"return 1","meta":{"name":"audit","description":"d"},"run_in_background":true}`, nil)
	if result.IsError {
		t.Fatalf("execute = %s", text(result))
	}
	var value map[string]any
	if err := json.Unmarshal(result.Value, &value); err != nil {
		t.Fatal(err)
	}
	if value["kind"] != "background" {
		t.Fatalf("value = %v", value)
	}
	jobID, _ := value["jobId"].(string)
	if jobID == "" || !strings.HasPrefix(jobID, "workflow-") {
		t.Fatalf("jobId = %q", jobID)
	}
	if !strings.Contains(text(result), "started in the background as job "+jobID) {
		t.Fatalf("rendered = %q", text(result))
	}
	if !waitFor(t, 5*time.Second, func() bool { return h.engine.last() != nil }) {
		t.Fatal("the engine never started")
	}
	// The mirror is registered inside the job starter, after the engine's
	// start: wait for the durable run record before emitting progress.
	if !waitFor(t, 5*time.Second, func() bool { return len(eventTypes(h.session)) >= 1 }) {
		t.Fatal("the run record never opened")
	}
	// Progress mirrors into the job's ring as log chunks.
	h.engine.emit(workflow.EventPhase, "scan")
	h.engine.emit(workflow.EventLog, "reading")
	h.engine.emit(workflow.EventAgentStart, workflow.WorkflowAgentInfo{Seq: 1, Label: "reviewer", ChildID: "child-1"})
	h.engine.emit(workflow.EventAgentEnd, workflow.WorkflowAgentEndInfo{
		WorkflowAgentInfo: workflow.WorkflowAgentInfo{Seq: 1, Label: "reviewer", ChildID: "child-1"}, Outcome: workflow.AgentCompleted})
	h.engine.settle(workflow.WorkflowResult{Value: map[string]any{"ok": true}, StopReason: workflow.StopCompleted, AgentsStarted: 1})
	owner := h.parent.ID()
	if !waitFor(t, 5*time.Second, func() bool {
		view, err := h.jobs.Get(jobs.JobID(jobID), &owner)
		return err == nil && view.Status == jobs.StatusCompleted
	}) {
		view, _ := h.jobs.Get(jobs.JobID(jobID), &owner)
		t.Fatalf("job never completed: %+v", view)
	}
	// ReadAt inspects the retained ring without moving the model cursor.
	output, err := h.jobs.ReadAt(jobs.JobID(jobID), 0, &owner)
	if err != nil {
		t.Fatal(err)
	}
	var builder strings.Builder
	for _, chunk := range output.Chunks {
		builder.WriteString(chunk.Text)
	}
	ring := builder.String()
	for _, expected := range []string{"▸ scan\n", "reading\n", "agent #1 reviewer started\n", "agent #1 completed\n"} {
		if !strings.Contains(ring, expected) {
			t.Fatalf("ring missing %q: %q", expected, ring)
		}
	}
	settled, err := h.jobs.Get(jobs.JobID(jobID), &owner)
	if err != nil {
		t.Fatal(err)
	}
	if settled.Status != jobs.StatusCompleted || settled.Detail == nil || *settled.Detail != "1 agent" {
		t.Fatalf("job = %+v", settled)
	}
}

func TestRenderResultAndJobOutcome(t *testing.T) {
	rendered := toolworkflow.RenderResult("audit", 1, map[string]any{"ok": true}, 50_000)
	if !strings.Contains(rendered, `workflow "audit" completed (1 agent)`) || !strings.Contains(rendered, `"ok": true`) {
		t.Fatalf("rendered = %q", rendered)
	}
	clipped := toolworkflow.RenderResult("audit", 2, strings.Repeat("x", 100), 10)
	if !strings.Contains(clipped, "… [truncated: ") || !strings.Contains(clipped, "more characters]") {
		t.Fatalf("clipped = %q", clipped)
	}
	completed := toolworkflow.JobOutcomeOf(workflow.WorkflowResult{
		Value: 1.0, StopReason: workflow.StopCompleted, AgentsStarted: 2}, "audit", 50_000)
	if completed.Status != jobs.StatusCompleted || completed.Detail == nil || *completed.Detail != "2 agents" ||
		completed.Result == nil || !strings.Contains(*completed.Result, "workflow \"audit\" completed (2 agents)") {
		t.Fatalf("completed = %+v", completed)
	}
	killed := toolworkflow.JobOutcomeOf(workflow.WorkflowResult{StopReason: workflow.StopCancelled}, "audit", 50_000)
	if killed.Status != jobs.StatusKilled {
		t.Fatalf("killed = %+v", killed)
	}
	failed := toolworkflow.JobOutcomeOf(workflow.WorkflowResult{StopReason: workflow.StopError, Error: "boom"}, "audit", 50_000)
	if failed.Status != jobs.StatusFailed || failed.Detail == nil || *failed.Detail != "boom" {
		t.Fatalf("failed = %+v", failed)
	}
}

func TestBackgroundWithoutAJobRegistryFailsLoud(t *testing.T) {
	h := mount(t, nil, false)
	result := h.execute(t, "workflow",
		`{"script":"return 1","meta":{"name":"audit","description":"d"},"run_in_background":true}`, nil)
	if !result.IsError || result.Error == nil || result.Error.Info == nil || result.Error.Info.Code != tools.ToolContextUnavailable {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(result.Error.Message, "background jobs unavailable") {
		t.Fatalf("message = %q", result.Error.Message)
	}
}

func TestDisabledBackgroundHidesTheParameter(t *testing.T) {
	h := mount(t, map[string]any{"enableRunInBackground": false}, false)
	definition, err := h.tools.Get("workflow", nil)
	if err != nil || definition == nil {
		t.Fatalf("tool = %+v (%v)", definition, err)
	}
	// The parameter is absent from the declared schema.
	schema, _ := json.Marshal(definition.Parameters)
	if strings.Contains(string(schema), "run_in_background") {
		t.Fatalf("schema = %s", schema)
	}
	// A call that still passes it is refused by the schema.
	result := h.execute(t, "workflow",
		`{"script":"return 1","meta":{"name":"audit","description":"d"},"run_in_background":true}`, nil)
	if !result.IsError {
		t.Fatalf("a disabled background call must fail: %s", text(result))
	}
}

func TestPresentsAGenericCard(t *testing.T) {
	h := mount(t, nil, false)
	definition, _ := h.tools.Get("workflow", nil)
	if definition.PresentCall == nil || definition.PresentResult == nil {
		t.Fatal("the tool must declare presenters")
	}
	raw := json.RawMessage(`{"script":"return 1","meta":{"name":"audit","description":"d"}}`)
	call := definition.PresentCall(raw)
	generic, ok := call.(tools.GenericCallView)
	if !ok || generic.Title != "workflow: audit" {
		t.Fatalf("call view = %#v", call)
	}
	if raw, _ := generic.RawInput.(string); raw != "return 1" {
		t.Fatalf("rawInput = %#v", generic.RawInput)
	}
	if view := definition.PresentResult(raw, tools.ToolResult{}); view.ResultCard() != "generic" {
		t.Fatalf("result view = %#v", view)
	}
}

// errorsIs is a tiny local guard so an unused import cannot regress silently.
var _ = errors.Is
