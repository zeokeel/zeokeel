// Port of the Config of DSH packages/experimental/cua-windows/src/index.ts:
// Windows native waiting policy alongside the shared CUA resource limits.

package cuawindows

import (
	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

const maxTimer = float64(1<<31 - 1)

// Config is the Windows provider configuration.
type Config struct {
	cua.CuaConfig
	// WindowsPowerShellPath is the Windows PowerShell used for WSL queries.
	WindowsPowerShellPath string `json:"windowsPowerShellPath"`
	// PollIntervalMs is the readiness/clipboard observation interval.
	PollIntervalMs float64 `json:"pollIntervalMs"`
	// MaxDiffNotifications caps distinct UIA notifications per diff read.
	MaxDiffNotifications *float64 `json:"maxDiffNotifications,omitempty"`
}

// override field copies one shared CUA field with a new default or bound.
func overrideField(key string, apply func(*schemastery.Schema) *schemastery.Schema) schemastery.Prop {
	for _, field := range cua.CuaConfigFields() {
		if field.Key == key {
			return schemastery.Field(key, apply(field.Schema))
		}
	}
	panic("cua-windows: unknown shared field " + key)
}

func defaultField(key string, value float64) schemastery.Prop {
	return overrideField(key, func(schema *schemastery.Schema) *schemastery.Schema { return schema.Default(value) })
}

func boundField(key string, max float64) schemastery.Prop {
	return overrideField(key, func(schema *schemastery.Schema) *schemastery.Schema { return schema.Max(max) })
}

// ConfigSchema is DSH's Windows `Config`.
var ConfigSchema = func() *schemastery.Schema {
	return cua.CuaConfigObject(
		defaultField("timeoutMs", 60000),
		defaultField("connectTimeoutMs", 600000),
		defaultField("screenshotTimeoutMs", 60000),
		defaultField("axTimeoutMs", 60000),
		// Currently unused on Windows: paste does not wait for clipboard consumption.
		defaultField("pasteReadTimeoutMs", 60000),
		defaultField("graceMs", 60000),
		schemastery.Field("windowsPowerShellPath", schemastery.String().Min(1).Default("powershell.exe")),
		schemastery.Field("pollIntervalMs", schemastery.Number().Step(1).Min(1).Max(maxTimer).Default(float64(25))),
		schemastery.Field("maxDiffNotifications", schemastery.Number().Step(1).Min(1).Max(maxTimer)),
		defaultField("textEventIntervalMs", 0),
		boundField("maxRequestBytes", maxTimer),
		boundField("maxResponseBytes", maxTimer),
		boundField("maxClipboardBytes", maxTimer),
	)
}()

// ParseConfig validates a raw provider configuration.
func ParseConfig(value any) (Config, error) {
	if value == nil {
		value = map[string]any{}
	}
	return schemastery.Parse[Config](ConfigSchema, value)
}
