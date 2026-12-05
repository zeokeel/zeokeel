// Port of DSH packages/terminal/terminal-bash/tests/index.spec.ts (selected
// cases). DSH injects duck-typed LocalPtySession stubs; Go drives the real
// LocalPtySession over the fake terminal instead.

package terminalbash

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	pwshlocal "github.com/zeokeel/zeokeel/packages/shell/pwsh-local"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

type emptySandbox struct{}

func (emptySandbox) Confine(context.Context, []string, sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
	return sandbox.ConfinedArgv{Argv: []string{}, Enforcement: "full"}, nil
}

type sandboxPlugin struct{ provider sandbox.SandboxProvider }

func (sandboxPlugin) Name() string { return "test-sandbox" }
func (p sandboxPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(sandbox.Key, p.provider)
	return err
}

func backendWorld(t *testing.T, mode string, provider sandbox.SandboxProvider) cordis.Context {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{sessionprojection.Plugin{}, nil},
		{&sandboxpolicy.Plugin{}, map[string]any{"mode": mode, "workspaceRoot": "/tmp"}},
	} {
		fiber, err := root.Plugin(step.plugin, step.config)
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if provider != nil {
		if _, err := root.Plugin(sandboxPlugin{provider}, nil); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func backendSpec(ctx cordis.Context, signal context.Context) terminal.TerminalBackendSpawnSpec {
	cwd := "/tmp"
	return terminal.TerminalBackendSpawnSpec{
		TerminalSpawnRequest: terminal.TerminalSpawnRequest{Type: "shell", Cwd: &cwd},
		SessionID:            "pty-1",
		Owner:                agenttest.New(ctx, "agent", ""),
		Signal:               signal,
	}
}

func backendConfig(mutate func(*Config)) ResolvedConfig {
	return sessionConfig(func(c *Config) {
		c.ShellArgs = DEFAULT_BASH_ARGS
		if mutate != nil {
			mutate(c)
		}
	})
}

func TestRejectsPreAbortedSetupAndEmptySandboxArgv(t *testing.T) {
	ctx := backendWorld(t, "read-only", emptySandbox{})
	backend := NewBashTerminalBackend(ctx, backendConfig(nil))
	backend.SpawnTerminal = func(subprocess.TerminalSpawnSpec) (subprocess.TerminalHandle, error) {
		t.Fatal("terminal allocated")
		return nil, nil
	}
	signal, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("spawn aborted")
	cancel(reason)
	if _, err := backend.Spawn(backendSpec(ctx, signal)); err != reason {
		t.Fatalf("aborted: %v", err)
	}
	_, err := backend.Spawn(backendSpec(ctx, nil))
	var serr *subprocess.SubprocessError
	if !errors.As(err, &serr) || serr.Code != subprocess.CodeInvalidArgv || !strings.Contains(err.Error(), "empty argv") {
		t.Fatalf("empty argv: %v", err)
	}
}

func TestAwaitsTerminalCleanupWhenSessionConstructionFails(t *testing.T) {
	ctx := backendWorld(t, "danger-full-access", nil)
	term := newFakeTerminal()
	failure := errors.New("terminal emulator unavailable")
	backend := NewBashTerminalBackend(ctx, backendConfig(nil))
	backend.SpawnTerminal = func(subprocess.TerminalSpawnSpec) (subprocess.TerminalHandle, error) { return term, nil }
	backend.CreateSession = func(subprocess.TerminalHandle, ResolvedConfig) (*LocalPtySession, error) { return nil, failure }
	if _, err := backend.Spawn(backendSpec(ctx, nil)); err != failure {
		t.Fatalf("got %v", err)
	}
	if len(term.kills) != 1 {
		t.Fatalf("kills %v", term.kills)
	}
}

func TestClosesFailedStartupAndAggregatesCleanupFailure(t *testing.T) {
	ctx := backendWorld(t, "danger-full-access", nil)
	backend := NewBashTerminalBackend(ctx, backendConfig(nil))
	var term *fakeTerminal
	backend.SpawnTerminal = func(subprocess.TerminalSpawnSpec) (subprocess.TerminalHandle, error) {
		term = newFakeTerminal()
		// The shell exits once the startup send is live.
		term.inspectFn = func() (*subprocess.TerminalForeground, error) {
			go func() { one := 1; term.emitExit(&one, "") }()
			return nil, nil
		}
		return term, nil
	}
	_, err := backend.Spawn(backendSpec(ctx, nil))
	if code, _ := dsherror.CodeOf(err); code != string(terminal.STARTUP_EXITED) || !strings.Contains(err.Error(), "PTY shell exited during startup") {
		t.Fatalf("startup exit: %v", err)
	}

	cleanupFailure := errors.New("cleanup failed")
	backend.SpawnTerminal = func(subprocess.TerminalSpawnSpec) (subprocess.TerminalHandle, error) {
		term = newFakeTerminal()
		term.terminateError = cleanupFailure
		return term, nil
	}
	_, err = backend.Spawn(backendSpec(ctx, nil))
	var cerr *terminal.TerminalBackendCleanupError
	if !errors.As(err, &cerr) {
		t.Fatalf("aggregate: %v", err)
	}
	if code, _ := dsherror.CodeOf(cerr.SpawnError); code != string(terminal.STARTUP_TIMEOUT) || !errors.Is(cerr.CleanupError, cleanupFailure) {
		t.Fatalf("aggregate parts: %v / %v", cerr.SpawnError, cerr.CleanupError)
	}
	term.mu.Lock()
	term.terminateError = nil
	term.mu.Unlock()
	_ = term.Terminate()
}

func TestBootstrapsPwshThroughThePromptFunctionAndScrubsBashOnlyEnv(t *testing.T) {
	ctx := backendWorld(t, "danger-full-access", nil)
	backend := NewBashTerminalBackend(ctx, backendConfig(func(c *Config) { c.ShellDialect, c.ShellPath, c.TimeoutMs = "pwsh", "pwsh", 2000 }))
	var spawned subprocess.TerminalSpawnSpec
	term := newFakeTerminal()
	term.writeFn = func(data string) error {
		term.mu.Lock()
		term.writes = append(term.writes, data)
		term.mu.Unlock()
		go term.emitData("setup-echo \x1b]133;D;0\x07dsh> ")
		return nil
	}
	backend.SpawnTerminal = func(spec subprocess.TerminalSpawnSpec) (subprocess.TerminalHandle, error) {
		spawned = spec
		return term, nil
	}
	session, err := backend.Spawn(backendSpec(ctx, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close("test")
	if writes := term.snapshotWrites(); len(writes) != 1 || writes[0] != pwshlocal.ENCODING_PREAMBLE+PWSH_PROMPT_SETUP+"\r" {
		t.Fatalf("writes %q", writes)
	}
	if session.Motd() != "setup-echo dsh> " {
		t.Fatalf("motd %q", session.Motd())
	}
	env := spawned.Env
	if env["TERM"] != "dumb" || env["NO_COLOR"] != "1" || env["DSH_SHELL"] != "1" || env["DSH_SESSION_ID"] != "agent" || env["DSH_PTY_SESSION_ID"] != "pty-1" {
		t.Fatalf("env %v", env)
	}
	if _, ok := env["PS1"]; ok {
		t.Fatal("PS1 set for pwsh")
	}
	if _, ok := env["PROMPT_COMMAND"]; ok {
		t.Fatal("PROMPT_COMMAND set for pwsh")
	}
	if spawned.TerminalType != "dumb" || spawned.GraceMs != 20 || spawned.Rows != 24 || spawned.Cols != 80 || spawned.Cwd != "/tmp" {
		t.Fatalf("spec %+v", spawned)
	}
}

func TestBashChildEnvironment(t *testing.T) {
	ctx := backendWorld(t, "danger-full-access", nil)
	env := childEnvironment(backendSpec(ctx, nil), DialectBash)
	if env["PS1"] != "dsh> " || env["PROMPT_COMMAND"] != `printf "\033]133;D;%s\007" "$?"; PS1='dsh> '` || env["BASH_SILENCE_DEPRECATION_WARNING"] != "1" || env["PAGER"] != "cat" || env["GIT_PAGER"] != "cat" {
		t.Fatalf("env %v", env)
	}
	if _, ok := env["NO_COLOR"]; ok {
		t.Fatal("NO_COLOR set for bash")
	}
}

func TestBoundsAllPwshStartupRetriesWithOneDeadline(t *testing.T) {
	ctx := backendWorld(t, "danger-full-access", nil)
	// Silence settles each send as inferred_idle; the absolute deadline
	// (timeoutMs) rejects the startup and cancels the live send.
	backend := NewBashTerminalBackend(ctx, backendConfig(func(c *Config) {
		c.ShellDialect, c.ShellPath, c.IdleSilenceMs, c.TimeoutMs = "pwsh", "pwsh", 20, 300
	}))
	term := newFakeTerminal()
	term.setPgid(nil)
	term.writeFn = func(string) error { go term.emitData("echo"); return nil }
	backend.SpawnTerminal = func(subprocess.TerminalSpawnSpec) (subprocess.TerminalHandle, error) { return term, nil }
	started := time.Now()
	_, err := backend.Spawn(backendSpec(ctx, nil))
	if code, _ := dsherror.CodeOf(err); code != string(terminal.STARTUP_TIMEOUT) {
		t.Fatalf("got %v", err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("deadline not bounded: %v", elapsed)
	}
}
