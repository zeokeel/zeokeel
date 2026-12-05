// Port of DSH packages/experimental/hooks-codex/tests/coverage-prompt.spec.ts:
// the prompt-decision slice plus the matching/no-agent edge paths.

package hookscodex

import "testing"

func TestCoveragePrompt(t *testing.T) {
	defineCoverageCases(t, "prompt", "edge-paths")
}
