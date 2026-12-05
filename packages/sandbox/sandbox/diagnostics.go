// Port of DSH packages/sandbox/sandbox/src/diagnostics.ts.
//
// Classify observed sandbox runner failures and file-effect denials.

package sandbox

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// SpawnFacts is the Node spawn-error shape `{ code, syscall, path }` a Go
// error may expose explicitly (Go-only: lets a provider or test hand the
// exact Node facts through). HasPath false means `path` is absent.
type SpawnFacts struct {
	Code    string
	Syscall string
	Path    string
	HasPath bool
}

// SpawnFactsError is implemented by errors that carry SpawnFacts directly.
type SpawnFactsError interface {
	error
	SpawnFacts() SpawnFacts
}

// spawnFactsOf derives the Node spawn facts from a Go spawn error: an
// explicit SpawnFactsError; a Node-shaped runner error; an *exec.Error (lookup failure: `spawn <name>`
// with path <name>); or an *fs.PathError whose Op is `fork/exec` (exec
// failure: `spawn <path>` with that path). Other errors carry no facts.
func spawnFactsOf(err error) (SpawnFacts, bool) {
	var explicit SpawnFactsError
	if errors.As(err, &explicit) {
		return explicit.SpawnFacts(), true
	}
	// A Node-shaped error revived from a provider runner (the Linux scope
	// bootstrap's startup-error record) carries DSH's own { code, syscall,
	// path } fields; read them the way DSH reads them off the error.
	var node interface {
		NodeErrorCode() string
		NodeSyscall() string
		NodePath() string
	}
	if errors.As(err, &node) && node.NodeErrorCode() != "" && node.NodeSyscall() != "" {
		return SpawnFacts{Code: node.NodeErrorCode(), Syscall: node.NodeSyscall(), Path: node.NodePath(), HasPath: node.NodePath() != ""}, true
	}
	var execErr *exec.Error
	if errors.As(err, &execErr) {
		code := errnoCodeOf(execErr.Err)
		if errors.Is(execErr.Err, exec.ErrNotFound) {
			code = "ENOENT"
		}
		return SpawnFacts{Code: code, Syscall: "spawn " + execErr.Name, Path: execErr.Name, HasPath: true}, true
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) && pathErr.Op == "fork/exec" {
		return SpawnFacts{Code: errnoCodeOf(pathErr.Err), Syscall: "spawn " + pathErr.Path, Path: pathErr.Path, HasPath: true}, true
	}
	return SpawnFacts{}, false
}

func errnoCodeOf(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return ErrnoCode(errno)
	}
	return ""
}

// executableSpawnCodes are the spawn codes proven to identify executable
// resolution or permission failure.
var executableSpawnCodes = map[string]bool{"EACCES": true, "ENOENT": true}

// isUsableWorkdir reports whether the caller-owned spawn cwd can be entered.
func isUsableWorkdir(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return false
	}
	return accessExecute(path)
}

// IsRunnerSpawnFailure attributes only ENOENT/EACCES spawn failures whose
// error path equals argv[0] after independently ruling out the caller-owned
// cwd. A supplied error path must exactly identify the runner; without one,
// the syscall must. runnerProgram "" means undefined.
func IsRunnerSpawnFailure(err error, runnerProgram string, workdir string) bool {
	if runnerProgram == "" || !isUsableWorkdir(workdir) {
		return false
	}
	if err == nil {
		return false
	}
	facts, ok := spawnFactsOf(err)
	if !ok || !executableSpawnCodes[facts.Code] {
		return false
	}
	if facts.Syscall == "" {
		return false
	}
	exactSyscall := "spawn " + runnerProgram
	if !facts.HasPath {
		return facts.Syscall == exactSyscall
	}
	if facts.Path == "" || facts.Path != runnerProgram {
		return false
	}
	return facts.Syscall == "spawn" || facts.Syscall == exactSyscall
}

// RunnerFailureMatch is fatal runner evidence retained for
// infrastructure-error detail.
type RunnerFailureMatch struct {
	// Detail is the original stderr line that matched a fatal signature.
	Detail string `json:"detail"`
}

// ClassifyRunnerFailure classifies one settled process against the selected
// backend's structured runner-failure rules. exitCode nil means signal
// termination. It returns the first matching fatal line, or nil.
func ClassifyRunnerFailure(exitCode *int, stderr string, rules []RunnerFailureRule) *RunnerFailureMatch {
	if exitCode == nil || *exitCode == 0 {
		return nil
	}
	lines := splitLines(stderr)
	for _, rule := range rules {
		if rule.AllowedExitCodes != nil && !containsInt(rule.AllowedExitCodes, *exitCode) {
			continue
		}
		informational := map[string]bool{}
		for _, line := range rule.InformationalLines {
			informational[strings.ToLower(line)] = true
		}
		fatal := []string{}
		for _, signature := range rule.FatalSignatures {
			if strings.TrimSpace(signature) != "" {
				fatal = append(fatal, strings.ToLower(signature))
			}
		}
		for _, line := range lines {
			lowered := strings.ToLower(line)
			if informational[lowered] {
				continue
			}
			for _, signature := range fatal {
				if strings.Contains(lowered, signature) {
					return &RunnerFailureMatch{Detail: line}
				}
			}
		}
	}
	return nil
}

// splitLines is `stderr.split(/\r?\n/)`.
func splitLines(text string) []string {
	parts := strings.Split(text, "\n")
	for i, part := range parts {
		parts[i] = strings.TrimSuffix(part, "\r")
	}
	return parts
}

func containsInt(values []int, value int) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

// MatchesSignature matches a non-zero exit against case-insensitive stderr
// signatures; exitCode nil means signal termination.
func MatchesSignature(exitCode *int, stderr string, signatures []string) bool {
	if exitCode == nil || *exitCode == 0 {
		return false
	}
	lowered := strings.ToLower(stderr)
	for _, signature := range signatures {
		if strings.Contains(lowered, strings.ToLower(signature)) {
			return true
		}
	}
	return false
}
