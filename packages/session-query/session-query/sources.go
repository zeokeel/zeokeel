// Port of DSH packages/session-query/session-query/src/sources.ts: shared
// immutable-header checks for logical session source observers.

package sessionquery

import (
	"fmt"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

func depthOf(header session.SessionHeader) int {
	if header.DelegationDepth == nil {
		return 0
	}
	return *header.DelegationDepth
}

// AssertSessionHeadersCompatible rejects incompatible observations of one
// logical session source.
func AssertSessionHeadersCompatible(a, b session.SessionHeader) error {
	if a.ID != b.ID ||
		a.CreatedAt != b.CreatedAt ||
		a.Cwd != b.Cwd ||
		a.ParentSession != b.ParentSession ||
		a.IsSeeded != b.IsSeeded ||
		depthOf(a) != depthOf(b) {
		return NewSessionQueryError(fmt.Sprintf("session source headers conflict for session %q", string(a.ID)), CodeSourceConflict, nil)
	}
	return nil
}

// cloneHeader is structuredClone(header).
func cloneHeader(header session.SessionHeader) session.SessionHeader {
	if header.DelegationDepth != nil {
		depth := *header.DelegationDepth
		header.DelegationDepth = &depth
	}
	return header
}
