package uichat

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
	base := map[string]any{"performanceUsage": "detailed", "linkOpening": "sidebar", "collapseTiming": "completion", "foldedReplies": "all"}
	got := effective(t, fiber)
	delete(got, "transcriptView")
	if !reflect.DeepEqual(got, base) {
		t.Fatal(got)
	}
	for _, mode := range []string{"normal", "expanded", "compact", "standard", "detailed", "verbose"} {
		if err := fiber.Update(map[string]any{"transcriptView": mode}); err != nil {
			t.Fatal(err)
		}
		if got := effective(t, fiber)["transcriptView"]; got != mode {
			t.Fatalf("%s → %v", mode, got)
		}
	}
	for _, mode := range []any{"dense", "", 42.0, false, map[string]any{}} {
		if err := fiber.Update(map[string]any{"transcriptView": mode}); err != nil {
			t.Fatal(err)
		}
		if got := effective(t, fiber)["transcriptView"]; got != nil {
			t.Fatalf("%v → %v", mode, got)
		}
	}
	if err := fiber.Update(map[string]any{"performanceUsage": "compact", "linkOpening": "new-tab", "collapseTiming": "next-input", "foldedReplies": "final"}); err != nil {
		t.Fatal(err)
	}
	got = effective(t, fiber)
	if got["performanceUsage"] != "compact" || got["linkOpening"] != "new-tab" || got["collapseTiming"] != "next-input" || got["foldedReplies"] != "final" {
		t.Fatal(got)
	}
	rejects(t, map[string]any{"performanceUsage": "hidden"}, map[string]any{"linkOpening": "popup"},
		map[string]any{"collapseTiming": "never"}, map[string]any{"foldedReplies": "none"})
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
