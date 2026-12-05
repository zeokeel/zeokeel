// Port of DSH packages/experimental/forge-github/tests/gh.spec.ts.

package forgegithub

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeGh writes a POSIX stand-in for gh whose first argument selects its
// behavior.
func fakeGh(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gh")
	script := `#!/bin/sh
case "$1" in
  echo) printf "%s|" "$@"; printf "\nprompt=%s token=%s pager=[%s]\n" "$GH_PROMPT_DISABLED" "${GH_TOKEN:-unset}" "$GH_PAGER" ;;
  input) cat ;;
  fail) echo oops >&2; exit 3 ;;
  sleep) exec sleep 5 ;;
  big) head -c 5000 /dev/zero | tr "\0" x ;;
esac
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestGhRunnerDeliversInputOnStandardInput(t *testing.T) {
	run := GhRunnerFor(GhConfig{GhCommand: fakeGh(t), TimeoutMs: 5_000, MaxOutputBytes: 10_000})
	body := `{"body":"Check ` + "`$(secret)`" + `\n检查边界"}`
	output, err := run(context.Background(), []string{"input"}, &body)
	if err != nil {
		t.Fatal(err)
	}
	if output.ExitCode != 0 || output.Stdout != body || output.Stderr != "" {
		t.Fatalf("output = %+v", output)
	}
}

func TestGhRunnerRunsWithLiteralArgumentsAndScrubbedEnvironment(t *testing.T) {
	t.Setenv("GH_TOKEN", "secret-token")
	run := GhRunnerFor(GhConfig{GhCommand: fakeGh(t), TimeoutMs: 5_000, MaxOutputBytes: 10_000})

	output, err := run(context.Background(), []string{"echo", "a b", "--flag"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "echo|a b|--flag|\nprompt=1 token=unset pager=[]"
	if output.ExitCode != 0 || output.Stdout != want || output.Stderr != "" {
		t.Fatalf("output = %+v (stdout %q)", output, output.Stdout)
	}
}

func TestGhRunnerReturnsNonZeroExitWithStderr(t *testing.T) {
	run := GhRunnerFor(GhConfig{GhCommand: fakeGh(t), TimeoutMs: 5_000, MaxOutputBytes: 10_000})
	output, err := run(context.Background(), []string{"fail"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if output.ExitCode != 3 || output.Stdout != "" || output.Stderr != "oops" {
		t.Fatalf("output = %+v", output)
	}
}

func TestGhRunnerRejectsTimeout(t *testing.T) {
	run := GhRunnerFor(GhConfig{GhCommand: fakeGh(t), TimeoutMs: 100, MaxOutputBytes: 10_000})
	_, err := run(context.Background(), []string{"sleep"}, nil)
	var timedOut *GhTimeoutError
	if !errors.As(err, &timedOut) {
		t.Fatalf("error = %v", err)
	}
	if err.Error() != "gh sleep timed out after 100ms" {
		t.Fatalf("message = %q", err.Error())
	}
}

func TestGhRunnerRejectsWithTheAbortReason(t *testing.T) {
	run := GhRunnerFor(GhConfig{GhCommand: fakeGh(t), TimeoutMs: 5_000, MaxOutputBytes: 10_000})
	ctx, cancel := context.WithCancelCause(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel(errors.New("stop requested"))
	}()
	_, err := run(ctx, []string{"sleep"}, nil)
	if err == nil || err.Error() != "stop requested" {
		t.Fatalf("error = %v", err)
	}
}

func TestGhRunnerRejectsOutputBeyondMaxOutputBytes(t *testing.T) {
	run := GhRunnerFor(GhConfig{GhCommand: fakeGh(t), TimeoutMs: 5_000, MaxOutputBytes: 1_000})
	_, err := run(context.Background(), []string{"big"}, nil)
	var limited *GhOutputLimitError
	if !errors.As(err, &limited) {
		t.Fatalf("error = %v", err)
	}
	if err.Error() != "gh big output exceeds maxOutputBytes" {
		t.Fatalf("message = %q", err.Error())
	}
}

func TestGhRunnerReportsAnExecutableThatCannotStart(t *testing.T) {
	run := GhRunnerFor(GhConfig{GhCommand: filepath.Join(t.TempDir(), "missing-gh"), TimeoutMs: 5_000, MaxOutputBytes: 1_000})
	_, err := run(context.Background(), nil, nil)
	var unavailable *GhUnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("error = %v", err)
	}
	if !strings.HasPrefix(err.Error(), "gh could not start: ") {
		t.Fatalf("message = %q", err.Error())
	}
}
