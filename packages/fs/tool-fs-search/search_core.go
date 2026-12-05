// Port of DSH packages/fs/tool-fs-search/src/search-core.ts.
//
// Shared execution plumbing for the `glob` / `grep` search tools: the
// package-owned `SEARCH_*` error vocabulary, one spawn helper that runs the
// packaged ripgrep binary with a plain argv vector and returns complete raw
// stdout, the best-effort formatted-result spill handoff, and
// workdir-relative path display. Both tools execute as ordinary foreground
// spawns through `ctx.subprocess` — never a shell, never a background task.

package toolfssearch

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/spill/spill"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	outputretention "github.com/zeokeel/zeokeel/packages/util/output-retention"
	"github.com/zeokeel/zeokeel/packages/util/ripgrep"
)

// RAW_OUTPUT_MAX_BYTES is the default cap on the complete raw `rg` stdout
// the tools will parse (the `rawOutputMaxBytes` config).
const RAW_OUTPUT_MAX_BYTES = 20_000_000

// SEARCH_TIMEOUT_MS is the default cooperative tool-call timeout budget (ms).
const SEARCH_TIMEOUT_MS = 30_000

// SEARCH_STDERR_MAX_BYTES is the default cap on the retained stderr tail of
// one search run — a diagnostic excerpt only.
const SEARCH_STDERR_MAX_BYTES = 64 * 1024

// SEARCH_GRACE_MS is the default terminate grace period for a search process (ms).
const SEARCH_GRACE_MS = 3_000

// SEARCH_META_MAX_BYTES is the default cap in bytes on one search's
// serialized `presentationMeta`.
const SEARCH_META_MAX_BYTES = 65_536

// SearchErrorCode is a stable, machine-routable search failure code.
type SearchErrorCode = string

// The search failure codes.
const (
	SEARCH_INVALID_PATTERN     SearchErrorCode = "SEARCH_INVALID_PATTERN"
	SEARCH_FAILED              SearchErrorCode = "SEARCH_FAILED"
	SEARCH_RAW_OUTPUT_OVERFLOW SearchErrorCode = "SEARCH_RAW_OUTPUT_OVERFLOW"
	SEARCH_ABORTED             SearchErrorCode = "SEARCH_ABORTED"
)

// SearchError is the typed search failure (name `SearchError`).
type SearchError struct {
	*dsherror.HarnessError
}

// Unwrap exposes the HarnessError so errors.As finds both layers.
func (e *SearchError) Unwrap() error { return e.HarnessError }

// NewSearchError builds a SearchError; cause may be nil.
func NewSearchError(message string, code SearchErrorCode, cause error) *SearchError {
	return &SearchError{dsherror.Named("SearchError", message, code, cause)}
}

// RipgrepRun is the completed acquisition of one `rg` run.
type RipgrepRun struct {
	// Stdout is the complete raw stdout retained by the subprocess seam.
	Stdout string
	// NoMatches is true when ripgrep exited 1: a successful search with zero results.
	NoMatches bool
	// Workdir is the resolved working directory the command ran in.
	Workdir string
}

// WorkingDirectory is the `ctx.workingDirectory` surface the search needs.
type WorkingDirectory interface {
	Ensure(signal context.Context, agent coreagent.Agent) (string, error)
}

func stderrExcerpt(stderrText string, truncated bool) string {
	text := strings.TrimSpace(stderrText)
	if text == "" {
		return ""
	}
	if truncated {
		return text + " [stderr truncated]"
	}
	return text
}

var invalidPatternPattern = regexp.MustCompile(`(?i)regex parse error|error parsing glob`)

func classifyRunFailure(toolName string, exitCode int, stderrText string, stderrTruncated bool) *SearchError {
	stderr := stderrExcerpt(stderrText, stderrTruncated)
	if invalidPatternPattern.MatchString(stderr) {
		return NewSearchError(fmt.Sprintf("%s pattern rejected by ripgrep: %s", toolName, stderr), SEARCH_INVALID_PATTERN, nil)
	}
	suffix := ""
	if stderr != "" {
		suffix = ": " + stderr
	}
	return NewSearchError(fmt.Sprintf("%s search failed (exit %d)%s", toolName, exitCode, suffix), SEARCH_FAILED, nil)
}

func completeStdout(toolName string, stdout subprocess.OutputRead, rawOutputMaxBytes int) (string, error) {
	const narrow = "narrow pattern, path, or include and retry"
	if !stdout.Lossy {
		if inlineBytes := len(stdout.Text); inlineBytes > rawOutputMaxBytes {
			return "", NewSearchError(fmt.Sprintf("%s produced %d bytes of raw output, over the %d-byte cap; %s", toolName, inlineBytes, rawOutputMaxBytes, narrow), SEARCH_RAW_OUTPUT_OVERFLOW, nil)
		}
		return stdout.Text, nil
	}
	return "", NewSearchError(fmt.Sprintf("%s produced more raw output than the subprocess seam retained within the %d-byte cap; %s", toolName, rawOutputMaxBytes, narrow), SEARCH_RAW_OUTPUT_OVERFLOW, nil)
}

func abortedError(toolName string) *SearchError {
	return NewSearchError(toolName+" was aborted before completion (tool timeout or caller cancellation)", SEARCH_ABORTED, nil)
}

func signalAborted(signal context.Context) bool {
	return signal != nil && signal.Err() != nil
}

// RunRipgrep runs the packaged ripgrep binary with a plain argv vector and
// returns its complete raw stdout. The working directory is the calling
// agent's session current directory when available, else the process cwd.
// exec.Signal is forwarded so the cooperative tool timeout and caller
// cancellation terminate the process tree. Exit 0 is success, exit 1 is
// success with zero results (NoMatches), anything else is a *SearchError.
func RunRipgrep(runtime subprocess.Runtime, workingDirectory WorkingDirectory, exec *tools.ToolExecution, toolName string, argv []string, rawOutputMaxBytes, graceMs, stderrMaxBytes int) (RipgrepRun, error) {
	if signalAborted(exec.Signal) {
		return RipgrepRun{}, abortedError(toolName)
	}
	var workdir string
	if exec.Agent == nil {
		cwd, err := os.Getwd()
		if err != nil {
			return RipgrepRun{}, err
		}
		workdir = cwd
	} else {
		cwd, err := workingDirectory.Ensure(exec.Signal, exec.Agent)
		if err != nil {
			return RipgrepRun{}, err
		}
		workdir = cwd
	}
	handle, err := spawnRipgrep(runtime, subprocess.SpawnSpec{
		Argv: argv,
		Cwd:  workdir,
		Stdio: subprocess.Stdio{
			Stdin:  subprocess.StdinMode{Kind: subprocess.StdinIgnore},
			Stdout: subprocess.Collected(subprocess.Collect{MaxBytes: int64(rawOutputMaxBytes)}),
			Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: int64(stderrMaxBytes)}),
		},
		GraceMs: float64(graceMs),
		Signal:  exec.Signal,
	})
	if err != nil {
		if signalAborted(exec.Signal) {
			return RipgrepRun{}, abortedError(toolName)
		}
		return RipgrepRun{}, NewSearchError(toolName+" could not start its search command (ripgrep launch failed)", SEARCH_FAILED, err)
	}
	outcome, err := handle.Done()
	if err != nil {
		return RipgrepRun{}, NewSearchError(toolName+" subprocess failed before reporting an outcome (ripgrep provider failure)", SEARCH_FAILED, err)
	}
	collected := handle.Collected()
	if collected.Stdout == nil || collected.Stderr == nil {
		return RipgrepRun{}, NewSearchError(toolName+" search command produced no collected output streams", SEARCH_FAILED, nil)
	}
	stdout := collected.Stdout.ReadFromByte(0)
	stderr := collected.Stderr.ReadFromByte(0)
	if signalAborted(exec.Signal) {
		return RipgrepRun{}, abortedError(toolName)
	}
	if outcome.Signal != "" || outcome.ExitCode == nil {
		name := outcome.Signal
		if name == "" {
			name = "(unknown)"
		}
		return RipgrepRun{}, NewSearchError(fmt.Sprintf("%s search command was killed by signal %s", toolName, name), SEARCH_FAILED, nil)
	}
	if code := *outcome.ExitCode; code != 0 && code != 1 {
		return RipgrepRun{}, classifyRunFailure(toolName, code, stderr.Text, stderr.Lossy)
	}
	text, err := completeStdout(toolName, stdout, rawOutputMaxBytes)
	if err != nil {
		return RipgrepRun{}, err
	}
	return RipgrepRun{Stdout: text, NoMatches: *outcome.ExitCode == 1, Workdir: workdir}, nil
}

// spawnRipgrep converts a panicking spawn (DSH: a synchronous throw at
// creation) into an error, like the rest of the launch failure domain.
func spawnRipgrep(runtime subprocess.Runtime, spec subprocess.SpawnSpec) (handle subprocess.Handle, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("%v", recovered)
		}
	}()
	return ripgrep.SpawnRipgrep(runtime, spec)
}

// ResolveRgPath is the re-exported lazy packaged-ripgrep resolution.
func ResolveRgPath() (string, error) { return ripgrep.ResolveRgPath() }

// ToWorkdirRelative maps an `rg` output path to its display form: absolute
// paths inside the resolved workdir become workdir-relative; everything else
// passes through unchanged.
func ToWorkdirRelative(path, workdir string) string {
	if !filepath.IsAbs(path) {
		return path
	}
	rel, err := filepath.Rel(workdir, path)
	if err != nil {
		return path
	}
	if rel == "" {
		return "."
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}
	return rel
}

// GrepMatch is one parsed match: the file, the 1-based line number, and the
// (possibly previewed) line text.
type GrepMatch struct {
	Path       string `json:"path"`
	LineNumber int    `json:"lineNumber"`
	Line       string `json:"line"`
}

// PreviewLine bounds one matched-line preview to maxBytes (UTF-8 boundary
// preserved) and marks the cut with ` (line truncated)`.
func PreviewLine(line string, maxBytes int) string {
	retainer, err := outputretention.NewTextRetainer(outputretention.TextRetentionStrategy{Kind: outputretention.TextHead, MaxBytes: maxBytes})
	if err != nil {
		return line
	}
	retainer.PushString(line)
	kept := retainer.Finish()
	if kept.Truncated {
		return kept.Text + " (line truncated)"
	}
	return kept.Text
}

// RetainGrepMatches applies the shared inline cap to a canonical `grep`
// match list: preview each retained line and keep the first maxMatches.
func RetainGrepMatches(matches []GrepMatch, maxMatches, maxLineBytes int) outputretention.RetainedItems[GrepMatch] {
	retainer, _ := outputretention.NewItemRetainer[GrepMatch](outputretention.ItemRetentionStrategy{Kind: "head", MaxItems: maxMatches})
	for _, match := range matches {
		match.Line = PreviewLine(match.Line, maxLineBytes)
		retainer.Push(match)
	}
	return retainer.Finish()
}

// RetainGlobPaths applies the shared inline cap to a canonical `glob` path list.
func RetainGlobPaths(paths []string, maxResults int) outputretention.RetainedItems[string] {
	retainer, _ := outputretention.NewItemRetainer[string](outputretention.ItemRetentionStrategy{Kind: "head", MaxItems: maxResults})
	for _, path := range paths {
		retainer.Push(path)
	}
	return retainer.Finish()
}

// TrySaveFormattedResult is the best-effort save of one complete formatted
// search result through `ctx.spillStore`. A missing backend, a call with no
// session owner, or a SaveText failure logs a warning and returns nil.
func TrySaveFormattedResult(ctx cordis.Context, exec *tools.ToolExecution, suggestedName, content string) *spill.SpillRef {
	if exec.Agent == nil || exec.Agent.Session() == nil {
		ctx.Logger().Warn(fmt.Sprintf("tool-fs-search: no session owner for %s result; complete result not saved", exec.Name), nil)
		return nil
	}
	sessionID := exec.Agent.Session().Header().ID
	store, ok := cordis.Get(ctx, spill.Key)
	if !ok || store == nil {
		ctx.Logger().Warn(fmt.Sprintf("tool-fs-search: no ctx.spillStore backend loaded; complete %s result not saved", exec.Name), nil)
		return nil
	}
	signal := exec.Signal
	if signal == nil {
		signal = context.Background()
	}
	ref, err := store.SaveText(signal, spill.SaveTextSpill{
		Owner:         spill.SpillOwner{SessionID: sessionID},
		Source:        spill.SpillSource{Kind: spill.SourceTool, ToolName: exec.Name, CallID: exec.CallID, Label: "result"},
		SuggestedName: suggestedName,
		Content:       content,
	})
	if err != nil {
		// Best-effort: a storage failure must never fail the search or hide
		// the inline result.
		ctx.Logger().Warn(fmt.Sprintf("tool-fs-search: saveText failed for %s: %s; complete result not saved", exec.Name, errorString(err)), nil)
		return nil
	}
	return &ref
}

// errorString is JS `String(error)` for an Error: `<name>: <message>`.
func errorString(err error) string {
	if named, ok := err.(interface{ ErrorName() string }); ok {
		return named.ErrorName() + ": " + err.Error()
	}
	return "Error: " + err.Error()
}
