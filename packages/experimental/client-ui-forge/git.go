// Port of DSH packages/experimental/client-ui-forge/src/git.ts: Git queries in
// a Session's current directory, using its permissions and execution world.

package clientuiforge

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coresession "github.com/zeokeel/zeokeel/packages/core/session"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// GitConfig is the resolved Git executable and process limits.
type GitConfig struct {
	GitCommand     string
	GitTimeoutMs   float64
	GraceMs        float64
	MaxOutputBytes float64
}

// Inspection is checkout facts with the upstream and remotes used to recognize
// the code host.
type Inspection struct {
	// Checkout holds the facts the panel shows.
	Checkout ForgeCheckout
	// CommonDir is the canonical Git directory shared by every checkout.
	CommonDir string
	// Upstream is the upstream branch such as `origin/main`, nil when none.
	Upstream *string
	// Remotes are the remotes in listed order.
	Remotes []GitRemote
}

// GitOutput is the complete output of one Git command that exited with an
// allowed code.
type GitOutput struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// Git runs one Git subcommand with optional command-local configuration.
type Git func(name string, args []string, allowedExitCodes []int, overrides map[string]string) (GitOutput, error)

// GitOutputTooLarge is why a Git command's stdout was refused: it printed more
// than `maxOutputBytes`.
type GitOutputTooLarge struct {
	Message string
}

// Error is the message.
func (e *GitOutputTooLarge) Error() string { return e.Message }

// GitFailed is why a Git command ended: an exit code its caller does not allow,
// or a signal.
type GitFailed struct {
	Command    string
	Outcome    string
	Diagnostic string
}

// Error writes `git <command> failed (<outcome>): <diagnostic>`.
func (e *GitFailed) Error() string {
	return fmt.Sprintf("git %s failed (%s): %s", e.Command, e.Outcome, e.Diagnostic)
}

// gitPrefix runs before every subcommand: no index refresh writes, hooks, or
// filesystem monitor.
var gitPrefix = []string{"--no-optional-locks", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}

// gitSelectors clears inherited repository, attribute-tree, command-line
// configuration, and replacement-ref selectors.
var gitSelectors = []string{
	"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT",
	"GIT_CEILING_DIRECTORIES", "GIT_PREFIX", "GIT_SHALLOW_FILE", "GIT_GRAFT_FILE",
	"GIT_REPLACE_REF_BASE", "GIT_ATTR_SOURCE",
}

var notACheckout = regexp.MustCompile(`(?i)not a git repository|must be run in a work tree`)

const gitTimeoutCode = "FORGE_PANEL_GIT_TIMEOUT"

// InspectCheckout inspects the checkout containing directory; nil when the
// directory is not inside a checkout.
func InspectCheckout(
	ctx cordis.Context, config GitConfig, sess Session, directory string, signal context.Context,
) (*Inspection, error) {
	git, err := GitIn(ctx, config, sess, directory, signal, nil)
	if err != nil {
		return nil, err
	}
	top, err := git("rev-parse", []string{"rev-parse", "--show-toplevel"}, []int{0, 128}, nil)
	if err != nil {
		return nil, err
	}
	if top.ExitCode != 0 {
		if notACheckout.MatchString(top.Stderr) {
			return nil, nil
		}
		return nil, fmt.Errorf("git rev-parse failed: %s", firstLine(top.Stderr))
	}
	rootText, err := ParseTopLevel(top.Stdout)
	if err != nil {
		return nil, err
	}
	fileSystem, err := ctx.Require(dshfs.Key)
	if err != nil {
		return nil, err
	}
	canonical := func(path string) (string, error) {
		target, err := fileSystem.Resolve(signal, path, dshfs.ResolveOptions{Cwd: directory})
		if err != nil {
			return "", err
		}
		return fileSystem.ProcessPath(target), nil
	}
	root, err := canonical(rootText)
	if err != nil {
		return nil, err
	}
	common, err := git("common-dir", []string{"rev-parse", "--path-format=absolute", "--git-common-dir"}, nil, nil)
	if err != nil {
		return nil, err
	}
	commonPath, err := ParseTopLevel(common.Stdout)
	if err != nil {
		return nil, err
	}
	commonDir, err := canonical(commonPath)
	if err != nil {
		return nil, err
	}
	gitDirOutput, err := git("git-dir", []string{"rev-parse", "--path-format=absolute", "--git-dir"}, nil, nil)
	if err != nil {
		return nil, err
	}
	gitDirText, err := ParseTopLevel(gitDirOutput.Stdout)
	if err != nil {
		return nil, err
	}
	gitDir, err := canonical(gitDirText)
	if err != nil {
		return nil, err
	}
	branch, err := currentBranch(git)
	if err != nil {
		return nil, err
	}
	commit, err := headCommit(git)
	if err != nil {
		return nil, err
	}
	upstream, err := git("upstream", []string{"rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}"}, []int{0, 128}, nil)
	if err != nil {
		return nil, err
	}
	remotes, err := git("remote", []string{"remote", "-v"}, nil, nil)
	if err != nil {
		return nil, err
	}
	inspection := &Inspection{
		// A linked worktree keeps its own Git directory under the shared one.
		Checkout:  ForgeCheckout{Root: root, Branch: branch, Linked: gitDir != commonDir, Commit: commit},
		CommonDir: commonDir,
		Remotes:   ParseRemotes(remotes.Stdout),
	}
	if upstream.ExitCode == 0 {
		inspection.Upstream = ParseName(upstream.Stdout)
	}
	return inspection, nil
}

// HasBranch reports whether `refs/heads/<branch>` exists.
func HasBranch(
	ctx cordis.Context, config GitConfig, sess Session, repositoryRoot, branch string, signal context.Context,
) (bool, error) {
	git, err := GitIn(ctx, config, sess, repositoryRoot, signal, &repositoryRoot)
	if err != nil {
		return false, err
	}
	ref, err := git("show-ref", []string{"show-ref", "--verify", "--quiet", "refs/heads/" + branch}, []int{0, 1}, nil)
	if err != nil {
		return false, err
	}
	return ref.ExitCode == 0, nil
}

// GitIn binds a Git runner to one Session and directory under the Session's
// sandbox policy; root bounds the commands in place of its workspace root.
func GitIn(
	ctx cordis.Context, config GitConfig, sess Session, directory string, signal context.Context, root *string,
) (Git, error) {
	policies, err := ctx.Require(sandboxpolicy.Key)
	if err != nil {
		return nil, err
	}
	policy, err := policies.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: sess})
	if err != nil {
		return nil, err
	}
	if root != nil {
		policy.WorkspaceRoot = *root
	}
	return func(name string, args []string, allowedExitCodes []int, overrides map[string]string) (GitOutput, error) {
		return runGit(ctx, config, policy, directory, name, args, signal, allowedExitCodes, overrides)
	}, nil
}

// GitUnconfined binds a Git runner that no Session's sandbox policy confines,
// for a write a person asked for in the interface.
func GitUnconfined(ctx cordis.Context, config GitConfig, directory string, signal context.Context) Git {
	policy := sandbox.SandboxExecutionPolicy{Mode: "danger-full-access", WorkspaceRoot: directory}
	return func(name string, args []string, allowedExitCodes []int, overrides map[string]string) (GitOutput, error) {
		return runGit(ctx, config, policy, directory, name, args, signal, allowedExitCodes, overrides)
	}
}

// currentBranch reads the checked-out local branch, including an unborn one.
func currentBranch(git Git) (*string, error) {
	head, err := git("symbolic-ref", []string{"symbolic-ref", "--quiet", "HEAD"}, []int{0, 1}, nil)
	if err != nil {
		return nil, err
	}
	if head.ExitCode != 0 {
		return nil, nil
	}
	ref := ParseName(head.Stdout)
	if ref == nil || !strings.HasPrefix(*ref, LOCAL_REF_PREFIX) {
		return nil, nil
	}
	name := (*ref)[len(LOCAL_REF_PREFIX):]
	return &name, nil
}

// headCommit reads the abbreviated commit HEAD names.
func headCommit(git Git) (*string, error) {
	head, err := git("head", []string{"rev-parse", "--short", "HEAD"}, []int{0, 128}, nil)
	if err != nil {
		return nil, err
	}
	if head.ExitCode != 0 {
		return nil, nil
	}
	return ParseName(head.Stdout), nil
}

// runGit runs one subcommand under the policy and the fixed environment.
func runGit(
	ctx cordis.Context, config GitConfig, policy sandbox.SandboxExecutionPolicy, cwd, name string, args []string,
	signal context.Context, allowedExitCodes []int, overrides map[string]string,
) (GitOutput, error) {
	if allowedExitCodes == nil {
		allowedExitCodes = []int{0}
	}
	deadline, err := timeout.NewDeadline(signal, config.GitTimeoutMs, gitTimeoutCode)
	if err != nil {
		return GitOutput{}, err
	}
	defer deadline.Dispose()
	operation := deadline.Signal
	if err := abortedSignal(operation); err != nil {
		return GitOutput{}, err
	}
	runtime, err := ctx.Require(subprocess.Key)
	if err != nil {
		return GitOutput{}, err
	}
	program, err := runtime.ResolveExecutable(operation, config.GitCommand, nil)
	if err != nil {
		return GitOutput{}, err
	}
	command := append([]string{program}, append(append([]string{}, gitPrefix...), args...)...)
	wrapped := command
	if policy.Mode != "danger-full-access" {
		provider, err := ctx.Require(sandbox.Key)
		if err != nil {
			return GitOutput{}, err
		}
		confined, err := provider.Confine(operation, command, policy)
		if err != nil {
			return GitOutput{}, err
		}
		wrapped = confined.Argv
	}
	if err := abortedSignal(operation); err != nil {
		return GitOutput{}, err
	}
	environment := map[string]*string{}
	for _, key := range gitSelectors {
		environment[key] = nil
	}
	environment["GIT_TERMINAL_PROMPT"] = strPtr("0")
	environment["GIT_OPTIONAL_LOCKS"] = strPtr("0")
	environment["GIT_NO_LAZY_FETCH"] = strPtr("1")
	environment["LC_ALL"] = strPtr("C")
	index := 0
	for key, value := range overrides {
		environment["GIT_CONFIG_KEY_"+strconv.Itoa(index)] = strPtr(key)
		environment["GIT_CONFIG_VALUE_"+strconv.Itoa(index)] = strPtr(value)
		index++
	}
	environment["GIT_CONFIG_COUNT"] = strPtr(strconv.Itoa(index))
	child, err := runtime.Spawn(subprocess.SpawnSpec{
		Argv: wrapped, Cwd: cwd, Env: environment, Signal: operation, GraceMs: config.GraceMs,
		Stdio: subprocess.Stdio{
			Stdin:  subprocess.StdinMode{Kind: subprocess.StdinIgnore},
			Stdout: subprocess.Collected(subprocess.Collect{MaxBytes: int64(config.MaxOutputBytes)}),
			Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: int64(config.MaxOutputBytes)}),
		},
	})
	if err != nil {
		return GitOutput{}, err
	}
	defer func() {
		child.Terminate()
		_, _ = child.WaitForExit(nil)
	}()
	outcome, err := child.Done()
	if err != nil {
		return GitOutput{}, err
	}
	if err := abortedSignal(operation); err != nil {
		return GitOutput{}, err
	}
	captured := child.Collected()
	stdout := captured.Stdout.ReadFromByte(0)
	stderr := captured.Stderr.ReadFromByte(0)
	if outcome.ExitCode == nil || !containsInt(allowedExitCodes, *outcome.ExitCode) {
		status := outcome.Signal
		if status == "" {
			if outcome.ExitCode != nil {
				status = strconv.Itoa(*outcome.ExitCode)
			} else {
				status = "null"
			}
		}
		return GitOutput{}, &GitFailed{Command: name, Outcome: status, Diagnostic: firstLine(stderr.Text)}
	}
	if stdout.Lossy {
		return GitOutput{}, &GitOutputTooLarge{Message: fmt.Sprintf("git %s output exceeds maxOutputBytes", name)}
	}
	return GitOutput{Stdout: stdout.Text, Stderr: stderr.Text, ExitCode: *outcome.ExitCode}, nil
}

// firstLine is the first non-blank line of Git's diagnostic, or
// `no diagnostic`.
func firstLine(text string) string {
	for _, line := range regexp.MustCompile(`\r?\n`).Split(text, -1) {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return "no diagnostic"
}

// Session is the Session Git commands run for.
type Session = *coresession.Session

// strPtr is a pointer to a command-local environment value.
func strPtr(value string) *string { return &value }

// abortedSignal is AbortSignal.throwIfAborted.
func abortedSignal(signal context.Context) error {
	if signal.Err() != nil {
		return context.Cause(signal)
	}
	return nil
}

func containsInt(values []int, value int) bool {
	for _, held := range values {
		if held == value {
			return true
		}
	}
	return false
}
