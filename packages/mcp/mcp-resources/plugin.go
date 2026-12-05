// Port of DSH packages/mcp/mcp-resources/src/index.ts Plugin glue: the
// `mcp-resources` Loader row providing `ctx.mcpResources`.

package mcpresources

import cordis "github.com/zeokeel/zeokeel-kernel"

// Plugin mounts `mcpResources` (DSH default export McpResourceRuntime).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return PackageName }

// Inject implements cordis.PluginInjector (`static inject = ['tools']`).
func (Plugin) Inject() []string { return []string{"tools"} }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	runtime, err := NewMcpResourceRuntime(ctx)
	if err != nil {
		return err
	}
	_, err = ctx.Provide(Key, runtime)
	return err
}
