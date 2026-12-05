package uiconversation

import (
	"reflect"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/cosmokit"

	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
)

func activate(t *testing.T, config map[string]any) (cordis.Context, *cordis.Fiber) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	fiber, err := root.Plugin(&Plugin{}, config)
	if err != nil {
		t.Fatal(err)
	}
	return root, fiber
}

func plain(v any) any {
	switch x := v.(type) {
	case *cosmokit.Volatile:
		return plain(x.Get())
	case map[string]any:
		out := map[string]any{}
		for k, item := range x {
			out[k] = plain(item)
		}
		return out
	}
	return v
}

func effective(t *testing.T, fiber *cordis.Fiber) map[string]any {
	t.Helper()
	m, _ := plain(fiber.Config()).(map[string]any)
	return m
}

func rejects(t *testing.T, configs ...map[string]any) {
	t.Helper()
	for _, c := range configs {
		if _, err := Config.Validate(c); err == nil {
			t.Fatalf("%v accepted", c)
		}
	}
}

// Port of tests/config.host.spec.ts.
func TestConfig(t *testing.T) {
	_, fiber := activate(t, map[string]any{})
	if got := effective(t, fiber); !reflect.DeepEqual(got, map[string]any{"busyEnter": DefaultBusyEnterBehavior, "maxConcurrentFileUploads": 2.0}) {
		t.Fatal(got)
	}
	if err := fiber.Update(map[string]any{"busyEnter": "steer"}); err != nil {
		t.Fatal(err)
	}
	if got := effective(t, fiber); !reflect.DeepEqual(got, map[string]any{"busyEnter": "steer", "maxConcurrentFileUploads": 2.0}) {
		t.Fatal(got)
	}
	rejects(t, map[string]any{"busyEnter": "invalid"}, map[string]any{"maxConcurrentFileUploads": 0.0})
}

// Port of `keeps its own instance off the generated Settings pages`
// (DSH omitsGeneratedPage) against the real `settings` service.
func TestKeepsOffGeneratedSettingsPages(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	forms := dshsettings.New(root)
	if _, err := root.Provide(dshsettings.Key, forms); err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(&Plugin{}, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	presentation, ok := forms.PresentationOf(fiber)
	if !ok || presentation.Auto == nil || *presentation.Auto {
		t.Fatalf("presentation %+v %v", presentation, ok)
	}
	_ = fiber.Dispose()
	root.WhenIdle()
	if _, ok := forms.PresentationOf(fiber); ok {
		t.Fatal("presentation not withdrawn")
	}
}
