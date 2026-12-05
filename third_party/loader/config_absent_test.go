// What a row without a `config:` key carries, verified against DSH.
//
// DSH: `EntryOptions.config` is optional, and `Entry.update` keeps the options
// as written (`sortKeys` only reorders; `Entry.merge` deletes a nullish key), so
// `entry.options.config` is `undefined` for such a row. The raw value stays
// undefined; the schema's defaults are applied later, once per activation, by
// the fiber's `resolveConfig` (cordis `internal/config` → `~standard.validate`),
// so the plugin's `apply(ctx, config)` receives the default-filled object while
// the entry options still hold no `config` key.
//
// This test pins both halves: `Entry.Config()` is nil for a row without the key,
// and the activation receives the defaults.

package loader

import (
	"reflect"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// TestAbsentConfigStaysMissingAndDefaultsApplyAtActivation is the verified
// conclusion for the entry-config question: absent → nil raw config, defaults
// filled at activation, never written back into the entry options.
func TestAbsentConfigStaysMissingAndDefaultsApplyAtActivation(t *testing.T) {
	rt := newVolatileRuntime(t)
	w := &watcher{}
	plugin := &watchPlugin{schema: schemastery.Object(
		schemastery.Field("fixed", schemastery.String().Default("fixed")),
		schemastery.Field("count", schemastery.Number().Default(3)),
	), watcher: w, name: "absent"}
	rt.builtin("absent", func() cordis.Plugin { return plugin })

	id, err := rt.loader.Create(EntryOptions{"name": "cordis:absent"}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := rt.loader.Store(id)
	if !ok {
		t.Fatal("entry missing")
	}

	// The raw options keep no `config` key (DSH `'config' in options` is false,
	// `options.config` is undefined).
	if entry.Options().HasKey("config") {
		t.Fatalf("options gained a config key: %#v", entry.Options())
	}
	if got := entry.Config(); got != nil {
		t.Fatalf("Entry.Config() = %#v, want nil", got)
	}
	// The activation received the schema's defaults.
	if w.count() != 1 {
		t.Fatalf("activations = %d", w.count())
	}
	want := map[string]any{"fixed": "fixed", "count": float64(3)}
	if got := w.config(0); !reflect.DeepEqual(got, want) {
		t.Fatalf("activation config = %#v, want %#v", got, want)
	}
	if got := entry.ActiveConfig(); !reflect.DeepEqual(got, want) {
		t.Fatalf("ActiveConfig() = %#v, want %#v", got, want)
	}
	// Filling defaults does not write them back: the raw config stays absent.
	if entry.Options().HasKey("config") || entry.Config() != nil {
		t.Fatalf("defaults written back: %#v", entry.Options())
	}
}

// TestExplicitNullConfigIsDeleted covers the other spelling of "no config": a
// row that writes `config: null`. DSH's `Entry.merge` deletes a nullish key, so
// the row behaves exactly like one without the key.
func TestExplicitNullConfigIsDeleted(t *testing.T) {
	rt := newVolatileRuntime(t)
	w := &watcher{}
	rt.builtin("nulled", func() cordis.Plugin {
		return &watchPlugin{schema: schemastery.Object(
			schemastery.Field("fixed", schemastery.String().Default("fixed")),
		), watcher: w, name: "nulled"}
	})
	id, err := rt.loader.Create(EntryOptions{"name": "cordis:nulled", "config": nil}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := rt.loader.Store(id)
	if !ok {
		t.Fatal("entry missing")
	}
	if entry.Config() != nil {
		t.Fatalf("Entry.Config() = %#v, want nil", entry.Config())
	}
	if got, want := w.config(0), map[string]any{"fixed": "fixed"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("activation config = %#v, want %#v", got, want)
	}
}
