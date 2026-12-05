// Go-only: the Host row mounts as DSH's empty `apply`.

package clientuivoiceinput

import (
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/third_party/loader"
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
	// DSH's `apply()` names no dependency and reads no config.
	var plugin cordis.Plugin = Plugin{}
	if inject, ok := plugin.(interface{ Inject() []string }); ok {
		t.Fatalf("inject %v", inject.Inject())
	}
	if schema, ok := plugin.(interface{ ConfigSchema() cordis.ConfigSchema }); ok {
		t.Fatalf("config schema %v", schema.ConfigSchema())
	}
	_ = fiber
}

// The Loader row resolves by the published package name, as the voice-input
// bundle's `ui-voice-input` row does.
func TestTheLoaderRowResolvesByPackageName(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	l, _, err := loader.Start(root, loader.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Create(loader.EntryOptions{"id": "ui-voice-input", "name": PackageName}, "", -1); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	entry, ok := l.Store("ui-voice-input")
	if !ok || !entry.Active() {
		t.Fatalf("row did not activate: %v", entry.ActivationError())
	}
}
