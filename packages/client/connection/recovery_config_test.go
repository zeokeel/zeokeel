// Port of DSH packages/client/connection/tests/recovery-config.client.spec.ts.

package connection

import (
	"math"
	"testing"
)

func f(v float64) *float64 { return &v }

func TestRecoveryConfigDefaults(t *testing.T) {
	got, err := ResolveConnectionConfig(nil)
	want := ResolvedRecoveryConfig{BackoffBaseMs: 500, BackoffFactor: 2, BackoffMaxMs: 10_000, GenerationReadyWarnMs: 3_000, GenerationReadyTimeoutMs: 15_000}
	if err != nil || got != want {
		t.Fatalf("got %+v %v", got, err)
	}
}

func TestRecoveryConfigRejectsUnsafeTiming(t *testing.T) {
	for i, config := range []ConnectionRecoveryConfig{
		{BackoffBaseMs: f(0)},
		{BackoffFactor: f(0.5)},
		{BackoffFactor: f(math.Inf(1))},
		{BackoffFactor: f(math.NaN())},
		{BackoffMaxMs: f(-1)},
		{GenerationReadyWarnMs: f(math.NaN())},
		{GenerationReadyTimeoutMs: f(2_147_483_648)},
	} {
		if _, err := ResolveConnectionConfig(&config); err == nil {
			t.Errorf("case %d accepted", i)
		}
	}
	// `{generationReadyTimeoutMs: '15000'}` is a type error in Go; the YAML
	// config path rejects it in ParseConfig.
	if _, err := ParseConfig(map[string]any{"recovery": map[string]any{"generationReadyTimeoutMs": "15000"}}); err == nil {
		t.Error("string timing accepted")
	}
}

func TestRecoveryConfigFractionalFactor(t *testing.T) {
	got, err := ResolveConnectionConfig(&ConnectionRecoveryConfig{BackoffFactor: f(1.5)})
	if err != nil || got.BackoffFactor != 1.5 {
		t.Fatalf("got %+v %v", got, err)
	}
}

func nan() float64 { return math.NaN() }
