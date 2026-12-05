//go:build windows

// Ports the Windows side of DSH packages/ssh/ssh-helper-runtime's SEA
// semantics. DSH ships this carrier only for POSIX hosts (its notes exclude
// Windows from the packaging matrix), so nothing exercised these decisions on
// Windows before; the Go carrier is one static executable on every platform,
// and the worker-selection contract must therefore hold on Windows too.
//
// The assertions are the USER-VISIBLE half of the SEA behaviour:
//
//   - the packaged executable is self-contained (no Node, no native addon, no
//     files beside it) and reports the helper's own protocol failures;
//   - both worker-selection environment variables are consumed (removed from
//     the environment) and refuse with exit 127 plus one signature line,
//     because this build carries neither a Node runtime nor a separate
//     subprocess runner.
//
// Runs on the Windows runner (.github/workflows/windows-parity.yml); on Linux
// `GOOS=windows go vet` only type-checks it.

package sshhelperruntime

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// packagedExecutable builds the real `apps/ssh-helper` artifact for this host
// (Windows) and returns its path. The build is the point of the test: it
// proves the carrier needs no separate runtime bundle.
func packagedExecutable(t *testing.T) string {
	t.Helper()
	goTool, err := exec.LookPath("go")
	if err != nil {
		if os.Getenv("ZEOKEEL_REQUIRE_GO") == "1" {
			t.Fatalf("environment missing: no go toolchain on PATH to build the helper artifact: %v", err)
		}
		t.Skip("environment missing: no go toolchain on PATH to build the helper artifact")
	}
	root, err := moduleRoot()
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "ssh-helper.exe")
	command := exec.CommandContext(context.Background(), goTool, "build", "-tags", "purego", "-trimpath", "-o", target, "./apps/ssh-helper")
	command.Dir = root
	command.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("building apps/ssh-helper: %v\n%s", err, output)
	}
	return target
}

// moduleRoot walks up from the test's working directory to the go.mod root.
func moduleRoot() (string, error) {
	directory, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(directory, "go.mod")); err == nil {
			return directory, nil
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			return "", errors.New("no go.mod above the test working directory")
		}
		directory = parent
	}
}

// runPackaged runs the artifact with the given environment and argv, in an
// empty directory with a scrubbed PATH, and returns its exit code and stderr.
func runPackaged(t *testing.T, executable string, environment []string, args ...string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, executable, args...)
	command.Dir = t.TempDir()
	// A scrubbed environment: no NODE, no npm, no module search path.
	systemRoot := os.Getenv("SystemRoot")
	command.Env = append([]string{
		"SystemRoot=" + systemRoot,
		"PATH=" + systemRoot + `\System32`,
		// A real temp root, but with no NODE_*, npm or module search path.
		"TEMP=" + os.Getenv("TEMP"),
		"TMP=" + os.Getenv("TMP"),
	}, environment...)
	command.Stdin = strings.NewReader("")
	var stderr strings.Builder
	command.Stdout = io.Discard
	command.Stderr = &stderr
	err := command.Run()
	if ctx.Err() != nil {
		t.Fatalf("the packaged helper hung: %v (stderr %q)", ctx.Err(), stderr.String())
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), stderr.String()
	}
	if err != nil {
		t.Fatalf("running the packaged helper: %v (stderr %q)", err, stderr.String())
	}
	return 0, stderr.String()
}

// TestPackagedExecutableRunsWithoutAnyNodeRuntime is the user-visible SEA
// guarantee: the artifact is one self-contained file, so it starts the real
// helper entry and reports its own failures (here DSH's POSIX-host refusal)
// with its own signature line — with no Node, no
// native addon and no files beside it.
func TestPackagedExecutableRunsWithoutAnyNodeRuntime(t *testing.T) {
	executable := packagedExecutable(t)
	// DSH runSshHelper refuses non-POSIX hosts before touching the protocol,
	// so on Windows the self-contained artifact starts and reports exactly
	// that refusal with its own signature line (exit 127).
	code, stderr := runPackaged(t, executable, nil)
	if code != 127 || !strings.Contains(stderr, "SSH helper requires a POSIX host") {
		t.Fatalf("exit = %d, want 127 with the POSIX-host refusal (stderr %q)", code, stderr)
	}
	// The helper accepts no command arguments (DSH helper-entry contract).
	code, stderr = runPackaged(t, executable, nil, "unexpected-argument")
	if code != 127 || !strings.Contains(stderr, "SSH helper accepts no command arguments") {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
}

// TestPackagedExecutableRefusesTheTwoWorkerSelections covers the carrier
// decision the user can trigger through the environment: both selections are
// consumed and refused with exit 127 and one actionable signature line.
func TestPackagedExecutableRefusesTheTwoWorkerSelections(t *testing.T) {
	executable := packagedExecutable(t)
	code, stderr := runPackaged(t, executable, []string{PtcRuntimeNodeEnv + "=1"})
	if code != 127 {
		t.Fatalf("PTC selection exit = %d, want 127 (stderr %q)", code, stderr)
	}
	for _, want := range []string{"PTC worker requires a Node runtime", "launch.kind=node-script"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, want it to carry %q", stderr, want)
		}
	}
	code, stderr = runPackaged(t, executable, []string{SubprocessRunnerEnv + "=windows"})
	if code != 127 || !strings.Contains(stderr, `subprocess runner "windows" is not part of this helper build`) {
		t.Fatalf("runner selection exit = %d, stderr = %q", code, stderr)
	}
}

// TestWindowsCarrierConsumesTheSelectionsBeforeDispatch is the in-process
// half: the selections never reach the helper, and the environment is
// cleaned even when the selection is refused.
func TestWindowsCarrierConsumesTheSelectionsBeforeDispatch(t *testing.T) {
	previous := helperMain
	helperMain = func([]string, io.Reader, io.Writer, io.Writer) int {
		t.Fatal("the helper must not start behind a worker selection")
		return 0
	}
	t.Cleanup(func() { helperMain = previous })
	t.Setenv(SubprocessRunnerEnv, "windows")
	t.Setenv(PtcRuntimeNodeEnv, "1")
	var stderr strings.Builder
	if code := RunSshHelperRuntime(nil, strings.NewReader(""), io.Discard, &stderr); code != 127 {
		t.Fatalf("exit = %d, stderr = %q", code, stderr.String())
	}
	for _, name := range []string{PtcRuntimeNodeEnv, SubprocessRunnerEnv} {
		if _, ok := os.LookupEnv(name); ok {
			t.Fatalf("%s survived dispatch", name)
		}
	}
	helperMain = previous
	// With no selection the real helper runs and reports its own failure.
	stderr.Reset()
	if code := RunSshHelperRuntime([]string{"unexpected"}, strings.NewReader(""), io.Discard, &stderr); code != 127 ||
		!strings.Contains(stderr.String(), "SSH helper accepts no command arguments") {
		t.Fatalf("exit = %d, stderr = %q", code, stderr.String())
	}
}
