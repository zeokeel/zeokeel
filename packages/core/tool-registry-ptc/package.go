// Port of DSH packages/core/tool-registry-ptc/src/index.ts (plugin half).

package toolregistryptc

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-registry-ptc"

// Name is the Cordis plugin name.
const Name = "ptc-tool-registry"

// Plugin selects a PTC root with the `run_code` entry in the mounting scope
// (inject tools, systemPrompt, ptcRuntime). Schema projection and execution
// reject unsupported runtime languages.
type Plugin struct {
	// Registry is the mounted root after Activate (Go-only test access).
	Registry *PtcToolRegistry
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject activates the root only while its registry, prompt service, and
// runtime are available.
func (*Plugin) Inject() []string {
	return []string{tools.ServiceName, systemprompt.ServiceName, ptcruntime.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate mounts the root with the timeout-based program call allowance
// and concurrency limits.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, _ := sf.Members(value)
	registry, err := NewPtcToolRegistry(ctx, PtcToolRegistryOptions{Name: tools.RunCodeName, Config: config})
	if err != nil {
		return err
	}
	if _, err := registry.MountRoot(); err != nil {
		return err
	}
	p.Registry = registry
	return nil
}

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
