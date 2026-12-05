// Port of DSH packages/spill/spill-policy/src/types.ts.
//
// Vocabulary for the spill-policy plugin: the minimal structural view of a
// tool execution the policy needs to derive the owning session for a spill
// artifact. The Go `ToolExecution` carries the real agent and session, so the
// view is an accessor helper rather than an interface.

package spillpolicy

import (
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
)

// spillOwner is the owning session's header id for one execution, when there
// is one (DSH `SpillPolicyExec['agent']?.session.header.id`).
func spillOwner(exec *tools.ToolExecution) (session.SessionID, bool) {
	if exec == nil || exec.Agent == nil {
		return "", false
	}
	agentSession := exec.Agent.Session()
	if agentSession == nil {
		return "", false
	}
	return agentSession.Header().ID, true
}
