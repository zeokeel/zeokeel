// Remaining cases of DSH packages/subagent/subagent-claude-code/tests/
// subagent-claude-code.spec.ts: the documented config surface (five native
// permission modes, optional model, grace bounds), named instances, and
// duplicate provider names.

package subagentclaudecode_test

import (
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	subagentclaudecode "github.com/zeokeel/zeokeel/packages/subagent/subagent-claude-code"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// claudePermissionModes lists the five documented non-interactive modes.
func claudePermissionModes() []subagentclaudecode.PermissionMode {
	return []subagentclaudecode.PermissionMode{
		subagentclaudecode.PermissionDontAsk,
		subagentclaudecode.PermissionAcceptEdits,
		subagentclaudecode.PermissionAuto,
		subagentclaudecode.PermissionPlan,
		subagentclaudecode.PermissionBypass,
	}
}

// TestConfigAcceptsTheDocumentedSurface proves the defaults and every native
// permission mode.
func TestConfigAcceptsTheDocumentedSurface(t *testing.T) {
	config, err := schemastery.Parse[subagentclaudecode.Config](subagentclaudecode.ConfigSchema, nil)
	if err != nil {
		t.Fatal(err)
	}
	if config.ProviderName != subagentclaudecode.DefaultProviderName ||
		config.PermissionMode != subagentclaudecode.DefaultPermissionMode ||
		config.DisposeGraceMs != subagentclaudecode.DefaultDisposeGraceMs || config.Model != "" || len(config.Env) != 0 {
		t.Fatalf("defaults = %+v", config)
	}
	if len(claudePermissionModes()) != 5 {
		t.Fatalf("permission modes = %v", claudePermissionModes())
	}
	for _, mode := range claudePermissionModes() {
		config, err := schemastery.Parse[subagentclaudecode.Config](subagentclaudecode.ConfigSchema, map[string]any{
			"model": "claude-sonnet", "permissionMode": string(mode), "env": map[string]any{"CANARY": "1"},
		})
		if err != nil {
			t.Fatalf("mode %s: %v", mode, err)
		}
		if config.Model != "claude-sonnet" || config.PermissionMode != mode || config.Env["CANARY"] != "1" {
			t.Fatalf("mode %s config = %+v", mode, config)
		}
	}
}

// TestConfigRejectsUnknownModesAndEmptyNames proves the schema refusals.
func TestConfigRejectsUnknownModesAndEmptyNames(t *testing.T) {
	for _, value := range []map[string]any{
		{"permissionMode": "acceptAll"},
		{"providerName": ""},
		{"model": ""},
	} {
		if _, err := schemastery.Parse[subagentclaudecode.Config](subagentclaudecode.ConfigSchema, value); err == nil {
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
	first, err := ctx.Plugin(&subagentclaudecode.Plugin{}, map[string]any{"providerName": "claude-a"})
	if err != nil || first.State() != cordis.Active {
		t.Fatalf("first row: %v", err)
	}
	second, err := ctx.Plugin(&subagentclaudecode.Plugin{}, map[string]any{"providerName": "claude-b", "permissionMode": "plan"})
	if err != nil || second.State() != cordis.Active {
		t.Fatalf("second row: %v", err)
	}
	if _, ok := runtime.GetProvider("claude-a"); !ok {
		t.Fatal("the first named instance must be registered")
	}
	if _, ok := runtime.GetProvider("claude-b"); !ok {
		t.Fatal("the second named instance must be registered")
	}
	if err := first.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := runtime.GetProvider("claude-a"); ok {
		t.Fatal("the disposed instance must leave")
	}
	if _, ok := runtime.GetProvider("claude-b"); !ok {
		t.Fatal("the surviving instance must stay registered")
	}
}

// TestDuplicateProviderNameNeverReplacesTheFirst proves a second row with the
// same name fails and the first keeps ownership.
func TestDuplicateProviderNameNeverReplacesTheFirst(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	mountHost(t, ctx)
	runtime, _ := cordis.Get(ctx, subagent.Key)
	first, err := ctx.Plugin(&subagentclaudecode.Plugin{}, nil)
	if err != nil || first.State() != cordis.Active {
		t.Fatalf("first row: %v", err)
	}
	owner, _ := runtime.GetProvider("claude-code")
	duplicate, err := ctx.Plugin(&subagentclaudecode.Plugin{}, nil)
	if err == nil && duplicate != nil && duplicate.State() == cordis.Active {
		t.Fatal("a duplicate provider name must fail the row")
	}
	if err != nil && !strings.Contains(err.Error(), "already registered") {
		t.Fatalf("duplicate error = %v", err)
	}
	if current, ok := runtime.GetProvider("claude-code"); !ok || current != owner {
		t.Fatal("the first instance must keep its registration")
	}
}
