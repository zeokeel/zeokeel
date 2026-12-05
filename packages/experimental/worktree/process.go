// Port of DSH packages/experimental/worktree/src/process.ts: cancellable
// commands under the calling Session's existing file policy, whose stdout is
// collected within a bound or streamed.

package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// ProcessConfig holds the resolved process resource limits owned by the
// worktree service.
type ProcessConfig struct {
	// TimeoutMs is the deadline for one command, including executable lookup
	// and confinement.
	TimeoutMs float64
	// GraceMs is the termination grace period for each managed subprocess.
	GraceMs float64
	// MaxOutputBytes is the maximum captured bytes per output stream.
	MaxOutputBytes float64
}

// CommandResult is the complete bounded stdout of one command and its exit code.
type CommandResult struct {
	Stdout   string
	ExitCode int
}

// gitSelectors clears inherited repository, attribute-tree, command-line
// configuration, and replacement-ref selectors.
var gitSelectors = []string{
	"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT",
	"GIT_CEILING_DIRECTORIES", "GIT_PREFIX", "GIT_SHALLOW_FILE", "GIT_GRAFT_FILE",
	"GIT_REPLACE_REF_BASE", "GIT_ATTR_SOURCE",
}

const timeoutCode = "WORKTREE_TIMEOUT"

func str(value string) *string { return &value }

// aborted is AbortSignal.throwIfAborted.
func aborted(signal context.Context) error {
	if signal.Err() != nil {
		return context.Cause(signal)
	}
	return nil
}

// RunCommand runs an argv without a shell and awaits termination of its
// managed process range. allowedExitCodes nil means [0]; env holds
// command-local overrides, applied after Git selector removal. It fails with
// WorktreeError `WORKTREE_COMMAND_FAILED`, `WORKTREE_OUTPUT_TOO_LARGE`, or
// `WORKTREE_TIMEOUT`; caller cancellation propagates its reason.
func RunCommand(
	ctx cordis.Context, config ProcessConfig, policy sandbox.SandboxExecutionPolicy, cwd string, argv []string,
	signal context.Context, allowedExitCodes []int, env map[string]*string,
) (CommandResult, error) {
	if allowedExitCodes == nil {
		allowedExitCodes = []int{0}
	}
	deadline, err := timeout.NewDeadline(signal, config.TimeoutMs, timeoutCode)
	if err != nil {
		return CommandResult{}, err
	}
	defer deadline.Dispose()
	return classifyTimeout(config, deadline.Signal, func() (CommandResult, error) {
		maxBytes := int64(config.MaxOutputBytes)
		child, err := spawnCommand(ctx, config, policy, cwd, argv, deadline.Signal, env, subprocess.Collected(subprocess.Collect{MaxBytes: maxBytes}))
		if err != nil {
			return CommandResult{}, err
		}
		defer func() {
			child.Terminate()
			_, _ = child.WaitForExit(nil)
		}()
		outcome, err := child.Done()
		if err != nil {
			return CommandResult{}, err
		}
		if err := aborted(deadline.Signal); err != nil {
			return CommandResult{}, err
		}
		captured := child.Collected()
		exitCode, err := allowedExitCode(outcome, captured.Stderr, allowedExitCodes)
		if err != nil {
			return CommandResult{}, err
		}
		stdout := captured.Stdout.ReadFromByte(0)
		if stdout.Lossy {
			return CommandResult{}, NewWorktreeError("worktree command output exceeds maxOutputBytes", WORKTREE_OUTPUT_TOO_LARGE, nil)
		}
		return CommandResult{Stdout: stdout.Text, ExitCode: exitCode}, nil
	})
}

// ScanCommand runs an argv as RunCommand does, but passes each NUL-terminated
// stdout field to onField as it arrives instead of retaining the output, so
// the size of stdout is unbounded and `maxOutputBytes` limits only stderr. An
// unterminated remainder is ignored. A false return from onField terminates
// the command, whose outcome is then not checked, even when the provider
// rejects it for a launch cancelled before acknowledgement; otherwise only
// status 0 succeeds. It reports true when onField ended the command, false
// when it exited successfully first.
func ScanCommand(
	ctx cordis.Context, config ProcessConfig, policy sandbox.SandboxExecutionPolicy, cwd string, argv []string,
	signal context.Context, onField func(field string) bool,
) (bool, error) {
	deadline, err := timeout.NewDeadline(signal, config.TimeoutMs, timeoutCode)
	if err != nil {
		return false, err
	}
	defer deadline.Dispose()
	return classifyTimeout(config, deadline.Signal, func() (bool, error) {
		child, err := spawnCommand(ctx, config, policy, cwd, argv, deadline.Signal, nil, subprocess.Pipe())
		if err != nil {
			return false, err
		}
		defer func() {
			child.Terminate()
			_, _ = child.Done()
			_, _ = child.WaitForExit(nil)
		}()
		stopped, readErr := scanFields(child.Stdout(), onField)
		if stopped {
			child.Terminate()
			_, _ = child.Done()
			if err := aborted(deadline.Signal); err != nil {
				return false, err
			}
			return true, nil
		}
		outcome, err := child.Done()
		if err != nil {
			return false, err
		}
		if err := aborted(deadline.Signal); err != nil {
			return false, err
		}
		if readErr != nil {
			return false, readErr
		}
		_, err = allowedExitCode(outcome, child.Collected().Stderr, []int{0})
		return false, err
	})
}

// scanFields passes each NUL-terminated field of reader to onField until it
// returns false (stopped) or the stream ends.
func scanFields(reader io.Reader, onField func(string) bool) (stopped bool, err error) {
	var pending []byte
	buffer := make([]byte, 64*1024)
	for {
		n, readErr := reader.Read(buffer)
		if n > 0 {
			pending = append(pending, buffer[:n]...)
			for {
				index := bytes.IndexByte(pending, 0)
				if index < 0 {
					break
				}
				field := strings.ToValidUTF8(string(pending[:index]), "�")
				pending = pending[index+1:]
				if !onField(field) {
					return true, nil
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrClosedPipe) {
				return false, nil
			}
			return false, readErr
		}
	}
}

// spawnCommand resolves, confines, and starts one command whose stderr is
// collected within `maxOutputBytes`.
func spawnCommand(
	ctx cordis.Context, config ProcessConfig, policy sandbox.SandboxExecutionPolicy, cwd string, argv []string,
	signal context.Context, env map[string]*string, stdout subprocess.OutputMode,
) (subprocess.Handle, error) {
	if err := aborted(signal); err != nil {
		return nil, err
	}
	runtime, err := ctx.Require(subprocess.Key)
	if err != nil {
		return nil, err
	}
	program, err := runtime.ResolveExecutable(signal, argv[0], nil)
	if err != nil {
		return nil, err
	}
	command := append([]string{program}, argv[1:]...)
	wrapped := command
	if policy.Mode != "danger-full-access" {
		provider, err := ctx.Require(sandbox.Key)
		if err != nil {
			return nil, err
		}
		confined, err := provider.Confine(signal, command, policy)
		if err != nil {
			return nil, err
		}
		wrapped = confined.Argv
	}
	if err := aborted(signal); err != nil {
		return nil, err
	}
	environment := map[string]*string{}
	for _, key := range gitSelectors {
		environment[key] = nil
	}
	environment["GIT_TERMINAL_PROMPT"] = str("0")
	environment["GIT_LFS_SKIP_SMUDGE"] = str("1")
	environment["GIT_NO_LAZY_FETCH"] = str("1")
	for key, value := range env {
		environment[key] = value
	}
	return runtime.Spawn(subprocess.SpawnSpec{
		Argv:    wrapped,
		Cwd:     cwd,
		Env:     environment,
		Signal:  signal,
		GraceMs: config.GraceMs,
		Stdio: subprocess.Stdio{
			Stdin:  subprocess.StdinMode{Kind: subprocess.StdinIgnore},
			Stdout: stdout,
			Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: int64(config.MaxOutputBytes)}),
		},
	})
}

// allowedExitCode is the exit code of a command that exited with an allowed
// status; a signalled command or another status fails with
// `WORKTREE_COMMAND_FAILED`, quoting its stderr.
func allowedExitCode(outcome subprocess.Outcome, stderr subprocess.OutputReader, allowedExitCodes []int) (int, error) {
	if outcome.ExitCode == nil || !slices.Contains(allowedExitCodes, *outcome.ExitCode) {
		status := outcome.Signal
		if status == "" {
			if outcome.ExitCode != nil {
				status = strconv.Itoa(*outcome.ExitCode)
			} else {
				status = "null"
			}
		}
		text := ""
		if stderr != nil {
			text = strings.TrimSpace(stderr.ReadFromByte(0).Text)
		}
		return 0, NewWorktreeError(fmt.Sprintf("worktree command failed (%s): %s", status, text), WORKTREE_COMMAND_FAILED, nil)
	}
	return *outcome.ExitCode, nil
}

// inflight counts running operations that a disposal waits for; once closed
// it admits no more (a sync.WaitGroup must not grow while it is waited on).
type inflight struct {
	mu     sync.Mutex
	count  int
	closed bool
	idle   *sync.Cond
}

// add admits one operation, reporting false once closed.
func (f *inflight) add() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return false
	}
	f.count++
	return true
}

func (f *inflight) done() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.count--
	if f.count == 0 && f.idle != nil {
		f.idle.Broadcast()
	}
}

// closeAndWait refuses new operations and waits for the running ones.
func (f *inflight) closeAndWait() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	if f.idle == nil {
		f.idle = sync.NewCond(&f.mu)
	}
	for f.count > 0 {
		f.idle.Wait()
	}
}

// classifyTimeout runs one command under a deadline, converting its elapsed
// deadline into `WORKTREE_TIMEOUT`.
func classifyTimeout[T any](config ProcessConfig, signal context.Context, body func() (T, error)) (T, error) {
	result, err := body()
	if err == nil {
		return result, nil
	}
	if timeout.TimeoutOf(signal, timeoutCode) == nil {
		return result, err
	}
	var zero T
	return zero, NewWorktreeError(fmt.Sprintf("worktree command exceeded %sms; inspect the repository before retrying",
		strconv.FormatFloat(config.TimeoutMs, 'f', -1, 64)), WORKTREE_TIMEOUT, err)
}
