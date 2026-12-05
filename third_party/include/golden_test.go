// Golden composition test over the real DSH bundle patches (testdata/README.md).
package include

import (
	"path/filepath"
	"reflect"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

func readLayers(t *testing.T, names ...string) [][]PatchOptions {
	t.Helper()
	var layers [][]PatchOptions
	for _, name := range names {
		patches, err := ReadPatchFile(filepath.Join("testdata", "bundle", name, "cordis.patch.yml"))
		if err != nil {
			t.Fatal(err)
		}
		layers = append(layers, patches)
	}
	return layers
}

func TestGoldenBaseWebApp(t *testing.T) {
	layers := readLayers(t, "base", "web-app")
	if len(layers[0]) != 1 {
		t.Fatalf("base: want one insert patch, got %d", len(layers[0]))
	}
	if len(layers[1]) != 26 {
		t.Fatalf("web-app: want 26 patches, got %d", len(layers[1]))
	}
	var warnings []string
	entries := ComposeEntries(layers, func(message string) { warnings = append(warnings, message) })
	if len(warnings) > 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	// 102 base rows + 115 web-app rows, no shared ids.
	if len(entries) != 217 {
		t.Fatalf("want 217 entries, got %d", len(entries))
	}
	byID := map[string]loader.EntryOptions{}
	for _, e := range entries {
		if _, dup := byID[e.ID()]; dup {
			t.Fatalf("duplicate id %s", e.ID())
		}
		byID[e.ID()] = e
	}
	if first := entries[0]; first.ID() != "tool-plugin-manager" || first.Name() != "@deepseek-ai/dsh-plugin-manager/tools" || first["disabled"] != true {
		t.Fatalf("first entry: %v", first)
	}
	if e := entries[101]; e.ID() != "llm-deepseek-account" {
		t.Fatalf("last base row: %s", e.ID())
	}
	if e := entries[102]; e.ID() != "desktop-product-telemetry" || e.Name() != "@deepseek-ai/dsh-host-product-telemetry-otel" {
		t.Fatalf("first web-app row: %v", e)
	}
	if last := entries[216]; last.ID() != "ui-trajectory" {
		t.Fatalf("last entry: %s", last.ID())
	}

	// web-app replaces the whole system-prompt config (base personaPrefix: '').
	sp := byID["system-prompt"]
	if sp.Name() != "@deepseek-ai/dsh-system-prompt" {
		t.Fatalf("system-prompt name %q", sp.Name())
	}
	if cfg, _ := loader.AsMap(sp.Config()); len(cfg) != 1 || cfg["personaPrefix"] != "You are a coding agent powered by the {{model}} model." {
		t.Fatalf("system-prompt config %#v", sp.Config())
	}

	// disabled: true in base, re-enabled with a replaced config by web-app.
	apr := byID["agent-preset-registry"]
	if apr["disabled"] != false {
		t.Fatalf("agent-preset-registry disabled %#v", apr["disabled"])
	}
	if cfg, _ := loader.AsMap(apr.Config()); len(cfg) != 1 || cfg["default"] != "standard" {
		t.Fatalf("agent-preset-registry config %#v", apr.Config())
	}

	// a `!!js` disabled in base, overridden with a literal by web-app.
	if byID["tool-bash"]["disabled"] != true || byID["tool-bash"].Name() != "@deepseek-ai/dsh-tool-bash" {
		t.Fatalf("tool-bash %v", byID["tool-bash"])
	}
	// untouched base rows keep their expressions literal.
	if d := byID["plugin-manager"]["disabled"]; d != (loader.JsExpr{Expr: "!ctx.get('profileContext')"}) {
		t.Fatalf("plugin-manager disabled %#v", d)
	}
	// The shipped preset table keeps the order the bundle file declares: DSH
	// reads it as `Object.keys(config.presets)` (D12).
	if presets, ok := byID["permission"].Config().(*sf.Object); ok {
		table, ok := presets.At("presets").(*sf.Object)
		if !ok {
			t.Fatalf("permission presets %#v", presets.At("presets"))
		}
		if got, want := table.Keys(), []string{"read-only", "workspace-write", "danger-full-access"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("preset order %v, want %v", got, want)
		}
	} else {
		t.Fatalf("permission config is %T, want an ordered object", byID["permission"].Config())
	}

	policy, _ := loader.AsMap(byID["approval"].Config())
	if policy["policy"] != (loader.JsExpr{Expr: "(process.env.DSH_PERMISSION_MODE ?? 'workspace-write') === 'danger-full-access' ? 'never' : 'ask'"}) {
		t.Fatalf("approval config %#v", policy)
	}
	if _, has := byID["timer"]["config"]; has || byID["timer"].Name() != "@deepseek-ai/cordis-plugin-timer" {
		t.Fatalf("timer %v", byID["timer"])
	}

	// a web-app inserted row
	tel := byID["desktop-product-telemetry"]
	if tel["disabled"] != (loader.JsExpr{Expr: "ctx.get('profileContext')?.name !== 'desktop'"}) {
		t.Fatalf("telemetry disabled %#v", tel["disabled"])
	}
	telCfg, _ := loader.AsMap(tel.Config())
	if telCfg["scheduledDelayMillis"] != 30000.0 || telCfg["serviceName"] != "deepseek-harness-desktop" ||
		telCfg["serviceVersion"] != (loader.JsExpr{Expr: "process.env.DSH_CLIENT_VERSION"}) {
		t.Fatalf("telemetry config %#v", telCfg)
	}
	if cfg, _ := loader.AsMap(byID["session-query-sqlite"].Config()); cfg["path"] != ":memory:" || cfg["openAt"] != "never" {
		t.Fatalf("session-query-sqlite config %#v", cfg)
	}

	// The composed rows evaluate under the whitelist environment.
	home := func(segments ...string) (string, error) {
		return filepath.Join(append([]string{"/home/u/.zeokeel"}, segments...)...), nil
	}
	env := loader.Env{
		LookupEnv: func(string) (string, bool) { return "", false },
		Cwd:       func() (string, error) { return "/work", nil },
		Platform:  "linux",
		HomePath:  home,
		Service: func(name string) (any, bool) {
			switch name {
			case "profileContext":
				return map[string]any{"name": "desktop"}, true
			case "webStartup":
				return map[string]any{"port": 4000.0}, true
			}
			return nil, false
		},
	}
	for _, e := range entries {
		if _, err := loader.Interpolate(&env, map[string]any(e)); err != nil {
			t.Errorf("%s: %v", e.ID(), err)
		}
	}
	resolved, err := loader.Interpolate(&env, byID["session-persistence-jsonl"].Config())
	if cfg, _ := loader.AsMap(resolved); err != nil || cfg["root"] != "/home/u/.zeokeel/sessions" {
		t.Fatalf("sessions root %#v %v", resolved, err)
	}
	resolved, err = loader.Interpolate(&env, byID["approval"].Config())
	if cfg, _ := loader.AsMap(resolved); err != nil || cfg["policy"] != "ask" {
		t.Fatalf("approval policy %#v %v", resolved, err)
	}
}
