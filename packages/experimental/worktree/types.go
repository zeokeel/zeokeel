// Port of DSH packages/experimental/worktree/src/types.ts: public requests and
// results for creating a Git worktree and entering it, for entering an
// existing one, and for restoring a removed one. JSON names are the DSH wire
// and Session-record names.

package worktree

// CreateWorktreeRequest is a new checkout from a locally available Git
// commit, branch, or tag, or from a remote branch fetched first.
type CreateWorktreeRequest struct {
	// Name is the new branch name, also used as the relative checkout
	// directory; nil generates a name.
	Name *string `json:"name,omitempty"`
	// From is the local revision to resolve before creation; nil selects HEAD.
	From *string `json:"from,omitempty"`
	// Fetch fetches From from its remote before resolving it. From must then
	// be the full name of a remote-tracking branch,
	// `refs/remotes/<remote>/<branch>`, of a configured remote; only that
	// branch is fetched, without tags.
	Fetch *bool `json:"fetch,omitempty"`
}

// CreatedWorktree is the committed Git baseline and the calling Session's
// resulting working directory.
type CreatedWorktree struct {
	// Path is the canonical absolute checkout directory in the filesystem
	// provider's execution world.
	Path string `json:"path"`
	// Branch is the newly created branch name.
	Branch string `json:"branch"`
	// BaseCommit is the resolved commit object name; repository-local
	// replacement refs can change its checked-out content.
	BaseCommit string `json:"baseCommit"`
	// RepositoryRoot is the canonical root of the source checkout.
	RepositoryRoot string `json:"repositoryRoot"`
}

// EnterWorktreeRequest names an existing checkout in the worktree pool of the
// checkout the calling Session works in.
type EnterWorktreeRequest struct {
	// Name is the checkout directory relative to the pool: the name `create`
	// gave the worktree.
	Name string `json:"name"`
}

// EnteredWorktree is an existing checkout the calling Session entered.
type EnteredWorktree struct {
	// Path is the canonical absolute checkout directory in the filesystem
	// provider's execution world.
	Path string `json:"path"`
	// Branch is the branch checked out there at entry; nil on a detached HEAD.
	Branch *string `json:"branch,omitempty"`
	// RepositoryRoot is the canonical root of the checkout whose pool holds
	// the worktree; `exit` returns the Session there.
	RepositoryRoot string `json:"repositoryRoot"`
}

// CreateWorktreePhase is the stage of one creation or restoration, reported
// before it begins: `fetch` fetches the remote base branch of a creation that
// asks for it; `prepare` validates the request, allocates the checkout
// directory, and creates the branch, which a restoration creates again only
// when it is gone; `checkout` writes the files and, for a creation, enters
// the checkout.
type CreateWorktreePhase = string

// CreateWorktreePhase values.
const (
	PhaseFetch    CreateWorktreePhase = "fetch"
	PhasePrepare  CreateWorktreePhase = "prepare"
	PhaseCheckout CreateWorktreePhase = "checkout"
)

// RestoreWorktreeRequest is a removed checkout to check out again at its
// recorded directory.
type RestoreWorktreeRequest struct {
	// Path is the canonical checkout directory the worktree had.
	Path string `json:"path"`
	// Branch is the branch the worktree had checked out.
	Branch string `json:"branch"`
	// BaseCommit is the commit the branch started from; a branch that no
	// longer exists is created again here.
	BaseCommit string `json:"baseCommit"`
	// RepositoryRoot is the canonical root of the source checkout.
	RepositoryRoot string `json:"repositoryRoot"`
}

// RestoredWorktree is the outcome of one restoration.
type RestoredWorktree struct {
	// Path is the checkout directory, present again.
	Path string `json:"path"`
	// BranchRecreated reports whether the branch no longer existed and was
	// created again at the base commit, without the commits it had gained.
	BranchRecreated bool `json:"branchRecreated"`
}

// WorktreeCreation is one checkout in a Session's log and whether that
// Session, rather than a fork ancestor, created it.
type WorktreeCreation struct {
	Worktree CreatedWorktree `json:"worktree"`
	// Owned is false for a creation inside the fork-inherited prefix.
	Owned bool `json:"owned"`
}

// Cleanup statuses: `scheduled` until the background inspection ends;
// `retained` when a use, policy, or Git state keeps the checkout; `removed`
// after `git worktree remove`; `failed` when removal threw and may have left
// a partial directory.
const (
	CleanupScheduled = "scheduled"
	CleanupRetained  = "retained"
	CleanupRemoved   = "removed"
	CleanupFailed    = "failed"
)

// WorktreeCleanup is the process-local state of one archive-triggered cleanup
// of a checkout.
type WorktreeCleanup struct {
	// Revision is the monotonic attempt number within this Host lifetime; a
	// Remote waits on a specific one.
	Revision int `json:"revision"`
	// Status is one of the Cleanup* statuses.
	Status string `json:"status"`
}
