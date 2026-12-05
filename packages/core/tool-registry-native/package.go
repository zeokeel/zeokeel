// Port of DSH packages/core/tool-registry-native/src/index.ts.
//
// Native root registry: Agents call every tool their scope offers directly.

package toolregistrynative

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/core/tools"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-tool-registry-native"

// Name is the Cordis plugin name.
const Name = "native-tool-registry"

// NativeToolRegistry is the re-exported dsh-tools root registry.
type NativeToolRegistry = tools.NativeToolRegistry

// NewNativeToolRegistry creates a native root registry.
func NewNativeToolRegistry() *NativeToolRegistry { return tools.NewNativeToolRegistry("") }

// Plugin installs a native root in the mounting scope (inject tools).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements the DSH `inject`.
func (Plugin) Inject() []string { return []string{tools.ServiceName} }

// Activate installs a native root in the mounting scope; it offers every
// tool that scope's Agents see. The root keeps the registrations it received
// after unloading, so accepted batches settle their calls.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	service, _ := cordis.Get(ctx, tools.Key)
	_, err := service.SetRoot(ctx, NewNativeToolRegistry())
	return err
}

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}
