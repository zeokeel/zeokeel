// The bundle's patch is data here, so the test pins it against the published
// package patch (when the npm packages are installed) and pins the row table.

package forgebundle

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"gopkg.in/yaml.v3"
)

func publishedPatch(t *testing.T) []byte {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	path := filepath.Join(filepath.Dir(file), "..", "..", "..", "frontend", "node_modules", "@deepseek-ai",
		"dsh-experimental-forge-bundle", "cordis.patch.yml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("published DSH packages are not installed at %s", path)
	}
	return data
}

func TestRowsMatchThePublishedPatch(t *testing.T) {
	var patch []map[string]any
	if err := yaml.Unmarshal(publishedPatch(t), &patch); err != nil {
		t.Fatal(err)
	}
	if len(patch) != 1 {
		t.Fatalf("published patch shape = %v", patch)
	}
	insert, ok := patch[0]["insert"].([]any)
	if !ok || len(insert) != len(Rows) {
		t.Fatalf("published insert = %v", patch[0]["insert"])
	}
	published, _ := json.Marshal(insert)
	ported, _ := json.Marshal(Entries())
	if string(published) != string(ported) {
		t.Fatalf("published %s\nported    %s", published, ported)
	}
}

func TestTheRowTableKeepsDSHOrder(t *testing.T) {
	want := []Row{
		{ID: "worktree", Name: "@deepseek-ai/dsh-experimental-worktree"},
		{ID: "tool-worktree", Name: "@deepseek-ai/dsh-experimental-tool-worktree"},
		{ID: "forge", Name: "@deepseek-ai/dsh-experimental-forge"},
		{ID: "forge-github", Name: "@deepseek-ai/dsh-experimental-forge-github"},
		{ID: "forge-gitlab", Name: "@deepseek-ai/dsh-forge-gitlab"},
		{ID: "forge-session", Name: "@deepseek-ai/dsh-experimental-forge-session"},
		{ID: "forge-panel", Name: "@deepseek-ai/dsh-experimental-client-ui-forge"},
	}
	if !reflect.DeepEqual(Rows, want) {
		t.Fatal(Rows)
	}
}
