//go:build unix

// Port of DSH packages/util/native-command/tests/native-command.spec.ts. DSH
// drives `node -e`; these use /bin/sh, which every POSIX host carries.

package nativecommand

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRunNativeCommandCapturesUTF8StdoutAndStderr(t *testing.T) {
	result, err := RunNativeCommand(context.Background(), "sh", []string{"-c", `printf 'out✓'; printf err >&2`}, WindowHidden)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, result, NativeCommandResult{Stdout: "out✓", Stderr: "err"})
}

func TestRunNativeCommandRejectsNonZeroExitWithCodeAndOutput(t *testing.T) {
	_, err := RunNativeCommand(context.Background(), "sh", []string{"-c", `printf partial; printf boom >&2; exit 3`}, WindowHidden)
	var failure *CommandError
	if !errors.As(err, &failure) {
		t.Fatalf("err = %v", err)
	}
	eq(t, failure.Code, any(3))
	eq(t, failure.Stdout, "partial")
	eq(t, failure.Stderr, "boom")
	if failure.Cause == nil || !strings.HasPrefix(failure.Message, "Command failed: sh -c ") {
		t.Fatalf("failure = %#v", failure)
	}
}

func TestRunNativeCommandRejectsMissingExecutableWithENOENT(t *testing.T) {
	_, err := RunNativeCommand(context.Background(), "dsh-definitely-missing-command", nil, WindowHidden)
	eq(t, ErrorCode(err), any("ENOENT"))
	eq(t, err.Error(), "spawn dsh-definitely-missing-command ENOENT")
}

func TestRunNativeCommandTerminatesTheChildWhenAborted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := RunNativeCommand(ctx, "sh", []string{"-c", "sleep 60"}, WindowHidden)
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		eq(t, ErrorCode(err), any("ABORT_ERR"))
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v does not carry the abort reason", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("child was not terminated")
	}
}

func TestRunNativeCommandRejectsAnAlreadyAbortedSignal(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := RunNativeCommand(ctx, "sh", []string{"-c", "true"}, WindowHidden)
	eq(t, ErrorCode(err), any("ABORT_ERR"))
}

// Node's execFile default maxBuffer (1 MiB) bounds each stream.
func TestRunNativeCommandEnforcesMaxBuffer(t *testing.T) {
	result, err := RunNativeCommand(context.Background(), "sh", []string{"-c", "head -c 2000000 /dev/zero"}, WindowHidden)
	eq(t, ErrorCode(err), any("ERR_CHILD_PROCESS_STDIO_MAXBUFFER"))
	eq(t, err.Error(), "stdout maxBuffer length exceeded")
	eq(t, len(result.Stdout), 1024*1024)
}
