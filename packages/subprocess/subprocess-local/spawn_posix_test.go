//go:build unix

// Ports the real-process POSIX cases of DSH
// packages/subprocess/subprocess-local/tests/spawn.spec.ts: signal delivery,
// process-tree cleanup, bounded waits, cancellation, stdin/pipe dispositions,
// and environment scrubbing. The cases DSH writes against its injected
// platform live in spawn_injected_test.go.

package subprocesslocal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// pidFileTarget returns a path in the test's private temp dir.
func pidFileTarget(t *testing.T, name string) string {
	t.Helper()
	return filepath.Join(t.TempDir(), name)
}

// waitForPidFile polls until the child publishes a pid.
func waitForPidFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		text, err := os.ReadFile(path)
		if err == nil {
			if pid, parseErr := strconv.Atoi(strings.TrimSpace(string(text))); parseErr == nil && pid > 0 {
				return pid
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pid file %s was not written", path)
	return 0
}

// waitGone polls until the pid is absent (a zombie counts as gone on Linux).
func waitGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); err != nil {
			return
		}
		if text, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
			if close := strings.LastIndexByte(string(text), ')'); close >= 0 && close+2 < len(text) {
				if state := text[close+2]; state == 'Z' || state == 'X' {
					return
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("pid %d still alive", pid)
}

// waitForPath polls until the child created path.
func waitForPath(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s was not written", path)
}

func collectBothSpec(argv ...string) subprocess.SpawnSpec {
	return collectSpec(argv...)
}

func TestSpawnKillsTheProcessGroupWithSIGTERMWhenTheSignalFires(t *testing.T) {
	runtime := mountRuntime(t)
	ctx, cancel := context.WithCancelCause(context.Background())
	spec := collectSpec("/bin/sh", "-c", "sleep 60")
	spec.Signal = ctx
	started := time.Now()
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	cancel(errors.New("deadline"))
	outcome := waitDone(t, handle)
	if time.Since(started) > 5*time.Second {
		t.Fatal("abort took too long")
	}
	if outcome.Signal != "SIGTERM" || outcome.ExitCode != nil {
		t.Fatalf("%+v", outcome)
	}
}

func TestTerminateKillsTheWholeDetachedGroupIncludingGrandchildren(t *testing.T) {
	runtime := mountRuntime(t)
	pidFile := pidFileTarget(t, "grandchild.pid")
	handle, err := runtime.Spawn(collectSpec("/bin/sh", "-c", "sleep 60 & echo $! > "+pidFile+"; wait"))
	if err != nil {
		t.Fatal(err)
	}
	grandchild := waitForPidFile(t, pidFile)
	handle.Terminate()
	outcome := waitDone(t, handle)
	if outcome.Signal != "SIGTERM" {
		t.Fatalf("%+v", outcome)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if exited, err := handle.WaitForExit(ctx); !exited || err != nil {
		t.Fatalf("%v %v", exited, err)
	}
	waitGone(t, grandchild)
}

func TestABoundedWaitForExitReportsFalseWhileATreeSurvivorLives(t *testing.T) {
	runtime := mountRuntime(t)
	pidFile := pidFileTarget(t, "survivor.pid")
	spec := collectSpec("/bin/sh", "-c", `sh -c 'trap "" TERM; echo $$ > `+pidFile+`; sleep 60' >/dev/null 2>&1 & exit 0`)
	spec.GraceMs = 100
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	helper := waitForPidFile(t, pidFile)
	waitDone(t, handle) // the leader exits; the TERM-trapping helper keeps the group alive
	bounded, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	if exited, err := handle.WaitForExit(bounded); exited || err != nil {
		t.Fatalf("%v %v", exited, err)
	}
	handle.Terminate() // TERM (trapped) then KILL after the grace
	ctx, cancelWait := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelWait()
	if exited, err := handle.WaitForExit(ctx); !exited || err != nil {
		t.Fatalf("%v %v", exited, err)
	}
	waitGone(t, helper)
}

func TestBoundsInheritedPipeDrainingAfterTheShellExits(t *testing.T) {
	runtime := mountRuntime(t)
	pidFile := pidFileTarget(t, "pipe-holder.pid")
	spec := collectSpec("/bin/sh", "-c", "sleep 60 & echo $! > "+pidFile+"; echo shell-done")
	spec.GraceMs = 100
	started := time.Now()
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	descendant := waitForPidFile(t, pidFile)
	outcome := waitDone(t, handle)
	if elapsed := time.Since(started); elapsed >= 2*time.Second {
		t.Fatalf("pipe drain was not bounded: %v", elapsed)
	}
	if outcome.ExitCode == nil || *outcome.ExitCode != 0 {
		t.Fatalf("%+v", outcome)
	}
	if got := handle.Collected().Stdout.ReadFromByte(0).Text; got != "shell-done\n" {
		t.Fatalf("%q", got)
	}
	// The descendant outlives the leader by design; the test reaps it.
	_ = syscall.Kill(descendant, syscall.SIGKILL)
	waitGone(t, descendant)
}

func TestTerminateAfterTheTreeDiedDeliversNoSignal(t *testing.T) {
	runtime := mountRuntime(t)
	handle, err := runtime.Spawn(collectSpec("/bin/sh", "-c", "true"))
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, handle)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if exited, err := handle.WaitForExit(ctx); !exited || err != nil {
		t.Fatalf("%v %v", exited, err)
	}
	// A terminate after confirmed absence must be inert and must not hang.
	handle.Terminate()
	select {
	case <-handle.Settled():
	default:
		t.Fatal("handle unsettled after a dead-tree terminate")
	}
}

func TestReportsTheTerminatingSignalOfASelfKilledCommand(t *testing.T) {
	runtime := mountRuntime(t)
	handle, err := runtime.Spawn(collectSpec("/bin/sh", "-c", "kill -TERM $$"))
	if err != nil {
		t.Fatal(err)
	}
	outcome := waitDone(t, handle)
	if outcome.Signal != "SIGTERM" || outcome.ExitCode != nil {
		t.Fatalf("%+v", outcome)
	}
}

func TestAbortsWhileTheChildIgnoresTERMAndEscalatesToKILL(t *testing.T) {
	runtime := mountRuntime(t)
	marker := pidFileTarget(t, "trap-installed")
	spec := collectSpec("/bin/sh", "-c", `trap '' TERM; : > `+marker+`; while :; do sleep 0.05; done`)
	spec.GraceMs = 120
	ctx, cancel := context.WithCancelCause(context.Background())
	spec.Signal = ctx
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	waitForPath(t, marker) // the trap must be installed before the abort lands
	cancel(errors.New("deadline"))
	outcome := waitDone(t, handle)
	if outcome.Signal != "SIGKILL" {
		t.Fatalf("%+v", outcome)
	}
}

func TestPipesStdinThroughTheCallerOwnedStream(t *testing.T) {
	runtime := mountRuntime(t)
	spec := collectBothSpec("/bin/sh", "-c", "cat")
	spec.Stdio.Stdin = subprocess.StdinMode{Kind: subprocess.StdinPipe}
	spec.Stdio.Stdout = subprocess.Pipe()
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	if handle.Stdin() == nil || handle.Stdout() == nil {
		t.Fatal("pipe dispositions published no stream")
	}
	if _, err := handle.Stdin().Write([]byte("through the pipe\n")); err != nil {
		t.Fatal(err)
	}
	if err := handle.Stdin().Close(); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(handle.Stdout())
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "through the pipe\n" {
		t.Fatalf("%q", data)
	}
	waitDone(t, handle)
}

func TestACommandThatReadsStdinSeesEOFWhenNoneIsSupplied(t *testing.T) {
	runtime := mountRuntime(t)
	handle, err := runtime.Spawn(collectSpec("/bin/sh", "-c", "cat"))
	if err != nil {
		t.Fatal(err)
	}
	outcome := waitDone(t, handle)
	if outcome.ExitCode == nil || *outcome.ExitCode != 0 {
		t.Fatalf("%+v", outcome)
	}
	if got := handle.Collected().Stdout.ReadFromByte(0).Text; got != "" {
		t.Fatalf("%q", got)
	}
}

func TestABatchStdinHandleExposesNoStdinSurface(t *testing.T) {
	runtime := mountRuntime(t)
	spec := collectSpec("/bin/sh", "-c", "cat")
	spec.Stdio.Stdin = subprocess.StdinMode{Kind: subprocess.StdinData, Data: "batch\n"}
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	if handle.Stdin() != nil {
		t.Fatal("data stdin published a caller stream")
	}
	waitDone(t, handle)
	if got := handle.Collected().Stdout.ReadFromByte(0).Text; got != "batch\n" {
		t.Fatalf("%q", got)
	}
}

func TestDoesNotCrashOrRejectWhenTheChildIgnoresALargeStdin(t *testing.T) {
	runtime := mountRuntime(t)
	spec := collectSpec("/bin/sh", "-c", "exit 7")
	spec.Stdio.Stdin = subprocess.StdinMode{Kind: subprocess.StdinData, Data: strings.Repeat("x", 1<<20)}
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	outcome := waitDone(t, handle)
	if outcome.ExitCode == nil || *outcome.ExitCode != 7 {
		t.Fatalf("%+v", outcome)
	}
}

func TestSpawnsArgvVerbatimWithoutShellInterpretation(t *testing.T) {
	runtime := mountRuntime(t)
	handle, err := runtime.Spawn(collectSpec("printf", "%s", "$HOME"))
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, handle)
	if got := handle.Collected().Stdout.ReadFromByte(0).Text; got != "$HOME" {
		t.Fatalf("%q", got)
	}
}

func TestRunsInTheRequestedCwd(t *testing.T) {
	runtime := mountRuntime(t)
	dir := t.TempDir()
	spec := collectSpec("/bin/sh", "-c", "pwd")
	spec.Cwd = dir
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, handle)
	got := strings.TrimSpace(handle.Collected().Stdout.ReadFromByte(0).Text)
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got != dir && got != resolved {
		t.Fatalf("%q", got)
	}
}

func TestPassesTheAmbientTERMThroughUntouched(t *testing.T) {
	runtime := mountRuntime(t)
	spec := collectSpec("/bin/sh", "-c", `printf %s "${TERM-unset}"`)
	spec.Env = map[string]*string{"TERM": subprocess.Str("callers-choice")}
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, handle)
	if got := handle.Collected().Stdout.ReadFromByte(0).Text; got != "callers-choice" {
		t.Fatalf("%q", got)
	}
}

func TestScrubsAmbientCredentialAndHarnessEnvFromChildren(t *testing.T) {
	t.Setenv("DSH_TEST_API_KEY", "super-secret")
	t.Setenv("SUBPROCESS_TEST_PASSWORD", "password-secret")
	t.Setenv("DSH_TEST_TOKEN", "also-secret")
	t.Setenv("DSH_TEST_PLAIN", "visible")
	t.Setenv("ZEOKEEL_HOME", "/private/home")
	runtime := mountRuntime(t)
	handle, err := runtime.Spawn(collectSpec("/bin/sh", "-c",
		`printf '[%s|%s|%s|%s|%s]' "${DSH_TEST_API_KEY-absent}" "${SUBPROCESS_TEST_PASSWORD-absent}" "${DSH_TEST_TOKEN-absent}" "${DSH_TEST_PLAIN-absent}" "${ZEOKEEL_HOME-absent}"`))
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, handle)
	if got := handle.Collected().Stdout.ReadFromByte(0).Text; got != "[absent|absent|absent|absent|absent]" {
		t.Fatalf("%q", got)
	}
}

func TestForwardsExplicitHarnessEnvEntriesWhileScrubbingAmbientOnes(t *testing.T) {
	t.Setenv("DSH_STALE", "old-value")
	runtime := mountRuntime(t)
	spec := collectSpec("/bin/sh", "-c", `printf '[%s|%s|%s]' "${DSH_STALE-absent}" "$DSH_SHELL" "$DSH_SESSION_ID"`)
	spec.Env = map[string]*string{"DSH_SHELL": subprocess.Str("1"), "DSH_SESSION_ID": subprocess.Str("current-session")}
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, handle)
	if got := handle.Collected().Stdout.ReadFromByte(0).Text; got != "[absent|1|current-session]" {
		t.Fatalf("%q", got)
	}
}

func TestAnExplicitEntryOverridesTheCredentialScrub(t *testing.T) {
	runtime := mountRuntime(t)
	spec := collectSpec("/bin/sh", "-c", `printf %s "$EXPLICIT_OVERRIDE_PASSWORD"`)
	spec.Env = map[string]*string{"EXPLICIT_OVERRIDE_PASSWORD": subprocess.Str("explicit-wins")}
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, handle)
	if got := handle.Collected().Stdout.ReadFromByte(0).Text; got != "explicit-wins" {
		t.Fatalf("%q", got)
	}
}

func TestInheritStdoutWiresOnlyTheCollectedStream(t *testing.T) {
	runtime := mountRuntime(t)
	spec := collectSpec("/bin/sh", "-c", "echo to-parent; echo err >&2")
	spec.Stdio.Stdout = subprocess.Inherit()
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	outcome := waitDone(t, handle)
	if outcome.ExitCode == nil || *outcome.ExitCode != 0 {
		t.Fatalf("%+v", outcome)
	}
	if handle.Stdout() != nil || handle.Collected().Stdout != nil {
		t.Fatal("inherit stdout published a reader")
	}
	if got := handle.Collected().Stderr.ReadFromByte(0).Text; got != "err\n" {
		t.Fatalf("%q", got)
	}
}

func TestInheritStderrWiresOnlyTheCollectedStream(t *testing.T) {
	runtime := mountRuntime(t)
	spec := collectSpec("/bin/sh", "-c", "echo out; echo to-parent >&2")
	spec.Stdio.Stderr = subprocess.Inherit()
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, handle)
	if handle.Stderr() != nil || handle.Collected().Stderr != nil {
		t.Fatal("inherit stderr published a reader")
	}
	if got := handle.Collected().Stdout.ReadFromByte(0).Text; got != "out\n" {
		t.Fatalf("%q", got)
	}
}

func TestPipeStderrExposesTheRawStream(t *testing.T) {
	runtime := mountRuntime(t)
	spec := collectSpec("/bin/sh", "-c", "echo err >&2")
	spec.Stdio.Stderr = subprocess.Pipe()
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	if handle.Stderr() == nil || handle.Collected().Stderr != nil {
		t.Fatal("pipe stderr disposition is wrong")
	}
	data, err := io.ReadAll(handle.Stderr())
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "err\n" {
		t.Fatalf("%q", data)
	}
	waitDone(t, handle)
}

func TestACollectModeWithoutSpillKeepsOnlyTheMemoryTail(t *testing.T) {
	runtime := mountRuntime(t)
	spec := subprocess.SpawnSpec{
		Argv:    []string{"/bin/sh", "-c", `for i in $(seq 1 200); do printf "line-%04d\n" $i; done`},
		Stdio:   subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore}, Stdout: subprocess.Collected(subprocess.Collect{MaxBytes: 100}), Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: 100})},
		GraceMs: 200,
	}
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, handle)
	read := handle.Collected().Stdout.ReadFromByte(0)
	if !read.Lossy || !strings.Contains(read.Text, "line-0200") || read.SpillPath != "" {
		t.Fatalf("%+v", read)
	}
}

func TestSpillFilesAreOwnerOnlyAndRandomlyNamed(t *testing.T) {
	runtime := mountRuntime(t)
	// A test-owned spill directory keeps the assertion independent of the
	// shared per-process default (which another test's disposal may remove,
	// the ENOENT case DSH deliberately tolerates).
	runtime.Internals.SpillDir = t.TempDir()
	spec := subprocess.SpawnSpec{
		Argv:    []string{"/bin/sh", "-c", `for i in $(seq 1 200); do printf "line-%04d\n" $i; done`},
		Stdio:   subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore}, Stdout: subprocess.Collected(subprocess.Collect{MaxBytes: 64, Spill: &subprocess.Spill{MaxBytes: 1 << 20}}), Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: 64, Spill: &subprocess.Spill{MaxBytes: 1 << 20}})},
		GraceMs: 200,
	}
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, handle)
	path := handle.Collected().Stdout.ReadFromByte(0).SpillPath
	if path == "" || !strings.HasSuffix(path, "-stdout.log") {
		t.Fatalf("%q", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("%o", mode)
	}
}

func TestControlChannelRejectsACallerAuthoredMarker(t *testing.T) {
	runtime := mountRuntime(t)
	spec := collectSpec("/bin/sh", "-c", "true")
	spec.Env = map[string]*string{subprocess.SubprocessControlEnv: subprocess.Str("mine")}
	if _, err := runtime.Spawn(spec); err == nil || !strings.Contains(err.Error(), "reserved for subprocess control-channel setup") {
		t.Fatalf("%v", err)
	}
}

func TestAppliesStdoutAndStderrCapsIndependently(t *testing.T) {
	runtime := mountRuntime(t)
	spec := subprocess.SpawnSpec{
		Argv:    []string{"/bin/sh", "-c", `printf "%.0sx" $(seq 1 500); printf "%.0se" $(seq 1 500) >&2`},
		Stdio:   subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore}, Stdout: subprocess.Collected(subprocess.Collect{MaxBytes: 500, Spill: &subprocess.Spill{MaxBytes: 1 << 20}}), Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: 100, Spill: &subprocess.Spill{MaxBytes: 1 << 20}})},
		GraceMs: 200,
	}
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, handle)
	stdout := handle.Collected().Stdout.(*OutputCollector).Finalize()
	stderr := handle.Collected().Stderr.(*OutputCollector).Finalize()
	if stdout.Truncated || len(stdout.Text) != 500 || stdout.Text != strings.Repeat("x", 500) {
		t.Fatalf("stdout truncated=%v len=%d", stdout.Truncated, len(stdout.Text))
	}
	if !stderr.Truncated || len(stderr.Text) != 100 || stderr.Text != strings.Repeat("e", 100) {
		t.Fatalf("stderr truncated=%v len=%d", stderr.Truncated, len(stderr.Text))
	}
}

func TestSettlesThroughThePipeDrainTimerWhenADescendantHoldsACollectedPipe(t *testing.T) {
	runtime := mountRuntime(t)
	pidFile := pidFileTarget(t, "pipe-holder.pid")
	spec := subprocess.SpawnSpec{
		// The background descendant inherits the collected stdout pipe and
		// keeps it open after the leader exits.
		Argv:    []string{"/bin/sh", "-c", "sleep 30 & echo $! > " + pidFile + "; echo leader-done"},
		Stdio:   subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore}, Stdout: subprocess.Collected(subprocess.Collect{MaxBytes: 1 << 16}), Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: 1 << 16})},
		GraceMs: 80,
	}
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	holder := waitForPidFile(t, pidFile)
	defer func() { _ = syscall.Kill(holder, syscall.SIGKILL) }()
	started := time.Now()
	outcome := waitDone(t, handle)
	if outcome.ExitCode == nil || *outcome.ExitCode != 0 {
		t.Fatalf("%+v", outcome)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("the pipe-drain bound took %v", elapsed)
	}
	if text := handle.Collected().Stdout.(*OutputCollector).Finalize().Text; !strings.Contains(text, "leader-done") {
		t.Fatalf("%q", text)
	}
	handle.Terminate()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if exited, err := handle.WaitForExit(ctx); !exited || err != nil {
		t.Fatalf("%v %v", exited, err)
	}
	waitGone(t, holder)
}

// TestGroupProbeVerdictsIncludeTheEPERMBranch pins the probe's classification
// for every signal-0 outcome. DSH's `spawn.spec.ts` EPERM case needs a process
// group owned by another user, which a root test host cannot produce; the
// verdict is the same `alive=true` path, so it is verified here instead.
func TestGroupProbeVerdictsIncludeTheEPERMBranch(t *testing.T) {
	for _, c := range []struct {
		name     string
		err      error
		alive    bool
		definite bool
	}{
		{"present", nil, true, true},
		{"absent", syscall.ESRCH, false, true},
		{"another user", syscall.EPERM, true, true},
		{"wrapped EPERM", fmt.Errorf("kill: %w", syscall.EPERM), true, true},
		{"indefinite", syscall.EINVAL, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if alive, definite := classifyGroupProbe(c.err); alive != c.alive || definite != c.definite {
				t.Fatalf("%v/%v", alive, definite)
			}
		})
	}
}

func TestGroupLivenessProbesDistinguishAbsentFromIndefinite(t *testing.T) {
	if alive, definite := groupAlive(1 << 30); alive || !definite {
		t.Fatalf("absent group: %v %v", alive, definite)
	}
	handle, err := SpawnSubprocess(subprocess.SpawnSpec{
		Argv:    []string{"/bin/sh", "-c", "exec sleep 30"},
		Stdio:   subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore}, Stdout: subprocess.Inherit(), Stderr: subprocess.Inherit()},
		GraceMs: 100,
	}, SpawnInternals{SpillDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	pid := handle.(*localHandle).launch.Owner.(*fallbackOwner).pid
	if pid <= 0 {
		t.Fatal("no pid published")
	}
	if alive, definite := groupAlive(pid); !alive || !definite {
		t.Fatalf("live group: %v %v", alive, definite)
	}
	handle.TerminateForHostExit()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if alive, definite := groupAlive(pid); definite && !alive {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("group %d never reported absent", pid)
}

func TestKillGroupIgnoresUnpublishedAndVanishedGroups(t *testing.T) {
	// DSH's killGroup never throws: an unpublished pid is a no-op and a group
	// that already vanished swallows ESRCH.
	for _, pid := range []int{0, -3, 1 << 30} {
		KillGroup(pid, subprocess.SIGTERM)
		KillGroup(pid, subprocess.SIGKILL)
	}
	// The owner itself never probes or signals an unpublished pid.
	owner := &fallbackOwner{platform: "linux", pid: 0, direct: newPromise[subprocess.Outcome](), taskkill: func(int) {}}
	if owner.alive() {
		t.Fatal("an unpublished pid reports a live range")
	}
	owner.Signal(subprocess.SIGTERM, nil)
	owner.TerminateForHostExit()
}

func TestWritesOneStderrLineForABareSpawnWhoseSpillDirectoryIsGone(t *testing.T) {
	removed := filepath.Join(t.TempDir(), "gone")
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	previous := os.Stderr
	os.Stderr = writer
	spec := subprocess.SpawnSpec{
		Argv:    []string{"/bin/sh", "-c", `for i in $(seq 1 200); do printf "line-%04d\n" $i; done`},
		Stdio:   subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore}, Stdout: subprocess.Collected(subprocess.Collect{MaxBytes: 64, Spill: &subprocess.Spill{MaxBytes: 1 << 20}}), Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: 64, Spill: &subprocess.Spill{MaxBytes: 1 << 20}})},
		GraceMs: 200,
	}
	handle, err := SpawnSubprocess(spec, SpawnInternals{SpillDir: removed})
	if err != nil {
		os.Stderr = previous
		t.Fatal(err)
	}
	waitDone(t, handle)
	os.Stderr = previous
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	output, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, line := range strings.Split(string(output), "\n") {
		if strings.Contains(line, "dsh-subprocess-local:") {
			lines = append(lines, line)
		}
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "stdout spill failed; only the in-memory tail is retained") ||
		!strings.Contains(lines[0], "no such file") {
		t.Fatalf("%q", lines)
	}
	stdout := handle.Collected().Stdout.(*OutputCollector).Finalize()
	if !stdout.Truncated || stdout.SpillPath != "" || !strings.Contains(stdout.Text, "line-0200") {
		t.Fatalf("%+v", stdout)
	}
}

func TestGivesFdZeroThePreSeamShape(t *testing.T) {
	// DSH pins fd 0's pre-seam type: /dev/null (character device) when no
	// stdin is supplied. A supplied stream differs from DSH here — Node's
	// spawn uses an AF_UNIX socket, while os/exec can only hand over a pipe
	// (PARITY deviation) — so this asserts the closest expressible shape: a
	// character device when ignored, a FIFO when supplied.
	runtime := mountRuntime(t)
	ignored, err := runtime.Spawn(collectSpec("/bin/sh", "-c", `test -c /dev/stdin && echo char || echo other`))
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, ignored)
	if text := ignored.Collected().Stdout.ReadFromByte(0).Text; text != "char\n" {
		t.Fatalf("%q", text)
	}

	supplied := subprocess.SpawnSpec{
		Argv:    []string{"/bin/sh", "-c", `test -p /dev/stdin && echo fifo || echo other`},
		Stdio:   subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinData, Data: "x"}, Stdout: subprocess.Collected(subprocess.Collect{MaxBytes: 64}), Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: 64})},
		GraceMs: 200,
	}
	piped, err := runtime.Spawn(supplied)
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, piped)
	if text := piped.Collected().Stdout.ReadFromByte(0).Text; text != "fifo\n" {
		t.Fatalf("%q", text)
	}
}
