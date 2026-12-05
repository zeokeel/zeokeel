// Port of DSH packages/shell/pwsh-sandbox/src/helpers.ts.
//
// Internal sandbox-result classification helpers. DSH keeps a deliberate
// call-for-call copy of the shared sandbox diagnostics here; the Go port
// re-exports the dsh-sandbox implementations (identical dialect).

package pwshsandbox

import (
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
)

// IsRunnerSpawnFailure attributes only ENOENT/EACCES failures whose path or
// syscall identifies argv[0] after independently ruling out the caller-owned
// cwd.
var IsRunnerSpawnFailure = sandbox.IsRunnerSpawnFailure

// ClassifyRunnerFailure classifies one settled process against the selected
// backend's structured runner-failure rules.
var ClassifyRunnerFailure = sandbox.ClassifyRunnerFailure

// MatchesSignature matches a non-zero exit against case-insensitive stderr
// signatures.
var MatchesSignature = sandbox.MatchesSignature

// ClassifyDenial classifies a failed run against the selected backend's
// denial dialect.
func ClassifyDenial(result shell.ShellRunResult, signatures []string) bool {
	return sandbox.MatchesSignature(result.ExitCode, result.Stderr.Text, signatures)
}
