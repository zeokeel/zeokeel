// Port of DSH packages/test-support/loader-smoke/src/index.ts.
//
// Boot one real Loader tree from an isolated cwd, close stdin immediately, and
// await a clean exit with captured output and cleanup. DSH's resolver picks
// between tsx-from-source and built lib/; Go has one artifact, so the harness
// takes the exact command and arguments instead (see PARITY.md deviation 1).

package loadersmoke

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	httpproxy "github.com/zeokeel/zeokeel/packages/util/http-proxy"
)

// DefaultProcessTimeoutMs is the subprocess deadline.
const DefaultProcessTimeoutMs = 30_000

// LoaderSmokeTestTimeoutMs leaves room for the subprocess-owned diagnostic
// timeout.
const LoaderSmokeTestTimeoutMs = DefaultProcessTimeoutMs + 15_000

// LoaderSmokeOptions are the inputs every real-Loader smoke supplies.
type LoaderSmokeOptions struct {
	// Label is the human-readable example name used in diagnostics.
	Label string
	// Command is the executable to run (DSH always uses the Node binary).
	Command string
	// Args are the complete argument vector after Command.
	Args []string
	// TempDirPrefix prefixes the isolated temporary process cwd; the harness
	// owns and removes it.
	TempDirPrefix string
	// TempDirParent is an existing parent for the generated cwd ("" = the
	// platform temporary directory).
	TempDirParent string
	// Cwd uses an existing directory instead of a generated one; the caller
	// owns its cleanup. It cannot be combined with TempDirPrefix.
	Cwd string
	// Env entries layer over the parent environment and the isolated homes.
	Env map[string]string
	// ProcessTimeoutMs overrides the deadline (0 = DefaultProcessTimeoutMs).
	ProcessTimeoutMs int
	// Prepare runs in the isolated cwd before process start.
	Prepare func(cwd string) error
	// Inspect runs in the isolated cwd before cleanup (after a clean exit).
	Inspect func(cwd string) error
	// ExpectedExitCode is the exact exit code this smoke expects (nil = 0).
	// Scenarios pinning a designed failure surface declare its nonzero code.
	ExpectedExitCode *int
}

// LoaderSmokeResult is the captured output of a successful smoke.
type LoaderSmokeResult struct {
	// Stdout is the complete stdout after clean exit.
	Stdout string
	// Stderr is the complete stderr after clean exit.
	Stderr string
}

// newTempDir creates one isolated cwd.
func newTempDir(parent, prefix string) (string, error) {
	if parent == "" {
		parent = os.TempDir()
	}
	return os.MkdirTemp(parent, prefix)
}

// RunLoaderSmoke boots one real Loader tree from an isolated cwd, closes stdin
// immediately, and awaits the expected exit. It owns process kill on every
// outcome and removes the temporary directory it created; a caller-provided
// cwd is left in place.
//
// The child receives isolated `ZEOKEEL_HOME`/`ZEOKEEL_AGENTS_HOME` values so a
// smoke never touches the developer's real home (DSH's DSH_HOME/DSH_AGENTS_HOME;
// project decision D15 renames the non-home DSH_* variables, and the homes use
// the ZeoKeel root).
func RunLoaderSmoke(options LoaderSmokeOptions) (LoaderSmokeResult, error) {
	provided := options.Cwd != ""
	if provided && options.TempDirPrefix != "" {
		return LoaderSmokeResult{}, errors.New("loader-smoke: cwd and tempDirPrefix cannot be combined")
	}
	cwd := options.Cwd
	if !provided {
		prefix := options.TempDirPrefix
		if prefix == "" {
			prefix = "loader-smoke-"
		}
		generated, err := newTempDir(options.TempDirParent, prefix)
		if err != nil {
			return LoaderSmokeResult{}, err
		}
		cwd = generated
		defer func() { _ = os.RemoveAll(cwd) }()
	}
	if options.Prepare != nil {
		if err := options.Prepare(cwd); err != nil {
			return LoaderSmokeResult{}, err
		}
	}
	timeout := options.ProcessTimeoutMs
	if timeout <= 0 {
		timeout = DefaultProcessTimeoutMs
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeout)*time.Millisecond)
	defer cancel()
	command := exec.CommandContext(ctx, options.Command, options.Args...)
	command.Dir = cwd
	command.Env = smokeEnvironment(cwd, options.Env)
	command.Stdin = strings.NewReader("")
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	if ctx.Err() != nil {
		return LoaderSmokeResult{}, fmt.Errorf("%s did not exit within %ds. stdout:\n%s\nstderr:\n%s",
			options.Label, timeout/1000, stdout.String(), stderr.String())
	}
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			return LoaderSmokeResult{}, fmt.Errorf("%s could not run: %v. stdout:\n%s\nstderr:\n%s",
				options.Label, err, stdout.String(), stderr.String())
		}
	}
	expected := 0
	if options.ExpectedExitCode != nil {
		expected = *options.ExpectedExitCode
	}
	if exitCode != expected {
		return LoaderSmokeResult{}, fmt.Errorf("%s exited %d (expected %d). stdout:\n%s\nstderr:\n%s",
			options.Label, exitCode, expected, stdout.String(), stderr.String())
	}
	if options.Inspect != nil {
		if err := options.Inspect(cwd); err != nil {
			return LoaderSmokeResult{}, err
		}
	}
	return LoaderSmokeResult{Stdout: stdout.String(), Stderr: stderr.String()}, nil
}

// smokeEnvironment layers the isolated homes and the caller's overrides over
// the parent environment. A caller override of a home wins.
//
// Every proxy name is removed first (DSH `clearedProxyEnv()`): a harness that
// replays a recorded session must reach its own fixture server, not the proxy a
// developer or CI runner exported. An explicit override still wins, so a smoke
// that needs a proxy can name one.
func smokeEnvironment(cwd string, overrides map[string]string) []string {
	values := map[string]string{}
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		values[key] = value
	}
	values["ZEOKEEL_HOME"] = filepath.Join(cwd, ".zeokeel")
	values["ZEOKEEL_AGENTS_HOME"] = filepath.Join(cwd, ".agents")
	delete(values, "DSH_HOME")
	delete(values, "DSH_AGENTS_HOME")
	for _, name := range httpproxy.ProxyEnvNames {
		delete(values, name)
	}
	for key, value := range overrides {
		values[key] = value
	}
	out := make([]string, 0, len(values))
	for key, value := range values {
		out = append(out, key+"="+value)
	}
	return out
}
