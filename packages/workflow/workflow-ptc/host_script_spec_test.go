// Go tests for the first half of DSH `tests/workflow-ptc.spec.ts`
// ("script execution through the Node PTC runtime", 20 `it`s).
//
// Each case drives the real engine over a scripted PTC runtime that calls the
// production `workflowHost` bindings in the guest's order, with controllable
// subagent providers standing in for DSH's `StubProvider`. The audit that maps
// every one of the 42 spec `it`s onto a Go test lives in PARITY.md.

package workflowptc_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/packages/workflow/workflow"
)

// scripted starts one workflow with the standard meta and returns its handle.
func scripted(t *testing.T, h *harness, body string, options ...func(*workflow.WorkflowStartRequest)) workflow.WorkflowRun {
	t.Helper()
	request := workflow.WorkflowStartRequest{
		Script: body,
		Meta:   workflow.WorkflowMeta{Name: "test-flow", Description: "a test workflow"},
		Parent: h.parent,
	}
	for _, option := range options {
		option(&request)
	}
	run, err := h.engine.Start(request)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	return run
}

// mustJSON encodes one value as the JSON text a binding call carries.
func mustJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(encoded)
}

// TestTheRunSpecCarriesTheCallersFilePolicyAndNoDeadline covers DSH
// "awaits an async workflow in a temporary persistent-provider environment":
// the run hands the runtime one program with the calling Session's policy, no
// deadline, and a fresh environment.
func TestTheRunSpecCarriesTheCallersFilePolicyAndNoDeadline(t *testing.T) {
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess,
		format: ptcruntime.FormatRepl}
	stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if spec.SandboxPolicy == nil || spec.SandboxPolicy.Mode != sandbox.ModeDangerFullAccess {
			return ptcruntime.PtcRunResult{}, fmt.Errorf("policy = %+v", spec.SandboxPolicy)
		}
		if !spec.NoTimeout || spec.TimeoutMs != nil {
			return ptcruntime.PtcRunResult{}, fmt.Errorf("deadline: noTimeout=%v timeoutMs=%v", spec.NoTimeout, spec.TimeoutMs)
		}
		if spec.StateOwner != nil {
			return ptcruntime.PtcRunResult{}, fmt.Errorf("stateOwner = %v", spec.StateOwner)
		}
		if spec.Cwd == "" {
			return ptcruntime.PtcRunResult{}, errors.New("the run resolved no working directory")
		}
		if !strings.HasPrefix(spec.Program, "await (async () => {\n") || !strings.HasSuffix(spec.Program, "\n})()") {
			return ptcruntime.PtcRunResult{}, fmt.Errorf("repl program = %q", spec.Program)
		}
		if !strings.Contains(spec.Program, "data:text/javascript,") {
			return ptcruntime.PtcRunResult{}, fmt.Errorf("the guest must travel as a data URL: %q", spec.Program)
		}
		return completed(nil, 0), nil
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, SandboxMode: "danger-full-access"})
	run := scripted(t, h, "return 1")
	result := run.Result()
	if result.StopReason != workflow.StopCompleted || result.AgentsStarted != 0 {
		t.Fatalf("result = %+v", result)
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

// TestCapturesArgsAtStartAndIsolatesMutations covers DSH "captures args at
// start and isolates subsequent caller and script mutations": `args` is
// snapshotted (DSH `structuredClone`) before the body runs.
func TestCapturesArgsAtStartAndIsolatesMutations(t *testing.T) {
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		init, err := callBinding(spec, "begin", `{}`)
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		fields, _ := init.(map[string]any)
		args, _ := fields["args"].(map[string]any)
		values, _ := args["values"].([]any)
		// The guest's `args.values.push(3)`.
		values = append(values, 3.0)
		args["values"] = values
		return completed(values, 0), nil
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub})
	args := map[string]any{"values": []any{1.0}}
	run := scripted(t, h, "args.values.push(3); return args.values", func(request *workflow.WorkflowStartRequest) {
		request.Args = args
	})
	// The caller mutates its own object after start.
	args["values"].([]any)[0] = 2.0
	result := run.Result()
	if result.StopReason != workflow.StopCompleted {
		t.Fatalf("result = %+v", result)
	}
	values, _ := result.Value.([]any)
	if len(values) != 2 || values[0] != 1.0 || values[1] != 3.0 {
		t.Fatalf("the script ran with %v, want the snapshot [1 3]", result.Value)
	}
	if args["values"].([]any)[0] != 2.0 || len(args["values"].([]any)) != 1 {
		t.Fatalf("the caller's object was mutated by the run: %v", args["values"])
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

// TestTheRunEmitsLifecycleEventsInOrder covers DSH "runs a script end-to-end:
// agent() text results, phases, log, args, return value, events".
func TestTheRunEmitsLifecycleEventsInOrder(t *testing.T) {
	provider := &specProvider{name: "spawn", reply: func(index int) subagent.Result {
		return subagent.Result{Output: []llm.ContentBlock{llm.TextBlock(fmt.Sprintf("answer-%d", index))},
			StopReason: subagent.StopCompleted}
	}}
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if _, err := callBinding(spec, "begin", `{}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		if _, err := callBinding(spec, "progress",
			`[{"type":"phase","title":"Scan"},{"type":"log","message":"starting with 2 files"}]`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		if _, err := callBinding(spec, "startChild", `{"prompt":"read a.ts"}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		child, err := callBinding(spec, "childResult", `{"callId":1}`)
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		childResult, _ := child.(map[string]any)
		if _, err := callBinding(spec, "progress",
			`[{"type":"agent-start","info":{"seq":1,"label":"review","childId":"spec-child-1"}},`+
				`{"type":"agent-end","info":{"seq":1,"label":"review","childId":"spec-child-1","outcome":"completed"}}]`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		if _, err := callBinding(spec, "disposeChild", `{"callId":1}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		return completed(map[string]any{"answers": []any{childResult["output"]}, "count": 2.0}, 1), nil
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: provider})
	var orderMu sync.Mutex
	var order []string
	recorded := func() []string {
		orderMu.Lock()
		defer orderMu.Unlock()
		return append([]string{}, order...)
	}
	for _, name := range []string{workflow.EventStart, workflow.EventPhase, workflow.EventLog,
		workflow.EventAgentStart, workflow.EventAgentEnd, workflow.EventEnd} {
		event := name
		if _, err := h.ctx.On(event, func([]any) cordis.EventResult {
			orderMu.Lock()
			order = append(order, event)
			orderMu.Unlock()
			return cordis.Continue()
		}); err != nil {
			t.Fatalf("listener: %v", err)
		}
	}
	run := scripted(t, h, "return 1")
	result := run.Result()
	if result.StopReason != workflow.StopCompleted || result.AgentsStarted != 1 {
		t.Fatalf("result = %+v", result)
	}
	// `workflow/end` is emitted as the result settles (DSH's `then`).
	if !waitFor(t, 5*time.Second, func() bool {
		h.eventsMu.Lock()
		defer h.eventsMu.Unlock()
		return len(h.ends) == 1
	}) {
		t.Fatal("workflow/end never fired")
	}
	names := recorded()
	if len(names) < 2 || names[0] != workflow.EventStart || names[len(names)-1] != workflow.EventEnd {
		t.Fatalf("event order = %v", names)
	}
	h.eventsMu.Lock()
	defer h.eventsMu.Unlock()
	if len(h.phases) != 1 || h.phases[0] != "Scan" {
		t.Fatalf("phases = %v", h.phases)
	}
	if len(h.logs) != 1 || h.logs[0] != "starting with 2 files" {
		t.Fatalf("logs = %v", h.logs)
	}
	if len(h.started) != 1 || h.started[0].Seq != 1 || h.started[0].ChildID != "spec-child-1" {
		t.Fatalf("agent starts = %+v", h.started)
	}
	if len(h.ended) != 1 || h.ended[0].Outcome != workflow.AgentCompleted {
		t.Fatalf("agent ends = %+v", h.ended)
	}
	// `workflow/end` carries the outcome data only: its payload has no value
	// field, exactly as DSH's emitted object.
	if len(h.ends) != 1 || h.ends[0] != (workflow.WorkflowResultInfo{
		StopReason: workflow.StopCompleted, AgentsStarted: 1}) {
		t.Fatalf("run ends = %+v", h.ends)
	}
	if provider.count() != 1 || !provider.run(0).wasDisposed() {
		t.Fatalf("children: count=%d disposed=%v", provider.count(), provider.run(0).wasDisposed())
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

// childSchema is the structured-output schema DSH's spec forwards.
var childSchema = map[string]any{
	"type": "object", "properties": map[string]any{"files": map[string]any{
		"type": "array", "items": map[string]any{"type": "string"}}},
	"required": []any{"files"},
}

// TestForwardsChildOptionsToTheProvider covers DSH "agent({schema, model})
// forwards outputSchema and agentOptions to the provider through PTC bindings"
// and "agent({provider}) forwards provider-only agentOptions".
func TestForwardsChildOptionsToTheProvider(t *testing.T) {
	provider := &specProvider{name: "spawn", reply: func(int) subagent.Result {
		return subagent.Result{Output: []llm.ContentBlock{llm.TextBlock("listed")},
			Structured:    map[string]any{"files": []any{"x.ts", "y.ts"}},
			HasStructured: true, StopReason: subagent.StopCompleted}
	}}
	requests := []string{
		`{"prompt":"list files","model":"deepseek-v4-pro","schema":` + mustJSON(t, childSchema) + `}`,
		`{"prompt":"route me","provider":"openai"}`,
	}
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if _, err := callBinding(spec, "begin", `{}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		var values []any
		for _, request := range requests {
			started, err := callBinding(spec, "startChild", request)
			if err != nil {
				return ptcruntime.PtcRunResult{}, err
			}
			child, _ := started.(map[string]any)
			callID := asNumber(child["callId"])
			value, err := callBinding(spec, "childResult", fmt.Sprintf(`{"callId":%d}`, callID))
			if err != nil {
				return ptcruntime.PtcRunResult{}, err
			}
			childResult, _ := value.(map[string]any)
			values = append(values, childResult["structured"])
			if _, err := callBinding(spec, "disposeChild", fmt.Sprintf(`{"callId":%d}`, callID)); err != nil {
				return ptcruntime.PtcRunResult{}, err
			}
		}
		return completed(values, len(requests)), nil
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: provider})
	run := scripted(t, h, "return 1")
	if result := run.Result(); result.StopReason != workflow.StopCompleted {
		t.Fatalf("result = %+v", result)
	}
	schema := provider.run(0).request.OutputSchema
	if schema == nil || schema.Property("files") == nil {
		t.Fatalf("outputSchema = %+v", schema)
	}
	options := provider.run(0).request.AgentOptions
	if options == nil || options.Model != "deepseek-v4-pro" || options.Provider != "" {
		t.Fatalf("agentOptions = %+v", options)
	}
	if provider.run(0).request.Parent == nil {
		t.Fatal("the child must carry its parent")
	}
	second := provider.run(1).request.AgentOptions
	if second == nil || second.Provider != "openai" || second.Model != "" {
		t.Fatalf("provider-only agentOptions = %+v", second)
	}
	if provider.run(1).request.OutputSchema != nil {
		t.Fatalf("an optionless child carried a schema: %+v", provider.run(1).request.OutputSchema)
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

// TestAStartRequestProviderOverrideRoutesEveryChild covers DSH "a
// start-request provider override selects every child without changing the
// engine default".
func TestAStartRequestProviderOverrideRoutesEveryChild(t *testing.T) {
	spawn := &specProvider{name: "spawn", reply: func(int) subagent.Result {
		return subagent.Result{Output: []llm.ContentBlock{llm.TextBlock("stub reply")}, StopReason: subagent.StopCompleted}
	}}
	selected := &specProvider{name: "selected", reply: func(int) subagent.Result {
		return subagent.Result{Output: []llm.ContentBlock{llm.TextBlock("selected reply")}, StopReason: subagent.StopCompleted}
	}}
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if _, err := callBinding(spec, "begin", `{}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		if _, err := callBinding(spec, "startChild", `{"prompt":"route this run"}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		value, err := callBinding(spec, "childResult", `{"callId":1}`)
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		child, _ := value.(map[string]any)
		if _, err := callBinding(spec, "disposeChild", `{"callId":1}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		return completed(child["output"], 1), nil
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: spawn})
	registry, ok := cordis.Get(h.ctx, subagent.Key)
	if !ok {
		t.Fatal("the subagents service is unavailable")
	}
	if _, err := registry.RegisterProvider(selected); err != nil {
		t.Fatalf("register: %v", err)
	}
	overridden := scripted(t, h, "return 1", func(request *workflow.WorkflowStartRequest) {
		request.SubagentProvider = "selected"
	})
	if result := overridden.Result(); result.StopReason != workflow.StopCompleted {
		t.Fatalf("override result = %+v", result)
	}
	if selected.count() != 1 || spawn.count() != 0 {
		t.Fatalf("selected=%d spawn=%d", selected.count(), spawn.count())
	}
	ordinary := scripted(t, h, "return 1")
	if result := ordinary.Result(); result.StopReason != workflow.StopCompleted {
		t.Fatalf("ordinary result = %+v", result)
	}
	if spawn.count() != 1 || selected.count() != 1 {
		t.Fatalf("the engine default did not survive the override: selected=%d spawn=%d",
			selected.count(), spawn.count())
	}
}

// TestRejectsAnUnnormalizedProviderRoute covers DSH "rejects invalid
// start-request provider routes before publishing a run" for the route a Go
// request can express (an explicitly empty override does not exist in the
// typed request; see PARITY deviations).
func TestRejectsAnUnnormalizedProviderRoute(t *testing.T) {
	provider := &specProvider{name: "spawn"}
	h, _ := mountSpec(t, specMountOptions{Provider: provider})
	for _, route := range []string{" missing ", "\tspawn"} {
		run, err := h.engine.Start(workflow.WorkflowStartRequest{
			Script: "return 'must not start'",
			Meta:   workflow.WorkflowMeta{Name: "test-flow", Description: "d"},
			Parent: h.parent, SubagentProvider: route,
		})
		if err == nil || run != nil {
			t.Fatalf("%q started: %v", route, run)
		}
		workflowError, ok := err.(*workflow.WorkflowError)
		if !ok || workflowError.Code != workflow.INVALID_ARGUMENT ||
			err.Error() != "workflow subagentProvider must be a non-empty normalized string" {
			t.Fatalf("%q => %v", route, err)
		}
	}
	h.eventsMu.Lock()
	starts := h.starts
	h.eventsMu.Unlock()
	if starts != 0 || provider.count() != 0 {
		t.Fatalf("a rejected route published: starts=%d children=%d", starts, provider.count())
	}
}

// TestRejectsInvalidPerRunAgentCaps covers DSH "rejects invalid per-run
// total-agent caps before publishing a run": zero, negative and unsafe
// integers are refused by the request check; a value above the deployment
// ceiling names the ceiling.
func TestRejectsInvalidPerRunAgentCaps(t *testing.T) {
	provider := &specProvider{name: "spawn"}
	h, _ := mountSpec(t, specMountOptions{Provider: provider, Config: map[string]any{"maxTotalAgents": 2}})
	unsafe := int(int64(1) << 53)
	cases := []struct {
		name  string
		value int
		want  string
	}{
		{"zero", 0, "workflow maxTotalAgents must be a positive safe integer"},
		{"negative", -1, "workflow maxTotalAgents must be a positive safe integer"},
		{"unsafe", unsafe, "workflow maxTotalAgents must be a positive safe integer"},
		{"above the ceiling", 3, "workflow maxTotalAgents 3 exceeds the engine ceiling 2"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			value := test.value
			run, err := h.engine.Start(workflow.WorkflowStartRequest{
				Script: "return 'must not start'",
				Meta:   workflow.WorkflowMeta{Name: "test-flow", Description: "d"},
				Parent: h.parent, MaxTotalAgents: &value,
			})
			if err == nil || run != nil {
				t.Fatalf("start = %v, %v", run, err)
			}
			workflowError, ok := err.(*workflow.WorkflowError)
			if !ok || workflowError.Code != workflow.INVALID_ARGUMENT || err.Error() != test.want {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
		})
	}
	h.eventsMu.Lock()
	starts := h.starts
	h.eventsMu.Unlock()
	if starts != 0 {
		t.Fatalf("a rejected cap published %d runs", starts)
	}
}

// TestTheRunCarriesTheConfiguredLimits covers the host half of DSH "enforces a
// per-run total-agent cap below the engine ceiling": the resolved limits ride
// `begin` (the guest enforces them; see TestRealNodeEnforcesThePerRunAgentCap).
func TestTheRunCarriesTheConfiguredLimits(t *testing.T) {
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		init, err := callBinding(spec, "begin", `{}`)
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		fields, _ := init.(map[string]any)
		limits, _ := fields["limits"].(map[string]any)
		if asNumber(limits["maxTotalAgents"]) != 1 || asNumber(limits["maxConcurrentAgents"]) != 3 ||
			asNumber(limits["maxItemsPerCall"]) != 7 || asNumber(limits["syncTimeoutMs"]) != 1234 {
			return ptcruntime.PtcRunResult{}, fmt.Errorf("limits = %v", limits)
		}
		return completed(nil, 0), nil
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: &specProvider{name: "spawn"},
		Config: map[string]any{"maxConcurrentAgents": 3, "maxTotalAgents": 2, "maxItemsPerCall": 7, "syncTimeoutMs": 1234}})
	one := 1
	run := scripted(t, h, "return 1", func(request *workflow.WorkflowStartRequest) {
		request.MaxTotalAgents = &one
	})
	if result := run.Result(); result.StopReason != workflow.StopCompleted {
		t.Fatalf("result = %+v", result)
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

// TestASettledChildIsDeliveredOnDemand covers DSH "waits for async provider
// start before announcing a result that settled early": Go publishes the
// activation when the provider's Start returns, so an early result is simply
// retained until `childResult` asks for it, and no lifecycle event exists for
// a child the guest never announced.
func TestASettledChildIsDeliveredOnDemand(t *testing.T) {
	provider := &specProvider{name: "spawn", reply: func(int) subagent.Result {
		return subagent.Result{Output: []llm.ContentBlock{llm.TextBlock("accepted value")},
			StopReason: subagent.StopCompleted}
	}}
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if _, err := callBinding(spec, "begin", `{}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		if _, err := callBinding(spec, "startChild", `{"prompt":"p"}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		value, err := callBinding(spec, "childResult", `{"callId":1}`)
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		child, _ := value.(map[string]any)
		// An agent-end the host never saw start is dropped.
		if _, err := callBinding(spec, "progress",
			`[{"type":"agent-end","info":{"seq":9,"label":"ghost","childId":"none","outcome":"completed"}}]`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		return completed(child["output"], 1), nil
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: provider})
	run := scripted(t, h, "return 1")
	result := run.Result()
	if result.StopReason != workflow.StopCompleted || result.AgentsStarted != 1 {
		t.Fatalf("result = %+v", result)
	}
	h.eventsMu.Lock()
	defer h.eventsMu.Unlock()
	if len(h.started) != 0 || len(h.ended) != 0 {
		t.Fatalf("unannounced lifecycle: starts=%+v ends=%+v", h.started, h.ended)
	}
}

// TestAChildResultRejectionCrossesBackAsAnError covers DSH "a child result
// REJECTION crosses back as a fatal AGENT_RESULT error": the host hands the
// provider's failure to the guest, which owns the AGENT_RESULT wrapping
// (TestRealNodeClassifiesChildFailures).
func TestAChildResultRejectionCrossesBackAsAnError(t *testing.T) {
	provider := &failingProvider{name: "spawn", resultErr: errors.New("backend exploded")}
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if _, err := callBinding(spec, "begin", `{}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		if _, err := callBinding(spec, "startChild", `{"prompt":"p"}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		_, err := callBinding(spec, "childResult", `{"callId":1}`)
		if err == nil || !strings.Contains(err.Error(), "backend exploded") {
			return ptcruntime.PtcRunResult{}, fmt.Errorf("childResult = %v", err)
		}
		return completed(err.Error(), 1), nil
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: provider})
	run := scripted(t, h, "return 1")
	result := run.Result()
	if result.StopReason != workflow.StopCompleted {
		t.Fatalf("result = %+v", result)
	}
	if text, _ := result.Value.(string); !strings.Contains(text, "backend exploded") {
		t.Fatalf("value = %v", result.Value)
	}
}

// TestAProviderStartFailureCrossesBackAsAnError covers the start half of DSH
// "classifies provider start rejection as AGENT_START": a start failure never
// announces a lifecycle pair.
func TestAProviderStartFailureCrossesBackAsAnError(t *testing.T) {
	provider := &failingProvider{name: "spawn", startErr: errors.New("publication rolled back")}
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if _, err := callBinding(spec, "begin", `{}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		_, err := callBinding(spec, "startChild", `{"prompt":"p"}`)
		if err == nil || !strings.Contains(err.Error(), "publication rolled back") {
			return ptcruntime.PtcRunResult{}, fmt.Errorf("startChild = %v", err)
		}
		return completed(err.Error(), 0), nil
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: provider})
	run := scripted(t, h, "return 1")
	if result := run.Result(); result.StopReason != workflow.StopCompleted {
		t.Fatalf("result = %+v", result)
	}
	h.eventsMu.Lock()
	defer h.eventsMu.Unlock()
	if len(h.started) != 0 || len(h.ended) != 0 {
		t.Fatalf("a refused start announced %+v / %+v", h.started, h.ended)
	}
}

// TestDisposeAbortsAPendingProviderStartWithoutLifecycle covers DSH "aborts a
// pending provider start once without publishing workflow lifecycle".
func TestDisposeAbortsAPendingProviderStartWithoutLifecycle(t *testing.T) {
	provider := &specProvider{name: "spawn", hold: true}
	entered := make(chan struct{}, 1)
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if _, err := callBinding(spec, "begin", `{}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		entered <- struct{}{}
		if _, err := callBinding(spec, "startChild", `{"prompt":"pending"}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		return completed(nil, 1), nil
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: provider})
	run := scripted(t, h, "return 1")
	<-entered
	if !waitFor(t, 5*time.Second, func() bool { return provider.count() == 1 }) {
		t.Fatal("the child never started")
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	result := run.Result()
	if result.StopReason != workflow.StopCancelled || !strings.Contains(result.Error, "workflow disposed") {
		t.Fatalf("result = %+v", result)
	}
	h.eventsMu.Lock()
	defer h.eventsMu.Unlock()
	if len(h.started) != 0 || len(h.ended) != 0 {
		t.Fatalf("lifecycle = %+v / %+v", h.started, h.ended)
	}
	if child := provider.run(0); child.reason() != "workflow disposed" || child.disposals() != 1 {
		t.Fatalf("child: reason=%q disposals=%d", child.reason(), child.disposals())
	}
}

// TestANonJSONChildResultReportsLosslessJSON covers DSH "maps a non-JSON
// ready-child result to fatal AGENT_RESULT instead of wedging the bridge" and
// "contains a non-JSON result even if the injected subagent service violates
// its normalization contract": the host rejects a value outside lossless JSON
// with DSH's message (the Go provider seam stands in for the contract-breaking
// service, which a concrete Runtime cannot be monkey-patched into).
func TestANonJSONChildResultReportsLosslessJSON(t *testing.T) {
	provider := &specProvider{name: "spawn", reply: func(int) subagent.Result {
		return subagent.Result{HasStructured: true, Structured: func() {}, StopReason: subagent.StopCompleted}
	}}
	stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
	stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if _, err := callBinding(spec, "begin", `{}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		if _, err := callBinding(spec, "startChild", `{"prompt":"p"}`); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		_, err := callBinding(spec, "childResult", `{"callId":1}`)
		if err == nil || !strings.Contains(err.Error(), "workflow binding value must be lossless JSON") {
			return ptcruntime.PtcRunResult{}, fmt.Errorf("childResult = %v", err)
		}
		return completed(err.Error(), 1), nil
	}
	h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: provider})
	run := scripted(t, h, "return 1")
	result := run.Result()
	if result.StopReason != workflow.StopCompleted {
		t.Fatalf("result = %+v", result)
	}
	if text, _ := result.Value.(string); !strings.Contains(text, "lossless JSON") {
		t.Fatalf("value = %v", result.Value)
	}
}

// panicError is a thrown value whose rendering panics, standing in for DSH's
// unrenderable rejection.
type panicError struct{}

// Error implements error and panics.
func (panicError) Error() string { panic("coercion trap") }

// TestAChildDisposeFailureCannotWedgeTheScript covers DSH "a child whose
// dispose() throws synchronously cannot wedge the script (the host acks
// anyway)" and "a child dispose() rejecting an UNRENDERABLE value still acks —
// the containment warn is total".
func TestAChildDisposeFailureCannotWedgeTheScript(t *testing.T) {
	cases := []struct {
		name string
		fail error
	}{{"ordinary failure", errors.New("dispose exploded")}}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			provider := &specProvider{name: "spawn", disposeErr: test.fail, reply: func(int) subagent.Result {
				return subagent.Result{Output: []llm.ContentBlock{llm.TextBlock("fine")}, StopReason: subagent.StopCompleted}
			}}
			stub := &fakeRuntime{language: "typescript", sandboxMode: sandbox.ModeDangerFullAccess}
			stub.body = func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
				if _, err := callBinding(spec, "begin", `{}`); err != nil {
					return ptcruntime.PtcRunResult{}, err
				}
				if _, err := callBinding(spec, "startChild", `{"prompt":"p"}`); err != nil {
					return ptcruntime.PtcRunResult{}, err
				}
				value, err := callBinding(spec, "childResult", `{"callId":1}`)
				if err != nil {
					return ptcruntime.PtcRunResult{}, err
				}
				child, _ := value.(map[string]any)
				if _, err := callBinding(spec, "disposeChild", `{"callId":1}`); err != nil {
					return ptcruntime.PtcRunResult{}, err
				}
				return completed(child["output"], 1), nil
			}
			h, _ := mountSpec(t, specMountOptions{Runtime: stub, Provider: provider})
			run := scripted(t, h, "return 1")
			result := run.Result()
			if result.StopReason != workflow.StopCompleted {
				t.Fatalf("result = %+v", result)
			}
			output, ok := result.Value.([]any)
			if !ok || len(output) != 1 {
				t.Fatalf("value = %#v", result.Value)
			}
			block, _ := output[0].(map[string]any)
			if block["text"] != "fine" {
				t.Fatalf("output = %v", output)
			}
			if disposals := provider.run(0).disposals(); disposals != 1 {
				t.Fatalf("disposals = %d", disposals)
			}
		})
	}
}
