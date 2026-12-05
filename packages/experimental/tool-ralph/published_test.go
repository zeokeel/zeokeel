// Go-only: pins the fixed script and the model-facing strings against the
// published package source (when the npm packages are installed).

package toolralph_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	toolralph "github.com/zeokeel/zeokeel/packages/experimental/tool-ralph"
)

func TestFixedScriptAndTextsMatchThePublishedSource(t *testing.T) {
	path := filepath.Join("..", "..", "..", "frontend", "node_modules", "@deepseek-ai", "dsh-tool-ralph", "src", "index.ts")
	source, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("published DSH packages are not installed: %v", err)
	}
	text := string(source)
	if !strings.Contains(text, "const RALPH_SCRIPT = String.raw`"+toolralph.RalphScript+"`") {
		t.Fatal("RalphScript differs from the published RALPH_SCRIPT")
	}
	for _, want := range []string{toolralph.PromptText, toolralph.PromptRetirement, toolralph.RalphMeta.Description} {
		if !strings.Contains(text, want) {
			t.Fatalf("published source lacks %q", want)
		}
	}
	// The description is a concatenation in the source; compare its pieces.
	for _, piece := range strings.SplitAfter(toolralph.Description, ". ") {
		if !strings.Contains(strings.ReplaceAll(text, "'\n  + '", ""), strings.TrimSpace(piece)) {
			t.Fatalf("published description lacks %q", piece)
		}
	}
}
