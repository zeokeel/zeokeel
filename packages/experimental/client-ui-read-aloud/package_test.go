// Go-only: the Host row mounts as DSH's empty `apply`.

package clientuireadaloud

import (
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

func TestTheHostRowMountsAsAnActiveNoOp(t *testing.T) {
	factory, ok := registry.Lookup(PackageName)
	if !ok {
		t.Fatalf("%s is not registered", PackageName)
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	fiber, err := root.Plugin(factory(), nil)
	if err != nil || fiber.State() != cordis.Active {
		t.Fatalf("err %v", err)
	}
}
