// Port of DSH packages/experimental/forge-gitlab/src/glab.ts.
//
// Runs the GitLab CLI on the host with a scrubbed, non-interactive environment
// that cannot redirect it to another host. The process facts mirror execa's:
// literal argv, the same environment scrubbing, no shell, a deadline that
// kills, an abort that returns the abort reason, per-stream output limits, and
// the unspawned-executable classification.

package forgegitlab

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// GlabOutput is the complete output of one `glab` invocation that ran to an
// exit code.
type GlabOutput struct {
	// ExitCode is the process exit code.
	ExitCode int
	// Stdout is standard output without its final newline stripped: a raw file
	// read keeps its bytes.
	Stdout string
	// Stderr is standard error, likewise untouched.
	Stderr string
}

// GlabRunner runs `glab` with literal arguments; it fails when the process
// cannot run to an exit code. input, when non-nil, becomes the child's stdin.
type GlabRunner func(ctx context.Context, args []string, input *string) (GlabOutput, error)

// GlabConfig is the resolved executable and limits for `glab`.
type GlabConfig struct {
	// GlabCommand is the executable name or absolute host path.
	GlabCommand string
	// TimeoutMs is the deadline for one invocation.
	TimeoutMs int64
	// MaxOutputBytes is the maximum captured bytes per output stream.
	MaxOutputBytes int
}

// GlabUnavailableError is thrown when the `glab` executable cannot start, for
// example because it is not installed.
type GlabUnavailableError struct{ Message string }

func (e *GlabUnavailableError) Error() string { return e.Message }

// GlabTimeoutError is thrown when one invocation outlives TimeoutMs; the
// process is killed.
type GlabTimeoutError struct{ Message string }

func (e *GlabTimeoutError) Error() string { return e.Message }

// GlabOutputLimitError is thrown when an output stream exceeds MaxOutputBytes;
// the process is killed.
type GlabOutputLimitError struct{ Message string }

func (e *GlabOutputLimitError) Error() string { return e.Message }

// redirectingEnv lists the variables that make `glab` choose another host,
// repository, remote, or credentials than the `--hostname` and project path
// each request names. Names that contain KEY, PASSWORD, SECRET, or TOKEN are
// already absent from the scrubbed environment.
var redirectingEnv = []string{
	"GITLAB_HOST", "GITLAB_URI", "GL_HOST", "GITLAB_API_HOST", "GITLAB_REPO", "GITLAB_GROUP", "GITLAB_HEAD_REPO",
	"GLAB_REMOTE_ALIAS", "GIT_REMOTE_URL_VAR", "GIT_REMOTE_ALIAS", "REMOTE_ALIAS", "REMOTE_NICKNAME", "GIT_REMOTE_NICKNAME",
	"GLAB_ENABLE_CI_AUTOLOGIN", "GITLAB_CI",
}

// NewGlabRunner builds a runner for `glab` on the host. The child inherits the
// scrubbed parent environment without the variables that redirect `glab` to
// another host or repository, so `glab` authenticates from its own credential
// store; it runs in the temporary directory, so no checkout's remotes choose a
// host. Prompts, update checks, telemetry, pagers, and colors are disabled.
func NewGlabRunner(config GlabConfig) GlabRunner {
	return func(ctx context.Context, args []string, input *string) (GlabOutput, error) {
		env := subprocess.ScrubbedParentEnv()
		for _, name := range redirectingEnv {
			delete(env, name)
		}
		env["GLAB_NO_PROMPT"] = "1"
		env["GLAB_CHECK_UPDATE"] = "false"
		env["GLAB_SEND_TELEMETRY"] = "false"
		env["GLAB_PAGER"] = "cat"
		env["NO_COLOR"] = "1"
		env["GLAB_COLOR"] = "never"
		command := "glab"
		if len(args) > 0 {
			command += " " + args[0]
		}
		return runGlab(ctx, config, command, args, env, input)
	}
}

// glabEnvironment renders the child environment as argv-style entries.
func glabEnvironment(env map[string]string) []string {
	names := make([]string, 0, len(env))
	for name := range env {
		names = append(names, name)
	}
	sort.Strings(names)
	entries := make([]string, 0, len(names))
	for _, name := range names {
		entries = append(entries, name+"="+env[name])
	}
	return entries
}

// cappedStream captures at most limit bytes and reports the overflow once.
type cappedStream struct {
	mu         sync.Mutex
	buffer     bytes.Buffer
	limit      int
	overflowed bool
	onOverflow func()
}

func (s *cappedStream) Write(data []byte) (int, error) {
	s.mu.Lock()
	room := s.limit - s.buffer.Len()
	overflow := false
	if len(data) > room {
		if room > 0 {
			s.buffer.Write(data[:room])
		}
		if !s.overflowed {
			s.overflowed = true
			overflow = true
		}
	} else {
		s.buffer.Write(data)
	}
	s.mu.Unlock()
	if overflow && s.onOverflow != nil {
		s.onOverflow()
	}
	return len(data), nil
}

func (s *cappedStream) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buffer.String()
}

func (s *cappedStream) Overflowed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.overflowed
}

// runGlab runs one invocation and classifies the process facts as execa does.
func runGlab(ctx context.Context, config GlabConfig, command string, args []string, env map[string]string, input *string) (GlabOutput, error) {
	if cause := context.Cause(ctx); cause != nil {
		return GlabOutput{}, cause
	}
	cmd := exec.Command(config.GlabCommand, args...)
	cmd.Dir = os.TempDir()
	cmd.Env = glabEnvironment(env)
	if input != nil {
		cmd.Stdin = strings.NewReader(*input)
	}
	var timedOut atomic.Bool
	var canceled atomic.Bool
	var killOnce sync.Once
	kill := func() {
		killOnce.Do(func() {
			if cmd.Process == nil {
				return
			}
			// Node kills with SIGTERM and force-kills after a delay. A platform
			// whose signal cannot be delivered (Windows) kills at once instead.
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				_ = cmd.Process.Kill()
				return
			}
			time.AfterFunc(5*time.Second, func() {
				if cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
			})
		})
	}
	stdout := &cappedStream{limit: config.MaxOutputBytes, onOverflow: kill}
	stderr := &cappedStream{limit: config.MaxOutputBytes, onOverflow: kill}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		if cause := context.Cause(ctx); cause != nil {
			return GlabOutput{}, cause
		}
		return GlabOutput{}, &GlabUnavailableError{Message: "glab could not start: " + spawnFailure(err, config.GlabCommand)}
	}
	var timer *time.Timer
	if config.TimeoutMs > 0 {
		timer = time.AfterFunc(time.Duration(config.TimeoutMs)*time.Millisecond, func() {
			timedOut.Store(true)
			kill()
		})
	}
	stop := context.AfterFunc(ctx, func() {
		canceled.Store(true)
		kill()
	})
	waitErr := cmd.Wait()
	if timer != nil {
		timer.Stop()
	}
	stop()
	out := GlabOutput{Stdout: stdout.String(), Stderr: stderr.String()}
	switch {
	case context.Cause(ctx) != nil:
		return out, context.Cause(ctx)
	case canceled.Load():
		return out, context.Cause(ctx)
	case timedOut.Load():
		return out, &GlabTimeoutError{Message: fmt.Sprintf("%s timed out after %dms", command, config.TimeoutMs)}
	case stdout.Overflowed() || stderr.Overflowed():
		return out, &GlabOutputLimitError{Message: command + " output exceeds maxOutputBytes"}
	}
	var exitError *exec.ExitError
	if errors.As(waitErr, &exitError) {
		out.ExitCode = exitError.ExitCode()
		return out, nil
	}
	if waitErr != nil {
		return out, &GlabUnavailableError{Message: "glab could not start: " + spawnFailure(waitErr, config.GlabCommand)}
	}
	return out, nil
}

// spawnFailure renders Node's short message for a command that could not run.
func spawnFailure(err error, command string) string {
	switch {
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, fs.ErrNotExist):
		return "spawn " + command + " ENOENT"
	case errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EACCES):
		return "spawn " + command + " EACCES"
	case errors.Is(err, syscall.ENOTDIR):
		return "spawn " + command + " ENOTDIR"
	}
	return "spawn " + command + " " + err.Error()
}
