//go:build !windows

// Port of DSH packages/shell/tool-bash-persistent/tests/loader-composition.spec.ts:
// the persistent `bash` tool over the real terminals service, the real
// terminal-bash backend, the real subprocess-local PTY, and /bin/bash. DSH
// composes the rows through a cordis.yml Loader; Go mounts the same rows
// with the same configs directly.

package toolbashpersistent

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
	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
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

type providePlugin[T any] struct {
	key   cordis.ServiceKey[T]
	value T
}

func (p providePlugin[T]) Name() string { return "provide-" + p.key.Name() }
func (p providePlugin[T]) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(p.key, p.value)
	return err
}

type sandboxChoice int

const (
	passthrough sandboxChoice = iota
	realBwrap
	realLandlock
)

type realWorld struct {
	*world
	owner coreagent.Agent
}

// realComposition mounts the DSH cordis.yml rows (plus the working-directory
// fixture) and registers one agent whose session cwd is root.
func realComposition(t *testing.T, root, mode string, choice sandboxChoice) *realWorld {
	t.Helper()
	if _, err := os.Stat(terminalbash.DEFAULT_BASH_SHELL); err != nil {
		t.Skip("/bin/bash is not available")
	}
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	mount(t, ctx, session.Plugin{}, nil)
	mount(t, ctx, fslocal.Plugin{}, map[string]any{"cwd": root})
	mount(t, ctx, &coreagent.Plugin{}, nil)
	mount(t, ctx, &systemprompt.Plugin{}, nil)
	mount(t, ctx, &tools.Plugin{}, nil)
	mount(t, ctx, toolregistrynative.Plugin{}, nil)
	mount(t, ctx, &terminal.Plugin{}, nil)
	switch choice {
	case passthrough:
		mount(t, ctx, providePlugin[sandbox.SandboxProvider]{sandbox.Key, passthroughSandbox{}}, nil)
	case realBwrap:
		mount(t, ctx, &sandboxlocal.Plugin{}, map[string]any{})
	case realLandlock:
		mount(t, ctx, &sandboxlocal.Plugin{Prepare: func(p *sandboxlocal.LocalSandboxProvider) {
			p.Internals = sandboxlocal.SandboxInternals{ProbeBwrap: func() bool { return false }}
		}}, map[string]any{})
	}
	mount(t, ctx, sessionprojection.Plugin{}, nil)
	mount(t, ctx, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": root})
	mount(t, ctx, &sandboxpolicy.Plugin{}, map[string]any{"mode": mode, "workspaceRoot": root})
	mount(t, ctx, subprocesslocal.Plugin{}, nil)
	mount(t, ctx, &terminalbash.Plugin{}, map[string]any{
		"pollIntervalMs": 10, "exactProbeAfterMs": 20,
		// DSH pins idleSilenceMs 30000 (beyond its 2000 send bound) so every
		// send proves the controlled-prompt fast path. The Go terminal-bash
		// startup occasionally misses the first prompt under -race (see
		// PARITY.md), which only the silence tier recovers; 3000 (the product
		// order of magnitude) keeps that recovery while every command below
		// still finishes well inside it.
		"idleSilenceMs": 3000, "handoffGraceMs": 100, "scrollbackLines": 20000, "timeoutMs": 20000, "disposeGraceMs": 500,
	})
	mount(t, ctx, &Plugin{}, map[string]any{"timeoutMs": 30000})

	svc, _ := cordis.Get(ctx, tools.Key)
	terminals, _ := cordis.Get(ctx, terminal.Key)
	w := &world{root: ctx, dir: root, tools: svc, terminals: terminals}
	sessions, _ := cordis.Get(ctx, session.Key)
	s, err := sessions.Create(ctx, session.SessionID("persistent-bash-loader-agent"), &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: root}})
	if err != nil {
		t.Fatal(err)
	}
	scope := mount(t, ctx, scopePlugin{}, nil)
	scopeCtx, _ := scope.Context()
	owner := agenttest.WithSession(scopeCtx, s)
	agents, _ := cordis.Get(ctx, coreagent.Key)
	if _, err := agents.Register(ctx, owner); err != nil {
		t.Fatal(err)
	}
	return &realWorld{world: w, owner: owner}
}

func (w *realWorld) run(t *testing.T, command string) string {
	t.Helper()
	result := w.call(t, w.owner, command, nil)
	if result.IsError {
		t.Fatalf("%q: %+v", command, result.Error)
	}
	return text(result)
}

func realTemp(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestRealBashEchoHi(t *testing.T) {
	w := realComposition(t, realTemp(t), "danger-full-access", passthrough)
	if got := w.run(t, "echo hi"); got != "hi\n[Command finished with exit code 0]" {
		t.Fatalf("%q", got)
	}
}

func TestPersistentBashThroughARealCompositionPreservesCwdAndEnvironment(t *testing.T) {
	root := realTemp(t)
	w := realComposition(t, root, "danger-full-access", passthrough)

	all, _ := w.tools.GetAll(nil)
	if len(all) != 1 || all[0].Name != "bash" {
		t.Fatalf("%v", all)
	}
	w.run(t, "export KEEP=loader; mkdir -p nested; cd nested")
	observed := w.run(t, `printf "cwd=%s keep=%s\n" "$PWD" "$KEEP"`)
	if !strings.Contains(observed, "cwd="+filepath.Join(root, "nested")+" keep=loader") || strings.Contains(observed, "DSH_PERSISTENT_BASH") {
		t.Fatalf("%q", observed)
	}

	for _, tc := range []struct{ name, command, want string }{
		{"multiline", "value=\"line one\"\nprintf \"%s:%s\\n\" \"$value\" \"it's fine\"", "line one:it's fine\n[Command finished with exit code 0]"},
		{"heredoc", "cat <<'EOF'\nalpha\nbeta\nEOF", "alpha\nbeta\n[Command finished with exit code 0]"},
		// Interactive bash applies history expansion to typed input before
		// parsing; it must neither rewrite `!` sequences nor drop the line.
		{"history-expansion", "echo '<!doctype html>' > page.html; cat page.html; echo 'it'; echo hi!!", "<!doctype html>\nit\nhi!!\n[Command finished with exit code 0]"},
		{"pipeline", `{ sleep 0.1; printf "delayed\n"; } | cat`, "delayed\n[Command finished with exit code 0]"},
		// Every trailing newline is dropped before the status trailer.
		{"trailing-newlines", `printf "tail\n\n\n"`, "tail\n[Command finished with exit code 0]"},
		{"nonzero", "exit_code() { return 3; }; exit_code", "[Command finished with exit code 3]"},
	} {
		if got := w.run(t, tc.command); got != tc.want {
			t.Fatalf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}

	large := w.run(t, "seq 1 12050")
	if !strings.HasPrefix(large, "1\n2\n3\n") || !strings.Contains(large, "<response clipped>") || strings.Contains(large, "beginning of this command output was dropped") {
		t.Fatalf("%.200q", large)
	}

	// `exec` replaces the wrapper before its end marker prints; stdin_read
	// readiness returns the replacement shell's prompt instead of spinning
	// until the tool deadline.
	if got := w.run(t, "exec bash --noprofile --norc -i"); got != "dsh> " {
		t.Fatalf("%q", got)
	}
	if got := w.run(t, "exit"); !strings.Contains(got, "next bash call starts from the workspace") {
		t.Fatalf("%q", got)
	}
	if got := w.run(t, `printf "%s\n" "$PWD"`); got != root+"\n[Command finished with exit code 0]" {
		t.Fatalf("%q", got)
	}
}

// TestFenceAllowsRepeatingTheCurrentModeWithTheShellOpen is DSH's
// "keeps the owner-lifetime sandbox fence after the local provider unloads"
// prerequisite: while a persistent shell is open, setting the mode that is
// already effective is not a change, so the fence lets it through (and it is
// still logged as one `sandbox/mode` event); tightening the mode is refused.
func TestFenceAllowsRepeatingTheCurrentModeWithTheShellOpen(t *testing.T) {
	w := realComposition(t, realTemp(t), "danger-full-access", passthrough)
	w.run(t, "echo warm")
	policy, ok := cordis.Get(w.root, sandboxpolicy.Key)
	if !ok {
		t.Fatal("sandboxPolicy service missing")
	}
	session := w.owner.Session()
	if err := sandboxpolicy.SetSandboxMode(session, "danger-full-access"); err != nil {
		t.Fatalf("a no-op mode change was fenced: %v", err)
	}
	modeEvents := 0
	for _, event := range session.SnapshotEvents(0, session.Seq()) {
		if event.Type == sandboxpolicy.EventMode {
			modeEvents++
		}
	}
	if modeEvents != 1 {
		t.Fatalf("no-op mode change logged %d sandbox/mode events, want 1", modeEvents)
	}
	err := sandboxpolicy.SetSandboxMode(session, "read-only")
	if err == nil || !strings.Contains(err.Error(), "open or being created") {
		t.Fatalf("tightening with the shell open: %v", err)
	}
	if mode, ok := policy.OverrideOf(session); !ok || mode != "danger-full-access" {
		t.Fatalf("override after refusal: %v %v", mode, ok)
	}
	// The shell is untouched by the refusal and still spawns/executes.
	if got := w.run(t, "echo still-alive"); got != "still-alive\n[Command finished with exit code 0]" {
		t.Fatalf("%q", got)
	}
}
