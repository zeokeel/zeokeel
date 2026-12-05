// Port of DSH scripts/loader-volatile-update.spec.ts: the Loader commits
// volatile config values into running fibers without remounting, while ordinary
// changes keep the update lifecycle.
package loader

import (
	"errors"
	"reflect"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// volatileConfig is DSH scripts/volatile-config.fixture.ts: mixed ordinary,
// volatile, nested and whole-object volatile fields.
func volatileConfig() *schemastery.Schema {
	return schemastery.Object(
		schemastery.Field("fixed", schemastery.String().Default("fixed")),
		schemastery.Field("title", schemastery.String().Default("hello").Volatile()),
		schemastery.Field("optional", schemastery.String().Volatile()),
		schemastery.Field("nested", schemastery.Object(
			schemastery.Field("count", schemastery.Number().Min(0).Volatile().Default(1)),
		).Default(map[string]any{})),
		schemastery.Field("group", schemastery.Object(
			schemastery.Field("list", schemastery.Array(schemastery.String())),
		).Default(map[string]any{"list": []any{}}).Volatile()),
	)
}

// watcher records the activations and volatile notifications of one entry.
type watcher struct {
	mu      sync.Mutex
	applies int
	configs []any
	events  [][]any
}

func (w *watcher) applied(config any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.applies++
	w.configs = append(w.configs, config)
}

func (w *watcher) notified(paths []any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.events = append(w.events, paths)
}

func (w *watcher) count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.applies
}

func (w *watcher) config(index int) any {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.configs[index]
}

func (w *watcher) notifiedWith() [][]any {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([][]any(nil), w.events...)
}

// watchPlugin is a plugin with an optional schema that reports each activation
// and can register the entry's volatile listener.
type watchPlugin struct {
	schema  cordis.ConfigSchema
	watcher *watcher
	// listen registers `loader/volatile-update`; onEvent runs per notification.
	listen  bool
	onEvent func(config any)
	inject  []string
	name    string
	// onApply runs inside every activation, before the config is recorded.
	onApply func(ctx cordis.Context, config any) error
}

func (p *watchPlugin) Name() string {
	if p.name != "" {
		return p.name
	}
	return "volatile-test"
}

func (p *watchPlugin) Inject() []string { return p.inject }

func (p *watchPlugin) ConfigSchema() cordis.ConfigSchema { return p.schema }

func (p *watchPlugin) Activate(ctx cordis.Context, config cordis.Value) error {
	if p.onApply != nil {
		if err := p.onApply(ctx, config); err != nil {
			return err
		}
	}
	if p.listen {
		config := config
		if _, err := ctx.On("loader/volatile-update", func(args []cordis.Value) cordis.EventResult {
			var paths []any
			if len(args) > 0 {
				paths, _ = args[0].([]any)
			}
			p.watcher.notified(paths)
			if p.onEvent != nil {
				p.onEvent(config)
			}
			return cordis.Continue()
		}); err != nil {
			return err
		}
	}
	p.watcher.applied(config)
	return nil
}

// volatileRuntime is a loader whose builtins can be extended while it runs.
type volatileRuntime struct {
	t      *testing.T
	root   cordis.Context
	loader *Loader
	mu     sync.Mutex
	names  map[string]registry.Factory
}

func newVolatileRuntime(t *testing.T) *volatileRuntime {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	rt := &volatileRuntime{t: t, root: root, names: map[string]registry.Factory{}}
	loader, _, err := Start(root, Options{
		Lookup: func(name string) (registry.Factory, bool) {
			rt.mu.Lock()
			defer rt.mu.Unlock()
			factory, ok := rt.names[name]
			return factory, ok
		},
		Builtins: map[string]registry.Factory{"group": NewGroup},
	})
	if err != nil {
		t.Fatal(err)
	}
	rt.loader = loader
	return rt
}

// builtin registers `cordis:<name>` for the lifetime of the test.
func (r *volatileRuntime) builtin(name string, factory registry.Factory) {
	r.loader.SetBuiltin(name, factory)
}

// mount creates and starts one entry, returning it.
func (r *volatileRuntime) mount(name string, plugin *watchPlugin, config any) *Entry {
	r.t.Helper()
	r.builtin(name, func() cordis.Plugin { return plugin })
	id, err := r.loader.Create(EntryOptions{"name": "cordis:" + name, "config": config}, "", -1)
	if err != nil {
		r.t.Fatal(err)
	}
	entry, ok := r.loader.Store(id)
	if !ok {
		r.t.Fatalf("entry %s missing", id)
	}
	return entry
}

// update applies a raw config through the entry, as a Loader config change does.
func (r *volatileRuntime) update(entry *Entry, config any) {
	r.t.Helper()
	if err := entry.update(EntryOptions{"config": config}, false, false, entry.parent.Tree.Seq()); err != nil {
		r.t.Fatalf("update: %v", err)
	}
}

func volatileRef(t *testing.T, config any, path ...string) *cosmokit.Volatile {
	t.Helper()
	ref, ok := resolveVolatilePath(config, path)
	if !ok {
		t.Fatalf("no volatile reference at %v in %#v", path, config)
	}
	return ref
}

func TestVolatileUpdateWholeConfigReference(t *testing.T) {
	rt := newVolatileRuntime(t)
	w := &watcher{}
	entry := rt.mount("whole", &watchPlugin{schema: schemastery.Object(
		schemastery.Field("title", schemastery.String()),
	).Volatile(), watcher: w, listen: true}, map[string]any{"title": "first"})

	reference := volatileRef(t, entry.ActiveConfig())
	rt.update(entry, map[string]any{"title": "second"})
	if got := volatileRef(t, entry.ActiveConfig()); got != reference {
		t.Fatalf("the config reference was replaced: %p != %p", got, reference)
	}
	if want := (map[string]any{"title": "second"}); !reflect.DeepEqual(reference.Get(), want) {
		t.Fatalf("reference holds %#v, want %#v", reference.Get(), want)
	}
	if got, want := w.notifiedWith(), [][]any{{[]any{}}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("events %#v, want %#v", got, want)
	}
	if w.count() != 1 {
		t.Fatalf("plugin remounted %d times", w.count())
	}
}

func TestVolatileUpdateCommitsEveryReferenceBeforeOneLocalEvent(t *testing.T) {
	rt := newVolatileRuntime(t)
	w := &watcher{}
	seen := [][]any{}
	plugin := &watchPlugin{schema: volatileConfig(), watcher: w, listen: true}
	plugin.onEvent = func(config any) {
		seen = append(seen, []any{
			volatileRef(t, config, "title").Get(),
			volatileRef(t, config, "nested", "count").Get(),
		})
	}
	first := rt.mount("first", plugin, map[string]any{})
	rt.mount("second", &watchPlugin{schema: volatileConfig(), watcher: &watcher{}}, map[string]any{})

	initial := first.ActiveConfig()
	title := volatileRef(t, initial, "title")
	rt.update(first, map[string]any{"title": "hello"})
	if got := w.notifiedWith(); len(got) != 0 {
		t.Fatalf("unchanged volatile value notified: %#v", got)
	}
	rt.update(first, map[string]any{"title": "next", "nested": map[string]any{"count": 2.0}})
	if w.count() != 1 {
		t.Fatalf("the plugin remounted %d times", w.count())
	}
	if volatileRef(t, first.ActiveConfig(), "title") != title {
		t.Fatal("the title reference was replaced")
	}
	if got, want := w.notifiedWith(), [][]any{{[]any{"title"}, []any{"nested", "count"}}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("events %#v, want %#v", got, want)
	}
	if want := [][]any{{"next", 2.0}}; !reflect.DeepEqual(seen, want) {
		t.Fatalf("values inside the listener %#v, want %#v", seen, want)
	}
	rt.update(first, map[string]any{"title": "next", "nested": map[string]any{"count": 2.0}})
	if got := w.notifiedWith(); len(got) != 1 {
		t.Fatalf("repeated identical values notified: %#v", got)
	}
	rt.update(first, map[string]any{"optional": "added"})
	if got := volatileRef(t, initial, "optional").Get(); got != "added" {
		t.Fatalf("optional holds %#v", got)
	}
	rt.update(first, map[string]any{})
	if got := volatileRef(t, initial, "optional").Get(); got != nil {
		t.Fatalf("optional holds %#v after removal", got)
	}
}

func TestVolatileUpdateKeepsReferencesOnInvalidAndReplacesThemOnMixedUpdates(t *testing.T) {
	rt := newVolatileRuntime(t)
	w := &watcher{}
	entry := rt.mount("mixed", &watchPlugin{schema: volatileConfig(), watcher: w, listen: true}, map[string]any{})

	before := entry.ActiveConfig()
	rt.update(entry, map[string]any{"title": "invalid candidate", "nested": map[string]any{"count": -1.0}})
	if got := volatileRef(t, before, "title").Get(); got != "hello" {
		t.Fatalf("invalid candidate changed the reference: %#v", got)
	}
	if got := w.notifiedWith(); len(got) != 0 {
		t.Fatalf("invalid candidate notified: %#v", got)
	}
	if want := map[string]any{"title": "invalid candidate", "nested": map[string]any{"count": -1.0}}; !reflect.DeepEqual(entry.Config(), want) {
		t.Fatalf("the raw config was not retained: %#v", entry.Config())
	}

	rt.update(entry, map[string]any{"title": "new", "fixed": "restart"})
	if w.count() != 2 {
		t.Fatalf("plugins mounted %d times", w.count())
	}
	if got := w.notifiedWith(); len(got) != 0 {
		t.Fatalf("a mixed update notified: %#v", got)
	}
	if got := volatileRef(t, before, "title").Get(); got != "hello" {
		t.Fatalf("the old reference changed: %#v", got)
	}
	current := entry.ActiveConfig()
	if got := volatileRef(t, current, "title").Get(); got != "new" {
		t.Fatalf("the new reference holds %#v", got)
	}
	if volatileRef(t, current, "title") == volatileRef(t, before, "title") {
		t.Fatal("a mixed update kept the old reference")
	}
}

func TestVolatileUpdateBypassesUpdateHooks(t *testing.T) {
	rt := newVolatileRuntime(t)
	w := &watcher{}
	hookCalls := 0
	entry := rt.mount("hooks", &watchPlugin{schema: volatileConfig(), watcher: w, onApply: func(ctx cordis.Context, _ any) error {
		if _, err := ctx.OnInternalUpdate(func(_ *cordis.Fiber, config cordis.Value, noSave bool, next *cordis.UpdateNext) {
			hookCalls++
			next.Next(config, noSave)
		}); err != nil {
			return err
		}
		return nil
	}}, map[string]any{})

	initial := entry.ActiveConfig()
	title := volatileRef(t, initial, "title")
	rt.update(entry, map[string]any{"title": "accepted"})
	if volatileRef(t, entry.ActiveConfig(), "title") != title {
		t.Fatal("a volatile-only update replaced the reference")
	}
	if got := volatileRef(t, initial, "title").Get(); got != "accepted" {
		t.Fatalf("title holds %#v", got)
	}
	if hookCalls != 0 {
		t.Fatalf("volatile-only update ran %d internal/update hooks", hookCalls)
	}
	rt.update(entry, map[string]any{"title": "custom", "fixed": "changed"})
	if hookCalls != 1 {
		t.Fatalf("mixed update ran %d internal/update hooks", hookCalls)
	}
	if got := volatileRef(t, initial, "title").Get(); got != "accepted" {
		t.Fatalf("the old reference changed: %#v", got)
	}
}

func TestVolatileUpdateComparesOrdinaryArraysAndKeepsRestarts(t *testing.T) {
	rt := newVolatileRuntime(t)
	w := &watcher{}
	schema := schemastery.Object(
		schemastery.Field("live", schemastery.String().Volatile()),
		schemastery.Field("list", schemastery.Array(schemastery.String())),
	)
	entry := rt.mount("arrays", &watchPlugin{schema: schema, watcher: w}, map[string]any{"live": "a", "list": []any{"a"}})
	if w.count() != 1 {
		t.Fatalf("mounted %d times", w.count())
	}
	rt.update(entry, map[string]any{"live": "b", "list": []any{"a"}})
	if w.count() != 1 {
		t.Fatalf("volatile-only change remounted %d times", w.count())
	}
	rt.update(entry, map[string]any{"live": "c", "list": []any{"b"}})
	if w.count() != 2 {
		t.Fatalf("ordinary array change remounted %d times", w.count())
	}
}

func TestVolatileUpdateDoesNothingWithoutReferences(t *testing.T) {
	rt := newVolatileRuntime(t)
	w := &watcher{}
	schema := schemastery.Object(
		schemastery.Field("nested", schemastery.Object(
			schemastery.Field("fixed", schemastery.String()),
		).Default(map[string]any{"fixed": "default"})),
	)
	entry := rt.mount("defaults", &watchPlugin{schema: schema, watcher: w}, map[string]any{})
	effective := entry.ActiveConfig()
	rt.update(entry, map[string]any{"nested": map[string]any{"fixed": "default"}})
	if w.count() != 1 {
		t.Fatalf("an explicit default remounted %d times", w.count())
	}
	if got := entry.ActiveConfig(); !reflect.DeepEqual(got, effective) {
		t.Fatalf("the effective config changed: %#v", got)
	}
	rt.update(entry, map[string]any{"nested": map[string]any{"fixed": "changed"}})
	if w.count() != 2 {
		t.Fatalf("an ordinary change remounted %d times", w.count())
	}
}

func TestVolatileUpdateRetainsTheRawConfigForTheNextActivation(t *testing.T) {
	rt := newVolatileRuntime(t)
	w := &watcher{}
	entry := rt.mount("noSave", &watchPlugin{schema: volatileConfig(), watcher: w}, map[string]any{"title": "saved"})
	fiber := entry.Fiber()
	if err := fiber.UpdateWithNoSave(map[string]any{"title": "ephemeral"}, true); err != nil {
		t.Fatalf("noSave update: %v", err)
	}
	if got := volatileRef(t, entry.ActiveConfig(), "title").Get(); got != "ephemeral" {
		t.Fatalf("title holds %#v", got)
	}
	if want := map[string]any{"title": "saved"}; !reflect.DeepEqual(entry.Config(), want) {
		t.Fatalf("the entry options changed: %#v", entry.Config())
	}
	rt.update(entry, map[string]any{"title": "saved"})
	if got := volatileRef(t, entry.ActiveConfig(), "title").Get(); got != "ephemeral" {
		t.Fatalf("the no-op entry update replaced the live value with %#v", got)
	}
}

func TestVolatileUpdateRetainsRawExpressionEdits(t *testing.T) {
	rt := newVolatileRuntime(t)
	w := &watcher{}
	entry := rt.mount("expressions", &watchPlugin{schema: volatileConfig(), watcher: w}, map[string]any{
		"title": JsExpr{Expr: "'same'"},
	})
	raw := map[string]any{"title": JsExpr{Expr: "'next'"}}
	rt.update(entry, raw)
	if w.count() != 1 {
		t.Fatalf("a volatile expression edit remounted %d times", w.count())
	}
	if got := volatileRef(t, entry.ActiveConfig(), "title").Get(); got != "next" {
		t.Fatalf("title holds %#v", got)
	}
	if got := entry.Config(); !reflect.DeepEqual(got, raw) {
		t.Fatalf("the raw expression was not retained: %#v", got)
	}
}

func TestVolatileUpdateRemountsWhenAnExpressionResolvesToAnOrdinaryChange(t *testing.T) {
	rt := newVolatileRuntime(t)
	w := &watcher{}
	entry := rt.mount("exprOrdinary", &watchPlugin{schema: volatileConfig(), watcher: w}, map[string]any{
		"fixed": JsExpr{Expr: "'one'"},
		"title": "old",
	})
	rt.update(entry, map[string]any{"fixed": JsExpr{Expr: "'two'"}, "title": "new"})
	if w.count() != 2 {
		t.Fatalf("an ordinary expression change remounted %d times", w.count())
	}
	if got := volatileRef(t, w.config(0), "title").Get(); got != "old" {
		t.Fatalf("the old reference holds %#v", got)
	}
	current := entry.ActiveConfig()
	if got, want := current.(map[string]any)["fixed"], "two"; got != want {
		t.Fatalf("fixed holds %#v", got)
	}
	if got := volatileRef(t, current, "title").Get(); got != "new" {
		t.Fatalf("title holds %#v", got)
	}
	if got := w.notifiedWith(); len(got) != 0 {
		t.Fatalf("a remount notified: %#v", got)
	}
}

func TestVolatileUpdateIsolatesAFailingListener(t *testing.T) {
	rt := newVolatileRuntime(t)
	w := &watcher{}
	plugin := &watchPlugin{schema: volatileConfig(), watcher: w, listen: true}
	plugin.onEvent = func(any) { panic(errors.New("listener boom")) }
	entry := rt.mount("boom", plugin, map[string]any{})
	other := rt.mount("other", &watchPlugin{schema: volatileConfig(), watcher: &watcher{}}, map[string]any{})

	rt.update(entry, map[string]any{"title": "committed"})
	if got := volatileRef(t, entry.ActiveConfig(), "title").Get(); got != "committed" {
		t.Fatalf("title holds %#v", got)
	}
	rt.update(other, map[string]any{"title": "unaffected"})
	if got := volatileRef(t, other.ActiveConfig(), "title").Get(); got != "unaffected" {
		t.Fatalf("other title holds %#v", got)
	}
}

func TestVolatileUpdateRemountsForAFreshOrdinaryInstance(t *testing.T) {
	type handle struct{ name string }
	rt := newVolatileRuntime(t)
	w := &watcher{}
	schema := schemastery.Object(
		schemastery.Field("handle", schemastery.Transform(schemastery.String(), func(value any, _ *schemastery.Options) (any, error) {
			return &handle{name: value.(string)}, nil
		})),
		schemastery.Field("live", schemastery.String().Volatile()),
	)
	entry := rt.mount("instance", &watchPlugin{schema: schema, watcher: w}, map[string]any{"handle": "h", "live": "old"})
	before := entry.ActiveConfig()
	rt.update(entry, map[string]any{"handle": "h", "live": "new"})
	if w.count() != 2 {
		t.Fatalf("a fresh class instance remounted %d times", w.count())
	}
	if got := volatileRef(t, before, "live").Get(); got != "old" {
		t.Fatalf("the old reference holds %#v", got)
	}
	if got := volatileRef(t, entry.ActiveConfig(), "live").Get(); got != "new" {
		t.Fatalf("the new reference holds %#v", got)
	}
}
