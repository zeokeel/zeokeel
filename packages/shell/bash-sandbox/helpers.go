// Port of DSH packages/shell/bash-sandbox/src/helpers.ts.
//
// Shell-result projection over shared sandbox diagnostics.

package bashsandbox

import (
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
)

// IsRunnerSpawnFailure re-exports the sandbox seam's spawn attribution.
var IsRunnerSpawnFailure = sandbox.IsRunnerSpawnFailure

// ClassifyRunnerFailure re-exports the sandbox seam's runner classifier.
var ClassifyRunnerFailure = sandbox.ClassifyRunnerFailure

// MatchesSignature re-exports the sandbox seam's denial matcher.
var MatchesSignature = sandbox.MatchesSignature

// ClassifyDenial classifies a failed run against the selected backend's
// denial dialect (case-insensitive denial substrings from the active wrap).
func ClassifyDenial(result shell.ShellRunResult, signatures []string) bool {
	return sandbox.MatchesSignature(result.ExitCode, result.Stderr.Text, signatures)
}
