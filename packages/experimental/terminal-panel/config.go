// Port of DSH packages/experimental/terminal-panel/src/config.ts.
//
// Validated configuration for sidebar-backed Agent terminals and the
// user-terminal tools.

package terminalpanel

import (
	"errors"

	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Config is the public plugin configuration (json tags = DSH config keys).
type Config struct {
	// BackendType is the terminal registry type served by sidebar terminals.
	BackendType string `json:"backendType"`
	// Cols is the initial terminal width; an attached sidebar view resizes it to its panel.
	Cols int `json:"cols"`
	// Rows is the initial terminal height; an attached sidebar view resizes it to its panel.
	Rows int `json:"rows"`
	// PreferredShells are executable names tried among the discovered shells
	// before the execution environment's default shell.
	PreferredShells []string `json:"preferredShells"`
	// Environment is added to Agent terminal environments, such as pagers
	// that would otherwise wait for input.
	Environment map[string]string `json:"environment"`
	// StartupSilenceMs is the output silence that ends shell startup once the
	// shell owns the foreground.
	StartupSilenceMs int64 `json:"startupSilenceMs"`
	// StartupTimeoutMs bounds shell startup, including the person's startup files.
	StartupTimeoutMs int64 `json:"startupTimeoutMs"`
	// PromptSilenceMs is the output silence after which a send checks whether
	// the shell or a reading program waits for input.
	PromptSilenceMs int64 `json:"promptSilenceMs"`
	// ProbeIntervalMs is the minimum interval between foreground process
	// inspections, each of which may start `ps` twice.
	ProbeIntervalMs int64 `json:"probeIntervalMs"`
	// IdleSilenceMs is the output silence that ends a send as `inferred_idle`.
	IdleSilenceMs int64 `json:"idleSilenceMs"`
	// TimeoutMs bounds one send.
	TimeoutMs int64 `json:"timeoutMs"`
	// MaxReadBytes is the maximum UTF-8 bytes in one screen read, send output
	// or startup screen.
	MaxReadBytes int `json:"maxReadBytes"`
	// ReadUserTerminals registers `user_terminal_list` and
	// `user_terminal_read`, whose screen text enters the Session log and model
	// requests.
	ReadUserTerminals bool `json:"readUserTerminals"`
}

// maxTimerMs is the largest delay a Node timer honors; longer delays fire at once.
const maxTimerMs = float64(1<<31 - 1)

// maxSafeInteger is JavaScript's Number.MAX_SAFE_INTEGER.
const maxSafeInteger = float64(1<<53 - 1)

// ConfigSchema is the Schemastery config exposed by the plugin (DSH `Config`).
var ConfigSchema = schemastery.Object(
	schemastery.Field("backendType", schemastery.String().Min(1).Default("shell")),
	schemastery.Field("cols", schemastery.Number().Step(1).Min(2).Default(160)),
	schemastery.Field("rows", schemastery.Number().Step(1).Min(1).Default(40)),
	schemastery.Field("preferredShells", schemastery.Array(schemastery.String().Min(1)).Default([]any{})),
	schemastery.Field("environment", schemastery.Dict(schemastery.String()).Default(map[string]any{"PAGER": "cat", "GIT_PAGER": "cat"})),
	schemastery.Field("startupSilenceMs", schemastery.Number().Step(1).Min(1).Max(maxTimerMs).Default(300)),
	schemastery.Field("startupTimeoutMs", schemastery.Number().Step(1).Min(1).Max(maxTimerMs).Default(15_000)),
	schemastery.Field("promptSilenceMs", schemastery.Number().Step(1).Min(1).Max(maxTimerMs).Default(300)),
	schemastery.Field("probeIntervalMs", schemastery.Number().Step(1).Min(1).Max(maxTimerMs).Default(1_000)),
	schemastery.Field("idleSilenceMs", schemastery.Number().Step(1).Min(1).Max(maxTimerMs).Default(3_000)),
	schemastery.Field("timeoutMs", schemastery.Number().Step(1).Min(1).Max(maxTimerMs).Default(30_000)),
	schemastery.Field("maxReadBytes", schemastery.Number().Step(1).Min(64).Max(maxSafeInteger).Default(256*1024)),
	schemastery.Field("readUserTerminals", schemastery.Boolean().Default(true)),
)

// ResolveConfig validates a raw config against ConfigSchema, fills the
// defaults and decodes it (DSH `Config(value)`).
func ResolveConfig(value any) (Config, error) {
	resolved, err := ConfigSchema.Validate(value)
	if err != nil {
		return Config{}, err
	}
	var config Config
	if err := schemastery.Decode(resolved, &config); err != nil {
		return Config{}, err
	}
	return config, nil
}

// ValidateConfig rejects timing values that cannot produce the documented
// wait reasons.
func ValidateConfig(config Config) error {
	if config.PromptSilenceMs > config.IdleSilenceMs {
		return errors.New("terminal-panel: promptSilenceMs must not exceed idleSilenceMs")
	}
	if config.IdleSilenceMs > config.TimeoutMs {
		return errors.New("terminal-panel: idleSilenceMs must not exceed timeoutMs")
	}
	if config.StartupSilenceMs > config.StartupTimeoutMs {
		return errors.New("terminal-panel: startupSilenceMs must not exceed startupTimeoutMs")
	}
	return nil
}
