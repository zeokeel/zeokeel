// Ports of DSH scripts/cordis-loader-rc9.spec.ts ("Loader 1.0.0-rc.9 entry
// options"), scripts/cordis-entry-commit.spec.ts (separator ids) and the
// activation semantics of vendor/loader (disabled, group, isolate, inject,
// unresolved names).
package loader

import (
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/internal/registry"
)

type probe struct {
	mu      sync.Mutex
	configs map[string][]any
}

func (p *probe) record(name string, config any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.configs[name] = append(p.configs[name], config)
}

func (p *probe) get(name string) []any {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.configs[name]
}

type testPlugin struct {
	name    string
	probe   *probe
	inject  []string
	provide string
}

func (t *testPlugin) Name() string     { return t.name }
func (t *testPlugin) Inject() []string { return t.inject }
func (t *testPlugin) Activate(ctx cordis.Context, config cordis.Value) error {
	t.probe.record(t.name, config)
	if t.provide != "" {
		_, err := ctx.Provide(cordis.NewServiceKey[string](t.provide), t.name)
		return err
	}
	return nil
}

func setup(t *testing.T, env *Env) (cordis.Context, *Loader, *probe) {
	t.Helper()
	p := &probe{configs: map[string][]any{}}
	plugins := map[string]func() cordis.Plugin{
		"example":  func() cordis.Plugin { return &testPlugin{name: "example", probe: p} },
		"provider": func() cordis.Plugin { return &testPlugin{name: "provider", probe: p, provide: "svc"} },
		"consumer": func() cordis.Plugin { return &testPlugin{name: "consumer", probe: p, inject: []string{"svc"}} },
		"needsDep": func() cordis.Plugin { return &testPlugin{name: "needsDep", probe: p} },
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	l, _, err := Start(root, Options{
		Env: env,
		Lookup: func(name string) (registry.Factory, bool) {
			f, ok := plugins[name]
			if !ok {
				return nil, false
			}
			return f, true
		},
		Builtins: map[string]registry.Factory{"group": NewGroup, "example": plugins["example"]},
	})
	if err != nil {
		t.Fatal(err)
	}
	return root, l, p
}

func TestRejectsInvalidOptionsBeforeATreeChanges(t *testing.T) {
	_, l, _ := setup(t, nil)
	_, err := l.Create(EntryOptions{"name": "cordis:example", "disabled": "yes", "isolate": map[string]any{"svc": 1.0}}, "", -1)
	var ve *EntryValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("got %v", err)
	}
	want := []Issue{
		{Message: "disabled must be a boolean", Path: []any{"disabled"}},
		{Message: "isolate.svc must be true or a string", Path: []any{"isolate", "svc"}},
	}
	if !reflect.DeepEqual(ve.Issues, want) {
		t.Fatalf("issues %#v", ve.Issues)
	}
	if len(l.Root.Data()) != 0 {
		t.Fatal("tree changed")
	}
	if _, err := l.Create(EntryOptions{"name": "cordis:example", "group": true}, "", -1); err == nil || !strings.Contains(err.Error(), "config is required") {
		t.Fatalf("got %v", err)
	}
}

func TestAcceptsExplicitIdsContainingTheSeparator(t *testing.T) {
	_, l, _ := setup(t, nil)
	id, err := l.Create(EntryOptions{"id": "a:b", "name": "cordis:example"}, "", -1)
	if err != nil || id != "a:b" {
		t.Fatalf("%q %v", id, err)
	}
	entry, ok := l.Store("a:b")
	if !ok || !entry.Active() {
		t.Fatal("entry not active")
	}
	if _, err := l.Resolve("a:b"); err == nil || err.Error() != "cannot resolve entry a:b" {
		t.Fatalf("got %v", err)
	}
}

func TestMountActivatesEntriesAndRecordsUnresolved(t *testing.T) {
	env := DefaultEnv()
	env.LookupEnv = func(k string) (string, bool) {
		if k == "MODE" {
			return "fast", true
		}
		return "", false
	}
	env.Platform = "linux"
	root, l, p := setup(t, &env)
	if _, err := root.Provide(cordis.NewServiceKey[map[string]any]("profileContext"), map[string]any{"name": "web"}); err != nil {
		t.Fatal(err)
	}
	got, ok := root.Get(ServiceKey)
	if !ok || got != l {
		t.Fatal("loader service not provided")
	}
	err := l.Mount([]EntryOptions{
		{"id": "a", "name": "example", "config": map[string]any{"mode": JsExpr{Expr: "process.env.MODE ?? 'slow'"}, "profile": JsExpr{Expr: "ctx.get('profileContext')?.name"}}},
		{"id": "off", "name": "example", "disabled": true},
		{"id": "desktop-only", "name": "example", "disabled": JsExpr{Expr: "ctx.get('profileContext')?.name !== 'desktop'"}},
		{"id": "win-only", "name": "example", "disabled": JsExpr{Expr: "process.platform !== 'win32'"}},
		{"id": "m1", "name": "@deepseek-ai/dsh-missing"},
		{"id": "m2", "name": "@deepseek-ai/dsh-missing"},
		{"id": "m3", "name": "@deepseek-ai/dsh-missing", "disabled": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfgs := p.get("example"); len(cfgs) != 1 || !reflect.DeepEqual(cfgs[0], map[string]any{"mode": "fast", "profile": "web"}) {
		t.Fatalf("configs %#v", cfgs)
	}
	infos := map[string]EntryInfo{}
	var ids []string
	for _, e := range l.Entries() {
		info := e.Info()
		infos[info.ID] = info
		ids = append(ids, info.ID)
	}
	if !reflect.DeepEqual(ids, []string{"a", "off", "desktop-only", "win-only", "m1", "m2", "m3"}) {
		t.Fatalf("ids %v", ids)
	}
	if a := infos["a"]; !a.Active || a.Disabled || a.Name != "example" || !IsJsExpr(a.Config.(map[string]any)["mode"]) {
		t.Fatalf("a %#v", a)
	}
	for _, id := range []string{"off", "desktop-only", "win-only", "m3"} {
		if info := infos[id]; !info.Disabled || info.Active || info.Unresolved {
			t.Fatalf("%s %#v", id, info)
		}
	}
	want := []UnresolvedEntry{{ID: "m1", Name: "@deepseek-ai/dsh-missing"}, {ID: "m2", Name: "@deepseek-ai/dsh-missing"}}
	if got := l.Unresolved(); !reflect.DeepEqual(got, want) {
		t.Fatalf("unresolved %#v", got)
	}

	// update: config change reconfigures, disabling stops, removal drops.
	if err := l.Update("a", EntryOptions{"config": map[string]any{"mode": "x"}}); err != nil {
		t.Fatal(err)
	}
	if cfgs := p.get("example"); len(cfgs) != 2 || !reflect.DeepEqual(cfgs[1], map[string]any{"mode": "x"}) {
		t.Fatalf("configs %#v", cfgs)
	}
	a, _ := l.Resolve("a")
	fiber := a.Fiber()
	if err := l.Update("a", EntryOptions{"disabled": true}); err != nil {
		t.Fatal(err)
	}
	if a.Active() || fiber.State() != cordis.Disposed {
		t.Fatalf("a still running: %s", fiber.State())
	}
	if err := l.Remove("m1"); err != nil {
		t.Fatal(err)
	}
	if got := l.Unresolved(); len(got) != 1 || got[0].ID != "m2" {
		t.Fatalf("unresolved %#v", got)
	}
	// re-mount without an id removes it
	if err := l.Mount([]EntryOptions{{"id": "m2", "name": "@deepseek-ai/dsh-missing"}}); err != nil {
		t.Fatal(err)
	}
	if n := len(l.Entries()); n != 1 {
		t.Fatalf("entries %d", n)
	}
}

func TestGroupIsolateAndInject(t *testing.T) {
	root, l, p := setup(t, nil)
	err := l.Mount([]EntryOptions{
		{"id": "outside", "name": "consumer"},
		{"id": "g", "name": "cordis:group", "group": true, "isolate": map[string]any{"svc": true}, "config": []any{
			map[string]any{"id": "prov", "name": "provider"},
			map[string]any{"id": "inner", "name": "consumer", "config": map[string]any{"v": 1.0}},
		}},
		{"id": "off", "name": "cordis:group", "group": true, "disabled": true, "config": []any{
			map[string]any{"id": "child", "name": "example"},
		}},
		{"id": "dep", "name": "example", "inject": []any{"later"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	get := func(id string) *Entry {
		e, err := l.Resolve(id)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	if !get("g").Active() || !get("prov").Active() || !get("inner").Active() {
		t.Fatal("group members not active")
	}
	// the group isolates `svc`: the outside consumer never sees it
	if get("outside").Active() {
		t.Fatal("isolated service leaked out of the group")
	}
	if _, ok := root.GetNamed("svc"); ok {
		t.Fatal("isolated service visible at root")
	}
	// a disabled group runs, its children are disabled
	if !get("off").Active() || get("child").Active() || !get("child").Disabled() {
		t.Fatal("disabled group semantics")
	}
	// entry inject gates activation
	if get("dep").Active() {
		t.Fatal("dep active before its injection")
	}
	if _, err := root.Provide(cordis.NewServiceKey[string]("later"), "x"); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	if !get("dep").Active() {
		t.Fatalf("dep not active after injection: %s", get("dep").Fiber().State())
	}
	// group config update reconciles children without restarting the group
	gf := get("g").Fiber()
	if err := l.Update("g", EntryOptions{"config": []any{
		map[string]any{"id": "prov", "name": "provider"},
		map[string]any{"id": "inner", "name": "consumer", "config": map[string]any{"v": 2.0}},
	}}); err != nil {
		t.Fatal(err)
	}
	if get("g").Fiber() != gf {
		t.Fatal("group restarted")
	}
	if cfgs := p.get("consumer"); !reflect.DeepEqual(cfgs[len(cfgs)-1], map[string]any{"v": 2.0}) {
		t.Fatalf("consumer configs %#v", cfgs)
	}
	if !get("inner").Active() {
		t.Fatal("inner not active after update")
	}
	var ids []string
	for _, e := range l.Entries() {
		ids = append(ids, e.ID())
	}
	if !reflect.DeepEqual(ids, []string{"outside", "g", "prov", "inner", "off", "child", "dep"}) {
		t.Fatalf("ids %v", ids)
	}
}
