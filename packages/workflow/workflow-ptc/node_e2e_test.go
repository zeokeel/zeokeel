// Real-Node end-to-end tests: the DSH guest module runs inside the mounted PTC
// Node runtime, executes a real workflow script (phase/log/parallel/pipeline
// and one `agent()` child through the real subagent seam), and returns its
// JSON value; and an unparseable body is rejected host-side by the user's Node
// before the runtime starts. Skipped with an environment reason when the host
// `node` is absent (D9/D21: the product stays strict about its engines range).

package workflowptc_test

import (
	"errors"
	"os/exec"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	ptcruntimenode "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime-node"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	"github.com/zeokeel/zeokeel/packages/workflow/workflow"
	"github.com/zeokeel/zeokeel/packages/workflow/workflow-ptc"
)

// requireNodeRuntime skips when the host has no Node at all. DSH's engines
// range stays strict in production (D9, pinned by ptc-runtime-node's
// TestNodeVersionRequirement); like ptc-runtime-node's own suite this suite
// relaxes only the version gate, so a development Node runs the same runtime.
func requireNodeRuntime(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skipf("environment: the Node PTC runtime is unavailable: node was not found on PATH")
	}
}

// nodeEngineOptions configures one Node-runtime composition.
type nodeEngineOptions struct {
	// Provider is registered as the child backend (defaults to a stub that
	// reports "child text").
	Provider subagent.Provider
	// Config is the engine config.
	Config map[string]any
}

// mountNodeEngine composes the real Node PTC runtime under this package's
// engine and returns the composed root with the engine and a fresh parent.
func mountNodeEngine(t *testing.T) (cordis.Context, workflow.WorkflowEngine, agent.Agent) {
	t.Helper()
	return mountNodeEngineWith(t, nodeEngineOptions{})
}

// mountNodeEngineWith is mountNodeEngine with a caller-selected provider and
// config.
func mountNodeEngineWith(t *testing.T, options nodeEngineOptions) (cordis.Context, workflow.WorkflowEngine, agent.Agent) {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(ctx, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatalf("dependencies: %v", err)
	}
	mountPlugin(t, ctx, &sandboxpolicy.Plugin{}, map[string]any{"mode": "danger-full-access"})
	mountPlugin(t, ctx, &subagent.Plugin{}, map[string]any{"maxDepth": 3, "maxActiveSubagents": 4})
	provider := options.Provider
	if provider == nil {
		provider = &stubProvider{result: subagent.Result{
			Output: []llm.ContentBlock{llm.TextBlock("child text")}, StopReason: subagent.StopCompleted,
		}}
	}
	// The Node PTC provider injects the process and sandbox providers
	// (MountDependencies already mounted the local filesystem).
	mountPlugin(t, ctx, subprocesslocal.Plugin{}, nil)
	mountPlugin(t, ctx, &sandboxlocal.Plugin{}, map[string]any{})
	subs, _ := cordis.Get(ctx, subagent.Key)
	if _, err := subs.RegisterProvider(provider); err != nil {
		t.Fatalf("register provider: %v", err)
	}
	// DSH's engines range stays strict in production (D9); a development Node
	// older than that range still runs the same runtime, so the suite relaxes
	// only the version gate (as ptc-runtime-node's own suite does).
	mountPlugin(t, ctx, &ptcruntimenode.Plugin{LocateNode: func() (string, error) {
		return exec.LookPath("node")
	}}, map[string]any{"executionMode": "per-call"})
	loop, err := agentlooptestkit.MountHarness(ctx)
	if err != nil {
		t.Fatalf("agent loop: %v", err)
	}
	var config cordis.Value
	if options.Config != nil {
		config = options.Config
	}
	mountPlugin(t, ctx, &workflowptc.Plugin{}, config)
	engine, _ := cordis.Get(ctx, workflow.Key)
	parent, err := loop.Create("workflow-node-parent", &agent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatalf("create parent: %v", err)
	}
	return ctx, engine, parent
}

func TestRealNodeWorkflowGuest(t *testing.T) {
	requireNodeRuntime(t)
	ctx, engine, parent := mountNodeEngine(t)
	var phases, logs []string
	var started []workflow.WorkflowAgentInfo
	if _, err := workflow.OnPhase(ctx, func(_ workflow.WorkflowRunInfo, title string) error {
		phases = append(phases, title)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := workflow.OnLog(ctx, func(_ workflow.WorkflowRunInfo, message string) error {
		logs = append(logs, message)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := workflow.OnAgentStart(ctx, func(_ workflow.WorkflowRunInfo, info workflow.WorkflowAgentInfo) error {
		started = append(started, info)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	script := `phase('scan')
log('starting')
const text = await agent('review the diff', { phase: 'scan', label: 'reviewer' })
const doubled = await parallel([async () => 1, async () => 2])
const piped = await pipeline([1, 2], async (value) => value * 2, async (value) => value + 1)
const broken = await parallel([async () => { throw new Error('expected item failure') }])
return { text, doubled, piped, broken, args: args.value }`
	run, err := engine.Start(workflow.WorkflowStartRequest{
		Script: script,
		Meta: workflow.WorkflowMeta{Name: "review", Description: "node guest journey",
			Phases: []workflow.WorkflowPhase{{Title: "scan"}}},
		Args:   map[string]any{"value": 7},
		Parent: parent,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	result := run.Result()
	if result.StopReason != workflow.StopCompleted {
		t.Fatalf("result = %+v", result)
	}
	value, ok := result.Value.(map[string]any)
	if !ok {
		t.Fatalf("value = %#v", result.Value)
	}
	if value["text"] != "child text" || value["args"] != float64(7) {
		t.Fatalf("value = %v", value)
	}
	doubled, _ := value["doubled"].([]any)
	if len(doubled) != 2 || doubled[0] != float64(1) || doubled[1] != float64(2) {
		t.Fatalf("doubled = %v", value["doubled"])
	}
	piped, _ := value["piped"].([]any)
	if len(piped) != 2 || piped[0] != float64(3) || piped[1] != float64(5) {
		t.Fatalf("piped = %v", value["piped"])
	}
	broken, _ := value["broken"].([]any)
	if len(broken) != 1 || broken[0] != nil {
		t.Fatalf("a throwing thunk must map to null: %v", value["broken"])
	}
	if result.AgentsStarted != 1 {
		t.Fatalf("agentsStarted = %d", result.AgentsStarted)
	}
	if len(phases) != 1 || phases[0] != "scan" || len(logs) != 1 || logs[0] != "starting" {
		t.Fatalf("phases = %v logs = %v", phases, logs)
	}
	if len(started) != 1 || started[0].Label != "reviewer" || started[0].Phase != "scan" {
		t.Fatalf("agent starts = %+v", started)
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	// A script that throws inside the guest reports an error result with its
	// own code when it is a WorkflowError.
	failed, err := engine.Start(workflow.WorkflowStartRequest{
		Script: "await agent('x', { effort: 'high' })\nreturn 1",
		Meta:   workflow.WorkflowMeta{Name: "bad-option", Description: "deferred option"},
		Parent: parent,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	settled := failed.Result()
	if settled.StopReason != workflow.StopError || settled.ErrorCode != workflow.UNSUPPORTED_OPTION {
		t.Fatalf("failed = %+v", settled)
	}
	if !strings.Contains(settled.Error, `agent() option "effort" is deferred`) {
		t.Fatalf("error = %q", settled.Error)
	}
}

// TestRealNodeRejectsAnUnparseableBodyBeforeTheRun is DSH's host-side
// pre-check (tests/workflow-ptc.spec.ts: "start() throws synchronously for …
// an unparseable body"), now run through the user's Node instead of the host
// process: the body is compiled before any run exists.
func TestRealNodeRejectsAnUnparseableBodyBeforeTheRun(t *testing.T) {
	requireNodeRuntime(t)
	ctx, engine, parent := mountNodeEngine(t)
	var published int
	if _, err := workflow.OnStart(ctx, func(workflow.WorkflowRunInfo) error {
		published++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	run, err := engine.Start(workflow.WorkflowStartRequest{
		Script: "return (((",
		Meta:   workflow.WorkflowMeta{Name: "review", Description: "unparseable"},
		Parent: parent,
	})
	if err == nil || run != nil {
		t.Fatalf("start = %v, %v", run, err)
	}
	workflowError, ok := err.(*workflow.WorkflowError)
	if !ok || workflowError.Code != workflow.SCRIPT_PARSE || !workflowError.Fatal {
		t.Fatalf("error = %#v", err)
	}
	// DSH's message interpolates `String(error)` from the same compilation.
	const prefix = "workflow script does not parse: SyntaxError: "
	if !strings.HasPrefix(err.Error(), prefix) || !strings.Contains(err.Error(), "Unexpected token") {
		t.Fatalf("message = %q (want the %q prefix)", err.Error(), prefix)
	}
	if published != 0 {
		t.Fatalf("workflow/start fired %d times", published)
	}
	// A top-level `return` is valid only inside DSH's async wrapper, so the
	// pre-check compiles the wrapper: a real script still starts and completes.
	accepted, err := engine.Start(workflow.WorkflowStartRequest{
		Script: "return 41 + 1",
		Meta:   workflow.WorkflowMeta{Name: "review", Description: "parseable"},
		Parent: parent,
	})
	if err != nil || accepted == nil {
		t.Fatalf("start = %v, %v", accepted, err)
	}
	settled := accepted.Result()
	if settled.StopReason != workflow.StopCompleted || settled.Value != float64(42) {
		t.Fatalf("result = %+v", settled)
	}
	if published != 1 {
		t.Fatalf("workflow/start fired %d times", published)
	}
	if err := accepted.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

// TestRealNodeEnforcesThePerRunAgentCap is DSH's "enforces a per-run
// total-agent cap below the engine ceiling" end to end: the guest counts the
// `agent()` calls and the second one fails fatally with the cap's message.
func TestRealNodeEnforcesThePerRunAgentCap(t *testing.T) {
	requireNodeRuntime(t)
	ctx, engine, parent := mountNodeEngineWith(t, nodeEngineOptions{Config: map[string]any{"maxTotalAgents": 2}})
	one := 1
	run, err := engine.Start(workflow.WorkflowStartRequest{
		Script: "await agent('first'); await agent('second'); return 'unreachable'",
		Meta:   workflow.WorkflowMeta{Name: "capped", Description: "per-run cap"},
		Parent: parent, MaxTotalAgents: &one,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	result := run.Result()
	if result.StopReason != workflow.StopError || result.AgentsStarted != 1 {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(result.Error, "total agent cap (1)") {
		t.Fatalf("error = %q", result.Error)
	}
	if err := run.Dispose(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	_ = ctx
}

// TestRealNodeClassifiesChildFailures is DSH's "classifies provider start
// rejection as AGENT_START" and "a child result REJECTION crosses back as a
// fatal AGENT_RESULT error" with the real guest doing the wrapping.
func TestRealNodeClassifiesChildFailures(t *testing.T) {
	requireNodeRuntime(t)
	script := "try { await agent('p'); return 'unreachable' } catch (e) { return { name: e.name, code: e.code, fatal: e.fatal, message: e.message } }"
	cases := []struct {
		name     string
		provider subagent.Provider
		code     string
		fragment string
	}{
		{"start rejection", &failingProvider{name: "spawn", startErr: errors.New("publication rolled back")},
			"AGENT_START", "publication rolled back"},
		{"result rejection", &failingProvider{name: "spawn", resultErr: errors.New("backend exploded")},
			"AGENT_RESULT", "backend exploded"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			ctx, engine, parent := mountNodeEngineWith(t, nodeEngineOptions{Provider: test.provider})
			run, err := engine.Start(workflow.WorkflowStartRequest{
				Script: script,
				Meta:   workflow.WorkflowMeta{Name: "classified", Description: "child failure classes"},
				Parent: parent,
			})
			if err != nil {
				t.Fatalf("start: %v", err)
			}
			result := run.Result()
			if result.StopReason != workflow.StopCompleted {
				t.Fatalf("result = %+v", result)
			}
			value, ok := result.Value.(map[string]any)
			if !ok || value["code"] != test.code || value["name"] != "WorkflowError" || value["fatal"] != true {
				t.Fatalf("value = %#v", result.Value)
			}
			message, _ := value["message"].(string)
			if !strings.Contains(message, test.fragment) {
				t.Fatalf("message = %q", message)
			}
			if err := run.Dispose(); err != nil {
				t.Fatalf("dispose: %v", err)
			}
			_ = ctx
		})
	}
}
