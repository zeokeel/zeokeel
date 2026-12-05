//go:build linux

// Host-independent regression for the not-started verdict's publication order.
//
// A scope launch that exits before its bootstrap consumed the launch request
// never started its target, so its verdict is the post-condition of the
// not-started outcome: whoever observed that outcome must already see the
// selector refusing the failed verdict. The systemd client and the
// `systemd-run` scope are scripted here, so the ordering is asserted on every
// Linux run instead of only on hosts where the real-scope cases can run.

package subprocesslocal

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// scriptedScopeHost writes a `systemd-run` stand-in plus the private socket
// table that names it as a live user manager. The stand-in emulates a
// transient scope: it consumes the launch request on every second invocation
// and exits immediately otherwise, which makes one launch "started" and the
// next "not started" without the test touching the file system between
// observing an outcome and selecting again.
func scriptedScopeHost(t *testing.T) LinuxScopeInternals {
	t.Helper()
	directory := t.TempDir()
	launcher := filepath.Join(directory, "systemd-run")
	counter := filepath.Join(directory, "scope-invocations")
	script := "#!/bin/sh\n" +
		"count=0\n" +
		"if [ -f '" + counter + "' ]; then count=$(cat '" + counter + "'); fi\n" +
		"count=$((count + 1))\n" +
		"printf '%s' \"$count\" > '" + counter + "'\n" +
		"if [ $((count % 2)) -eq 0 ]; then\n" +
		"  for arg in \"$@\"; do\n" +
		"    case \"$arg\" in */" + launchRequestFilename + ") rm -f \"$arg\" ;; esac\n" +
		"  done\n" +
		"fi\n" +
		"exit 0\n"
	if err := os.WriteFile(launcher, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	runtimeDirectory := filepath.Join(directory, "run-user")
	if err := os.MkdirAll(filepath.Join(runtimeDirectory, "systemd"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", runtimeDirectory)
	// /proc/net/unix shape: the flags field 0x00010000 marks a listening socket.
	socketTable := filepath.Join(directory, "unix-sockets")
	socket := filepath.Join(runtimeDirectory, "systemd", "private")
	line := "0000000000000000: 00000002 00000000 00010000 0001 01 4242 " + socket + "\n"
	if err := os.WriteFile(socketTable, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	return LinuxScopeInternals{
		SystemdRun:          launcher,
		BootstrapInvocation: []string{"/bin/false"},
		UnixSocketTable:     socketTable,
		SyncCommand: func(string, []string, map[string]string, time.Duration) systemctlResult {
			// The literal-argv probe and the manager confirmation both succeed.
			return systemctlResult{HasStatus: true, Stdout: "Version=252\n"}
		},
		Query: func(string, []string, map[string]string, time.Duration) systemctlResult {
			// The scripted scope leaves no unit behind.
			return systemctlResult{HasStatus: true, Stdout: "LoadState=not-found\nActiveState=inactive\n"}
		},
	}
}

// TestTheNotStartedVerdictIsPublishedWithItsOutcome pins the ordering rule on
// the runtime: a launch that could not start its target records its verdict
// while the outcome is being published, so the next selection probes again,
// while a launch that did start its target leaves the verdict alone. Done() is
// the only sync point; the rounds only widen the window for a verdict that a
// goroutine racing the observer would have recorded too late.
func TestTheNotStartedVerdictIsPublishedWithItsOutcome(t *testing.T) {
	runtime := mountRuntime(t)
	t.Setenv("TMPDIR", t.TempDir())
	runtime.ScopeInternals = scriptedScopeHost(t)

	// The first selection probes (generation 1); each verdict adds exactly one
	// probe because the launch that started its payload leaves it alone.
	generation := 1
	for round := 0; round < 4; round++ {
		// Odd invocation: the bootstrap (`/bin/false`) exits before consuming
		// the request, so this launch never starts its target.
		failed, err := runtime.Spawn(collectSpec("/bin/echo", "unused"))
		if err != nil {
			t.Fatal(err)
		}
		_, outcomeErr := failed.Done()
		var notStarted *LinuxScopeNotStartedError
		if !errors.As(outcomeErr, &notStarted) {
			t.Fatalf("round %d: expected a not-started error, got %v", round, outcomeErr)
		}
		failedDecision := runtime.scopeDecision()
		if failedDecision == nil || failedDecision.Kind != LinuxScopeKindScope ||
			failedDecision.Generation != generation {
			t.Fatalf("round %d: failed launch decision %+v", round, failedDecision)
		}
		if round > 0 && failedDecision.Probe != "" {
			t.Fatalf("round %d: a started launch invalidated the verdict: %+v", round, failedDecision)
		}
		if _, err := failed.WaitForExit(context.Background()); err != nil {
			t.Fatal(err)
		}

		// Even invocation: the scripted scope consumes the request, so this
		// launch starts. Selecting it must probe again instead of reusing the
		// failed scope's verdict.
		started, err := runtime.Spawn(collectSpec("/bin/echo", "recovered"))
		if err != nil {
			t.Fatal(err)
		}
		generation++
		probed := runtime.scopeDecision()
		if probed == nil || probed.Kind != LinuxScopeKindScope ||
			probed.Probe != LinuxProbeScopeNotStarted || probed.Generation != generation {
			t.Fatalf("round %d: decision after the failed launch %+v", round, probed)
		}
		outcome, err := started.Done()
		if err != nil || outcome.ExitCode == nil || *outcome.ExitCode != 0 {
			t.Fatalf("round %d: %+v %v", round, outcome, err)
		}
		if _, err := started.WaitForExit(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}
