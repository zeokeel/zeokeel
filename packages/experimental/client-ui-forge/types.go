// Port of DSH packages/experimental/client-ui-forge/src/types.ts: the panel
// state, local changes, lens, and worktree vocabulary that crosses the
// `forgePanel` Remote, and the controller configuration.
//
// Closed TypeScript unions become structs with a kind discriminator and a
// MarshalJSON that writes DSH's shape (see PARITY.md).

package clientuiforge

import (
	"context"
	"encoding/json"

	"github.com/zeokeel/zeokeel/packages/experimental/forge"
	forgesession "github.com/zeokeel/zeokeel/packages/experimental/forge-session"
)

// ForgeCheckout is the checkout a Session works in.
type ForgeCheckout struct {
	// Root is the canonical absolute top-level directory.
	Root string `json:"root"`
	// Branch is the checked-out local branch, nil when HEAD is detached.
	Branch *string `json:"branch"`
	// Linked says whether the checkout is a linked worktree.
	Linked bool `json:"linked"`
	// Commit is the abbreviated commit HEAD names, nil while the branch has none.
	Commit *string `json:"commit"`
}

// ForgeCheckoutState is `pending | none | failed | ready`.
type ForgeCheckoutState struct {
	State string
	// Message is the failure's reason, while State is `failed`.
	Message string
	// Checkout is the inspected checkout, while State is `ready`.
	Checkout ForgeCheckout
}

// Checkout states.
const (
	CheckoutPending = "pending"
	CheckoutNone    = "none"
	CheckoutFailed  = "failed"
	CheckoutReady   = "ready"
)

// MarshalJSON writes `{ state }`, `{ state, message }`, or `{ state, checkout }`.
func (s ForgeCheckoutState) MarshalJSON() ([]byte, error) {
	switch s.State {
	case CheckoutFailed:
		return json.Marshal(struct {
			State   string `json:"state"`
			Message string `json:"message"`
		}{s.State, s.Message})
	case CheckoutReady:
		return json.Marshal(struct {
			State    string        `json:"state"`
			Checkout ForgeCheckout `json:"checkout"`
		}{s.State, s.Checkout})
	default:
		return json.Marshal(struct {
			State string `json:"state"`
		}{s.State})
	}
}

// UnmarshalJSON reads the three shapes.
func (s *ForgeCheckoutState) UnmarshalJSON(data []byte) error {
	var raw struct {
		State    string        `json:"state"`
		Message  string        `json:"message"`
		Checkout ForgeCheckout `json:"checkout"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*s = ForgeCheckoutState{State: raw.State, Message: raw.Message, Checkout: raw.Checkout}
	return nil
}

// ForgeSessionWorktree is the worktree a Session created and works in.
type ForgeSessionWorktree struct {
	Path           string  `json:"path"`
	Branch         string  `json:"branch"`
	From           *string `json:"from"`
	BaseCommit     string  `json:"baseCommit"`
	RepositoryRoot string  `json:"repositoryRoot"`
}

// WorktreeRecord is the `plugin:client-ui-forge/worktree` Session record.
type WorktreeRecord struct {
	Action string
	// From is the start revision, while Action is `request`.
	From *string
	// Name is the requested branch name, while Action is `request`; absent for a generated one.
	Name *string
	// Worktree is the created worktree, while Action is `created`.
	Worktree ForgeSessionWorktree
}

// Worktree record actions.
const (
	WorktreeRequest   = "request"
	WorktreeCancel    = "cancel"
	WorktreeCreated   = "created"
	WorktreeRestoring = "restoring"
	WorktreeRestored  = "restored"
)

// MarshalJSON writes DSH's record shape.
func (r WorktreeRecord) MarshalJSON() ([]byte, error) {
	switch r.Action {
	case WorktreeRequest:
		return json.Marshal(struct {
			Action string  `json:"action"`
			From   *string `json:"from"`
			Name   *string `json:"name,omitempty"`
		}{r.Action, r.From, r.Name})
	case WorktreeCreated:
		return json.Marshal(struct {
			Action   string               `json:"action"`
			Worktree ForgeSessionWorktree `json:"worktree"`
		}{r.Action, r.Worktree})
	default:
		return json.Marshal(struct {
			Action string `json:"action"`
		}{r.Action})
	}
}

// UnmarshalJSON reads DSH's record shape.
func (r *WorktreeRecord) UnmarshalJSON(data []byte) error {
	var raw struct {
		Action   string               `json:"action"`
		From     *string              `json:"from"`
		Name     *string              `json:"name"`
		Worktree ForgeSessionWorktree `json:"worktree"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*r = WorktreeRecord{Action: raw.Action, From: raw.From, Name: raw.Name, Worktree: raw.Worktree}
	return nil
}

// ForgeWorktreeRequest is a requested worktree of a Session.
type ForgeWorktreeRequest struct {
	From *string `json:"from"`
	Name *string `json:"name"`
}

// ForgeWorktreeState is the `forgeWorktree` Session projection.
type ForgeWorktreeState struct {
	Request   *ForgeWorktreeRequest `json:"request"`
	Created   *ForgeSessionWorktree `json:"created"`
	Locked    bool                  `json:"locked"`
	Stepped   bool                  `json:"stepped"`
	Cwd       *string               `json:"cwd"`
	Restoring bool                  `json:"restoring"`
}

// ForgeWorktreeBlocker is why a worktree cannot be made.
type ForgeWorktreeBlocker = string

// Worktree blockers.
const (
	WorktreeBlockerNotGit              ForgeWorktreeBlocker = "not-git"
	WorktreeBlockerOutsideWritableRoot ForgeWorktreeBlocker = "outside-writable-root"
	WorktreeBlockerReadOnly            ForgeWorktreeBlocker = "read-only"
)

// ForgeWorktreeCreation is the attempt in progress.
type ForgeWorktreeCreation struct {
	Phase  string  `json:"phase"`
	Branch string  `json:"branch"`
	From   *string `json:"from"`
	Fetch  bool    `json:"fetch"`
	Held   bool    `json:"held"`
}

// ForgeWorktreeRestoration is the restoration in progress.
type ForgeWorktreeRestoration struct {
	Phase string `json:"phase"`
}

// ForgeWorktreeFailure is the attempt that failed or was stopped.
type ForgeWorktreeFailure struct {
	Branch  *string `json:"branch"`
	From    *string `json:"from"`
	Fetch   bool    `json:"fetch"`
	Phase   string  `json:"phase"`
	Message string  `json:"message"`
	Exists  bool    `json:"exists"`
}

// ForgeWorktreeWaiting is what a waiting message waits for.
type ForgeWorktreeWaiting = string

// Worktree waiting reasons.
const (
	WorktreeWaitingCreation    ForgeWorktreeWaiting = "creation"
	WorktreeWaitingRestoration ForgeWorktreeWaiting = "restoration"
)

// ForgeMissingWorktree is the worktree a Session worked in that is gone.
type ForgeMissingWorktree struct {
	// BranchExists says whether the branch exists, nil while unknown.
	BranchExists *bool `json:"branchExists"`
}

// ForgePanelWorktree is the worktree part of the panel state.
type ForgePanelWorktree struct {
	Editable    bool                      `json:"editable"`
	Blocker     *ForgeWorktreeBlocker     `json:"blocker"`
	NamePrefix  string                    `json:"namePrefix"`
	Request     *ForgeWorktreeRequest     `json:"request"`
	Created     *ForgeSessionWorktree     `json:"created"`
	Creation    *ForgeWorktreeCreation    `json:"creation"`
	Failure     *ForgeWorktreeFailure     `json:"failure"`
	Missing     *ForgeMissingWorktree     `json:"missing"`
	Restoration *ForgeWorktreeRestoration `json:"restoration"`
	Waiting     *ForgeWorktreeWaiting     `json:"waiting"`
}

// ForgeChangeRequestListState is one bound change request's list state.
type ForgeChangeRequestListState struct {
	Number         int                      `json:"number"`
	URL            string                   `json:"url"`
	Title          string                   `json:"title"`
	State          forge.ChangeRequestState `json:"state"`
	Draft          bool                     `json:"draft"`
	ChecksRollup   forge.ChecksRollup       `json:"checksRollup"`
	ReviewDecision forge.ReviewDecision     `json:"reviewDecision"`
	Mergeability   forge.Mergeability       `json:"mergeability"`
}

// ForgeChangeRequestStatesFrame is `{ type: 'baseline'|'changed', states }`.
type ForgeChangeRequestStatesFrame struct {
	Type   string                        `json:"type"`
	States []ForgeChangeRequestListState `json:"states"`
}

// ForgeReviewList is one list read of the review page.
type ForgeReviewList struct {
	Items     *[]forge.ChangeRequestSummary `json:"items"`
	Total     int                           `json:"total"`
	FetchedAt *int64                        `json:"fetchedAt"`
	Failure   *forge.ForgeFailure           `json:"failure"`
}

// ForgeReviewRepository names one repository to list in.
type ForgeReviewRepository struct {
	Host  string `json:"host"`
	Owner string `json:"owner"`
	Name  string `json:"name"`
}

// ForgeReviewHost is one host's lists.
type ForgeReviewHost struct {
	Forge  string                                      `json:"forge"`
	Host   string                                      `json:"host"`
	Viewer *string                                     `json:"viewer"`
	SignIn *string                                     `json:"signIn"`
	Lists  map[forge.ForgeViewerFilter]ForgeReviewList `json:"lists"`
}

// ForgeReviewFrame is one complete frame of the review page lists.
type ForgeReviewFrame struct {
	Hosts   []ForgeReviewHost `json:"hosts"`
	Reading bool              `json:"reading"`
}

// ForgeReviewCountFrame is the count of open review requests.
type ForgeReviewCountFrame struct {
	ReviewRequested *int `json:"reviewRequested"`
}

// ForgeReviewChangeRequest is the review page's full view of one change request.
type ForgeReviewChangeRequest struct {
	URL            string                       `json:"url"`
	Ref            forge.ChangeRequestRef       `json:"ref"`
	Forge          *forge.ForgeDescription      `json:"forge"`
	Update         *forge.ChangeRequestUpdate   `json:"update"`
	Snapshot       *forge.ChangeRequestSnapshot `json:"snapshot"`
	ReviewRevision int                          `json:"reviewRevision"`
}

// ForgePanelChangeRequest is one bound change request the panel shows.
type ForgePanelChangeRequest struct {
	forgesession.SessionChangeRequest
	Forge          *forge.ForgeDescription      `json:"forge"`
	Snapshot       *forge.ChangeRequestSnapshot `json:"snapshot"`
	ReviewRevision int                          `json:"reviewRevision"`
}

// ForgePanelState is the state the panel streams for a Session.
type ForgePanelState struct {
	Directory      string                    `json:"directory"`
	Checkout       ForgeCheckoutState        `json:"checkout"`
	Repository     *forge.ForgeRepository    `json:"repository"`
	Readiness      *forge.ForgeReadiness     `json:"readiness"`
	ChangeRequests []ForgePanelChangeRequest `json:"changeRequests"`
	Worktree       ForgePanelWorktree        `json:"worktree"`
	Local          *ForgeLocalChanges        `json:"local"`
}

// ForgeBaseBranch is one branch a worktree or the `branch` scope can use.
type ForgeBaseBranch struct {
	Ref      string  `json:"ref"`
	Name     string  `json:"name"`
	Worktree *string `json:"worktree,omitempty"`
}

// ForgeRemoteDefault is a remote's default branch.
type ForgeRemoteDefault struct {
	ForgeBaseBranch
	Remote string `json:"remote"`
}

// ForgeRemoteBranches are one remote's other remote-tracking branches.
type ForgeRemoteBranches struct {
	Name       string            `json:"name"`
	Repository *string           `json:"repository"`
	Branches   []ForgeBaseBranch `json:"branches"`
}

// ForgeWorktreeBases is the branch list of the worktree dialog.
type ForgeWorktreeBases struct {
	Current  *ForgeBaseBranch      `json:"current"`
	Defaults []ForgeRemoteDefault  `json:"defaults"`
	Local    []ForgeBaseBranch     `json:"local"`
	Remotes  []ForgeRemoteBranches `json:"remotes"`
}

// ForgeAutomaticBase is the branch the `branch` scope compares with by default.
type ForgeAutomaticBase struct {
	Name     string `json:"name"`
	Worktree bool   `json:"worktree"`
}

// ForgeBaseBranches is the branch list of the `branch` scope.
type ForgeBaseBranches struct {
	Automatic *ForgeAutomaticBase `json:"automatic"`
	Remote    []ForgeBaseBranch   `json:"remote"`
	Local     []ForgeBaseBranch   `json:"local"`
}

// ForgeLocalScope is what a local read targets.
type ForgeLocalScope struct {
	Kind string
	// Head is the full ref of the branch read in place of the checked-out one.
	Head *string
	// Base is the base of the `branch` scope, nil for the automatic fork point.
	Base *string
	// Commits is the chosen run of commits of the `branch` scope, nil for all.
	Commits *ForgeCommitRange
}

// Local scope kinds.
const (
	ScopeBranch      = "branch"
	ScopeUncommitted = "uncommitted"
	ScopeUnstaged    = "unstaged"
	ScopeStaged      = "staged"
)

// MarshalJSON writes DSH's scope shape.
func (s ForgeLocalScope) MarshalJSON() ([]byte, error) {
	if s.Kind == ScopeBranch {
		return json.Marshal(struct {
			Kind    string            `json:"kind"`
			Head    *string           `json:"head,omitempty"`
			Base    *string           `json:"base"`
			Commits *ForgeCommitRange `json:"commits"`
		}{s.Kind, s.Head, s.Base, s.Commits})
	}
	return json.Marshal(struct {
		Kind string  `json:"kind"`
		Head *string `json:"head,omitempty"`
	}{s.Kind, s.Head})
}

// UnmarshalJSON reads DSH's scope shape.
func (s *ForgeLocalScope) UnmarshalJSON(data []byte) error {
	var raw struct {
		Kind    string            `json:"kind"`
		Head    *string           `json:"head"`
		Base    *string           `json:"base"`
		Commits *ForgeCommitRange `json:"commits"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*s = ForgeLocalScope{Kind: raw.Kind, Head: raw.Head, Base: raw.Base, Commits: raw.Commits}
	return nil
}

// ForgeDiffHunk is one hunk of a diff.
type ForgeDiffHunk struct {
	OldStart int      `json:"oldStart"`
	OldLines int      `json:"oldLines"`
	NewStart int      `json:"newStart"`
	NewLines int      `json:"newLines"`
	Lines    []string `json:"lines"`
}

// ForgeDiffStatus is how a file changed.
type ForgeDiffStatus = string

// Diff statuses.
const (
	DiffAdded    ForgeDiffStatus = "added"
	DiffDeleted  ForgeDiffStatus = "deleted"
	DiffModified ForgeDiffStatus = "modified"
	DiffRenamed  ForgeDiffStatus = "renamed"
)

// ForgeFileLayer is the role a file plays in the repository.
type ForgeFileLayer = string

// File layers.
const (
	LayerInterface      ForgeFileLayer = "interface"
	LayerImplementation ForgeFileLayer = "implementation"
	LayerTest           ForgeFileLayer = "test"
)

// ForgeDiffFile is one file of a diff.
type ForgeDiffFile struct {
	Path         string          `json:"path"`
	PreviousPath *string         `json:"previousPath"`
	Status       ForgeDiffStatus `json:"status"`
	Binary       bool            `json:"binary"`
	Oversized    bool            `json:"oversized"`
	Untracked    bool            `json:"untracked"`
	Submodule    bool            `json:"submodule"`
	Additions    int             `json:"additions"`
	Deletions    int             `json:"deletions"`
	Hunks        []ForgeDiffHunk `json:"hunks"`
	Layer        ForgeFileLayer  `json:"layer"`
	Digest       string          `json:"digest"`
}

// ForgeLocalDiff is the files of a local scope.
type ForgeLocalDiff struct {
	Base     *string         `json:"base"`
	Files    []ForgeDiffFile `json:"files"`
	Omitted  int             `json:"omitted"`
	Worktree *string         `json:"worktree,omitempty"`
}

// ForgeLocalWriteFile is one file a write names with the digest the user saw.
type ForgeLocalWriteFile struct {
	Path   string `json:"path"`
	Digest string `json:"digest"`
}

// ForgeLocalWrite is a write to the index or working tree.
type ForgeLocalWrite struct {
	Kind  string
	Files []ForgeLocalWriteFile
	Paths []string
	Tree  string
}

// Local write kinds.
const (
	WriteStage   = "stage"
	WriteUnstage = "unstage"
	WriteRestore = "restore"
	WriteReindex = "reindex"
)

// MarshalJSON writes DSH's write shape.
func (w ForgeLocalWrite) MarshalJSON() ([]byte, error) {
	switch w.Kind {
	case WriteStage, WriteRestore:
		return json.Marshal(struct {
			Kind  string                `json:"kind"`
			Files []ForgeLocalWriteFile `json:"files"`
		}{w.Kind, w.Files})
	case WriteReindex:
		return json.Marshal(struct {
			Kind  string   `json:"kind"`
			Tree  string   `json:"tree"`
			Paths []string `json:"paths"`
		}{w.Kind, w.Tree, w.Paths})
	default:
		return json.Marshal(struct {
			Kind  string   `json:"kind"`
			Paths []string `json:"paths"`
		}{w.Kind, w.Paths})
	}
}

// UnmarshalJSON reads DSH's write shape.
func (w *ForgeLocalWrite) UnmarshalJSON(data []byte) error {
	var raw struct {
		Kind  string                `json:"kind"`
		Files []ForgeLocalWriteFile `json:"files"`
		Paths []string              `json:"paths"`
		Tree  string                `json:"tree"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*w = ForgeLocalWrite{Kind: raw.Kind, Files: raw.Files, Paths: raw.Paths, Tree: raw.Tree}
	return nil
}

// ForgeLocalWriteResult is what a write left to undo it.
type ForgeLocalWriteResult struct {
	Undo *string `json:"undo"`
}

// ForgeChangeRequestDiff is the files of a change request, or of a run of it.
type ForgeChangeRequestDiff struct {
	HeadSha    string            `json:"headSha"`
	Files      []ForgeDiffFile   `json:"files"`
	LocalAhead *int              `json:"localAhead"`
	FileURLs   map[string]string `json:"fileUrls"`
}

// ForgeLensId is the identity a lens registers under.
type ForgeLensId = string

// ForgeLensFile is the part of a diff file a lens reads.
type ForgeLensFile struct {
	Path         string          `json:"path"`
	PreviousPath *string         `json:"previousPath"`
	Status       ForgeDiffStatus `json:"status"`
	Binary       bool            `json:"binary"`
	Layer        ForgeFileLayer  `json:"layer"`
	Hunks        []ForgeDiffHunk `json:"hunks"`
	Digest       string          `json:"digest"`
}

// ForgeLineRange is a range of one side of a diff.
type ForgeLineRange struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// ForgeLensRanges are the ranges a lens keeps on each side.
type ForgeLensRanges struct {
	Old []ForgeLineRange `json:"old"`
	New []ForgeLineRange `json:"new"`
}

// ForgeLensKeep is what a lens keeps of one file.
type ForgeLensKeep struct {
	Ranges *ForgeLensRanges `json:"ranges,omitempty"`
}

// ForgeLensResult is a lens's classification of a diff.
type ForgeLensResult struct {
	Files map[string]ForgeLensKeep `json:"files"`
}

// ForgeLensSource is what a lens classifies: a local scope or a change request.
type ForgeLensSource struct {
	Kind string
	// Scope is the local scope, while Kind is `local`.
	Scope *ForgeLocalScope
	// Ref is the change request, while Kind is `change`.
	Ref *forge.ChangeRequestRef
	// HeadSha is the head commit the diff ends at, while Kind is `change`.
	HeadSha string
	// Commits is the chosen run of commits, while Kind is `change`.
	Commits *ForgeCommitRange
}

// Lens source kinds.
const (
	LensSourceLocal  = "local"
	LensSourceChange = "change"
)

// MarshalJSON writes DSH's source shape.
func (s ForgeLensSource) MarshalJSON() ([]byte, error) {
	if s.Kind == LensSourceChange {
		return json.Marshal(struct {
			Kind    string                  `json:"kind"`
			Ref     *forge.ChangeRequestRef `json:"ref"`
			HeadSha string                  `json:"headSha"`
			Commits *ForgeCommitRange       `json:"commits"`
		}{s.Kind, s.Ref, s.HeadSha, s.Commits})
	}
	return json.Marshal(struct {
		Kind  string           `json:"kind"`
		Scope *ForgeLocalScope `json:"scope"`
	}{s.Kind, s.Scope})
}

// ForgeLensInput is what a lens classifies.
type ForgeLensInput struct {
	Source ForgeLensSource
	Files  []ForgeLensFile
	// Text reads one side of one file: the text, whether the side exists, and
	// the failure (a path outside the diff, or a read over budget).
	Text     func(side string, path string, signal context.Context) (string, bool, error)
	Progress func(done, total int)
}

// ForgeLens is the Host contract a lens extension registers.
type ForgeLens struct {
	ID      ForgeLensId
	Version string
	// Classify names the files and lines the lens keeps.
	Classify func(signal context.Context, input ForgeLensInput) (ForgeLensResult, error)
}

// ForgeLensRequestSource is the source of one lens request.
type ForgeLensRequestSource struct {
	Kind string
	// Scope is the local scope, while Kind is `local`.
	Scope *ForgeLocalScope
	// URL is the change request's web URL, while Kind is `change`.
	URL string
	// Commits is the chosen run of commits, while Kind is `change`.
	Commits *ForgeCommitRange
}

// UnmarshalJSON reads DSH's request source shape.
func (s *ForgeLensRequestSource) UnmarshalJSON(data []byte) error {
	var raw struct {
		Kind    string            `json:"kind"`
		Scope   *ForgeLocalScope  `json:"scope"`
		URL     string            `json:"url"`
		Commits *ForgeCommitRange `json:"commits"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*s = ForgeLensRequestSource{Kind: raw.Kind, Scope: raw.Scope, URL: raw.URL, Commits: raw.Commits}
	return nil
}

// ForgeLensRequest is one request of a lens.
type ForgeLensRequest struct {
	Source  ForgeLensRequestSource `json:"source"`
	Version string                 `json:"version"`
	Lens    string                 `json:"lens"`
}

// ForgeLensFrame is `progress` or `result`.
type ForgeLensFrame struct {
	Kind  string
	Done  int
	Total int
	Files map[string]ForgeLensKeep
}

// Lens frame kinds.
const (
	LensProgress = "progress"
	LensResult   = "result"
)

// MarshalJSON writes DSH's frame shape.
func (f ForgeLensFrame) MarshalJSON() ([]byte, error) {
	if f.Kind == LensProgress {
		return json.Marshal(struct {
			Kind  string `json:"kind"`
			Done  int    `json:"done"`
			Total int    `json:"total"`
		}{f.Kind, f.Done, f.Total})
	}
	return json.Marshal(struct {
		Kind  string                   `json:"kind"`
		Files map[string]ForgeLensKeep `json:"files"`
	}{f.Kind, f.Files})
}

// ForgeRegisteredLens is one registered lens.
type ForgeRegisteredLens struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}

// ForgeExtensionState is the lens list of the changes view.
type ForgeExtensionState struct {
	Lenses                []ForgeRegisteredLens `json:"lenses"`
	MaxAnnotationsPerFile int                   `json:"maxAnnotationsPerFile"`
}

// ForgeLocalCommits is the commits of the `branch` scope's list.
type ForgeLocalCommits struct {
	HeadSha   string              `json:"headSha"`
	Commits   []forge.ForgeCommit `json:"commits"`
	Truncated bool                `json:"truncated"`
}

// ForgeChangedFile is one changed file of the panel's summary.
type ForgeChangedFile struct {
	Path      string `json:"path"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Binary    bool   `json:"binary"`
}

// ForgeLocalChanges is the panel's summary of the local changes.
type ForgeLocalChanges struct {
	Base  string             `json:"base"`
	Files []ForgeChangedFile `json:"files"`
}

// Config is `ForgePanelController.Config`.
type Config struct {
	GitCommand            string   `json:"gitCommand"`
	GitTimeoutMs          float64  `json:"gitTimeoutMs"`
	GraceMs               float64  `json:"graceMs"`
	MaxOutputBytes        float64  `json:"maxOutputBytes"`
	ReadinessTimeoutMs    float64  `json:"readinessTimeoutMs"`
	MaxBranches           float64  `json:"maxBranches"`
	WorktreePrefix        string   `json:"worktreePrefix"`
	MaxDiffBytes          float64  `json:"maxDiffBytes"`
	MaxUntrackedFiles     float64  `json:"maxUntrackedFiles"`
	MaxCachedDiffBytes    float64  `json:"maxCachedDiffBytes"`
	MaxCommits            float64  `json:"maxCommits"`
	TestPaths             []string `json:"testPaths"`
	InterfacePaths        []string `json:"interfacePaths"`
	MaxCachedReviewBytes  float64  `json:"maxCachedReviewBytes"`
	ReviewRefreshMs       float64  `json:"reviewRefreshMs"`
	StatusMaxAgeMs        float64  `json:"statusMaxAgeMs"`
	LensTimeoutMs         float64  `json:"lensTimeoutMs"`
	MaxLensReadBytes      float64  `json:"maxLensReadBytes"`
	MaxCachedLensBytes    float64  `json:"maxCachedLensBytes"`
	MaxAnnotationsPerFile float64  `json:"maxAnnotationsPerFile"`
	ReviewListIntervalMs  float64  `json:"reviewListIntervalMs"`
	ReviewCountIntervalMs float64  `json:"reviewCountIntervalMs"`
	ReviewMaxBackoffMs    float64  `json:"reviewMaxBackoffMs"`
	ReviewPageSize        float64  `json:"reviewPageSize"`
}

// DefaultConfig is DSH's Config defaults.
var DefaultConfig = Config{
	GitCommand:            "git",
	GitTimeoutMs:          10_000,
	GraceMs:               1_000,
	MaxOutputBytes:        1_048_576,
	ReadinessTimeoutMs:    15_000,
	MaxBranches:           50,
	WorktreePrefix:        "dsh-",
	MaxDiffBytes:          8_388_608,
	MaxUntrackedFiles:     100,
	MaxCachedDiffBytes:    16_777_216,
	MaxCommits:            250,
	MaxCachedReviewBytes:  16_777_216,
	ReviewRefreshMs:       60_000,
	StatusMaxAgeMs:        10_000,
	LensTimeoutMs:         60_000,
	MaxLensReadBytes:      33_554_432,
	MaxCachedLensBytes:    4_194_304,
	MaxAnnotationsPerFile: 100,
	ReviewListIntervalMs:  120_000,
	ReviewCountIntervalMs: 300_000,
	ReviewMaxBackoffMs:    1_800_000,
	ReviewPageSize:        50,
}
