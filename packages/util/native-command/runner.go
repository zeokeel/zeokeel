// Port of DSH packages/util/native-command/src/runner.ts.
//
// Shared no-shell `execFile` runner for host-native OS integrations.

package nativecommand

import (
	"context"
	"errors"
	"io/fs"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Window is the Windows startup visibility of a native command: `hidden` for
// background commands, `visible` for GUI launchers. Ignored elsewhere.
type Window string

// Window visibilities.
const (
	WindowHidden  Window = "hidden"
	WindowVisible Window = "visible"
)

// NativeCommandResult is the captured output of a command that exited 0.
type NativeCommandResult struct {
	Stdout string
	Stderr string
}

// NativeCommandRunner is the testable command boundary; native
// implementations never invoke a shell. ctx is DSH's AbortSignal.
type NativeCommandRunner func(ctx context.Context, command string, args []string, window Window) (NativeCommandResult, error)

// CommandError is DSH's rejected runner failure: Node's execFile error
// re-wrapped with `code`, `stdout`, and `stderr` attached.
type CommandError struct {
	// Message is Node's error message (`Command failed: …`, `spawn X ENOENT`,
	// `The operation was aborted`, `stdout maxBuffer length exceeded`).
	Message string
	// Code is the exit status (int) for a non-zero exit, a string error code
	// (`ENOENT`, `EACCES`, `ABORT_ERR`, `ERR_CHILD_PROCESS_STDIO_MAXBUFFER`),
	// or nil when the child was killed by a signal.
	Code any
	// Signal names the terminating signal when Code is nil.
	Signal string
	Stdout string
	Stderr string
	// Cause is the underlying failure (for an abort, the context's cause).
	Cause error
}

func (e *CommandError) Error() string { return e.Message }

// Unwrap exposes the cause.
func (e *CommandError) Unwrap() error { return e.Cause }

// ErrorCode returns err's CommandError code, or nil.
func ErrorCode(err error) any {
	var commandError *CommandError
	if errors.As(err, &commandError) {
		return commandError.Code
	}
	return nil
}

// maxBuffer is Node execFile's default per-stream capture limit.
const maxBuffer = 1024 * 1024

// cappedBuffer captures up to maxBuffer bytes and reports overflow once.
type cappedBuffer struct {
	data     []byte
	overflow func()
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	room := maxBuffer - len(b.data)
	if len(p) > room {
		b.data = append(b.data, p[:max(room, 0)]...)
		b.overflow()
		return len(p), nil
	}
	b.data = append(b.data, p...)
	return len(p), nil
}

// abortCause is the error a cancelled ctx rejects with (DSH
// `signal.throwIfAborted()` throws the abort reason).
func abortCause(ctx context.Context) error {
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return ctx.Err()
}

// RunNativeCommand runs a host command with UTF-8 stdio, abort propagation,
// and explicit GUI visibility. args is argv (never a shell string). It returns
// captured stdout/stderr on exit 0 and a *CommandError otherwise.
func RunNativeCommand(ctx context.Context, command string, args []string, window Window) (NativeCommandResult, error) {
	if ctx.Err() != nil {
		return NativeCommandResult{}, &CommandError{Message: "The operation was aborted", Code: "ABORT_ERR", Cause: abortCause(ctx)}
	}
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	cmd := exec.CommandContext(runCtx, command, args...)
	configureWindow(cmd, window)
	// Node kills with SIGTERM; a grandchild that keeps the pipes open is cut
	// loose after waitDelay instead of pinning the call (see PARITY.md).
	cmd.Cancel = func() error { return terminate(cmd) }
	cmd.WaitDelay = waitDelay
	var overflowed string
	var once sync.Once
	overflow := func(stream string) func() {
		return func() {
			once.Do(func() {
				overflowed = stream
				cancelRun()
			})
		}
	}
	stdout := &cappedBuffer{overflow: overflow("stdout")}
	stderr := &cappedBuffer{overflow: overflow("stderr")}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return NativeCommandResult{}, &CommandError{Message: "The operation was aborted", Code: "ABORT_ERR", Cause: abortCause(ctx)}
		}
		code := spawnCode(err)
		message := "spawn " + command
		if code != nil {
			message += " " + code.(string)
		} else {
			message += " " + err.Error()
		}
		return NativeCommandResult{}, &CommandError{Message: message, Code: code, Cause: err}
	}
	err := cmd.Wait()
	out := NativeCommandResult{Stdout: string(stdout.data), Stderr: string(stderr.data)}
	switch {
	case overflowed != "":
		return out, &CommandError{Message: overflowed + " maxBuffer length exceeded",
			Code: "ERR_CHILD_PROCESS_STDIO_MAXBUFFER", Stdout: out.Stdout, Stderr: out.Stderr}
	case err == nil:
		return out, nil
	case ctx.Err() != nil:
		return out, &CommandError{Message: "The operation was aborted", Code: "ABORT_ERR",
			Stdout: out.Stdout, Stderr: out.Stderr, Cause: abortCause(ctx)}
	}
	return out, exitError(command, args, err, out)
}

// waitDelay bounds how long a terminated command's pipes may stay open.
const waitDelay = 2 * time.Second

// exitError mirrors Node's `Command failed: <cmd>\n<stderr>`.
func exitError(command string, args []string, err error, out NativeCommandResult) error {
	message := "Command failed: " + strings.Join(append([]string{command}, args...), " ") + "\n" + out.Stderr
	failure := &CommandError{Message: message, Stdout: out.Stdout, Stderr: out.Stderr, Cause: err}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if signal := exitSignal(exitErr); signal != "" {
			failure.Signal = signal
			return failure
		}
		failure.Code = exitErr.ExitCode()
		return failure
	}
	failure.Code = spawnCode(err)
	return failure
}

// spawnCode maps a start failure to Node's errno code string.
func spawnCode(err error) any {
	switch {
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, fs.ErrNotExist):
		return "ENOENT"
	case errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EACCES):
		return "EACCES"
	case errors.Is(err, syscall.ENOTDIR):
		return "ENOTDIR"
	}
	return nil
}
