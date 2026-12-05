//go:build !windows

// Port of DSH packages/experimental/tool-terminal/tests/loader-composition.spec.ts:
// the terminal tools over the real terminals service, the real terminal-bash
// backend, the real subprocess-local PTY and /bin/bash. DSH composes the rows
// through a cordis.yml Loader; Go mounts the same rows with the same configs
// directly (the bundle composition test in terminal-bundle goes through the
// Loader).

package toolterminal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
	terminalbash "github.com/zeokeel/zeokeel/packages/terminal/terminal-bash"
)

// passthroughSandbox is DSH PassthroughSandbox.
type passthroughSandbox struct{}

func (passthroughSandbox) Confine(_ context.Context, argv []string, _ sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
	return sandbox.ConfinedArgv{Argv: append([]string{}, argv...), Enforcement: "full"}, nil
}

type provideSandbox struct{}

func (provideSandbox) Name() string { return "test-sandbox" }
func (provideSandbox) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(sandbox.Key, sandbox.SandboxProvider(passthroughSandbox{}))
	return err
}

func TestBootsTheRowsAndPreservesShellStateAcrossRealToolCalls(t *testing.T) {
	if _, err := os.Stat(terminalbash.DEFAULT_BASH_SHELL); err != nil {
		t.Skip("/bin/bash is not available")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	mount(t, ctx, session.Plugin{}, nil)
	mount(t, ctx, fslocal.Plugin{}, map[string]any{"cwd": root})
	mount(t, ctx, sessionprojection.Plugin{}, nil)
	mount(t, ctx, &coreagent.Plugin{}, nil)
	mount(t, ctx, &systemprompt.Plugin{}, nil)
	mount(t, ctx, &tools.Plugin{}, nil)
	mount(t, ctx, toolregistrynative.Plugin{}, nil)
	mount(t, ctx, &terminal.Plugin{}, nil)
	mount(t, ctx, provideSandbox{}, nil)
	mount(t, ctx, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": root})
	mount(t, ctx, &sandboxpolicy.Plugin{}, map[string]any{"mode": "danger-full-access", "workspaceRoot": root})
	mount(t, ctx, subprocesslocal.Plugin{}, nil)
	mount(t, ctx, &terminalbash.Plugin{}, map[string]any{
		// DSH's spec uses timeoutMs 2000; the race detector on a loaded runner
		// can spend longer than that starting bash, so the bound is wider here.
		"pollIntervalMs": 10, "exactProbeAfterMs": 20, "idleSilenceMs": 250, "handoffGraceMs": 250, "timeoutMs": 10000, "disposeGraceMs": 500,
	})
	mount(t, ctx, &Plugin{}, nil)

	owner := agenttest.New(ctx, "pty-loader-agent", "")
	agents, _ := cordis.Get(ctx, coreagent.Key)
	if _, err := agents.Register(ctx, owner); err != nil {
		t.Fatal(err)
	}
	spawn := call(t, ctx, "terminal_open", map[string]any{"type": "shell", "name": "main", "cwd": root}, owner)
	if !strings.Contains(text(spawn), "started terminal session pty-1 (main)") {
		t.Fatalf("%q", text(spawn))
	}
	call(t, ctx, "terminal_send", map[string]any{"sessionId": "pty-1", "text": "export KEEP=loader; cd /"}, owner)
	read := call(t, ctx, "terminal_send", map[string]any{"sessionId": "pty-1", "text": `printf "cwd=%s keep=%s\n" "$PWD" "$KEEP"`}, owner)
	if !strings.Contains(text(read), "cwd=/ keep=loader") {
		t.Fatalf("%q", text(read))
	}
	terminals, _ := cordis.Get(ctx, terminal.Key)
	if listed := terminals.List(owner); len(listed) != 1 {
		t.Fatalf("%+v", listed)
	}
}
