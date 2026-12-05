// DSH ships no spec for this bundle; its patch is data here, so the test pins
// it against the published package patch (when the npm packages are
// installed) and checks the row table against the patch text (modelled on
// packages/bundle/base/rows_test.go).

package terminalbundle

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"
)

// publishedPatch locates the installed npm patch for this bundle in the
// nearest ancestor's frontend/node_modules (a worktree has none of its own).
func publishedPatch(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	for dir := filepath.Dir(file); ; dir = filepath.Dir(dir) {
		candidate := filepath.Join(dir, "frontend", "node_modules", "@deepseek-ai", "dsh-experimental-terminal-bundle", "cordis.patch.yml")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
		if filepath.Dir(dir) == dir {
			t.Skip("published DSH packages are not installed")
		}
	}
}

func TestPatchIsThePublishedPatch(t *testing.T) {
	text, err := os.ReadFile(publishedPatch(t))
	if err != nil {
		t.Fatal(err)
	}
	if string(text) != Patch {
		t.Fatalf("published patch differs:\n%s", text)
	}
}

func TestRowsMatchThePatch(t *testing.T) {
	matches := regexp.MustCompile(`(?m)-\s*id:\s*'?([A-Za-z0-9_@./-]+)'?\s*\n\s*name:\s*'?([^'\n]+)'?`).FindAllStringSubmatch(Patch, -1)
	if len(matches) != len(Rows)+1 {
		t.Fatalf("patch has %d rows, Go table has %d plus the group", len(matches), len(Rows))
	}
	if matches[0][1] != Group.ID || matches[0][2] != Group.Name {
		t.Fatalf("group = %+v, patch %s/%s", Group, matches[0][1], matches[0][2])
	}
	for index, match := range matches[1:] {
		if Rows[index].ID != match[1] || Rows[index].Name != match[2] {
			t.Fatalf("row %d = %+v, patch %s/%s", index, Rows[index], match[1], match[2])
		}
	}
	isolated := regexp.MustCompile(`(?m)^\s{8}([A-Za-z]+): true$`).FindAllStringSubmatch(Patch, -1)
	if len(isolated) != len(IsolatedServices) {
		t.Fatalf("isolate %v, Go %v", isolated, IsolatedServices)
	}
	for index, match := range isolated {
		if IsolatedServices[index] != match[1] {
			t.Fatalf("isolate %v, Go %v", isolated, IsolatedServices)
		}
	}
}
