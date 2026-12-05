// Acceptance: the bundle's patch rows, mounted through the real Loader over
// a host that provides the base services (spawn subagents, the sandboxed Node
// PTC runtime, the agent loop), resolve to Go implementations, keep
// `workflowEngine` private to the group, and run the `ralph` tool end to end.

package ralphbundle_test

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	ralphbundle "github.com/zeokeel/zeokeel/packages/experimental/ralph-bundle"
	_ "github.com/zeokeel/zeokeel/packages/experimental/tool-ralph"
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
	_ "github.com/zeokeel/zeokeel/packages/workflow/workflow-ptc"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

func mount(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
}

func TestThePatchMountsAndRalphRunsAFreshAgentRound(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("environment: the Node PTC runtime is unavailable: node was not found on PATH")
	}
	cwd := t.TempDir()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(ctx, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	mount(t, ctx, &sandboxpolicy.Plugin{}, map[string]any{"mode": "danger-full-access"})
	mount(t, ctx, subprocesslocal.Plugin{}, nil)
	mount(t, ctx, &sandboxlocal.Plugin{}, map[string]any{})
	mount(t, ctx, &ptcruntimenode.Plugin{LocateNode: func() (string, error) { return node, nil }},
		map[string]any{"executionMode": "per-call"})
	mount(t, ctx, sessionpersistencejsonl.Plugin{}, map[string]any{"root": filepath.Join(cwd, ".sessions")})
	loop, err := agentlooptestkit.MountHarness(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mount(t, ctx, &subagent.Plugin{}, nil)
	mount(t, ctx, &subagentspawninprocess.Plugin{}, map[string]any{"providerName": "spawn"})

	l, _, err := loader.Start(ctx, loader.Options{
		Lookup:   registry.Lookup,
		Builtins: map[string]registry.Factory{"group": loader.NewGroup},
	})
	if err != nil {
		t.Fatal(err)
	}
	entries := []loader.EntryOptions{}
	for _, entry := range ralphbundle.Entries() {
		entries = append(entries, entry)
	}
	if err := l.Mount(entries); err != nil {
		t.Fatal(err)
	}
	ctx.WhenIdle()
	for _, id := range []string{"optional-ralph", "optional-ralph-workflow", "tool-ralph"} {
		entry, err := l.Resolve(id)
		if err != nil || !entry.Active() {
			t.Fatalf("row %s is not active: %v", id, err)
		}
	}
	if unresolved := l.Unresolved(); len(unresolved) != 0 {
		t.Fatalf("unresolved rows: %v", unresolved)
	}
	if engine, ok := cordis.Get(ctx, workflow.Key); ok && engine != nil {
		t.Fatal("the isolated workflowEngine service leaked to the root")
	}

	report := map[string]any{"status": "complete", "summary": "The scoped work is complete.",
		"evidence": []any{"Focused tests pass."}, "nextSteps": []any{}, "blocker": ""}
	adapter := agentlooptestkit.NewMockAdapter(agentlooptestkit.ChunksEntry(
		agentlooptestkit.ToolCallResponse("round-1", subagent.STRUCTURED_OUTPUT_TOOL, report, "")))
	runtime, _ := cordis.Get(ctx, llm.Key)
	if _, err := runtime.RegisterAdapter(ctx, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	parent, err := loop.Create("ralph-parent", &agent.AgentOptions{Provider: "mock", Model: "mock"}, &session.SessionHeaderMeta{Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	result, err := tooltestkit.ExecuteToolFixture(ctx, tools.ToolExecutionInput{
		CallID: "ralph-composition", Name: "ralph", Arguments: json.RawMessage(`{"objective":"Complete the scoped work.","maxRounds":1}`),
		Agent: parent, Signal: context.Background(),
	})
	if err != nil {
		t.Fatal(err)
	}
	output := ""
	for _, block := range result.Content {
		output += block.Text
	}
	if result.IsError || !strings.Contains(output, "Ralph worker reported completion after 1 round.") {
		t.Fatalf("result = %v %s", result.IsError, output)
	}
}
