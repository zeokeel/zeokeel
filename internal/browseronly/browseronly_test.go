package browseronly

import (
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

func TestBrowserOnlyRowsMountAsNoOpPlugins(t *testing.T) {
	for _, name := range []string{"@deepseek-ai/dsh-client-ui-layout", "@deepseek-ai/dsh-cordis-client-runner", "@deepseek-ai/dsh-client-ui-slots"} {
		factory, ok := registry.Lookup(name)
		if !ok {
			t.Fatalf("%s not registered", name)
		}
		plugin := factory()
		if plugin.Name() != name {
			t.Fatalf("name %q", plugin.Name())
		}
		if err := plugin.Activate(cordis.Root(), map[string]any{"ignored": true}); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := registry.Lookup("@deepseek-ai/dsh-client-store"); ok {
		t.Fatal("dsh-client-store has no Host apply and must stay unregistered")
	}
}
