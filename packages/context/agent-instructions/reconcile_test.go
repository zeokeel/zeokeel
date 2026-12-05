// Ports of the DSH tests/agent-instructions.spec.ts baseline reconciliation and
// visible-scope cases (resumed sessions, shared-agents groups, nested scopes).

package agentinstructions

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// TestReportsChangedUserGlobalInstruction is the DSH case "reports a changed
// user-global instruction through the visible-scope reconcile path".
func TestReportsChangedUserGlobalInstruction(t *testing.T) {
	home := isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "repo rule")
	write(t, filepath.Join(home, "AGENTS.md"), "global rule")
	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	b.composeBaselinePrefix(agent)

	write(t, filepath.Join(home, "AGENTS.md"), "updated global rule")
	pending := b.pending(agent)
	changes := changesOf(t, pending)
	if len(changes) != 1 || changes[0].Action != ActionReplace || changes[0].Scope != sk(UserGlobalDirectory, UserGlobalFile) {
		t.Fatalf("changes %+v", changes)
	}
	if text := blocksText(pending.Content); !strings.Contains(text, "updated global rule") {
		t.Fatal(text)
	}
}

// TestReportsChangedSharedAgentsInstruction is the DSH case "reports a changed
// shared-agents instruction through the visible-scope reconcile path".
func TestReportsChangedSharedAgentsInstruction(t *testing.T) {
	isolateHomes(t)
	root, agents := tempDir(t), tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(agents, "AGENTS.md"), "shared rule")
	pinAgentsHome(t, agents)
	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	b.composeBaselinePrefix(agent)

	write(t, filepath.Join(agents, "AGENTS.md"), "updated shared rule")
	pending := b.pending(agent)
	changes := changesOf(t, pending)
	if len(changes) != 1 || changes[0].Action != ActionReplace || changes[0].Scope != sk(AgentsGlobalDirectory, UserGlobalFile) {
		t.Fatalf("changes %+v", changes)
	}
	if text := blocksText(pending.Content); !strings.Contains(text, "updated shared rule") {
		t.Fatal(text)
	}
}

// TestQueuesRemovalWhenRenderedSharedAgentsFileDisappears is the DSH case
// "queues a removal when a rendered shared-agents file disappears".
func TestQueuesRemovalWhenRenderedSharedAgentsFileDisappears(t *testing.T) {
	isolateHomes(t)
	root, agents := tempDir(t), tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(agents, "AGENTS.md"), "shared rule")
	pinAgentsHome(t, agents)
	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	b.composeBaselinePrefix(agent)

	if err := removeFile(filepath.Join(agents, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	pending := b.pending(agent)
	changes := changesOf(t, pending)
	if len(changes) != 1 || changes[0].Action != ActionRemove || changes[0].Scope != sk(AgentsGlobalDirectory, UserGlobalFile) {
		t.Fatalf("changes %+v", changes)
	}
	if text := blocksText(pending.Content); !strings.Contains(text, "Instructions removed: $DSH_AGENTS_HOME/AGENTS.md") {
		t.Fatal(text)
	}
}

// TestRendersSharedAgentsDeltaWithoutScopeKey is the DSH case "renders a
// shared-agents delta without exposing the internal scope key".
func TestRendersSharedAgentsDeltaWithoutScopeKey(t *testing.T) {
	isolateHomes(t)
	root, agents := tempDir(t), tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "repo rule")
	pinAgentsHome(t, agents)
	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	b.composeBaselinePrefix(agent)

	write(t, filepath.Join(agents, "AGENTS.md"), "shared delta rule")
	text := blocksText(b.pending(agent).Content)
	for _, want := range []string{
		"Additional instructions from: $DSH_AGENTS_HOME/AGENTS.md",
		"These user-global instructions apply to all work.",
		"shared delta rule",
	} {
		if !strings.Contains(text, want) {
			t.Fatal(text)
		}
	}
	if strings.Contains(text, AgentsGlobalDirectory) {
		t.Fatal(text)
	}
}

// TestPromotesContentDeduplicatedSharedFile is the DSH case "promotes a
// content-deduplicated shared file when the harness-home file disappears".
func TestPromotesContentDeduplicatedSharedFile(t *testing.T) {
	home := isolateHomes(t)
	root, agents := tempDir(t), tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(home, "AGENTS.md"), "shared global rule")
	write(t, filepath.Join(agents, "AGENTS.md"), "shared global rule")
	pinAgentsHome(t, agents)
	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	b.composeBaselinePrefix(agent)
	if got := strings.Count(b.derivedText(agent), "shared global rule"); got != 1 {
		t.Fatalf("%d occurrences", got)
	}

	if err := removeFile(filepath.Join(home, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	text := blocksText(b.pending(agent).Content)
	for _, want := range []string{
		"Instructions removed: " + envHome,
		"Additional instructions from: $DSH_AGENTS_HOME/AGENTS.md",
		"shared global rule",
	} {
		if !strings.Contains(text, want) {
			t.Fatal(text)
		}
	}
	if strings.Contains(text, AgentsGlobalDirectory) {
		t.Fatal(text)
	}
}

// TestLoadsChangedSharedFileThatBaselineDeduplicated is the DSH case "loads a
// changed shared file that the baseline deduplicated".
func TestLoadsChangedSharedFileThatBaselineDeduplicated(t *testing.T) {
	home := isolateHomes(t)
	root, agents := tempDir(t), tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(home, "AGENTS.md"), "shared global rule")
	write(t, filepath.Join(agents, "AGENTS.md"), "shared global rule")
	pinAgentsHome(t, agents)
	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	b.composeBaselinePrefix(agent)

	write(t, filepath.Join(agents, "AGENTS.md"), "updated shared global rule")
	pending := b.pending(agent)
	changes := changesOf(t, pending)
	if len(changes) != 1 || changes[0].Action != ActionSet || changes[0].Scope != sk(AgentsGlobalDirectory, UserGlobalFile) {
		t.Fatalf("changes %+v", changes)
	}
	if text := blocksText(pending.Content); !strings.Contains(text, "updated shared global rule") {
		t.Fatal(text)
	}
}

// TestKeepsSharedFileCreatedLaterSuppressed is the DSH case "keeps a shared
// file created later with identical content suppressed without re-reading it".
func TestKeepsSharedFileCreatedLaterSuppressed(t *testing.T) {
	home := isolateHomes(t)
	root, agents := tempDir(t), tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(home, "AGENTS.md"), "shared global rule")
	pinAgentsHome(t, agents)
	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	b.composeBaselinePrefix(agent)

	write(t, filepath.Join(agents, "AGENTS.md"), "shared global rule")
	b.sync(agent)
	if next := agent.inbox.NextStep(); len(next) != 0 {
		t.Fatalf("inbox %+v", next)
	}
	// A second pass proves the duplicate is recognized from cached metadata
	// rather than by reading the shared file again.
	b.sync(agent)
	if next := agent.inbox.NextStep(); len(next) != 0 {
		t.Fatalf("inbox %+v", next)
	}
	if got := strings.Count(b.derivedText(agent), "shared global rule"); got != 1 {
		t.Fatalf("%d occurrences", got)
	}
}

// TestKeepsAgentsGlobalProjectDirectoryOutOfSharedScope is the DSH case "keeps
// a project directory named agents-global out of the shared global scope".
func TestKeepsAgentsGlobalProjectDirectoryOutOfSharedScope(t *testing.T) {
	home := isolateHomes(t)
	root, agents := tempDir(t), tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	cwd := filepath.Join(root, AgentsGlobalDirectory)
	write(t, filepath.Join(cwd, "AGENTS.md"), "project rule")
	pinHarnessHome(t, home)
	pinAgentsHome(t, agents)

	escapedDirectory := "." + string(filepath.Separator) + AgentsGlobalDirectory
	escapedPath := escapedDirectory + string(filepath.Separator) + "AGENTS.md"
	files, err := DiscoverBaselineInstructionFiles(DiscoverOptions{Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].DisplayPath != escapedPath {
		t.Fatalf("files %+v", files)
	}

	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(cwd, nil)
	b.composeBaselinePrefix(agent)
	if text := b.derivedText(agent); !strings.Contains(text, "Instructions from: "+escapedPath) {
		t.Fatal(text)
	}

	if err := removeFile(filepath.Join(cwd, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	pending := b.pending(agent)
	changes := changesOf(t, pending)
	if len(changes) != 1 || changes[0].Action != ActionRemove || changes[0].Scope != sk(escapedDirectory, UserGlobalFile) {
		t.Fatalf("changes %+v", changes)
	}
}

// TestQueuesRemovalForStaleVisibleNestedContext is the DSH case "queues and
// records a removal for stale visible nested context".
func TestQueuesRemovalForStaleVisibleNestedContext(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	stale := AgentInstructionsMessage("stale nested instructions")
	appendMessage(t, agent.Session(), llm.CreateUserMessage(stale.Content, newSource(false, "", []AgentInstructionChange{{
		Action: ActionSet, Scope: sk("pkg", "AGENTS.md"), Path: filepath.Join("pkg", "AGENTS.md"), Digest: "stale",
	}}).MessageSource()))

	b.composeBaselinePrefix(agent)

	var removal *llm.Message
	for _, message := range contexts(t, agent.Session()) {
		if hasChange(changesOf(t, message), ActionRemove, sk("pkg", "AGENTS.md"), filepath.Join("pkg", "AGENTS.md")) {
			removal = &message
		}
	}
	if removal == nil {
		t.Fatal(contexts(t, agent.Session()))
	}
}

// TestCombinesStartupReconciliationAndBaseline is the DSH case "combines
// startup reconciliation and baseline into one durable inbox context".
func TestCombinesStartupReconciliationAndBaseline(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), "repo rule")
	b := newBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)
	stale := AgentInstructionsMessage("stale nested instructions")
	appendMessage(t, agent.Session(), llm.CreateUserMessage(stale.Content, newSource(false, "", []AgentInstructionChange{{
		Action: ActionSet, Scope: sk("pkg", "AGENTS.md"), Path: filepath.Join("pkg", "AGENTS.md"), Digest: "stale",
	}}).MessageSource()))

	b.composeBaselinePrefix(agent)

	workspace := contexts(t, agent.Session())
	if len(workspace) != 2 {
		t.Fatalf("contexts %+v", workspace)
	}
	removal := false
	for _, message := range workspace {
		if hasChange(changesOf(t, message), ActionRemove, sk("pkg", "AGENTS.md"), filepath.Join("pkg", "AGENTS.md")) {
			removal = true
		}
	}
	if !removal {
		t.Fatalf("no removal: %+v", workspace)
	}
	if got := len(baselines(t, agent.Session())); got != 1 {
		t.Fatalf("%d baselines", got)
	}

	b.composeBaselinePrefix(agent)
	if got := len(contexts(t, agent.Session())); got != 2 {
		t.Fatalf("%d contexts", got)
	}
}

// TestTracksOnlyIncludedBaselineFilesUnderBudget is the DSH case "tracks only
// baseline files that were actually included under the byte budget".
func TestTracksOnlyIncludedBaselineFilesUnderBudget(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	cwd := filepath.Join(root, "pkg")
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "AGENTS.md"), strings.Repeat("root ", 200))
	write(t, filepath.Join(cwd, "AGENTS.md"), "package rule")
	b := newBench(t, fsLocal, config(700))
	agent := b.agent(cwd, nil)

	b.composeBaselinePrefix(agent)

	text := b.derivedText(agent)
	for _, want := range []string{"omitted AGENTS.md", "Instructions from: " + filepath.Join("pkg", "AGENTS.md") + "\n\npackage rule"} {
		if !strings.Contains(text, want) {
			t.Fatal(text)
		}
	}
}
