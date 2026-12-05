// Remaining cases of DSH packages/subagent/subagent-dsh-sdk/tests/
// subagent-dsh-sdk.spec.ts: the documented config surface (required absolute
// dshHome, route defaults, maxTokens bound, grace bounds), named instances, and
// duplicate provider names.

package subagentdshsdk_test

import (
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	subagentdshsdk "github.com/zeokeel/zeokeel/packages/subagent/subagent-dsh-sdk"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// TestConfigAcceptsTheDocumentedSurface proves the defaults and an explicit
// route.
func TestConfigAcceptsTheDocumentedSurface(t *testing.T) {
	home := t.TempDir()
	config, err := schemastery.Parse[subagentdshsdk.Config](subagentdshsdk.ConfigSchema, map[string]any{"dshHome": home})
	if err != nil {
		t.Fatal(err)
	}
	if config.ProviderName != "dsh-sdk" || config.Profile != "sdk" || config.Provider != "deepseek-official" ||
		config.Model != "deepseek-v4-flash" || config.MaxTokens != nil || len(config.Patches) != 0 ||
		config.ShutdownTimeoutMs != subagentdshsdk.DefaultShutdownTimeoutMs ||
		config.DisposeEofGraceMs != subagentdshsdk.DefaultDisposeEofGraceMs ||
		config.DisposeGraceMs != subagentdshsdk.DefaultDisposeGraceMs {
		t.Fatalf("defaults = %+v", config)
	}
	maxTokens := 4096
	config, err = schemastery.Parse[subagentdshsdk.Config](subagentdshsdk.ConfigSchema, map[string]any{
		"dshHome": home, "providerName": "nested", "profile": "review", "provider": "alpha", "model": "fast",
		"maxTokens": maxTokens, "patches": []any{"one.yaml"}, "env": map[string]any{"CANARY": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if config.ProviderName != "nested" || config.Profile != "review" || config.Provider != "alpha" ||
		config.Model != "fast" || config.MaxTokens == nil || *config.MaxTokens != maxTokens ||
		len(config.Patches) != 1 || config.Env["CANARY"] != "1" {
		t.Fatalf("explicit config = %+v", config)
	}
}

// TestConfigRequiresAnAbsoluteHomeAndPositiveTokens proves the schema
// refusals: the home is mandatory, maxTokens must be a positive integer, and
// patches must be a list.
func TestConfigRequiresAnAbsoluteHomeAndPositiveTokens(t *testing.T) {
	home := t.TempDir()
	cases := []map[string]any{
		{},
		{"dshHome": home, "maxTokens": 0},
		{"dshHome": home, "maxTokens": 1.5},
		{"dshHome": home, "patches": "not-a-list"},
	}
	for _, value := range cases {
		if _, err := schemastery.Parse[subagentdshsdk.Config](subagentdshsdk.ConfigSchema, value); err == nil {
			t.Fatalf("config %v must be rejected", value)
		}
	}
	// A relative home is refused at load, not by the schema.
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	mountHost(t, ctx)
	fiber, err := ctx.Plugin(&subagentdshsdk.Plugin{}, map[string]any{"dshHome": "relative/home"})
	if err == nil && fiber != nil && fiber.State() == cordis.Active {
		t.Fatal("a relative dshHome must fail the row")
	}
}

// TestNamedInstancesStayIsolated proves two rows register independent
// providers and disposing one leaves the other.
func TestNamedInstancesStayIsolated(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { ctx.DisposeAll() })
	mountHost(t, ctx)
	runtime, _ := cordis.Get(ctx, subagent.Key)
	home := t.TempDir()
	first, err := ctx.Plugin(&subagentdshsdk.Plugin{}, map[string]any{"dshHome": home, "providerName": "sdk-a"})
	if err != nil || first.State() != cordis.Active {
		t.Fatalf("first row: %v", err)
	}
	second, err := ctx.Plugin(&subagentdshsdk.Plugin{}, map[string]any{"dshHome": home, "providerName": "sdk-b"})
	if err != nil || second.State() != cordis.Active {
		t.Fatalf("second row: %v", err)
	}
	if _, ok := runtime.GetProvider("sdk-a"); !ok {
		t.Fatal("the first named instance must be registered")
	}
	if _, ok := runtime.GetProvider("sdk-b"); !ok {
		t.Fatal("the second named instance must be registered")
	}
	if err := first.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := runtime.GetProvider("sdk-a"); ok {
		t.Fatal("the disposed instance must leave")
	}
	if _, ok := runtime.GetProvider("sdk-b"); !ok {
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
	home := t.TempDir()
	first, err := ctx.Plugin(&subagentdshsdk.Plugin{}, map[string]any{"dshHome": home})
	if err != nil || first.State() != cordis.Active {
		t.Fatalf("first row: %v", err)
	}
	owner, _ := runtime.GetProvider("dsh-sdk")
	duplicate, err := ctx.Plugin(&subagentdshsdk.Plugin{}, map[string]any{"dshHome": home})
	if err == nil && duplicate != nil && duplicate.State() == cordis.Active {
		t.Fatal("a duplicate provider name must fail the row")
	}
	if err != nil && !strings.Contains(err.Error(), "already registered") {
		t.Fatalf("duplicate error = %v", err)
	}
	if current, ok := runtime.GetProvider("dsh-sdk"); !ok || current != owner {
		t.Fatal("the first instance must keep its registration")
	}
}
