package uisidebardocumentpreview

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

// Port of tests/config.host.spec.ts.
func TestConfig(t *testing.T) {
	office := map[string]any{"maxCachedEntries": 8.0, "maxCachedBytes": 67108864.0, "maxPending": 8.0, "maxReaders": 32.0}
	excel := map[string]any{"maxBytes": 16777216.0, "maxCells": 250000.0, "timeoutMs": 15000.0}
	_, fiber := activate(t, map[string]any{})
	if got := effective(t, fiber); !reflect.DeepEqual(got, map[string]any{"office": office, "excel": excel}) {
		t.Fatal(got)
	}
	_, fiber = activate(t, map[string]any{"office": map[string]any{"maxCachedEntries": 2.0}})
	office["maxCachedEntries"] = 2.0
	if got := effective(t, fiber)["office"]; !reflect.DeepEqual(got, office) {
		t.Fatal(got)
	}
	for _, key := range []string{"maxCachedEntries", "maxCachedBytes", "maxPending", "maxReaders"} {
		rejects(t, map[string]any{"office": map[string]any{key: 0.0}})
	}
	for _, key := range []string{"maxBytes", "maxCells", "timeoutMs"} {
		rejects(t, map[string]any{"excel": map[string]any{key: 0.0}})
	}
	rejects(t, map[string]any{"excel": map[string]any{"timeoutMs": 2147483648.0}})
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
}
