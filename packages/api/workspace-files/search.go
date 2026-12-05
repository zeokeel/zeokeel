// Port of DSH packages/api/workspace-files/src/search.ts.
//
// Workspace-relative name and path discovery through packaged ripgrep.

package workspacefiles

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/util/ripgrep"
)

// SearchLimits are the deployment budgets on one search's results, listed
// files and process.
type SearchLimits struct {
	// MaxResults caps returned matches; additional matches report truncation.
	MaxResults int `json:"maxResults"`
	// MaxEntries caps files considered from rg output; an extra file
	// terminates rg and reports the search incomplete.
	MaxEntries int `json:"maxEntries"`
	// GraceMs is the search process termination grace.
	GraceMs int `json:"graceMs"`
	// TimeoutMs is the search deadline; expiry rejects rather than returning
	// partial results.
	TimeoutMs int `json:"timeoutMs"`
	// StderrMaxBytes caps retained search-process stderr diagnostics.
	StderrMaxBytes int `json:"stderrMaxBytes"`
}

// SearchSpec is the resolved inputs of one search; the caller validates the
// root and trims the query.
type SearchSpec struct {
	SearchLimits
	// Cwd is the canonical workspace root in the subprocess execution world.
	Cwd string
	// Query is non-empty without surrounding whitespace.
	Query string
	// ExcludedPaths are literal names at any depth, or exact root-relative
	// paths when containing `/`.
	ExcludedPaths []string
	// IncludeHidden is whether hidden files and directories may participate.
	IncludeHidden bool
	// RespectGitignore is whether ripgrep's native ignore rules apply.
	RespectGitignore bool
}

// vcsNames never contribute files or inferred directories.
var vcsNames = []string{".git", ".svn", ".hg", ".bzr", ".jj", ".sl"}

var globMeta = regexp.MustCompile(`[\\*?\[\]{}!]`)

// exclusion quotes names as literal rg glob components, not patterns.
func exclusion(path string) string {
	literal := globMeta.ReplaceAllString(path, `\$0`)
	prefix := ""
	if strings.Contains(path, "/") {
		prefix = "/"
	}
	return "--glob=!" + prefix + literal
}

// jsExitCode renders a JS template interpolation of a nullable exit code.
func jsExitCode(code *int) string {
	if code == nil {
		return "null"
	}
	return strconv.Itoa(*code)
}

func jsSignal(signal string) string {
	if signal == "" {
		return "null"
	}
	return signal
}

// SearchWorkspace matches names, or relative paths for queries containing
// `/`, without case. Directories derive only from listed files; empty
// directories and links are absent. Results sort by depth, then path, after
// scanning the bounded file set. Exit 2 reports partial results; launch and
// other execution failures fail with a RemoteError. Cancellation returns the
// signal's cause unchanged.
func SearchWorkspace(runtime ripgrep.Spawner, spec SearchSpec, signal context.Context) (WorkspaceFileSearchResult, error) {
	timeoutErr := gateway.NewRemoteError(CodeSearchFailed, "Workspace file search timed out; narrow the workspace or increase search.timeoutMs", map[string]any{})
	combined, cancel := context.WithCancelCause(signal)
	defer cancel(nil)
	var timedOut func() bool
	{
		fired := make(chan struct{})
		timer := time.AfterFunc(time.Duration(spec.TimeoutMs)*time.Millisecond, func() {
			close(fired)
			cancel(timeoutErr)
		})
		defer timer.Stop()
		timedOut = func() bool {
			select {
			case <-fired:
				return true
			default:
				return false
			}
		}
	}
	throwIfAborted := func() error {
		if combined.Err() != nil {
			return context.Cause(combined)
		}
		return nil
	}
	needle := strings.ToLower(spec.Query)
	byPath := strings.Contains(spec.Query, "/")
	entries := map[string]WorkspaceFileSearchMatch{}
	admit := func(path, kind string) {
		name := path[strings.LastIndex(path, "/")+1:]
		subject := name
		if byPath {
			subject = path
		}
		if strings.Contains(strings.ToLower(subject), needle) {
			entries[path] = WorkspaceFileSearchMatch{Path: path, Type: kind}
		}
	}
	if err := throwIfAborted(); err != nil {
		return WorkspaceFileSearchResult{}, err
	}
	argv := []string{"--files", "--sort=path", "--null", "--path-separator=/"}
	if spec.IncludeHidden {
		argv = append(argv, "--hidden")
	}
	if !spec.RespectGitignore {
		argv = append(argv, "--no-ignore")
	}
	for _, name := range append(append([]string{}, vcsNames...), spec.ExcludedPaths...) {
		argv = append(argv, exclusion(name))
	}
	launchFailure := func(cause error) error {
		if signal.Err() != nil {
			return context.Cause(signal)
		}
		if timedOut() {
			return timeoutErr
		}
		failure := gateway.NewRemoteError(CodeSearchFailed, fmt.Sprintf("Could not launch or read workspace file search: %s; the subprocess provider must be able to execute the packaged ripgrep binary", jsErrorString(cause)), map[string]any{})
		failure.Cause = cause
		return failure
	}
	handle, err := ripgrep.SpawnRipgrep(runtime, subprocess.SpawnSpec{
		Argv: argv,
		Cwd:  spec.Cwd,
		Stdio: subprocess.Stdio{
			Stdin:  subprocess.StdinMode{Kind: subprocess.StdinIgnore},
			Stdout: subprocess.Pipe(),
			Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: int64(spec.StderrMaxBytes)}),
		},
		GraceMs: float64(spec.GraceMs),
		Signal:  combined,
	})
	if err != nil {
		return WorkspaceFileSearchResult{}, launchFailure(err)
	}
	listed := 0
	run, err := ripgrep.ReadRipgrepLines(handle, 0, func(path string) (bool, error) {
		if listed == spec.MaxEntries {
			return false, nil
		}
		admit(path, "file")
		end := strings.LastIndex(path, "/")
		for end != -1 {
			admit(path[:end], "directory")
			end = strings.LastIndex(path[:end], "/")
		}
		listed++
		return true, nil
	})
	if err != nil {
		return WorkspaceFileSearchResult{}, launchFailure(err)
	}
	stderr := ""
	if reader := handle.Collected().Stderr; reader != nil {
		stderr = strings.TrimSpace(reader.ReadFromByte(0).Text)
	}
	if err := throwIfAborted(); err != nil {
		return WorkspaceFileSearchResult{}, err
	}
	outcome := run.Outcome
	exit := -1
	if outcome.ExitCode != nil {
		exit = *outcome.ExitCode
	}
	if !run.Stopped && (outcome.Signal != "" || (exit != 0 && exit != 1 && exit != 2)) {
		detail := ""
		if stderr != "" {
			detail = ": " + stderr
		}
		return WorkspaceFileSearchResult{}, gateway.NewRemoteError(CodeSearchFailed, fmt.Sprintf("Workspace file search exited with code %s and signal %s; check the subprocess provider%s", jsExitCode(outcome.ExitCode), jsSignal(outcome.Signal), detail), map[string]any{})
	}
	matches := make([]WorkspaceFileSearchMatch, 0, len(entries))
	for _, match := range entries {
		matches = append(matches, match)
	}
	sort.Slice(matches, func(i, j int) bool {
		di, dj := strings.Count(matches[i].Path, "/"), strings.Count(matches[j].Path, "/")
		if di != dj {
			return di < dj
		}
		return matches[i].Path < matches[j].Path
	})
	result := WorkspaceFileSearchResult{Matches: matches, Truncated: len(matches) > spec.MaxResults, Incomplete: run.Stopped || exit == 2}
	if result.Truncated {
		result.Matches = matches[:spec.MaxResults]
	}
	return result, nil
}

// jsErrorString is JS `String(error)`: "<name>: <message>".
func jsErrorString(err error) string {
	name := "Error"
	var named interface{ ErrorName() string }
	if errors.As(err, &named) && named.ErrorName() != "" {
		name = named.ErrorName()
	}
	return name + ": " + err.Error()
}
