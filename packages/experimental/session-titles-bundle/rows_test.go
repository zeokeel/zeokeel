// The bundle's patch is data here, so the test pins it against the published
// package patch (when the npm packages are installed).

package sessiontitlesbundle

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
		"dsh-experimental-session-titles-bundle", "cordis.patch.yml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("published DSH packages are not installed at %s", path)
	}
	return data
}

func TestEntriesMatchThePublishedPatch(t *testing.T) {
	var patch []map[string]any
	if err := yaml.Unmarshal(publishedPatch(t), &patch); err != nil {
		t.Fatal(err)
	}
	if len(patch) != len(Rows) {
		t.Fatalf("published patch has %d top-level entries, ported %d", len(patch), len(Rows))
	}
	for index, entry := range patch {
		// The published insert entries are grouped under `insert`; flatten them
		// so each row can be compared one by one.
		if insert, ok := entry["insert"]; ok {
			rows, ok := insert.([]any)
			if !ok || len(rows) != 1 {
				t.Fatalf("published insert shape = %v", insert)
			}
			published, _ := json.Marshal(rows[0])
			ported, _ := json.Marshal(Rows[index].Entry())
			if string(published) != string(ported) {
				t.Fatalf("row %d: published %s\nported    %s", index, published, ported)
			}
			continue
		}
		published, _ := json.Marshal(entry)
		ported, _ := json.Marshal(Rows[index].Entry())
		if string(published) != string(ported) {
			t.Fatalf("row %d: published %s\nported    %s", index, published, ported)
		}
	}
	if Rows[0].ID != "session-title-llm" || !Rows[0].Disabled {
		t.Fatalf("the patch must disable the base session-title-llm row, got %+v", Rows[0])
	}
	inserted := InsertedRows()
	if len(inserted) != 1 || inserted[0].ID != "optional-session-title-all-prompts" {
		t.Fatalf("inserted rows = %+v", inserted)
	}
}
