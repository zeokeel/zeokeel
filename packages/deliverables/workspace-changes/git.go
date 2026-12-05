// Port of DSH packages/deliverables/workspace-changes/src/git.ts: git
// working-tree snapshots, tree diffs, and ignore checks through the
// subprocess capability.

package workspacechanges

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// terminateGraceMs is the milliseconds a git child gets to exit after
// termination starts; a fixed lifecycle constant.
const terminateGraceMs = 2_000

// stderrTailBytes is the retained stderr tail for diagnostics.
const stderrTailBytes = 16 * 1024

// GitRunResult is settled git command facts; a nonzero exit is a result, not
// an error.
type GitRunResult struct {
	// ExitCode is nil when the process died from a signal.
	ExitCode *int
	Stdout   string
	Stderr   string
	// Truncated is true when stdout exceeded the output cap and lost its head.
	Truncated bool
}

func (r GitRunResult) exited(code int) bool { return r.ExitCode != nil && *r.ExitCode == code }

// GitRunOptions are per-command spawn facts.
type GitRunOptions struct {
	Cwd string
	Env map[string]string
	// Stdin is written then closed (nil = ignore).
	Stdin *string
	// MaxBytes is the in-memory stdout cap for this command, replacing the
	// runner's OutputMaxBytes (0 = the runner's).
	MaxBytes int64
	Signal   context.Context
}

// GitLimits are the bounds every git command runs under.
type GitLimits struct {
	// TimeoutMs is the milliseconds before a command is terminated.
	TimeoutMs int
	// OutputMaxBytes is the in-memory stdout cap in bytes.
	OutputMaxBytes int64
}

// GitRunner runs one resolved git executable with scrubbed environment,
// timeout, and bounded output.
type GitRunner struct {
	subprocess subprocess.Runtime
	executable string
	limits     GitLimits
}

// NewGitRunner builds a runner for one resolved executable.
func NewGitRunner(runtime subprocess.Runtime, executable string, limits GitLimits) *GitRunner {
	return &GitRunner{subprocess: runtime, executable: executable, limits: limits}
}

// Run runs `git <args>` to completion. It fails when the command times out,
// is aborted, or cannot spawn.
func (g *GitRunner) Run(args []string, options GitRunOptions) (GitRunResult, error) {
	parent := options.Signal
	if parent == nil {
		parent = context.Background()
	}
	timeout, stopTimeout := context.WithTimeout(context.Background(), time.Duration(g.limits.TimeoutMs)*time.Millisecond)
	defer stopTimeout()
	signal, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	stop := context.AfterFunc(timeout, func() { cancel(context.DeadlineExceeded) })
	defer stop()
	failure := func() error {
		if timeout.Err() != nil {
			return fmt.Errorf("git %s timed out after %dms", strings.Join(args, " "), g.limits.TimeoutMs)
		}
		return fmt.Errorf("git %s was aborted", strings.Join(args, " "))
	}
	env := map[string]*string{
		// The subprocess credential scrub removes ambient GIT_CONFIG_KEY_n entries.
		"GIT_CONFIG_COUNT": subprocess.Str("0"), "GIT_TERMINAL_PROMPT": subprocess.Str("0"),
		"GIT_OPTIONAL_LOCKS": subprocess.Str("0"), "LC_ALL": subprocess.Str("C"),
	}
	for key, value := range options.Env {
		env[key] = subprocess.Str(value)
	}
	stdin := subprocess.StdinMode{Kind: subprocess.StdinIgnore}
	if options.Stdin != nil {
		stdin = subprocess.StdinMode{Kind: subprocess.StdinData, Data: *options.Stdin}
	}
	maxBytes := options.MaxBytes
	if maxBytes == 0 {
		maxBytes = g.limits.OutputMaxBytes
	}
	handle, err := g.subprocess.Spawn(subprocess.SpawnSpec{
		Argv: append([]string{g.executable}, args...),
		Cwd:  options.Cwd,
		Stdio: subprocess.Stdio{
			Stdin:  stdin,
			Stdout: subprocess.Collected(subprocess.Collect{MaxBytes: maxBytes}),
			Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: stderrTailBytes}),
		},
		GraceMs: terminateGraceMs,
		Signal:  signal,
		Env:     env,
	})
	if err != nil {
		if signal.Err() != nil {
			return GitRunResult{}, failure()
		}
		return GitRunResult{}, err
	}
	outcome, err := handle.Done()
	if signal.Err() != nil {
		return GitRunResult{}, failure()
	}
	if err != nil {
		return GitRunResult{}, err
	}
	result := GitRunResult{ExitCode: outcome.ExitCode}
	collected := handle.Collected()
	if collected.Stdout != nil {
		read := collected.Stdout.ReadFromByte(0)
		result.Stdout, result.Truncated = read.Text, read.Lossy
	}
	if collected.Stderr != nil {
		result.Stderr = collected.Stderr.ReadFromByte(0).Text
	}
	return result, nil
}

// ok rejects a failed command with its stderr.
func ok(result GitRunResult, what string) (GitRunResult, error) {
	if !result.exited(0) {
		return result, fmt.Errorf("%s failed: %s", what, strings.TrimSpace(result.Stderr))
	}
	return result, nil
}

// GitWorkspace is the repository enclosing a Session working directory and
// the private directory its snapshots write to.
type GitWorkspace struct {
	// Root is the repository top-level directory, the root every diff path is relative to.
	Root string
	// GitDir is the absolute git directory holding the repository's index.
	GitDir string
	// Scratch is the private directory holding the snapshot object store and
	// each snapshot's scratch index.
	Scratch string
	// Env routes object writes to the private store and object reads
	// through the repository's store.
	Env map[string]string
	// Excludes are work-tree paths a snapshot must skip: the private
	// directory when a temporary root lies inside the work tree.
	Excludes []string
}

var notARepository = regexp.MustCompile(`(?i)not a git repository`)

// resolveFrom is Node `path.resolve(cwd, line)`.
func resolveFrom(cwd, line string) string {
	if filepath.IsAbs(line) {
		return filepath.Clean(line)
	}
	return filepath.Join(cwd, line)
}

// LocateGitWorkspace locates the repository enclosing a working directory
// and prepares the private directory its snapshots write to. The
// repository's own object store is attached read-only as an alternate, so
// snapshots read committed content from it and write nothing into it. A
// private directory that lies inside the work tree, as a temporary root under
// the workspace does, is excluded from every snapshot. A directory outside
// any repository yields nil; any other git failure fails.
func LocateGitWorkspace(git *GitRunner, cwd string, scratch func() (string, error), signal context.Context) (*GitWorkspace, error) {
	found, err := git.Run([]string{"rev-parse", "--show-toplevel", "--absolute-git-dir", "--git-path", "objects"}, GitRunOptions{Cwd: cwd, Signal: signal})
	if err != nil {
		return nil, err
	}
	if found.exited(128) && notARepository.MatchString(found.Stderr) {
		return nil, nil
	}
	if _, err := ok(found, "git rev-parse"); err != nil {
		return nil, err
	}
	var lines []string
	for _, line := range strings.Split(found.Stdout, "\n") {
		lines = append(lines, resolveFrom(cwd, line))
	}
	for len(lines) < 3 {
		lines = append(lines, cwd)
	}
	root, gitDir, repositoryObjects := lines[0], lines[1], lines[2]
	// git reports the canonical root; compare the private directory in the same spelling.
	raw, err := scratch()
	if err != nil {
		return nil, err
	}
	directory := CanonicalPath(raw)
	objects := filepath.Join(directory, "objects")
	if err := os.MkdirAll(objects, 0o777); err != nil {
		return nil, err
	}
	excludes := []string{}
	if IsInside(root, directory) {
		excludes = []string{ToPosix(relative(root, directory))}
	}
	env := map[string]string{"GIT_OBJECT_DIRECTORY": objects, "GIT_ALTERNATE_OBJECT_DIRECTORIES": repositoryObjects}
	return &GitWorkspace{Root: root, GitDir: gitDir, Scratch: directory, Env: env, Excludes: excludes}, nil
}

func withEnv(base map[string]string, key, value string) map[string]string {
	out := make(map[string]string, len(base)+1)
	for k, v := range base {
		out[k] = v
	}
	out[key] = value
	return out
}

// copyIndex copies the repository index; a missing index is not an error.
func copyIndex(source, destination string) error {
	in, err := os.Open(source)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	return err
}

// SnapshotTree writes the complete work tree, including untracked and
// modified files but not ignored ones, as a tree object through a private
// index seeded from the repository's index. New blobs and the tree land in
// the private object store; the repository's index, object store, work tree,
// and refs stay unchanged, and an in-progress merge keeps its unmerged
// entries. It returns the tree object id.
func SnapshotTree(git *GitRunner, workspace *GitWorkspace, signal context.Context) (string, error) {
	scratch, err := os.MkdirTemp(workspace.Scratch, "index-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(scratch)
	index := filepath.Join(scratch, "index")
	// A repository without an index yet (fresh `git init`) starts from scratch.
	if err := copyIndex(filepath.Join(workspace.GitDir, "index"), index); err != nil {
		return "", err
	}
	env := withEnv(workspace.Env, "GIT_INDEX_FILE", index)
	// `--ignore-errors` skips unreadable files and reports them through exit code 1; the index is still complete.
	args := []string{"add", "--all", "--ignore-errors"}
	if len(workspace.Excludes) > 0 {
		args = append(args, "--", ".")
		for _, path := range workspace.Excludes {
			args = append(args, ":(exclude)"+path)
		}
	}
	added, err := git.Run(args, GitRunOptions{Cwd: workspace.Root, Env: env, Signal: signal})
	if err != nil {
		return "", err
	}
	if !added.exited(1) {
		if _, err := ok(added, "git add in "+workspace.Root); err != nil {
			return "", err
		}
	}
	written, err := git.Run([]string{"write-tree"}, GitRunOptions{Cwd: workspace.Root, Env: env, Signal: signal})
	if err != nil {
		return "", err
	}
	if _, err := ok(written, "git write-tree"); err != nil {
		return "", err
	}
	return strings.TrimSpace(written.Stdout), nil
}

// TreeBlob is a blob one snapshot tree holds at a path.
type TreeBlob struct {
	OID string `json:"oid"`
	// Size is the object size in bytes.
	Size int64 `json:"size"`
}

var lsTreeEntry = regexp.MustCompile(`^\d+ (\S+) ([0-9a-f]+) +(\d+)\t`)

// TreeBlobAt returns the blob a snapshot tree holds at one slash-separated
// path relative to the repository root, or nil when the tree holds nothing
// at the path or holds a gitlink or tree there (DSH `treeBlob`).
func TreeBlobAt(git *GitRunner, workspace *GitWorkspace, tree, path string, signal context.Context) (*TreeBlob, error) {
	// The path is a pathspec; literal matching keeps `*`, `?`, and `[` in a file name from selecting another entry.
	result, err := git.Run([]string{"ls-tree", "-z", "-l", tree, "--", path}, GitRunOptions{
		Cwd: workspace.Root, Env: withEnv(workspace.Env, "GIT_LITERAL_PATHSPECS", "1"), Signal: signal,
	})
	if err != nil {
		return nil, err
	}
	if _, err := ok(result, "git ls-tree"); err != nil {
		return nil, err
	}
	entry := strings.Split(result.Stdout, "\x00")[0]
	match := lsTreeEntry.FindStringSubmatch(entry)
	if match == nil || match[1] != "blob" {
		return nil, nil
	}
	size, _ := strconv.ParseInt(match[3], 10, 64)
	return &TreeBlob{OID: match[2], Size: size}, nil
}

// BlobText returns the text of one blob whose size TreeBlobAt reported
// within the inclusive cap.
func BlobText(git *GitRunner, workspace *GitWorkspace, oid string, maxBytes int64, signal context.Context) (string, error) {
	result, err := git.Run([]string{"cat-file", "blob", oid}, GitRunOptions{Cwd: workspace.Root, Env: workspace.Env, MaxBytes: maxBytes, Signal: signal})
	if err != nil {
		return "", err
	}
	if _, err := ok(result, "git cat-file"); err != nil {
		return "", err
	}
	if result.Truncated {
		return "", fmt.Errorf("blob %s exceeds %d bytes", oid, maxBytes)
	}
	return result.Stdout, nil
}

// DiffTrees returns per-file line counts between two snapshot trees, with
// renames detected. It fails when git fails or the output exceeded the cap.
func DiffTrees(git *GitRunner, workspace *GitWorkspace, before, after string, signal context.Context) ([]NumstatEntry, error) {
	if before == after {
		return []NumstatEntry{}, nil
	}
	result, err := git.Run([]string{"diff-tree", "-r", "-M", "-z", "--numstat", before, after}, GitRunOptions{
		Cwd: workspace.Root, Env: workspace.Env, Signal: signal,
	})
	if err != nil {
		return nil, err
	}
	if _, err := ok(result, "git diff-tree"); err != nil {
		return nil, err
	}
	if result.Truncated {
		return nil, errors.New("git diff-tree output exceeded the configured cap")
	}
	return ParseNumstat(result.Stdout)
}

// GitlinkPaths returns the work-tree directories the index records as
// gitlinks: nested repositories and submodules, whose contents snapshots
// never descend into and `check-ignore` refuses to classify.
func GitlinkPaths(git *GitRunner, workspace *GitWorkspace, signal context.Context) (map[string]bool, error) {
	result, err := git.Run([]string{"ls-files", "-z", "--stage"}, GitRunOptions{Cwd: workspace.Root, Env: workspace.Env, Signal: signal})
	if err != nil {
		return nil, err
	}
	if _, err := ok(result, "git ls-files"); err != nil {
		return nil, err
	}
	links := map[string]bool{}
	for _, entry := range strings.Split(result.Stdout, "\x00") {
		if strings.HasPrefix(entry, "160000 ") {
			links[entry[strings.IndexByte(entry, '\t')+1:]] = true
		}
	}
	return links, nil
}

// IgnoredPaths returns the subset of work-tree paths that the repository
// ignores. Tracked files are never reported, so a tracked file matching an
// ignore pattern still counts as covered by snapshots.
func IgnoredPaths(git *GitRunner, workspace *GitWorkspace, paths []string, signal context.Context) (map[string]bool, error) {
	ignored := map[string]bool{}
	if len(paths) == 0 {
		return ignored, nil
	}
	stdin := strings.Join(paths, "\x00") + "\x00"
	result, err := git.Run([]string{"check-ignore", "-z", "--stdin"}, GitRunOptions{
		Cwd: workspace.Root, Env: workspace.Env, Stdin: &stdin, Signal: signal,
	})
	if err != nil {
		return nil, err
	}
	if result.exited(1) {
		return ignored, nil
	}
	if _, err := ok(result, "git check-ignore"); err != nil {
		return nil, err
	}
	for _, path := range strings.Split(result.Stdout, "\x00") {
		if path != "" {
			ignored[path] = true
		}
	}
	return ignored, nil
}
