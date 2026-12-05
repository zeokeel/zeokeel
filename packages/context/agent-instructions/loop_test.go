// Ports of the DSH tests/agent-instructions.spec.ts cases that need a resumed
// Agent, a plugin reload, compaction re-arming, or the production agent loop.

package agentinstructions

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	toolfs "github.com/zeokeel/zeokeel/packages/fs/tool-fs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

// TestReusesInsertedUnadmittedBaselineAfterRecovery is the DSH case "reuses an
// inserted but unadmitted baseline after session recovery and plugin reload".
func TestReusesInsertedUnadmittedBaselineAfterRecovery(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "repo rule")
	b := newBench(t, fsLocal, config(65536))
	original := b.agentDurable(root, nil)
	if _, err := b.preStep(original, nil, nil, 1, coreagent.PreStepDecision{Kind: coreagent.DecisionEnter}); err != nil {
		t.Fatal(err)
	}
	inserted := original.inbox.NextStep()
	if len(inserted) != 1 {
		t.Fatalf("inserted %+v", inserted)
	}
	source, _ := sourceOf(inserted[0].Source)
	if !source.baseline {
		t.Fatalf("not a baseline: %s", inserted[0].Source.Raw)
	}

	b.remount(config(65536))
	resumed := b.resume(root, original.Session().Events())
	claimed := resumed.inbox.claim()
	if len(claimed) != 1 || claimed[0].ID != inserted[0].ID {
		t.Fatalf("claimed %+v", claimed)
	}
	decision := b.preStepClaimed(resumed, claimed, 1)
	if len(decision.Messages) != 1 || decision.Messages[0].ID != inserted[0].ID {
		t.Fatalf("decision %+v", decision.Messages)
	}
	if next := resumed.inbox.NextStep(); len(next) != 0 {
		t.Fatalf("inbox %+v", next)
	}
	if spliced := splicedBaselines(t, resumed.Session()); len(spliced) != 1 {
		t.Fatalf("spliced %+v", spliced)
	}
	b.commitDecision(resumed, decision)
	if got := len(baselines(t, resumed.Session())); got != 1 {
		t.Fatalf("%d baselines", got)
	}
}

// TestReplacesRecoveredUnadmittedBaselineAfterOfflineChange is the DSH case
// "replaces a recovered unadmitted baseline when its source changed offline".
func TestReplacesRecoveredUnadmittedBaselineAfterOfflineChange(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "old repo rule")
	b := newBench(t, fsLocal, config(65536))
	original := b.agentDurable(root, nil)
	if _, err := b.preStep(original, nil, nil, 1, coreagent.PreStepDecision{Kind: coreagent.DecisionEnter}); err != nil {
		t.Fatal(err)
	}
	stale := original.inbox.NextStep()
	if len(stale) != 1 || !strings.Contains(blocksText(stale[0].Content), "old repo rule") {
		t.Fatalf("stale %+v", stale)
	}

	write(t, filepath.Join(root, "AGENTS.md"), "new repo rule")
	b.remount(config(65536))
	resumed := b.resume(root, original.Session().Events())
	staleClaim := resumed.inbox.claim()
	decision := b.preStepClaimed(resumed, staleClaim, 1)

	if len(decision.Messages) != 2 || decision.Messages[0].ID != staleClaim[0].ID {
		t.Fatalf("decision %+v", decision.Messages)
	}
	replacement := decision.Messages[1]
	if replacement.ID == stale[0].ID {
		t.Fatal("reused the stale baseline")
	}
	if text := blocksText(replacement.Content); !strings.Contains(text, "new repo rule") || strings.Contains(text, "old repo rule") {
		t.Fatal(text)
	}
	if next := resumed.inbox.NextStep(); len(next) != 0 {
		t.Fatalf("inbox %+v", next)
	}
	b.commitDecision(resumed, decision)
	if got := len(baselines(t, resumed.Session())); got != 1 {
		t.Fatalf("%d baselines", got)
	}
}

// TestDoesNotRequeueRecoveredContextsWithoutBudgetOrProvider is the DSH table
// case "does not requeue recovered workspace contexts when $label".
func TestDoesNotRequeueRecoveredContextsWithoutBudgetOrProvider(t *testing.T) {
	for _, testCase := range []struct {
		label  string
		budget float64
		kind   fsKind
	}{
		{"baseline loading is disabled", 0, fsLocal},
		{"the filesystem provider is unavailable", 65536, fsNone},
	} {
		t.Run(testCase.label, func(t *testing.T) {
			isolateHomes(t)
			root := tempDir(t)
			mkdir(t, filepath.Join(root, ".git"))
			write(t, filepath.Join(root, "AGENTS.md"), "repo rule")
			original := newBench(t, fsLocal, config(65536))
			agent := original.agentDurable(root, nil)
			if _, err := original.preStep(agent, nil, nil, 1, coreagent.PreStepDecision{Kind: coreagent.DecisionEnter}); err != nil {
				t.Fatal(err)
			}
			stale := agent.inbox.NextStep()
			if len(stale) != 1 {
				t.Fatalf("stale %+v", stale)
			}
			source, _ := sourceOf(stale[0].Source)
			if !source.baseline {
				t.Fatalf("not a baseline: %s", stale[0].Source.Raw)
			}

			resumedBench := newBench(t, testCase.kind, config(testCase.budget))
			resumed := resumedBench.resume(root, agent.Session().Events())
			claimed := resumed.inbox.claim()
			if len(claimed) != 1 || claimed[0].ID != stale[0].ID {
				t.Fatalf("claimed %+v", claimed)
			}
			decision := resumedBench.preStepClaimed(resumed, claimed, 1)
			if len(decision.Messages) != 1 || decision.Messages[0].ID != claimed[0].ID {
				t.Fatalf("decision %+v", decision.Messages)
			}
			if next := resumed.inbox.NextStep(); len(next) != 0 {
				t.Fatalf("inbox %+v", next)
			}
		})
	}
}

// TestRestoresCompactedBaselineOnHotPluginRemount is the DSH case "restores a
// compacted baseline on a hot plugin remount".
func TestRestoresCompactedBaselineOnHotPluginRemount(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "repo rule")
	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	b.composeBaselinePrefix(agent)
	baseline := baselines(t, agent.Session())
	if len(baseline) != 1 {
		t.Fatalf("baselines %+v", baseline)
	}
	seq := messageSeq(t, agent.Session(), baseline[0].ID)
	summary := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("compacted summary")}, checkpointSource("instruction-compaction-1"))
	appendWithSurface(t, agent.Session(), summary, ptr(session.ReplaceOp(seq, seq)), []session.SessionSeq{seq})

	b.remount(config(65536))
	b.composeBaselinePrefix(agent)

	if got := len(baselines(t, agent.Session())); got != 2 {
		t.Fatalf("%d baselines", got)
	}
	derived := b.derived(agent)
	if len(derived) == 0 || !strings.Contains(blocksText(derived[len(derived)-1].Content), "repo rule") {
		t.Fatalf("derived %+v", derived)
	}
}

// TestFoldsCompactedBaselineIntoNextPreStep is the DSH case "folds a compacted
// baseline into the next entering pre-step before another filesystem touch".
func TestFoldsCompactedBaselineIntoNextPreStep(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "first post-compaction request rule")
	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	b.composeBaselinePrefix(agent)
	baseline := baselines(t, agent.Session())
	if len(baseline) != 1 {
		t.Fatalf("baselines %+v", baseline)
	}
	seq := messageSeq(t, agent.Session(), baseline[0].ID)
	summary := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("compacted summary")}, checkpointSource("instruction-compaction-2"))
	appendWithSurface(t, agent.Session(), summary, ptr(session.ReplaceOp(seq, seq)), []session.SessionSeq{seq})
	prompt := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("continue after compaction")}, llm.MessageSource{Kind: llm.SourceUser})

	decision, err := b.preStep(agent, nil, []llm.Message{prompt}, 1, coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: []llm.Message{prompt}})
	if err != nil || decision.Kind != coreagent.DecisionEnter {
		t.Fatal(decision, err)
	}
	if len(decision.Messages) != 2 || decision.Messages[0].ID != prompt.ID {
		t.Fatalf("decision %+v", decision.Messages)
	}
	source, _ := sourceOf(decision.Messages[1].Source)
	if !source.baseline || !strings.Contains(blocksText(decision.Messages[1].Content), "first post-compaction request rule") {
		t.Fatalf("folded %s", decision.Messages[1].Source.Raw)
	}
	if next := agent.inbox.NextStep(); len(next) != 0 {
		t.Fatalf("inbox %+v", next)
	}
}

// TestReArmsNestedInstructionAfterCompaction is the DSH case "re-arms a nested
// instruction after compaction removes its context message from the surface".
func TestReArmsNestedInstructionAfterCompaction(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "nested package rule")
	write(t, filepath.Join(root, "pkg", "deep", "file.txt"), "hello")
	b := newToolBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	if result := b.read(agent, filepath.Join("pkg", "deep", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	b.appendAdditionalContexts(agent)
	attached := contexts(t, agent.Session())
	if len(attached) != 1 {
		t.Fatalf("contexts %+v", attached)
	}
	if result := b.read(agent, filepath.Join("pkg", "deep", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	b.sync(agent)
	if next := agent.inbox.NextStep(); len(next) != 0 {
		t.Fatalf("still-visible inbox %+v", next)
	}

	seq := messageSeq(t, agent.Session(), attached[0].ID)
	summary := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("compacted summary")}, checkpointSource("instruction-compaction-3"))
	appendWithSurface(t, agent.Session(), summary, ptr(session.ReplaceOp(seq, seq)), []session.SessionSeq{seq})

	if result := b.read(agent, filepath.Join("pkg", "deep", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	if text := blocksText(b.pending(agent).Content); !strings.Contains(text, "nested package rule") {
		t.Fatal(text)
	}
}

// TestReArmsUnchangedBaselineAfterCompaction is the DSH case "re-arms an
// unchanged baseline after compaction removes it from the surface".
func TestReArmsUnchangedBaselineAfterCompaction(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "root rule")
	write(t, filepath.Join(root, "file.txt"), "hello")
	b := newToolBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	b.composeBaselinePrefix(agent)
	baseline := baselines(t, agent.Session())
	if len(baseline) != 1 {
		t.Fatalf("baselines %+v", baseline)
	}
	if result := b.read(agent, "file.txt"); result.IsError {
		t.Fatal(result)
	}
	seq := messageSeq(t, agent.Session(), baseline[0].ID)
	summary := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("compacted summary")}, checkpointSource("instruction-compaction-4"))
	appendWithSurface(t, agent.Session(), summary, ptr(session.ReplaceOp(seq, seq)), []session.SessionSeq{seq})

	if result := b.read(agent, "file.txt"); result.IsError {
		t.Fatal(result)
	}
	rearmed := b.pending(agent)
	changes := changesOf(t, rearmed)
	if len(changes) != 1 || changes[0].Action != ActionSet || changes[0].Scope != sk(".", "AGENTS.md") || changes[0].Path != "AGENTS.md" {
		t.Fatalf("changes %+v", changes)
	}
	if text := blocksText(rearmed.Content); !strings.Contains(text, "root rule") {
		t.Fatal(text)
	}
	b.appendAdditionalContexts(agent)
	if result := b.read(agent, "file.txt"); result.IsError {
		t.Fatal(result)
	}
	b.sync(agent)
	if next := agent.inbox.NextStep(); len(next) != 0 {
		t.Fatalf("inbox %+v", next)
	}
}

// TestKeepsCompletedToolProjectionAfterAbortedPreStep is the DSH case "keeps a
// completed tool projection when a later pre-step aborts".
func TestKeepsCompletedToolProjectionAfterAbortedPreStep(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	b := newBench(t, fsRecording, config(65536))
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.file(filepath.Join(root, "a", "AGENTS.md"), "restored A")
	b.fs.file(filepath.Join(root, "b", "AGENTS.md"), "restored B")
	agent := b.agent(root, nil)

	b.emitResult(agent, "read", filepath.Join("a", "file.txt"), false, nil)
	aborted, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := b.preStep(agent, aborted, nil, 1, coreagent.PreStepDecision{Kind: coreagent.DecisionEnter}); err == nil {
		t.Fatal("aborted pre-step succeeded")
	}

	b.emitResult(agent, "read", filepath.Join("b", "file.txt"), false, nil)
	text := blocksText(b.pending(agent).Content)
	if !strings.Contains(text, "restored A") || !strings.Contains(text, "restored B") {
		t.Fatal(text)
	}
}

// TestProjectsFileResultWhenLaterSiblingAbortsTheStep is the DSH case "projects
// a successful file result even when a later sibling aborts the step", which
// runs a real Agent through the production loop.
func TestProjectsFileResultWhenLaterSiblingAbortsTheStep(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "nested rule survives an aborted tool batch")
	write(t, filepath.Join(root, "pkg", "deep", "file.txt"), "hello")

	cordisRoot := cordis.Root()
	t.Cleanup(func() { _ = cordisRoot.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(cordisRoot, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := mountPlugin(cordisRoot, &toolfs.Plugin{}, nil); err != nil {
		t.Fatalf("tool-fs: %v", err)
	}
	adapter := agentlooptestkit.NewMockAdapter(
		agentlooptestkit.ChunksEntry(twoToolCalls("read-before-abort", "read", `{"file_path":"pkg/deep/file.txt"}`, "abort-after-read", "abort_step", "{}")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.ToolCallResponse("read-after-abort", "read", map[string]any{"file_path": filepath.Join("pkg", "deep", "file.txt")}, "")),
		agentlooptestkit.ChunksEntry(agentlooptestkit.TextResponse("done")),
	)
	runtime, _ := cordis.Get(cordisRoot, llm.Key)
	if _, err := runtime.RegisterAdapter(cordisRoot, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	if _, err := mountPlugin(cordisRoot, &Plugin{Ensure: headerCwd}, config(65536)); err != nil {
		t.Fatal(err)
	}
	harness, err := agentlooptestkit.MountHarness(cordisRoot)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := harness.Create("workspace-context-abort", &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, &session.SessionHeaderMeta{Cwd: root})
	if err != nil {
		t.Fatal(err)
	}

	fixture, err := tooltestkit.DefineContentToolFixture(tooltestkit.ContentToolFixtureOptions[map[string]any]{
		Name: "abort_step", Description: "Abort the current test step.", Parameters: tools.ParameterSchemaSpec{},
		Execute: func(map[string]any, *tools.ToolExecution) ([]llm.ContentBlock, error) {
			if err := agent.Cancel(session.AgentCancelCause{Kind: "user"}, nil); err != nil {
				return nil, err
			}
			return []llm.ContentBlock{llm.TextBlock("aborted")}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	service, _ := cordis.Get(cordisRoot, tools.Key)
	disposer, err := service.Register(cordisRoot, fixture)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(disposer.Dispose)

	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("read and abort")}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	if err := agent.WhenIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := contexts(t, agent.Session()); len(got) != 0 {
		t.Fatalf("aborted batch committed %+v", got)
	}

	if err := agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("retry the read")}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	if err := agent.WhenIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	committed := contexts(t, agent.Session())
	if len(committed) != 1 {
		t.Fatalf("contexts %+v", committed)
	}
	requests := adapter.Requests()
	if len(requests) != 3 {
		t.Fatalf("%d requests", len(requests))
	}
	last := requests[len(requests)-1]
	var prompt strings.Builder
	for _, message := range last.Messages {
		prompt.WriteString(blocksText(message.Content))
		prompt.WriteString("\n")
	}
	if !strings.Contains(prompt.String(), "nested rule survives an aborted tool batch") {
		t.Fatal(prompt.String())
	}
}

// splicedBaselines counts the durable inbox splices that inserted a baseline.
func splicedBaselines(t *testing.T, s *session.Session) []coreagent.InboxSplicedData {
	t.Helper()
	var out []coreagent.InboxSplicedData
	for _, event := range s.Events() {
		if event.Type != coreagent.EventInboxSpliced {
			continue
		}
		splice, err := session.DecodeData[coreagent.InboxSplicedData](event)
		if err != nil {
			t.Fatal(err)
		}
		for _, message := range splice.Inserted {
			source, ok := sourceOf(message.Source)
			if ok && source.baseline {
				out = append(out, splice)
				break
			}
		}
	}
	return out
}

// twoToolCalls streams one assistant message with two tool calls (the DSH
// adapter entry in "projects a successful file result ...").
func twoToolCalls(firstID, firstName, firstArgs, secondID, secondName, secondArgs string) []llm.StreamChunk {
	chunks := []llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockToolCall)}
	id := llm.ToolCallID(firstID)
	chunks = append(chunks,
		llm.ToolCallDeltaChunk(0, id, &firstName, firstArgs),
		llm.BlockEndChunk(0, llm.ToolCallBlock(id, firstName, firstArgs)),
		llm.BlockStartChunk(1, llm.BlockToolCall),
	)
	second := llm.ToolCallID(secondID)
	chunks = append(chunks,
		llm.ToolCallDeltaChunk(1, second, &secondName, secondArgs),
		llm.BlockEndChunk(1, llm.ToolCallBlock(second, secondName, secondArgs)),
		llm.UsageChunk(llm.TokenUsage{InputTokens: 10, OutputTokens: 5}),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
	)
	return chunks
}

// ptr returns a pointer to value.
func ptr[T any](value T) *T { return &value }
