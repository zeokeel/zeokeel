// Port of DSH packages/experimental/timeline/tests/config.spec.ts: live
// settings, cadence validation, and language policy.

package timeline

import (
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// validateConfig runs the Loader-level validation DSH exposes as
// `Config['~standard'].validate`.
func validateConfig(t *testing.T, value any) (*PluginConfig, error) {
	t.Helper()
	return ParsePluginConfig(value)
}

func TestRejectsUnreachableAndEqualRoundedPeriods(t *testing.T) {
	for name, value := range map[string]any{
		"past the history window": map[string]any{"intervalMs": 86400000.0, "rollupFactors": []any{10.0}},
		"equal after rounding":    map[string]any{"intervalMs": 60000.0, "rollupFactors": []any{1 + numberEpsilon}},
	} {
		_, err := validateConfig(t, value)
		validation, ok := err.(*schemastery.ValidationError)
		if !ok {
			t.Fatalf("%s: err = %v", name, err)
		}
		if issuePaths := func() [][]any {
			_, paths := validation.FieldIssues()
			return paths
		}(); len(issuePaths) == 0 || len(issuePaths[0]) != 1 || issuePaths[0][0] != "rollupFactors" {
			t.Fatalf("%s: paths = %#v", name, issuePaths)
		}
	}
	if config, err := validateConfig(t, map[string]any{"intervalMs": 86400000.0, "rollupFactors": []any{7.0}}); err != nil || config == nil {
		t.Fatalf("weekly cadence: %v", err)
	}
	if _, err := validateConfig(t, map[string]any{"intervalMs": 1.0}); err == nil {
		t.Fatal("a one-millisecond interval was accepted")
	}
}

func TestFallsBackToEnglishForAnUnsupportedAppLocale(t *testing.T) {
	if got := appLanguage("it-IT"); got != "en" {
		t.Fatalf("appLanguage = %q", got)
	}
}

func TestReadsTheLiveAppLanguageAndUsesItForFixedText(t *testing.T) {
	config, err := validateConfig(t, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	language := "zh-CN"
	live := liveConfig(config, func() string { return language })
	if got := fixedText(live.Language(), live.UILanguage()).NoActivity; got != "无活动。" {
		t.Fatalf("no-activity text = %q", got)
	}
	language = "en"
	if got := fixedText(live.Language(), live.UILanguage()).NoActivity; got != "No activity." {
		t.Fatalf("no-activity text = %q", got)
	}
}

func TestEnablesSegmentedProgressByDefault(t *testing.T) {
	config, err := validateConfig(t, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if !liveConfig(config, nil).SegmentedProgress() {
		t.Fatal("segmented progress is off by default")
	}
	config, err = validateConfig(t, map[string]any{"segmentedProgress": false})
	if err != nil {
		t.Fatal(err)
	}
	if liveConfig(config, nil).SegmentedProgress() {
		t.Fatal("segmented progress was not disabled")
	}
}

func TestAcceptsPositiveWholeReminderCountsAndDefaultsTo24(t *testing.T) {
	config, err := validateConfig(t, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if got := liveConfig(config, nil).ReminderIterations(); got != 24 {
		t.Fatalf("default reminder iterations = %v", got)
	}
	for _, iterations := range []float64{1, 12, 48, 100, 9007199254740991} {
		config, err := validateConfig(t, map[string]any{"reminderIterations": iterations})
		if err != nil {
			t.Fatalf("%v: %v", iterations, err)
		}
		if got := liveConfig(config, nil).ReminderIterations(); got != iterations {
			t.Fatalf("reminder iterations = %v, want %v", got, iterations)
		}
	}
	for _, iterations := range []any{0.0, -1.0, 1.5, 9007199254740992.0} {
		if _, err := validateConfig(t, map[string]any{"reminderIterations": iterations}); err == nil {
			t.Fatalf("reminder iterations %v was accepted", iterations)
		}
	}
}

func TestDefaultsTodoOffAndBoundsEveryEditablePrompt(t *testing.T) {
	config, err := validateConfig(t, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if liveConfig(config, nil).AllowTodo() {
		t.Fatal("Todo is allowed by default")
	}
	prompt := strings.Repeat("x", PromptLimit)
	config, err = validateConfig(t, map[string]any{"summaryPrompt": prompt, "levelPrompts": []any{prompt}})
	if err != nil {
		t.Fatal(err)
	}
	if got := len(liveConfig(config, nil).SummaryPrompt()); got != PromptLimit {
		t.Fatalf("summary prompt length = %d", got)
	}
	if _, err := validateConfig(t, map[string]any{"summaryPrompt": prompt + "x"}); err == nil {
		t.Fatal("an oversized summary prompt was accepted")
	}
	if _, err := validateConfig(t, map[string]any{"levelPrompts": []any{prompt + "x"}}); err == nil {
		t.Fatal("an oversized level prompt was accepted")
	}
	config, err = validateConfig(t, map[string]any{"taskPrompt": prompt})
	if err != nil {
		t.Fatal(err)
	}
	if got := len(liveConfig(config, nil).TaskPrompt()); got != PromptLimit {
		t.Fatalf("task prompt length = %d", got)
	}
	config, err = validateConfig(t, map[string]any{"taskPrompt": ""})
	if err != nil {
		t.Fatal(err)
	}
	if got := liveConfig(config, nil).TaskPrompt(); got != "" {
		t.Fatalf("empty task prompt = %q", got)
	}
	if _, err := validateConfig(t, map[string]any{"taskPrompt": prompt + "x"}); err == nil {
		t.Fatal("an oversized task prompt was accepted")
	}
}

func TestRejectsSubMinuteIntervalsAndUnsupportedLanguages(t *testing.T) {
	config, err := validateConfig(t, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	live := liveConfig(config, sysLocaleForTest("en-US"))
	if live.IntervalMs() != 900000 || !reflect.DeepEqual(live.RollupFactors(), []float64{4, 4}) ||
		live.Language() != "ui" || live.ProgressDecimals() != 2 {
		t.Fatalf("defaults = %v %v %q %v", live.IntervalMs(), live.RollupFactors(), live.Language(), live.ProgressDecimals())
	}
	for _, interval := range []float64{59999, 0} {
		if _, err := validateConfig(t, map[string]any{"intervalMs": interval}); err == nil {
			t.Fatalf("interval %v was accepted", interval)
		}
	}
	config, err = validateConfig(t, map[string]any{"rollupFactors": []any{2.5}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(liveConfig(config, nil).RollupFactors(), []float64{2.5}) {
		t.Fatalf("rollup factors = %v", liveConfig(config, nil).RollupFactors())
	}
	for _, factors := range [][]any{{1.0}, {0.5}} {
		if _, err := validateConfig(t, map[string]any{"rollupFactors": factors}); err == nil {
			t.Fatalf("rollup factors %v were accepted", factors)
		}
	}
	if _, err := validateConfig(t, map[string]any{"language": "xx"}); err == nil {
		t.Fatal("an unsupported language was accepted")
	}
	for _, language := range OutputLanguages {
		config, err := validateConfig(t, map[string]any{"language": language})
		if err != nil {
			t.Fatal(err)
		}
		if got := liveConfig(config, nil).Language(); got != language {
			t.Fatalf("language = %q, want %q", got, language)
		}
		if got := liveConfig(config, sysLocaleForTest(language)).UILanguage(); got != language {
			t.Fatalf("ui language = %q, want %q", got, language)
		}
	}
	config, err = validateConfig(t, map[string]any{"language": "zh-CN"})
	if err != nil || liveConfig(config, nil).Language() != "zh-CN" {
		t.Fatalf("zh-CN language: %v", err)
	}
	for _, precision := range []float64{0, 1, 2, 3} {
		config, err := validateConfig(t, map[string]any{"progressDecimals": precision})
		if err != nil {
			t.Fatal(err)
		}
		if got := liveConfig(config, nil).ProgressDecimals(); got != precision {
			t.Fatalf("precision = %v, want %v", got, precision)
		}
	}
	if _, err := validateConfig(t, map[string]any{"progressDecimals": 4.0}); err == nil {
		t.Fatal("four decimals were accepted")
	}
}

// sysLocaleForTest is a locale reader.
func sysLocaleForTest(locale string) func() string { return func() string { return locale } }

// Compile-time guard: numberEpsilon stays the IEEE-754 epsilon DSH uses.
var _ = math.Nextafter(1, 2) == 1+numberEpsilon
