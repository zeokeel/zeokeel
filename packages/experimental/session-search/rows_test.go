// The bundle's patch is data here, so the test pins it against the published
// package patch and manifest (when the npm packages are installed).

package sessionsearch

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"gopkg.in/yaml.v3"
)

func publishedFile(t *testing.T, name string) []byte {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	path := filepath.Join(filepath.Dir(file), "..", "..", "..", "frontend", "node_modules", "@deepseek-ai",
		"dsh-experimental-session-search", name)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("published DSH packages are not installed at %s", path)
	}
	return data
}

func TestRowsMatchThePublishedPatch(t *testing.T) {
	var patch []map[string]any
	if err := yaml.Unmarshal(publishedFile(t, "cordis.patch.yml"), &patch); err != nil {
		t.Fatal(err)
	}
	if len(patch) != 1 || len(patch[0]) != 1 || patch[0]["insert"] == nil {
		t.Fatalf("published patch shape = %v", patch)
	}
	published, _ := json.Marshal(patch[0]["insert"])
	ported, _ := json.Marshal(Entries())
	if string(published) != string(ported) {
		t.Fatalf("published %s\nported    %s", published, ported)
	}
}

func TestManifestMatchesThePublishedPackage(t *testing.T) {
	var manifest struct {
		Name string `json:"name"`
		DSH  struct {
			Bundle struct {
				Patch           string `json:"patch"`
				ListedByDefault bool   `json:"listedByDefault"`
			} `json:"bundle"`
		} `json:"dsh"`
	}
	if err := json.Unmarshal(publishedFile(t, "package.json"), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Name != PackageName || manifest.DSH.Bundle.Patch != "./cordis.patch.yml" || manifest.DSH.Bundle.ListedByDefault != ListedByDefault {
		t.Fatalf("manifest = %+v", manifest)
	}
}
