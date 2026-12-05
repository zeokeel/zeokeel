// Go-only (D12): a config object reaches a plugin in the member order its YAML
// file declares, which is what DSH gets from JavaScript own-key order.
package include

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/internal/registry"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// orderPlugin captures the config value its activation receives.
type orderPlugin struct {
	config cordis.Value
}

func (*orderPlugin) Name() string { return "ordered" }

func (p *orderPlugin) Activate(_ cordis.Context, value cordis.Value) error {
	p.config = value
	return nil
}

// TestConfigKeepsItsYAMLMemberOrderThroughTheLoader mounts an Include over a
// file whose config declares `b, a, c` (and a nested `z, y`) and asserts the
// plugin receives that order: the YAML reader keeps it, Interpolate keeps it,
// and schema validation restores it after its own (unordered) walk.
func TestConfigKeepsItsYAMLMemberOrderThroughTheLoader(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "root.yml")
	content := "- id: a\n  name: cordis:ordered\n  config:\n    b: 1\n    a: 2\n    c:\n      z: true\n      y: null\n"
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	captured := &orderPlugin{}
	l, _, err := loader.Start(root, loader.Options{
		BaseDir: dir,
		Lookup:  func(string) (registry.Factory, bool) { return nil, false },
		Builtins: map[string]registry.Factory{
			"include": New,
			"ordered": func() cordis.Plugin { return captured },
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Create(loader.EntryOptions{"name": "cordis:include", "config": map[string]any{"path": "./root.yml"}}, "", -1); err != nil {
		t.Fatal(err)
	}
	config, ok := captured.config.(*sf.Object)
	if !ok {
		t.Fatalf("config is %T, want an ordered object", captured.config)
	}
	if got, want := config.Keys(), []string{"b", "a", "c"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("member order %v, want %v", got, want)
	}
	if b, _ := config.Get("b"); b != 1.0 {
		t.Fatalf("b = %#v", b)
	}
	nested, ok := config.At("c").(*sf.Object)
	if !ok {
		t.Fatalf("nested config is %T", config.At("c"))
	}
	if got, want := nested.Keys(), []string{"z", "y"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("nested member order %v, want %v", got, want)
	}
	if got, want := sf.Stringify(config), `{"b":1,"a":2,"c":{"z":true,"y":null}}`; got != want {
		t.Fatalf("serialized %s, want %s", got, want)
	}
}
