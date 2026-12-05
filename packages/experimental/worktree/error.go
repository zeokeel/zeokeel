// Port of DSH packages/experimental/worktree/src/error.ts: machine-routable
// worktree creation, entry, exit, and restoration failures.

package worktree

import (
	"errors"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// WorktreeErrorCode is one code from WorktreeErrorCodes.
type WorktreeErrorCode = string

// Every WorktreeError code:
//   - WORKTREE_INVALID_ARGUMENT — the branch name, start revision, or restoration request violates a documented
//     constraint; correct it and retry.
//   - WORKTREE_ALREADY_EXISTS — the branch or checkout path already exists; choose another name or reuse the existing checkout.
//   - WORKTREE_LOCKED — Git keeps the missing checkout's registration locked; unlock it before restoring.
//   - WORKTREE_NOT_FOUND — the pool of the checkout the Session works in holds no registered worktree of that name;
//     create one, or list the repository's worktrees.
//   - WORKTREE_NOT_ENTERED — the Session's working directory lies in no worktree its log records, so there is none to exit.
//   - WORKTREE_COMMAND_FAILED — a Git or directory-allocation command exited unsuccessfully; the message carries its status and stderr.
//   - WORKTREE_OUTPUT_TOO_LARGE — a command's output exceeded the configured `maxOutputBytes`; raise the limit or inspect the repository.
//   - WORKTREE_TIMEOUT — a command exceeded the configured `timeoutMs`; its effects are unknown, so inspect the repository before retrying.
//   - WORKTREE_UNAVAILABLE — the worktree service was disposed; retry after it is loaded again.
const (
	WORKTREE_INVALID_ARGUMENT WorktreeErrorCode = "WORKTREE_INVALID_ARGUMENT"
	WORKTREE_ALREADY_EXISTS   WorktreeErrorCode = "WORKTREE_ALREADY_EXISTS"
	WORKTREE_LOCKED           WorktreeErrorCode = "WORKTREE_LOCKED"
	WORKTREE_NOT_FOUND        WorktreeErrorCode = "WORKTREE_NOT_FOUND"
	WORKTREE_NOT_ENTERED      WorktreeErrorCode = "WORKTREE_NOT_ENTERED"
	WORKTREE_COMMAND_FAILED   WorktreeErrorCode = "WORKTREE_COMMAND_FAILED"
	WORKTREE_OUTPUT_TOO_LARGE WorktreeErrorCode = "WORKTREE_OUTPUT_TOO_LARGE"
	WORKTREE_TIMEOUT          WorktreeErrorCode = "WORKTREE_TIMEOUT"
	WORKTREE_UNAVAILABLE      WorktreeErrorCode = "WORKTREE_UNAVAILABLE"
)

// WorktreeErrorCodes is DSH `WORKTREE_ERROR_CODES`, in order.
var WorktreeErrorCodes = []WorktreeErrorCode{
	WORKTREE_INVALID_ARGUMENT, WORKTREE_ALREADY_EXISTS, WORKTREE_LOCKED, WORKTREE_NOT_FOUND, WORKTREE_NOT_ENTERED,
	WORKTREE_COMMAND_FAILED, WORKTREE_OUTPUT_TOO_LARGE, WORKTREE_TIMEOUT, WORKTREE_UNAVAILABLE,
}

// WorktreeError is a worktree failure carrying a stable WorktreeErrorCode;
// its name is `WorktreeError`.
type WorktreeError struct {
	*dsherror.HarnessError
}

// NewWorktreeError builds a WorktreeError; message names the operation and
// the safe next step, cause chains the failure (nil for none).
func NewWorktreeError(message string, code WorktreeErrorCode, cause error) *WorktreeError {
	return &WorktreeError{dsherror.Named("WorktreeError", message, code, cause)}
}

// Unwrap exposes the HarnessError so errors.As finds both layers.
func (e *WorktreeError) Unwrap() error { return e.HarnessError }

// IsWorktreeError reports whether err carries a WorktreeError with code (any
// code when code is "").
func IsWorktreeError(err error, code WorktreeErrorCode) bool {
	var target *WorktreeError
	return errors.As(err, &target) && (code == "" || target.Code == code)
}
