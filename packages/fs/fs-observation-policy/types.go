// Port of DSH packages/fs/fs-observation-policy/src/types.ts.
//
// Vocabulary for the fs-observation-policy plugin: the minimal
// execution-context view used to derive an observed-state owner from the
// opaque actor the `fs/*` events carry.

package fsobservationpolicy

// FsObservationActor is the minimal view of a tool execution the policy
// needs: DSH narrows the actor to `{ agent?: { session?: object } }`. A Go
// tool execution implements AgentSession, returning `agent.session` — or nil
// when there is no agent or no session. The owner is an opaque identity; the
// policy never reads it.
type FsObservationActor interface {
	AgentSession() any
}
