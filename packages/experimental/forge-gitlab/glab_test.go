// Port of DSH tests/glab.spec.ts.

package forgegitlab

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeGlabExecutable writes a POSIX stand-in for glab whose first argument
// selects its behavior.
func fakeGlabExecutable(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "glab")
	script := strings.Join([]string{
		"#!/bin/sh",
		`case "$1" in`,
		`  echo) printf "%s|" "$@"; printf "\nprompt=%s update=%s telemetry=%s host=%s repo=%s token=%s cwd=%s\n" "$GLAB_NO_PROMPT" "$GLAB_CHECK_UPDATE" "$GLAB_SEND_TELEMETRY" "${GITLAB_HOST:-unset}" "${GITLAB_REPO:-unset}" "${GITLAB_TOKEN:-unset}" "$(pwd -P)" ;;`,
		"  input) cat ;;",
		`  file) printf "line\n\n" ;;`,
		"  fail) echo oops >&2; exit 3 ;;",
		// exec, so the deadline kill reaches the process holding the pipes.
		"  sleep) exec sleep 5 ;;",
		`  big) head -c 5000 /dev/zero | tr "\0" x ;;`,
		"esac",
		"",
	}, "\n")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake glab: %v", err)
	}
	return path
}

// requirePOSIX skips on the platform whose shell cannot run the POSIX shim,
// as DSH's `describe.skipIf(process.platform === 'win32')` does.
func requirePOSIX(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the recording glab shim is a POSIX shell script (DSH skips win32 too)")
	}
}

func newTestRunner(t *testing.T, timeoutMs int64, maxOutputBytes int) GlabRunner {
	t.Helper()
	return NewGlabRunner(GlabConfig{GlabCommand: fakeGlabExecutable(t), TimeoutMs: timeoutMs, MaxOutputBytes: maxOutputBytes})
}

func TestDeliversRequestJSONThroughStdinWithoutInterpretingShellSyntax(t *testing.T) {
	requirePOSIX(t)
	runner := newTestRunner(t, 5000, 10000)
	body := `{"query":"query { currentUser { username } }","note":"` + "`$(secret)` 检查" + `"}`
	got, err := runner(context.Background(), []string{"input"}, &body)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if got.ExitCode != 0 || got.Stdout != body || got.Stderr != "" {
		t.Errorf("got %+v; want the body echoed", got)
	}
}

func TestKeepsTheFinalNewlinesOfARawFileRead(t *testing.T) {
	requirePOSIX(t)
	runner := newTestRunner(t, 5000, 10000)
	got, err := runner(context.Background(), []string{"file"}, nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if got.Stdout != "line\n\n" || got.ExitCode != 0 || got.Stderr != "" {
		t.Errorf("got %+v", got)
	}
}

func TestRunsGlabInTheTemporaryDirectoryWithoutRedirectingVariables(t *testing.T) {
	requirePOSIX(t)
	t.Setenv("GITLAB_HOST", "elsewhere.test")
	t.Setenv("GITLAB_REPO", "other/repo")
	t.Setenv("GITLAB_TOKEN", "secret-token")
	runner := newTestRunner(t, 5000, 10000)
	got, err := runner(context.Background(), []string{"echo", "a b", "--flag"}, nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	resolved, resolveErr := filepath.EvalSymlinks(os.TempDir())
	if resolveErr != nil {
		resolved = os.TempDir()
	}
	want := "echo|a b|--flag|\nprompt=1 update=false telemetry=false host=unset repo=unset token=unset cwd=" + resolved + "\n"
	if got.Stdout != want || got.Stderr != "" || got.ExitCode != 0 {
		t.Errorf("stdout = %q; want %q", got.Stdout, want)
	}
}

func TestReturnsANonzeroExitCodeWithItsStderr(t *testing.T) {
	requirePOSIX(t)
	runner := newTestRunner(t, 5000, 10000)
	got, err := runner(context.Background(), []string{"fail"}, nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if got.ExitCode != 3 || got.Stdout != "" || got.Stderr != "oops\n" {
		t.Errorf("got %+v", got)
	}
}

func TestRejectsWhenGlabOutlivesTheTimeout(t *testing.T) {
	requirePOSIX(t)
	runner := newTestRunner(t, 100, 10000)
	_, err := runner(context.Background(), []string{"sleep"}, nil)
	var timeout *GlabTimeoutError
	if !errors.As(err, &timeout) {
		t.Fatalf("error = %v; want GlabTimeoutError", err)
	}
	if timeout.Message != "glab sleep timed out after 100ms" {
		t.Errorf("message = %q", timeout.Message)
	}
}

func TestRejectsWithTheAbortReasonWhenCancelled(t *testing.T) {
	requirePOSIX(t)
	runner := newTestRunner(t, 5000, 10000)
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	time.AfterFunc(50*time.Millisecond, func() { cancel(errors.New("stop requested")) })
	_, err := runner(ctx, []string{"sleep"}, nil)
	if err == nil || err.Error() != "stop requested" {
		t.Fatalf("error = %v; want stop requested", err)
	}
}

func TestRejectsOutputBeyondMaxOutputBytes(t *testing.T) {
	requirePOSIX(t)
	runner := newTestRunner(t, 5000, 1000)
	_, err := runner(context.Background(), []string{"big"}, nil)
	var limit *GlabOutputLimitError
	if !errors.As(err, &limit) {
		t.Fatalf("error = %v; want GlabOutputLimitError", err)
	}
	if limit.Message != "glab big output exceeds maxOutputBytes" {
		t.Errorf("message = %q", limit.Message)
	}
}

func TestReportsAnExecutableThatCannotStart(t *testing.T) {
	requirePOSIX(t)
	runner := NewGlabRunner(GlabConfig{GlabCommand: filepath.Join(t.TempDir(), "missing-glab"), TimeoutMs: 5000, MaxOutputBytes: 1000})
	_, err := runner(context.Background(), nil, nil)
	var unavailable *GlabUnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("error = %v; want GlabUnavailableError", err)
	}
	if !strings.HasPrefix(unavailable.Message, "glab could not start: ") {
		t.Errorf("message = %q", unavailable.Message)
	}
}
