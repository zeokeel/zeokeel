// Package sandboxpolicy is the Go port of DSH packages/sandbox/sandbox-policy
// (@deepseek-ai/dsh-sandbox-policy): the sandbox POLICY home
// (`ctx.sandboxPolicy`) — deployment fallbacks, per-session resolution of
// the file-effect mode, the workspace-write root and extra writable
// directories, the `sandbox/mode` override kit, and the `sandbox:policy`
// runtime context.
package sandboxpolicy

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-sandbox-policy"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
