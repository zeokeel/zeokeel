// Port of DSH packages/subagent/subagent/src/depth.ts.
//
// Delegation-depth accounting: the recursion budget a parent passes to its
// children. Kept apart from the service so composition helpers can read it
// without importing the registry.

package subagent

import (
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
)

// maxSafeInteger is JavaScript's Number.MAX_SAFE_INTEGER.
const maxSafeInteger = 9007199254740991

// DelegationDepthOf reads an agent's delegation depth, treating absence as
// top-level depth zero. The persisted session header is authoritative and
// monotone: a runtime `AgentOptions.SubagentDepth` may DEEPEN the count but
// can never lower it — a resumed child arrives with fresh options, and
// counting it from zero would let it delegate as if it were top-level.
//
// It fails with CodeInvalidDepth when the runtime depth is not a non-negative
// safe integer.
func DelegationDepthOf(agent coreagent.Agent) (int, error) {
	runtimeDepth := 0
	hasRuntime := false
	if options := agent.Options(); options != nil && options.SubagentDepth != nil {
		runtimeDepth = *options.SubagentDepth
		hasRuntime = true
		if !isSafeNonNegative(runtimeDepth) {
			return 0, NewSubagentError("agent subagentDepth must be a non-negative safe integer", CodeInvalidDepth, nil)
		}
	}
	// The header value was validated at the session boundary (creation and
	// persistence load both construct through the store).
	headerDepth := 0
	if depth := agent.Session().Header().DelegationDepth; depth != nil {
		headerDepth = *depth
	}
	if hasRuntime && runtimeDepth > headerDepth {
		return runtimeDepth, nil
	}
	return headerDepth, nil
}

// isSafeNonNegative reports whether value is a non-negative safe integer
// (Go cannot distinguish `-0`, so the JS `Object.is(value, -0)` arm collapses
// onto zero).
func isSafeNonNegative(value int) bool {
	return value >= 0 && value <= maxSafeInteger
}

// AssertSubagentMaxDepth rejects a recursion cap that cannot represent an
// exact delegation depth. Go has no `TypeError`; the failure is the same
// message DSH throws.
func AssertSubagentMaxDepth(maxDepth *int) error {
	if maxDepth == nil {
		return nil
	}
	if !isSafeNonNegative(*maxDepth) {
		return &TypeError{Message: "subagent maxDepth must be a non-negative safe integer"}
	}
	return nil
}

// TypeError is the Go stand-in for a JavaScript `TypeError` thrown by a
// boundary assertion (Go has no `TypeError`; Go-idiomatic callers receive it
// as an error instead of a panic).
type TypeError struct{ Message string }

// Error implements error.
func (e *TypeError) Error() string { return e.Message }

// ErrorName is the JavaScript `name`.
func (*TypeError) ErrorName() string { return "TypeError" }
