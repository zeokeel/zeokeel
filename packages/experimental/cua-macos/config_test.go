// Ports of the configuration cases of DSH
// packages/experimental/cua-macos/tests/permission-guide.spec.ts and
// tests/provider-lifecycle.spec.ts.

package cuamacos

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/experimental/cua"
)

func mustConfig(t *testing.T, value map[string]any) Config {
	t.Helper()
	config, err := ParseConfig(value)
	if err != nil {
		t.Fatalf("%v: %v", value, err)
	}
	return config
}

func TestKeepsTheGuideIntervalInMacOSConfigurationAndRejectsInvalidBounds(t *testing.T) {
	shared, err := cua.ParseCuaConfig(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(shared); strings.Contains(string(raw), "permissionPollIntervalMs") {
		t.Fatal("the shared configuration owns the guide interval")
	}
	if got := mustConfig(t, map[string]any{}).PermissionPollIntervalMs; got != 1000 {
		t.Fatal(got)
	}
	if got := mustConfig(t, map[string]any{"permissionPollIntervalMs": 250.0}).PermissionPollIntervalMs; got != 250 {
		t.Fatal(got)
	}
	for _, value := range []float64{99, 100.5, math.Pow(2, 31)} {
		if _, err := ParseConfig(map[string]any{"permissionPollIntervalMs": value}); err == nil {
			t.Fatalf("%v was accepted", value)
		}
	}
}

func TestKeepsTheActivityLookbackMacOSOwnedAndValidatesIntegerMilliseconds(t *testing.T) {
	if got := mustConfig(t, map[string]any{}).RecentActivityWindowMs; got != 60000.0 {
		t.Fatal(got)
	}
	if got := mustConfig(t, map[string]any{"recentActivityWindowMs": 1001.0}).RecentActivityWindowMs; got != 1001.0 {
		t.Fatal(got)
	}
	shared, _ := cua.ParseCuaConfig(map[string]any{})
	if raw, _ := json.Marshal(shared); strings.Contains(string(raw), "recentActivityWindowMs") {
		t.Fatal("the shared configuration owns the activity lookback")
	}
	for _, value := range []float64{0, -1, 0.5, math.Pow(2, 31)} {
		if _, err := ParseConfig(map[string]any{"recentActivityWindowMs": value}); err == nil {
			t.Fatalf("%v was accepted", value)
		}
	}
	off := mustConfig(t, map[string]any{"recentActivityWindowMs": "off"})
	if off.ActivityEnabled() || off.RecentActivityWindowMs != "off" {
		t.Fatal(off.RecentActivityWindowMs)
	}
}

func TestDefaultsToAdHocSigningAndRequiresAKeychainPathForCertificateSigning(t *testing.T) {
	defaults := mustConfig(t, map[string]any{})
	if !defaults.SourceSigning.AdHoc || !defaults.RequireSystemInputApproval {
		t.Fatalf("defaults = %+v", defaults)
	}
	if !mustConfig(t, map[string]any{"sourceSigning": "ad-hoc"}).SourceSigning.AdHoc {
		t.Fatal("explicit ad-hoc")
	}
	for _, identity := range []string{"Apple Development: Example", "ABC123"} {
		signing := mustConfig(t, map[string]any{"sourceSigning": map[string]any{"identity": identity, "keychain": "/keychains/custom.keychain-db"}}).SourceSigning
		if signing != (SourceSigning{Identity: identity, Keychain: "/keychains/custom.keychain-db"}) {
			t.Fatal(signing)
		}
		if raw, _ := json.Marshal(signing); string(raw) != `{"identity":"`+identity+`","keychain":"/keychains/custom.keychain-db"}` {
			t.Fatal(string(raw))
		}
	}
	invalid := []any{"local-identity", "developer-id", map[string]any{}, map[string]any{"identity": "Example"}, map[string]any{"identity": ""},
		map[string]any{"identity": " "}, map[string]any{"identity": "Example", "keychain": "relative"}}
	for _, identity := range []string{"-", "--help", "-Example", " Example"} {
		invalid = append(invalid, map[string]any{"identity": identity, "keychain": "/keychains/custom.keychain-db"})
	}
	for _, signing := range invalid {
		if _, err := ParseConfig(map[string]any{"sourceSigning": signing}); err == nil {
			t.Fatalf("%v was accepted", signing)
		}
	}
}

func TestProjectsSharedControlsAndMacOSSigningWithoutAddingSigningToTheSharedSchema(t *testing.T) {
	projection, err := appboot.CreateConfigProjector()(ConfigSchema, "cua-macos")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(projection.Schema)
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		AnyOf []struct {
			Properties map[string]any `json:"properties"`
		} `json:"anyOf"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil || len(schema.AnyOf) == 0 {
		t.Fatalf("projection %s: %v", raw, err)
	}
	for _, field := range []string{"sourceSigning", "permissionPollIntervalMs", "agentPreset", "helperPath"} {
		if _, ok := schema.AnyOf[0].Properties[field]; !ok {
			t.Fatalf("%s is not projected", field)
		}
	}
	shared, _ := cua.ParseCuaConfig(map[string]any{})
	if shared.MaxElements != 2000 || shared.MaxDepth != 25 {
		t.Fatal(shared.MaxElements, shared.MaxDepth)
	}
	defaults := mustConfig(t, map[string]any{})
	if defaults.MaxElements != 5000 || defaults.MaxDepth != 50 {
		t.Fatal(defaults.MaxElements, defaults.MaxDepth)
	}
	limits := mustConfig(t, map[string]any{"maxElements": 100000.0, "maxDepth": 512.0})
	if limits.MaxElements != 100000 || limits.MaxDepth != 512 {
		t.Fatal(limits.MaxElements, limits.MaxDepth)
	}
	for _, value := range []map[string]any{{"maxElements": 100001.0}, {"maxDepth": 513.0}} {
		if _, err := ParseConfig(value); err == nil {
			t.Fatalf("%v was accepted", value)
		}
	}
	if raw, _ := json.Marshal(shared); strings.Contains(string(raw), "sourceSigning") {
		t.Fatal("the shared configuration owns sourceSigning")
	}
	for _, field := range cua.CuaConfigFields() {
		if field.Key == "sourceSigning" {
			t.Fatal("the shared schema declares sourceSigning")
		}
	}
	projected := mustConfig(t, map[string]any{"sourceSigning": "ad-hoc", "timeoutMs": 1234.0})
	if projected.AgentPreset.Name != "ptc" || !projected.SourceSigning.AdHoc || projected.PermissionPollIntervalMs != 1000 || projected.TimeoutMs != 1234 {
		t.Fatalf("%+v", projected)
	}
}

func TestDefaultsTheExplicitClickHoldLimitToFiveSecondsAndAcceptsAConfiguredZeroOrLargerLimit(t *testing.T) {
	if got := mustConfig(t, map[string]any{}).MaxClickHoldMs; got != 5000 {
		t.Fatal(got)
	}
	for _, value := range []float64{0, 7000} {
		if got := mustConfig(t, map[string]any{"maxClickHoldMs": value}).MaxClickHoldMs; got != value {
			t.Fatal(got)
		}
	}
	for _, value := range []float64{-1, 0.5, math.Pow(2, 31)} {
		if _, err := ParseConfig(map[string]any{"maxClickHoldMs": value}); err == nil {
			t.Fatalf("%v was accepted", value)
		}
	}
}

// checkGuideParameters is DSH PermissionGuideParameters.parse.
func checkGuideParameters(t *testing.T, guide map[string]any) {
	t.Helper()
	for _, key := range []string{"settingsMessage", "instruction", "backLabel", "finderLabel", "unavailableMessage"} {
		if text, ok := guide[key].(string); !ok || text == "" {
			t.Fatalf("%s = %#v", key, guide[key])
		}
	}
	interval, ok := guide["pollIntervalMs"].(float64)
	if !ok || interval != math.Trunc(interval) || interval < 100 || interval > math.Pow(2, 31)-1 {
		t.Fatalf("pollIntervalMs = %#v", guide["pollIntervalMs"])
	}
}

func TestPreparesBothPermissionsInEveryLanguageWithoutSendingSettingsOnlyCallersGuideFields(t *testing.T) {
	for _, locale := range []string{"en", "zh", "ja", "es", "fr", "de", "ru", "pt"} {
		t.Run(locale, func(t *testing.T) {
			parameters := CreatePermissionParameters(250)
			for _, permission := range []cua.CuaSystemPermission{"accessibility", "screenRecording"} {
				guide := parameters("requestPermission", permission, locale)
				checkGuideParameters(t, guide)
				if guide["pollIntervalMs"] != 250.0 {
					t.Fatal(guide["pollIntervalMs"])
				}
				instruction := guide["instruction"].(string)
				if !strings.Contains(instruction, "{application}") || strings.Contains(instruction, "{permission}") {
					t.Fatal(instruction)
				}
				settings := parameters("openPermissionSettings", permission, locale)
				if !reflect.DeepEqual(settings, map[string]any{"permission": string(permission), "settingsMessage": guide["settingsMessage"]}) {
					t.Fatal(settings)
				}
			}
		})
	}
}

func TestMatchesLanguageVariantsAndFallsBackToEnglishForUnsupportedLanguages(t *testing.T) {
	parameters := CreatePermissionParameters(2000)
	if got := parameters("requestPermission", "accessibility", "ZH-CN"); !reflect.DeepEqual(got, map[string]any{
		"permission": "accessibility", "pollIntervalMs": 2000.0,
		"instruction": "将 {application} 拖入上方列表以允许辅助功能", "backLabel": "返回", "finderLabel": "在 Finder 中显示",
		"unavailableMessage": "找不到此应用。请重新启用“自动电脑操作”插件后重试",
		"settingsMessage":    "请手动打开系统设置 > 隐私与安全性 > 辅助功能",
	}) {
		t.Fatal(got)
	}
	if !reflect.DeepEqual(parameters("requestPermission", "screenRecording", "it"), parameters("requestPermission", "screenRecording", "en")) {
		t.Fatal("unsupported language did not fall back to English")
	}
	english := parameters("requestPermission", "accessibility", "en")
	english["pollIntervalMs"] = 0.0
	if guideParametersValid(english) {
		t.Fatal("a zero interval was accepted")
	}
	if guideParametersValid(map[string]any{"settingsMessage": ""}) {
		t.Fatal("an empty settings message was accepted")
	}
}

// guideParametersValid reports whether DSH's parameter schemas accept guide.
func guideParametersValid(guide map[string]any) bool {
	for _, key := range []string{"settingsMessage", "instruction", "backLabel", "finderLabel", "unavailableMessage"} {
		if text, ok := guide[key].(string); !ok || text == "" {
			return false
		}
	}
	interval, ok := guide["pollIntervalMs"].(float64)
	return ok && interval == math.Trunc(interval) && interval >= 100 && interval <= math.Pow(2, 31)-1
}
