// Port of DSH packages/experimental/hooks-claude-code/tests/coverage-stop.spec.ts:
// one independently schedulable slice of the coverage matrix.

package hooksclaudecode

import "testing"

func TestCoverageStop(t *testing.T) {
	defineCoverageCases(t, "stop")
}
