// Port of DSH packages/experimental/hooks-codex/tests/coverage-result-shape.spec.ts:
// the hook-result shape and configuration slice.

package hookscodex

import "testing"

func TestCoverageResultShape(t *testing.T) {
	defineCoverageCases(t, "result-shape")
}
