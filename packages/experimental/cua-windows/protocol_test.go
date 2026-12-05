// Port of DSH packages/experimental/cua-windows/tests/protocol.spec.ts (the
// Host configuration case and the shared result schemas; the C# generator
// check is recorded in PARITY.md), plus the Go-only configuration and
// guidance checks of this package.

package cuawindows

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/experimental/cua"
)

func TestPreservesWindowsPhysicalCaptureUnitsAndObservedForegroundChanges(t *testing.T) {
	image := map[string]any{"mimeType": "image/png", "data": "AAAA", "pixelWidth": 1200, "pixelHeight": 800, "windowId": "1",
		"bounds": map[string]any{"x": -1200, "y": 0, "width": 1200, "height": 800}, "coordinateSpace": "window-pixels"}
	raw, _ := json.Marshal(image)
	parsed, err := cua.ParseZodJSON(cua.NativeScreenshotResult, raw)
	if err != nil {
		t.Fatal(err)
	}
	var screenshot struct {
		CoordinateSpace string `json:"coordinateSpace"`
	}
	if err := json.Unmarshal(parsed, &screenshot); err != nil || screenshot.CoordinateSpace != "window-pixels" {
		t.Fatalf("coordinate space: %s %v", parsed, err)
	}
	image["coordinateSpace"] = "screen-pixels"
	raw, _ = json.Marshal(image)
	if _, err := cua.ParseZodJSON(cua.NativeScreenshotResult, raw); err == nil {
		t.Fatal("screen-pixels was admitted")
	}
	action, err := cua.ParseZodJSON(cua.ActionResult, []byte(`{"dispatched":true,"verified":false,"foregroundChanged":true}`))
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	_ = json.Unmarshal(action, &got)
	_ = json.Unmarshal([]byte(`{"dispatched":true,"foregroundChanged":true}`), &want)
	if !jsonEqual(got, want) {
		t.Fatalf("action result: %s", action)
	}
}

func jsonEqual(a, b any) bool {
	left, _ := json.Marshal(a)
	right, _ := json.Marshal(b)
	return string(left) == string(right)
}

func TestResolvesWindowsInputDefaultsWithoutACompilerPathSetting(t *testing.T) {
	resolved, err := ParseConfig(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := ConfigSchema.Parse(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if object, ok := raw.(map[string]any); !ok {
		t.Fatalf("resolved = %#v", raw)
	} else if _, ok := object["dotnetPath"]; ok {
		t.Fatal("the configuration has a compiler path setting")
	}
	if resolved.PollIntervalMs != 25 || resolved.TextEventIntervalMs != 0 {
		t.Fatalf("defaults = %v/%v", resolved.PollIntervalMs, resolved.TextEventIntervalMs)
	}
	if _, err := ParseConfig(map[string]any{"pollIntervalMs": 0.0}); err == nil {
		t.Fatal("pollIntervalMs 0 was accepted")
	}
	if resolved.MaxDiffNotifications != nil {
		t.Fatalf("maxDiffNotifications = %v", *resolved.MaxDiffNotifications)
	}
	if one, err := ParseConfig(map[string]any{"maxDiffNotifications": 1.0}); err != nil || one.MaxDiffNotifications == nil || *one.MaxDiffNotifications != 1 {
		t.Fatalf("maxDiffNotifications 1 = %v", err)
	}
	for _, invalid := range []float64{0, -1, 1.5, 1 << 31} {
		if _, err := ParseConfig(map[string]any{"maxDiffNotifications": invalid}); err == nil {
			t.Fatalf("maxDiffNotifications %v was accepted", invalid)
		}
	}
	if _, err := ParseConfig(map[string]any{"maxResponseBytes": float64(1 << 31)}); err == nil {
		t.Fatal("maxResponseBytes 2^31 was accepted")
	}
}

// Go-only: the Windows defaults DSH declares on top of the shared fields.
func TestConfigDefaultsMatchDSH(t *testing.T) {
	config, err := ParseConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	if config.TimeoutMs != 60000 || config.ConnectTimeoutMs != 600000 || config.ScreenshotTimeoutMs != 60000 ||
		config.AxTimeoutMs != 60000 || config.PasteReadTimeoutMs != 60000 || config.GraceMs != 60000 {
		t.Fatalf("timeouts = %#v", config.CuaConfig)
	}
	if config.WindowsPowerShellPath != "powershell.exe" {
		t.Fatalf("powershell = %q", config.WindowsPowerShellPath)
	}
	for name, value := range map[string]map[string]any{
		"empty shell": {"windowsPowerShellPath": ""},
		"short grace": {"graceMs": 0.0},
	} {
		if _, err := ParseConfig(value); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
}

// Go-only: the platform guidance replaces the shared CuaAppInfo note and
// method details exactly as DSH's regular expressions do.
func TestGuidanceCarriesTheWindowsText(t *testing.T) {
	for _, part := range []string{
		"Windows: accessibility tree operations are available only at window level.",
		"Windows application IDs are opaque selectors.",
		"Windows records have identity: null.",
		`await win.performAction(id, "Value.SetValue", "hello")`,
		"Windows aggregates applications from eligible visible top-level windows",
		"Key and mouse holds use desktop input.",
	} {
		if !strings.Contains(GUIDANCE, part) {
			t.Fatalf("guidance is missing %q", part)
		}
	}
}
