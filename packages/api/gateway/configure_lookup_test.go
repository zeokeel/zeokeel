// Unit tests (Go-only) for ConfigureLookup: DSH
// `ctx.typert.lookups.configure` over the real typert registry — the owning
// package keeps its provider, only the resolver is layered, and the layer is
// an effect of the configuring context.

package gateway

import (
	"context"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/typert/registry"
)

// lookupFixture composes one kernel root with the typert registry. The
// `agent` lookup is declared by this package's fixture (gateway_test.go).
func lookupFixture(t *testing.T) (cordis.Context, *registry.TypertRegistry) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(registry.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	return root, registry.Of(root)
}

// registerAgentLookup registers the fixture provider of `agent`.
func registerAgentLookup(t *testing.T, ctx cordis.Context, prefix string) {
	t.Helper()
	if _, err := RegisterLookup(ctx, LookupProvider{
		Key: "agent", Resource: "agent",
		Resolve: func(_ context.Context, identity any) (any, error) {
			id, ok := identity.(string)
			if !ok {
				return nil, nil
			}
			return prefix + id, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
}

// resolveAgent resolves one identity through the live provider of `agent`.
func resolveAgent(t *testing.T, typert *registry.TypertRegistry, identity string) string {
	t.Helper()
	provider, ok := typert.Lookups().Get("agent")
	if !ok {
		t.Fatal("the agent lookup has no provider")
	}
	value, err := provider.Resolve(context.Background(), identity)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	text, ok := value.(string)
	if !ok {
		t.Fatalf("resolved %T, want string", value)
	}
	return text
}

// TestConfigureLookupOverridesOnlyTheResolver asserts the provider (and its
// wire declaration) survives while Resolve is replaced, and that the disposer
// restores the registered resolver.
func TestConfigureLookupOverridesOnlyTheResolver(t *testing.T) {
	root, typert := lookupFixture(t)
	registerAgentLookup(t, root, "registered:")
	if got := resolveAgent(t, typert, "a"); got != "registered:a" {
		t.Fatalf("got %q", got)
	}
	dispose, err := ConfigureLookup(root, "agent", func(_ context.Context, identity any) (any, error) {
		id, _ := identity.(string)
		return "configured:" + id, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	provider, ok := typert.Lookups().Get("agent")
	if !ok || provider.Resource != "agent" || provider.Parameter != "agent" || provider.Wire != "agentId" {
		t.Fatalf("the provider declaration changed: %+v %v", provider, ok)
	}
	if got := resolveAgent(t, typert, "a"); got != "configured:a" {
		t.Fatalf("got %q", got)
	}
	dispose()
	if got := resolveAgent(t, typert, "a"); got != "registered:a" {
		t.Fatalf("after dispose: %q", got)
	}
}

// TestConfigureLookupRejectsASecondResolver asserts the one-resolver rule and
// that a withdrawn resolver frees the slot.
func TestConfigureLookupRejectsASecondResolver(t *testing.T) {
	root, typert := lookupFixture(t)
	registerAgentLookup(t, root, "registered:")
	dispose, err := ConfigureLookup(root, "agent", func(_ context.Context, identity any) (any, error) {
		id, _ := identity.(string)
		return "first:" + id, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ConfigureLookup(root, "agent", func(_ context.Context, identity any) (any, error) {
		return "second", nil
	}); err == nil || err.Error() != `typert: lookup "agent" resolver is already configured` {
		t.Fatalf("got %v", err)
	}
	if got := resolveAgent(t, typert, "a"); got != "first:a" {
		t.Fatalf("got %q", got)
	}
	dispose()
	if _, err := ConfigureLookup(root, "agent", func(_ context.Context, identity any) (any, error) {
		id, _ := identity.(string)
		return "second:" + id, nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := resolveAgent(t, typert, "a"); got != "second:a" {
		t.Fatalf("got %q", got)
	}
}

// TestConfigureLookupIsWithdrawnOnContextUnload asserts the resolver is an
// effect of the configuring context: unloading it leaves the provider.
func TestConfigureLookupIsWithdrawnOnContextUnload(t *testing.T) {
	root, typert := lookupFixture(t)
	registerAgentLookup(t, root, "registered:")
	fiber, err := root.Plugin(funcPlugin{"lookup-configurer", func(ctx cordis.Context) error {
		_, err := ConfigureLookup(ctx, "agent", func(_ context.Context, identity any) (any, error) {
			id, _ := identity.(string)
			return "configured:" + id, nil
		})
		return err
	}}, nil)
	if err != nil || fiber.State() != cordis.Active {
		t.Fatal(err, fiber.Error())
	}
	if got := resolveAgent(t, typert, "a"); got != "configured:a" {
		t.Fatalf("got %q", got)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if got := resolveAgent(t, typert, "a"); got != "registered:a" {
		t.Fatalf("after unload: %q", got)
	}
}

// TestConfigureLookupRejectsAnUndeclaredKey asserts the declaration check that
// RegisterLookup also applies.
func TestConfigureLookupRejectsAnUndeclaredKey(t *testing.T) {
	root, _ := lookupFixture(t)
	_, err := ConfigureLookup(root, "nobody", func(_ context.Context, identity any) (any, error) {
		return identity, nil
	})
	if err == nil || !strings.Contains(err.Error(), `typert: lookup "nobody" is not declared`) {
		t.Fatalf("got %v", err)
	}
}
