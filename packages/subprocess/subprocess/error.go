// Port of DSH packages/subprocess/subprocess/src/error.ts.
//
// Machine-routable subprocess failures shared by every `ctx.subprocess`
// provider and its consumers.

package subprocess

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strconv"
	"syscall"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// SubprocessErrorCode is one code from SubprocessErrorCodes.
type SubprocessErrorCode = string

// Every SubprocessError code (DSH `SUBPROCESS_ERROR_CODES`):
//   - SUBPROCESS_INVALID_ARGV — the request names no program; the caller fixes its argv.
//   - SUBPROCESS_EXECUTABLE_NOT_FOUND — executable lookup found no executable file.
//   - SUBPROCESS_SPAWN_NOT_FOUND — the platform reported ENOENT for the program or the working directory.
//   - SUBPROCESS_SPAWN_FAILED — the platform refused the spawn for another reason; the cause holds the original error.
//   - SUBPROCESS_RUNNER_FAILED — the provider's private runner exited or reported a result before proving the process range empty.
//   - SUBPROCESS_RUNNER_IPC_FAILED — the provider's private runner channel was missing or carried a malformed message.
//   - SUBPROCESS_PTY_UNAVAILABLE — the host cannot load its terminal implementation.
const (
	CodeInvalidArgv        SubprocessErrorCode = "SUBPROCESS_INVALID_ARGV"
	CodeExecutableNotFound SubprocessErrorCode = "SUBPROCESS_EXECUTABLE_NOT_FOUND"
	CodeSpawnNotFound      SubprocessErrorCode = "SUBPROCESS_SPAWN_NOT_FOUND"
	CodeSpawnFailed        SubprocessErrorCode = "SUBPROCESS_SPAWN_FAILED"
	CodeRunnerFailed       SubprocessErrorCode = "SUBPROCESS_RUNNER_FAILED"
	CodeRunnerIpcFailed    SubprocessErrorCode = "SUBPROCESS_RUNNER_IPC_FAILED"
	CodePtyUnavailable     SubprocessErrorCode = "SUBPROCESS_PTY_UNAVAILABLE"
)

// SubprocessErrorCodes lists every SubprocessError code in DSH order.
var SubprocessErrorCodes = []SubprocessErrorCode{
	CodeInvalidArgv,
	CodeExecutableNotFound,
	CodeSpawnNotFound,
	CodeSpawnFailed,
	CodeRunnerFailed,
	CodeRunnerIpcFailed,
	CodePtyUnavailable,
}

// SubprocessError is a subprocess failure carrying a stable code. It embeds
// the shared HarnessError so dsherror.CodeOf routes it.
type SubprocessError struct {
	*dsherror.HarnessError
}

// NewSubprocessError builds a SubprocessError (DSH `new SubprocessError(message, code, { cause })`).
func NewSubprocessError(message string, code SubprocessErrorCode, cause error) *SubprocessError {
	return &SubprocessError{dsherror.Named("SubprocessError", message, code, cause)}
}

// NewExecutableNotFoundError is DSH `SubprocessExecutableNotFoundError`:
// executable lookup completed without finding an executable file.
func NewExecutableNotFoundError(message string, cause error) *SubprocessError {
	return &SubprocessError{dsherror.Named("SubprocessExecutableNotFoundError", message, CodeExecutableNotFound, cause)}
}

// Unwrap exposes the HarnessError so errors.As finds both layers.
func (e *SubprocessError) Unwrap() error { return e.HarnessError }

// IsSubprocessError reports whether err carries a SubprocessError with code
// (any code when code is "").
func IsSubprocessError(err error, code SubprocessErrorCode) bool {
	var target *SubprocessError
	if !errors.As(err, &target) {
		return false
	}
	return code == "" || target.Code == code
}

// SpawnErrno extracts the Node-style string errno (`ENOENT`, `EACCES`, …)
// from a Go spawn error, "" when the error carries none.
//
// A value carrying a Node-style string `code` (an error revived from a
// provider runner, e.g. the Linux scope bootstrap's startup-error record)
// reports that code, as DSH's subprocessSpawnFailure reads `error.code`.
func SpawnErrno(err error) string {
	var coded interface{ NodeErrorCode() string }
	if errors.As(err, &coded) {
		if code := coded.NodeErrorCode(); code != "" {
			return code
		}
	}
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, os.ErrNotExist) {
		return "ENOENT"
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		if name := errnoName(errno); name != "" {
			return name
		}
		return "E" + strconv.Itoa(int(errno))
	}
	return ""
}

// SubprocessSpawnFailure classifies a spawn rejection for a consumer that
// reports it as its own failure. A platform spawn error (one carrying an
// errno) becomes SUBPROCESS_SPAWN_NOT_FOUND for ENOENT and
// SUBPROCESS_SPAWN_FAILED otherwise, with the original kept as cause. Every
// other value, including a HarnessError, is returned unchanged.
func SubprocessSpawnFailure(err error, program string) error {
	if err == nil {
		return nil
	}
	var harness *dsherror.HarnessError
	if errors.As(err, &harness) {
		return err
	}
	errno := SpawnErrno(err)
	if errno == "" {
		return err
	}
	detail := err.Error()
	if errno == "ENOENT" {
		return NewSubprocessError(
			fmt.Sprintf("cannot start %s: the program or the working directory does not exist (%s)", jsonQuote(program), detail),
			CodeSpawnNotFound, err)
	}
	return NewSubprocessError(fmt.Sprintf("cannot start %s: %s", jsonQuote(program), detail), CodeSpawnFailed, err)
}
