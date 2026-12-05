// The bundle's patch is data here, so the test pins it against the published
// package patch (when the npm packages are installed).

package inspectorprofile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"gopkg.in/yaml.v3"
)

func publishedPatch(t *testing.T) []byte {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	path := filepath.Join(filepath.Dir(file), "..", "..", "..", "frontend", "node_modules", "@deepseek-ai",
		"dsh-experimental-inspector-profile", "cordis.patch.yml")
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
		t.Fatalf("published patch has %d top-level entries, want one insert block", len(patch))
	}
	insert, ok := patch[0]["insert"].([]any)
	if !ok || len(insert) != len(Rows) {
		t.Fatalf("published insert shape = %v", patch[0]["insert"])
	}
	for index, row := range insert {
		published, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		ported, err := json.Marshal(Rows[index].Entry())
		if err != nil {
			t.Fatal(err)
		}
		if string(published) != string(ported) {
			t.Fatalf("row %d:\npublished %s\nported    %s", index, published, ported)
		}
	}
	if Rows[0].ID != "experimental-inspector" || Rows[1].ID != "session-inspector" || Rows[2].ID != "client-ui-stats" {
		t.Fatalf("row order = %+v", Rows)
	}
	if Rows[0].Disabled == nil || *Rows[0].Disabled {
		t.Fatalf("the inspector row must be explicitly enabled: %+v", Rows[0])
	}
	if capture, ok := Rows[0].Config["captureFetch"].(bool); !ok || !capture {
		t.Fatalf("the inspector row must capture fetch: %+v", Rows[0].Config)
	}
}
