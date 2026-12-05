// Port of DSH packages/experimental/liveshare/src/fork-lineage.ts.
//
// Branch facts the owner host publishes for the branch children of a shared
// Session. These facts are not part of the Session log: which branches a page
// may see, and whether each branch's workspace stays read-only for it, come from
// the fork registry's record of the reader that created the branch.

package liveshare

// ForkLineageKey is the projection key carrying ForkLineage for one session
// list row.
const ForkLineageKey = "forkLineage"

// ForkLineage is the branch facts one reader was given for one branch of a
// shared Session.
type ForkLineage struct {
	// Origin is how the Session came to exist; only `fork` is published.
	Origin string `json:"origin"`
	// SourceSessionID is the Session the branch was cut from.
	SourceSessionID string `json:"sourceSessionId"`
	// AuthoredByViewer is true when the reader created the branch it is reading.
	AuthoredByViewer bool `json:"authoredByViewer"`
	// WorkspaceReadOnly is true when the branch's workspace stays read-only.
	WorkspaceReadOnly bool `json:"workspaceReadOnly"`
}

// ForkLineageValue builds the value to publish under ForkLineageKey.
func ForkLineageValue(sourceSessionID string) ForkLineage {
	return ForkLineage{Origin: "fork", SourceSessionID: sourceSessionID, AuthoredByViewer: true, WorkspaceReadOnly: true}
}
