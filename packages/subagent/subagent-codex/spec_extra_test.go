// Remaining cases of DSH packages/subagent/subagent-codex/tests/
// subagent-codex.spec.ts: the documented config surface, named instances that
// stay isolated, and duplicate provider names that never replace the first.

package subagentcodex_test

import (
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	subagentcodex "github.com/zeokeel/zeokeel/packages/subagent/subagent-codex"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// TestConfigAcceptsTheDocumentedSurface proves the defaults and every
// documented permission mode.
func TestConfigAcceptsTheDocumentedSurface(t *testing.T) {
	config, err := schemastery.Parse[subagentcodex.Config](subagentcodex.ConfigSchema, nil)
	if err != nil {
		t.Fatal(err)
	}
	if config.ProviderName != subagentcodex.DefaultProviderName || config.PermissionMode != subagentcodex.DefaultPermissionMode ||
		config.DisposeGraceMs != subagentcodex.DefaultDisposeGraceMs || config.Model != "" || len(config.Env) != 0 {
		t.Fatalf("defaults = %+v", config)
	}
	for _, mode := range subagentcodex.CodexPermissionModes {
		config, err := schemastery.Parse[subagentcodex.Config](subagentcodex.ConfigSchema, map[string]any{
			"model": "gpt-codex", "permissionMode": string(mode), "env": map[string]any{"CANARY": "1"},
		})
		if err != nil {
			t.Fatalf("mode %s: %v", mode, err)
		}
		if config.Model != "gpt-codex" || config.PermissionMode != mode || config.Env["CANARY"] != "1" {
			t.Fatalf("mode %s config = %+v", mode, config)
		}
	}
	if len(subagentcodex.CodexPermissionModes) != 3 {
		t.Fatalf("permission modes = %v", subagentcodex.CodexPermissionModes)
	}
}

// TestConfigRejectsEmptyNamesAndUnknownModes proves the schema refuses an
// empty name, an empty model, and an unknown permission mode.
func TestConfigRejectsEmptyNamesAndUnknownModes(t *testing.T) {
	cases := []map[string]any{
		{"providerName": ""},
		{"model": ""},
		{"permissionMode": "always"},
		{"disposeGraceMs": "soon"},
	}
	for _, value := range cases {
		if _, err := schemastery.Parse[subagentcodex.Config](subagentcodex.ConfigSchema, value); err == nil {
			t.Fatalf("config %v must be rejected", value)
		}
	}
}

// TestNamedInstancesStayIsolated proves two rows register independent
// providers and disposing one leaves the other.
func TestNamedInstancesStayIsolated(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	mountHost(t, ctx)
	runtime, _ := cordis.Get(ctx, subagent.Key)
	first, err := ctx.Plugin(&subagentcodex.Plugin{}, map[string]any{"providerName": "codex-a", "model": "a-model"})
	if err != nil || first.State() != cordis.Active {
		t.Fatalf("first row: %v", err)
	}
	second, err := ctx.Plugin(&subagentcodex.Plugin{}, map[string]any{"providerName": "codex-b"})
	if err != nil || second.State() != cordis.Active {
		t.Fatalf("second row: %v", err)
	}
	if provider, ok := runtime.GetProvider("codex-a"); !ok || provider.Name() != "codex-a" {
		t.Fatal("the named instance must register its own name")
	}
	if _, ok := runtime.GetProvider("codex-b"); !ok {
		t.Fatal("the second instance must be registered")
	}
	if _, ok := runtime.GetProvider("codex"); ok {
		t.Fatal("the default name must stay unregistered")
	}
	if err := first.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := runtime.GetProvider("codex-a"); ok {
		t.Fatal("the disposed instance must leave")
	}
	if _, ok := runtime.GetProvider("codex-b"); !ok {
		t.Fatal("the surviving instance must stay registered")
	}
}

// TestDuplicateProviderNameNeverReplacesTheFirst proves a second row with the
// same name fails and the first instance keeps ownership.
func TestDuplicateProviderNameNeverReplacesTheFirst(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	mountHost(t, ctx)
	runtime, _ := cordis.Get(ctx, subagent.Key)
	first, err := ctx.Plugin(&subagentcodex.Plugin{}, map[string]any{})
	if err != nil || first.State() != cordis.Active {
		t.Fatalf("first row: %v", err)
	}
	owner, _ := runtime.GetProvider("codex")
	duplicate, err := ctx.Plugin(&subagentcodex.Plugin{}, map[string]any{})
	if err == nil && duplicate != nil && duplicate.State() == cordis.Active {
		t.Fatal("a duplicate provider name must fail the row")
	}
	if err != nil && !strings.Contains(err.Error(), "already registered") {
		t.Fatalf("duplicate error = %v", err)
	}
	if current, ok := runtime.GetProvider("codex"); !ok || current != owner {
		t.Fatal("the first instance must keep its registration")
	}
}
