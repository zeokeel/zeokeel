// Port of DSH packages/experimental/hooks-codex/tests/coverage-post-tool.spec.ts:
// the post-tool/context slice plus the payload/cwd slice.

package hookscodex

import "testing"

func TestCoveragePostTool(t *testing.T) {
	defineCoverageCases(t, "post-tool", "payload")
}
