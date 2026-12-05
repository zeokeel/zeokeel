// Port of DSH vendor/logger-console/src/index.ts.
//
// Node console exporter: DSH adds `util.inspect` object formatters and
// defaults `colors` to supports-color's stdout level.

package loggerconsole

import (
	"os"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// DefaultColors approximates supports-color's stdout level: FORCE_COLOR /
// NO_COLOR, then a character-device stdout with a non-dumb TERM (3 for
// truecolor COLORTERM, 2 for 256color TERM, else 1).
func DefaultColors() int {
	if force, ok := os.LookupEnv("FORCE_COLOR"); ok {
		switch force {
		case "", "true", "1":
			return 1
		case "2":
			return 2
		case "3":
			return 3
		default:
			return 0
		}
	}
	if _, ok := os.LookupEnv("NO_COLOR"); ok {
		return 0
	}
	info, err := os.Stdout.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return 0
	}
	term := os.Getenv("TERM")
	switch {
	case term == "dumb":
		return 0
	case os.Getenv("COLORTERM") == "truecolor":
		return 3
	case strings.Contains(term, "256"):
		return 2
	}
	return 1
}

// Plugin is the Loader row `@deepseek-ai/cordis-plugin-logger-console`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate registers the exporter on the logger service for the plugin's
// lifetime (DSH `ctx.logger.exporter(this)`).
func (Plugin) Activate(ctx cordis.Context, config cordis.Value) error {
	var options Options
	if err := schemastery.Decode(config, &options); err != nil {
		return err
	}
	exporter := NewConsoleExporter(options)
	disposer := ctx.LoggerService().Exporter(exporter)
	_, err := ctx.EffectLabeled("logger-console", func() cordis.Effect { return cordis.Effect{disposer.Dispose} })
	return err
}
