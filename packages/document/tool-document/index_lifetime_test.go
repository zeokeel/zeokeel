// Go-only output-lifetime cases: a conversion made by a subagent belongs to the
// root Session of its subagent tree, and a caller whose tree root is already
// gone owns its output itself.
//
// DSH's equivalents (tests/tool-document.spec.ts, "output lifetime") provide a
// fake `subagents` service whose `rootOf` maps one Agent to another. The Go
// `subagents` service is a concrete type, so these cases run the real subagent
// runtime, its real in-process spawn provider and the real output store: only
// the model adapter is scripted, and a gate holds the child's turn so it is
// live while the conversion runs.

package tooldocument

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	subagentspawninprocess "github.com/zeokeel/zeokeel/packages/subagent/subagent-spawn-in-process"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// treeHost is a real-loop composition with the real subagent runtime and the
// Office tools.
type treeHost struct {
	root      cordis.Context
	agents    *agent.AgentRegistry
	subagents *subagent.Runtime
	service   *tools.ToolsService
	adapter   *scriptedLoopAdapter
	workspace string
}

// newTreeHost mounts the composition. The adapter's gate must be set before a
// child starts when the case needs the child to stay live.
func newTreeHost(t *testing.T) *treeHost {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := agentlooptestkit.MountHarness(root); err != nil {
		t.Fatal(err)
	}
	mustPlugin(t, root, &subagent.Plugin{}, map[string]any{"maxDepth": 2, "maxActiveSubagents": 4})
	mustPlugin(t, root, &subagentspawninprocess.Plugin{}, nil)
	directory := workspace(t)
	adapter := newScriptedLoopAdapter(agentlooptestkit.TextResponse("done"))
	adapter.registerFor(t, root)
	mountOfficeServices(t, root, directory)
	agents, ok := root.Get(agent.Key)
	if !ok {
		t.Fatal("no agents service")
	}
	runtime, ok := root.Get(subagent.Key)
	if !ok {
		t.Fatal("no subagents service")
	}
	service, ok := root.Get(tools.Key)
	if !ok {
		t.Fatal("no tools service")
	}
	return &treeHost{root: root, agents: agents, subagents: runtime, service: service, adapter: adapter, workspace: directory}
}

// createAgent creates one production Agent owned by the case.
func (h *treeHost) createAgent(t *testing.T, id session.SessionID) *agent.AgentHandle {
	t.Helper()
	handle, err := h.agents.Create(h.root, agent.CreateAgentOptions{
		SessionID:    id,
		Meta:         &agent.CreateAgentMeta{Cwd: h.workspace},
		AgentOptions: &agent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = handle.Dispose() })
	return handle
}

// convert runs `document_convert` for one Agent and returns the stored file.
func (h *treeHost) convert(t *testing.T, who agent.Agent, input, format string) string {
	t.Helper()
	definition, err := h.service.Get(ToolConvert, nil)
	if err != nil || definition == nil {
		t.Fatalf("%s: %v", ToolConvert, err)
	}
	raw := mustMarshal(t, map[string]any{"input": input, "format": format})
	returned, err := definition.Execute(raw, &tools.ToolExecution{Name: ToolConvert, Signal: context.Background(), Agent: who})
	if err != nil {
		t.Fatal(err)
	}
	value, ok := returned.(OfficeFileValue)
	if !ok {
		t.Fatalf("%T", returned)
	}
	return value.File
}

// waitFor polls until the condition holds or the deadline passes.
func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		if condition() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// exists reports whether a path is present.
func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// TestKeepsASubagentConversionUntilTheRootSessionIsDisposed covers DSH "keeps a
// subagent conversion until the root Session of its tree is disposed": the file
// survives the child's disposal and leaves with the root Session.
func TestKeepsASubagentConversionUntilTheRootSessionIsDisposed(t *testing.T) {
	host := newTreeHost(t)
	host.adapter.gate = make(chan struct{})
	rootHandle := host.createAgent(t, "owner-root")
	writeWorkspaceFile(t, host.workspace, "report.docx", []byte("PK\x03\x04office"))
	started, err := host.subagents.StartActivation(subagent.ActivationSpec{
		Provider: "spawn", Label: "convert", Prompt: []llm.ContentBlock{llm.TextBlock("convert the deck")},
		Parent: rootHandle.Agent, Signal: context.Background(), Delivery: subagent.DeliveryCaller,
	})
	if err != nil {
		t.Fatal(err)
	}
	child, live := host.agents.Get(started.ChildID)
	if !live {
		t.Fatal("the child Agent is not live")
	}
	// The tree root is the parent the conversion is attributed to.
	if caller, err := host.subagents.RootOf(child); err != nil || caller.ID() != rootHandle.Agent.ID() {
		t.Fatalf("tree root = %v, %v", caller, err)
	}
	file := host.convert(t, child, "report.docx", "txt")
	if !exists(file) {
		t.Fatalf("the conversion stored no file: %q", file)
	}
	// The output store keeps the file under the root Session's own directory:
	// a conversion the root makes itself lands beside it.
	rootFile := host.convert(t, rootHandle.Agent, "report.docx", "txt")
	ownerOf := func(path string) string { return filepath.Dir(filepath.Dir(path)) }
	if ownerOf(file) != ownerOf(rootFile) {
		t.Fatalf("the subagent output %q is not under the root's owner directory of %q", file, rootFile)
	}
	// Disposing the child alone must not release the root's output.
	if err := started.Dispose(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the child Agent to leave", func() bool { _, live := host.agents.Get(started.ChildID); return !live })
	if !exists(file) {
		t.Fatal("disposing the child removed the root-owned output")
	}
	// The root Session ends the conversation: its outputs leave.
	if err := rootHandle.Dispose(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the root-owned output to be released", func() bool { return !exists(file) })
}

// TestGivesAConversionToTheCallingSessionWithoutALiveTreeRoot covers DSH "gives
// a conversion to the calling Session when its tree root is no longer live": a
// delegated Agent with no runtime owner owns its output itself.
func TestGivesAConversionToTheCallingSessionWithoutALiveTreeRoot(t *testing.T) {
	host := newTreeHost(t)
	writeWorkspaceFile(t, host.workspace, "report.docx", []byte("PK\x03\x04office"))
	handle, err := host.agents.Create(host.root, agent.CreateAgentOptions{
		SessionID:    "ownerless-child",
		Meta:         &agent.CreateAgentMeta{Cwd: host.workspace, Origin: session.OriginSubagent},
		AgentOptions: &agent.AgentOptions{Provider: "mock", Model: "mock"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// No activation owns this delegated Agent, so the tree has no live root.
	if _, err := host.subagents.RootOf(handle.Agent); err == nil {
		t.Fatal("an unowned delegated Agent resolved a tree root")
	}
	file := host.convert(t, handle.Agent, "report.docx", "txt")
	if !exists(file) {
		t.Fatalf("the conversion stored no file: %q", file)
	}
	if err := handle.Dispose(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the caller-owned output to be released", func() bool { return !exists(file) })
}
