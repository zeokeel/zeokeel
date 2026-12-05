// Ports of the DSH tests/agent-instructions.spec.ts baseline reconciliation
// cases that switch configuration or file state between resumes, plus the
// remaining nested-metadata cases.

package agentinstructions

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// candidates returns a plugin config with a custom candidate precedence.
func candidates(maxBytes float64, names ...string) map[string]any {
	encoded := make([]any, len(names))
	for i, name := range names {
		encoded[i] = name
	}
	return map[string]any{"maxBytes": maxBytes, "instructionFileCandidates": encoded}
}

// TestKeepsSharedRootDuplicateTruncatedToZeroExcluded is the DSH case "keeps
// the shared-root duplicate of a user-global file truncated to 0 bytes excluded
// across steps and resumes".
func TestKeepsSharedRootDuplicateTruncatedToZeroExcluded(t *testing.T) {
	home := isolateHomes(t)
	root, agents := tempDir(t), tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "project instruction")
	global := strings.Repeat("global instruction ", 100)
	write(t, filepath.Join(home, "AGENTS.md"), global)
	write(t, filepath.Join(agents, "AGENTS.md"), "\n"+global+"\n")
	pinAgentsHome(t, agents)
	// A user-global file is budgeted alone, so it loses all content only at a
	// budget this small: here its chain keeps only the heading, while the
	// project chain keeps part of its file under the compact intro.
	b := newBench(t, fsLocal, config(244))
	original := b.agent(root, nil)
	b.composeBaselinePrefix(original)

	if got := len(contexts(t, original.Session())); got != 1 {
		t.Fatalf("%d contexts", got)
	}
	text := b.derivedText(original)
	for _, want := range []string{"truncated " + envHome + " from 1900 to 0 bytes", "Instructions from: AGENTS.md\n\nproject"} {
		if !strings.Contains(text, want) {
			t.Fatal(text)
		}
	}
	for _, unwanted := range []string{"global instruction", "$DSH_AGENTS_HOME"} {
		if strings.Contains(text, unwanted) {
			t.Fatal(text)
		}
	}
	for range 2 {
		b.sync(original)
		if next := original.inbox.NextStep(); len(next) != 0 {
			t.Fatalf("inbox %+v", next)
		}
	}

	firstResume := b.agent(root, original.Session().Events())
	b.composeBaselinePrefix(firstResume)
	secondResume := b.agent(root, firstResume.Session().Events())
	b.composeBaselinePrefix(secondResume)
	if got := len(contexts(t, secondResume.Session())); got != 1 {
		t.Fatalf("%d contexts", got)
	}
}

// TestKeepsDuplicateExcludedWhenOnlyDifferentDigestFits is the DSH case "keeps
// a duplicate excluded when only a different digest fits the same group
// budget".
func TestKeepsDuplicateExcludedWhenOnlyDifferentDigestFits(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	broad := strings.Repeat("broad instruction ", 100)
	write(t, filepath.Join(root, "AGENTS.md"), broad)
	write(t, filepath.Join(root, "CLAUDE.md"), "project instruction")
	write(t, filepath.Join(root, "AGENTS.local.md"), broad)
	b := newBench(t, fsLocal, config(700))
	original := b.agent(root, nil)
	b.composeBaselinePrefix(original)

	committed := contexts(t, original.Session())
	if len(committed) != 1 {
		t.Fatalf("%d contexts", len(committed))
	}
	changes := changesOf(t, committed[0])
	if len(changes) != 1 || changes[0].Scope != sk(".", "CLAUDE.md") {
		t.Fatalf("changes %+v", changes)
	}
	b.sync(original)
	if next := original.inbox.NextStep(); len(next) != 0 {
		t.Fatalf("inbox %+v", next)
	}
	resumed := b.agent(root, original.Session().Events())
	b.composeBaselinePrefix(resumed)
	if got := len(contexts(t, resumed.Session())); got != 1 {
		t.Fatalf("%d contexts", got)
	}
}

// TestRemovesVisibleBaselineFileThatLeavesBudgetSet is the DSH case "removes a
// previously visible baseline file that leaves the retained budget set".
func TestRemovesVisibleBaselineFileThatLeavesBudgetSet(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	cwd := filepath.Join(root, "pkg")
	mkdir(t, filepath.Join(root, ".git"))
	mkdir(t, cwd)
	write(t, filepath.Join(root, "AGENTS.md"), strings.Repeat("root ", 200))
	b := newBench(t, fsLocal, config(700))
	original := b.agent(cwd, nil)
	b.composeBaselinePrefix(original)

	write(t, filepath.Join(cwd, "AGENTS.md"), "package rule")
	resumed := b.agent(cwd, original.Session().Events())
	b.composeBaselinePrefix(resumed)

	if got := len(baselines(t, resumed.Session())); got != 1 {
		t.Fatalf("%d baselines", got)
	}
	committed := contexts(t, resumed.Session())
	update := committed[len(committed)-1]
	changes := changesOf(t, update)
	if len(changes) != 2 ||
		changes[0].Action != ActionRemove || changes[0].Scope != sk(".", "AGENTS.md") || changes[0].Path != "AGENTS.md" ||
		changes[1].Action != ActionSet || changes[1].Scope != sk("pkg", "AGENTS.md") {
		t.Fatalf("changes %+v", changes)
	}
}

// TestRecomposesBaselineWhenCandidatePrecedenceChanges is the DSH case
// "recomposes the baseline when candidate precedence changes between resumes".
func TestRecomposesBaselineWhenCandidatePrecedenceChanges(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "agents rule")
	write(t, filepath.Join(root, "CLAUDE.md"), "claude rule")
	originalBench := newBench(t, fsLocal, config(65536))
	original := originalBench.agent(root, nil)
	originalBench.composeBaselinePrefix(original)

	resumedBench := newBench(t, fsLocal, candidates(65536, "CLAUDE.md", "AGENTS.md"))
	resumed := resumedBench.agent(root, original.Session().Events())
	resumedBench.composeBaselinePrefix(resumed)

	visible := baselines(t, resumed.Session())
	if len(visible) != 2 {
		t.Fatalf("%d baselines", len(visible))
	}
	replacementText := blocksText(visible[len(visible)-1].Content)
	if !strings.Contains(replacementText, "replaces all earlier workspace instruction baselines") {
		t.Fatal(replacementText)
	}
	if !(strings.Index(replacementText, "Instructions from: CLAUDE.md") < strings.Index(replacementText, "Instructions from: AGENTS.md")) {
		t.Fatal(replacementText)
	}
	identities := map[string]bool{}
	for _, message := range visible {
		source, _ := sourceOf(message.Source)
		if source.baselineIdentity != nil {
			identities[*source.baselineIdentity] = true
		}
	}
	if len(identities) != 2 {
		t.Fatalf("identities %v", identities)
	}

	repeated := resumedBench.agent(root, resumed.Session().Events())
	resumedBench.composeBaselinePrefix(repeated)
	if got := len(baselines(t, repeated.Session())); got != 2 {
		t.Fatalf("%d baselines", got)
	}
}

// TestTombstonesCandidatesAcrossConfigurations is the DSH case "tombstones
// candidates removed across successive baseline configurations".
func TestTombstonesCandidatesAcrossConfigurations(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "agents rule")
	write(t, filepath.Join(root, "CLAUDE.md"), "claude rule")
	agentsBench := newBench(t, fsLocal, candidates(65536, "AGENTS.md"))
	original := agentsBench.agent(root, nil)
	agentsBench.composeBaselinePrefix(original)

	claudeBench := newBench(t, fsLocal, candidates(65536, "CLAUDE.md"))
	claudeResume := claudeBench.agent(root, original.Session().Events())
	claudeBench.composeBaselinePrefix(claudeResume)
	claudeBaselines := baselines(t, claudeResume.Session())
	claudeChanges := changesOf(t, claudeBaselines[len(claudeBaselines)-1])
	if len(claudeChanges) != 2 ||
		claudeChanges[0].Action != ActionRemove || claudeChanges[0].Scope != sk(".", "AGENTS.md") ||
		claudeChanges[1].Action != ActionSet || claudeChanges[1].Scope != sk(".", "CLAUDE.md") {
		t.Fatalf("changes %+v", claudeChanges)
	}

	restoredBench := newBench(t, fsLocal, candidates(65536, "AGENTS.md"))
	restored := restoredBench.agent(root, claudeResume.Session().Events())
	restoredBench.composeBaselinePrefix(restored)
	restoredBaselines := baselines(t, restored.Session())
	restoredChanges := changesOf(t, restoredBaselines[len(restoredBaselines)-1])
	if len(restoredChanges) != 2 ||
		restoredChanges[0].Action != ActionRemove || restoredChanges[0].Scope != sk(".", "CLAUDE.md") ||
		restoredChanges[1].Action != ActionSet || restoredChanges[1].Scope != sk(".", "AGENTS.md") {
		t.Fatalf("changes %+v", restoredChanges)
	}
}

// TestSupersedesIncompatibleVisibleBaseline is the DSH case "supersedes an
// incompatible visible baseline when no current candidate exists".
func TestSupersedesIncompatibleVisibleBaseline(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "agents rule")
	originalBench := newBench(t, fsLocal, config(65536))
	original := originalBench.agent(root, nil)
	originalBench.composeBaselinePrefix(original)

	resumedBench := newBench(t, fsLocal, candidates(65536, "POLICY.md"))
	resumed := resumedBench.agent(root, original.Session().Events())
	resumedBench.composeBaselinePrefix(resumed)

	visible := baselines(t, resumed.Session())
	if len(visible) != 2 {
		t.Fatalf("%d baselines", len(visible))
	}
	replacement := visible[len(visible)-1]
	if !strings.Contains(blocksText(replacement.Content), "No workspace instructions are currently active.") {
		t.Fatal(blocksText(replacement.Content))
	}
	changes := changesOf(t, replacement)
	if len(changes) != 1 || changes[0].Action != ActionRemove || changes[0].Scope != sk(".", "AGENTS.md") {
		t.Fatalf("changes %+v", changes)
	}

	repeated := resumedBench.agent(root, resumed.Session().Events())
	resumedBench.composeBaselinePrefix(repeated)
	if got := len(baselines(t, repeated.Session())); got != 2 {
		t.Fatalf("%d baselines", got)
	}
}

// TestKeepsDifferentSessionCwdIsolated is the DSH case "keeps different session
// cwd instruction files isolated in one context".
func TestKeepsDifferentSessionCwdIsolated(t *testing.T) {
	isolateHomes(t)
	repoA, repoB := tempDir(t), tempDir(t)
	mkdir(t, filepath.Join(repoA, ".git"))
	mkdir(t, filepath.Join(repoB, ".git"))
	write(t, filepath.Join(repoA, "AGENTS.md"), "repo A only")
	write(t, filepath.Join(repoB, "AGENTS.md"), "repo B only")
	b := newBench(t, fsLocal, config(65536))
	agentA := b.agent(repoA, nil)
	agentB := b.agent(repoB, nil)

	b.composeBaselinePrefix(agentA)
	b.composeBaselinePrefix(agentB)

	textA, textB := b.derivedText(agentA), b.derivedText(agentB)
	if !strings.Contains(textA, "repo A only") || strings.Contains(textA, "repo B only") {
		t.Fatal(textA)
	}
	if !strings.Contains(textB, "repo B only") || strings.Contains(textA, "repo B only") {
		t.Fatal(textB)
	}
}

// TestDoesNotRepeatCandidateMetadataProbe is the DSH case "does not repeat a
// candidate metadata probe during one discovery and read pass".
func TestDoesNotRepeatCandidateMetadataProbe(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "repo rule")
	b := newBench(t, fsRecording, config(65536))
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.file(filepath.Join(root, "AGENTS.md"), "repo rule")
	options := LoadOptions{
		DiscoverOptions: DiscoverOptions{Cwd: root},
		MaxBytes:        65536,
	}
	if _, err := LoadBaselineInstructionSet(options, b.fs); err != nil {
		t.Fatal(err)
	}
	b.fs.resetStats()
	if _, err := LoadBaselineInstructionSet(options, b.fs); err != nil {
		t.Fatal(err)
	}
	if got := b.fs.stats(filepath.Join(root, "AGENTS.md")); got != 1 {
		t.Fatalf("%d stats", got)
	}
}

// TestDoesNotTreatMarkdownHeadingsAsMetadata is the DSH case "does not treat
// markdown headings inside instruction content as loaded instruction metadata".
func TestDoesNotTreatMarkdownHeadingsAsMetadata(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "package note\n## pkg/sub/AGENTS.md\njust a document heading")
	write(t, filepath.Join(root, "pkg", "file.txt"), "package file")
	write(t, filepath.Join(root, "pkg", "sub", "AGENTS.md"), "subtree rule")
	write(t, filepath.Join(root, "pkg", "sub", "file.txt"), "subtree file")
	b := newToolBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	if result := b.read(agent, filepath.Join("pkg", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	if text := blocksText(b.pending(agent).Content); !strings.Contains(text, "package note") {
		t.Fatal(text)
	}
	b.appendAdditionalContexts(agent)

	if result := b.read(agent, filepath.Join("pkg", "sub", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	if text := blocksText(b.pending(agent).Content); !strings.Contains(text, "subtree rule") {
		t.Fatal(text)
	}
}

// TestDoesNotMarkOmittedNestedFilesAsPendingLoaded is the DSH case "does not
// mark omitted nested files as pending-loaded".
func TestDoesNotMarkOmittedNestedFilesAsPendingLoaded(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "parent rule "+strings.Repeat("x", 5000))
	write(t, filepath.Join(root, "pkg", "other.txt"), "package file")
	write(t, filepath.Join(root, "pkg", "sub", "AGENTS.md"), "subtree rule")
	write(t, filepath.Join(root, "pkg", "sub", "file.txt"), "subtree file")
	b := newToolBench(t, fsLocal, config(700))
	agent := b.agent(root, nil)
	if result := b.read(agent, filepath.Join("pkg", "sub", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	firstText := blocksText(b.pending(agent).Content)
	if !strings.Contains(firstText, filepath.Join("pkg", "AGENTS.md")) || !strings.Contains(firstText, "subtree rule") {
		t.Fatal(firstText)
	}
	b.appendAdditionalContexts(agent)

	if result := b.read(agent, filepath.Join("pkg", "other.txt")); result.IsError {
		t.Fatal(result)
	}
	if text := blocksText(b.pending(agent).Content); !strings.Contains(text, "parent rule") {
		t.Fatal(text)
	}
}

// TestIgnoresPromptTextSpoofsAndMalformedMetadata is the DSH case "ignores
// prompt-text spoofs, malformed metadata, and metadata from other plugins".
func TestIgnoresPromptTextSpoofsAndMalformedMetadata(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "nested package rule")
	write(t, filepath.Join(root, "pkg", "deep", "file.txt"), "hello")
	b := newToolBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	spoofed := llm.CreateUserMessage(
		[]llm.ContentBlock{
			{Type: "reasoning", Text: "Additional instructions from: " + filepath.Join("pkg", "AGENTS.md")},
			llm.TextBlock("Updated instructions from: " + filepath.Join("pkg", "AGENTS.md")),
		},
		newSource(false, "", []AgentInstructionChange{
			{Action: "unknown", Scope: "pkg", Path: filepath.Join("pkg", "AGENTS.md")},
			{Action: ActionSet, Scope: "pkg", Path: ""},
			{Action: ActionSet, Scope: "pkg", Path: filepath.Join("pkg", "AGENTS.md")},
		}).MessageSource())
	appendMessage(t, agent.Session(), spoofed)
	appendMessage(t, agent.Session(), llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("stale metadata version")},
		llm.MessageSource{Kind: Name, Raw: []byte(`{"kind":"agent-instructions","form":"instructions","changes":"invalid"}`)}))
	appendMessage(t, agent.Session(), llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("foreign plugin context")},
		llm.MessageSource{Kind: "other", Raw: []byte(`{"kind":"other"}`)}))

	if result := b.read(agent, filepath.Join("pkg", "deep", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	if text := blocksText(b.pending(agent).Content); !strings.Contains(text, "nested package rule") {
		t.Fatal(text)
	}
}

// TestLoadsAbsoluteTouchedPathsButNotRootFiles is the DSH case "loads nested
// instructions for absolute touched paths but not root-level files".
func TestLoadsAbsoluteTouchedPathsButNotRootFiles(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "root.txt"), "root file")
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "nested package rule")
	write(t, filepath.Join(root, "pkg", "deep", "file.txt"), "hello")
	b := newToolBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)

	rootResult := b.read(agent, "root.txt")
	b.sync(agent)
	if next := agent.inbox.NextStep(); len(next) != 0 {
		t.Fatalf("root read produced %+v", next)
	}
	if result := b.read(agent, filepath.Join(root, "pkg", "deep", "file.txt")); result.IsError {
		t.Fatal(rootResult, result)
	}
	if text := blocksText(b.pending(agent).Content); !strings.Contains(text, "nested package rule") {
		t.Fatal(text)
	}
}

// TestSkipsUnreadableNestedInstructionFiles is the DSH case "skips unreadable
// nested instruction files without attaching empty context".
func TestSkipsUnreadableNestedInstructionFiles(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	b := newToolBench(t, fsRecording, config(65536))
	nested := filepath.Join(root, "pkg", "AGENTS.md")
	b.fs.dir(root)
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.file(nested, "nested package rule")
	b.fs.file(filepath.Join(root, "pkg", "deep", "file.txt"), "hello")
	b.fs.throwOnRead[nested] = true
	agent := b.agent(root, nil)

	result := b.read(agent, filepath.Join("pkg", "deep", "file.txt"))
	if result.IsError {
		t.Fatal(result)
	}
	b.sync(agent)
	if next := agent.inbox.NextStep(); len(next) != 0 {
		t.Fatalf("inbox %+v", next)
	}
	if got := b.fs.reads(nested); got == 0 {
		t.Fatal("the nested candidate was never read")
	}
}

// TestHoldsBackDynamicChangeForOneByteBudget is the DSH case "holds back a
// dynamic change a one-byte positive render budget cannot represent".
func TestHoldsBackDynamicChangeForOneByteBudget(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	b := newBench(t, fsRecording, config(1))
	b.fs.dir(root)
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.file(filepath.Join(root, "pkg", "AGENTS.md"), "tiny-budget rule")
	agent := b.agent(root, nil)

	b.emitResult(agent, "read", filepath.Join("pkg", "file.txt"), false, nil)
	b.sync(agent)
	// One byte cannot semantically represent the transition, so nothing is
	// emitted and nothing commits — the uncommitted version retries on the next
	// touch instead of committing state the model never saw.
	if next := agent.inbox.NextStep(); len(next) != 0 {
		t.Fatalf("inbox %+v", next)
	}
}

// reconcileOptions are DSH's direct `reconcileInstructionContext` options.
func reconcileOptions(root string, includeBaselineScopes bool) ReconcileOptions {
	return ReconcileOptions{
		Cwd: root, IncludeBaselineScopes: includeBaselineScopes, ProjectRoot: root, Signal: context.Background(),
	}
}

// TestSkipsVisibleBaselineScopesWhenExcluded is the DSH case "skips visible
// baseline scopes when baseline scopes are excluded from reconciliation".
func TestSkipsVisibleBaselineScopesWhenExcluded(t *testing.T) {
	home := isolateHomes(t)
	root := filepath.Join(tempDir(t), "virtual-repo")
	b := newBench(t, fsRecording, config(65536))
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.file(filepath.Join(root, "AGENTS.md"), "repo rule")
	agent := b.agent(root, nil)
	loaded := BaselineInstructionStateOf([]LoadedInstructionFile{{
		AbsolutePath: filepath.Join(root, "AGENTS.md"), DisplayPath: "AGENTS.md", Content: "repo rule",
		Version: FsVersion("loaded-agents"),
	}})
	previous, ok := loaded.Changes[sk(".", "AGENTS.md")]
	if !ok {
		t.Fatal("missing AGENTS.md baseline state")
	}
	appendMessage(t, agent.Session(), llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("repo rule")},
		newSource(false, "", []AgentInstructionChange{previous}).MessageSource()))
	pinHarnessHome(t, home)
	resolved := ResolveConfig(PluginConfig{MaxBytes: 65536, LocalInstructionFileCandidates: []string{}})
	cache := NewInstructionVersionCache()

	result, err := ReconcileInstructionContext(agent, resolved, cache, b.fs, reconcileOptions(root, false))
	if err != nil {
		t.Fatal(err)
	}
	if result != nil {
		t.Fatalf("result %+v", result.Context.Source.Raw)
	}
}

// TestIgnoresUnavailableScopeAlreadyRemoved is the DSH case "ignores an
// unavailable scope whose visible state is already removed".
func TestIgnoresUnavailableScopeAlreadyRemoved(t *testing.T) {
	home := isolateHomes(t)
	root := filepath.Join(tempDir(t), "virtual-repo")
	b := newBench(t, fsRecording, config(65536))
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.throwOnStat[filepath.Join(root, "pkg", "AGENTS.md")] = true
	agent := b.agent(root, nil)
	appendMessage(t, agent.Session(), llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("removed nested instructions")},
		newSource(false, "", []AgentInstructionChange{{
			Action: ActionRemove, Scope: sk("pkg", "AGENTS.md"), Path: filepath.Join("pkg", "AGENTS.md"),
		}}).MessageSource()))
	pinHarnessHome(t, home)
	resolved := ResolveConfig(PluginConfig{
		MaxBytes: 65536, InstructionFileCandidates: []string{"AGENTS.md"}, LocalInstructionFileCandidates: []string{},
	})

	result, err := ReconcileInstructionContext(agent, resolved, NewInstructionVersionCache(), b.fs, reconcileOptions(root, false))
	if err != nil {
		t.Fatal(err)
	}
	if result != nil {
		t.Fatalf("result %+v", result.Context.Source.Raw)
	}
}

// TestLoadsOneTransitionForAliasedGlobalAndProjectScope is the DSH case "loads
// one transition when user-global and project scopes resolve to the same file".
func TestLoadsOneTransitionForAliasedGlobalAndProjectScope(t *testing.T) {
	isolateHomes(t)
	root := filepath.Join(tempDir(t), "virtual-repo")
	b := newBench(t, fsRecording, config(65536))
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.file(filepath.Join(root, "AGENTS.md"), "shared rule")
	agent := b.agent(root, nil)
	pinHarnessHome(t, root)
	resolved := ResolveConfig(PluginConfig{
		MaxBytes: 65536, InstructionFileCandidates: []string{"AGENTS.md"}, LocalInstructionFileCandidates: []string{},
	})

	result, err := ReconcileInstructionContext(agent, resolved, NewInstructionVersionCache(), b.fs, reconcileOptions(root, true))
	if err != nil {
		t.Fatal(err)
	}
	if result == nil {
		t.Fatal("no transition")
	}
	changes := changesOf(t, result.Context)
	if len(changes) != 1 || changes[0].Action != ActionSet || changes[0].Scope != sk(UserGlobalDirectory, UserGlobalFile) {
		t.Fatalf("changes %+v", changes)
	}
}

// TestPreservesColdGlobalGroupWhenDuplicateCannotBeProbed is the DSH case
// "preserves a cold global group when the unrecorded shared duplicate cannot be
// probed".
func TestPreservesColdGlobalGroupWhenDuplicateCannotBeProbed(t *testing.T) {
	home := isolateHomes(t)
	root := tempDir(t)
	agents := tempDir(t)
	b := newBench(t, fsRecording, config(65536))
	harnessPath := filepath.Join(home, UserGlobalFile)
	sharedPath := filepath.Join(agents, UserGlobalFile)
	b.fs.dir(root)
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.versioned(harnessPath, "new harness rule", FsVersion("harness-v2"))
	b.fs.versioned(sharedPath, "shared global rule", FsVersion("shared-v1"))
	agent := b.agent(root, nil)
	baseline := BaselineInstructionStateOf([]LoadedInstructionFile{{
		AbsolutePath: harnessPath, DisplayPath: envHome, Content: "shared global rule", Version: FsVersion("harness-v1"),
	}})
	changes := make([]AgentInstructionChange, 0, len(baseline.Changes))
	for _, scope := range baseline.Order {
		changes = append(changes, baseline.Changes[scope])
	}
	appendMessage(t, agent.Session(), llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("shared global rule")},
		newSource(false, "", changes).MessageSource()))
	pinHarnessHome(t, home)
	pinAgentsHome(t, agents)
	resolved := ResolveConfig(PluginConfig{MaxBytes: 65536})
	cache := NewInstructionVersionCache()
	b.fs.throwOnStat[sharedPath] = true

	result, err := ReconcileInstructionContext(agent, resolved, cache, b.fs, reconcileOptions(root, true))
	if err != nil {
		t.Fatal(err)
	}
	if result != nil {
		t.Fatalf("result %+v", result.Context.Source.Raw)
	}
	if states, _ := cache.Get(agent.Session()); len(states) != 0 {
		t.Fatalf("cached %+v", states)
	}

	delete(b.fs.throwOnStat, sharedPath)
	recovered, err := ReconcileInstructionContext(agent, resolved, cache, b.fs, reconcileOptions(root, true))
	if err != nil {
		t.Fatal(err)
	}
	if recovered == nil {
		t.Fatal("no recovery")
	}
	changes = changesOf(t, recovered.Context)
	if len(changes) != 2 ||
		changes[0].Action != ActionReplace || changes[0].Scope != sk(UserGlobalDirectory, UserGlobalFile) || changes[0].Path != envHome ||
		changes[1].Action != ActionSet || changes[1].Scope != sk(AgentsGlobalDirectory, UserGlobalFile) {
		t.Fatalf("changes %+v", changes)
	}
	if text := blocksText(recovered.Context.Content); !strings.Contains(text, "These user-global instructions apply to all work.") {
		t.Fatal(text)
	}
}

// TestPreservesGlobalGroupWhenHiddenDuplicateFails is the DSH table case
// "preserves the global group when a hidden duplicate has a $failure failure
// and its winner is $winner".
func TestPreservesGlobalGroupWhenHiddenDuplicateFails(t *testing.T) {
	for _, testCase := range []struct {
		failure string
		winner  string
	}{
		{"metadata", "edit"}, {"metadata", "delete"}, {"read", "edit"}, {"read", "delete"},
	} {
		t.Run(testCase.failure+"-"+testCase.winner, func(t *testing.T) {
			home := isolateHomes(t)
			root, agents := tempDir(t), tempDir(t)
			pinHarnessHome(t, home)
			pinAgentsHome(t, agents)
			b := newBench(t, fsRecording, config(65536))
			harnessPath := filepath.Join(home, UserGlobalFile)
			sharedPath := filepath.Join(agents, UserGlobalFile)
			b.fs.dir(root)
			b.fs.dir(filepath.Join(root, ".git"))
			b.fs.versioned(harnessPath, "shared global rule", FsVersion("harness-v1"))
			b.fs.versioned(sharedPath, "shared global rule", FsVersion("shared-v1"))
			agent := b.agent(root, nil)
			b.composeBaselinePrefix(agent)

			if got := strings.Count(b.derivedText(agent), "shared global rule"); got != 1 {
				t.Fatalf("%d occurrences", got)
			}
			if strings.Contains(b.derivedText(agent), "$DSH_AGENTS_HOME/AGENTS.md") {
				t.Fatal(b.derivedText(agent))
			}
			b.sync(agent)
			if next := agent.inbox.NextStep(); len(next) != 0 {
				t.Fatalf("inbox %+v", next)
			}

			if testCase.winner == "edit" {
				b.fs.versioned(harnessPath, "new harness rule", FsVersion("harness-v2"))
			} else {
				b.fs.remove(harnessPath)
			}
			failures := b.fs.throwOnStat
			if testCase.failure == "read" {
				failures = b.fs.throwOnRead
			}
			failures[sharedPath] = true
			b.sync(agent)

			if next := agent.inbox.NextStep(); len(next) != 0 {
				t.Fatalf("inbox %+v", next)
			}
			if got := len(baselines(t, agent.Session())); got != 1 {
				t.Fatalf("%d baselines", got)
			}

			delete(failures, sharedPath)
			pending := b.pending(agent)
			changes := changesOf(t, pending)
			wantAction := ActionReplace
			if testCase.winner == "delete" {
				wantAction = ActionRemove
			}
			if len(changes) != 2 ||
				changes[0].Action != wantAction || changes[0].Scope != sk(UserGlobalDirectory, UserGlobalFile) || changes[0].Path != envHome ||
				changes[1].Action != ActionSet || changes[1].Scope != sk(AgentsGlobalDirectory, UserGlobalFile) {
				t.Fatalf("changes %+v", changes)
			}
			recoveredText := blocksText(pending.Content)
			prefix := "Updated instructions from: "
			if testCase.winner == "delete" {
				prefix = "Instructions removed: "
			}
			for _, want := range []string{
				prefix + envHome,
				"Additional instructions from: $DSH_AGENTS_HOME/AGENTS.md",
				"These user-global instructions apply to all work.",
			} {
				if !strings.Contains(recoveredText, want) {
					t.Fatal(recoveredText)
				}
			}
			if got := strings.Count(recoveredText, "shared global rule"); got != 1 {
				t.Fatalf("%d occurrences: %s", got, recoveredText)
			}
			if testCase.winner == "edit" && !strings.Contains(recoveredText, "new harness rule") {
				t.Fatal(recoveredText)
			}

			b.appendAdditionalContexts(agent)
			for range 2 {
				b.sync(agent)
				if next := agent.inbox.NextStep(); len(next) != 0 {
					t.Fatalf("inbox %+v", next)
				}
			}
			if got := len(baselines(t, agent.Session())); got != 1 {
				t.Fatalf("%d baselines", got)
			}
		})
	}
}

// TestKeepsGlobalGroupFrozenAcrossProjectAlias is the DSH table case "keeps a
// user-global group frozen across a project alias during $failure".
func TestKeepsGlobalGroupFrozenAcrossProjectAlias(t *testing.T) {
	for _, failure := range []string{"shared-stat", "shared-read", "home-stat-once"} {
		t.Run(failure, func(t *testing.T) {
			isolateHomes(t)
			root, agents := tempDir(t), tempDir(t)
			pinHarnessHome(t, root)
			pinAgentsHome(t, agents)
			b := newBench(t, fsRecording, config(65536))
			homePath := filepath.Join(root, "AGENTS.md")
			sharedPath := filepath.Join(agents, "AGENTS.md")
			b.fs.dir(root)
			b.fs.dir(filepath.Join(root, ".git"))
			b.fs.versioned(homePath, "global rule A", FsVersion("home-v1"))
			b.fs.versioned(sharedPath, "global rule A", FsVersion("shared-v1"))
			agent := b.agent(root, nil)
			b.composeBaselinePrefix(agent)
			baseline := baselines(t, agent.Session())
			if len(baseline) != 1 {
				t.Fatalf("%d baselines", len(baseline))
			}
			changes := changesOf(t, baseline[0])
			if len(changes) != 1 || changes[0].Action != ActionSet || changes[0].Scope != sk(UserGlobalDirectory, UserGlobalFile) {
				t.Fatalf("changes %+v", changes)
			}

			b.fs.versioned(homePath, "global rule B", FsVersion("home-v2"))
			switch failure {
			case "shared-stat":
				b.fs.throwOnStat[sharedPath] = true
			case "shared-read":
				b.fs.throwOnRead[sharedPath] = true
			case "home-stat-once":
				b.fs.failStatOnce[homePath] = true
			}
			b.sync(agent)
			if next := agent.inbox.NextStep(); len(next) != 0 {
				t.Fatalf("inbox %+v", next)
			}

			b.fs.throwOnStat = map[string]bool{}
			b.fs.throwOnRead = map[string]bool{}
			recovered := b.pending(agent)
			changes = changesOf(t, recovered)
			if len(changes) != 2 ||
				changes[0].Action != ActionReplace || changes[0].Scope != sk(UserGlobalDirectory, UserGlobalFile) ||
				changes[1].Action != ActionSet || changes[1].Scope != sk(AgentsGlobalDirectory, UserGlobalFile) {
				t.Fatalf("changes %+v", changes)
			}
			text := blocksText(recovered.Content)
			if !strings.Contains(text, "Updated instructions from: "+envHome) ||
				!strings.Contains(text, "Additional instructions from: $DSH_AGENTS_HOME/AGENTS.md") ||
				strings.Contains(text, "Additional instructions from: AGENTS.md") {
				t.Fatal(text)
			}
			b.appendAdditionalContexts(agent)
			b.sync(agent)
			if next := agent.inbox.NextStep(); len(next) != 0 {
				t.Fatalf("inbox %+v", next)
			}
		})
	}
}

// TestCachesRemovedDuplicateAndPromotesIt is the DSH table case "caches a
// removed duplicate after $formation and promotes it after winner $winner".
func TestCachesRemovedDuplicateAndPromotesIt(t *testing.T) {
	for _, testCase := range []struct {
		formation string
		winner    string
	}{
		{"shared-edited", "edit"}, {"shared-edited", "delete"}, {"home-edited", "edit"}, {"home-edited", "delete"},
	} {
		t.Run(testCase.formation+"-"+testCase.winner, func(t *testing.T) {
			home := isolateHomes(t)
			root, agents := tempDir(t), tempDir(t)
			pinHarnessHome(t, home)
			pinAgentsHome(t, agents)
			b := newBench(t, fsRecording, config(65536))
			harnessPath := filepath.Join(home, UserGlobalFile)
			sharedPath := filepath.Join(agents, UserGlobalFile)
			duplicateText := "global rule B"
			b.fs.dir(root)
			b.fs.dir(filepath.Join(root, ".git"))
			harnessContent, sharedContent := "harness rule A", duplicateText
			if testCase.formation == "shared-edited" {
				harnessContent, sharedContent = duplicateText, "shared rule A"
			}
			b.fs.versioned(harnessPath, harnessContent, FsVersion("harness-v1"))
			b.fs.versioned(sharedPath, sharedContent, FsVersion("shared-v1"))
			agent := b.agent(root, nil)
			b.composeBaselinePrefix(agent)
			for _, want := range []string{"Instructions from: " + envHome, "Instructions from: $DSH_AGENTS_HOME/AGENTS.md"} {
				if !strings.Contains(b.derivedText(agent), want) {
					t.Fatal(b.derivedText(agent))
				}
			}

			if testCase.formation == "shared-edited" {
				b.fs.versioned(sharedPath, duplicateText, FsVersion("shared-v2"))
			} else {
				b.fs.versioned(harnessPath, duplicateText, FsVersion("harness-v2"))
			}
			removal := b.pending(agent)
			if !hasChange(changesOf(t, removal), ActionRemove, sk(AgentsGlobalDirectory, UserGlobalFile), "$DSH_AGENTS_HOME/AGENTS.md") {
				t.Fatalf("changes %+v", changesOf(t, removal))
			}
			if text := blocksText(removal.Content); !strings.Contains(text, "Instructions removed: $DSH_AGENTS_HOME/AGENTS.md") {
				t.Fatal(text)
			}
			b.appendAdditionalContexts(agent)

			b.fs.mu.Lock()
			b.fs.readTargets = nil
			b.fs.mu.Unlock()
			for range 2 {
				b.sync(agent)
				if next := agent.inbox.NextStep(); len(next) != 0 {
					t.Fatalf("inbox %+v", next)
				}
			}
			if got := b.fs.reads(sharedPath); got != 0 {
				t.Fatalf("re-read the suppressed duplicate %d times", got)
			}

			if testCase.winner == "edit" {
				b.fs.versioned(harnessPath, "harness rule C", FsVersion("harness-v3"))
			} else {
				b.fs.remove(harnessPath)
			}
			promotion := b.pending(agent)
			changes := changesOf(t, promotion)
			wantAction := ActionReplace
			if testCase.winner == "delete" {
				wantAction = ActionRemove
			}
			if len(changes) != 2 ||
				changes[0].Action != wantAction || changes[0].Scope != sk(UserGlobalDirectory, UserGlobalFile) || changes[0].Path != envHome ||
				changes[1].Action != ActionSet || changes[1].Scope != sk(AgentsGlobalDirectory, UserGlobalFile) {
				t.Fatalf("changes %+v", changes)
			}
			promotedText := blocksText(promotion.Content)
			for _, want := range []string{
				"Additional instructions from: $DSH_AGENTS_HOME/AGENTS.md",
				"These user-global instructions apply to all work.",
			} {
				if !strings.Contains(promotedText, want) {
					t.Fatal(promotedText)
				}
			}
			if got := strings.Count(promotedText, duplicateText); got != 1 {
				t.Fatalf("%d occurrences: %s", got, promotedText)
			}
			if got := b.fs.reads(sharedPath); got != 1 {
				t.Fatalf("%d reads of the promoted duplicate", got)
			}
			b.appendAdditionalContexts(agent)

			for range 2 {
				b.sync(agent)
				if next := agent.inbox.NextStep(); len(next) != 0 {
					t.Fatalf("inbox %+v", next)
				}
			}
			if got := b.fs.reads(sharedPath); got != 1 {
				t.Fatalf("%d reads after settling", got)
			}
			if got := len(baselines(t, agent.Session())); got != 1 {
				t.Fatalf("%d baselines", got)
			}
		})
	}
}

// TestKeepsUnavailableActiveCandidateGroupsUnchanged is the DSH table case
// "keeps unavailable active candidate groups unchanged with cold and warm
// caches when authority is $s".
func TestKeepsUnavailableActiveCandidateGroupsUnchanged(t *testing.T) {
	for _, authority := range []string{"visible", "claimed"} {
		t.Run(authority, func(t *testing.T) {
			home := isolateHomes(t)
			root := filepath.Join(tempDir(t), "virtual-repo")
			b := newBench(t, fsRecording, config(65536))
			b.fs.dir(filepath.Join(root, ".git"))
			b.fs.file(filepath.Join(root, "pkg", "CLAUDE.md"), "nested rule")
			b.fs.throwOnStat[filepath.Join(root, "pkg", "AGENTS.md")] = true
			agent := b.agent(root, nil)
			agentsScope := sk("pkg", "AGENTS.md")
			loaded := BaselineInstructionStateOf([]LoadedInstructionFile{{
				AbsolutePath: filepath.Join(root, "pkg", "AGENTS.md"),
				DisplayPath:  filepath.Join("pkg", "AGENTS.md"),
				Content:      "nested rule",
				Version:      FsVersion("loaded-agents"),
			}})
			previous, ok := loaded.Changes[agentsScope]
			if !ok {
				t.Fatal("missing AGENTS.md baseline state")
			}
			authoritative := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("nested rule")},
				newSource(false, "", []AgentInstructionChange{previous}).MessageSource())
			authorityMessages := []llm.Message{}
			if authority == "visible" {
				appendMessage(t, agent.Session(), authoritative)
			} else {
				authorityMessages = []llm.Message{authoritative}
			}
			pinHarnessHome(t, home)
			pending := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("pending baseline duplicate")},
				newSource(false, "", []AgentInstructionChange{{Action: ActionSet, Scope: sk(".", "AGENTS.md"), Path: "AGENTS.md"}}).MessageSource())

			for _, names := range [][]string{{"AGENTS.md", "CLAUDE.md"}, {"CLAUDE.md", "AGENTS.md"}} {
				resolved := ResolveConfig(PluginConfig{
					MaxBytes: 65536, InstructionFileCandidates: names, LocalInstructionFileCandidates: []string{},
				})
				coldCache := NewInstructionVersionCache()
				warmCache := NewInstructionVersionCache()
				updates := make([]InstructionVersionUpdate, 0, len(loaded.Versions))
				for scope, state := range loaded.Versions {
					updates = append(updates, InstructionVersionUpdate{
						Change: AgentInstructionChange{Scope: scope}, State: ptr(state),
					})
				}
				ApplyInstructionVersionUpdates(agent.Session(), updates, warmCache)
				if !warmCache.Has(agent.Session()) {
					t.Fatal("warm cache not seeded")
				}
				options := reconcileOptions(root, false)
				options.AuthorityMessages = authorityMessages
				options.ScopeMessages = []llm.Message{pending}

				cold, err := ReconcileInstructionContext(agent, resolved, coldCache, b.fs, options)
				if err != nil {
					t.Fatal(err)
				}
				warm, err := ReconcileInstructionContext(agent, resolved, warmCache, b.fs, options)
				if err != nil {
					t.Fatal(err)
				}
				if cold != nil || warm != nil {
					t.Fatalf("cold %+v warm %+v", cold, warm)
				}
			}
		})
	}
}

// rewriteUserMessageEvent replaces one user/message event's payload, keeping
// the envelope (DSH's spec rewrites a recorded baseline with
// `{ ...event, data: { ...event.data, content, source } }`).
func rewriteUserMessageEvent(t *testing.T, event session.SessionEvent, message llm.Message) session.SessionEvent {
	t.Helper()
	encoded, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	envelope := map[string]json.RawMessage{}
	typeJSON, _ := json.Marshal(event.Type)
	seqJSON, _ := json.Marshal(int(event.Seq))
	timeJSON, _ := json.Marshal(event.Time)
	envelope["type"], envelope["seq"], envelope["time"], envelope["data"] = typeJSON, seqJSON, timeJSON, encoded
	if event.SurfaceOp != nil {
		var op any = "append"
		if event.SurfaceOp.Replace {
			op = map[string]any{"op": "replace", "startSeq": int(event.SurfaceOp.StartSeq), "endSeq": int(event.SurfaceOp.EndSeq)}
		}
		raw, _ := json.Marshal(op)
		envelope["surfaceOp"] = raw
	}
	if event.SourceEventSeqs != nil {
		raw, _ := json.Marshal(event.SourceEventSeqs)
		envelope["sourceEventSeqs"] = raw
	}
	encodedEnvelope, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	value, err := sf.ParseJSON(encodedEnvelope)
	if err != nil {
		t.Fatal(err)
	}
	rewritten, err := session.EventFromValue(value)
	if err != nil {
		t.Fatal(err)
	}
	return rewritten
}

// TestAddsUserGlobalFileThatResumedBaselineOmitted is the DSH case "adds the
// user-global file that a resumed single-budget baseline omitted as one
// additional transition".
func TestAddsUserGlobalFileThatResumedBaselineOmitted(t *testing.T) {
	home := isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	projectRule := strings.Repeat("project rule ", 20)
	globalRule := strings.Repeat("global rule ", 20)
	write(t, filepath.Join(root, "AGENTS.md"), projectRule)
	write(t, filepath.Join(home, "AGENTS.md"), globalRule)
	b := newBench(t, fsLocal, config(700))
	original := b.agent(root, nil)
	b.composeBaselinePrefix(original)
	if text := b.derivedText(original); !strings.Contains(text, "Instructions from: "+envHome) {
		t.Fatal(text)
	}
	userGlobalScope := sk(UserGlobalDirectory, UserGlobalFile)

	// The fixture models a log recorded under one shared budget: the same
	// identity, a baseline with only the project file, and its omission notice.
	recorded := make([]session.SessionEvent, 0, len(original.Session().Events()))
	rewrittenBaselines := 0
	for _, event := range original.Session().Events() {
		if event.Type != session.EventUserMessage {
			recorded = append(recorded, event)
			continue
		}
		message, err := session.DecodeData[llm.Message](event)
		if err != nil {
			t.Fatal(err)
		}
		source, ok := sourceOf(message.Source)
		if !ok || source.baselineIdentity == nil {
			recorded = append(recorded, event)
			continue
		}
		text := strings.Join([]string{
			"<system-reminder>",
			"Workspace instruction budget 700 bytes: omitted " + envHome,
			"",
			baselineIntro,
			"",
			"Instructions from: AGENTS.md",
			"",
			projectRule,
			"</system-reminder>",
		}, "\n")
		changes := make([]AgentInstructionChange, 0, len(source.changes))
		for _, change := range source.changes {
			if change.Scope == userGlobalScope {
				continue
			}
			changes = append(changes, change)
		}
		message.Content = []llm.ContentBlock{llm.TextBlock(text)}
		message.Source = newSource(true, *source.baselineIdentity, changes).MessageSource()
		recorded = append(recorded, rewriteUserMessageEvent(t, event, message))
		rewrittenBaselines++
	}
	if rewrittenBaselines != 1 {
		t.Fatalf("%d rewritten baselines", rewrittenBaselines)
	}

	resumed := b.agent(root, recorded)
	b.composeBaselinePrefix(resumed)

	if got := len(baselines(t, resumed.Session())); got != 1 {
		t.Fatalf("%d baselines", got)
	}
	var transitions []llm.Message
	for _, message := range contexts(t, resumed.Session()) {
		if source, _ := sourceOf(message.Source); !source.baseline {
			transitions = append(transitions, message)
		}
	}
	if len(transitions) != 1 {
		t.Fatalf("%d transitions", len(transitions))
	}
	changes := changesOf(t, transitions[0])
	if len(changes) != 1 || changes[0].Action != ActionSet || changes[0].Scope != userGlobalScope || changes[0].Path != envHome {
		t.Fatalf("changes %+v", changes)
	}
	want := strings.Join([]string{
		"Additional instructions from: " + envHome,
		"",
		"These user-global instructions apply to all work. " + additionalGuidance,
		"",
		globalRule,
	}, "\n")
	if text := blocksText(transitions[0].Content); !strings.Contains(text, want) {
		t.Fatalf("%q\n want %q", text, want)
	}
}
