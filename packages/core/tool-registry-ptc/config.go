// Port of DSH packages/core/tool-registry-ptc/src/config.ts.
//
// Configuration shared by plugin mounting and direct registry construction.

package toolregistryptc

import (
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Config is the program execution limits.
type Config struct {
	// MaxSubCallsPerMinute is nested tool-call attempts per minute of
	// resolved runtime timeout, including failed calls.
	MaxSubCallsPerMinute int `json:"maxSubCallsPerMinute"`
	// MaxParallelSubCalls is the maximum overlapping concurrency-safe
	// program subcalls; one makes subcalls serial.
	MaxParallelSubCalls int `json:"maxParallelSubCalls"`
}

// ConfigSchema is DSH `Config`: validated timeout-based call allowance and
// concurrency.
var ConfigSchema = schemastery.Object(
	schemastery.Field("maxSubCallsPerMinute", schemastery.Natural().Min(1).Default(1024)),
	schemastery.Field("maxParallelSubCalls", schemastery.Natural().Min(1).Default(10)),
)

// ParseConfig validates a partial configuration and fills defaults (DSH
// `Config(partial)`); nil is `{}`.
func ParseConfig(value any) (Config, error) {
	if value == nil {
		value = map[string]any{}
	}
	return schemastery.Parse[Config](ConfigSchema, value)
}
