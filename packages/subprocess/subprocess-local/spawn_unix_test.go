//go:build unix

// Ports the real-process cases of DSH
// packages/subprocess/subprocess-local/tests/spawn.spec.ts and
// tests/terminal.spec.ts (POSIX fallback path).

package subprocesslocal

import (
	"bufio"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

func mountRuntime(t *testing.T) *LocalSubprocessRuntime {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	service, ok := root.Get(subprocess.Key)
	if !ok {
		t.Fatal("subprocess not provided")
	}
	runtime, ok := service.(*LocalSubprocessRuntime)
	if !ok {
		t.Fatalf("unexpected runtime %T", service)
	}
	return runtime
}

func collectSpec(argv ...string) subprocess.SpawnSpec {
	collect := subprocess.Collected(subprocess.Collect{MaxBytes: 1 << 16})
	return subprocess.SpawnSpec{
		Argv:    argv,
		Stdio:   subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore}, Stdout: collect, Stderr: collect},
		GraceMs: 200,
	}
}

func waitDone(t *testing.T, handle subprocess.Handle) subprocess.Outcome {
	t.Helper()
	select {
	case <-handle.Settled():
	case <-time.After(10 * time.Second):
		t.Fatal("process did not settle")
	}
	outcome, err := handle.Done()
	if err != nil {
		t.Fatal(err)
	}
	return outcome
}

func TestPluginProvidesTheSubprocessService(t *testing.T) {
	mountRuntime(t)
}

func TestCollectsStdoutAndStderrAndReportsTheExitCode(t *testing.T) {
	runtime := mountRuntime(t)
	handle, err := runtime.Spawn(collectSpec("/bin/sh", "-c", "printf out; printf err >&2; exit 3"))
	if err != nil {
		t.Fatal(err)
	}
	outcome := waitDone(t, handle)
	if outcome.ExitCode == nil || *outcome.ExitCode != 3 || outcome.Signal != "" {
		t.Fatalf("%+v", outcome)
	}
	if got := handle.Collected().Stdout.ReadFromByte(0).Text; got != "out" {
		t.Fatalf("stdout %q", got)
	}
	if got := handle.Collected().Stderr.ReadFromByte(0).Text; got != "err" {
		t.Fatalf("stderr %q", got)
	}
}

func TestPipesStdinDataAndMergesEnvironmentWithTombstones(t *testing.T) {
	t.Setenv("DSH_TEST_REMOVED", "present")
	runtime := mountRuntime(t)
	spec := collectSpec("/bin/sh", "-c", `cat; printf ":%s:%s" "$EXTRA" "${DSH_TEST_REMOVED-unset}"`)
	spec.Stdio.Stdin = subprocess.StdinMode{Kind: subprocess.StdinData, Data: "hello"}
	spec.Env = map[string]*string{"EXTRA": subprocess.Str("x"), "DSH_TEST_REMOVED": nil}
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, handle)
	if got := handle.Collected().Stdout.ReadFromByte(0).Text; got != "hello:x:unset" {
		t.Fatalf("%q", got)
	}
}

func TestPipeModeStreamsStdout(t *testing.T) {
	runtime := mountRuntime(t)
	spec := collectSpec("/bin/sh", "-c", "echo one; echo two")
	spec.Stdio.Stdout = subprocess.Pipe()
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(handle.Stdout())
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, handle)
	if string(data) != "one\ntwo\n" {
		t.Fatalf("%q", data)
	}
}

func TestRejectsANonexistentWorkingDirectory(t *testing.T) {
	runtime := mountRuntime(t)
	spec := collectSpec("/bin/sh", "-c", "true")
	spec.Cwd = filepath.Join(t.TempDir(), "missing")
	handle, err := runtime.Spawn(spec)
	if err == nil {
		<-handle.Settled()
		_, err = handle.Done()
	}
	if err == nil {
		t.Fatal("expected spawn failure")
	}
}

func TestRejectsInvalidArgv(t *testing.T) {
	runtime := mountRuntime(t)
	if _, err := runtime.Spawn(collectSpec()); !subprocess.IsSubprocessError(err, subprocess.CodeInvalidArgv) {
		t.Fatalf("%v", err)
	}
}

func TestAbortsViaSignalMidRun(t *testing.T) {
	runtime := mountRuntime(t)
	ctx, cancel := context.WithCancel(context.Background())
	spec := collectSpec("/bin/sh", "-c", "sleep 30")
	spec.Signal = ctx
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-handle.Settled():
	case <-time.After(10 * time.Second):
		t.Fatal("abort did not settle")
	}
	outcome, err := handle.Done()
	if err != nil || outcome.Signal != "SIGTERM" {
		t.Fatalf("%+v %v", outcome, err)
	}
}

func TestTerminateIsIdempotentAndWaitForExitObservesQuiescence(t *testing.T) {
	runtime := mountRuntime(t)
	marker := filepath.Join(t.TempDir(), "ready")
	// The child traps TERM so KILL after grace must reclaim the range.
	spec := collectSpec("/bin/sh", "-c", `trap '' TERM; touch "$0"; while :; do sleep 0.05; done`, marker)
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("child never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	handle.Terminate()
	handle.Terminate()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	exited, err := handle.WaitForExit(ctx)
	if err != nil || !exited {
		t.Fatalf("exited=%v err=%v", exited, err)
	}
	outcome := waitDone(t, handle)
	if outcome.Signal != "SIGKILL" {
		t.Fatalf("%+v", outcome)
	}
}

func TestControlChannelIsInheritedAsFd7(t *testing.T) {
	runtime := mountRuntime(t)
	spec := collectSpec("/bin/sh", "-c", `read line <&7; printf "%s:%s" "$line" "$DSH_SUBPROCESS_CONTROL"`)
	spec.Stdio.Control = "pipe"
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Control().Write([]byte("ping\n")); err != nil {
		t.Fatal(err)
	}
	waitDone(t, handle)
	if got := handle.Collected().Stdout.ReadFromByte(0).Text; got != "ping:pipe" {
		t.Fatalf("%q", got)
	}
}

func TestResolveExecutableFindsPathEntries(t *testing.T) {
	runtime := mountRuntime(t)
	path, err := runtime.ResolveExecutable(context.Background(), "sh", map[string]string{"PATH": "/usr/bin:/bin"})
	if err != nil || !strings.HasSuffix(path, "/sh") {
		t.Fatalf("%q %v", path, err)
	}
}

func TestTerminalSpawnEchoesAndExits(t *testing.T) {
	runtime := mountRuntime(t)
	handle, err := runtime.SpawnTerminal(subprocess.TerminalSpawnSpec{
		Argv: []string{"/bin/sh", "-c", "printf ready; read line; printf 'got:%s' \"$line\""},
		Cwd:  t.TempDir(), Env: map[string]string{"PATH": "/usr/bin:/bin"}, Rows: 24, Cols: 80, GraceMs: 200,
	})
	if err != nil {
		t.Fatal(err)
	}
	if handle.Pid() <= 0 {
		t.Fatal("no pid")
	}
	reader := bufio.NewReader(handle.Output())
	var seen strings.Builder
	buf := make([]byte, 256)
	wrote := false
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		n, err := reader.Read(buf)
		seen.Write(buf[:n])
		if !wrote && strings.Contains(seen.String(), "ready") {
			wrote = true
			if err := handle.Write("abc\n"); err != nil {
				t.Fatal(err)
			}
		}
		if err != nil {
			break
		}
	}
	if !strings.Contains(seen.String(), "got:abc") {
		t.Fatalf("%q", seen.String())
	}
	select {
	case <-handle.Settled():
	case <-time.After(10 * time.Second):
		t.Fatal("terminal did not settle")
	}
	outcome, err := handle.Done()
	if err != nil || outcome.ExitCode == nil || *outcome.ExitCode != 0 {
		t.Fatalf("%+v %v", outcome, err)
	}
}

func TestShellActivityRewritesBashLaunch(t *testing.T) {
	activity, err := PrepareShellActivity(subprocess.TerminalSpawnSpec{Argv: []string{"/bin/bash", "-i"}, ShellActivity: true}, map[string]string{}, "linux")
	if err != nil || activity == nil {
		t.Fatalf("%v %v", activity, err)
	}
	defer activity.Dispose()
	argv := activity.Argv()
	if len(argv) != 4 || argv[1] != "--rcfile" || argv[3] != "-i" {
		t.Fatal(argv)
	}
	if got := activity.Inspect(1).State; got != "unknown" {
		t.Fatal(got)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(argv[2]), "state"), []byte("42:1:idle\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	first := activity.Inspect(42)
	if first.State != "idle" {
		t.Fatalf("%+v", first)
	}
	activity.Invalidate()
	if got := activity.Inspect(42); got.State != "unknown" || got.Revision <= first.Revision {
		t.Fatalf("%+v", got)
	}
	for _, unsupported := range [][]string{{"/bin/fish", "-i"}, {"/bin/bash", "-l", "-i"}} {
		if a, _ := PrepareShellActivity(subprocess.TerminalSpawnSpec{Argv: unsupported, ShellActivity: true}, nil, "linux"); a != nil {
			t.Fatal(unsupported)
		}
	}
}

func TestLeavesTheControlChannelAbsentOnAnOrdinarySpawn(t *testing.T) {
	runtime := mountRuntime(t)
	handle, err := runtime.Spawn(collectSpec("/bin/sh", "-c", "true"))
	if err != nil {
		t.Fatal(err)
	}
	if handle.Control() != nil {
		t.Fatal("an ordinary spawn published a control channel")
	}
	waitDone(t, handle)
}
