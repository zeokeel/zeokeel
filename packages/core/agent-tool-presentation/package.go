// Port of DSH packages/core/agent-tool-presentation/src/index.ts.
//
// Select built-in tool execution for every Agent in the mounting scope.
//
// Deprecated: mount @deepseek-ai/dsh-tool-registry-native or
// @deepseek-ai/dsh-tool-registry-ptc directly.

package agenttoolpresentation

import (
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-agent-tool-presentation"

// Name is the Cordis plugin name.
const Name = "tool-presentation"

// PtcToolRegistryPackage is the Loader row of the PTC root registry plugin,
// resolved at activation (see PARITY.md).
const PtcToolRegistryPackage = "@deepseek-ai/dsh-tool-registry-ptc"

// The presentation modes.
const (
	// ModeNative sends every visible schema.
	ModeNative = "native"
	// ModePtc sends only `run_code` plus a generated SDK.
	ModePtc = "ptc"
)

// Config is the plugin config.
//
// Deprecated: select the native or PTC root registry plugin directly.
type Config struct {
	// Mode is the form this agent's model sees. Required rather than
	// defaulted: an omitted value would mean the row was composed for nothing.
	Mode string `json:"mode"`
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("mode", schemastery.Union(ModeNative, ModePtc).Required()),
)

// Plugin declares the tool presentation for every agent this composition
// covers (inject tools).
//
// Deprecated: mount the native or PTC root registry plugin directly.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements the DSH `inject`.
func (Plugin) Inject() []string { return []string{tools.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate plugs the selected root registry plugin into the mounting scope.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	var child cordis.Plugin = toolregistrynative.Plugin{}
	if config.Mode != ModeNative {
		factory, ok := registry.Lookup(PtcToolRegistryPackage)
		if !ok {
			return fmt.Errorf("%s is not available in this build", PtcToolRegistryPackage)
		}
		child = factory()
	}
	_, err = ctx.Plugin(child, nil)
	return err
}

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
