// Port of DSH packages/client/connection/src/recovery-config.ts.
//
// Shared validation for Host-configured and browser-local connection recovery.

package connection

import (
	"errors"
	"fmt"
	"math"
)

// ConnectionRecoveryConfig is the timing for generation readiness and
// automatic reconnection. Nil fields take the defaults.
type ConnectionRecoveryConfig struct {
	// BackoffBaseMs is the first-retry delay cap in ms. Default: 500.
	BackoffBaseMs *float64 `json:"backoffBaseMs,omitempty" yaml:"backoffBaseMs,omitempty"`
	// BackoffFactor is the finite growth factor of at least 1. Default: 2.
	BackoffFactor *float64 `json:"backoffFactor,omitempty" yaml:"backoffFactor,omitempty"`
	// BackoffMaxMs is the maximum retry delay cap in ms. Default: 10000.
	BackoffMaxMs *float64 `json:"backoffMaxMs,omitempty" yaml:"backoffMaxMs,omitempty"`
	// GenerationReadyWarnMs is the delay before reporting a slow handshake.
	// Default: 3000.
	GenerationReadyWarnMs *float64 `json:"generationReadyWarnMs,omitempty" yaml:"generationReadyWarnMs,omitempty"`
	// GenerationReadyTimeoutMs is the readiness deadline. Default: 15000.
	GenerationReadyTimeoutMs *float64 `json:"generationReadyTimeoutMs,omitempty" yaml:"generationReadyTimeoutMs,omitempty"`
}

// ResolvedRecoveryConfig is the validated, complete recovery timing.
type ResolvedRecoveryConfig struct {
	BackoffBaseMs            float64 `json:"backoffBaseMs"`
	BackoffFactor            float64 `json:"backoffFactor"`
	BackoffMaxMs             float64 `json:"backoffMaxMs"`
	GenerationReadyWarnMs    float64 `json:"generationReadyWarnMs"`
	GenerationReadyTimeoutMs float64 `json:"generationReadyTimeoutMs"`
}

// maxTimerMs is the maximum signed 32-bit timer delay browsers and Node share.
const maxTimerMs = 2_147_483_647

// ResolveConnectionConfig validates recovery input and supplies every timing
// default (Schemastery's `natural().min(1).max(MAX_TIMER_MS)` and
// `number().min(1).max(Number.MAX_VALUE)` checks, then the finite factor
// check).
func ResolveConnectionConfig(config *ConnectionRecoveryConfig) (ResolvedRecoveryConfig, error) {
	if config == nil {
		config = &ConnectionRecoveryConfig{}
	}
	natural := func(name string, value *float64, fallback float64) (float64, error) {
		if value == nil {
			return fallback, nil
		}
		v := *value
		if math.IsNaN(v) || v != math.Trunc(v) || v < 0 {
			return 0, fmt.Errorf("expected nonnegative integer but got %v", v)
		}
		if v < 1 {
			return 0, fmt.Errorf("expected %s >= 1 but got %v", name, v)
		}
		if v > maxTimerMs {
			return 0, fmt.Errorf("expected %s <= %d but got %v", name, maxTimerMs, v)
		}
		return v, nil
	}
	var resolved ResolvedRecoveryConfig
	var err error
	if resolved.BackoffBaseMs, err = natural("backoffBaseMs", config.BackoffBaseMs, 500); err != nil {
		return resolved, err
	}
	resolved.BackoffFactor = 2
	if config.BackoffFactor != nil {
		factor := *config.BackoffFactor
		if !math.IsNaN(factor) && factor < 1 {
			return resolved, fmt.Errorf("expected backoffFactor >= 1 but got %v", factor)
		}
		if factor > math.MaxFloat64 {
			return resolved, fmt.Errorf("expected backoffFactor <= %v but got %v", math.MaxFloat64, factor)
		}
		resolved.BackoffFactor = factor
	}
	if resolved.BackoffMaxMs, err = natural("backoffMaxMs", config.BackoffMaxMs, 10_000); err != nil {
		return resolved, err
	}
	if resolved.GenerationReadyWarnMs, err = natural("generationReadyWarnMs", config.GenerationReadyWarnMs, 3_000); err != nil {
		return resolved, err
	}
	if resolved.GenerationReadyTimeoutMs, err = natural("generationReadyTimeoutMs", config.GenerationReadyTimeoutMs, 15_000); err != nil {
		return resolved, err
	}
	if math.IsNaN(resolved.BackoffFactor) || math.IsInf(resolved.BackoffFactor, 0) {
		return resolved, errors.New("connection recovery backoffFactor must be finite")
	}
	return resolved, nil
}
