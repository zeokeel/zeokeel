// Ports of the DSH tests/agent-instructions.spec.ts cases that run a real file
// tool through `executeToolFixture` (the tool pipeline plus tool-fs `read`),
// including the `tools/post-execute` blocking and value-replacement cases.

package agentinstructions

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	toolfs "github.com/zeokeel/zeokeel/packages/fs/tool-fs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

// newToolBench mounts DSH's `mountFileToolsAndAgentInstructions` services:
// sessions, projections, the system-prompt registry, the tool runtime, the
// native root registry, the selected provider, tool-fs, the working-directory
// fixture, the agent registry, and the plugin.
func newToolBench(t *testing.T, kind fsKind, cfg map[string]any) *bench {
	t.Helper()
	b := &bench{t: t, root: cordis.Root()}
	t.Cleanup(func() { _ = b.root.DisposeAll() })
	for _, plugin := range []cordis.Plugin{
		session.Plugin{}, sessionprojection.Plugin{}, &systemprompt.Plugin{}, &tools.Plugin{}, toolregistrynative.Plugin{},
	} {
		if _, err := mountPlugin(b.root, plugin, nil); err != nil {
			t.Fatalf("%s: %v", plugin.Name(), err)
		}
	}
	if kind == fsRecording {
		b.fs = newRecordingFS()
		if _, err := b.root.Provide(fs.Key, fs.FileSystem(b.fs)); err != nil {
			t.Fatal(err)
		}
	}
	if kind != fsRecording {
		if _, err := mountPlugin(b.root, fslocal.Plugin{}, map[string]any{"cwd": string(filepath.Separator)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := mountPlugin(b.root, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": string(filepath.Separator)}); err != nil {
		t.Fatalf("working-directory: %v", err)
	}
	if _, err := mountPlugin(b.root, &toolfs.Plugin{}, nil); err != nil {
		t.Fatalf("tool-fs: %v", err)
	}
	agents, err := agenttest.Mount(b.root)
	if err != nil {
		t.Fatal(err)
	}
	b.agents = agents
	b.sessions, _ = cordis.Get(b.root, session.Key)
	b.fiber, err = mountPlugin(b.root, &Plugin{Ensure: headerCwd}, cfg)
	if err != nil {
		t.Fatalf("agent-instructions: %v", err)
	}
	return b
}

// read runs the real tool-fs `read` through the tool pipeline
// (DSH `executeToolFixture`).
func (b *bench) read(agent coreagent.Agent, path string) tools.ToolExecutionResult {
	b.t.Helper()
	args, err := json.Marshal(map[string]string{"file_path": path})
	if err != nil {
		b.t.Fatal(err)
	}
	result, err := tooltestkit.ExecuteToolFixture(b.root, tools.ToolExecutionInput{
		CallID: llm.ToolCallID("read:" + path), Name: "read", Arguments: args, Agent: agent, Signal: context.Background(),
	})
	if err != nil {
		b.t.Fatalf("execute read %s: %v", path, err)
	}
	return result
}

// readFixture runs `executeToolFixture` for an arbitrary tool.
func (b *bench) readFixture(agent coreagent.Agent, name, callID string, arguments map[string]any) tools.ToolExecutionResult {
	b.t.Helper()
	encoded, err := json.Marshal(arguments)
	if err != nil {
		b.t.Fatal(err)
	}
	result, err := tooltestkit.ExecuteToolFixture(b.root, tools.ToolExecutionInput{
		CallID: llm.ToolCallID(callID), Name: name, Arguments: encoded, Agent: agent, Signal: context.Background(),
	})
	if err != nil {
		b.t.Fatalf("execute %s: %v", name, err)
	}
	return result
}

// TestRetainsVisibleBaselineAfterPluginRemount is the DSH case "retains a
// visible baseline after a plugin remount".
func TestRetainsVisibleBaselineAfterPluginRemount(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "repo rule")
	write(t, filepath.Join(root, "file.txt"), "hello")
	b := newToolBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	b.composeBaselinePrefix(agent)

	// Hot remount over the live session: the durable baseline remains visible,
	// so the fresh mount does not append a duplicate.
	b.remount(config(65536))
	b.composeBaselinePrefix(agent)
	expectEqual(t, len(baselines(t, agent.Session())), 1)

	write(t, filepath.Join(root, "AGENTS.md"), "updated repo rule")
	result := b.read(agent, "file.txt")
	if result.IsError {
		t.Fatal(result)
	}
	pending := b.pending(agent)
	changes := changesOf(t, pending)
	if len(changes) != 1 || changes[0].Action != ActionReplace || changes[0].Scope != sk(".", "AGENTS.md") || changes[0].Path != "AGENTS.md" {
		t.Fatalf("changes %+v", changes)
	}
}

// TestPreservesDownstreamCanonicalValueReplacement is the DSH case "preserves a
// downstream canonical value replacement while queuing workspace context
// separately".
func TestPreservesDownstreamCanonicalValueReplacement(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "nested package rule")
	write(t, filepath.Join(root, "pkg", "deep", "file.txt"), "hello")
	b := newToolBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	downstream := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("downstream context")}, llm.MessageSource{Kind: "downstream", Raw: []byte(`{"kind":"downstream"}`)})
	replacement := map[string]any{
		"path":       "pkg/deep/file.txt",
		"offset":     1,
		"lines":      []any{map[string]any{"number": 1, "text": "downstream replacement"}},
		"totalLines": 1,
	}
	if _, err := tools.OnPostExecute(b.root, func(_ context.Context, _ *tools.ToolExecution, _ tools.ToolExecutionResult, _ func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		return tools.PostToolDecision{
			Kind: tools.DecisionAccept, Value: replacement, HasValue: true,
			AdditionalContexts: []llm.Message{downstream},
		}, nil
	}); err != nil {
		t.Fatal(err)
	}

	result := b.read(agent, filepath.Join("pkg", "deep", "file.txt"))
	if result.IsError {
		t.Fatal(result)
	}
	var value map[string]any
	if err := json.Unmarshal(result.Value, &value); err != nil || value["path"] != "pkg/deep/file.txt" {
		t.Fatalf("value %s (%v)", result.Value, err)
	}
	if !strings.Contains(blocksText(result.Content), "downstream replacement") {
		t.Fatal(blocksText(result.Content))
	}
	if len(result.AdditionalContexts) != 1 || blocksText(result.AdditionalContexts[0].Content) != "downstream context" {
		t.Fatalf("contexts %+v", result.AdditionalContexts)
	}
	pending := b.pending(agent)
	changes := changesOf(t, pending)
	if len(changes) != 1 || changes[0].Action != ActionSet || changes[0].Scope != sk("pkg", "AGENTS.md") {
		t.Fatalf("changes %+v", changes)
	}
	text := blocksText(pending.Content)
	if !strings.Contains(text, "nested package rule") || strings.Contains(text, "downstream context") {
		t.Fatal(text)
	}
}

// TestDoesNotAttachWhenDownstreamListenerBlocks is the DSH case "does not
// attach discovered instructions when a downstream listener blocks the tool
// call".
func TestDoesNotAttachWhenDownstreamListenerBlocks(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "nested package rule")
	write(t, filepath.Join(root, "pkg", "deep", "file.txt"), "hello")
	b := newToolBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	if _, err := tools.OnPostExecute(b.root, func(_ context.Context, _ *tools.ToolExecution, _ tools.ToolExecutionResult, _ func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		return tools.PostToolDecision{Kind: tools.DecisionBlock, Feedback: []llm.ContentBlock{llm.TextBlock("blocked downstream")}}, nil
	}); err != nil {
		t.Fatal(err)
	}

	result := b.read(agent, filepath.Join("pkg", "deep", "file.txt"))
	// The pipeline rejected this touch, so no workspace instructions from it
	// should reach the model, and the block feedback must survive unchanged.
	if !result.IsError || blocksText(result.Content) != "blocked downstream" {
		t.Fatalf("result %+v", result)
	}
	if result.AdditionalContexts != nil {
		t.Fatalf("contexts %+v", result.AdditionalContexts)
	}
	b.sync(agent)
	if next := agent.inbox.NextStep(); len(next) != 0 {
		t.Fatalf("inbox %+v", next)
	}
}

// TestDoesNotProjectWhenOuterPostExecuteBlocks is the DSH case "does not
// project a file touch when an outer post-execute listener blocks the final
// result".
func TestDoesNotProjectWhenOuterPostExecuteBlocks(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "nested package rule")
	write(t, filepath.Join(root, "pkg", "deep", "file.txt"), "hello")
	b := newToolBench(t, fsLocal, config(65536))
	shouldBlock := true
	if _, err := tools.OnPostExecute(b.root, func(_ context.Context, _ *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		downstream, err := next()
		if err != nil || !shouldBlock {
			return downstream, err
		}
		return tools.PostToolDecision{Kind: tools.DecisionBlock, Feedback: []llm.ContentBlock{llm.TextBlock("outer policy block")}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	agent := b.agent(root, nil)

	blocked := b.read(agent, filepath.Join("pkg", "deep", "file.txt"))
	b.sync(agent)
	if next := agent.inbox.NextStep(); len(next) != 0 {
		t.Fatalf("blocked inbox %+v", next)
	}

	shouldBlock = false
	accepted := b.read(agent, filepath.Join("pkg", "deep", "file.txt"))
	if !blocked.IsError || blocked.AdditionalContexts != nil {
		t.Fatalf("blocked %+v", blocked)
	}
	if accepted.IsError {
		t.Fatal(accepted)
	}
	if text := blocksText(b.pending(agent).Content); !strings.Contains(text, "nested package rule") {
		t.Fatal(text)
	}
}

// TestProjectsNestedFileResultIndependentlyOfBlockedComposite is the DSH case
// "projects a successful nested file result independently of a blocked
// composite result".
func TestProjectsNestedFileResultIndependentlyOfBlockedComposite(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "nested package rule")
	write(t, filepath.Join(root, "pkg", "deep", "file.txt"), "hello")
	b := newToolBench(t, fsLocal, config(65536))

	var composite *tools.ToolDefinition
	fixture, err := tooltestkit.DefineContentToolFixture(tooltestkit.ContentToolFixtureOptions[map[string]any]{
		Name: "composite-read", Description: "read through a nested dispatch", Parameters: tools.ParameterSchemaSpec{},
		Execute: func(_ map[string]any, exec *tools.ToolExecution) ([]llm.ContentBlock, error) {
			nested := b.readFixture(exec.Agent, "read", string(exec.CallID)+":nested",
				map[string]any{"file_path": filepath.Join("pkg", "deep", "file.txt")})
			for _, context := range nested.AdditionalContexts {
				exec.DeferContext(context)
			}
			return nested.Content, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	composite = fixture
	service, _ := cordis.Get(b.root, tools.Key)
	dispose, err := service.Register(b.root, composite)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dispose.Dispose)
	if _, err := tools.OnPostExecute(b.root, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		downstream, err := next()
		if err != nil || exec.Name != "composite-read" {
			return downstream, err
		}
		return tools.PostToolDecision{Kind: tools.DecisionBlock, Feedback: []llm.ContentBlock{llm.TextBlock("outer composite block")}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	agent := b.agent(root, nil)

	blocked := b.readFixture(agent, "composite-read", "composite-first", map[string]any{})
	if !blocked.IsError || blocked.AdditionalContexts != nil {
		t.Fatalf("blocked %+v", blocked)
	}
	if text := blocksText(b.pending(agent).Content); !strings.Contains(text, "nested package rule") {
		t.Fatal(text)
	}
}

// TestSettlesSameScopeReplacementAgainstFiles is the DSH case "settles
// same-scope replacement and deletion against files instead of pending prose".
func TestSettlesSameScopeReplacementAgainstFiles(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "pending version one")
	write(t, filepath.Join(root, "pkg", "file.txt"), "file")
	b := newToolBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	if result := b.read(agent, filepath.Join("pkg", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	first := b.pending(agent)
	if !strings.Contains(blocksText(first.Content), "pending version one") {
		t.Fatal(blocksText(first.Content))
	}
	duplicate := llm.CreateUserMessage(first.Content, first.Source)
	if err := agent.inbox.Append(coreagent.NextStep, duplicate); err != nil {
		t.Fatal(err)
	}

	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "pending version two with more detail")
	if result := b.read(agent, filepath.Join("pkg", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	second := b.pending(agent)
	if second.ID == duplicate.ID {
		t.Fatal("reused the duplicate prose")
	}
	text := blocksText(second.Content)
	if !strings.Contains(text, "pending version two with more detail") || strings.Contains(text, "pending version one") {
		t.Fatal(text)
	}

	if err := removeFile(filepath.Join(root, "pkg", "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if result := b.read(agent, filepath.Join("pkg", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	b.sync(agent)
	if next := agent.inbox.NextStep(); len(next) != 0 {
		t.Fatalf("inbox %+v", next)
	}
}

// TestMergesRecoveredPendingContextWithFreshScope is the DSH case "merges a
// recovered pending context with a fresh touched scope".
func TestMergesRecoveredPendingContextWithFreshScope(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "a", "AGENTS.md"), "recovered scope A")
	write(t, filepath.Join(root, "a", "file.txt"), "a")
	write(t, filepath.Join(root, "b", "AGENTS.md"), "fresh scope B")
	write(t, filepath.Join(root, "b", "file.txt"), "b")
	b := newToolBench(t, fsLocal, config(65536))
	original := b.agentDurable(root, nil)
	if result := b.read(original, filepath.Join("a", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	b.sync(original)
	resumed := b.resume(root, original.Session().Events())

	if result := b.read(resumed, filepath.Join("b", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	pending := b.pending(resumed)
	text := blocksText(pending.Content)
	if !strings.Contains(text, "recovered scope A") || !strings.Contains(text, "fresh scope B") {
		t.Fatal(text)
	}
}

// TestEntersOfflineCorrectionAfterClaimedStaleContext is the DSH case "enters
// an offline correction immediately after its claimed stale context".
func TestEntersOfflineCorrectionAfterClaimedStaleContext(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "old claimed rule")
	write(t, filepath.Join(root, "pkg", "file.txt"), "file")
	b := newToolBench(t, fsLocal, config(65536))
	agent := b.agent(filepath.Join(root, "pkg"), nil)
	b.sync(agent)
	claimed := agent.inbox.claim()
	if len(claimed) != 1 {
		t.Fatalf("claimed %+v", claimed)
	}
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "new claimed rule with more detail")

	decision := b.preStepClaimed(agent, claimed, 1)
	if len(decision.Messages) != 2 || decision.Messages[0].ID != claimed[0].ID {
		t.Fatalf("decision %+v", decision.Messages)
	}
	for i, want := range []string{"old claimed rule", "new claimed rule with more detail"} {
		if text := blocksText(decision.Messages[i].Content); !strings.Contains(text, want) {
			t.Fatalf("message %d: %s", i, text)
		}
	}
	if next := agent.inbox.NextStep(); len(next) != 0 {
		t.Fatalf("inbox %+v", next)
	}
}

// TestFinishesCommittedProjectionAfterToolSignal ends is the DSH case "finishes
// a committed file-result projection after the tool signal ends".
func TestFinishesCommittedProjectionAfterToolSignalEnds(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "nested package rule")
	b := newToolBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	signal, abort := context.WithCancel(context.Background())
	b.emitResult(agent, "read", filepath.Join("pkg", "file.txt"), false, signal)
	abort()

	if text := blocksText(b.pending(agent).Content); !strings.Contains(text, "nested package rule") {
		t.Fatal(text)
	}
}

// failingPrependInbox fails its next Prepend, standing in for DSH's
// `vi.spyOn(agent.inbox, 'prepend').mockImplementationOnce(() => { throw ... })`.
type failingPrependInbox struct {
	*memInbox
	failures int
}

func (i *failingPrependInbox) Prepend(target coreagent.InboxTarget, message llm.Message) error {
	if i.failures > 0 {
		i.failures--
		return errors.New("projection failed")
	}
	return i.memInbox.Prepend(target, message)
}

// recordingExporter captures the log records the plugin warns with.
type recordingExporter struct {
	mu      sync.Mutex
	records []cordis.LogRecord
}

func (e *recordingExporter) Export(record cordis.LogRecord) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.records = append(e.records, record)
}

func (e *recordingExporter) messages() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, len(e.records))
	for i, record := range e.records {
		out[i] = record.Message
	}
	return out
}

// TestWarnsWhenAsyncFileResultProjectionFails is the DSH case "warns when an
// asynchronous file-result projection fails".
func TestWarnsWhenAsyncFileResultProjectionFails(t *testing.T) {
	isolateHomes(t)
	b := newBench(t, fsRecording, config(65536))
	root := string(filepath.Separator)
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.file(filepath.Join(root, "AGENTS.md"), "workspace rule")
	exporter := &recordingExporter{}
	t.Cleanup(b.root.LoggerService().Exporter(exporter).Dispose)
	agent := b.agent(root, nil)
	agent.inbox = &failingPrependInbox{memInbox: agent.inbox.(*memInbox), failures: 1}

	b.emitResult(agent, "read", "file.txt", false, nil)
	eventually(t, func() bool {
		for _, message := range exporter.messages() {
			if message == "workspace instruction refresh failed: projection failed" {
				return true
			}
		}
		return false
	})
}
