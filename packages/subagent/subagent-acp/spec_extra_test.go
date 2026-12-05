// Remaining cases of DSH packages/subagent/subagent-acp/tests/
// subagent-acp.spec.ts: the documented config surface (required command, two
// permission policies, args/env defaults, grace bounds), named instances, and
// duplicate provider names.

package subagentacp_test

import (
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	subagentacp "github.com/zeokeel/zeokeel/packages/subagent/subagent-acp"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// TestConfigAcceptsTheDocumentedSurface proves the defaults and both
// permission policies.
func TestConfigAcceptsTheDocumentedSurface(t *testing.T) {
	config, err := schemastery.Parse[subagentacp.Config](subagentacp.ConfigSchema, map[string]any{"command": "child-agent"})
	if err != nil {
		t.Fatal(err)
	}
	if config.ProviderName != "acp" || config.Command != "child-agent" || config.Permission != subagentacp.PermissionReject ||
		len(config.Args) != 0 || len(config.Env) != 0 ||
		config.DisposeEofGraceMs != subagentacp.DefaultDisposeEofGraceMs ||
		config.DisposeGraceMs != subagentacp.DefaultDisposeGraceMs {
		t.Fatalf("defaults = %+v", config)
	}
	for _, policy := range []subagentacp.PermissionPolicy{subagentacp.PermissionAllow, subagentacp.PermissionReject} {
		config, err := schemastery.Parse[subagentacp.Config](subagentacp.ConfigSchema, map[string]any{
			"command": "child", "args": []any{"--stdio"}, "permission": string(policy),
			"env": map[string]any{"CANARY": "1"}, "disposeGraceMs": 1500,
		})
		if err != nil {
			t.Fatalf("policy %s: %v", policy, err)
		}
		if config.Permission != policy || len(config.Args) != 1 || config.Env["CANARY"] != "1" || config.DisposeGraceMs != 1500 {
			t.Fatalf("policy %s config = %+v", policy, config)
		}
	}
}

// TestConfigRequiresACommandAndRejectsUnknownPolicy proves the two schema
// refusals.
func TestConfigRequiresACommandAndRejectsUnknownPolicy(t *testing.T) {
	if _, err := schemastery.Parse[subagentacp.Config](subagentacp.ConfigSchema, map[string]any{}); err == nil {
		t.Fatal("a missing command must be rejected")
	}
	if _, err := schemastery.Parse[subagentacp.Config](subagentacp.ConfigSchema, map[string]any{
		"command": "child", "permission": "ask",
	}); err == nil {
		t.Fatal("an unknown permission policy must be rejected")
	}
	if _, err := schemastery.Parse[subagentacp.Config](subagentacp.ConfigSchema, map[string]any{
		"command": "child", "args": "not-a-list",
	}); err == nil {
		t.Fatal("args must be a list")
	}
}

// TestGraceBoundsAreEnforced proves both graces must be positive finite and
// within the timer ceiling.
func TestGraceBoundsAreEnforced(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	mountHost(t, ctx)
	for name := range map[string]struct{}{"disposeGraceMs": {}, "disposeEofGraceMs": {}} {
		for _, value := range []any{0, -1, 1e12} {
			config := map[string]any{"command": "child-agent", name: value}
			fiber, err := ctx.Plugin(&subagentacp.Plugin{}, config)
			if err == nil && fiber != nil && fiber.State() == cordis.Active {
				t.Fatalf("%s=%v must be rejected", name, value)
			}
			if err != nil && !strings.Contains(err.Error(), name) {
				t.Fatalf("%s=%v error = %v", name, value, err)
			}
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
	first, err := ctx.Plugin(&subagentacp.Plugin{}, map[string]any{"providerName": "acp-a", "command": "child-a"})
	if err != nil || first.State() != cordis.Active {
		t.Fatalf("first row: %v", err)
	}
	second, err := ctx.Plugin(&subagentacp.Plugin{}, map[string]any{"providerName": "acp-b", "command": "child-b"})
	if err != nil || second.State() != cordis.Active {
		t.Fatalf("second row: %v", err)
	}
	if _, ok := runtime.GetProvider("acp-a"); !ok {
		t.Fatal("the first named instance must be registered")
	}
	if _, ok := runtime.GetProvider("acp-b"); !ok {
		t.Fatal("the second named instance must be registered")
	}
	if err := first.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := runtime.GetProvider("acp-a"); ok {
		t.Fatal("the disposed instance must leave")
	}
	if _, ok := runtime.GetProvider("acp-b"); !ok {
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
	first, err := ctx.Plugin(&subagentacp.Plugin{}, map[string]any{"command": "child-agent"})
	if err != nil || first.State() != cordis.Active {
		t.Fatalf("first row: %v", err)
	}
	owner, _ := runtime.GetProvider("acp")
	duplicate, err := ctx.Plugin(&subagentacp.Plugin{}, map[string]any{"command": "other-child"})
	if err == nil && duplicate != nil && duplicate.State() == cordis.Active {
		t.Fatal("a duplicate provider name must fail the row")
	}
	if err != nil && !strings.Contains(err.Error(), "already registered") {
		t.Fatalf("duplicate error = %v", err)
	}
	if current, ok := runtime.GetProvider("acp"); !ok || current != owner {
		t.Fatal("the first instance must keep its registration")
	}
}
