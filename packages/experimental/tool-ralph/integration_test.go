// Port of DSH packages/experimental/tool-ralph/tests/integration.spec.ts: the
// `ralph` tool over the real `spawn` provider, the real agent loop with a
// scripted model adapter, and the real sandboxed PTC workflow engine running
// the fixed script on the host's Node. Skipped with an environment reason when
// the host has no `node` (D9/D21).

package toolralph_test

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	toolralph "github.com/zeokeel/zeokeel/packages/experimental/tool-ralph"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	ptcruntimenode "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime-node"
	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	subagentspawninprocess "github.com/zeokeel/zeokeel/packages/subagent/subagent-spawn-in-process"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
	"github.com/zeokeel/zeokeel/packages/workflow/workflow"
	workflowptc "github.com/zeokeel/zeokeel/packages/workflow/workflow-ptc"
)

func requireNode(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("environment: the Node PTC runtime is unavailable: node was not found on PATH")
	}
}

// realStack is the shipped Ralph execution stack around one scripted model.
type realStack struct {
	ctx     cordis.Context
	adapter *agentlooptestkit.MockAdapter
	parent  agent.Agent
	agents  *agent.AgentRegistry
	cwd     string
}

// mountRalph mounts the real spawn + sandboxed PTC stack (DSH `mountRalph`).
func mountRalph(t *testing.T, config map[string]any, entries ...agentlooptestkit.ScriptEntry) *realStack {
	t.Helper()
	requireNode(t)
	// The directory is registered first so it outlives the context's cleanup.
	cwd := t.TempDir()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(ctx, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	mountPlugin(t, ctx, &sandboxpolicy.Plugin{}, map[string]any{"mode": "danger-full-access"})
	mountPlugin(t, ctx, subprocesslocal.Plugin{}, nil)
	mountPlugin(t, ctx, &sandboxlocal.Plugin{}, map[string]any{})
	mountPlugin(t, ctx, &ptcruntimenode.Plugin{LocateNode: func() (string, error) {
		return exec.LookPath("node")
	}}, map[string]any{"executionMode": "per-call"})
	mountPlugin(t, ctx, sessionpersistencejsonl.Plugin{}, map[string]any{"root": filepath.Join(cwd, ".sessions")})
	loop, err := agentlooptestkit.MountHarness(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mountPlugin(t, ctx, &subagent.Plugin{}, nil)
	mountPlugin(t, ctx, &subagentspawninprocess.Plugin{}, map[string]any{"providerName": "spawn"})
	mountPlugin(t, ctx, &workflowptc.Plugin{}, map[string]any{})
	mountPlugin(t, ctx, &toolralph.Plugin{}, config)
	adapter := agentlooptestkit.NewMockAdapter(entries...)
	runtime, _ := cordis.Get(ctx, llm.Key)
	if _, err := runtime.RegisterAdapter(ctx, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	parent, err := loop.Create("ralph-parent", &agent.AgentOptions{Provider: "mock", Model: "mock"},
		&session.SessionHeaderMeta{Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	agents, _ := cordis.Get(ctx, agent.Key)
	return &realStack{ctx: ctx, adapter: adapter, parent: parent, agents: agents, cwd: cwd}
}

func (s *realStack) execute(t *testing.T, arguments string, signal context.Context) tools.ToolExecutionResult {
	t.Helper()
	if signal == nil {
		signal = context.Background()
	}
	result, err := tooltestkit.ExecuteToolFixture(s.ctx, tools.ToolExecutionInput{
		CallID: "ralph-integration", Name: "ralph", Arguments: json.RawMessage(arguments), Agent: s.parent, Signal: signal,
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func structured(callID string, report string) agentlooptestkit.ScriptEntry {
	var value any
	_ = json.Unmarshal([]byte(report), &value)
	return agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse(callID, subagent.STRUCTURED_OUTPUT_TOOL, value, ""))
}

func requestText(options *llm.GenerateOptions) string {
	encoded, _ := json.Marshal(options.Messages)
	return string(encoded)
}

func TestUsesDistinctEmptySeedChildrenSharedCwdAndOnlyThePriorBoundedHandoff(t *testing.T) {
	first := `{"status":"continue","summary":"ROUND_ONE_HANDOFF","evidence":["Created migration-a.ts."],"nextSteps":["Finish migration-b.ts."],"blocker":""}`
	final := `{"status":"complete","summary":"Both migration slices are complete.","evidence":["Focused migration tests pass."],"nextSteps":[],"blocker":""}`
	s := mountRalph(t, map[string]any{"maxRounds": 2},
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("PARENT_HISTORY_MARKER")),
		structured("round-1", first), structured("round-2", final))
	if err := s.parent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("PARENT_PROMPT_MARKER")},
		llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		for _, event := range s.parent.Session().Events() {
			if event.Type == session.EventTurnEnd {
				return true
			}
		}
		return false
	})
	var mu sync.Mutex
	var phases []string
	var children []agent.Agent
	if _, err := workflow.OnPhase(s.ctx, func(_ workflow.WorkflowRunInfo, title string) error {
		mu.Lock()
		phases = append(phases, title)
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// DSH captures children on `subagent/start`, which the provider emits
	// synchronously while the child is registered; `workflow/agent-start`
	// arrives later over the program's progress channel, when a fast round's
	// child may already be gone from the registry.
	if _, err := scope.On(s.ctx, subagent.EventStart, func(args []cordis.Value) cordis.EventResult {
		info, ok := args[0].(subagent.RunInfo)
		if !ok {
			return cordis.Continue()
		}
		child, found := s.agents.Get(info.ID)
		if !found {
			t.Errorf("subagent/start for an unregistered child %s", info.ID)
			return cordis.Continue()
		}
		mu.Lock()
		children = append(children, child)
		mu.Unlock()
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	result := s.execute(t, `{"objective":"Complete both migration slices.","maxRounds":2}`, nil)
	if result.IsError || !strings.Contains(text(result), "Ralph worker reported completion after 2 rounds.") {
		t.Fatalf("result = %s", text(result))
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(phases, ",") != "Fresh-agent rounds" {
		t.Fatalf("phases = %v", phases)
	}
	if len(children) != 2 || children[0].ID() == children[1].ID() {
		t.Fatalf("children = %d", len(children))
	}
	for _, child := range children {
		header := child.Session().Header()
		if header.Cwd != s.cwd || header.ParentSession != s.parent.ID() || header.IsSeeded ||
			child.Session().InheritedEventCount() != 0 {
			t.Fatalf("child header = %+v", header)
		}
		if _, live := s.agents.Get(child.ID()); live {
			t.Fatalf("child %s is still live", child.ID())
		}
	}
	requests := s.adapter.Requests()
	if len(requests) != 3 {
		t.Fatalf("requests = %d", len(requests))
	}
	firstChild, secondChild := requestText(requests[1]), requestText(requests[2])
	for _, marker := range []string{"PARENT_PROMPT_MARKER", "PARENT_HISTORY_MARKER"} {
		if strings.Contains(firstChild, marker) || strings.Contains(secondChild, marker) {
			t.Fatalf("a child saw %s", marker)
		}
	}
	if strings.Contains(firstChild, "ROUND_ONE_HANDOFF") || !strings.Contains(secondChild, "ROUND_ONE_HANDOFF") {
		t.Fatal("the handoff did not cross exactly one round boundary")
	}
}

func TestReportsTheFailedRoundAndLastGoodHandoffWhenAChildFails(t *testing.T) {
	first := `{"status":"continue","summary":"ROUND_ONE_HANDOFF","evidence":["Created migration-a.ts."],"nextSteps":["Finish migration-b.ts."],"blocker":""}`
	s := mountRalph(t, map[string]any{"maxRounds": 2},
		structured("round-1", first),
		agentlooptestkit.ChunksEntry(agentlooptestkit.MaxTokensResponse("unfinished child output")))
	var mu sync.Mutex
	var childIDs []session.SessionID
	if _, err := workflow.OnAgentStart(s.ctx, func(_ workflow.WorkflowRunInfo, info workflow.WorkflowAgentInfo) error {
		mu.Lock()
		childIDs = append(childIDs, info.ChildID)
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	result := s.execute(t, `{"objective":"Complete both migration slices.","maxRounds":2}`, nil)
	output := text(result)
	if !result.IsError || !strings.Contains(output, "Ralph round 2 child failed before producing a structured report.") ||
		!strings.Contains(output, "Last successful handoff:") || !strings.Contains(output, "ROUND_ONE_HANDOFF") {
		t.Fatalf("result = %s", output)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(childIDs) != 2 {
		t.Fatalf("children = %v", childIDs)
	}
	for _, id := range childIDs {
		if _, live := s.agents.Get(id); live {
			t.Fatalf("child %s is still live", id)
		}
	}
}

func TestEnforcesTheFixedScript(t *testing.T) {
	cases := []struct {
		name          string
		report        string
		config        map[string]any
		expectedError bool
		expectedText  string
	}{
		{"blocked", `{"status":"blocked","summary":"External authorization is required.","evidence":["The local implementation is ready."],"nextSteps":["Continue after authorization."],"blocker":"The required external authorization is unavailable."}`,
			map[string]any{"maxRounds": 2}, false, "Ralph worker reported a blocker after 1 round."},
		{"budget-limited", `{"status":"continue","summary":"One slice is complete.","evidence":["The first focused test passes."],"nextSteps":["Implement the remaining slice."],"blocker":""}`,
			map[string]any{"maxRounds": 1}, false, "Ralph reached its 1 round limit; the worker reported work remaining."},
		{"unnormalized report", `{"status":"continue","summary":" padded summary ","evidence":["A focused test passes."],"nextSteps":["Continue implementation."],"blocker":""}`,
			map[string]any{"maxRounds": 1}, true, "summary must be non-empty and normalized"},
		{"invalid continuing report", `{"status":"continue","summary":"Work remains.","evidence":["A focused test passes."],"nextSteps":[],"blocker":""}`,
			map[string]any{"maxRounds": 1}, true, "a continuing Ralph report needs nextSteps and an empty blocker"},
		{"oversized report", `{"status":"continue","summary":"` + strings.Repeat("x", 300) + `","evidence":["A focused test passes."],"nextSteps":["Continue implementation."],"blocker":""}`,
			map[string]any{"maxRounds": 1, "maxHandoffChars": 100}, true, "Ralph round report exceeds maxHandoffChars"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := mountRalph(t, c.config, structured("round-report", c.report))
			result := s.execute(t, `{"objective":"Complete the scoped work.","maxRounds":`+mustJSON(c.config["maxRounds"])+`}`, nil)
			if result.IsError != c.expectedError || !strings.Contains(text(result), c.expectedText) {
				t.Fatalf("result = %v %s", result.IsError, text(result))
			}
		})
	}
}

func TestCancelsTheSandboxedProcessAndFreshChildToQuiescence(t *testing.T) {
	s := mountRalph(t, map[string]any{"maxRounds": 2}, agentlooptestkit.HangEntry())
	var mu sync.Mutex
	var children []session.SessionID
	var outcomes []string
	started := make(chan struct{}, 1)
	if _, err := workflow.OnAgentStart(s.ctx, func(_ workflow.WorkflowRunInfo, info workflow.WorkflowAgentInfo) error {
		if _, live := s.agents.Get(info.ChildID); live {
			mu.Lock()
			children = append(children, info.ChildID)
			mu.Unlock()
			select {
			case started <- struct{}{}:
			default:
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := workflow.OnAgentEnd(s.ctx, func(_ workflow.WorkflowRunInfo, info workflow.WorkflowAgentEndInfo) error {
		mu.Lock()
		outcomes = append(outcomes, info.Outcome)
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	pending := make(chan tools.ToolExecutionResult, 1)
	go func() { pending <- s.execute(t, `{"objective":"Keep working until cancelled.","maxRounds":2}`, signal) }()
	select {
	case <-started:
	case result := <-pending:
		t.Fatalf("Ralph settled before its child started: %s", text(result))
	case <-time.After(60 * time.Second):
		t.Fatal("the child never started")
	}
	cancel()
	result := <-pending
	if !result.IsError || !strings.Contains(text(result), "Ralph workflow was cancelled") ||
		info(result) != (tools.ToolErrorInfo{Name: "AbortError", Code: "ABORTED"}) {
		t.Fatalf("result = %s %+v", text(result), info(result))
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(outcomes, ",") != "cancelled" {
		t.Fatalf("outcomes = %v", outcomes)
	}
	if _, live := s.agents.Get(children[0]); live {
		t.Fatal("the cancelled child is still live")
	}
}
