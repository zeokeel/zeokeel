// Port of DSH packages/terminal/terminal-bash/src/index.ts.
//
// Persistent shell PTY backend over the subprocess terminal primitive, shared
// sandbox policy, bounded output, and provider-owned session cleanup.

package terminalbash

import (
	"context"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	pwshlocal "github.com/zeokeel/zeokeel/packages/shell/pwsh-local"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "terminal-bash"

// childEnvironment is the deliberate terminal-specific overrides layered
// after the subprocess provider's own scrubbed ambient base.
func childEnvironment(spec terminal.TerminalBackendSpawnSpec, dialect ShellDialect) map[string]string {
	env := map[string]string{
		"TERM":               "dumb",
		"PAGER":              "cat",
		"GIT_PAGER":          "cat",
		"DSH_SHELL":          "1",
		"DSH_SESSION_ID":     string(spec.Owner.ID()),
		"DSH_PTY_SESSION_ID": spec.SessionID,
	}
	if dialect == DialectPwsh {
		// pwsh ignores PS1/PROMPT_COMMAND; its prompt is installed by the
		// startup bootstrap instead, and NO_COLOR keeps the renderer quiet.
		env["NO_COLOR"] = "1"
		return env
	}
	env["PS1"] = CONTROLLED_PROMPT
	// Re-asserting PS1 after the marker keeps prompt readiness working when a
	// command overwrote the shell variable: bash runs PROMPT_COMMAND before
	// rendering each prompt, so an override never survives to the next prompt.
	env["PROMPT_COMMAND"] = `printf "\033]133;D;%s\007" "$?"; PS1='` + CONTROLLED_PROMPT + `'`
	env["BASH_SILENCE_DEPRECATION_WARNING"] = "1"
	return env
}

// PWSH_PROMPT_SETUP is the pwsh prompt function that emits the shared OSC
// `133;D;` + BEL marker before every prompt, mirroring bash's
// PROMPT_COMMAND. `[char]27`/`[char]7` build the control bytes at runtime
// because raw ESC characters in submitted input are unreliable under
// PSReadLine.
const PWSH_PROMPT_SETUP = "function prompt { [Console]::Write([char]27 + ']133;D;' + [int]$LASTEXITCODE + [char]7); '" + CONTROLLED_PROMPT + "' }"

// startupTimeout is the startup deadline failure shared by both dialects.
func startupTimeout() error {
	return terminal.NewTerminalError("PTY shell did not reach readiness before startup timeout", terminal.STARTUP_TIMEOUT, nil)
}

func spawnArgv(ctx cordis.Context, config ResolvedConfig, policy sandbox.SandboxExecutionPolicy, signal context.Context) ([]string, error) {
	argv := append([]string{config.ShellPath}, config.ShellArgs...)
	if policy.Mode == sandbox.ModeDangerFullAccess {
		return argv, nil
	}
	provider, ok := cordis.Get(ctx, sandbox.Key)
	if !ok || provider == nil {
		return nil, terminal.NewTerminalError(`terminal-bash: sandbox mode "`+policy.Mode+`" requires a ctx.sandbox provider in the execution world`, terminal.NO_SANDBOX, nil)
	}
	if signal == nil {
		signal = context.Background()
	}
	confined, err := provider.Confine(signal, argv, policy)
	if err != nil {
		return nil, err
	}
	return confined.Argv, nil
}

func aborted(signal context.Context) error {
	if signal != nil && signal.Err() != nil {
		return context.Cause(signal)
	}
	return nil
}

// startupSession runs the dialect startup, raced against the caller's abort
// and (pwsh) one absolute deadline.
func startupSession(session *LocalPtySession, dialect ShellDialect, timeoutMs float64, signal context.Context) error {
	if err := aborted(signal); err != nil {
		return err
	}
	var (
		opMu             sync.Mutex
		startupOperation terminal.TerminalSendOperation
	)
	start := func() error {
		if dialect != DialectPwsh {
			return session.Initialize(signal)
		}
		// pwsh cannot install its prompt from the environment. Write the
		// prompt function through the session, pin UTF-8 output before user
		// input, and accept only backend stdin_read evidence; echoed setup
		// source containing the printable prompt is not readiness. Follow-up
		// sends bridge silence settlements during startup, while one absolute
		// deadline bounds them.
		viewport := ""
		for {
			first := viewport == ""
			request := terminal.TerminalSendRequest{Signal: signal}
			if first {
				request.Text = pwshlocal.ENCODING_PREAMBLE + PWSH_PROMPT_SETUP
				request.Submit = true
			}
			operation, err := session.StartSend(request)
			if err != nil {
				return err
			}
			opMu.Lock()
			startupOperation = operation
			opMu.Unlock()
			result, err := operation.Done()
			if err != nil {
				return err
			}
			if result.WaitReason == terminal.WaitSessionExit {
				return terminal.NewTerminalError("PTY shell exited during startup", terminal.STARTUP_EXITED, nil)
			}
			if result.WaitReason == terminal.WaitTimeout {
				return startupTimeout()
			}
			viewport = result.Viewport
			if result.WaitReason == terminal.WaitStdinRead {
				break
			}
		}
		session.SetMotd(viewport)
		return nil
	}
	done := make(chan error, 1)
	go func() { done <- start() }()
	var abortCh <-chan struct{}
	if signal != nil {
		abortCh = signal.Done()
	}
	var deadline <-chan time.Time
	if dialect == DialectPwsh {
		timer := time.NewTimer(millis(timeoutMs))
		defer timer.Stop()
		deadline = timer.C
	}
	select {
	case err := <-done:
		return err
	case <-abortCh:
		return context.Cause(signal)
	case <-deadline:
		opMu.Lock()
		operation := startupOperation
		opMu.Unlock()
		// The timed-out startup is closed next (rejectAfterStartupCleanup).
		// DSH's cancel interrupts only after awaiting the in-flight write, so
		// that close has already marked the session closing; mark it here so
		// the interrupt goroutine cannot record a SIGINT failure as a
		// transport failure ahead of the close.
		session.markClosing()
		if operation != nil {
			operation.Cancel()
		}
		return startupTimeout()
	}
}

// rejectAfterStartupCleanup rejects a failed startup only after its
// unpublished resources reach quiescence.
func rejectAfterStartupCleanup(err error, cleanup func() error) error {
	if cleanupErr := cleanup(); cleanupErr != nil {
		return terminal.NewTerminalBackendCleanupError(err, cleanupErr)
	}
	return err
}

// BashTerminalBackend is the local shell backend registered under the
// configured type.
type BashTerminalBackend struct {
	ctx    cordis.Context
	config ResolvedConfig
	// SpawnTerminal defaults to ctx.subprocess.SpawnTerminal (test seam).
	SpawnTerminal func(spec subprocess.TerminalSpawnSpec) (subprocess.TerminalHandle, error)
	// CreateSession defaults to NewLocalPtySession (test seam).
	CreateSession func(handle subprocess.TerminalHandle, config ResolvedConfig) (*LocalPtySession, error)
}

var _ terminal.TerminalBackend = (*BashTerminalBackend)(nil)

// NewBashTerminalBackend builds the backend (DSH constructor).
func NewBashTerminalBackend(ctx cordis.Context, config ResolvedConfig) *BashTerminalBackend {
	return &BashTerminalBackend{
		ctx:    ctx,
		config: config,
		SpawnTerminal: func(spec subprocess.TerminalSpawnSpec) (subprocess.TerminalHandle, error) {
			runtime, ok := cordis.Get(ctx, subprocess.Key)
			if !ok || runtime == nil {
				return nil, subprocess.NewSubprocessError("terminal-bash: subprocess runtime unavailable", subprocess.CodeSpawnFailed, nil)
			}
			return runtime.SpawnTerminal(spec)
		},
		CreateSession: func(handle subprocess.TerminalHandle, config ResolvedConfig) (*LocalPtySession, error) {
			return NewLocalPtySession(handle, config), nil
		},
	}
}

// Type implements terminal.TerminalBackend.
func (b *BashTerminalBackend) Type() string { return b.config.BackendType }

// Spawn implements terminal.TerminalBackend.
func (b *BashTerminalBackend) Spawn(spec terminal.TerminalBackendSpawnSpec) (terminal.TerminalBackendSession, error) {
	if err := aborted(spec.Signal); err != nil {
		return nil, err
	}
	// DSH ensureSandboxModeFence: once this owner spawns, a sandbox-mode change
	// is refused until every persistent terminal session for it is closed.
	if err := b.ensureSandboxModeFence(spec.Owner); err != nil {
		return nil, err
	}
	policyService, ok := cordis.Get(b.ctx, sandboxpolicy.Key)
	if !ok || policyService == nil {
		return nil, terminal.NewTerminalError("terminal-bash: sandboxPolicy service unavailable", terminal.NO_SANDBOX, nil)
	}
	policy, err := policyService.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: spec.Owner.Session()})
	if err != nil {
		return nil, err
	}
	argv, err := spawnArgv(b.ctx, b.config, policy, spec.Signal)
	if err != nil {
		return nil, err
	}
	if err := aborted(spec.Signal); err != nil {
		return nil, err
	}
	if len(argv) == 0 || argv[0] == "" {
		return nil, subprocess.NewSubprocessError("terminal-bash: sandbox returned empty argv", subprocess.CodeInvalidArgv, nil)
	}
	cwd := ""
	if spec.Cwd != nil {
		cwd = *spec.Cwd
	} else {
		wd, ok := cordis.Get(b.ctx, workingdirectory.Key)
		if !ok || wd == nil {
			return nil, terminal.NewTerminalError("terminal-bash: workingDirectory service unavailable", terminal.NO_SANDBOX, nil)
		}
		signal := spec.Signal
		if signal == nil {
			signal = context.Background()
		}
		if cwd, err = wd.Ensure(signal, spec.Owner); err != nil {
			return nil, err
		}
	}
	handle, err := b.SpawnTerminal(subprocess.TerminalSpawnSpec{
		Argv:         argv,
		Cwd:          cwd,
		Env:          childEnvironment(spec, b.config.ShellDialect),
		Rows:         int(b.config.Rows),
		Cols:         int(b.config.Cols),
		TerminalType: "dumb",
		GraceMs:      b.config.DisposeGraceMs,
		Signal:       spec.Signal,
	})
	if err != nil {
		return nil, err
	}
	session, err := b.CreateSession(handle, b.config)
	if err != nil {
		return nil, rejectAfterStartupCleanup(err, handle.Terminate)
	}
	if err := startupSession(session, b.config.ShellDialect, b.config.TimeoutMs, spec.Signal); err != nil {
		return nil, rejectAfterStartupCleanup(err, func() error { return session.Close("PTY startup failed") })
	}
	return session, nil
}

// Plugin registers the local PTY backend.
type Plugin struct {
	// Backend is the registered backend (set by Activate).
	Backend *BashTerminalBackend
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.PluginInject: terminal registry, shared
// confinement policy, process substrate, and working directory.
func (*Plugin) Inject() []string {
	return []string{terminal.ServiceName, sandboxpolicy.ServiceName, subprocess.ServiceName, workingdirectory.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	resolved := ResolveConfig(config)
	if err := ValidateConfig(resolved); err != nil {
		return err
	}
	terminals, ok := cordis.Get(ctx, terminal.Key)
	if !ok || terminals == nil {
		return terminal.NewTerminalError("terminal-bash: terminals service unavailable", terminal.NO_BACKEND, nil)
	}
	backend := NewBashTerminalBackend(ctx, resolved)
	if _, err := terminals.RegisterBackend(ctx, backend); err != nil {
		return err
	}
	p.Backend = backend
	return nil
}
