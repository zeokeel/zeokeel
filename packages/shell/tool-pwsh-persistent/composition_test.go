// Port of DSH packages/shell/tool-pwsh-persistent/tests/loader-composition.spec.ts:
// the persistent `pwsh` tool over the real terminals service, the real
// terminal-bash backend in the pwsh dialect, and the real subprocess-local
// PTY. DSH composes the rows through a cordis.yml Loader; Go mounts the same
// rows with the same configs directly. Skipped when pwsh cannot run, as in
// DSH (`describe.skipIf(!hasPwsh)`); the ReadinessTimeline diagnostics that
// DSH prints on failure are not ported.

package toolpwshpersistent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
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
	pwshlocal "github.com/zeokeel/zeokeel/packages/shell/pwsh-local"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
	terminalbash "github.com/zeokeel/zeokeel/packages/terminal/terminal-bash"
)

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

// settleRecorder records why every send settled (DSH spies on startSend).
type settleRecorder struct {
	terminalsAPI
	mu      sync.Mutex
	reasons []terminal.TerminalWaitReason
}

type recordedOperation struct {
	terminal.TerminalSendOperation
	recorder *settleRecorder
}

func (o recordedOperation) Done() (terminal.TerminalSendResult, error) {
	result, err := o.TerminalSendOperation.Done()
	if err == nil {
		o.recorder.mu.Lock()
		o.recorder.reasons = append(o.recorder.reasons, result.WaitReason)
		o.recorder.mu.Unlock()
	}
	return result, err
}

func (r *settleRecorder) StartSend(owner coreagent.Agent, id terminal.TerminalSessionID, request terminal.TerminalSendRequest) (terminal.TerminalSendOperation, error) {
	operation, err := r.terminalsAPI.StartSend(owner, id, request)
	if err != nil {
		return nil, err
	}
	return recordedOperation{operation, r}, nil
}

func pwshUsable(t *testing.T) string {
	t.Helper()
	path := pwshlocal.ResolvePwshPath("", nil, "")
	if err := exec.Command(path, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", "$true").Run(); err != nil {
		t.Skipf("pwsh is not runnable here (%s): %v", path, err)
	}
	return path
}

func TestPersistentPwshThroughARealCompositionPreservesCwdAndEnvironment(t *testing.T) {
	pwshUsable(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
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
	mount(t, ctx, providePlugin[sandbox.SandboxProvider]{sandbox.Key, passthroughSandbox{}}, nil)
	mount(t, ctx, sessionprojection.Plugin{}, nil)
	mount(t, ctx, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": root})
	mount(t, ctx, &sandboxpolicy.Plugin{}, map[string]any{"mode": "danger-full-access", "workspaceRoot": root})
	mount(t, ctx, subprocesslocal.Plugin{}, nil)
	mount(t, ctx, &terminalbash.Plugin{}, map[string]any{
		"shellDialect": "pwsh", "pollIntervalMs": 10, "exactProbeAfterMs": 20, "handoffGraceMs": 300,
		"scrollbackLines": 20000, "timeoutMs": 300000, "disposeGraceMs": 500,
	})
	var recorder *settleRecorder
	mount(t, ctx, &Plugin{wrapTerminals: func(inner terminalsAPI) terminalsAPI {
		recorder = &settleRecorder{terminalsAPI: inner}
		return recorder
	}}, map[string]any{"timeoutMs": 300000})

	svc, _ := cordis.Get(ctx, tools.Key)
	terminals, _ := cordis.Get(ctx, terminal.Key)
	w := &world{root: ctx, dir: root, tools: svc, terminals: terminals}
	sessions, _ := cordis.Get(ctx, session.Key)
	s, err := sessions.Create(ctx, session.SessionID("persistent-pwsh-loader-agent"), &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: root}})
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
	run := func(command string) string {
		t.Helper()
		result := w.call(t, owner, command, nil)
		if result.IsError {
			t.Fatalf("%q: %+v", command, result.Error)
		}
		return text(result)
	}

	all, _ := svc.GetAll(nil)
	if len(all) != 1 || all[0].Name != "pwsh" {
		t.Fatalf("%v", all)
	}
	run(`$env:KEEP = "loader"; New-Item -ItemType Directory -Force -Path nested | Out-Null; Set-Location nested`)
	want := "cwd=" + filepath.Join(root, "nested") + " keep=loader"
	if observed := run(`Write-Output "cwd=$PWD keep=$env:KEEP"`); !strings.Contains(observed, want) || strings.Contains(observed, "DSH_PERSISTENT_PWSH") {
		t.Fatalf("%q", observed)
	}
	if got := run("$value = \"line one\"\nWrite-Output \"${value}:it's fine\""); got != "line one:it's fine" {
		t.Fatalf("%q", got)
	}
	if got := run("$h = @'\nalpha\nbeta\n'@\nWrite-Output $h"); got != "alpha\nbeta" {
		t.Fatalf("%q", got)
	}
	large := run("1..12050 | ForEach-Object { $_ }")
	if !strings.HasPrefix(large, "1\n2\n3\n") || !strings.Contains(large, "<response clipped>") || strings.Contains(large, "beginning of this command output was dropped") {
		t.Fatalf("%.200q", large)
	}
	if got := run(`Write-Output "cwd=$PWD keep=$env:KEEP"`); got != want {
		t.Fatalf("%q", got)
	}
	if got := run("exit"); !strings.Contains(got, "next pwsh call starts from the workspace") {
		t.Fatalf("%q", got)
	}
	if got := run(`Write-Output "$PWD"`); got != root {
		t.Fatalf("%q", got)
	}
	// Each ordinary command must settle on the prompt, including the next
	// command on the scrolled shell and the first command after restart.
	// The prompt is observed either as the backend's stdin_read evidence or,
	// when the quiet-output fallback wins the race (e.g. a runner where .NET's
	// read(0) is sampled late), as inferred_idle; both are settles on the
	// prompt rather than a deadline. The shell exit stays exact.
	atPrompt := func(reason terminal.TerminalWaitReason) bool {
		return reason == "stdin_read" || reason == "inferred_idle"
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	matches := len(recorder.reasons) == 8
	for index, reason := range recorder.reasons {
		if index == 6 {
			matches = matches && reason == "session_exit"
		} else {
			matches = matches && atPrompt(reason)
		}
	}
	if !matches {
		t.Fatalf("settle reasons %v\n%s", recorder.reasons, describePwshProcesses())
	}
}

// describePwshProcesses renders what the Linux stdin-wait inspector reads for
// every live pwsh process this user can see, so a settle mismatch on a host
// shows the evidence instead of only the outcome.
func describePwshProcesses() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	var out strings.Builder
	entries, _ := os.ReadDir("/proc")
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		comm, _ := os.ReadFile(filepath.Join("/proc", entry.Name(), "comm"))
		if strings.TrimSpace(string(comm)) != "pwsh" {
			continue
		}
		stat, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "stat"))
		out.WriteString("pid " + strconv.Itoa(pid) + " stat: " + strings.TrimSpace(string(stat)) + " err=" + errText(err) + "\n")
		link, err := os.Readlink(filepath.Join("/proc", entry.Name(), "fd", "0"))
		out.WriteString("  fd0 -> " + link + " err=" + errText(err) + "\n")
		tasks, _ := filepath.Glob(filepath.Join("/proc", entry.Name(), "task", "*"))
		for _, task := range tasks {
			name, _ := os.ReadFile(filepath.Join(task, "comm"))
			syscall, err := os.ReadFile(filepath.Join(task, "syscall"))
			out.WriteString("  " + filepath.Base(task) + " " + strings.TrimSpace(string(name)) + ": " +
				strings.TrimSpace(string(syscall)) + " err=" + errText(err) + "\n")
		}
	}
	return out.String()
}

func errText(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}
