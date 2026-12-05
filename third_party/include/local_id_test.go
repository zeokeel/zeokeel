// Pins the difference a settings namespace must respect: an included entry's
// uid carries the `include:` prefix of the tree that hosts it, while the
// entry's own id stays plain. DSH reads `ctx.fiber.entry?.options.id`, so a
// plugin mounted this way hands out `llm-deepseek` — not `include:llm-deepseek`.
package include

import (
	"os"
	"path/filepath"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

func TestIncludedEntryKeepsItsOwnId(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "inner.yml"), []byte("- id: llm-deepseek\n  name: example\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root := cordis.Root()
	defer func() { _ = root.DisposeAll() }()
	l, _, err := loader.Start(root, loader.Options{
		BaseDir: dir,
		Lookup: func(name string) (registry.Factory, bool) {
			if name == "example" {
				return func() cordis.Plugin { return &probePlugin{} }, true
			}
			return nil, false
		},
		Builtins: map[string]registry.Factory{"include": New},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Create(loader.EntryOptions{"id": "include", "name": "cordis:include",
		"config": map[string]any{"path": "./inner.yml"}}, "", -1); err != nil {
		t.Fatal(err)
	}
	var fiber *cordis.Fiber
	for _, entry := range l.Entries() {
		if entry.ID() == "include:llm-deepseek" {
			fiber = entry.Fiber()
		}
	}
	if fiber == nil {
		t.Fatal("the included entry include:llm-deepseek has no fiber")
	}
	if uid, ok := l.Locate(fiber); !ok || uid != "include:llm-deepseek" {
		t.Fatalf("Locate = %q, %v; want the nesting uid include:llm-deepseek", uid, ok)
	}
	if local, ok := l.LocateLocalID(fiber); !ok || local != "llm-deepseek" {
		t.Fatalf("LocateLocalID = %q, %v; want the tree-local id llm-deepseek", local, ok)
	}
}

// probePlugin is the minimal plugin the included entry mounts.
type probePlugin struct{}

func (probePlugin) Name() string                                { return "example" }
func (probePlugin) Activate(cordis.Context, cordis.Value) error { return nil }
