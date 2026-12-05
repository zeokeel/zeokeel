// Port of DSH packages/subagent/subagent-claude-code/src/process.ts.
//
// Projection layer between the shared managed process and the Claude Code CLI
// protocol: the SDK's complete child environment becomes a subprocess overlay,
// and the CLI's stdio is projected onto the shared subprocess handle.
//
// DSH builds this projection around the official `@anthropic-ai/claude-agent-sdk`
// `SpawnedProcess` interface; the Go host has no Node SDK, so this file keeps the
// same environment projection and spawn translation while `run.go` speaks the
// CLI's stream-json control protocol directly.

package subagentclaudecode

import (
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// SdkEnvironmentOverlay encodes the complete child environment as a subprocess
// overlay: explicit values plus tombstones for surviving ambient names the CLI
// removed.
//
// DSH `sdkEnvironmentOverlay` walks `scrubbedParentEnv()` and tombstones every
// name the SDK-composed environment dropped, so a child never inherits an
// ambient entry the product removed.
func SdkEnvironmentOverlay(env map[string]string) map[string]*string {
	overlay := make(map[string]*string, len(env))
	for name, value := range env {
		overlay[name] = subprocess.Str(value)
	}
	for name := range subprocess.ScrubbedParentEnv() {
		if _, present := env[name]; !present {
			overlay[name] = nil
		}
	}
	return overlay
}

// ClaudeSpawnSpec translates one CLI spawn request into the shared process
// owner's request.
func ClaudeSpawnSpec(command string, args []string, cwd string, env map[string]string, graceMs float64, signal interface{ Done() <-chan struct{} }) (subprocess.SpawnSpec, error) {
	if cwd == "" {
		return subprocess.SpawnSpec{}, newError("subagent-claude-code: SDK spawn request omitted its workspace")
	}
	return subprocess.SpawnSpec{
		Argv: append([]string{command}, args...),
		Cwd:  cwd,
		Stdio: subprocess.Stdio{
			Stdin:  subprocess.StdinMode{Kind: subprocess.StdinPipe},
			Stdout: subprocess.Pipe(),
			Stderr: subprocess.Inherit(),
		},
		GraceMs: graceMs,
		Env:     SdkEnvironmentOverlay(env),
	}, nil
}
