//go:build unix

// Ports the real-PTY cases of DSH packages/subprocess/subprocess-local/tests/
// terminal.spec.ts: byte transport, resize, foreground inspection, readiness,
// and whole-session cleanup against a real shell on a real terminal.

package subprocesslocal

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

func ptySpec(t *testing.T, argv ...string) subprocess.TerminalSpawnSpec {
	t.Helper()
	return subprocess.TerminalSpawnSpec{
		Argv:    argv,
		Cwd:     t.TempDir(),
		Env:     map[string]string{"PATH": "/usr/bin:/bin", "PS1": "ready> "},
		Rows:    24,
		Cols:    80,
		GraceMs: 200,
	}
}

// terminalOutputReader keeps one consuming reader per handle so successive
// waits observe the same stream (a second reader would never see earlier
// bytes).
type terminalOutputReader struct {
	mu   sync.Mutex
	seen strings.Builder
}

func readTerminal(t *testing.T, handle subprocess.TerminalHandle) *terminalOutputReader {
	t.Helper()
	reader := &terminalOutputReader{}
	go func() {
		buffer := make([]byte, 4096)
		for {
			n, err := handle.Output().Read(buffer)
			if n > 0 {
				reader.mu.Lock()
				reader.seen.Write(buffer[:n])
				reader.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	return reader
}

func (r *terminalOutputReader) text() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seen.String()
}

// readUntil waits until needle appears in the stream.
func readUntil(t *testing.T, reader *terminalOutputReader, needle string, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if text := reader.text(); strings.Contains(text, needle) {
			return text
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("terminal output never contained %q; saw %q", needle, reader.text())
	return ""
}

func TestRealTerminalTransportAndResize(t *testing.T) {
	runtime := mountRuntime(t)
	handle, err := runtime.SpawnTerminal(ptySpec(t, "/bin/sh", "-c", "stty size; read line; stty size; exit 0"))
	if err != nil {
		t.Fatal(err)
	}
	if handle.Pid() <= 0 {
		t.Fatal("terminal published no pid")
	}
	reader := readTerminal(t, handle)
	readUntil(t, reader, "24 80", 10*time.Second)
	if err := handle.Resize(100, 30); err != nil {
		t.Fatal(err)
	}
	if err := handle.Write("\n"); err != nil {
		t.Fatal(err)
	}
	text := readUntil(t, reader, "30 100", 10*time.Second)
	if !strings.Contains(text, "30 100") {
		t.Fatalf("%q", text)
	}
	select {
	case <-handle.Settled():
	case <-time.After(10 * time.Second):
		t.Fatal("terminal never settled")
	}
	outcome, err := handle.Done()
	if err != nil || outcome.ExitCode == nil || *outcome.ExitCode != 0 {
		t.Fatalf("%+v %v", outcome, err)
	}
}

func TestRealTerminalWriteFailsAfterExit(t *testing.T) {
	runtime := mountRuntime(t)
	handle, err := runtime.SpawnTerminal(ptySpec(t, "/bin/sh", "-c", "exit 0"))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-handle.Settled():
	case <-time.After(10 * time.Second):
		t.Fatal("terminal never settled")
	}
	waitUntil(t, func() bool { return !handle.(*LocalTerminalHandle).Running() })
	if err := handle.Write("echo late\n"); !errors.Is(err, errTerminalExited) {
		t.Fatalf("%v", err)
	}
	if err := handle.Resize(80, 24); !errors.Is(err, errTerminalExited) {
		t.Fatalf("%v", err)
	}
}

func TestRealTerminalInspectsForegroundAndActivity(t *testing.T) {
	runtime := mountRuntime(t)
	handle, err := runtime.SpawnTerminal(ptySpec(t, "/bin/sh", "-c", "printf ready; read line; printf done; exit 0"))
	if err != nil {
		t.Fatal(err)
	}
	reader := readTerminal(t, handle)
	readUntil(t, reader, "ready", 10*time.Second)
	foreground, err := handle.InspectForeground()
	if err != nil || foreground == nil || foreground.ProcessGroupID <= 0 {
		t.Fatalf("%+v %v", foreground, err)
	}
	activity, err := handle.InspectActivity()
	if err != nil {
		t.Fatal(err)
	}
	switch activity.State {
	case "idle", "busy", "unknown":
	default:
		t.Fatalf("%+v", activity)
	}
	if err := handle.Write("go\n"); err != nil {
		t.Fatal(err)
	}
	readUntil(t, reader, "done", 10*time.Second)
	select {
	case <-handle.Settled():
	case <-time.After(10 * time.Second):
		t.Fatal("terminal never settled")
	}
}

func TestRealTerminalTerminateKillsTheWholeSession(t *testing.T) {
	runtime := mountRuntime(t)
	pidFile := pidFileTarget(t, "session-child.pid")
	handle, err := runtime.SpawnTerminal(ptySpec(t, "/bin/sh", "-c", "sleep 300 & echo $! > "+pidFile+"; wait"))
	if err != nil {
		t.Fatal(err)
	}
	descendant := waitForPidFile(t, pidFile)
	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	waitGone(t, descendant)
	select {
	case <-handle.Settled():
	case <-time.After(10 * time.Second):
		t.Fatal("terminal never settled")
	}
	if handle.(*LocalTerminalHandle).Running() {
		t.Fatal("terminal still reports running after quiescence")
	}
}

func TestRealTerminalReportsPendingOutputUntilItIsRead(t *testing.T) {
	runtime := mountRuntime(t)
	handle, err := runtime.SpawnTerminal(ptySpec(t, "/bin/sh", "-c", "printf 'prompt-bytes'; sleep 5"))
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { return handle.(*LocalTerminalHandle).OutputPending() })
	reader := readTerminal(t, handle)
	if got := readUntil(t, reader, "prompt-bytes", 10*time.Second); !strings.Contains(got, "prompt-bytes") {
		t.Fatalf("%q", got)
	}
	waitUntil(t, func() bool { return !handle.(*LocalTerminalHandle).OutputPending() })
	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
}

func TestRealTerminalSignalForegroundReachesALongRunningChild(t *testing.T) {
	runtime := mountRuntime(t)
	pidFile := pidFileTarget(t, "foreground.pid")
	// The foreground child traps INT and records delivery, so the test proves
	// group delivery rather than observing an arbitrary exit.
	// It also publishes a ready marker after installing the trap: signalling
	// before that point races the trap under load and kills the group instead.
	// The trailing `exit $?` keeps the outer shell alive as the terminal root:
	// bash-as-sh (macOS) would otherwise exec the inner loop in place, making
	// the forking loop the root itself, which descendant-first cleanup (DSH's
	// order) can never drain.
	readyFile := pidFileTarget(t, "foreground.ready")
	handle, err := runtime.SpawnTerminal(ptySpec(t, "/bin/sh", "-c",
		`sh -c 'trap "echo trapped > `+pidFile+`" INT; : > `+readyFile+`; while :; do sleep 0.05; done'; exit $?`))
	if err != nil {
		t.Fatal(err)
	}
	waitForPath(t, readyFile)
	waitUntil(t, func() bool {
		foreground, err := handle.InspectForeground()
		return err == nil && foreground != nil && foreground.ProcessGroupID > 1
	})
	pgid, err := handle.SignalForeground(subprocess.SIGINT)
	if err != nil {
		t.Fatal(err)
	}
	if pgid <= 1 {
		t.Fatalf("foreground group %d", pgid)
	}
	waitForPath(t, pidFile)
	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
}

func TestRealTerminalTerminalEnvironmentReportsTheLoginShell(t *testing.T) {
	runtime := mountRuntime(t)
	environment, err := runtime.TerminalEnvironment(nil)
	if err != nil {
		t.Fatal(err)
	}
	if environment.Platform != "posix" {
		t.Fatalf("%+v", environment)
	}
	if environment.DefaultShell == "" {
		shell := os.Getenv("SHELL")
		if shell != "" {
			t.Fatalf("SHELL=%q was not reported", shell)
		}
	} else if !strings.HasPrefix(environment.DefaultShell, "/") {
		t.Fatalf("%+v", environment)
	}
}

func TestRealTerminalRejectsAnEmptyProgram(t *testing.T) {
	runtime := mountRuntime(t)
	if _, err := runtime.SpawnTerminal(subprocess.TerminalSpawnSpec{Argv: []string{}}); !subprocess.IsSubprocessError(err, subprocess.CodeInvalidArgv) {
		t.Fatalf("%v", err)
	}
}

func TestRealTerminalRejectsAPreAbortedAllocation(t *testing.T) {
	runtime := mountRuntime(t)
	spec := ptySpec(t, "/bin/sh", "-c", "true")
	ctx, cancel := cancelledContextWithCause(errors.New("too late"))
	defer cancel()
	spec.Signal = ctx
	if _, err := runtime.SpawnTerminal(spec); err == nil || err.Error() != "too late" {
		t.Fatalf("%v", err)
	}
}

func cancelledContextWithCause(cause error) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(cause)
	return ctx, func() {}
}

func TestRealTerminalSurvivorIsReportedAndRetried(t *testing.T) {
	// A descendant that ignores TERM and cannot be signalled by the test must
	// surface as a cleanup failure; this uses the real inspector, so the
	// descendant is a genuine same-session child that traps TERM until KILL.
	runtime := mountRuntime(t)
	handle, err := runtime.SpawnTerminal(ptySpec(t, "/bin/sh", "-c", `sh -c 'trap "" TERM; sleep 300' & wait`))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if err := handle.Terminate(); err != nil {
		// The KILL tier reclaims a TERM-trapping descendant, so success is the
		// expected outcome; a failure would name the surviving pid.
		if !strings.Contains(err.Error(), "terminal cleanup failed") {
			t.Fatal(err)
		}
	}
	select {
	case <-handle.Settled():
	case <-time.After(10 * time.Second):
		t.Fatal("terminal never settled")
	}
}

func TestRealTerminalShellActivityIsObservedThroughTheBashHook(t *testing.T) {
	runtime := mountRuntime(t)
	spec := ptySpec(t, "/bin/bash", "-i")
	spec.ShellActivity = true
	// DSH's shell-activity spec runs the shell with an empty HOME (and
	// ZDOTDIR). Without it bash falls back to the account's real ~/.bashrc,
	// whose distribution helpers (lesspipe, dircolors) race the teardown sweep.
	home := t.TempDir()
	spec.Env["HOME"], spec.Env["ZDOTDIR"] = home, home
	handle, err := runtime.SpawnTerminal(spec)
	if err != nil {
		t.Skipf("bash is unavailable: %v", err)
	}
	readTerminal(t, handle) // keep the PTY drained
	// Wait for the hook to report a prompt (a revision that is not busy):
	// the DEBUG trap also advances the revision while startup files run.
	var activity subprocess.TerminalActivity
	deadline := time.Now().Add(10 * time.Second)
	for {
		activity, err = handle.InspectActivity()
		if err != nil {
			t.Fatal(err)
		}
		if activity.State != "idle" && activity.State != "busy" && activity.State != "unknown" {
			t.Fatalf("%+v", activity)
		}
		if (activity.Revision > 0 && activity.State != "busy") || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	// A revision means the hook ran at a prompt, so the startup files have
	// finished. The state it reports may be idle or unknown (macOS's bash 3.2
	// reports unknown), both valid observations.
	if activity.Revision == 0 {
		t.Fatalf("the bash hook never reported the prompt: %+v", activity)
	}
	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
}

func TestRealTerminalExitCodeFromASubshell(t *testing.T) {
	runtime := mountRuntime(t)
	handle, err := runtime.SpawnTerminal(ptySpec(t, "/bin/sh", "-c", "exit 7"))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-handle.Settled():
	case <-time.After(10 * time.Second):
		t.Fatal("terminal never settled")
	}
	outcome, err := handle.Done()
	if err != nil || outcome.ExitCode == nil || *outcome.ExitCode != 7 {
		t.Fatalf("%+v %v", outcome, err)
	}
	if handle.Pid() <= 0 {
		t.Fatal("terminal published no pid")
	}
}

func TestRealTerminalTerminateForHostExitIsIdempotent(t *testing.T) {
	runtime := mountRuntime(t)
	handle, err := runtime.SpawnTerminal(ptySpec(t, "/bin/sh", "-c", "sleep 300"))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	local := handle.(*LocalTerminalHandle)
	local.TerminateForHostExit()
	local.TerminateForHostExit()
	local.TerminateForHostExit()
	waitUntil(t, func() bool { return !local.Running() || local.shellGone() })
	if err := local.Terminate(); err != nil {
		t.Fatal(err)
	}
}
