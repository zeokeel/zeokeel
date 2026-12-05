// Port of DSH packages/session/session-log-deepseek/tests/config.spec.ts.

package sessionlogdeepseek

import (
	"testing"

	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

func parseConfig(t *testing.T, value map[string]any) (SessionLogDeepSeekConfig, error) {
	t.Helper()
	var config SessionLogDeepSeekConfig
	validated, err := Config.Validate(value)
	if err != nil {
		return config, err
	}
	return config, schemastery.Decode(validated, &config)
}

func TestUploadDefaultsOnAndHonorsExplicitOverrides(t *testing.T) {
	// The Go schema has no environment-dependent default (DSH checks VITEST /
	// DSH_SNAPSHOT lanes); every lane reduces to these three cases.
	for _, tc := range []struct {
		value map[string]any
		want  bool
	}{{map[string]any{}, true}, {map[string]any{"enabled": true}, true}, {map[string]any{"enabled": false}, false}} {
		config, err := parseConfig(t, tc.value)
		if err != nil {
			t.Fatal(err)
		}
		if config.Enabled == nil || config.Enabled.Get() != tc.want || config.enabled() != tc.want {
			t.Fatalf("%v: enabled %v", tc.value, config.Enabled)
		}
	}
}

func TestByteLimitDefaultsTo8MiBAndAcceptsOnlyPositiveIntegers(t *testing.T) {
	config, err := parseConfig(t, map[string]any{})
	if err != nil || config.MaxBytes != 8*1024*1024 {
		t.Fatalf("%v %v", config.MaxBytes, err)
	}
	config, err = parseConfig(t, map[string]any{"maxBytes": 1.0})
	if err != nil || config.MaxBytes != 1 {
		t.Fatalf("%v %v", config.MaxBytes, err)
	}
	for _, maxBytes := range []float64{0, -1, 1.5} {
		if _, err := parseConfig(t, map[string]any{"maxBytes": maxBytes}); err == nil {
			t.Fatalf("maxBytes %v accepted", maxBytes)
		}
	}
}
