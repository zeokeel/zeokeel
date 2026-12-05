// Package subprocesslocal is the Go port of DSH
// packages/subprocess/subprocess-local (@deepseek-ai/dsh-subprocess-local):
// the local implementation of the `ctx.subprocess` seam.
package subprocesslocal

import (
	"io"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-subprocess-local"

// Name is the Cordis plugin name (DSH: the LocalSubprocessRuntime class).
const Name = "LocalSubprocessRuntime"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return Plugin{} })
}

// Plugin provides `subprocess` (DSH's default export, a Service class).
type Plugin struct{}

// Name is the plugin display name.
func (Plugin) Name() string { return Name }

// Activate provides the runtime; disposal terminates and joins live ranges.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := Apply(ctx)
	return err
}

// Apply mounts a runtime on ctx and returns it.
func Apply(ctx cordis.Context) (*LocalSubprocessRuntime, error) {
	runtime := NewLocalSubprocessRuntime(ctx)
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			if err := runtime.DisposeManagedProcesses(); err != nil {
				ctx.Logger().Error("local subprocess teardown failed", map[string]any{"error": err.Error()})
			}
			RemoveEmptySpillDir()
		})}
	}); err != nil {
		return nil, err
	}
	if _, err := ctx.Provide(subprocess.Key, subprocess.Runtime(runtime)); err != nil {
		return nil, err
	}
	return runtime, nil
}

// ScopeBootstrapHiddenCommand runs the reserved Linux scope-bootstrap argv
// shape and reports its exit code; handled is false for any other argv. The
// shipping binaries dispatch this before their own argument parsing (apps/cli
// Run and apps/desktop), and the package's TestMain does the same so scope
// launches work under `go test`.
func ScopeBootstrapHiddenCommand(args []string, stderr io.Writer) (code int, handled bool) {
	if len(args) == 0 || args[0] != ScopeBootstrapSubcommand {
		return 0, false
	}
	return ScopeBootstrapMain(args[1:], stderr), true
}
