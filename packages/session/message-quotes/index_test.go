// Port of DSH packages/session/message-quotes/tests/host-entry.client.spec.ts.

package messagequotes

import (
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

func TestHostEntryLoadsWithoutServicesOrHooks(t *testing.T) {
	factory, ok := registry.Lookup(PackageName)
	if !ok {
		t.Fatal("row not registered")
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(factory(), nil); err != nil {
		t.Fatal(err)
	}
	if n := root.Events().WaterfallListenerCount(); n != 0 {
		t.Fatalf("hooks registered: %d", n)
	}
}
