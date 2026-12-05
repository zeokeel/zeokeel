// Port of DSH packages/shell/shell/src/index.ts.
//
// Service Definition for the `ctx.shell` capability seam, covering foreground
// commands and background process handles. Implementations must honor:
//   - Result fails only for infrastructure failures; nonzero exits, timeout
//     kills, and abort kills resolve with a descriptive result.
//   - The handle is published after preparation; Done closes at process close.
//   - `onExpiry: none` arms no deadline; `kill` kills at expiry.
//   - ReadOutput is incremental; lossy reads report truncation and spill files.
//   - A still-running process is stopped when its owning composition
//     (ctx.subprocess) tears down.

package shell

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

// ServiceName is the Cordis service name (`ctx.shell`).
const ServiceName = "shell"

// Key is the typed handle of the `shell` service.
var Key = cordis.NewServiceKey[ShellExecutor](ServiceName)

// ShellExecutor is the abstract bash execution service.
type ShellExecutor interface {
	// SandboxMode is the sandbox mode this executor applies by default, ""
	// when it does not sandbox commands.
	SandboxMode() sandbox.SandboxMode
	// Resolve applies implementation-owned defaults and caps to a request.
	Resolve(request ShellExecRequest) (ShellExecSpec, error)
	// Execute prepares and spawns the command under its resolved deadline.
	Execute(spec ShellExecSpec) (ShellExecution, error)
}
