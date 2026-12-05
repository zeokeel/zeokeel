// Port of DSH packages/shell/tool-pwsh/src/render.ts.
//
// Model-facing result rendering for the pwsh tool — the PowerShell twin of
// dsh-tool-bash's renderer. The marker/notice vocabulary is byte-identical,
// so the Go port reuses the bash renderer (DSH keeps two deliberate twins;
// `dsh-pwsh-sandbox` is shared the same way).

package toolpwsh

import (
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/packages/shell/tool-bash"
)

// RenderablePwshResult is the renderable foreground result shape (the
// schema-derived value, without `kind`).
type RenderablePwshResult struct {
	ExitCode  *int
	Signal    string
	TimedOut  bool
	Stopped   *string
	TimeoutMs float64
	Stdout    shell.CollectedOutput
	Stderr    shell.CollectedOutput
	Sandbox   *shell.ShellSandboxInfo
}

// RenderPwshResult shapes one finished run into the text the model sees,
// matching the bash tool's story — a clean exit (0, no signal) produces no
// marker.
func RenderPwshResult(result RenderablePwshResult, escalationModes []sandbox.SandboxMode) string {
	return toolbash.RenderResult(toolbash.RenderableResult{
		ExitCode: result.ExitCode, Signal: result.Signal, TimedOut: result.TimedOut,
		Stopped: result.Stopped, TimeoutMs: result.TimeoutMs,
		Stdout: result.Stdout, Stderr: result.Stderr, Sandbox: result.Sandbox,
	}, escalationModes)
}

// RenderPwshPromoted shapes a foreground call that stopped waiting into the
// text the model sees.
func RenderPwshPromoted(promoted toolbash.PromotedValue) string {
	return toolbash.RenderPromoted(promoted)
}

// RenderPwshJobRead shapes the one consuming registry read a foreground call
// embeds in its result when it stops waiting.
func RenderPwshJobRead(delta string, lossy bool, spillPaths []string, sandboxInfo *shell.ShellSandboxInfo, escalationModes []sandbox.SandboxMode) string {
	return toolbash.RenderJobRead(delta, lossy, spillPaths, sandboxInfo, escalationModes)
}
