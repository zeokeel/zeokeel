// Ordering between a file-driven reconcile and a runtime mutation of the same
// tree: a list computed from a snapshot the tree has moved past must never be
// mounted (DSH reconciles in the microtask queue, where that cannot happen; the
// port reconciles on a worker goroutine).
package include

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// switchSchema is the config of a plugin with one volatile field: the shape of
// a setting a user flips at runtime and every later request reads.
var switchSchema = schemastery.Object(schemastery.Field("enabled", schemastery.Boolean().Default(true).Volatile()))

// switchPlugin holds the decoded volatile setting.
type switchPlugin struct {
	Enabled *cosmokit.Volatile `json:"enabled"`
}

func (*switchPlugin) Name() string { return "switch" }

func (*switchPlugin) ConfigSchema() cordis.ConfigSchema { return switchSchema }

func (p *switchPlugin) Activate(_ cordis.Context, value cordis.Value) error {
	return schemastery.Decode(value, &p)
}

func (p *switchPlugin) enabled() any { return p.Enabled.Get() }

// switchFixture mounts an Include over a file holding one row of the volatile
// plugin and returns the running plugin.
func switchFixture(t *testing.T) (*journalApp, *switchPlugin) {
	t.Helper()
	dir := t.TempDir()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	created := []*switchPlugin{}
	l, _, err := loader.Start(root, loader.Options{
		BaseDir: dir,
		Lookup:  func(string) (registry.Factory, bool) { return nil, false },
		Builtins: map[string]registry.Factory{
			"include": New,
			"switch": func() cordis.Plugin {
				plugin := &switchPlugin{}
				created = append(created, plugin)
				return plugin
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(dir, "root.json")
	encoded, err := json.Marshal([]any{map[string]any{
		"id": "a", "name": "cordis:switch", "config": map[string]any{"enabled": true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	id, err := l.Create(loader.EntryOptions{"name": "cordis:include", "config": map[string]any{"path": "./root.json"}}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	app := &journalApp{t: t, root: root, loader: l, dir: dir, filename: filename, includeID: id}
	app.include = includeOf(t, l, id)
	if len(created) == 0 {
		t.Fatal("the switch row never activated")
	}
	return app, created[len(created)-1]
}

// TestIncludeRefusesToMountASnapshotTheTreeHasMovedPast pins the write
// visibility contract of a volatile setting: once a setting write has been
// committed, a reconcile whose list was computed from an older snapshot — and
// so still carries the value the user just replaced — must be refused instead
// of applied, or the next request would read the old value.
func TestIncludeRefusesToMountASnapshotTheTreeHasMovedPast(t *testing.T) {
	app, plugin := switchFixture(t)
	tree := app.subtree()
	// Turn the setting off, then take the snapshot a reconcile about to mount
	// would hold: it still says "off".
	app.updateSwitch(t, "a", false)
	stale := tree.Root.Data()
	staleSeq := tree.Seq()

	// The user turns the setting back on while that reconcile is on its way.
	app.updateSwitch(t, "a", true)
	if got := plugin.enabled(); got != true {
		t.Fatalf("the setting write did not reach the running plugin: %#v", got)
	}

	err := tree.Mount(stale, staleSeq)
	if got := plugin.enabled(); got != true {
		t.Fatalf("a stale mount rolled the setting back to %#v", got)
	}
	if !errors.Is(err, loader.ErrStaleMount) {
		t.Fatalf("mount of a stale snapshot = %v, want %v", err, loader.ErrStaleMount)
	}
	if got := tree.Seq(); got != staleSeq+1 {
		t.Fatalf("tree sequence = %d, want %d", got, staleSeq+1)
	}
	// The list a reconcile computes from the current snapshot is the value to
	// apply, and it agrees with the running plugin.
	current := tree.Root.Data()
	if err := tree.Mount(current, tree.Seq()); err != nil {
		t.Fatalf("mount of the current snapshot: %v", err)
	}
	if got := plugin.enabled(); got != true {
		t.Fatalf("mounting the current snapshot changed the setting to %#v", got)
	}
}

// updateSwitch commits one volatile setting write through the tree.
func (a *journalApp) updateSwitch(t *testing.T, id string, enabled bool) {
	t.Helper()
	if err := a.subtree().Update(id, loader.EntryOptions{"config": map[string]any{"enabled": enabled}}); err != nil {
		t.Fatalf("update %s: %v", id, err)
	}
}
