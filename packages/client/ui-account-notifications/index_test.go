package uiaccountnotifications

import (
	"reflect"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/cosmokit"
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

func TestConfig(t *testing.T) {
	_, fiber := activate(t, map[string]any{})
	if got := effective(t, fiber); !reflect.DeepEqual(got, map[string]any{"notificationPollIntervalMs": 600000.0}) {
		t.Fatal(got)
	}
	rejects(t, map[string]any{"notificationPollIntervalMs": 0.0}, map[string]any{"notificationPollIntervalMs": 2147483648.0}, map[string]any{"notificationPollIntervalMs": 1.5})
}
