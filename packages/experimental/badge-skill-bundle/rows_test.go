// The bundle's patch is data here, so the test pins it against the published
// package patch (when the npm packages are installed) and mounts the row
// through the real Loader.

package badgeskillbundle

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"gopkg.in/yaml.v3"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	_ "github.com/zeokeel/zeokeel/packages/experimental/skill-badge"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

func publishedPatch(t *testing.T) []byte {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	path := filepath.Join(filepath.Dir(file), "..", "..", "..", "frontend", "node_modules", "@deepseek-ai",
		"dsh-experimental-badge-skill-bundle", "cordis.patch.yml")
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

func TestTheRowMountsThroughTheRealLoader(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	// The row injects `skills`; mount the skill registry it registers into.
	fiber, err := ctx.Plugin(&skill.Plugin{}, map[string]any{})
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	l, _, err := loader.Start(ctx, loader.Options{
		Lookup:   registry.Lookup,
		Builtins: map[string]registry.Factory{"group": loader.NewGroup},
	})
	if err != nil {
		t.Fatal(err)
	}
	entries := []loader.EntryOptions{}
	for _, entry := range Entries() {
		entries = append(entries, entry)
	}
	if err := l.Mount(entries); err != nil {
		t.Fatal(err)
	}
	ctx.WhenIdle()
	entry, err := l.Resolve("skill-badge")
	if err != nil || !entry.Active() {
		t.Fatalf("skill-badge row is not active: %v", err)
	}
}
