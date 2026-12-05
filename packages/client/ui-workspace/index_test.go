package uiworkspace

import (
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

// Port of tests/config.host.spec.ts.
func TestConfig(t *testing.T) {
	for in, want := range map[float64]float64{-2: 10, 3: 3, 0: 0} {
		config := map[string]any{}
		if in >= 0 {
			config["recentViewLimit"] = in
		}
		_, fiber := activate(t, config)
		if got := effective(t, fiber)["recentViewLimit"]; got != want {
			t.Fatalf("%v → %v", in, got)
		}
	}
	rejects(t, map[string]any{"recentViewLimit": -1.0}, map[string]any{"recentViewLimit": 1.5})
	_, fiber := activate(t, map[string]any{"recentViewLimit": 4.0})
	if v, ok := fiber.Config().(map[string]any)["recentViewLimit"].(*cosmokit.Volatile); !ok || v.Get() != 4.0 {
		t.Fatal("expected a volatile 4")
	}
}
