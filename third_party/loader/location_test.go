// Port of the position half of DSH scripts/cordis-loader-rc9.spec.ts ("reports
// invalid entries and config values at their file positions", "reports an
// unknown plugin module at its name position"), the `loader/patch-context`
// waterfall of vendor/loader/src/config/entry.ts, and the self-disposal report
// of scripts/cordis-entry-commit.spec.ts (case 2).
//
// The tree that owns the positions is Include; here it is a fake hook so the
// loader's own rules can be checked without a file.
package loader

import (
	"errors"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// fakeSource installs a TreeLocation that answers from a path→position map
// keyed by `id|join(path, ".")`; an empty id matches any entry.
type fakeSource struct {
	positions map[string]SourceLocation
}

func (f *fakeSource) lookup(id string, path []any) *SourceLocation {
	key := id + "|" + joinPath(path)
	if location, ok := f.positions[key]; ok {
		return &location
	}
	if location, ok := f.positions["|"+joinPath(path)]; ok {
		return &location
	}
	return nil
}

func locationFixture(t *testing.T) (cordis.Context, *Loader, *fakeSource) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	source := &fakeSource{positions: map[string]SourceLocation{}}
	l, _, err := Start(root, Options{
		Lookup: func(name string) (registry.Factory, bool) {
			return nil, false
		},
		Builtins: map[string]registry.Factory{
			"group":   NewGroup,
			"example": func() cordis.Plugin { return &testPlugin{name: "example", probe: &probe{configs: map[string][]any{}}} },
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	l.SetLocation(source.lookup)
	return root, l, source
}

// typedPlugin declares a schema, so a config value can be rejected by path.
type typedPlugin struct {
	probe *probe
}

func (p *typedPlugin) Name() string { return "typed" }
func (p *typedPlugin) ConfigSchema() cordis.ConfigSchema {
	return schemastery.Object(schemastery.Field("value", schemastery.Number().Required()))
}
func (p *typedPlugin) Activate(ctx cordis.Context, config cordis.Value) error {
	return nil
}

func TestInvalidEntryOptionsAreLocated(t *testing.T) {
	_, l, source := locationFixture(t)
	source.positions["bad|"] = SourceLocation{Filename: "/rows.yml", Line: 2, Column: 3}
	source.positions["bad|disabled"] = SourceLocation{Filename: "/rows.yml", Line: 3, Column: 13}
	// the file-driven path: a group reconciles its list through Group.Create,
	// which is where DSH locates the rejected options
	_, err := l.Root.Create(EntryOptions{"id": "bad", "name": "cordis:example", "disabled": "yes"})
	if err == nil {
		t.Fatal("invalid options were accepted")
	}
	var validation *EntryValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("error is %T, want *EntryValidationError", err)
	}
	message := err.Error()
	if !strings.Contains(message, "disabled must be a boolean (at disabled, /rows.yml:3:13)") {
		t.Fatalf("message %q lacks the located issue", message)
	}
	var relocated *RelocatedError
	if !errors.As(err, &relocated) {
		t.Fatalf("error was not relocated: %q", message)
	}
	frames := relocated.Frames()
	if len(frames) != 1 || frames[0] != "    at bad (/rows.yml:2:3)" {
		t.Fatalf("frames %#v", frames)
	}
}

func TestTraceValidationPointsAtTheConfigValue(t *testing.T) {
	_, l, source := locationFixture(t)
	source.positions["|"] = SourceLocation{Filename: "/rows.yml", Line: 4, Column: 3}
	source.positions["|config.value"] = SourceLocation{Filename: "/rows.yml", Line: 7, Column: 12}
	p := &probe{configs: map[string][]any{}}
	l.mu.Lock()
	l.lookup = func(name string) (registry.Factory, bool) {
		if name != "typed" {
			return nil, false
		}
		return func() cordis.Plugin { return &typedPlugin{probe: p} }, true
	}
	l.mu.Unlock()

	id, err := l.Create(EntryOptions{"name": "typed", "config": map[string]any{"value": "text"}}, "", -1)
	entry, _ := l.Store(id)
	activation := entry.ActivationError()
	if activation == nil {
		t.Fatalf("an invalid config value was accepted (create error %v)", err)
	}
	message := activation.Error()
	if !strings.Contains(message, "invalid config:") {
		t.Fatalf("message %q is not a relocated validation error", message)
	}
	// DSH strips the `$.path` prefix from the schema message and keeps the path
	// as the located `at` clause.
	if !strings.Contains(message, "(at value, /rows.yml:7:12)") {
		t.Fatalf("message %q lacks the value's position", message)
	}
	if strings.Contains(message, "$.value") {
		t.Fatalf("message %q keeps the schemastery path prefix", message)
	}
	var relocated *RelocatedError
	if !errors.As(activation, &relocated) {
		t.Fatalf("config error was not relocated: %q", message)
	}
	if frames := relocated.Frames(); len(frames) == 0 {
		t.Fatal("relocated config error has no frames")
	}

	// a config passed to the running fiber at runtime is not written anywhere
	// yet, so its failures stay as they are
	valid, err := l.Create(EntryOptions{"name": "typed", "config": map[string]any{"value": 1.0}}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	validEntry, _ := l.Store(valid)
	if _, err := validEntry.ResolveConfig(map[string]any{"value": "text"}); err == nil {
		t.Fatal("candidate validation accepted a string")
	} else if errors.As(err, &relocated) {
		t.Fatalf("a runtime candidate was relocated: %q", err.Error())
	}
}

func TestUnresolvedNameIsLocated(t *testing.T) {
	_, l, source := locationFixture(t)
	source.positions["missing|name"] = SourceLocation{Filename: "/rows.yml", Line: 2, Column: 9}
	id, err := l.Create(EntryOptions{"id": "missing", "name": "./missing-plugin.js"}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	entry, _ := l.Store(id)
	imported := entry.ImportError()
	if imported == nil {
		t.Fatal("a missing name produced no diagnostic")
	}
	var missing *ModuleNotFoundError
	if !errors.As(imported, &missing) || missing.Specifier != "./missing-plugin.js" {
		t.Fatalf("diagnostic %v does not carry the specifier", imported)
	}
	want := "Cannot find package './missing-plugin.js' (at name, /rows.yml:2:9)"
	if imported.Error() != want {
		t.Fatalf("message %q, want %q", imported.Error(), want)
	}
}

func TestGetLocationIsTheTreeHook(t *testing.T) {
	_, l, source := locationFixture(t)
	id, err := l.Create(EntryOptions{"name": "cordis:example", "config": map[string]any{"value": 1.0}}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	entry, _ := l.Store(id)
	if entry.GetLocation([]any{"config", "value"}) != nil {
		t.Fatal("a tree without a position reported one")
	}
	if frames := entry.GetOuterStack(); len(frames) != 0 {
		t.Fatalf("frames without a position: %#v", frames)
	}
	source.positions["|"] = SourceLocation{Filename: "/rows.yml", Line: 4, Column: 3}
	source.positions["|config.value"] = SourceLocation{Filename: "/rows.yml", Line: 7, Column: 12}
	got := entry.GetLocation([]any{"config", "value"})
	if got == nil || *got != (SourceLocation{Filename: "/rows.yml", Line: 7, Column: 12}) {
		t.Fatalf("location %#v", got)
	}
	frames := entry.GetOuterStack()
	if len(frames) != 1 || frames[0] != "    at "+id+" (/rows.yml:4:3)" {
		t.Fatalf("frames %#v", frames)
	}
}

func TestPatchContextWaterfallRunsOncePerStart(t *testing.T) {
	root, l, _ := locationFixture(t)
	var seen []string
	var wrapped int
	disposer, err := root.OnWaterfall(EventPatchContext, func(args []cordis.Value, next *cordis.WaterfallNext) cordis.Value {
		entry, _ := args[0].(*Entry)
		if entry != nil {
			seen = append(seen, entry.Name())
		}
		wrapped++
		return next.Next()
	})
	if err != nil {
		t.Fatal(err)
	}
	defer disposer.Dispose()

	id, err := l.Create(EntryOptions{"id": "one", "name": "cordis:group", "group": true, "config": []any{}}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0] != "cordis:group" {
		t.Fatalf("waterfall saw %#v", seen)
	}
	if wrapped != 1 {
		t.Fatalf("wrapped %d times, want 1", wrapped)
	}
	entry, _ := l.Store(id)
	if !entry.Active() {
		t.Fatal("the entry did not start after the waterfall")
	}
}

func TestPatchContextWaterfallVetoesAConfigUpdate(t *testing.T) {
	root, l, _ := locationFixture(t)
	p := &probe{configs: map[string][]any{}}
	l.mu.Lock()
	l.lookup = func(name string) (registry.Factory, bool) {
		if name != "example" {
			return nil, false
		}
		return func() cordis.Plugin { return &testPlugin{name: "example", probe: p} }, true
	}
	l.mu.Unlock()

	running := true
	disposer, err := root.OnWaterfall(EventPatchContext, func(args []cordis.Value, next *cordis.WaterfallNext) cordis.Value {
		if !running {
			// the listener vetoes the patch by not calling next
			return nil
		}
		return next.Next()
	})
	if err != nil {
		t.Fatal(err)
	}
	defer disposer.Dispose()

	id, err := l.Create(EntryOptions{"name": "example", "config": map[string]any{"value": 1.0}}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	running = false
	if err := l.Update(id, EntryOptions{"config": map[string]any{"value": 2.0}}); err != nil {
		t.Fatal(err)
	}
	configs := p.get("example")
	if len(configs) != 1 {
		t.Fatalf("a vetoed patch reloaded the plugin: %#v", configs)
	}
}

func TestSelfDisposeMarksTheEntryDisabled(t *testing.T) {
	_, l, _ := locationFixture(t)
	changes := &[]EntryChange{}
	l.Commit = func(change EntryChange) { *changes = append(*changes, change) }
	id, err := l.Create(EntryOptions{"id": "self", "name": "cordis:example", "config": map[string]any{"value": 1.0}}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	*changes = (*changes)[:0]
	entry, _ := l.Store(id)
	fiber := entry.Fiber()
	if fiber == nil {
		t.Fatal("the entry did not start")
	}
	// a child plugin disposed by its owner is not the entry disposing itself
	fiberCtx, ok := fiber.Context()
	if !ok {
		t.Fatal("the entry fiber has no context")
	}
	child, err := fiberCtx.Plugin(&testPlugin{name: "child", probe: &probe{configs: map[string][]any{}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Dispose(); err != nil {
		t.Fatal(err)
	}
	if len(*changes) != 0 {
		t.Fatalf("a child disposal was reported: %#v", *changes)
	}

	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if len(*changes) != 1 {
		t.Fatalf("self-disposal reported %d changes, want 1", len(*changes))
	}
	change := (*changes)[0]
	if change.ID != "self" || change.Options["disabled"] != true {
		t.Fatalf("report %#v does not disable the entry", change)
	}
	if _, present := change.Legacy["disabled"]; present {
		t.Fatalf("legacy options already carried `disabled`: %#v", change.Legacy)
	}
	if entry.Fiber() != nil {
		t.Fatal("the entry still points at the disposed fiber")
	}
}

func TestLoaderRemovalIsNotASelfDispose(t *testing.T) {
	_, l, _ := locationFixture(t)
	changes := &[]EntryChange{}
	l.Commit = func(change EntryChange) { *changes = append(*changes, change) }
	id, err := l.Create(EntryOptions{"id": "gone", "name": "cordis:example"}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	*changes = (*changes)[:0]
	if err := l.Remove(id); err != nil {
		t.Fatal(err)
	}
	if len(*changes) != 1 || (*changes)[0].Options != nil {
		t.Fatalf("removal reported %#v", *changes)
	}
}

func TestAncestorTeardownIsNotASelfDispose(t *testing.T) {
	root, l, _ := locationFixture(t)
	changes := &[]EntryChange{}
	l.Commit = func(change EntryChange) { *changes = append(*changes, change) }
	groupId, err := l.Create(EntryOptions{"id": "g", "name": "cordis:group", "group": true, "config": []any{
		map[string]any{"id": "child", "name": "cordis:example"},
	}}, "", -1)
	if err != nil {
		t.Fatal(err)
	}
	*changes = (*changes)[:0]
	group, _ := l.Store(groupId)
	if err := group.Fiber().Dispose(); err != nil {
		t.Fatal(err)
	}
	// the group disposed itself, which the loader reports; the child went with
	// its ancestor and must not be reported as having disabled itself
	if len(*changes) != 1 || (*changes)[0].ID != "g" {
		t.Fatalf("teardown reported %#v", *changes)
	}
	*changes = (*changes)[:0]
	_ = root.DisposeAll()
	if len(*changes) != 0 {
		t.Fatalf("root teardown reported %#v", *changes)
	}
}
