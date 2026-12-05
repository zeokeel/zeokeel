// Port of DSH packages/experimental/forge/src/types.ts.
//
// Provider-neutral vocabulary for code hosts, their change requests, and the
// provider contract. Closed TypeScript unions become Go structs with a Kind
// discriminator; `T | ForgeFailure` reads become Result[T] (or an explicit
// failure pointer) and `?:` members become pointers.

package forge

import "context"

// ForgeRepository is one repository on a code host, identified the way its
// provider addresses it.
type ForgeRepository struct {
	// Forge is the provider family that serves the repository, such as `github`.
	Forge string `json:"forge"`
	// Host is the lowercase host name, such as `github.com`.
	Host string `json:"host"`
	// Owner is the owner or namespace path as the host spells it.
	Owner string `json:"owner"`
	// Name is the repository name as the host spells it.
	Name string `json:"name"`
}

// ChangeRequestRef is one change request (pull request or merge request) in a
// repository.
type ChangeRequestRef struct {
	// Repository holds the change request.
	Repository ForgeRepository `json:"repository"`
	// Number is the host-assigned change request number.
	Number int `json:"number"`
}

// ChangeRequestKey is the canonical identity of a change request across
// providers, built by ChangeRequestKeyOf.
type ChangeRequestKey string

// ChangeRequestState is the lifecycle state of a change request.
type ChangeRequestState string

// Lifecycle states.
const (
	StateOpen   ChangeRequestState = "open"
	StateClosed ChangeRequestState = "closed"
	StateMerged ChangeRequestState = "merged"
)

// CheckState is the normalized outcome of one status check.
type CheckState string

// Check states.
const (
	CheckPending   CheckState = "pending"
	CheckSuccess   CheckState = "success"
	CheckFailure   CheckState = "failure"
	CheckNeutral   CheckState = "neutral"
	CheckSkipped   CheckState = "skipped"
	CheckCancelled CheckState = "cancelled"
)

// ForgeCheckID is the opaque host identity of a status check that a rerun
// names.
type ForgeCheckID string

// ChangeRequestCheck is one status check reported for the head commit of a
// change request.
type ChangeRequestCheck struct {
	Name string `json:"name"`
	// State is the normalized check outcome.
	State CheckState `json:"state"`
	// URL is the check's web page, nil when the host reports none.
	URL *string `json:"url"`
	// Workflow produced the check, nil when the host reports none.
	Workflow *string `json:"workflow"`
	// StartedAt is the ISO 8601 start time, nil before it starts and when the
	// host reports none.
	StartedAt *string `json:"startedAt"`
	// CompletedAt is the ISO 8601 completion time, nil while it runs.
	CompletedAt *string `json:"completedAt"`
	// Rerun is the identity a rerun of this check names, nil when the provider
	// cannot rerun it.
	Rerun *ForgeCheckID `json:"rerun"`
}

// ChecksRollup is the combined outcome of all checks on the head commit.
type ChecksRollup string

// Check rollups.
const (
	RollupNone    ChecksRollup = "none"
	RollupPending ChecksRollup = "pending"
	RollupSuccess ChecksRollup = "success"
	RollupFailure ChecksRollup = "failure"
)

// Mergeability says whether the change request can merge without conflicts.
type Mergeability string

// Mergeability values.
const (
	Mergeable   Mergeability = "mergeable"
	Conflicting Mergeability = "conflicting"
	Unknown     Mergeability = "unknown"
)

// ReviewDecision is the aggregate review outcome required by merge rules.
type ReviewDecision string

// Review decisions.
const (
	DecisionApproved         ReviewDecision = "approved"
	DecisionChangesRequested ReviewDecision = "changes-requested"
	DecisionReviewRequired   ReviewDecision = "review-required"
	DecisionNone             ReviewDecision = "none"
)

// MergeMethod is how a merge brings the commits into the base branch.
type MergeMethod string

// Merge methods.
const (
	MergeMethodMerge  MergeMethod = "merge"
	MergeMethodSquash MergeMethod = "squash"
	MergeMethodRebase MergeMethod = "rebase"
)

// BranchUpdateMethod is how an update brings the base's commits into the head.
type BranchUpdateMethod string

// Branch update methods.
const (
	BranchUpdateMerge  BranchUpdateMethod = "merge"
	BranchUpdateRebase BranchUpdateMethod = "rebase"
)

// ReviewVerdict is the outcome of a reviewer's latest submitted review.
type ReviewVerdict string

// Review verdicts.
const (
	VerdictApproved         ReviewVerdict = "approved"
	VerdictChangesRequested ReviewVerdict = "changes-requested"
	VerdictCommented        ReviewVerdict = "commented"
	VerdictDismissed        ReviewVerdict = "dismissed"
)

// ReviewerKind is whether a reviewer is a person, an app, or a team.
type ReviewerKind string

// Reviewer kinds.
const (
	ReviewerUser ReviewerKind = "user"
	ReviewerBot  ReviewerKind = "bot"
	ReviewerTeam ReviewerKind = "team"
)

// ChangeRequestReviewer is an account or team asked to review, or an account
// that reviewed.
type ChangeRequestReviewer struct {
	Kind ReviewerKind `json:"kind"`
	// Login is the login, or `organization/slug` for a team.
	Login string `json:"login"`
	// AvatarURL is nil when the host reports none.
	AvatarURL *string `json:"avatarUrl"`
	// Requested says whether a review from the reviewer is requested now.
	Requested bool `json:"requested"`
	// CodeOwner says whether the host requested it because the reviewer owns
	// changed paths.
	CodeOwner bool `json:"codeOwner"`
	// Verdict is the reviewer's latest submitted review outcome, nil before
	// the first.
	Verdict *ReviewVerdict `json:"verdict"`
	// ReviewedSha is the commit the latest review was on, nil before the first.
	ReviewedSha *string `json:"reviewedSha"`
}

// ChangeRequestIssue is one issue linked to a change request.
type ChangeRequestIssue struct {
	Repository ForgeRepository `json:"repository"`
	Number     int             `json:"number"`
	Title      string          `json:"title"`
	// State is `open` or `closed`.
	State string `json:"state"`
	URL   string `json:"url"`
}

// ChangeRequestSnapshot is the status of one change request at the time its
// provider read it.
type ChangeRequestSnapshot struct {
	Ref   ChangeRequestRef `json:"ref"`
	URL   string           `json:"url"`
	Title string           `json:"title"`
	// State is the lifecycle state.
	State ChangeRequestState `json:"state"`
	// Draft says whether the author marked the change request as a draft.
	Draft bool `json:"draft"`
	// Author is the author login, nil when the host hides it.
	Author *string `json:"author"`
	// HeadBranch carries the proposed commits.
	HeadBranch string `json:"headBranch"`
	// HeadSha is the commit object name at the head.
	HeadSha string `json:"headSha"`
	// BaseBranch is the branch the change request merges into.
	BaseBranch string `json:"baseBranch"`
	// BaseSha is the base commit the host recorded with HeadSha, nil when the
	// provider does not report it.
	BaseSha *string `json:"baseSha,omitempty"`
	// Additions are the lines the change request adds.
	Additions int `json:"additions"`
	// Deletions are the lines the change request deletes.
	Deletions int `json:"deletions"`
	// Mergeability is `unknown` while the host computes it.
	Mergeability Mergeability `json:"mergeability"`
	// MergeReady says whether the host would merge the change request now for
	// the signed-in user.
	MergeReady bool `json:"mergeReady"`
	// MergeMethods the repository accepts, the user's usual one first.
	MergeMethods []MergeMethod `json:"mergeMethods"`
	// AutoMerge is the host's automatic merge state, nil when the provider
	// sets none.
	AutoMerge *ChangeRequestAutoMerge `json:"autoMerge,omitempty"`
	// BranchUpdates are the ways the base's new commits can enter the head now.
	BranchUpdates []BranchUpdateMethod `json:"branchUpdates"`
	// ReviewDecision is the aggregate review outcome.
	ReviewDecision ReviewDecision `json:"reviewDecision"`
	// Reviewers are the requested reviewers in host order, then other
	// accounts that reviewed; the author is never listed.
	Reviewers []ChangeRequestReviewer `json:"reviewers"`
	// ReviewersTruncated says whether more reviewers exist than read.
	ReviewersTruncated bool `json:"reviewersTruncated"`
	// CanRequestReviews says whether the signed-in user may request reviews.
	CanRequestReviews bool `json:"canRequestReviews"`
	// Checks are the head commit's checks in host order.
	Checks []ChangeRequestCheck `json:"checks"`
	// ChecksRollup is the combined check outcome.
	ChecksRollup ChecksRollup `json:"checksRollup"`
	// ChecksTruncated says whether more checks exist than read.
	ChecksTruncated bool `json:"checksTruncated"`
	// CanRerunChecks says whether the user may rerun the failed checks.
	CanRerunChecks bool `json:"canRerunChecks"`
	// UnresolvedThreads counts the counted review threads that are unresolved.
	UnresolvedThreads int `json:"unresolvedThreads"`
	// ThreadsTruncated says whether more threads exist than counted.
	ThreadsTruncated bool `json:"threadsTruncated"`
	// ClosingIssues are the linked issues in host order.
	ClosingIssues []ChangeRequestIssue `json:"closingIssues"`
	// ClosingIssuesTruncated says whether more linked issues exist.
	ClosingIssuesTruncated bool `json:"closingIssuesTruncated"`
	// UpdatedAt is the ISO 8601 time of the host's last update.
	UpdatedAt string `json:"updatedAt"`
	// ClosedAt is the ISO 8601 time it was merged or closed, nil while open.
	ClosedAt *string `json:"closedAt"`
}

// ChangeRequestBrief is the part of a snapshot that names a change request and
// its state in a list (DSH `Pick<ChangeRequestSnapshot, ...>`).
type ChangeRequestBrief struct {
	Ref            ChangeRequestRef   `json:"ref"`
	URL            string             `json:"url"`
	Title          string             `json:"title"`
	State          ChangeRequestState `json:"state"`
	Draft          bool               `json:"draft"`
	Mergeability   Mergeability       `json:"mergeability"`
	ReviewDecision ReviewDecision     `json:"reviewDecision"`
	ChecksRollup   ChecksRollup       `json:"checksRollup"`
}

// Brief returns the brief a snapshot holds.
func (s ChangeRequestSnapshot) Brief() ChangeRequestBrief {
	return ChangeRequestBrief{
		Ref: s.Ref, URL: s.URL, Title: s.Title, State: s.State, Draft: s.Draft,
		Mergeability: s.Mergeability, ReviewDecision: s.ReviewDecision, ChecksRollup: s.ChecksRollup,
	}
}

// FailureCode is why a provider could not read a change request.
type FailureCode string

// Read failure codes.
const (
	FailureNotFound        FailureCode = "not-found"
	FailureUnauthenticated FailureCode = "unauthenticated"
	FailureTooLarge        FailureCode = "too-large"
	FailureStale           FailureCode = "stale"
	FailureRateLimited     FailureCode = "rate-limited"
	FailureUnsupported     FailureCode = "unsupported"
	FailureUnavailable     FailureCode = "unavailable"
)

// ForgeFailure is why a provider could not read a change request.
type ForgeFailure struct {
	Code    FailureCode `json:"code"`
	Message string      `json:"message"`
}

// Error renders the failure as an error.
func (f ForgeFailure) Error() string { return f.Message }

// Result is one provider read: a value, or the failure the provider reports
// (DSH `T | ForgeFailure`).
type Result[T any] struct {
	Value   T
	Failure *ForgeFailure
}

// Read builds a successful result.
func Read[T any](value T) Result[T] { return Result[T]{Value: value} }

// Failed builds a failed result.
func Failed[T any](failure ForgeFailure) Result[T] { return Result[T]{Failure: &failure} }

// OK reports whether the read succeeded.
func (r Result[T]) OK() bool { return r.Failure == nil }

// ChangeRequestUpdate is the latest polling result delivered to snapshot
// watchers of one change request.
type ChangeRequestUpdate struct {
	Key       ChangeRequestKey       `json:"key"`
	FetchedAt int64                  `json:"fetchedAt"`
	Snapshot  *ChangeRequestSnapshot `json:"snapshot,omitempty"`
	Failure   *ForgeFailure          `json:"failure,omitempty"`
}

// ChangeRequestBriefUpdate is the latest brief delivered to brief watchers.
type ChangeRequestBriefUpdate struct {
	Key       ChangeRequestKey    `json:"key"`
	FetchedAt int64               `json:"fetchedAt"`
	Brief     *ChangeRequestBrief `json:"brief,omitempty"`
	Failure   *ForgeFailure       `json:"failure,omitempty"`
}

// ChangeRequestAutoMerge is how a change request stands with its host's
// automatic merge.
type ChangeRequestAutoMerge struct {
	Enabled bool `json:"enabled"`
	// Method is how the commits enter the base branch then, nil otherwise.
	Method *MergeMethod `json:"method"`
	// EnabledBy is the login that turned it on, nil otherwise.
	EnabledBy *string `json:"enabledBy"`
	// CanEnable says whether the user can turn it on now.
	CanEnable bool `json:"canEnable"`
	// CanDisable says whether the user can turn it off now.
	CanDisable bool `json:"canDisable"`
}

// AutoMergeRequest turns automatic merge on for the head commit the user saw,
// or off.
type AutoMergeRequest struct {
	Enabled bool `json:"enabled"`
	// Method is one of the snapshot's MergeMethods; used while Enabled.
	Method MergeMethod `json:"method,omitempty"`
	// HeadSha is the commit the user saw; used while Enabled.
	HeadSha string `json:"headSha,omitempty"`
}

// MergeRequest is a merge the user confirmed for the head commit they saw.
type MergeRequest struct {
	Method  MergeMethod `json:"method"`
	HeadSha string      `json:"headSha"`
}

// BranchUpdateRequest is a branch update confirmed for the head commit seen.
type BranchUpdateRequest struct {
	Method  BranchUpdateMethod `json:"method"`
	HeadSha string             `json:"headSha"`
}

// ForgeRerunRequest reruns the failed checks of a head commit.
type ForgeRerunRequest struct {
	HeadSha string `json:"headSha"`
}

// ForgeReviewersRequest asks reviews from more reviewers.
type ForgeReviewersRequest struct {
	Reviewers []ReviewerSelector `json:"reviewers"`
}

// ReviewerSelector names one reviewer by kind and login.
type ReviewerSelector struct {
	Kind  ReviewerKind `json:"kind"`
	Login string       `json:"login"`
}

// ForgeReviewerCandidate is an account a review can be requested from.
type ForgeReviewerCandidate struct {
	Login     string  `json:"login"`
	Name      *string `json:"name"`
	AvatarURL *string `json:"avatarUrl"`
	Suggested bool    `json:"suggested"`
}

// ForgeLineComment is one inline comment addressed to a side of a diff.
type ForgeLineComment struct {
	Path      string `json:"path"`
	Side      string `json:"side"`
	StartLine int    `json:"startLine"`
	EndLine   int    `json:"endLine"`
	Body      string `json:"body"`
}

// ForgeReviewRequest publishes one comment or one completed review.
type ForgeReviewRequest struct {
	// HeadSha is the commit the user reviewed.
	HeadSha string `json:"headSha"`
	// Kind is `comment` or `review`.
	Kind string `json:"kind"`
	// Comment is the published comment, while Kind is `comment`.
	Comment *ForgeLineComment `json:"comment,omitempty"`
	// Event is the decision, while Kind is `review`.
	Event ForgeReviewEvent `json:"event,omitempty"`
	// Body is the review's own text, while Kind is `review`.
	Body string `json:"body,omitempty"`
	// Comments are the review's inline comments, while Kind is `review`.
	Comments []ForgeLineComment `json:"comments,omitempty"`
}

// Review request kinds.
const (
	ReviewRequestComment = "comment"
	ReviewRequestReview  = "review"
)

// ForgeThreadID is the opaque host identity of one review thread.
type ForgeThreadID string

// ForgeCommentID is the opaque host identity of one review comment.
type ForgeCommentID string

// ForgeReviewID is the opaque host identity of one review.
type ForgeReviewID string

// ForgeAnchor is consecutive lines on one side of a diff whose new side is one
// commit.
type ForgeAnchor struct {
	// Commit is the full object name of the commit the diff's new side shows.
	Commit    string `json:"commit"`
	StartLine int    `json:"startLine"`
	EndLine   int    `json:"endLine"`
}

// ForgeCommentAuthor is the account that wrote a review comment.
type ForgeCommentAuthor struct {
	Login     string  `json:"login"`
	AvatarURL *string `json:"avatarUrl"`
	Bot       bool    `json:"bot"`
}

// ForgeReviewComment is one comment of a review thread.
type ForgeReviewComment struct {
	ID ForgeCommentID `json:"id"`
	// Author is nil when the account no longer exists.
	Author *ForgeCommentAuthor `json:"author"`
	// Body is Markdown source as the author wrote it.
	Body      string `json:"body"`
	CreatedAt string `json:"createdAt"`
	// Pending says whether the comment belongs to the user's unsubmitted review.
	Pending bool `json:"pending"`
	// URL is nil when the host reports none.
	URL *string `json:"url"`
	// ViewerCanEdit says whether the user can replace the text.
	ViewerCanEdit bool `json:"viewerCanEdit"`
	// ViewerCanDelete says whether the user can delete the comment.
	ViewerCanDelete bool `json:"viewerCanDelete"`
}

// ForgeReviewThread is one review thread on a file of a change request.
type ForgeReviewThread struct {
	ID ForgeThreadID `json:"id"`
	// Path is the repository-relative path the thread is on.
	Path string `json:"path"`
	// Side is the old (`L`) or new (`R`) side of the diff.
	Side string `json:"side"`
	// Subject is `line` or `file`.
	Subject string `json:"subject"`
	// Current is the lines in the diff that ends at the head, nil for an
	// outdated or file thread.
	Current *ForgeAnchor `json:"current"`
	// Original is the lines in the diff that ended at a commit whose file
	// holds the thread's lines as written, nil for a file thread.
	Original *ForgeAnchor `json:"original"`
	// DiffHunk is the hunk the host recorded when the thread was written.
	DiffHunk *string `json:"diffHunk"`
	Resolved bool    `json:"resolved"`
	// ViewerCanReply says whether the user can reply through WriteReview.
	ViewerCanReply bool `json:"viewerCanReply"`
	// ViewerCanResolve says whether the user can resolve or unresolve.
	ViewerCanResolve bool `json:"viewerCanResolve"`
	// Comments are oldest first; the first starts the thread.
	Comments []ForgeReviewComment `json:"comments"`
}

// ForgePendingReview is the user's review that is not submitted yet.
type ForgePendingReview struct {
	ID       ForgeReviewID `json:"id"`
	Comments int           `json:"comments"`
}

// ForgeReviewData is the review threads of a change request at one head.
type ForgeReviewData struct {
	HeadSha string `json:"headSha"`
	// Viewer is the login the provider read as, nil when the host names none.
	Viewer  *string             `json:"viewer"`
	Threads []ForgeReviewThread `json:"threads"`
	// Truncated says whether the change request has more threads.
	Truncated     bool                `json:"truncated"`
	PendingReview *ForgePendingReview `json:"pendingReview"`
	// ViewerCanReview says whether the user can comment and submit.
	ViewerCanReview bool `json:"viewerCanReview"`
	// ReviewEvents are the decisions the host lets the user record.
	ReviewEvents []ForgeReviewEvent `json:"reviewEvents"`
}

// ForgeReviewEvent is the decision a submitted review records.
type ForgeReviewEvent string

// Review events.
const (
	ReviewEventComment        ForgeReviewEvent = "comment"
	ReviewEventApprove        ForgeReviewEvent = "approve"
	ReviewEventRequestChanges ForgeReviewEvent = "request-changes"
)

// ForgeReviewWrite is one write to the review threads and the pending review.
type ForgeReviewWrite struct {
	// HeadSha is the commit the user saw.
	HeadSha string `json:"headSha"`
	// Kind is `reply`, `resolve`, `edit-comment`, `delete-comment`,
	// `add-pending`, `submit-pending`, or `discard-pending`.
	Kind   string        `json:"kind"`
	Thread ForgeThreadID `json:"thread,omitempty"`
	Body   string        `json:"body,omitempty"`
	// Pending asks a reply to join the pending review.
	Pending  bool           `json:"pending,omitempty"`
	Resolved bool           `json:"resolved,omitempty"`
	Comment  ForgeCommentID `json:"comment,omitempty"`
	// Line is the lines an `add-pending` comment addresses.
	Line   *ForgeLineComment `json:"line,omitempty"`
	Review ForgeReviewID     `json:"review,omitempty"`
	Event  ForgeReviewEvent  `json:"event,omitempty"`
	// Summary is the `submit-pending` review body.
	Summary string `json:"summary,omitempty"`
}

// Review write kinds.
const (
	ReviewWriteReply          = "reply"
	ReviewWriteResolve        = "resolve"
	ReviewWriteEditComment    = "edit-comment"
	ReviewWriteDeleteComment  = "delete-comment"
	ReviewWriteAddPending     = "add-pending"
	ReviewWriteSubmitPending  = "submit-pending"
	ReviewWriteDiscardPending = "discard-pending"
)

// ForgeReviewWriteResult is the result of a review write.
type ForgeReviewWriteResult struct {
	OK bool `json:"ok"`
	// Code is the failure code when OK is false.
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// ForgeReviewChange is one review change the host accepted, announced with
// `forge/review-changed`.
type ForgeReviewChange struct {
	// Kind is `write`, `submit`, or `viewed`.
	Kind string `json:"kind"`
	// Write is the write kind, while Kind is `write`.
	Write string `json:"write,omitempty"`
	// Path is the file, while Kind is `viewed`.
	Path string `json:"path,omitempty"`
	// Viewed is the mark, while Kind is `viewed`.
	Viewed  bool   `json:"viewed,omitempty"`
	HeadSha string `json:"headSha"`
}

// ForgeReviewResult is the result of a review submission.
type ForgeReviewResult struct {
	OK bool `json:"ok"`
	// URL is the publication URL when OK.
	URL string `json:"url,omitempty"`
	// Code is the failure code when OK is false.
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// ActionFailureCode is why a provider could not change a change request.
type ActionFailureCode string

// Action failure codes.
const (
	ActionUnauthenticated ActionFailureCode = "unauthenticated"
	ActionStale           ActionFailureCode = "stale"
	ActionFailed          ActionFailureCode = "failed"
	ActionUnknown         ActionFailureCode = "unknown"
)

// ForgeActionFailure is why a provider could not change a change request, or
// could not confirm that it did.
type ForgeActionFailure struct {
	Code    ActionFailureCode `json:"code"`
	Message string            `json:"message"`
}

// Error renders the failure as an error.
func (f ForgeActionFailure) Error() string { return f.Message }

// ForgeCommit is one commit of a change request.
type ForgeCommit struct {
	Sha string `json:"sha"`
	// Parent is the first parent's full object name, nil for a root commit.
	Parent *string `json:"parent"`
	Title  string  `json:"title"`
	// Author is nil when the host reports none.
	Author     *string `json:"author"`
	AuthoredAt string  `json:"authoredAt"`
}

// ForgeCommitList is the commits of a change request at one head.
type ForgeCommitList struct {
	HeadSha string `json:"headSha"`
	// Commits are oldest first, ending with the head unless Truncated.
	Commits []ForgeCommit `json:"commits"`
	// Truncated says whether more commits exist; the listed ones are oldest.
	Truncated bool `json:"truncated"`
}

// ForgeViewedState is the user's review progress on one changed file.
type ForgeViewedState string

// Viewed states.
const (
	ViewedViewed    ForgeViewedState = "viewed"
	ViewedUnviewed  ForgeViewedState = "unviewed"
	ViewedDismissed ForgeViewedState = "dismissed"
)

// ForgeViewedFiles are the user's viewed marks on the files at one head.
type ForgeViewedFiles struct {
	HeadSha string `json:"headSha"`
	// Files maps each changed file's repository-relative path to its state.
	Files     map[string]ForgeViewedState `json:"files"`
	Truncated bool                        `json:"truncated"`
}

// ForgeViewedRequest sets or clears a viewed mark on one file.
type ForgeViewedRequest struct {
	Path    string `json:"path"`
	Viewed  bool   `json:"viewed"`
	HeadSha string `json:"headSha"`
}

// ForgeViewerFilter is one list of open change requests involving the user.
type ForgeViewerFilter string

// Viewer filters.
const (
	ViewerReviewRequested ForgeViewerFilter = "review-requested"
	ViewerAuthored        ForgeViewerFilter = "authored"
	ViewerInvolved        ForgeViewerFilter = "involved"
)

// ForgeViewerCapability is the hosts a provider lists change requests on, and
// the lists it offers there. Filters keep declaration order (DSH keeps a Set).
type ForgeViewerCapability struct {
	Hosts    []string            `json:"hosts"`
	Filters  []ForgeViewerFilter `json:"filters"`
	MaxItems int                 `json:"maxItems"`
}

// Has reports whether the capability offers one list.
func (c ForgeViewerCapability) Has(filter ForgeViewerFilter) bool {
	for _, offered := range c.Filters {
		if offered == filter {
			return true
		}
	}
	return false
}

// ForgeViewerSource is a registered provider's viewer lists, with its forge.
type ForgeViewerSource struct {
	Forge string `json:"forge"`
	ForgeViewerCapability
}

// ForgeViewerQuery is one read of a viewer list on one host.
type ForgeViewerQuery struct {
	Host string `json:"host"`
	// Filter is the list to read.
	Filter ForgeViewerFilter `json:"filter"`
	// Repository limits the read to one repository, nil for every one.
	Repository *RepositoryName `json:"repository"`
	// Limit bounds the returned change requests.
	Limit int `json:"limit"`
}

// RepositoryName is a repository without its forge or host.
type RepositoryName struct {
	Owner string `json:"owner"`
	Name  string `json:"name"`
}

// ChangeRequestViewerReview is the user's latest submitted review.
type ChangeRequestViewerReview struct {
	Verdict ReviewVerdict `json:"verdict"`
	// ReviewedSha is nil when the host reports none.
	ReviewedSha *string `json:"reviewedSha"`
}

// ChangeRequestSummary is the status of one change request as a viewer list
// reports it.
type ChangeRequestSummary struct {
	Ref   ChangeRequestRef `json:"ref"`
	URL   string           `json:"url"`
	Title string           `json:"title"`
	Draft bool             `json:"draft"`
	// Author is nil when the host hides the account.
	Author         *ForgeCommentAuthor `json:"author"`
	HeadSha        string              `json:"headSha"`
	ChecksRollup   ChecksRollup        `json:"checksRollup"`
	ReviewDecision ReviewDecision      `json:"reviewDecision"`
	// ViewerReview is the user's latest submitted review, nil before the first.
	ViewerReview *ChangeRequestViewerReview `json:"viewerReview"`
	// ViewerRequest is the review request that asks the user, nil when none
	// does.
	ViewerRequest *ViewerRequest `json:"viewerRequest"`
	UpdatedAt     string         `json:"updatedAt"`
}

// ViewerRequest names the team a review request asks, nil for the user.
type ViewerRequest struct {
	Team *string `json:"team"`
}

// ForgeViewerList is one page of a viewer list, most recently updated first.
type ForgeViewerList struct {
	Viewer string                 `json:"viewer"`
	Items  []ChangeRequestSummary `json:"items"`
	Total  int                    `json:"total"`
}

// ChangeRequestDescription is the description of a change request as its
// author wrote it.
type ChangeRequestDescription struct {
	// Body is Markdown source; empty without a description.
	Body            string               `json:"body"`
	Labels          []ChangeRequestLabel `json:"labels"`
	LabelsTruncated bool                 `json:"labelsTruncated"`
	Images          map[string]string    `json:"images"`
	// ImagesExpireAt is the ISO 8601 time the images stop loading, nil when
	// there are none or the host names no time.
	ImagesExpireAt *string `json:"imagesExpireAt"`
	CreatedAt      string  `json:"createdAt"`
}

// ChangeRequestLabel is one label of a change request.
type ChangeRequestLabel struct {
	Name string `json:"name"`
	// Color is six hexadecimal digits without `#`, nil when none.
	Color *string `json:"color"`
}

// ActivityItemKind is the kind of one activity entry.
type ActivityItemKind string

// Activity entry kinds.
const (
	ActivityComment           ActivityItemKind = "comment"
	ActivityReview            ActivityItemKind = "review"
	ActivityCommit            ActivityItemKind = "commit"
	ActivityMerged            ActivityItemKind = "merged"
	ActivityClosed            ActivityItemKind = "closed"
	ActivityReopened          ActivityItemKind = "reopened"
	ActivityReadyForReview    ActivityItemKind = "ready-for-review"
	ActivityConvertedToDraft  ActivityItemKind = "converted-to-draft"
	ActivityForcePushed       ActivityItemKind = "force-pushed"
	ActivityAutoMergeEnabled  ActivityItemKind = "auto-merge-enabled"
	ActivityAutoMergeDisabled ActivityItemKind = "auto-merge-disabled"
	ActivityReviewRequested   ActivityItemKind = "review-requested"
	ActivityRenamed           ActivityItemKind = "renamed"
	ActivityOther             ActivityItemKind = "other"
)

// ChangeRequestActivityItem is one entry of a change request's activity. The
// flat struct carries the fields of every variant, selected by Kind.
type ChangeRequestActivityItem struct {
	At string `json:"at"`
	// Actor is nil when the host names none or the account no longer exists.
	Actor *ForgeCommentAuthor `json:"actor"`
	Kind  ActivityItemKind    `json:"kind"`
	// Body is the comment or review text (Markdown source).
	Body string `json:"body,omitempty"`
	// URL is the entry's web page, nil when none.
	URL *string `json:"url,omitempty"`
	// Verdict, Comments belong to a review.
	Verdict  ReviewVerdict `json:"verdict,omitempty"`
	Comments int           `json:"comments,omitempty"`
	// Sha is a commit's object name, abbreviated when the host records only
	// an abbreviation.
	Sha   string `json:"sha,omitempty"`
	Title string `json:"title,omitempty"`
	// Reviewer names the account or team a review was requested from.
	Reviewer *string `json:"reviewer,omitempty"`
	// From and To name a rename.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	// Text is a record with no kind of its own.
	Text string `json:"text,omitempty"`
}

// ChangeRequestActivity is the activity of a change request.
type ChangeRequestActivity struct {
	// Items are oldest first, at most the provider's limit.
	Items     []ChangeRequestActivityItem `json:"items"`
	Truncated bool                        `json:"truncated"`
	// ViewerCanComment says whether the user can add a comment.
	ViewerCanComment bool `json:"viewerCanComment"`
}

// ReadinessState is whether a provider can reach one host.
type ReadinessState string

// Readiness states.
const (
	ReadinessReady           ReadinessState = "ready"
	ReadinessUnauthenticated ReadinessState = "unauthenticated"
	ReadinessUnavailable     ReadinessState = "unavailable"
)

// ForgeReadiness is whether a provider can reach one host with the current
// credentials.
type ForgeReadiness struct {
	State ReadinessState `json:"state"`
	// Message is human-readable detail, nil when ready.
	Message *string `json:"message"`
	// SignIn is the shell command that signs in, while unauthenticated.
	SignIn *SignInCommand `json:"signIn"`
}

// SignInCommand is the shell command a user runs to sign in.
type SignInCommand struct {
	Command string `json:"command"`
}

// ChangeRequestNoun is what the hosts of a forge family call a change request.
type ChangeRequestNoun string

// Change request nouns.
const (
	NounPullRequest  ChangeRequestNoun = "pull-request"
	NounMergeRequest ChangeRequestNoun = "merge-request"
)

// ForgeDescription is how readers name a forge family and its change requests.
type ForgeDescription struct {
	Forge             string            `json:"forge"`
	Label             string            `json:"label"`
	ChangeRequestNoun ChangeRequestNoun `json:"changeRequestNoun"`
}

// Config is `ForgeService.Config`: poll cadence and fetch deadline for watched
// change requests, in milliseconds.
type Config struct {
	// ActiveIntervalMs is the poll interval while checks run, and for one poll
	// after a status first reports an unknown mergeability.
	ActiveIntervalMs float64 `json:"activeIntervalMs"`
	// IdleIntervalMs is the poll interval for a closed request or an open
	// request whose checks have settled.
	IdleIntervalMs float64 `json:"idleIntervalMs"`
	// MaxBackoffMs is the largest delay after consecutive failures.
	MaxBackoffMs float64 `json:"maxBackoffMs"`
	// FetchTimeoutMs is the deadline for one provider fetch.
	FetchTimeoutMs float64 `json:"fetchTimeoutMs"`
}

// ChangeRequestListener receives every polling result of one snapshot watch.
type ChangeRequestListener func(update ChangeRequestUpdate)

// ChangeRequestBriefListener receives every polling result of one brief watch.
type ChangeRequestBriefListener func(update ChangeRequestBriefUpdate)

// ChangeRequestWatchOptions says when a watcher needs a status newer than the
// latest one.
type ChangeRequestWatchOptions struct {
	// MaxAgeMs is the age past which the latest status is too old.
	MaxAgeMs *int64
}

// ChangeRequestKnownState is the state a brief watcher last saw for a change
// request it starts to watch.
type ChangeRequestKnownState struct {
	State        ChangeRequestState `json:"state"`
	Mergeability Mergeability       `json:"mergeability"`
	ChecksRollup ChecksRollup       `json:"checksRollup"`
	FetchedAt    int64              `json:"fetchedAt"`
}

// Provider is the required part of the DSH `ForgeProvider` contract: one
// provider serves one forge family on the hosts it lists. Implementors add the
// optional capability interfaces below; a family registers one provider.
//
// Methods that take a signal must stop work when it aborts and return
// context.Cause(signal) as the error. A read that the host answers with a
// failure returns Result.Failure instead of an error; an error means the
// provider itself failed (which the registry reports as `unavailable`).
type Provider interface {
	// Forge is the family name stored in every repository this provider
	// returns.
	Forge() string
	// Hosts are the lowercase host names this provider serves.
	Hosts() []string
	// Label is the product name readers know these hosts by.
	Label() string
	// ChangeRequestNoun is what these hosts call a change request.
	ChangeRequestNoun() ChangeRequestNoun
	// MapRemote maps a Git remote URL to its repository, reporting false when
	// this provider does not serve it.
	MapRemote(url string) (ForgeRepository, bool)
	// ChangeRequestFromURL maps a change request web URL to its reference,
	// reporting false when this provider does not serve it.
	ChangeRequestFromURL(url string) (ChangeRequestRef, bool)
	// ChangeRequestURL builds the canonical web URL of a change request.
	ChangeRequestURL(ref ChangeRequestRef) string
	// Fetch reads the status of several change requests, returning one result
	// per requested key.
	Fetch(signal context.Context, refs []ChangeRequestRef) (map[ChangeRequestKey]Result[ChangeRequestSnapshot], error)
	// FindByHead finds open change requests whose head is `branch`.
	FindByHead(signal context.Context, repository ForgeRepository, branch string) ([]ChangeRequestRef, error)
	// Readiness reports whether the provider can reach `host` with current
	// credentials.
	Readiness(signal context.Context, host string) (ForgeReadiness, error)
	// MarkReady marks a draft change request ready for review.
	MarkReady(signal context.Context, ref ChangeRequestRef) (*ForgeActionFailure, error)
	// Merge merges a change request while its head is still
	// `request.HeadSha`.
	Merge(signal context.Context, ref ChangeRequestRef, request MergeRequest) (*ForgeActionFailure, error)
	// Diff reads the changes at `headSha` as one unified patch with `a/` and
	// `b/` path prefixes. `base`, when given, is the snapshot's BaseSha.
	Diff(signal context.Context, ref ChangeRequestRef, headSha string, base *string) Result[string]
	// FileText reads the text of `path` at `commit`.
	FileText(signal context.Context, ref ChangeRequestRef, commit, path string) Result[string]
	// FileURL builds the web page of `path` at `commit`.
	FileURL(ref ChangeRequestRef, commit, path string) string
}

// BriefFetcher is `fetchBriefs`: one call reads the briefs of several change
// requests. Omitting it reads briefs as snapshots through Provider.Fetch.
type BriefFetcher interface {
	FetchBriefs(signal context.Context, refs []ChangeRequestRef) (map[ChangeRequestKey]Result[ChangeRequestBrief], error)
}

// ChecksFetcher is `fetchChecks`: complete check details on demand.
type ChecksFetcher interface {
	FetchChecks(signal context.Context, ref ChangeRequestRef) Result[ChangeRequestSnapshot]
}

// SnapshotBatcher declares `snapshotBatchSize`: how many change requests one
// Fetch call reads (used together with BriefBatcher when both are present).
type SnapshotBatcher interface {
	SnapshotBatchSize() (int, bool)
}

// BriefBatcher declares `briefBatchSize`.
type BriefBatcher interface {
	BriefBatchSize() (int, bool)
}

// ViewerLister is `viewer` + `listForViewer` + `countForViewer`, declared and
// implemented together.
type ViewerLister interface {
	// ViewerCapability is the hosts and lists the provider reads.
	ViewerCapability() ForgeViewerCapability
	// ListForViewer reads one viewer list.
	ListForViewer(signal context.Context, query ForgeViewerQuery) Result[ForgeViewerList]
	// CountForViewer counts the change requests of every list on one host.
	CountForViewer(signal context.Context, host string) Result[map[ForgeViewerFilter]int]
}

// DescriptionReader is `readDescription`.
type DescriptionReader interface {
	ReadDescription(signal context.Context, ref ChangeRequestRef) Result[ChangeRequestDescription]
}

// ActivityReader is `readActivity`.
type ActivityReader interface {
	ReadActivity(signal context.Context, ref ChangeRequestRef) Result[ChangeRequestActivity]
}

// Commenter is `addComment`.
type Commenter interface {
	AddComment(signal context.Context, ref ChangeRequestRef, body string) (*ForgeActionFailure, error)
}

// ReviewSubmitter is `submitReview`.
type ReviewSubmitter interface {
	SubmitReview(signal context.Context, ref ChangeRequestRef, request ForgeReviewRequest) ForgeReviewResult
}

// ReviewReader is `readReview`.
type ReviewReader interface {
	ReadReview(signal context.Context, ref ChangeRequestRef, headSha string) Result[ForgeReviewData]
}

// ReviewWriter is `writeReview`.
type ReviewWriter interface {
	WriteReview(signal context.Context, ref ChangeRequestRef, write ForgeReviewWrite) ForgeReviewWriteResult
}

// CommitsReader is `commits` + `compare`, implemented together.
type CommitsReader interface {
	Commits(signal context.Context, ref ChangeRequestRef) Result[ForgeCommitList]
	Compare(signal context.Context, ref ChangeRequestRef, base, head string) Result[string]
}

// MergeBaseReader is `mergeBase`.
type MergeBaseReader interface {
	MergeBase(signal context.Context, ref ChangeRequestRef, base, head string) Result[string]
}

// ViewedFilesService is `viewedFiles` + `setViewed`, implemented together.
type ViewedFilesService interface {
	ViewedFiles(signal context.Context, ref ChangeRequestRef, headSha string) Result[ForgeViewedFiles]
	SetViewed(signal context.Context, ref ChangeRequestRef, request ForgeViewedRequest) (*ForgeActionFailure, error)
}

// ChecksRerunner is `rerunChecks`.
type ChecksRerunner interface {
	RerunChecks(signal context.Context, ref ChangeRequestRef, request ForgeRerunRequest) (*ForgeActionFailure, error)
}

// ReviewRequester is `requestReviews` + `reviewerCandidates`, implemented
// together.
type ReviewRequester interface {
	RequestReviews(signal context.Context, ref ChangeRequestRef, request ForgeReviewersRequest) (*ForgeActionFailure, error)
	ReviewerCandidates(signal context.Context, ref ChangeRequestRef, query string) Result[[]ForgeReviewerCandidate]
}

// BranchUpdater is `updateBranch`.
type BranchUpdater interface {
	UpdateBranch(signal context.Context, ref ChangeRequestRef, request BranchUpdateRequest) (*ForgeActionFailure, error)
}

// AutoMerger is `setAutoMerge`.
type AutoMerger interface {
	SetAutoMerge(signal context.Context, ref ChangeRequestRef, request AutoMergeRequest) (*ForgeActionFailure, error)
}

// RegistrationHandle is what Register returns: the disposer, plus the
// replacement of the registered provider by another provider of the same
// family.
type RegistrationHandle struct {
	// Unregister unregisters the provider and waits for its calls.
	Unregister func()
	// Replace installs another provider of the same forge family in one
	// synchronous step.
	Replace func(provider Provider) error
}
