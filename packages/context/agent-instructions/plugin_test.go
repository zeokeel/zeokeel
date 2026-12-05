// Port of DSH tests/agent-instructions.spec.ts `workspace context request
// injection`, `dynamic nested workspace context injection`, and `workspace
// context inbox synchronization` (see PARITY.md for omitted cases).

package agentinstructions

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

func config(maxBytes float64) map[string]any { return map[string]any{"maxBytes": maxBytes} }

func TestRequiresExplicitMaxBytes(t *testing.T) {
	if _, err := tryBench(t, fsLocal, map[string]any{}); err == nil {
		t.Fatal("mounted without maxBytes")
	}
	// The kernel reports a generic "invalid config"; the schema names the key.
	if _, err := Config.Validate(map[string]any{}); err == nil || !strings.Contains(err.Error(), "maxBytes") {
		t.Fatal(err)
	}
}

func TestInjectIsAgentsAndWorkingDirectory(t *testing.T) {
	expectEqual(t, (&Plugin{}).Inject(), []string{"agents", "workingDirectory"})
}

func TestNoBaselineWithoutFilesystemProvider(t *testing.T) {
	isolateHomes(t)
	b := newBench(t, fsNone, config(65536))
	agent := b.agent("/virtual/repo", nil)
	if prefix := b.composeBaselinePrefix(agent); len(prefix) != 0 {
		t.Fatal(prefix)
	}
}

func TestContributesBaselineThroughDurableHistory(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "repo rule")
	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	prefix := b.composeBaselinePrefix(agent)

	events := baselines(t, agent.Session())
	if len(events) != 1 || len(prefix) != 1 {
		t.Fatalf("%d baselines, %d prefix", len(events), len(prefix))
	}
	source, _ := sourceOf(events[0].Source)
	if !source.baseline || events[0].Role != llm.RoleUser || !reflect.DeepEqual(source.changes, []AgentInstructionChange{{
		Action: ActionSet, Scope: sk(".", "AGENTS.md"), Path: "AGENTS.md", Digest: InstructionContentSha1("repo rule"),
	}}) {
		t.Fatalf("%s", events[0].Source.Raw)
	}
	// The durable source keeps DSH's field order.
	if !strings.HasPrefix(string(events[0].Source.Raw), `{"kind":"agent-instructions","form":"instructions","baseline":true,"baselineIdentity":`) {
		t.Fatalf("%s", events[0].Source.Raw)
	}
	text := b.derivedText(agent)
	for _, want := range []string{"<system-reminder>", "Instructions from: AGENTS.md", "repo rule"} {
		if !strings.Contains(text, want) {
			t.Fatal(text)
		}
	}

	// A second composition commits nothing new.
	second := b.composeBaselinePrefix(agent)
	expectEqual(t, len(second), 1)
	expectEqual(t, len(contexts(t, agent.Session())), 1)
}

func TestRetainsOneVisibleBaselineAcrossResumes(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "repo rule")
	b := newBench(t, fsLocal, config(65536))
	original := b.agent(root, nil)
	b.composeBaselinePrefix(original)
	first := b.agent(root, original.Session().Events())
	b.composeBaselinePrefix(first)
	second := b.agent(root, first.Session().Events())
	b.composeBaselinePrefix(second)
	expectEqual(t, len(baselines(t, first.Session())), 1)
	expectEqual(t, len(contexts(t, second.Session())), 1)
}

func TestPreservesVisibleBaselineWhenSourceUnavailableDuringResume(t *testing.T) {
	isolateHomes(t)
	root := filepath.Join(tempDir(t), "virtual-repo")
	b := newBench(t, fsRecording, config(65536))
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.file(filepath.Join(root, "AGENTS.md"), "repo rule")
	original := b.agent(root, nil)
	b.composeBaselinePrefix(original)

	b.fs.throwOnStat[filepath.Join(root, "AGENTS.md")] = true
	resumed := b.agent(root, original.Session().Events())
	b.composeBaselinePrefix(resumed)
	expectEqual(t, len(baselines(t, resumed.Session())), 1)
	expectEqual(t, len(contexts(t, resumed.Session())), 1)
}

func TestDoesNotPromoteBudgetOmittedFileDuringResume(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	cwd := filepath.Join(root, "pkg")
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), strings.Repeat("root ", 200))
	write(t, filepath.Join(cwd, "AGENTS.md"), "package rule")
	b := newBench(t, fsLocal, config(700))
	original := b.agent(cwd, nil)
	b.composeBaselinePrefix(original)
	if text := b.derivedText(original); !strings.Contains(text, "omitted AGENTS.md") || !strings.Contains(text, "Instructions from: "+filepath.Join("pkg", "AGENTS.md")+"\n\npackage rule") {
		t.Fatal(text)
	}
	first := b.agent(cwd, original.Session().Events())
	b.composeBaselinePrefix(first)
	second := b.agent(cwd, first.Session().Events())
	b.composeBaselinePrefix(second)
	expectEqual(t, len(contexts(t, second.Session())), 1)
	if text := b.derivedText(second); !strings.Contains(text, "omitted AGENTS.md") || strings.Contains(text, "root root") {
		t.Fatal(text)
	}
}

func TestIgnoresStaleRowHome(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	processHome, rowHome := filepath.Join(root, "process-home"), filepath.Join(root, "row-home")
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(processHome, "AGENTS.md"), "process home instruction")
	write(t, filepath.Join(rowHome, "AGENTS.md"), "stale row instruction")
	pinHarnessHome(t, processHome)
	b := newBench(t, fsLocal, map[string]any{"maxBytes": 65536, "dshHome": rowHome, "agentsHome": rowHome})
	agent := b.agent(root, nil)
	b.composeBaselinePrefix(agent)
	if text := b.derivedText(agent); !strings.Contains(text, "process home instruction") || strings.Contains(text, "stale row instruction") {
		t.Fatal(text)
	}
	write(t, filepath.Join(processHome, "AGENTS.md"), "updated process home instruction")
	write(t, filepath.Join(rowHome, "AGENTS.md"), "updated stale row instruction")
	pending := b.pending(agent)
	changes := changesOf(t, pending)
	if len(changes) != 1 || changes[0].Action != ActionReplace || changes[0].Scope != sk(UserGlobalDirectory, UserGlobalFile) {
		t.Fatal(changes)
	}
	if text := blocksText(pending.Content); !strings.Contains(text, "updated process home instruction") || strings.Contains(text, "stale row instruction") {
		t.Fatal(text)
	}
}

func TestQueuesDesiredContextWhenStepRejected(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "repo rule")
	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	decision, err := b.preStep(agent, nil, nil, 1, coreagent.PreStepDecision{Kind: coreagent.DecisionReject})
	if err != nil || decision.Kind != coreagent.DecisionReject {
		t.Fatal(decision, err)
	}
	next := agent.inbox.NextStep()
	if len(next) != 1 || !strings.Contains(blocksText(next[0].Content), "repo rule") {
		t.Fatal(next)
	}
}

func TestEntersBaselineRightAfterClaimedPrompt(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "repo rule")
	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	prompt := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("hello")}, llm.MessageSource{Kind: llm.SourceUser})
	runtime := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("runtime")}, llm.MessageSource{Kind: "other", Raw: []byte(`{"kind":"other"}`)})
	decision, err := b.preStep(agent, nil, []llm.Message{prompt}, 1, coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: []llm.Message{prompt, runtime}})
	if err != nil || len(decision.Messages) != 3 {
		t.Fatal(decision, err)
	}
	if decision.Messages[0].ID != prompt.ID || decision.Messages[1].Source.Kind != Name || decision.Messages[2].ID != runtime.ID {
		t.Fatal(decision.Messages)
	}
	expectEqual(t, len(agent.inbox.NextStep()), 0)
}

func TestAppendsReplacementWhenResumedSessionEditedOffline(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "old root rule")
	b := newBench(t, fsLocal, config(65536))
	original := b.agent(root, nil)
	b.composeBaselinePrefix(original)
	write(t, filepath.Join(root, "AGENTS.md"), "new root rule after offline edit")
	resumed := b.agent(root, original.Session().Events())
	b.composeBaselinePrefix(resumed)

	all := contexts(t, resumed.Session())
	expectEqual(t, len(baselines(t, resumed.Session())), 1)
	latest := all[len(all)-1]
	changes := changesOf(t, latest)
	if len(changes) != 1 || changes[0].Action != ActionReplace || changes[0].Scope != sk(".", "AGENTS.md") || changes[0].Path != "AGENTS.md" {
		t.Fatal(changes)
	}
	if !strings.Contains(blocksText(latest.Content), "new root rule after offline edit") || !strings.Contains(blocksText(all[0].Content), "old root rule") {
		t.Fatal(all)
	}
}

func TestKeepsIndependentPreStepContributionAfterContext(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "repo rule")
	b := newBench(t, fsLocal, config(65536))
	if _, err := coreagent.OnPreStep(b.root, func(_ context.Context, _ coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		decision, err := next()
		if err != nil || decision.Kind == coreagent.DecisionReject {
			return decision, err
		}
		skills := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("<system-reminder>Available skills</system-reminder>")}, llm.MessageSource{Kind: "test-skills", Raw: []byte(`{"kind":"test-skills"}`)})
		decision.Messages = append(append([]llm.Message{}, decision.Messages...), skills)
		return decision, nil
	}); err != nil {
		t.Fatal(err)
	}
	prefix := b.composeBaselinePrefix(b.agent(root, nil))
	if len(prefix) != 2 || !strings.Contains(blocksText(prefix[0].Content), "Instructions from: AGENTS.md") || blocksText(prefix[1].Content) != "<system-reminder>Available skills</system-reminder>" {
		t.Fatal(prefix)
	}
}

func TestQueuesReplacementAndRemovalAfterLaterFileTouch(t *testing.T) {
	for _, removal := range []bool{false, true} {
		isolateHomes(t)
		root := tempDir(t)
		mkdir(t, filepath.Join(root, ".git"))
		write(t, filepath.Join(root, "AGENTS.md"), "old root rule")
		write(t, filepath.Join(root, "file.txt"), "hello")
		b := newBench(t, fsLocal, config(65536))
		agent := b.agent(root, nil)
		b.composeBaselinePrefix(agent)
		if removal {
			_ = removeFile(filepath.Join(root, "AGENTS.md"))
		} else {
			write(t, filepath.Join(root, "AGENTS.md"), "new root rule with more detail")
		}
		b.emitResult(agent, "read", "file.txt", false, nil)
		pending := b.pending(agent)
		changes := changesOf(t, pending)
		text := blocksText(pending.Content)
		if removal {
			if !hasChange(changes, ActionRemove, sk(".", "AGENTS.md"), "AGENTS.md") || !strings.Contains(text, "Instructions removed: AGENTS.md") {
				t.Fatal(changes, text)
			}
		} else if !hasChange(changes, ActionReplace, sk(".", "AGENTS.md"), "AGENTS.md") || !strings.Contains(text, "Updated instructions from: AGENTS.md") || !strings.Contains(text, "new root rule with more detail") {
			t.Fatal(changes, text)
		}
	}
}

func TestDeduplicatesAgentsFileThatIsBothUserGlobalAndProjectRoot(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "shared root and global rule")
	pinHarnessHome(t, root)
	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	b.composeBaselinePrefix(agent)
	expectEqual(t, strings.Count(b.derivedText(agent), "shared root and global rule"), 1)
}

func TestDeduplicatesHarnessHomeAndSharedAgentsFile(t *testing.T) {
	home := isolateHomes(t)
	root, agents := tempDir(t), tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(home, "AGENTS.md"), "same global rule")
	write(t, filepath.Join(agents, "AGENTS.md"), "\nsame global rule\n")
	pinAgentsHome(t, agents)
	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	b.composeBaselinePrefix(agent)
	text := b.derivedText(agent)
	if strings.Count(text, "same global rule") != 1 || !strings.Contains(text, envHome) {
		t.Fatal(text)
	}
}

func TestLoadsInstructionContentThroughProvider(t *testing.T) {
	isolateHomes(t)
	root := filepath.Join(tempDir(t), "virtual-repo")
	b := newBench(t, fsRecording, config(65536))
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.file(filepath.Join(root, "AGENTS.md"), "provider-only rule")
	b.fs.file(filepath.Join(root, "CLAUDE.md"), "claude fallback rule")
	agent := b.agent(root, nil)
	b.composeBaselinePrefix(agent)
	text := b.derivedText(agent)
	if !strings.Contains(text, "provider-only rule") || !strings.Contains(text, "claude fallback rule") {
		t.Fatal(text)
	}
	if b.fs.reads(filepath.Join(root, "AGENTS.md")) == 0 {
		t.Fatal("expected a provider read")
	}
}

func TestBoundsProviderReads(t *testing.T) {
	for _, omitSize := range []bool{false, true} {
		isolateHomes(t)
		root := filepath.Join(tempDir(t), "virtual-repo")
		b := newBench(t, fsRecording, map[string]any{"maxBytes": 65536, "maxSourceBytes": 4})
		path := filepath.Join(root, "AGENTS.md")
		b.fs.dir(filepath.Join(root, ".git"))
		b.fs.file(path, "far too large")
		if omitSize {
			b.fs.omitSizes[path] = true
		}
		if prefix := b.composeBaselinePrefix(b.agent(root, nil)); len(prefix) != 0 {
			t.Fatal(prefix)
		}
		// A sized file is rejected before reading; an unsized one is streamed
		// (once per composition) and dropped past the cap.
		want := 0
		if omitSize {
			want = 2
		}
		expectEqual(t, b.fs.reads(path), want)
	}
}

func TestAbortsInFlightBaselineStream(t *testing.T) {
	isolateHomes(t)
	root := filepath.Join(tempDir(t), "virtual-repo")
	b := newBench(t, fsRecording, config(65536))
	b.fs.block = true
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.file(filepath.Join(root, "AGENTS.md"), "blocked")
	agent := b.agent(root, nil)
	reason := errors.New("cancel prefix")
	c, cancel := context.WithCancelCause(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := b.preStep(agent, c, nil, 1, coreagent.PreStepDecision{Kind: coreagent.DecisionEnter})
		done <- err
	}()
	<-b.fs.started
	cancel(reason)
	if err := <-done; !errors.Is(err, reason) {
		t.Fatal(err)
	}
}

func TestSkipsProviderCandidatesThatCannotLoad(t *testing.T) {
	isolateHomes(t)
	root := filepath.Join(tempDir(t), "virtual-repo")
	b := newBench(t, fsRecording, config(65536))
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.dir(filepath.Join(root, "AGENTS.md"))
	b.fs.file(filepath.Join(root, "CLAUDE.md"), "claude sibling")
	b.fs.file(filepath.Join(root, "AGENTS.local.md"), "unstattable")
	b.fs.throwOnStat[filepath.Join(root, "AGENTS.local.md")] = true
	b.fs.file(filepath.Join(root, "CLAUDE.local.md"), "unreadable")
	b.fs.throwOnRead[filepath.Join(root, "CLAUDE.local.md")] = true
	agent := b.agent(root, nil)
	b.composeBaselinePrefix(agent)
	text := b.derivedText(agent)
	if !strings.Contains(text, "claude sibling") || strings.Contains(text, "unstattable") || strings.Contains(text, "unreadable") || strings.Contains(text, "Instructions from: AGENTS.md") {
		t.Fatal(text)
	}
}

func TestSurfacesProviderMarkerLookupFailure(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	cwd := filepath.Join(root, "pkg")
	b := newBench(t, fsRecording, config(65536))
	b.fs.throwOnStat[filepath.Join(cwd, ".git")] = true
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.file(filepath.Join(root, "AGENTS.md"), "ancestor rule must not load")
	agent := b.agent(cwd, nil)
	_, err := b.preStep(agent, nil, nil, 1, coreagent.PreStepDecision{Kind: coreagent.DecisionEnter})
	if err == nil || !strings.Contains(err.Error(), "stat failed: "+filepath.Join(cwd, ".git")) {
		t.Fatal(err)
	}
	expectEqual(t, len(b.derived(agent)), 0)
}

func TestInjectsNothingWithoutPositiveBudget(t *testing.T) {
	for _, maxBytes := range []float64{0, -1} {
		isolateHomes(t)
		root := tempDir(t)
		mkdir(t, filepath.Join(root, ".git"))
		write(t, filepath.Join(root, "AGENTS.md"), "repo rule")
		write(t, filepath.Join(root, "pkg", "AGENTS.md"), "nested")
		b := newBench(t, fsLocal, config(maxBytes))
		agent := b.agent(root, nil)
		if prefix := b.composeBaselinePrefix(agent); len(prefix) != 0 {
			t.Fatal(prefix)
		}
		b.emitResult(agent, "read", filepath.Join("pkg", "file.txt"), false, nil)
		b.sync(agent)
		expectEqual(t, len(agent.inbox.NextStep()), 0)
	}
}

func TestLeavesRequestUnchangedWithoutInstructionFiles(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	b := newBench(t, fsLocal, config(65536))
	if prefix := b.composeBaselinePrefix(b.agent(root, nil)); len(prefix) != 0 {
		t.Fatal(prefix)
	}
}

func TestLabelsCustomHome(t *testing.T) {
	home := isolateHomes(t)
	root := tempDir(t)
	write(t, filepath.Join(home, "AGENTS.md"), "custom home rule")
	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	b.composeBaselinePrefix(agent)
	if text := b.derivedText(agent); !strings.Contains(text, "Instructions from: "+envHome) || strings.Contains(text, ug) {
		t.Fatal(text)
	}
}

func TestCleansUpListenersWhenFiberDisposed(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "repo rule")
	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	if err := b.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if prefix := b.composeBaselinePrefix(agent); len(prefix) != 0 {
		t.Fatal(prefix)
	}
	b.emitResult(agent, "read", "file.txt", false, nil)
	expectEqual(t, len(agent.inbox.NextStep()), 0)
}

// --- dynamic nested workspace context ---

func TestDoesNotRefreshAfterToolSignalAborted(t *testing.T) {
	isolateHomes(t)
	root := filepath.Join(tempDir(t), "virtual-repo")
	b := newBench(t, fsRecording, config(65536))
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.file(filepath.Join(root, "pkg", "AGENTS.md"), "nested")
	agent := b.agent(root, nil)
	c, cancel := context.WithCancel(context.Background())
	cancel()
	b.emitResult(agent, "read", filepath.Join("pkg", "file.txt"), false, c)
	expectEqual(t, b.fs.reads(filepath.Join(root, "pkg", "AGENTS.md")), 0)
	expectEqual(t, len(agent.inbox.NextStep()), 0)
}

func TestAttachesNestedInstructionsAfterDescendantTouch(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "baseline root rule")
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "nested package rule")
	write(t, filepath.Join(root, "pkg", "AGENTS.local.md"), "nested local overlay")
	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	b.emitResult(agent, "read", filepath.Join("pkg", "deep", "file.txt"), false, nil)
	pending := b.pending(agent)
	changes := changesOf(t, pending)
	if !hasChange(changes, ActionSet, sk("pkg", "AGENTS.md"), filepath.Join("pkg", "AGENTS.md")) || !hasChange(changes, ActionSet, sk("pkg", "AGENTS.local.md"), "") {
		t.Fatal(changes)
	}
	for _, change := range changes {
		if len(change.Digest) != 40 {
			t.Fatal(change)
		}
	}
	text := blocksText(pending.Content)
	for _, want := range []string{"Additional instructions from: " + filepath.Join("pkg", "AGENTS.md"), "nested package rule", "nested local overlay", "baseline root rule"} {
		if !strings.Contains(text, want) {
			t.Fatal(text)
		}
	}
}

func TestDoesNotAttachNestedInstructionsTwice(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "nested package rule")
	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	b.emitResult(agent, "read", filepath.Join("pkg", "deep", "file.txt"), false, nil)
	b.appendAdditionalContexts(agent)
	b.emitResult(agent, "read", filepath.Join("pkg", "deep", "file.txt"), false, nil)
	b.sync(agent)
	expectEqual(t, len(agent.inbox.NextStep()), 0)
}

func TestVersionFastPathSkipsAndRereads(t *testing.T) {
	isolateHomes(t)
	root := filepath.Join(tempDir(t), "virtual-repo")
	b := newBench(t, fsRecording, config(65536))
	path := filepath.Join(root, "pkg", "AGENTS.md")
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.versioned(path, "same package rule", "revision-1")
	b.fs.omitSizes[path] = true
	agent := b.agent(root, nil)
	b.emitResult(agent, "read", filepath.Join("pkg", "file.txt"), false, nil)
	b.appendAdditionalContexts(agent)
	b.emitResult(agent, "read", filepath.Join("pkg", "file.txt"), false, nil)
	b.sync(agent)
	expectEqual(t, b.fs.reads(path), 1)
	expectEqual(t, len(agent.inbox.NextStep()), 0)

	// A changed version is re-read; an unchanged SHA-1 refreshes metadata only.
	b.fs.versioned(path, "same package rule", "revision-2")
	b.emitResult(agent, "read", filepath.Join("pkg", "file.txt"), false, nil)
	b.sync(agent)
	b.emitResult(agent, "read", filepath.Join("pkg", "file.txt"), false, nil)
	b.sync(agent)
	expectEqual(t, b.fs.reads(path), 2)
	expectEqual(t, len(agent.inbox.NextStep()), 0)
}

func TestIsolatesVersionCachesBetweenSessions(t *testing.T) {
	isolateHomes(t)
	root := filepath.Join(tempDir(t), "virtual-repo")
	b := newBench(t, fsRecording, config(65536))
	path := filepath.Join(root, "pkg", "AGENTS.md")
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.file(path, "shared nested rule")
	first, second := b.agent(root, nil), b.agent(root, nil)
	for _, agent := range []*testAgent{first, second} {
		b.emitResult(agent, "read", filepath.Join("pkg", "file.txt"), false, nil)
		if text := blocksText(b.pending(agent).Content); !strings.Contains(text, "shared nested rule") {
			t.Fatal(text)
		}
	}
}

func TestRemovesTombstonesAndReloadsNestedInstructions(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "first package rule")
	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	touch := func() { b.emitResult(agent, "read", filepath.Join("pkg", "file.txt"), false, nil) }
	touch()
	b.appendAdditionalContexts(agent)

	_ = removeFile(filepath.Join(root, "pkg", "AGENTS.md"))
	touch()
	pending := b.pending(agent)
	expectEqual(t, changesOf(t, pending), []AgentInstructionChange{{Action: ActionRemove, Scope: sk("pkg", "AGENTS.md"), Path: filepath.Join("pkg", "AGENTS.md")}})
	expectText(t, blocksText(pending.Content), lines("<system-reminder>", "Instructions removed: "+filepath.Join("pkg", "AGENTS.md"), "",
		"The previously loaded instructions from this file no longer apply.", "</system-reminder>"))
	b.appendAdditionalContexts(agent)

	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "restored package rule")
	touch()
	pending = b.pending(agent)
	if !hasChange(changesOf(t, pending), ActionSet, sk("pkg", "AGENTS.md"), filepath.Join("pkg", "AGENTS.md")) || !strings.Contains(blocksText(pending.Content), "restored package rule") {
		t.Fatal(pending)
	}
}

func TestDoesNotReportRemovalWhileScopeUnavailable(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	b := newBench(t, fsRecording, config(65536))
	path := filepath.Join(root, "pkg", "AGENTS.md")
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.file(path, "provider package rule")
	agent := b.agent(root, nil)
	b.emitResult(agent, "read", filepath.Join("pkg", "file.txt"), false, nil)
	b.appendAdditionalContexts(agent)
	b.fs.throwOnStat[path] = true
	b.emitResult(agent, "read", filepath.Join("pkg", "file.txt"), false, nil)
	b.sync(agent)
	expectEqual(t, len(agent.inbox.NextStep()), 0)
}

func newToken() tools.ToolExecutionToken {
	return reflect.New(reflect.TypeOf(tools.ToolExecutionToken(nil)).Elem()).Interface().(tools.ToolExecutionToken)
}

func (b *bench) emitExec(exec *tools.ToolExecution, isError bool) {
	if exec.Signal == nil {
		exec.Signal = context.Background()
	}
	b.root.Emit(tools.EventResult, exec, tools.ToolExecutionResult{IsError: isError})
}

func TestIgnoresFailedAbortedAgentlessAndNonFileResults(t *testing.T) {
	isolateHomes(t)
	root := filepath.Join(tempDir(t), "virtual-repo")
	b := newBench(t, fsRecording, config(65536))
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.file(filepath.Join(root, "x", "AGENTS.md"), "never")
	agent := b.agent(root, nil)
	aborted, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		exec    tools.ToolExecution
		isError bool
	}{
		{exec: tools.ToolExecution{Name: "read", Arguments: []byte(`{"file_path":"x/file.txt"}`)}},
		{exec: tools.ToolExecution{Name: "read", Arguments: []byte(`{"file_path":"x/file.txt"}`), Agent: agent}, isError: true},
		{exec: tools.ToolExecution{Name: "read", Arguments: []byte(`{"file_path":"x/file.txt"}`), Agent: agent, Signal: aborted}},
		{exec: tools.ToolExecution{Name: "read", Arguments: []byte(`null`), Agent: agent}},
		{exec: tools.ToolExecution{Name: "read", Arguments: []byte(`{}`), Agent: agent}},
		{exec: tools.ToolExecution{Name: "read", Arguments: []byte(`{"file_path":1}`), Agent: agent}},
		{exec: tools.ToolExecution{Name: "read", Arguments: []byte(`{"file_path":" "}`), Agent: agent}},
		{exec: tools.ToolExecution{Name: "composite", Arguments: []byte(`{"file_path":"x/file.txt"}`), Agent: agent}},
	} {
		exec := tc.exec
		b.emitExec(&exec, tc.isError)
	}
	b.sync(agent)
	expectEqual(t, len(agent.inbox.NextStep()), 0)
	expectEqual(t, b.fs.reads(filepath.Join(root, "x", "AGENTS.md")), 0)
}

func appendRaw(t *testing.T, s *session.Session, eventType string, data any) {
	t.Helper()
	if _, err := s.Append(eventType, data, nil); err != nil {
		t.Fatal(err)
	}
}

func TestDefersNestedProjectionUntilStepCommits(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	b := newBench(t, fsRecording, config(65536))
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.file(filepath.Join(root, "pkg", "AGENTS.md"), "nested package rule")
	agent := b.agent(root, nil)
	appendRaw(t, agent.Session(), session.EventTurnStart, session.TurnStartData{Turn: 1})
	appendRaw(t, agent.Session(), session.EventStepStart, map[string]int{"turn": 1, "step": 1})
	outer := newToken()
	b.emitExec(&tools.ToolExecution{Token: newToken(), Parent: outer, Name: "read", Arguments: []byte(`{"file_path":"pkg/file.txt"}`), Agent: agent}, false)
	b.emitExec(&tools.ToolExecution{Token: newToken(), Parent: outer, Name: "search", Arguments: []byte(`{}`), Agent: agent}, false)
	b.emitExec(&tools.ToolExecution{Token: newToken(), Parent: outer, Name: "read", Arguments: []byte(`{"file_path":"pkg/second.txt"}`), Agent: agent}, false)
	b.emitExec(&tools.ToolExecution{Token: outer, Name: "run_code", Arguments: []byte(`{}`), Agent: agent}, false)
	b.sync(agent)
	expectEqual(t, len(agent.inbox.NextStep()), 0)

	appendRaw(t, agent.Session(), session.EventStepEnd, map[string]int{"turn": 1, "step": 1})
	if text := blocksText(b.pending(agent).Content); !strings.Contains(text, "nested package rule") {
		t.Fatal(text)
	}
}

func TestSeedsClosedStepStateFromHistory(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	b := newBench(t, fsRecording, config(65536))
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.file(filepath.Join(root, "pkg", "AGENTS.md"), "nested package rule")
	agent := b.agent(root, nil)
	appendRaw(t, agent.Session(), session.EventTurnStart, session.TurnStartData{Turn: 1})
	appendRaw(t, agent.Session(), session.EventStepStart, map[string]int{"turn": 1, "step": 1})
	appendRaw(t, agent.Session(), session.EventStepEnd, map[string]int{"turn": 1, "step": 1})
	b.emitResult(agent, "read", filepath.Join("pkg", "file.txt"), false, nil)
	if text := blocksText(b.pending(agent).Content); !strings.Contains(text, "nested package rule") {
		t.Fatal(text)
	}
}

func TestRetriesTouchWhenOnlyNoticeRendered(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), strings.Repeat("x", 1000))
	b := newBench(t, fsLocal, config(20))
	agent := b.agent(root, nil)
	b.emitResult(agent, "read", filepath.Join("pkg", "file.txt"), false, nil)
	b.sync(agent)
	expectEqual(t, len(agent.inbox.NextStep()), 0)
	// Nothing was committed, so the next touch retries.
	b.emitResult(agent, "read", filepath.Join("pkg", "file.txt"), false, nil)
	b.sync(agent)
	expectEqual(t, len(agent.inbox.NextStep()), 0)
}

// --- inbox synchronization ---

func TestMergesConcurrentResultsIntoOnePendingContext(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	b := newBench(t, fsRecording, config(65536))
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.file(filepath.Join(root, "a", "AGENTS.md"), "scope A")
	b.fs.file(filepath.Join(root, "b", "AGENTS.md"), "scope B")
	agent := b.agent(root, nil)
	b.emitResult(agent, "read", filepath.Join("a", "file.txt"), false, nil)
	b.emitResult(agent, "read", filepath.Join("b", "file.txt"), false, nil)
	b.sync(agent)
	next := agent.inbox.NextStep()
	if len(next) != 1 || !strings.Contains(blocksText(next[0].Content), "scope A") || !strings.Contains(blocksText(next[0].Content), "scope B") {
		t.Fatal(next)
	}
}

func TestKeepsOneReusableDesiredContext(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "repo rule")
	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	b.sync(agent)
	first := agent.inbox.NextStep()
	if len(first) != 1 {
		t.Fatal(first)
	}
	// An exact duplicate (recovery) collapses to one reusable context.
	duplicate := llm.CreateUserMessage(first[0].Content, first[0].Source)
	_ = agent.inbox.Append(coreagent.NextStep, duplicate)
	b.sync(agent)
	next := agent.inbox.NextStep()
	if len(next) != 1 || next[0].ID != first[0].ID {
		t.Fatal(next)
	}
}

// --- state helpers ---

func TestBaselineStateHasNoInventedProviderVersion(t *testing.T) {
	state := BaselineInstructionStateOf([]LoadedInstructionFile{lf("/repo/AGENTS.md", "AGENTS.md", "root rule")})
	change := state.Changes[sk(".", "AGENTS.md")]
	if change.Action != ActionSet || change.Path != "AGENTS.md" || len(change.Digest) != 40 || len(state.Versions) != 0 {
		t.Fatal(state)
	}
}

func TestVersionCacheCreatedAndReleasedOnlyForNonEmptyUpdates(t *testing.T) {
	isolateHomes(t)
	b := newBench(t, fsNone, nil)
	agent := b.agent("/repo", nil)
	cache := NewInstructionVersionCache()
	change := AgentInstructionChange{Action: ActionSet, Scope: sk(".", "AGENTS.md"), Path: "AGENTS.md", Digest: "digest"}
	ApplyInstructionVersionUpdates(agent.Session(), nil, cache)
	expectEqual(t, cache.Has(agent.Session()), false)
	ApplyInstructionVersionUpdates(agent.Session(), []InstructionVersionUpdate{{Change: change, State: &InstructionVersionState{Path: "AGENTS.md", Version: "v1", Digest: "digest", TrimmedDigest: "trimmed"}}}, cache)
	states, _ := cache.Get(agent.Session())
	if _, ok := states[change.Scope]; !ok {
		t.Fatal(states)
	}
	removal := change
	removal.Action = ActionRemove
	ApplyInstructionVersionUpdates(agent.Session(), []InstructionVersionUpdate{{Change: removal}}, cache)
	expectEqual(t, cache.Has(agent.Session()), false)
}

func TestReconcileSkipsExcludedVisibleBaselineScopes(t *testing.T) {
	isolateHomes(t)
	root := filepath.Join(tempDir(t), "virtual-repo")
	b := newBench(t, fsRecording, nil)
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.file(filepath.Join(root, "AGENTS.md"), "root rule")
	agent := b.agent(root, nil)
	visible := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("baseline")}, newSource(true, "identity", []AgentInstructionChange{
		{Action: ActionSet, Scope: sk(".", "AGENTS.md"), Path: "AGENTS.md", Digest: "stale"},
	}).MessageSource())
	appendMessage(t, agent.Session(), visible)
	resolved := ResolveConfig(PluginConfig{MaxBytes: 65536})
	update, err := ReconcileInstructionContext(agent, resolved, NewInstructionVersionCache(), b.fs, ReconcileOptions{
		Cwd: root, IncludeBaselineScopes: true, ExcludedBaselineScopes: map[string]bool{sk(".", "AGENTS.md"): true},
	})
	if err != nil || update == nil {
		t.Fatal(update, err)
	}
	// An excluded visible scope is removed without being probed.
	expectEqual(t, changesOf(t, update.Context), []AgentInstructionChange{{Action: ActionRemove, Scope: sk(".", "AGENTS.md"), Path: "AGENTS.md"}})
	expectEqual(t, b.fs.reads(filepath.Join(root, "AGENTS.md")), 0)

	// Without the exclusion the stale digest is replaced.
	update, err = ReconcileInstructionContext(agent, resolved, NewInstructionVersionCache(), b.fs, ReconcileOptions{Cwd: root, IncludeBaselineScopes: true})
	if err != nil || update == nil || !hasChange(changesOf(t, update.Context), ActionReplace, sk(".", "AGENTS.md"), "AGENTS.md") {
		t.Fatal(update, err)
	}
}
