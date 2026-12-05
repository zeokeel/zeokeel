// Port of DSH packages/client/hmr/src/index.ts.
//
// Host transport for Web client graph changes and rebuilt bundles. DSH
// stat-polls every graph row's client bundle and reports changes through
// `clientModules.rebuilt(id)`; the `pluginEvents` Remote stream delivers
// graph, rebuild, and synced configuration changes to the browser half.
//
// Go deviation (PARITY.md, PORTING §7): bundles are the embedded DSH build,
// which never changes at run time, so no bundle watch is installed and no
// rebuild originates here. The Config is validated as in DSH; graph changes
// and rebuilds published by `clientModules` still reach every follower.

package hmr

import (
	"errors"

	cordis "github.com/zeokeel/zeokeel-kernel"

	modules "github.com/zeokeel/zeokeel/packages/client/modules"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "client-hmr"

// Config is the plugin config schema (DSH `Config`).
var Config = schemastery.Object(
	schemastery.Field("pollIntervalMs", schemastery.Number().Step(1).Min(1).Default(500)),
)

// Options is the decoded Config.
type Options struct {
	// PollIntervalMs is the bundle stat-poll interval in milliseconds (default 500).
	PollIntervalMs float64 `json:"pollIntervalMs"`
}

// Plugin is the Loader row `@deepseek-ai/dsh-client-hmr`.
type Plugin struct {
	// Source overrides the `clientModules` graph source (tests).
	Source GraphSource
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject requires the client graph (DSH `inject = ['clientModules']`).
func (*Plugin) Inject() []string { return []string{modules.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate validates the Config and mounts the plugin-events Remote service.
func (p *Plugin) Activate(ctx cordis.Context, config cordis.Value) error {
	var options Options
	if err := schemastery.Decode(config, &options); err != nil {
		return err
	}
	source := p.Source
	if source == nil {
		registry, ok := ctx.Get(modules.Key)
		if !ok || registry == nil {
			return errors.New("client-hmr: the clientModules service is not available")
		}
		source = registry
	}
	_, err := ctx.Plugin(&pluginEventsPlugin{source: source}, nil)
	return err
}
