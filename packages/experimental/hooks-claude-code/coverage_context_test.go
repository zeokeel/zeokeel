// Port of DSH packages/experimental/hooks-claude-code/tests/coverage-context.spec.ts:
// one independently schedulable slice of the coverage matrix.

package hooksclaudecode

import "testing"

func TestCoverageContext(t *testing.T) {
	defineCoverageCases(t, "context")
}
