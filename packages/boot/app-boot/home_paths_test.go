// Port of DSH packages/boot/app-boot: `ctx.provide('dshHomePath', dshHomePath)`
// and `ctx.provide('dshPath', dshPath)` (src/index.ts, inside
// `mountRootInclude`), and of what a Loader `!!js` expression sees because of
// them (tests/app-boot.spec.ts evaluates the same names through `with (ctx)`).

package appboot

import (
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// capturingPlugin records the config a Loader row activated with.
type capturingPlugin struct {
	got cordis.Value
}

func (p *capturingPlugin) Name() string     { return "capture" }
func (p *capturingPlugin) Inject() []string { return nil }

func (p *capturingPlugin) Activate(_ cordis.Context, config cordis.Value) error {
	p.got = config
	return nil
}

// A row whose config carries `!!js dshHomePath(...)` / `!!js dshPath(...)` — the
// shipped shape (`root: !!js dshHomePath('sessions')`,
// `outputDirectory: !!js dshHomePath('office-kit', 'outputs')`) — reads the boot
// home from the context services app-boot provides, exactly as DSH's
// `with (ctx)` scope does.
func TestBootResolvesHomePathServicesInLoaderExpressions(t *testing.T) {
	home := t.TempDir()
	captured := &capturingPlugin{}
	lookup := func(string) (registry.Factory, bool) {
		return func() cordis.Plugin { return captured }, true
	}
	config := write(t, filepath.Join(home, "cordis.yml"), "[]\n")
	patches, err := parsePatchList("bin", "inline", `
- insert:
    - id: sessions
      name: capture
      config:
        root: !!js dshHomePath('sessions')
        outputs: !!js dshPath('cache', 'office-kit', 'outputs')
        home: !!js dshHomePath()
`, "overlay")
	if err != nil {
		t.Fatal(err)
	}
	app, err := Boot("bin", config, BootOptions{Patches: patches, Lookup: lookup, Home: home, Warn: func(string) {}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Dispose() })
	config2, ok := loader.AsMap(captured.got)
	if !ok {
		t.Fatalf("config %#v", captured.got)
	}
	if got, want := config2["root"], filepath.Join(home, "sessions"); got != want {
		t.Errorf("root = %#v, want %q", got, want)
	}
	if got, want := config2["outputs"], filepath.Join(home, "cache", "office-kit", "outputs"); got != want {
		t.Errorf("outputs = %#v, want %q", got, want)
	}
	if got := config2["home"]; got != home {
		t.Errorf("home = %#v, want %q", got, home)
	}
}

// Both services exist on the booted context under DSH's keys, so any row (or
// later Go plugin) can read them the way `ctx.get('dshHomePath')` does.
func TestBootProvidesHomePathServicesOnTheContext(t *testing.T) {
	home := t.TempDir()
	app, _, _ := bootWith(t, "- insert:\n    - id: ok\n      name: ok\n", map[string]*testPlugin{"ok": {name: "ok"}})
	if app == nil {
		t.Fatal("boot failed")
	}
	if value, ok := app.Ctx.GetNamed(DshHomePathServiceName); !ok || value == nil {
		t.Fatalf("%s service = %#v, %v", DshHomePathServiceName, value, ok)
	}
	if value, ok := app.Ctx.GetNamed(DshPathServiceName); !ok || value == nil {
		t.Fatalf("%s service = %#v, %v", DshPathServiceName, value, ok)
	}
	if DshHomePathKey.Name() != "dshHomePath" || DshPathKey.Name() != "dshPath" {
		t.Fatalf("keys %q %q", DshHomePathKey.Name(), DshPathKey.Name())
	}
	_ = home
}

// The service values are callable `!!js` host functions, and disposing the tree
// withdraws them (they are provided on the booted context).
func TestProvidedHomePathsAnswerAsHostFunctions(t *testing.T) {
	home := t.TempDir()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := ProvideHomePaths(root, home); err != nil {
		t.Fatal(err)
	}
	env := loader.DefaultEnv()
	env.Service = root.GetNamed
	for _, c := range []struct{ expr, want string }{
		{"dshHomePath('sessions')", filepath.Join(home, "sessions")},
		{"ctx.dshHomePath('sessions', 'index.sqlite')", filepath.Join(home, "sessions", "index.sqlite")},
		{"ctx.get('dshHomePath')('office-kit', 'outputs')", filepath.Join(home, "office-kit", "outputs")},
		{"dshPath('data', 'attachments', 'v1')", filepath.Join(home, "data", "attachments", "v1")},
		{"dshPath({ category: 'cache' }, 'x')", filepath.Join(home, "cache", "x")},
		{"ctx.dshPath('state', 'logs')", filepath.Join(home, "state", "logs")},
	} {
		got, err := loader.Evaluate(&env, c.expr)
		if err != nil {
			t.Errorf("%s: %v", c.expr, err)
			continue
		}
		if got != c.want {
			t.Errorf("%s = %#v, want %q", c.expr, got, c.want)
		}
	}
	// No hook, no service: the name is unavailable rather than silently wrong.
	if _, err := loader.Evaluate(&loader.Env{}, "dshPath('cache', 'x')"); err == nil ||
		!strings.Contains(err.Error(), "dshPath is not available") {
		t.Errorf("dshPath without a host: %v", err)
	}
	if _, err := loader.Evaluate(&env, "dshPath({ category: 'cache', dshHome: '/elsewhere' }, 'x')"); err == nil ||
		!strings.Contains(err.Error(), "an explicit dshHome override is not available") {
		t.Errorf("dshHome override: %v", err)
	}
}
