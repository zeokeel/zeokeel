// Port of DSH packages/shell/bash-sandbox/src/index.ts.
//
// Sandbox-consuming bash executor. It wraps the exact local bash argv through
// `ctx.sandbox`, inherits local process mechanics, and reports the selected
// mode, enforcement, and denial facts. Positive runner-executable evidence
// identifies a broken confinement runner: foreground calls fail with
// `SANDBOX_UNAVAILABLE`, while background processes carry `runnerFailed`;
// other provider rejections retain stage-neutral local-executor semantics.
// The tool owns approval and passes a complete per-call policy.

package bashsandbox

import (
	"context"
	"errors"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	bashlocal "github.com/zeokeel/zeokeel/packages/shell/bash-local"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Config is the local executor's knobs, verbatim. The sandbox policy (the
// default mode and fallback `workspace-write` root) lives on
// `ctx.sandboxPolicy`; the runner choice is the `ctx.sandbox` provider's
// config.
type Config = bashlocal.Config

// ConfigSchema is DSH `SandboxBashExecutor.Config` (inherited verbatim from
// LocalBashExecutor).
var ConfigSchema = bashlocal.ConfigSchema

// processFacts are the per-process confinement facts retained until
// settlement. Providers may vary enforcement and diagnostic dialect between
// overlapping calls, so a shared latest-wrap value would classify a process
// against the wrong facts. Unconfined processes have no entry.
type processFacts struct {
	mode               sandbox.ConfinedSandboxMode
	enforcement        sandbox.SandboxEnforcement
	denialSignatures   []string
	runnerFailureRules []sandbox.RunnerFailureRule
	runnerProgram      string
	workdir            string
}

// Sandboxed is the shared sandbox-consuming executor mechanics over one
// local executor (Go-only: DSH's dsh-pwsh-sandbox is a deliberate
// call-for-call mirror of this class; the Go port shares it instead).
type Sandboxed struct {
	// Local is the local executor whose Resolve/Execute this wraps.
	Local shell.ShellExecutor
	// Engine is Local's execution engine (its OnProcessDone hook is taken).
	Engine *bashlocal.Engine
	// Argv is the exact local argv handed to the provider for one spec.
	Argv func(spec shell.ShellExecSpec) []string
	// Prefix names the executor in diagnostics (`bash-sandbox`).
	Prefix string

	ctx  cordis.Context
	mode sandbox.SandboxMode

	mu    sync.Mutex
	facts map[*bashlocal.Execution]processFacts
}

// NewSandboxed binds the sandbox mechanics to a local executor. The default
// mode is the capability fact used for schema advertisement; actual tool
// executions carry their resolved per-call policy.
func NewSandboxed(ctx cordis.Context, local shell.ShellExecutor, engine *bashlocal.Engine, argv func(shell.ShellExecSpec) []string, prefix string) (*Sandboxed, error) {
	s := &Sandboxed{Local: local, Engine: engine, Argv: argv, Prefix: prefix, ctx: ctx, facts: map[*bashlocal.Execution]processFacts{}}
	policy, err := s.policyService()
	if err != nil {
		return nil, err
	}
	s.mode = policy.DefaultMode
	engine.OnProcessDone = s.onProcessDone
	return s, nil
}

// SandboxBashExecutor registers as `ctx.shell` in place of the local
// executor and requires a `ctx.sandbox` provider plus `ctx.sandboxPolicy`.
// Tool calls pass the calling session's resolved policy; direct calls fall
// back to deployment policy. Result().Sandbox reports the mode and
// enforcement actually used.
type SandboxBashExecutor struct {
	*bashlocal.LocalBashExecutor
	core *Sandboxed
}

var _ shell.ShellExecutor = (*SandboxBashExecutor)(nil)

// NewSandboxBashExecutor builds the executor (DSH constructor).
func NewSandboxBashExecutor(ctx cordis.Context, config *Config) (*SandboxBashExecutor, error) {
	local := bashlocal.NewLocalBashExecutor(ctx, config)
	core, err := NewSandboxed(ctx, local, local.Engine, func(spec shell.ShellExecSpec) []string {
		return []string{"bash", "-c", spec.Command}
	}, "bash-sandbox")
	if err != nil {
		return nil, err
	}
	return &SandboxBashExecutor{LocalBashExecutor: local, core: core}, nil
}

// SandboxMode is the configured default mode — the capability fact the tool
// layer reads.
func (e *SandboxBashExecutor) SandboxMode() sandbox.SandboxMode { return e.core.SandboxMode() }

// Resolve stamps a complete per-call policy onto the spec.
func (e *SandboxBashExecutor) Resolve(request shell.ShellExecRequest) (shell.ShellExecSpec, error) {
	return e.core.Resolve(request)
}

// Execute confines `bash -c <command>` and runs the provider's argv.
func (e *SandboxBashExecutor) Execute(spec shell.ShellExecSpec) (shell.ShellExecution, error) {
	return e.core.Execute(spec)
}

func (e *SandboxBashExecutor) pendingFacts() int { return e.core.PendingFacts() }

// SandboxMode is the configured default mode.
func (e *Sandboxed) SandboxMode() sandbox.SandboxMode { return e.mode }

func (e *Sandboxed) policyService() (*sandboxpolicy.SandboxPolicyService, error) {
	policy, ok := cordis.Get(e.ctx, sandboxpolicy.Key)
	if !ok || policy == nil {
		return nil, errors.New(e.Prefix + `: service "sandboxPolicy" is not available`)
	}
	return policy, nil
}

// Resolve stamps a complete per-call policy onto the spec. Tool calls supply
// the calling session's resolved mode and root; lower-level callers fall back
// to the deployment policy.
func (e *Sandboxed) Resolve(request shell.ShellExecRequest) (shell.ShellExecSpec, error) {
	spec, err := e.Local.Resolve(request)
	if err != nil {
		return spec, err
	}
	if request.SandboxPolicy != nil {
		policy := *request.SandboxPolicy
		spec.SandboxPolicy = &policy
		return spec, nil
	}
	service, err := e.policyService()
	if err != nil {
		return shell.ShellExecSpec{}, err
	}
	policy, err := service.Resolve(sandboxpolicy.SandboxPolicyRequest{})
	if err != nil {
		return shell.ShellExecSpec{}, err
	}
	spec.SandboxPolicy = &policy
	return spec, nil
}

// Execute implements shell.ShellExecutor.
func (e *Sandboxed) Execute(spec shell.ShellExecSpec) (shell.ShellExecution, error) {
	if spec.SandboxPolicy == nil {
		// DSH casts the resolved spec's policy; an unresolved spec falls back
		// to the deployment policy instead of running unconfined.
		service, err := e.policyService()
		if err != nil {
			return nil, err
		}
		policy, err := service.Resolve(sandboxpolicy.SandboxPolicyRequest{})
		if err != nil {
			return nil, err
		}
		spec.SandboxPolicy = &policy
	}
	policy := *spec.SandboxPolicy
	mode := policy.Mode
	if mode == sandbox.ModeDangerFullAccess {
		ex, err := e.Local.Execute(spec)
		if err != nil {
			return nil, err
		}
		return decorateResult(ex.(*bashlocal.Execution), func(result shell.ShellRunResult) (shell.ShellRunResult, error) {
			result.Sandbox = &shell.ShellSandboxInfo{Mode: mode, Denied: false}
			return result, nil
		}, nil), nil
	}
	var confinedMu sync.Mutex
	var confined *sandbox.ConfinedArgv
	// started is the wrap the spawned process actually used, installed
	// synchronously before ExecuteArgv returns.
	var started *sandbox.ConfinedArgv
	ex, err := e.Engine.ExecuteArgv(spec, nil, func(signal context.Context) ([]string, error) {
		prepared, err := e.confine(signal, spec, policy)
		if err != nil {
			return nil, err
		}
		if signal.Err() != nil {
			return nil, context.Cause(signal)
		}
		confinedMu.Lock()
		confined = &prepared
		confinedMu.Unlock()
		return prepared.Argv, nil
	}, func(process *bashlocal.Execution) {
		confinedMu.Lock()
		facts := confined
		confinedMu.Unlock()
		if facts == nil {
			return
		}
		started = facts
		runnerProgram := ""
		if len(facts.Argv) > 0 {
			runnerProgram = facts.Argv[0]
		}
		e.mu.Lock()
		e.facts[process] = processFacts{
			mode:               mode,
			enforcement:        facts.Enforcement,
			denialSignatures:   facts.DenialSignatures,
			runnerFailureRules: facts.RunnerFailureRules,
			runnerProgram:      runnerProgram,
			workdir:            spec.Workdir,
		}
		e.mu.Unlock()
	})
	if err != nil {
		return nil, err
	}
	return decorateResult(ex, func(result shell.ShellRunResult) (shell.ShellRunResult, error) {
		if started == nil {
			result.Sandbox = &shell.ShellSandboxInfo{Mode: mode, Denied: false}
			return result, nil
		}
		// Runner failure outranks denial because the command did not run.
		// Carry the matched fatal line, not an informational line that
		// preceded it.
		if failure := sandbox.ClassifyRunnerFailure(result.ExitCode, result.Stderr.Text, started.RunnerFailureRules); failure != nil {
			return shell.ShellRunResult{}, sandbox.NewSandboxUnavailableError(mode, failure.Detail)
		}
		result.Sandbox = &shell.ShellSandboxInfo{Mode: mode, Denied: ClassifyDenial(result, started.DenialSignatures), Enforcement: started.Enforcement}
		return result, nil
	}, func(err error) error {
		// An upstream abort remains cancellation even when it prevents spawn.
		if spec.Signal != nil && spec.Signal.Err() != nil {
			return context.Cause(spec.Signal)
		}
		if started != nil && len(started.Argv) > 0 && sandbox.IsRunnerSpawnFailure(err, started.Argv[0], spec.Workdir) {
			return sandbox.NewSandboxUnavailableError(mode, jsString(err))
		}
		return err
	}), nil
}

// onProcessDone stamps per-process sandbox facts before Done closes.
// Full-access processes have no facts; signal deaths are not denials.
func (e *Sandboxed) onProcessDone(proc *bashlocal.Execution, stderr string, providerRejected bool, providerErr error) {
	e.mu.Lock()
	facts, ok := e.facts[proc]
	delete(e.facts, proc)
	e.mu.Unlock()
	if !ok {
		return
	}
	// A provider rejection exposes no public failure stage. Attribute it to
	// the confinement runner only when the error independently names
	// argv[0]. Otherwise settled runner failure outranks denial-like
	// diagnostics.
	exitCode := proc.ExitCode()
	var runnerFailed bool
	if providerRejected {
		runnerFailed = sandbox.IsRunnerSpawnFailure(providerErr, facts.runnerProgram, facts.workdir)
	} else {
		runnerFailed = sandbox.ClassifyRunnerFailure(exitCode, stderr, facts.runnerFailureRules) != nil
	}
	info := &shell.ShellSandboxInfo{
		Mode:        facts.mode,
		Denied:      !runnerFailed && sandbox.MatchesSignature(exitCode, stderr, facts.denialSignatures),
		Enforcement: facts.enforcement,
	}
	if runnerFailed {
		info.RunnerFailed = &runnerFailed
	}
	proc.SetSandbox(info)
}

// PendingFacts is the number of retained per-process facts (DSH
// `processFacts.size`; test access).
func (e *Sandboxed) PendingFacts() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.facts)
}

// confine wraps the exact local argv via the `ctx.sandbox` provider.
// Provider errors propagate unchanged; the returned argv is handed directly
// to the local executor's subprocess path.
func (e *Sandboxed) confine(signal context.Context, spec shell.ShellExecSpec, policy sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
	provider, ok := cordis.Get(e.ctx, sandbox.Key)
	if !ok || provider == nil {
		return sandbox.ConfinedArgv{}, errors.New(e.Prefix + `: service "sandbox" is not available`)
	}
	return provider.Confine(signal, e.Argv(spec), policy)
}

// execution decorates a handle's foreground projection, memoized once. The
// embedded handle keeps its identity because the per-process facts key on
// the exact instance.
type execution struct {
	*bashlocal.Execution
	mapResult func(shell.ShellRunResult) (shell.ShellRunResult, error)
	mapError  func(error) error

	once   sync.Once
	result shell.ShellRunResult
	err    error
}

var _ shell.ShellExecution = (*execution)(nil)

func decorateResult(ex *bashlocal.Execution, mapResult func(shell.ShellRunResult) (shell.ShellRunResult, error), mapError func(error) error) *execution {
	return &execution{Execution: ex, mapResult: mapResult, mapError: mapError}
}

// Result implements shell.ShellExecution.
func (e *execution) Result() (shell.ShellRunResult, error) {
	e.once.Do(func() {
		result, err := e.Execution.Result()
		if err != nil {
			if e.mapError != nil {
				err = e.mapError(err)
			}
			e.err = err
			return
		}
		e.result, e.err = e.mapResult(result)
	})
	return e.result, e.err
}

// jsString is JS `String(error)`: `<Name>: <message>`.
func jsString(err error) string {
	name := "Error"
	if named, ok := err.(interface{ ErrorName() string }); ok {
		name = named.ErrorName()
	}
	return fmt.Sprintf("%s: %s", name, err.Error())
}

// Plugin mounts SandboxBashExecutor as `ctx.shell` (DSH default export).
type Plugin struct {
	// Executor is the mounted executor after Activate (Go-only test access).
	Executor *SandboxBashExecutor
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "SandboxBashExecutor" }

// Inject implements cordis.PluginInject.
func (*Plugin) Inject() []string {
	return []string{subprocess.ServiceName, sandbox.ServiceName, sandboxpolicy.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	executor, err := NewSandboxBashExecutor(ctx, &config)
	if err != nil {
		return err
	}
	if _, err := ctx.Provide(shell.Key, shell.ShellExecutor(executor)); err != nil {
		return err
	}
	p.Executor = executor
	return nil
}
