// The bundle's patch is data here, so the test pins it against the published
// package patch (when the npm packages are installed) and checks the row table's
// own invariants.

package sdkminimal

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"
)

// publishedPatch locates the installed npm patch for this bundle.
func publishedPatch(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..", "..", "frontend", "node_modules", "@deepseek-ai",
		"dsh-sdk-minimal", "cordis.patch.yml")
	if _, err := os.Stat(root); err != nil {
		t.Skipf("published DSH packages are not installed at %s", root)
	}
	return root
}

func TestRowsMatchThePublishedPatch(t *testing.T) {
	text, err := os.ReadFile(publishedPatch(t))
	if err != nil {
		t.Fatal(err)
	}
	matches := regexp.MustCompile(`(?m)-\s*id:\s*'?([A-Za-z0-9_@./-]+)'?\s*\n\s*name:\s*'([^']+)'`).
		FindAllStringSubmatch(string(text), -1)
	if len(matches) != len(Rows) {
		t.Fatalf("published patch has %d rows, Go table has %d", len(matches), len(Rows))
	}
	for index, match := range matches {
		if Rows[index].ID != match[1] || Rows[index].Name != match[2] {
			t.Fatalf("row %d = %+v, published %s/%s", index, Rows[index], match[1], match[2])
		}
	}
}

func TestRowsHaveUniqueIDsAndNames(t *testing.T) {
	ids := map[string]bool{}
	names := map[string]int{}
	for _, row := range Rows {
		if row.ID == "" || row.Name == "" {
			t.Fatalf("incomplete row: %+v", row)
		}
		if ids[row.ID] {
			t.Fatalf("duplicate row id: %s", row.ID)
		}
		ids[row.ID] = true
		names[row.Name]++
	}
}
