// The DSH package's only spec (tests/skills.spec.ts) checks the shipped
// dsh-doc skill documents, which this port does not ship (PARITY.md). These
// tests port the agent-preset-registry spec case that drives this row
// ("validates malformed child YAML at the declaring plugin") and cover the
// row's lifecycle.

package agentpreset

import (
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

func setup(t *testing.T) (*loader.Loader, *agentpresetregistry.AgentPresetRegistry) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	ld, _, err := loader.Start(root, loader.Options{
		Lookup: func(string) (registry.Factory, bool) { return nil, false },
		Builtins: map[string]registry.Factory{
			"group":  loader.NewGroup,
			"preset": func() cordis.Plugin { return &Plugin{} },
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []cordis.Plugin{session.Plugin{}, sessionprojection.Plugin{}, &coreagent.Plugin{}} {
		if _, err := root.Plugin(p, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := root.Plugin(&agentpresetregistry.Plugin{}, map[string]any{"default": "standard"}); err != nil {
		t.Fatal(err)
	}
	presets, _ := root.Get(agentpresetregistry.Key)
	return ld, presets
}

func TestValidatesMalformedChildYAMLAndRetainsDiagnostics(t *testing.T) {
	ld, presets := setup(t)
	if err := ld.Root.Update([]any{map[string]any{"id": "invalid", "name": "cordis:preset", "config": map[string]any{"id": "invalid", "plugins": []any{1.0}}}}); err != nil {
		t.Fatal(err)
	}
	resolved, err := presets.Resolve("invalid")
	if err != nil || resolved.Broken == nil || !strings.Contains(*resolved.Broken, "not a plugin row") {
		t.Fatal(resolved, err)
	}
	if rows := presets.CompositionInventory()[0].Rows; rows == nil || len(rows) != 0 {
		t.Fatalf("%#v", rows)
	}
}

func TestRowRegistersReRegistersOnConfigChangeAndUnregisters(t *testing.T) {
	ld, presets := setup(t)
	row := func(name string, expr loader.JsExpr) map[string]any {
		return map[string]any{"id": "preset-standard", "name": "cordis:preset", "config": map[string]any{
			"id": "standard", "name": name, "order": 1.0,
			"plugins": []any{map[string]any{"id": "off", "name": "missing", "disabled": expr}},
		}}
	}
	if err := ld.Root.Update([]any{row("Standard", loader.JsExpr{Expr: "true"})}); err != nil {
		t.Fatal(err)
	}
	list := presets.List()
	if len(list) != 1 || list[0].ID != "standard" || *list[0].Name != "Standard" || *list[0].Order != 1 || list[0].Broken != nil {
		t.Fatalf("%#v", list)
	}
	// The child expression reached the registry unevaluated.
	document, err := presets.ReadDocument("standard")
	if err != nil || !strings.Contains(document.Content, "disabled: !!js true") {
		t.Fatal(document, err)
	}
	if err := ld.Root.Update([]any{row("Renamed", loader.JsExpr{Expr: "true"})}); err != nil {
		t.Fatal(err)
	}
	if list := presets.List(); len(list) != 1 || *list[0].Name != "Renamed" {
		t.Fatalf("%#v", list)
	}
	if err := ld.Root.Update([]any{}); err != nil {
		t.Fatal(err)
	}
	if list := presets.List(); len(list) != 0 {
		t.Fatalf("%#v", list)
	}
}

func TestRejectsMissingID(t *testing.T) {
	_, err := ConfigSchema.Validate(map[string]any{"plugins": []any{}})
	if err == nil {
		t.Fatal("a preset without an id validated")
	}
}
