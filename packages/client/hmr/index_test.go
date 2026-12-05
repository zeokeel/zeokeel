// Go-only: the Loader row activates over a real `clientModules` registry,
// validates its Config, and provides `pluginEvents` (the bundle watch of
// DSH tests/node-half.host.spec.ts is not ported; see PARITY.md).

package hmr

import (
	"context"
	"testing"
	"testing/fstest"

	cordis "github.com/zeokeel/zeokeel-kernel"

	modules "github.com/zeokeel/zeokeel/packages/client/modules"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
)

func TestPluginMountsOverClientModules(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(registry.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(&Plugin{}, map[string]any{"pollIntervalMs": 0})
	if err == nil && fiber.State() == cordis.Active {
		t.Fatal("pollIntervalMs 0 must fail validation")
	}
	clientModules, err := modules.New(root, modules.Options{
		Entries: func() ([]modules.LoaderEntry, error) { return nil, nil },
		FS:      fstest.MapFS{},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(clientModules.Dispose)
	if _, err := root.Provide(modules.Key, clientModules); err != nil {
		t.Fatal(err)
	}
	fiber, err = root.Plugin(&Plugin{}, nil)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	service, ok := root.Get(PluginEventsKey)
	if !ok {
		t.Fatal("pluginEvents is not provided")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err = service.Follow(ctx, nil, func(frame PluginsEventFrame) error {
		if frame.Type != FrameBaseline {
			t.Fatalf("first frame %+v", frame)
		}
		cancel()
		return context.Canceled
	})
	if err != context.Canceled {
		t.Fatal(err)
	}
}
