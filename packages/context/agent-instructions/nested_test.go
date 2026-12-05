// Ports of the DSH tests/agent-instructions.spec.ts nested sibling-scope and
// resumed-history cases (dynamic workspace context injection).

package agentinstructions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReconcilesDistinctSiblingCandidates is the DSH case "reconciles distinct
// sibling candidates as independent scopes".
func TestReconcilesDistinctSiblingCandidates(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "native package rule")
	write(t, filepath.Join(root, "pkg", "CLAUDE.md"), "sibling package rule")
	write(t, filepath.Join(root, "pkg", "file.txt"), "hello")
	b := newToolBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)

	if result := b.read(agent, filepath.Join("pkg", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	firstText := blocksText(b.pending(agent).Content)
	for _, want := range []string{"native package rule", "sibling package rule"} {
		if !strings.Contains(firstText, want) {
			t.Fatal(firstText)
		}
	}
	b.appendAdditionalContexts(agent)
	if err := removeFile(filepath.Join(root, "pkg", "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if result := b.read(agent, filepath.Join("pkg", "file.txt")); result.IsError {
		t.Fatal(result)
	}

	// Removing one candidate only removes its own scope; the sibling scope is
	// untouched.
	pending := b.pending(agent)
	changes := changesOf(t, pending)
	if len(changes) != 1 || changes[0].Action != ActionRemove || changes[0].Scope != sk("pkg", "AGENTS.md") {
		t.Fatalf("changes %+v", changes)
	}
	text := blocksText(pending.Content)
	if !strings.Contains(text, "Instructions removed: "+filepath.Join("pkg", "AGENTS.md")) || strings.Contains(text, "sibling package rule") {
		t.Fatal(text)
	}
}

// TestDropsNewlyDiscoveredDuplicateSibling is the DSH case "drops a newly
// discovered sibling whose content duplicates an earlier candidate in the
// scope".
func TestDropsNewlyDiscoveredDuplicateSibling(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "nested rule")
	write(t, filepath.Join(root, "pkg", "CLAUDE.md"), "nested rule")
	write(t, filepath.Join(root, "pkg", "deep", "file.txt"), "hello")
	b := newToolBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)

	if result := b.read(agent, filepath.Join("pkg", "deep", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	pending := b.pending(agent)
	changes := changesOf(t, pending)
	if len(changes) != 1 || changes[0].Action != ActionSet || changes[0].Scope != sk("pkg", "AGENTS.md") {
		t.Fatalf("changes %+v", changes)
	}
	text := blocksText(pending.Content)
	if got := strings.Count(text, "nested rule"); got != 1 {
		t.Fatalf("%d occurrences: %s", got, text)
	}
	if !strings.Contains(text, "Additional instructions from: "+filepath.Join("pkg", "AGENTS.md")) {
		t.Fatal(text)
	}
	if strings.Contains(text, filepath.Join("pkg", "CLAUDE.md")) {
		t.Fatal(text)
	}
}

// TestRemovesSiblingWhenContentBecomesDuplicate is the DSH case "removes a
// previously rendered sibling once its content becomes a duplicate of an
// earlier candidate".
func TestRemovesSiblingWhenContentBecomesDuplicate(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "canonical nested rule")
	write(t, filepath.Join(root, "pkg", "CLAUDE.md"), "initial divergent nested rule")
	write(t, filepath.Join(root, "pkg", "file.txt"), "hello")
	b := newToolBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)

	if result := b.read(agent, filepath.Join("pkg", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	firstText := blocksText(b.pending(agent).Content)
	for _, want := range []string{"canonical nested rule", "initial divergent nested rule"} {
		if !strings.Contains(firstText, want) {
			t.Fatal(firstText)
		}
	}
	b.appendAdditionalContexts(agent)
	write(t, filepath.Join(root, "pkg", "CLAUDE.md"), "canonical nested rule")
	if result := b.read(agent, filepath.Join("pkg", "file.txt")); result.IsError {
		t.Fatal(result)
	}

	convergence := b.pending(agent)
	changes := changesOf(t, convergence)
	if len(changes) != 1 || changes[0].Action != ActionRemove || changes[0].Scope != sk("pkg", "CLAUDE.md") {
		t.Fatalf("changes %+v", changes)
	}
	if text := blocksText(convergence.Content); !strings.Contains(text, "Instructions removed: "+filepath.Join("pkg", "CLAUDE.md")) {
		t.Fatal(text)
	}
}

// TestRemovesUnchangedSiblingWhenEarlierCandidateMatches is the DSH case
// "removes an unchanged sibling when an earlier candidate changes to match its
// content".
func TestRemovesUnchangedSiblingWhenEarlierCandidateMatches(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "primary nested rule")
	write(t, filepath.Join(root, "pkg", "CLAUDE.md"), "secondary nested rule")
	write(t, filepath.Join(root, "pkg", "file.txt"), "hello")
	b := newToolBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)

	if result := b.read(agent, filepath.Join("pkg", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	b.appendAdditionalContexts(agent)
	// Only the earlier candidate changes; the sibling stays byte-identical but
	// now duplicates it.
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "secondary nested rule")
	if result := b.read(agent, filepath.Join("pkg", "file.txt")); result.IsError {
		t.Fatal(result)
	}

	pending := b.pending(agent)
	changes := changesOf(t, pending)
	if len(changes) != 2 ||
		changes[0].Action != ActionReplace || changes[0].Scope != sk("pkg", "AGENTS.md") ||
		changes[1].Action != ActionRemove || changes[1].Scope != sk("pkg", "CLAUDE.md") {
		t.Fatalf("changes %+v", changes)
	}
	text := blocksText(pending.Content)
	for _, want := range []string{
		"Instructions removed: " + filepath.Join("pkg", "CLAUDE.md"),
		"Updated instructions from: " + filepath.Join("pkg", "AGENTS.md"),
	} {
		if !strings.Contains(text, want) {
			t.Fatal(text)
		}
	}
}

// TestRemovesLoadedInstructionsWhenNoCandidateRemains is the DSH case "removes
// previously loaded instructions when no candidate remains in the scope".
func TestRemovesLoadedInstructionsWhenNoCandidateRemains(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "package rule")
	write(t, filepath.Join(root, "pkg", "file.txt"), "hello")
	b := newToolBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)

	if result := b.read(agent, filepath.Join("pkg", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	b.appendAdditionalContexts(agent)
	if err := removeFile(filepath.Join(root, "pkg", "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if result := b.read(agent, filepath.Join("pkg", "file.txt")); result.IsError {
		t.Fatal(result)
	}

	pending := b.pending(agent)
	changes := changesOf(t, pending)
	if len(changes) != 1 || changes[0].Action != ActionRemove || changes[0].Scope != sk("pkg", "AGENTS.md") {
		t.Fatalf("changes %+v", changes)
	}
	expectText(t, blocksText(pending.Content), strings.Join([]string{
		"<system-reminder>",
		"Instructions removed: " + filepath.Join("pkg", "AGENTS.md"),
		"",
		"The previously loaded instructions from this file no longer apply.",
		"</system-reminder>",
	}, "\n"))
}

// TestRemovesInstructionFileResolvingToDirectory is the DSH case "removes a
// previously loaded instruction file once it resolves to a directory through a
// symlink".
func TestRemovesInstructionFileResolvingToDirectory(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "package rule")
	write(t, filepath.Join(root, "pkg", "file.txt"), "hello")
	b := newToolBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)

	if result := b.read(agent, filepath.Join("pkg", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	if text := blocksText(b.pending(agent).Content); !strings.Contains(text, "package rule") {
		t.Fatal(text)
	}
	b.appendAdditionalContexts(agent)

	// The candidate now resolves through a symlink to a directory. A non-file
	// target is a confirmed absence (not unavailable), so the loaded scope is
	// removed; an unavailable classification would emit no change at all.
	if err := removeFile(filepath.Join(root, "pkg", "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	mkdir(t, filepath.Join(root, "pkg", "elsewhere"))
	if err := os.Symlink(filepath.Join(root, "pkg", "elsewhere"), filepath.Join(root, "pkg", "AGENTS.md")); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	if result := b.read(agent, filepath.Join("pkg", "file.txt")); result.IsError {
		t.Fatal(result)
	}

	pending := b.pending(agent)
	changes := changesOf(t, pending)
	if len(changes) != 1 || changes[0].Action != ActionRemove || changes[0].Scope != sk("pkg", "AGENTS.md") {
		t.Fatalf("changes %+v", changes)
	}
	if text := blocksText(pending.Content); !strings.Contains(text, "Instructions removed: "+filepath.Join("pkg", "AGENTS.md")) {
		t.Fatal(text)
	}
}

// TestLoadsCandidateAgainAfterRemovalTombstone is the DSH case "loads a
// candidate again after a logged removal tombstone".
func TestLoadsCandidateAgainAfterRemovalTombstone(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "first package rule")
	write(t, filepath.Join(root, "pkg", "file.txt"), "hello")
	b := newToolBench(t, fsLocal, config(65536))
	agent := b.agent(root, nil)

	if result := b.read(agent, filepath.Join("pkg", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	b.appendAdditionalContexts(agent)
	if err := removeFile(filepath.Join(root, "pkg", "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if result := b.read(agent, filepath.Join("pkg", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	b.appendAdditionalContexts(agent)
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "restored package rule")

	if result := b.read(agent, filepath.Join("pkg", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	pending := b.pending(agent)
	changes := changesOf(t, pending)
	if len(changes) != 1 || changes[0].Action != ActionSet || changes[0].Scope != sk("pkg", "AGENTS.md") {
		t.Fatalf("changes %+v", changes)
	}
	text := blocksText(pending.Content)
	if !strings.Contains(text, "Additional instructions from: "+filepath.Join("pkg", "AGENTS.md")) || !strings.Contains(text, "restored package rule") {
		t.Fatal(text)
	}
}

// TestDoesNotReportRemovalWhileProviderScopeUnavailable is the DSH case "does
// not report removal when a previously loaded scope is temporarily
// unavailable".
func TestDoesNotReportRemovalWhileProviderScopeUnavailable(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	b := newToolBench(t, fsRecording, config(65536))
	b.fs.dir(root)
	b.fs.dir(filepath.Join(root, ".git"))
	b.fs.file(filepath.Join(root, "pkg", "AGENTS.md"), "provider package rule")
	b.fs.file(filepath.Join(root, "pkg", "file.txt"), "hello")
	agent := b.agent(root, nil)

	if result := b.read(agent, filepath.Join("pkg", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	if result := b.read(agent, filepath.Join("pkg", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	first := b.pending(agent)
	if !strings.Contains(blocksText(first.Content), "provider package rule") {
		t.Fatal(blocksText(first.Content))
	}
	b.appendAdditionalContexts(agent)
	b.fs.throwOnStat[filepath.Join(root, "pkg", "AGENTS.md")] = true
	if result := b.read(agent, filepath.Join("pkg", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	b.sync(agent)
	if next := agent.inbox.NextStep(); len(next) != 0 {
		t.Fatalf("inbox %+v", next)
	}
}

// TestDerivesLoadedNestedInstructionsFromResumedHistory is the DSH case
// "derives loaded nested instructions from resumed session history instead of
// duplicating them".
func TestDerivesLoadedNestedInstructionsFromResumedHistory(t *testing.T) {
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
	resumed := b.resume(root, agent.Session().Events())

	if result := b.read(resumed, filepath.Join("pkg", "deep", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	if result := b.read(resumed, filepath.Join("pkg", "deep", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	b.sync(resumed)
	if next := resumed.inbox.NextStep(); len(next) != 0 {
		t.Fatalf("inbox %+v", next)
	}
}

// TestAppendsUpdateDuringResumedPrefixComposition is the DSH case "appends an
// update during resumed prefix composition when visible nested instructions
// changed offline".
func TestAppendsUpdateDuringResumedPrefixComposition(t *testing.T) {
	isolateHomes(t)
	root := tempDir(t)
	mkdir(t, filepath.Join(root, ".git"))
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "old nested rule")
	write(t, filepath.Join(root, "pkg", "file.txt"), "hello")
	b := newToolBench(t, fsLocal, config(65536))
	original := b.agent(root, nil)
	if result := b.read(original, filepath.Join("pkg", "file.txt")); result.IsError {
		t.Fatal(result)
	}
	b.appendAdditionalContexts(original)
	write(t, filepath.Join(root, "pkg", "AGENTS.md"), "new nested rule after resume")
	resumed := b.resume(root, original.Session().Events())

	b.composeBaselinePrefix(resumed)

	committed := contexts(t, resumed.Session())
	update := committed[len(committed)-1]
	changes := changesOf(t, update)
	if len(changes) != 1 || changes[0].Action != ActionReplace || changes[0].Scope != sk("pkg", "AGENTS.md") {
		t.Fatalf("changes %+v", changes)
	}
	if text := blocksText(update.Content); !strings.Contains(text, "new nested rule after resume") {
		t.Fatal(text)
	}
}
