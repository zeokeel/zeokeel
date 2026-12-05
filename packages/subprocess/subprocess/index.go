// Port of DSH packages/subprocess/subprocess/src/index.ts.
//
// Service Definition for the subprocess capability seam (`ctx.subprocess`).
// Implementations must honor these semantics:
//   - Executable paths belong to one execution world shared with the mounted
//     filesystem provider.
//   - Spawn returns a live handle synchronously. Done reports the spawned
//     command's exit facts and may fail for spawn or provider failures.
//   - Collect-mode readers are offset-based and non-consuming; lossy reads
//     report truncation and the spill file when one exists. Piped streams are
//     handed to the caller raw and never buffered here.
//   - Handle.Terminate (and the spec's Signal) starts the provider's
//     procedure against its managed range; Handle.WaitForExit observes that
//     same range.
//   - Disposal of the service terminates all still-running managed processes
//     and awaits their exit.
//   - SpawnTerminal owns terminal allocation, text transport, foreground
//     groups, signalling, and whole-session quiescence.

package subprocess

import (
	"context"
	"os"
	"regexp"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	httpproxy "github.com/zeokeel/zeokeel/packages/util/http-proxy"
)

// ServiceName is the Cordis service name (`ctx.subprocess`).
const ServiceName = "subprocess"

// Key is the typed handle of the `subprocess` service.
var Key = cordis.NewServiceKey[Runtime](ServiceName)

// SensitiveEnvPattern matches credential-shaped environment names, which are
// NOT forwarded to children implicitly.
var SensitiveEnvPattern = regexp.MustCompile(`(?i)KEY|PASSWORD|SECRET|TOKEN`)

// ScrubbedParentEnv is the ambient parent environment minus credential-shaped
// names and minus all `DSH_*` names (both matched case-insensitively) — the
// canonical base every harness child starts from. When a proxy is active the
// result also carries the resolved proxy names and the flag a child Node
// needs to honor them.
func ScrubbedParentEnv() map[string]string {
	env := map[string]string{}
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		// Windows exposes per-drive cwd entries (`=C:=C:\`) with an empty name.
		if key == "" {
			continue
		}
		if !SensitiveEnvPattern.MatchString(key) && !strings.HasPrefix(strings.ToUpper(key), DshEnvPrefix) &&
			!strings.HasPrefix(strings.ToUpper(key), ZoekeelEnvPrefix) {
			env[key] = value
		}
	}
	for name, value := range httpproxy.ProxyEnvironmentForChild() {
		if value == nil {
			delete(env, name)
		} else {
			env[name] = *value
		}
	}
	return env
}

// Runtime is the abstract subprocess service (DSH `SubprocessRuntime`). One
// implementation registers as `ctx.subprocess` per context.
type Runtime interface {
	// ResolveExecutable resolves one configured executable in this
	// provider's execution world. Absolute paths are verified; bare names use
	// the provider's scrubbed PATH plus explicit environment overrides.
	// Relative paths containing separators are rejected.
	ResolveExecutable(ctx context.Context, command string, env map[string]string) (string, error)
	// TerminalEnvironment inspects shell-selection facts.
	TerminalEnvironment(ctx context.Context) (TerminalEnvironment, error)
	// Spawn starts one managed child process from a fully-specified spec;
	// it fails synchronously when pre-aborted or when argv, cwd,
	// environment, or grace is invalid before handle creation.
	Spawn(spec SpawnSpec) (Handle, error)
	// SpawnTerminal allocates a real terminal and starts one owned process session.
	SpawnTerminal(spec TerminalSpawnSpec) (TerminalHandle, error)
}
