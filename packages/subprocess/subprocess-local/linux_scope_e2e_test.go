//go:build linux

// Real user-systemd scope coverage: these cases start `systemd-run --user
// --scope` for real and assert the launch, the exit facts, the managed range,
// and the cleanup. Where the host has no user manager they skip with a stated
// environment reason instead of passing vacuously.

package subprocesslocal

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// requireUserSystemdScope points the provider at this host's user manager and
// skips with an explicit environment reason when there is none. The skip is a
// statement about the host, never a claim that the scope path passed.
func requireUserSystemdScope(t *testing.T) {
	t.Helper()
	if hostPlatform() != "linux" {
		t.Skip("environment does not support a user-systemd scope: not a Linux host")
	}
	runtimeDirectory := "/run/user/" + strconv.Itoa(os.Getuid())
	socket := filepath.Join(runtimeDirectory, "systemd", "private")
	if _, err := os.Stat(socket); err != nil {
		t.Skipf("environment does not support a user-systemd scope: no user manager socket at %s (%v)", socket, err)
	}
	t.Setenv("XDG_RUNTIME_DIR", runtimeDirectory)
	if _, ok := probeLinuxScope(LinuxScopeInternals{}); !ok {
		t.Skip("environment does not support a user-systemd scope: the systemd-run --user --scope probe failed")
	}
}

// collectOutput reads a collected stream after settlement (the collector is
// sealed before the outcome resolves, so one read sees everything retained).
func collectOutput(t *testing.T, reader subprocess.OutputReader) string {
	t.Helper()
	if reader == nil {
		t.Fatal("no collected reader")
	}
	return reader.ReadFromByte(0).Text
}

// cmdlinePids lists the pids whose command line contains marker.
func cmdlinePids(t *testing.T, marker string) []int {
	t.Helper()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatal(err)
	}
	var pids []int
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		line, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if err != nil || len(line) == 0 {
			continue
		}
		if strings.Contains(strings.ReplaceAll(string(line), "\x00", " "), marker) {
			pids = append(pids, pid)
		}
	}
	return pids
}

func TestScopeLaunchRunsTheTargetInATransientScope(t *testing.T) {
	requireUserSystemdScope(t)
	// Keep this test's private launch files visible for the cleanup assertion.
	t.Setenv("TMPDIR", t.TempDir())
	runtime := mountRuntime(t)
	cwd := t.TempDir()
	spec := collectSpec("/bin/sh", "-c",
		`printf 'arg=%s\n' "$1"; printf 'cwd=%s\n' "$PWD"; printf 'mark=%s\n' "$MARK"; cat /proc/self/cgroup; exit 7`,
		"sh", "val$HOME")
	spec.Cwd = cwd
	spec.Env = map[string]*string{"PATH": subprocess.Str("/usr/bin:/bin"), "MARK": subprocess.Str("env-word")}
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := handle.Done()
	if err != nil {
		t.Fatalf("scope launch failed: %v", err)
	}
	if outcome.Signal != "" || outcome.ExitCode == nil || *outcome.ExitCode != 7 {
		t.Fatalf("outcome %+v", outcome)
	}
	text := collectOutput(t, handle.Collected().Stdout)
	// systemd-run must not expand the target's argv (--expand-environment=no).
	if !strings.Contains(text, "arg=val$HOME") {
		t.Fatalf("argv was not literal: %q", text)
	}
	// sh reports $PWD as its physical getcwd (no PWD is passed in).
	physicalCwd, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "cwd="+physicalCwd) {
		t.Fatalf("cwd was not restored: %q", text)
	}
	if !strings.Contains(text, "mark=env-word") {
		t.Fatalf("environment was not restored: %q", text)
	}
	if !strings.Contains(text, "dsh-subprocess-") || !strings.Contains(text, ".scope") {
		t.Fatalf("target did not run inside a transient scope: %q", text)
	}
	// The provider really selected the scope for this launch.
	if runtime.scopeDecision() == nil || runtime.scopeDecision().Kind != LinuxScopeKindScope ||
		runtime.scopeDecision().Probe != LinuxProbeFirst {
		t.Fatalf("decision %+v", runtime.scopeDecision())
	}
	if ok, err := handle.WaitForExit(context.Background()); err != nil || !ok {
		t.Fatalf("managed range did not settle: %v %v", ok, err)
	}
	// The private launch files are removed once the range is gone.
	waitUntil(t, func() bool {
		entries, err := os.ReadDir(os.Getenv("TMPDIR"))
		if err != nil {
			return false
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), linuxLaunchDirectoryPrefix) {
				return false
			}
		}
		return true
	})
}

func TestScopeLaunchReportsThePayloadTerminationStatus(t *testing.T) {
	requireUserSystemdScope(t)
	runtime := mountRuntime(t)
	for _, testCase := range []struct {
		name   string
		script string
		signal string
	}{
		// systemd-run re-raises the payload's terminating signal in itself, so
		// the direct child's wait status keeps Node's (code null, signal name).
		{name: "term", script: "kill -TERM $$", signal: "SIGTERM"},
		{name: "kill", script: "kill -KILL $$", signal: "SIGKILL"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			spec := collectSpec("/bin/sh", "-c", testCase.script)
			handle, err := runtime.Spawn(spec)
			if err != nil {
				t.Fatal(err)
			}
			outcome, err := handle.Done()
			if err != nil {
				t.Fatalf("a terminated payload is not a startup failure: %v", err)
			}
			if outcome.Signal != testCase.signal || outcome.ExitCode != nil {
				t.Fatalf("outcome %+v, want signal %s", outcome, testCase.signal)
			}
			if _, err := handle.WaitForExit(context.Background()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestScopeRangeKeepsAndReapsAnEscapedDescendant(t *testing.T) {
	requireUserSystemdScope(t)
	runtime := mountRuntime(t)
	const marker = "sleep 12345"
	spec := collectSpec("/bin/sh", "-c", `setsid sh -c "sleep 12345" >/dev/null 2>&1 & exit 3`)
	handle, err := runtime.Spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	if outcome, err := handle.Done(); err != nil || outcome.ExitCode == nil || *outcome.ExitCode != 3 {
		t.Fatalf("%+v %v", outcome, err)
	}
	// The setsid escapee left the process group but not the scope's cgroup.
	waitUntil(t, func() bool { return len(cmdlinePids(t, marker)) > 0 })
	bounded, cancel := context.WithTimeout(context.Background(), 750*time.Millisecond)
	defer cancel()
	settled, err := handle.WaitForExit(bounded)
	if err != nil {
		t.Fatal(err)
	}
	if settled {
		t.Fatal("the managed range reported empty while an escaped descendant still ran")
	}
	// The scope owner reaps the whole cgroup, not just the process group.
	handle.Terminate()
	if ok, err := handle.WaitForExit(context.Background()); err != nil || !ok {
		t.Fatalf("range did not settle after termination: %v %v", ok, err)
	}
	waitUntil(t, func() bool { return len(cmdlinePids(t, marker)) == 0 })
}

func TestScopeReprobesAfterALaunchThatNeverStarted(t *testing.T) {
	requireUserSystemdScope(t)
	runtime := mountRuntime(t)
	// A bootstrap that exits without consuming its request: the target never ran.
	runtime.ScopeInternals = LinuxScopeInternals{BootstrapInvocation: []string{"/bin/false"}}
	handle, err := runtime.Spawn(collectSpec("/bin/echo", "unused"))
	if err != nil {
		t.Fatal(err)
	}
	_, outcomeErr := handle.Done()
	var notStarted *LinuxScopeNotStartedError
	if !errors.As(outcomeErr, &notStarted) {
		t.Fatalf("expected a not-started error, got %v", outcomeErr)
	}
	firstDecision := runtime.scopeDecision()
	if firstDecision == nil || firstDecision.Generation != 1 {
		t.Fatalf("decision %+v", firstDecision)
	}
	if _, err := handle.WaitForExit(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The next launch probes again instead of trusting the failed verdict.
	runtime.ScopeInternals = LinuxScopeInternals{}
	second, err := runtime.Spawn(collectSpec("/bin/echo", "recovered"))
	if err != nil {
		t.Fatal(err)
	}
	if outcome, err := second.Done(); err != nil || outcome.ExitCode == nil || *outcome.ExitCode != 0 {
		t.Fatalf("%+v %v", outcome, err)
	}
	if runtime.scopeDecision() == nil || runtime.scopeDecision().Probe != LinuxProbeScopeNotStarted ||
		runtime.scopeDecision().Generation != 2 {
		t.Fatalf("decision after the failed launch %+v", runtime.scopeDecision())
	}
	if _, err := second.WaitForExit(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestWithoutAUserManagerTheRuntimeFallsBack(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	runtime := mountRuntime(t)
	handle, err := runtime.Spawn(collectSpec("/bin/echo", "fallback"))
	if err != nil {
		t.Fatal(err)
	}
	if outcome, err := handle.Done(); err != nil || outcome.ExitCode == nil || *outcome.ExitCode != 0 {
		t.Fatalf("%+v %v", outcome, err)
	}
	if text := collectOutput(t, handle.Collected().Stdout); !strings.Contains(text, "fallback") {
		t.Fatalf("%q", text)
	}
	// Selection fell back to the detached process group instead of a scope.
	if runtime.scopeDecision() != nil {
		t.Fatalf("decision %+v", runtime.scopeDecision())
	}
}

func TestTerminalScopeRunsTheShellInATransientScope(t *testing.T) {
	requireUserSystemdScope(t)
	runtime := mountRuntime(t)
	spec := ptySpec(t, "/bin/sh", "-c", `printf 'cgroup='; cat /proc/self/cgroup; printf 'roof\n'; exit 0`)
	spec.TerminalType = "xterm"
	handle, err := runtime.SpawnTerminal(spec)
	if err != nil {
		t.Fatal(err)
	}
	reader := readTerminal(t, handle)
	text := readUntil(t, reader, "roof", 20*time.Second)
	if !strings.Contains(text, "dsh-terminal-") || !strings.Contains(text, ".scope") {
		t.Fatalf("terminal target did not run inside a transient scope: %q", text)
	}
	select {
	case <-handle.Settled():
	case <-time.After(20 * time.Second):
		t.Fatal("terminal never settled")
	}
	if outcome, err := handle.Done(); err != nil || outcome.ExitCode == nil || *outcome.ExitCode != 0 {
		t.Fatalf("%+v %v", outcome, err)
	}
	if runtime.scopeDecision() == nil || runtime.scopeDecision().Kind != LinuxScopeKindScope {
		t.Fatalf("decision %+v", runtime.scopeDecision())
	}
}
