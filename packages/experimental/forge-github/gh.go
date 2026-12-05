// Port of DSH packages/experimental/forge-github/src/gh.ts.
//
// Runs the GitHub CLI on the host with a scrubbed, non-interactive environment.

package forgegithub

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// GhOutput is the complete output of one `gh` invocation that ran to an exit
// code.
type GhOutput struct {
	// ExitCode is the process exit code.
	ExitCode int
	// Stdout is standard output without its final newline.
	Stdout string
	// Stderr is standard error without its final newline.
	Stderr string
}

// GhRunner runs `gh` with literal arguments. It returns an error when the
// process cannot run to an exit code; a cancellation returns the context's
// cause.
type GhRunner func(ctx context.Context, args []string, input *string) (GhOutput, error)

// GhConfig is the resolved executable and limits for `gh`.
type GhConfig struct {
	// GhCommand is the executable name or absolute host path.
	GhCommand string
	// TimeoutMs is the deadline in milliseconds for one invocation.
	TimeoutMs int64
	// MaxOutputBytes is the maximum captured bytes per output stream.
	MaxOutputBytes int
}

// GhUnavailableError is returned when the `gh` executable cannot start, for
// example because it is not installed.
type GhUnavailableError struct{ Message string }

// Error implements error.
func (e *GhUnavailableError) Error() string { return e.Message }

// GhTimeoutError is returned when one invocation outlives `timeoutMs`; the
// process is killed.
type GhTimeoutError struct{ Message string }

// Error implements error.
func (e *GhTimeoutError) Error() string { return e.Message }

// GhOutputLimitError is returned when an output stream exceeds
// `maxOutputBytes`; the process is killed.
type GhOutputLimitError struct{ Message string }

// Error implements error.
func (e *GhOutputLimitError) Error() string { return e.Message }

// ghEnvironment is the fixed environment of every run: prompts, update
// notices, pagers, and colors are disabled.
var ghEnvironment = map[string]string{
	"GH_PROMPT_DISABLED":    "1",
	"GH_NO_UPDATE_NOTIFIER": "1",
	"GH_PAGER":              "",
	"NO_COLOR":              "1",
	"CLICOLOR":              "0",
}

// GhRunnerFor builds a runner for `gh` on the host. The child inherits the
// scrubbed parent environment, so variables whose names contain KEY, PASSWORD,
// SECRET, or TOKEN never reach it and `gh` authenticates from its own
// credential store.
func GhRunnerFor(config GhConfig) GhRunner {
	return func(ctx context.Context, args []string, input *string) (GhOutput, error) {
		return runGh(ctx, config, args, input)
	}
}

func runGh(ctx context.Context, config GhConfig, args []string, input *string) (GhOutput, error) {
	command := "gh"
	if len(args) > 0 {
		command += " " + args[0]
	}
	environment := subprocess.ScrubbedParentEnv()
	for name, value := range ghEnvironment {
		environment[name] = value
	}
	env := make([]string, 0, len(environment))
	for name, value := range environment {
		env = append(env, name+"="+value)
	}
	runContext, stop := context.WithCancel(context.Background())
	defer stop()
	cmd := exec.CommandContext(runContext, config.GhCommand, args...)
	cmd.Env = env
	cmd.Cancel = func() error { return terminate(cmd) }
	cmd.WaitDelay = 2 * time.Second
	if input == nil {
		cmd.Stdin = nil
	} else {
		cmd.Stdin = strings.NewReader(*input)
	}
	stdout := &limitedStream{limit: config.MaxOutputBytes}
	stderr := &limitedStream{limit: config.MaxOutputBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	overflowed := make(chan string, 1)
	stdout.overflow = func() { overflowed <- "stdout" }
	stderr.overflow = func() { overflowed <- "stderr" }
	var mu sync.Mutex
	reason := ""
	mark := func(value string) {
		mu.Lock()
		if reason == "" {
			reason = value
		}
		mu.Unlock()
	}
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return GhOutput{}, abortError(ctx)
		}
		return GhOutput{}, &GhUnavailableError{Message: unavailableMessage(config.GhCommand, err)}
	}
	timer := time.NewTimer(time.Duration(config.TimeoutMs) * time.Millisecond)
	defer timer.Stop()
	finished := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			mark("canceled")
			stop()
		case <-timer.C:
			mark("timeout")
			stop()
		case stream := <-overflowed:
			mark(stream)
			stop()
		case <-finished:
		}
	}()
	waitError := cmd.Wait()
	close(finished)
	mu.Lock()
	stopped := reason
	mu.Unlock()
	out := GhOutput{Stdout: stripFinalNewline(string(stdout.data())), Stderr: stripFinalNewline(string(stderr.data()))}
	switch {
	case stopped == "canceled" || (ctx.Err() != nil && stopped == ""):
		return GhOutput{}, abortError(ctx)
	case stopped == "timeout":
		return GhOutput{}, &GhTimeoutError{Message: command + " timed out after " + itoa64(config.TimeoutMs) + "ms"}
	case stopped == "stdout" || stopped == "stderr":
		return GhOutput{}, &GhOutputLimitError{Message: command + " output exceeds maxOutputBytes"}
	case waitError != nil:
		var exitError *exec.ExitError
		if errors.As(waitError, &exitError) {
			return GhOutput{ExitCode: exitError.ExitCode(), Stdout: out.Stdout, Stderr: out.Stderr}, nil
		}
		if ctx.Err() != nil {
			return GhOutput{}, abortError(ctx)
		}
		return GhOutput{}, &GhUnavailableError{Message: unavailableMessage(config.GhCommand, waitError)}
	}
	return out, nil
}

// abortError is the error a cancelled context rejects with.
func abortError(ctx context.Context) error {
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return ctx.Err()
}

// unavailableMessage mirrors Node's execa shortMessage for a process that
// could not start.
func unavailableMessage(command string, err error) string {
	code := spawnCode(err)
	if code == "" {
		return "gh could not start: Command failed: " + command + "\n" + err.Error()
	}
	return "gh could not start: Command failed with " + code + ": " + command + "\nspawn " + command + " " + code
}

func spawnCode(err error) string {
	switch {
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, os.ErrNotExist):
		return "ENOENT"
	case errors.Is(err, os.ErrPermission), errors.Is(err, syscall.EACCES):
		return "EACCES"
	case errors.Is(err, syscall.ENOTDIR):
		return "ENOTDIR"
	}
	return ""
}

// stripFinalNewline removes one trailing `\n` (and a preceding `\r`), as
// execa does by default.
func stripFinalNewline(value string) string {
	if strings.HasSuffix(value, "\n") {
		value = value[:len(value)-1]
		if strings.HasSuffix(value, "\r") {
			value = value[:len(value)-1]
		}
	}
	return value
}

// limitedStream captures up to limit bytes and reports overflow once.
type limitedStream struct {
	limit    int
	overflow func()
	dataMu   sync.Mutex
	captured bytes.Buffer
	warned   bool
}

func (s *limitedStream) Write(p []byte) (int, error) {
	s.dataMu.Lock()
	room := s.limit - s.captured.Len()
	if len(p) > room {
		if room > 0 {
			s.captured.Write(p[:room])
		}
		warn := !s.warned
		s.warned = true
		s.dataMu.Unlock()
		if warn && s.overflow != nil {
			s.overflow()
		}
		return len(p), nil
	}
	s.captured.Write(p)
	s.dataMu.Unlock()
	return len(p), nil
}

func (s *limitedStream) data() []byte {
	s.dataMu.Lock()
	defer s.dataMu.Unlock()
	return s.captured.Bytes()
}
