// Port of DSH packages/experimental/hook-protocol/src/runner.ts.
//
// Execute command hooks through the shell executor, using its credential
// scrub, process-group cancellation, and timeout machinery. The bridge supplies
// the trusted stdin payload and dialect environment, then this module decodes
// the captured outcome.

package hookprotocol

import (
	"context"
	"encoding/json"

	"github.com/zeokeel/zeokeel/packages/shell/shell"
)

// DefaultHookTimeoutMS is the reference default per-hook timeout, in ms (10
// minutes) — the value both Claude Code and Codex apply to a hook whose config
// sets no `timeout`. It lives here, once, as the protocol's default; the
// bridges' `defaultTimeoutMs` config defaults to it, and a per-hook
// CommandHook.TimeoutSec is the override API.
const DefaultHookTimeoutMS = 600_000

// HookShell is the part of shell.ShellExecutor RunHook uses (DSH
// `Pick<ShellExecutor, 'resolve' | 'execute'>`).
type HookShell interface {
	Resolve(request shell.ShellExecRequest) (shell.ShellExecSpec, error)
	Execute(spec shell.ShellExecSpec) (shell.ShellExecution, error)
}

// RunHookOptions is everything a single hook invocation needs beyond its
// command line.
type RunHookOptions struct {
	// Payload is the JSON payload object written to the hook's stdin (the
	// bridge builds it).
	Payload any
	// Env holds extra env vars for the hook process (`CLAUDE_PROJECT_DIR`, …);
	// the bridge builds these.
	Env map[string]string
	// Cwd is the working directory for the hook; nil uses the executor's own
	// default.
	Cwd *string
	// Signal is the explicit owning-operation signal; cancelling it cancels the
	// hook run.
	Signal context.Context
	// TrailingNewline appends a trailing newline to the stdin payload (CC yes,
	// Codex no).
	TrailingNewline bool
	// DefaultTimeoutMs is the timeout applied when the hook's config sets no
	// `timeout` of its own. The bridge owns the default (its `defaultTimeoutMs`
	// config, reference default DefaultHookTimeoutMS) and passes it in
	// explicitly.
	DefaultTimeoutMs float64
	// ExpectedEventName is the event this hook is firing for (e.g.
	// "PreToolUse"). When set, a structured `hookSpecificOutput` block whose
	// `hookEventName` names a DIFFERENT event is treated as malformed and its
	// event-scoped fields are discarded (see ParseHookOutput). nil applies any
	// block as-is.
	ExpectedEventName *string
}

// RunHookResult is the HookOutput plus the wall-clock duration of the run (for
// `hook/result`).
type RunHookResult struct {
	Output HookOutput
	// DurationMs is the wall-clock duration of the run, from now — durable on
	// the `hook/result` event.
	DurationMs float64
}

// RunHook runs hook with serialized stdin and decodes its outcome. A
// hook-specific timeout in seconds overrides the default; trusted environment
// entries merge after the executor scrub. Infrastructure rejection becomes an
// outcome with no exit code, so this function never panics the calling turn.
// now is the millisecond clock used for the reported duration.
func RunHook(bash HookShell, hook CommandHook, options RunHookOptions, now func() float64) RunHookResult {
	started := now()
	timeoutMs := options.DefaultTimeoutMs
	if hook.TimeoutSec != nil {
		timeoutMs = *hook.TimeoutSec * 1000
	}
	encoded, err := json.Marshal(options.Payload)
	if err != nil {
		// DSH's JSON.stringify throws for an unserializable payload; the bridge
		// owns the payload, so this is an infrastructure fault on the same terms
		// as an executor rejection.
		return RunHookResult{
			Output:     ParseHookOutput(nil, "", err.Error(), options.ExpectedEventName),
			DurationMs: now() - started,
		}
	}
	stdin := string(encoded)
	if options.TrailingNewline {
		stdin += "\n"
	}

	request := shell.ShellExecRequest{
		Command:   hook.Command,
		TimeoutMs: &timeoutMs,
		Stdin:     &stdin,
		Signal:    options.Signal,
		Env:       options.Env,
	}
	if options.Cwd != nil {
		workdir := *options.Cwd
		request.Workdir = &workdir
	}

	spec, err := bash.Resolve(request)
	if err != nil {
		// The executor rejects only on infrastructure faults (unusable workdir,
		// missing shell).
		return RunHookResult{
			Output:     ParseHookOutput(nil, "", err.Error(), options.ExpectedEventName),
			DurationMs: now() - started,
		}
	}
	execution, err := bash.Execute(spec)
	if err != nil {
		return RunHookResult{
			Output:     ParseHookOutput(nil, "", err.Error(), options.ExpectedEventName),
			DurationMs: now() - started,
		}
	}
	result, err := execution.Result()
	if err != nil {
		// A hook that cannot run is a non-blocking error: no exit code, the
		// failure on stderr for the record. The turn proceeds.
		return RunHookResult{
			Output:     ParseHookOutput(nil, "", err.Error(), options.ExpectedEventName),
			DurationMs: now() - started,
		}
	}
	return RunHookResult{
		Output:     ParseHookOutput(result.ExitCode, result.Stdout.Text, result.Stderr.Text, options.ExpectedEventName),
		DurationMs: now() - started,
	}
}
