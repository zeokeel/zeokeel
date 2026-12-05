// End-to-end test for the workflow-ptc host: the real workflow engine, the
// real session store, the real subagent seam, the real working-directory and
// sandbox-policy services, a real Agent from the production agent loop, and a
// scripted PTC runtime that calls the guest bindings in the order the embedded
// guest does (begin → progress → startChild → childResult). This is the
// package's end-to-end journey: every host boundary is production code except
// the Node process itself.

package workflowptc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/packages/workflow/workflow"
)

// fakeRuntime is a scripted PtcRuntime: it records the resolved spec and runs
// one test-supplied program body.
type fakeRuntime struct {
	ptcruntime.BasePtcRuntime
	language    string
	sandboxMode sandbox.SandboxMode
	format      ptcruntime.PtcProgramFormat
	mu          sync.Mutex
	spec        ptcruntime.PtcRunSpec
	body        func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error)
}

func (f *fakeRuntime) Language() string                           { return f.language }
func (f *fakeRuntime) Isolation() string                          { return "process" }
func (f *fakeRuntime) ProgramFormat() ptcruntime.PtcProgramFormat { return f.format }
func (f *fakeRuntime) SandboxMode() sandbox.SandboxMode           { return f.sandboxMode }

func (f *fakeRuntime) Resolve(request ptcruntime.PtcRunRequest) (ptcruntime.PtcRunSpec, error) {
	return ptcruntime.PtcRunSpec{PtcRunRequest: request}, nil
}

func (f *fakeRuntime) Run(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
	f.mu.Lock()
	f.spec = spec
	f.mu.Unlock()
	return f.body(spec)
}

// lastSpec reads the most recent run spec.
func (f *fakeRuntime) lastSpec() ptcruntime.PtcRunSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.spec
}

// providePtc provides one scripted runtime as `ctx.ptcRuntime`.
type providePtc struct{ runtime ptcruntime.PtcRuntime }

func (providePtc) Name() string { return "workflow-ptc-test-ptc" }

func (p providePtc) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(ptcruntime.Key, p.runtime)
	return err
}

// stubProvider is an external subagent provider that settles immediately.
type stubProvider struct {
	mu     sync.Mutex
	starts int
	result subagent.Result
	gate   chan struct{}
}

func (p *stubProvider) Name() string { return "spawn" }
func (p *stubProvider) Capabilities() subagent.Capabilities {
	return subagent.Capabilities{}
}
func (p *stubProvider) InheritsParentContext() bool { return false }

// startCount reads the number of starts under the stub's lock.
func (p *stubProvider) startCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.starts
}

func (p *stubProvider) Start(request subagent.ResolvedStartRequest) (*subagent.Run, error) {
	p.mu.Lock()
	p.starts++
	index := p.starts
	gate := p.gate
	p.mu.Unlock()
	future := subagent.NewResultFuture()
	go func() {
		if gate != nil {
			<-gate
		}
		future.Resolve(p.result)
	}()
	return &subagent.Run{
		ID:     session.SessionID("workflow-child-" + strconv.Itoa(index)),
		Result: future,
		Dispose: func() error {
			return nil
		},
	}, nil
}

// harness is one mounted workflow-ptc composition.
type harness struct {
	ctx     cordis.Context
	parent  agent.Agent
	engine  workflow.WorkflowEngine
	runtime ptcruntime.PtcRuntime

	// starts counts `workflow/start` events: a run was published.
	starts int

	eventsMu sync.Mutex
	phases   []string
	logs     []string
	started  []workflow.WorkflowAgentInfo
	ended    []workflow.WorkflowAgentEndInfo
	ends     []workflow.WorkflowResultInfo
}

// mount composes the host and returns the harness.
func mount(t *testing.T, options ptcruntime.PtcRuntime, provider *stubProvider) *harness {
	t.Helper()
	h, _ := mountSpec(t, specMountOptions{Runtime: options, Provider: provider})
	return h
}

// listen subscribes the harness's observers to every `workflow/*` event.
func (h *harness) listen(t *testing.T) {
	t.Helper()
	if _, err := workflow.OnStart(h.ctx, func(workflow.WorkflowRunInfo) error {
		h.eventsMu.Lock()
		h.starts++
		h.eventsMu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := workflow.OnPhase(h.ctx, func(_ workflow.WorkflowRunInfo, title string) error {
		h.eventsMu.Lock()
		h.phases = append(h.phases, title)
		h.eventsMu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := workflow.OnLog(h.ctx, func(_ workflow.WorkflowRunInfo, message string) error {
		h.eventsMu.Lock()
		h.logs = append(h.logs, message)
		h.eventsMu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := workflow.OnAgentStart(h.ctx, func(_ workflow.WorkflowRunInfo, info workflow.WorkflowAgentInfo) error {
		h.eventsMu.Lock()
		h.started = append(h.started, info)
		h.eventsMu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := workflow.OnAgentEnd(h.ctx, func(_ workflow.WorkflowRunInfo, info workflow.WorkflowAgentEndInfo) error {
		h.eventsMu.Lock()
		h.ended = append(h.ended, info)
		h.eventsMu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := workflow.OnEnd(h.ctx, func(_ workflow.WorkflowRunInfo, result workflow.WorkflowResultInfo) error {
		h.eventsMu.Lock()
		h.ends = append(h.ends, result)
		h.eventsMu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// mountPlugin activates one plugin and fails the test on failure.
func mountPlugin(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err != nil || fiber.State() != cordis.Active {
		if err == nil {
			err = fiber.Error()
		}
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

// asNumber reads one numeric JSON value as an int.
func asNumber(value any) int {
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case int:
		return typed
	default:
		return -1
	}
}

// callBinding invokes one binding and returns its decoded JSON result. It must
// not fail the test from inside the runtime goroutine (t.Fatalf would exit that
// goroutine and hang the run), so every violation is an error.
func callBinding(spec ptcruntime.PtcRunSpec, name string, args string) (any, error) {
	var value any
	if args != "" {
		if err := json.Unmarshal([]byte(args), &value); err != nil {
			return nil, err
		}
	}
	for _, namespace := range spec.Bindings {
		if function, ok := namespace.Functions[name]; ok {
			return function(context.Background(), value)
		}
	}
	return nil, fmt.Errorf("binding %q is missing", name)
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

func TestWorkflowJourneyOverTheRealServices(t *testing.T) {
	provider := &stubProvider{result: subagent.Result{
		Output: []llm.ContentBlock{llm.TextBlock("child done")}, StopReason: subagent.StopCompleted,
	}}
	runtimeStub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess, format: ptcruntime.FormatFunctionBody}
	runtimeStub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		// The guest's first call is `begin({})`.
		init, err := callBinding(spec, "begin", `{}`)
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		fields, _ := init.(map[string]any)
		meta, _ := fields["meta"].(map[string]any)
		if meta["name"] != "review" || fields["body"] != "return 1" {
			return ptcruntime.PtcRunResult{}, fmt.Errorf("init = %v", fields)
		}
		// progress: phase + log are applied in order.
		if _, err := callBinding(spec, "progress",
			`[{"type":"phase","title":"scan"},{"type":"log","message":"reading"}]`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		// Publish one child through the real subagent seam.
		started, err := callBinding(spec, "startChild", `{"prompt":"review the diff"}`)
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		child, ok := started.(map[string]any)
		if !ok || asNumber(child["callId"]) != 1 || child["childId"] != "workflow-child-1" {
			return ptcruntime.PtcRunResult{}, fmt.Errorf("child = %#v", started)
		}
		// The child's terminal result crosses the binding as JSON.
		result, err := callBinding(spec, "childResult", `{"callId":1}`)
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		childResult, _ := result.(map[string]any)
		if childResult["stopReason"] != "completed" {
			return ptcruntime.PtcRunResult{}, fmt.Errorf("child result = %v", childResult)
		}
		if _, present := childResult["structured"]; present {
			return ptcruntime.PtcRunResult{}, fmt.Errorf("an unstructured child must not report structured: %v", childResult)
		}
		if _, err := callBinding(spec, "progress",
			`[{"type":"agent-start","info":{"seq":1,"label":"review","childId":"workflow-child-1","phase":"scan"}},`+
				`{"type":"agent-end","info":{"seq":1,"label":"review","childId":"workflow-child-1","outcome":"completed"}}]`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		if _, err := callBinding(spec, "disposeChild", `{"callId":1}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		return ptcruntime.PtcRunResult{Value: map[string]any{
			"value": map[string]any{"summary": "child done"}, "stopReason": "completed", "agentsStarted": 1.0,
		}}, nil
	}
	h := mount(t, runtimeStub, provider)
	run, err := h.engine.Start(workflow.WorkflowStartRequest{
		Script: "return 1",
		Meta:   workflow.WorkflowMeta{Name: "review", Description: "review the diff"},
		Parent: h.parent,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	result := run.Result()
	if result.StopReason != workflow.StopCompleted || result.AgentsStarted != 1 {
		t.Fatalf("result = %+v", result)
	}
	value, _ := result.Value.(map[string]any)
	if value["summary"] != "child done" {
		t.Fatalf("value = %v", result.Value)
	}
	// The program text and sandbox policy crossed to the runtime.
	spec := runtimeStub.lastSpec()
	if !strings.Contains(spec.Program, "runWorkflowGuest(workflowHost)") {
		t.Fatalf("program = %q", spec.Program)
	}
	if !strings.Contains(spec.Program, "data:text/javascript,") {
		t.Fatalf("the guest module must travel as a data URL")
	}
	if spec.Cwd == "" || spec.SandboxPolicy == nil || spec.SandboxPolicy.Mode == "" {
		t.Fatalf("cwd=%q policy=%+v", spec.Cwd, spec.SandboxPolicy)
	}
	if !spec.NoTimeout || spec.TimeoutMs != nil {
		t.Fatalf("workflow runs without a PTC deadline")
	}
	if len(spec.Bindings) != 1 || spec.Bindings[0].Global != "workflowHost" {
		t.Fatalf("bindings = %+v", spec.Bindings)
	}
	for _, name := range []string{"begin", "startChild", "childResult", "disposeChild", "progress"} {
		if _, ok := spec.Bindings[0].Functions[name]; !ok {
			t.Fatalf("binding %q is missing", name)
		}
	}
	// Progress and lifecycle events reached the seam's listeners.
	if !waitFor(t, 5*time.Second, func() bool {
		h.eventsMu.Lock()
		defer h.eventsMu.Unlock()
		return len(h.ends) == 1
	}) {
		t.Fatal("workflow/end never fired")
	}
	h.eventsMu.Lock()
	defer h.eventsMu.Unlock()
	if len(h.phases) != 1 || h.phases[0] != "scan" {
		t.Fatalf("phases = %v", h.phases)
	}
	if len(h.logs) != 1 || h.logs[0] != "reading" {
		t.Fatalf("logs = %v", h.logs)
	}
	if len(h.started) != 1 || h.started[0].ChildID != "workflow-child-1" || h.started[0].Phase != "scan" {
		t.Fatalf("agent starts = %+v", h.started)
	}
	if len(h.ended) != 1 || h.ended[0].Outcome != workflow.AgentCompleted {
		t.Fatalf("agent ends = %+v", h.ended)
	}
	if h.ends[0].StopReason != workflow.StopCompleted || h.ends[0].AgentsStarted != 1 {
		t.Fatalf("end info = %+v", h.ends[0])
	}
	if provider.startCount() != 1 {
		t.Fatalf("provider starts = %d", provider.startCount())
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

func TestStartRejectsBeforePublishing(t *testing.T) {
	runtimeStub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	runtimeStub.body = func(ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		return ptcruntime.PtcRunResult{}, nil
	}
	h := mount(t, runtimeStub, &stubProvider{})
	cases := []struct {
		name     string
		request  workflow.WorkflowStartRequest
		code     workflow.WorkflowErrorCode
		fragment string
	}{
		{"meta header", workflow.WorkflowStartRequest{
			Script: "export const meta = {name: 'x'}\nreturn 1",
			Meta:   workflow.WorkflowMeta{Name: "review", Description: "d"}}, workflow.SCRIPT_PARSE,
			"workflow meta rides the `meta` request field"},
		{"unknown provider", workflow.WorkflowStartRequest{
			Script: "return 1", Meta: workflow.WorkflowMeta{Name: "review", Description: "d"},
			SubagentProvider: "missing"}, workflow.AGENT_START,
			`no subagent provider registered for "missing"`},
		{"agent cap", workflow.WorkflowStartRequest{
			Script: "return 1", Meta: workflow.WorkflowMeta{Name: "review", Description: "d"},
			MaxTotalAgents: intPtr(5000)}, workflow.INVALID_ARGUMENT,
			"exceeds the engine ceiling 1000"},
		{"zero agent cap", workflow.WorkflowStartRequest{
			Script: "return 1", Meta: workflow.WorkflowMeta{Name: "review", Description: "d"},
			MaxTotalAgents: intPtr(0)}, workflow.INVALID_ARGUMENT,
			"must be a positive safe integer"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			request := test.request
			request.Parent = h.parent
			run, err := h.engine.Start(request)
			if err == nil || run != nil {
				t.Fatalf("start = %v, %v", run, err)
			}
			workflowError, ok := err.(*workflow.WorkflowError)
			if !ok || workflowError.Code != test.code {
				t.Fatalf("error = %v", err)
			}
			if !strings.Contains(err.Error(), test.fragment) {
				t.Fatalf("%v does not contain %q", err, test.fragment)
			}
		})
	}
	// Invalid meta is rejected by the engine's own validation.
	request := workflow.WorkflowStartRequest{
		Script: "return 1", Meta: workflow.WorkflowMeta{Description: "d"}, Parent: h.parent,
	}
	if _, err := h.engine.Start(request); err == nil {
		t.Fatal("empty meta name must be rejected")
	}
}

func TestRunWithoutConfinementEnforcesThePolicy(t *testing.T) {
	runtimeStub := &fakeRuntime{language: "typescript"}
	runtimeStub.body = func(ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		t.Fatal("an unconfined runtime must not run a confined policy")
		return ptcruntime.PtcRunResult{}, nil
	}
	h := mount(t, runtimeStub, &stubProvider{})
	run, err := h.engine.Start(workflow.WorkflowStartRequest{
		Script: "return 1", Meta: workflow.WorkflowMeta{Name: "review", Description: "d"}, Parent: h.parent,
	})
	if err != nil {
		// A session whose policy is danger-full-access may start; a confined
		// policy is what this test needs.
		policy, policyErr := sandboxPolicy(t, h).Resolve(sandboxpolicy.SandboxPolicyRequest{Session: h.parent.Session()})
		if policyErr == nil && policy.Mode == sandbox.ModeDangerFullAccess {
			t.Skip("the composed policy is danger-full-access")
		}
		t.Fatalf("start: %v", err)
	}
	result := run.Result()
	if result.StopReason != workflow.StopError || !strings.Contains(result.Error, "cannot enforce the") {
		t.Fatalf("result = %+v", result)
	}
}

func TestExternalCancellationSettlesCancelled(t *testing.T) {
	provider := &stubProvider{result: subagent.Result{StopReason: subagent.StopCompleted}}
	runtimeStub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	runtimeStub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if _, err := callBinding(spec, "begin", `{}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		if _, err := callBinding(spec, "startChild", `{"prompt":"done"}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		// The program parks until the run is cancelled, exactly as a long
		// script would.
		<-spec.Signal.Done()
		return ptcruntime.PtcRunResult{}, spec.Signal.Err()
	}
	h := mount(t, runtimeStub, provider)
	signal, cancel := context.WithCancel(context.Background())
	run, err := h.engine.Start(workflow.WorkflowStartRequest{
		Script: "return 1", Meta: workflow.WorkflowMeta{Name: "review", Description: "d"},
		Parent: h.parent, Signal: signal,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if !waitFor(t, 5*time.Second, func() bool { return provider.startCount() == 1 }) {
		t.Fatal("the child never started")
	}
	cancel()
	result := run.Result()
	if result.StopReason != workflow.StopCancelled || !strings.Contains(result.Error, "workflow signal aborted") {
		t.Fatalf("result = %+v", result)
	}
	if result.AgentsStarted != 1 {
		t.Fatalf("agentsStarted = %d", result.AgentsStarted)
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	// A second cancel with an explicit reason changes nothing.
	run.Cancel("ignored")
	if again := run.Result(); again.StopReason != workflow.StopCancelled {
		t.Fatalf("second result = %+v", again)
	}
}

func TestGuestResultValidation(t *testing.T) {
	runtimeStub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	bad := ""
	runtimeStub.body = func(ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		return ptcruntime.PtcRunResult{Value: bad}, nil
	}
	h := mount(t, runtimeStub, &stubProvider{})
	for _, value := range []string{
		`{"stopReason":"nope","value":null,"agentsStarted":0}`,
		`{"stopReason":"completed","agentsStarted":0}`,
		`{"stopReason":"completed","value":null,"agentsStarted":-1}`,
		`{"stopReason":"error","value":null,"agentsStarted":0,"errorCode":"NOT_A_CODE"}`,
	} {
		bad = value
		run, err := h.engine.Start(workflow.WorkflowStartRequest{
			Script: "return 1", Meta: workflow.WorkflowMeta{Name: "review", Description: "d"}, Parent: h.parent,
		})
		if err != nil {
			t.Fatalf("start: %v", err)
		}
		if result := run.Result(); result.StopReason != workflow.StopError {
			t.Fatalf("%s => %+v", value, result)
		}
	}
}

// intPtr returns a pointer to value.
func intPtr(value int) *int { return &value }

// sandboxPolicy reads the composed policy service.
func sandboxPolicy(t *testing.T, h *harness) *sandboxpolicy.SandboxPolicyService {
	t.Helper()
	service, ok := cordis.Get(h.ctx, sandboxpolicy.Key)
	if !ok {
		t.Fatal("the sandboxPolicy service is unavailable")
	}
	return service
}
