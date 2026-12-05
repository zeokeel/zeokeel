// The Remote surface of DSH packages/experimental/client-ui-forge/src/index.ts
// (same file, split for readability): every `@Remote` method of
// ForgePanelController and the reads and writes they share.

package clientuiforge

import (
	"context"
	"errors"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
	worktree "github.com/zeokeel/zeokeel/packages/experimental/worktree"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// localTarget is what a local read targets.
type localTarget struct {
	inspection *Inspection
	created    *ForgeSessionWorktree
	tip        string
	worktree   *string
	against    *SessionHead
}

// Session lookup argument used by every Session-scoped method.
type sessionArgs struct {
	Session *session.Session `remote:"session,lookup"`
}

type sessionURLArgs struct {
	Session *session.Session `remote:"session,lookup"`
	URL     string           `remote:"url"`
}

type sessionURLHeadArgs struct {
	Session *session.Session `remote:"session,lookup"`
	URL     string           `remote:"url"`
	HeadSha string           `remote:"headSha"`
}

type sessionURLHeadFreshArgs struct {
	Session *session.Session `remote:"session,lookup"`
	URL     string           `remote:"url"`
	HeadSha string           `remote:"headSha"`
	Fresh   bool             `remote:"fresh"`
}

type sessionCommitRangeArgs struct {
	Session *session.Session  `remote:"session,lookup"`
	URL     string            `remote:"url"`
	Commits *ForgeCommitRange `remote:"commits"`
}

type sessionTextArgs struct {
	Session *session.Session `remote:"session,lookup"`
	URL     string           `remote:"url"`
	Commit  string           `remote:"commit"`
	Path    string           `remote:"path"`
}

type sessionReviewWriteArgs struct {
	Session *session.Session       `remote:"session,lookup"`
	URL     string                 `remote:"url"`
	Write   forge.ForgeReviewWrite `remote:"write"`
}

type sessionReviewRequestArgs struct {
	Session *session.Session         `remote:"session,lookup"`
	URL     string                   `remote:"url"`
	Request forge.ForgeReviewRequest `remote:"request"`
}

type sessionMergeArgs struct {
	Session *session.Session  `remote:"session,lookup"`
	URL     string            `remote:"url"`
	Method  forge.MergeMethod `remote:"method"`
	HeadSha string            `remote:"headSha"`
}

type sessionBranchUpdateArgs struct {
	Session *session.Session         `remote:"session,lookup"`
	URL     string                   `remote:"url"`
	Method  forge.BranchUpdateMethod `remote:"method"`
	HeadSha string                   `remote:"headSha"`
}

type sessionAutoMergeArgs struct {
	Session *session.Session       `remote:"session,lookup"`
	URL     string                 `remote:"url"`
	Request forge.AutoMergeRequest `remote:"request"`
}

type sessionRerunArgs struct {
	Session *session.Session        `remote:"session,lookup"`
	URL     string                  `remote:"url"`
	Request forge.ForgeRerunRequest `remote:"request"`
}

type sessionReviewersArgs struct {
	Session   *session.Session         `remote:"session,lookup"`
	URL       string                   `remote:"url"`
	Reviewers []forge.ReviewerSelector `remote:"reviewers"`
}

type sessionViewedArgs struct {
	Session *session.Session         `remote:"session,lookup"`
	URL     string                   `remote:"url"`
	Request forge.ForgeViewedRequest `remote:"request"`
}

type sessionCandidateArgs struct {
	Session *session.Session `remote:"session,lookup"`
	URL     string           `remote:"url"`
	Query   string           `remote:"query"`
}

type sessionQueryArgs struct {
	Session *session.Session `remote:"session,lookup"`
	Query   string           `remote:"query"`
}

type sessionHeadQueryArgs struct {
	Session *session.Session `remote:"session,lookup"`
	Head    *string          `remote:"head"`
	Query   string           `remote:"query"`
}

type sessionLocalCommitsArgs struct {
	Session *session.Session `remote:"session,lookup"`
	Head    *string          `remote:"head"`
	Base    *string          `remote:"base"`
}

type sessionLocalDiffArgs struct {
	Session *session.Session `remote:"session,lookup"`
	Scope   ForgeLocalScope  `remote:"scope"`
}

type sessionLocalTextArgs struct {
	Session *session.Session `remote:"session,lookup"`
	Scope   ForgeLocalScope  `remote:"scope"`
	Path    string           `remote:"path"`
}

type sessionLocalWriteArgs struct {
	Session *session.Session `remote:"session,lookup"`
	Write   ForgeLocalWrite  `remote:"write"`
}

type sessionWorktreeArgs struct {
	Session *session.Session `remote:"session,lookup"`
	From    *string          `remote:"from"`
	Name    *string          `remote:"name"`
}

type sessionRetryArgs struct {
	Session *session.Session `remote:"session,lookup"`
	Fetch   bool             `remote:"fetch"`
}

type sessionLensArgs struct {
	Session *session.Session `remote:"session,lookup"`
	Request ForgeLensRequest `remote:"request"`
}

type sessionIDArgs struct {
	SessionID string `remote:"sessionId"`
}

type reviewURLArgs struct {
	URL string `remote:"url"`
}

type reviewURLBodyArgs struct {
	URL  string `remote:"url"`
	Body string `remote:"body"`
}

type reviewURLHeadArgs struct {
	URL     string `remote:"url"`
	HeadSha string `remote:"headSha"`
}

type reviewURLHeadFreshArgs struct {
	URL     string `remote:"url"`
	HeadSha string `remote:"headSha"`
	Fresh   bool   `remote:"fresh"`
}

type reviewCommitRangeArgs struct {
	URL     string            `remote:"url"`
	Commits *ForgeCommitRange `remote:"commits"`
}

type reviewWriteArgs struct {
	URL   string                 `remote:"url"`
	Write forge.ForgeReviewWrite `remote:"write"`
}

type reviewRequestArgs struct {
	URL     string                   `remote:"url"`
	Request forge.ForgeReviewRequest `remote:"request"`
}

type reviewMergeArgs struct {
	URL     string            `remote:"url"`
	Method  forge.MergeMethod `remote:"method"`
	HeadSha string            `remote:"headSha"`
}

type reviewBranchUpdateArgs struct {
	URL     string                   `remote:"url"`
	Method  forge.BranchUpdateMethod `remote:"method"`
	HeadSha string                   `remote:"headSha"`
}

type reviewAutoMergeArgs struct {
	URL     string                 `remote:"url"`
	Request forge.AutoMergeRequest `remote:"request"`
}

type reviewRerunArgs struct {
	URL     string                  `remote:"url"`
	Request forge.ForgeRerunRequest `remote:"request"`
}

type reviewTextArgs struct {
	URL    string `remote:"url"`
	Commit string `remote:"commit"`
	Path   string `remote:"path"`
}

type reviewViewerArgs struct {
	URL       string                   `remote:"url"`
	Reviewers []forge.ReviewerSelector `remote:"reviewers"`
}

type reviewViewedArgs struct {
	URL     string                   `remote:"url"`
	Request forge.ForgeViewedRequest `remote:"request"`
}

type reviewCandidateArgs struct {
	URL   string `remote:"url"`
	Query string `remote:"query"`
}

type reviewListsArgs struct {
	Repository *ForgeReviewRepository `remote:"repository"`
}

type reviewStageArgs struct {
	SessionID string  `remote:"sessionId"`
	URL       *string `remote:"url"`
}

type worktreeCleanupArgs struct {
	SessionID string `remote:"sessionId"`
	Revision  *int   `remote:"revision"`
}

type hostReadinessArgs struct {
	Forge string `remote:"forge"`
	Host  string `remote:"host"`
}

// registerRemotes registers every `@Remote` method of the controller.
func (c *ForgePanelController) registerRemotes(ctx cordis.Context) error {
	_, err := gateway.Register(ctx, forgeMethods...)
	return err
}

// Follow streams the panel state of a Session.
func (c *ForgePanelController) Follow(signal context.Context, target *session.Session, yield func(ForgePanelState) error) error {
	panel, err := c.PanelOf(target)
	if err != nil {
		return err
	}
	return panel.Follow(signal, yield)
}

// ChangeRequestStates streams the last known states of bound change requests.
func (c *ForgePanelController) ChangeRequestStates(signal context.Context, yield func(ForgeChangeRequestStatesFrame) error) error {
	hub, err := c.changeRequestStatesHub()
	if err != nil {
		return err
	}
	return hub.Stream(signal, func(session.SessionID) bool { return true }, yield)
}

// HostReadiness reports whether a provider reaches one of its hosts.
func (c *ForgePanelController) HostReadiness(signal context.Context, forgeName, host string) (forge.ForgeReadiness, error) {
	if err := abortedSignal(signal); err != nil {
		return forge.ForgeReadiness{}, err
	}
	deadline, err := timeout.NewDeadline(signal, c.config.ReadinessTimeoutMs, "FORGE_PANEL_READINESS_TIMEOUT")
	if err != nil {
		return forge.ForgeReadiness{}, err
	}
	defer deadline.Dispose()
	readiness, err := c.forgeService().Readiness(deadline.Signal, forgeName, strings.ToLower(host))
	if err != nil {
		if abortErr := abortedSignal(signal); abortErr != nil {
			return forge.ForgeReadiness{}, abortErr
		}
		message := messageOf(err)
		return forge.ForgeReadiness{State: forge.ReadinessUnavailable, Message: &message}, nil
	}
	return readiness, nil
}

// ReviewChangeRequest streams one change request the review page shows in full.
func (c *ForgePanelController) ReviewChangeRequest(signal context.Context, url string, yield func(ForgeReviewChangeRequest) error) error {
	if err := abortedSignal(signal); err != nil {
		return err
	}
	target, err := c.served(url)
	if err != nil {
		return err
	}
	key := forge.ChangeRequestKeyOf(target.ref)
	reader := newFrameReader[ForgeReviewChangeRequest]()
	update := target.update
	var snapshot *forge.ChangeRequestSnapshot
	if update != nil {
		snapshot = update.Snapshot
	}
	emit := func() {
		var description *forge.ForgeDescription
		if described, ok := c.forgeService().Describe(target.ref.Repository.Forge); ok {
			description = &described
		}
		c.mu.Lock()
		revision := c.reviewRevisions[key]
		c.mu.Unlock()
		reader.push(ForgeReviewChangeRequest{
			URL: url, Ref: target.ref, Forge: description, Update: update, Snapshot: snapshot, ReviewRevision: revision,
		})
	}
	follower := &reviewFollower{key: key, emit: emit}
	c.mu.Lock()
	c.reviewFollowers[follower] = true
	c.mu.Unlock()
	stop, err := c.forgeService().Watch(c.ctx, target.ref, func(next forge.ChangeRequestUpdate) {
		update = &next
		if next.Snapshot != nil {
			snapshot = next.Snapshot
		}
		emit()
	}, &forge.ChangeRequestWatchOptions{MaxAgeMs: int64Ptr(int64(c.config.StatusMaxAgeMs))})
	if err != nil {
		closeFrame(c, follower)
		return err
	}
	emit()
	defer func() {
		if stop != nil {
			stop.Dispose()
		}
		closeFrame(c, follower)
		reader.end()
	}()
	for {
		select {
		case <-signal.Done():
			return context.Cause(signal)
		case <-reader.wake:
			frame, ended := reader.take()
			if frame != nil {
				if err := yield(*frame); err != nil {
					return err
				}
				continue
			}
			if ended {
				return nil
			}
		}
	}
}

func closeFrame(c *ForgePanelController, follower *reviewFollower) {
	c.mu.Lock()
	delete(c.reviewFollowers, follower)
	c.mu.Unlock()
}

// ReviewDescription reads the description and labels of a change request.
func (c *ForgePanelController) ReviewDescription(signal context.Context, url string) (forge.ChangeRequestDescription, error) {
	if err := abortedSignal(signal); err != nil {
		return forge.ChangeRequestDescription{}, err
	}
	target, err := c.served(url)
	if err != nil {
		return forge.ChangeRequestDescription{}, err
	}
	result, err := c.forgeService().ReadDescription(signal, target.ref)
	if err != nil {
		return forge.ChangeRequestDescription{}, err
	}
	if result.Failure != nil {
		return forge.ChangeRequestDescription{}, remoteError("forgePanel/description-failed", result.Failure.Message)
	}
	return result.Value, nil
}

// ReviewActivity reads the activity of a change request.
func (c *ForgePanelController) ReviewActivity(signal context.Context, url string) (*forge.ChangeRequestActivity, error) {
	if err := abortedSignal(signal); err != nil {
		return nil, err
	}
	target, err := c.served(url)
	if err != nil {
		return nil, err
	}
	result, err := c.forgeService().ReadActivity(signal, target.ref)
	if err != nil {
		return nil, err
	}
	if result.Failure == nil {
		activity := result.Value
		return &activity, nil
	}
	if result.Failure.Code == forge.FailureUnsupported {
		return nil, nil
	}
	return nil, remoteError("forgePanel/activity-failed", result.Failure.Message)
}

// ReviewComment adds a comment to a change request's conversation.
func (c *ForgePanelController) ReviewComment(signal context.Context, url, body string) error {
	if err := abortedSignal(signal); err != nil {
		return err
	}
	target, err := c.served(url)
	if err != nil {
		return err
	}
	if strings.TrimSpace(body) == "" {
		return remoteError("forgePanel/action-failed", "The comment is empty")
	}
	failure, err := c.forgeService().AddComment(signal, target.ref, body)
	if err != nil {
		return err
	}
	if failure != nil {
		return actionError(failure)
	}
	return nil
}

// commitsOf lists the commits of a change request; nil when the provider does
// not read commits.
func (c *ForgePanelController) commitsOf(ref forge.ChangeRequestRef, signal context.Context) (*forge.ForgeCommitList, error) {
	list, failure, err := c.forgeService().Commits(signal, ref)
	if err != nil {
		return nil, err
	}
	if failure != nil {
		return nil, readError(*failure)
	}
	return list, nil
}

// readChecks reads every check of a change request.
func (c *ForgePanelController) readChecks(ref forge.ChangeRequestRef, headSha string, signal context.Context, recheck func()) (forge.ChangeRequestSnapshot, error) {
	result, err := c.forgeService().FetchChecks(signal, ref)
	if err != nil {
		return forge.ChangeRequestSnapshot{}, err
	}
	recheck()
	if result.Failure != nil {
		return forge.ChangeRequestSnapshot{}, remoteError("forgePanel/checks-failed", result.Failure.Message)
	}
	if result.Value.HeadSha != headSha {
		return forge.ChangeRequestSnapshot{}, remoteError("forgePanel/stale-head", "The change request head changed; refresh its status")
	}
	return result.Value, nil
}

// readDiff reads the files of a change request, or of chosen commits.
func (c *ForgePanelController) readDiff(
	target changeRequestTarget, commits *ForgeCommitRange, signal context.Context,
	ahead func(headBranch, headSha string) (int, bool, error),
) (ForgeChangeRequestDiff, error) {
	if target.update == nil || target.update.Snapshot == nil {
		return ForgeChangeRequestDiff{}, remoteError("forgePanel/diff-failed", "The change request status has not been read yet")
	}
	service := c.forgeService()
	if commits != nil {
		files, _, err := c.commitFiles(target.ref, *commits, signal)
		if err != nil {
			return ForgeChangeRequestDiff{}, err
		}
		urls := map[string]string{}
		for _, file := range files {
			if url, urlErr := service.FileURL(target.ref, commits.To, file.Path); urlErr == nil {
				urls[file.Path] = url
			}
		}
		return ForgeChangeRequestDiff{HeadSha: commits.To, Files: files, FileURLs: urls}, nil
	}
	snapshot := target.update.Snapshot
	files, err := c.headFiles(target.ref, *snapshot, signal)
	if err != nil {
		return ForgeChangeRequestDiff{}, err
	}
	var localAhead *int
	if count, counted, aheadErr := ahead(snapshot.HeadBranch, snapshot.HeadSha); aheadErr == nil && counted {
		localAhead = &count
	}
	if err := abortedSignal(signal); err != nil {
		return ForgeChangeRequestDiff{}, err
	}
	urls := map[string]string{}
	for _, file := range files {
		if url, urlErr := service.FileURL(target.ref, snapshot.HeadSha, file.Path); urlErr == nil {
			urls[file.Path] = url
		}
	}
	return ForgeChangeRequestDiff{HeadSha: snapshot.HeadSha, Files: files, LocalAhead: localAhead, FileURLs: urls}, nil
}

// headFiles reads the files of a change request at its status's head.
func (c *ForgePanelController) headFiles(ref forge.ChangeRequestRef, snapshot forge.ChangeRequestSnapshot, signal context.Context) ([]ForgeDiffFile, error) {
	key := forge.ChangeRequestKeyOf(ref)
	version := jsQuote(snapshot.HeadSha) + "," + jsQuote(snapshot.BaseBranch)
	if read, ok := c.patches.Get(key, version); ok {
		files, err := ParseDiff(read.Patch)
		if err != nil {
			return nil, err
		}
		return c.layers.Classify(files, read.Attributes), nil
	}
	read, err := c.patchAt(ref, snapshot.HeadSha, func(operation context.Context) (string, *forge.ForgeFailure, error) {
		result, err := c.forgeService().Diff(operation, ref, snapshot.HeadSha)
		return result.Value, result.Failure, err
	}, signal)
	if err != nil {
		return nil, err
	}
	c.patches.Set(key, version, read)
	files, err := ParseDiff(read.Patch)
	if err != nil {
		return nil, err
	}
	return c.layers.Classify(files, read.Attributes), nil
}

// commitFiles reads the files of consecutive commits of a change request.
func (c *ForgePanelController) commitFiles(ref forge.ChangeRequestRef, commits ForgeCommitRange, signal context.Context) ([]ForgeDiffFile, string, error) {
	list, failure, err := c.forgeService().Commits(signal, ref)
	if err != nil {
		return nil, "", err
	}
	if failure != nil {
		return nil, "", readError(*failure)
	}
	if list == nil {
		return nil, "", remoteError("forgePanel/diff-failed", "The code host provider does not read commits")
	}
	start := RangeStart(list.Commits, commits)
	if start.Kind == RangeStartMissing {
		return nil, "", remoteError("forgePanel/commits-missing", "The chosen commits are no longer in the change request")
	}
	if start.Kind == RangeStartNotLinear {
		return nil, "", remoteError("forgePanel/commits-not-linear", "The chosen commits are not one run of first parents")
	}
	if start.Commit.Parent == nil {
		return nil, "", remoteError("forgePanel/diff-failed", "The first chosen commit has no parent to compare with")
	}
	read, err := c.patchAt(ref, commits.To, func(operation context.Context) (string, *forge.ForgeFailure, error) {
		result, err := c.forgeService().Compare(operation, ref, *start.Commit.Parent, commits.To)
		return result.Value, result.Failure, err
	}, signal)
	if err != nil {
		return nil, "", err
	}
	files, err := ParseDiff(read.Patch)
	if err != nil {
		return nil, "", err
	}
	return c.layers.Classify(files, read.Attributes), *start.Commit.Parent, nil
}

// patchAt reads a patch that ends at commit together with the root
// `.gitattributes` at that commit.
func (c *ForgePanelController) patchAt(
	ref forge.ChangeRequestRef, commit string,
	readPatch func(context.Context) (string, *forge.ForgeFailure, error), signal context.Context,
) (CachedPatch, error) {
	type read struct {
		patch string
		err   error
	}
	patchDone := make(chan read, 1)
	go func() {
		patch, failure, err := readPatch(signal)
		if err != nil {
			patchDone <- read{err: err}
			return
		}
		if failure != nil {
			patchDone <- read{err: readError(*failure)}
			return
		}
		patchDone <- read{patch: patch}
	}()
	attributes, attributesErr := c.attributesAt(ref, commit, signal)
	result := <-patchDone
	if result.err != nil {
		return CachedPatch{}, result.err
	}
	if attributesErr != nil {
		return CachedPatch{}, attributesErr
	}
	return CachedPatch{Patch: result.patch, Attributes: attributes}, nil
}

// attributesAt reads the root `.gitattributes` at a commit.
func (c *ForgePanelController) attributesAt(ref forge.ChangeRequestRef, commit string, signal context.Context) (string, error) {
	attributes, err := c.forgeService().FileText(signal, ref, commit, ATTRIBUTES_PATH)
	if err != nil {
		return "", err
	}
	if attributes.Failure == nil {
		return attributes.Value, nil
	}
	if attributes.Failure.Code == forge.FailureNotFound {
		return "", nil
	}
	return "", readError(*attributes.Failure)
}

// readViewed reads the viewed marks at a head commit.
func (c *ForgePanelController) readViewed(ref forge.ChangeRequestRef, headSha string, fresh bool, signal context.Context) (*forge.ForgeViewedFiles, error) {
	key := forge.ChangeRequestKeyOf(ref)
	readAt := nowMillis()
	if !fresh {
		if kept, ok := c.viewed.Get(key, headSha, readAt); ok {
			return &kept, nil
		}
	}
	token := c.viewed.Token()
	result, failure, err := c.forgeService().ViewedFiles(signal, ref, headSha)
	if err != nil {
		return nil, err
	}
	if failure != nil {
		if failure.Code == forge.FailureStale {
			return nil, remoteError("forgePanel/stale-head", failure.Message)
		}
		return nil, remoteError("forgePanel/viewed-failed", failure.Message)
	}
	if result == nil {
		return nil, nil
	}
	c.viewed.Set(key, headSha, *result, readAt, token)
	return result, nil
}

// writeViewed sets or clears a viewed mark.
func (c *ForgePanelController) writeViewed(ref forge.ChangeRequestRef, request forge.ForgeViewedRequest, signal context.Context) error {
	if request.Path == "" {
		return errors.New("Invalid viewed file")
	}
	failure, err := c.forgeService().SetViewed(signal, ref, request)
	if err != nil {
		return err
	}
	if failure != nil {
		return actionError(failure)
	}
	return nil
}

// readThreads reads the review threads at a head commit.
func (c *ForgePanelController) readThreads(target changeRequestTarget, headSha string, fresh bool, signal context.Context) (forge.ForgeReviewData, error) {
	if target.update == nil || target.update.Snapshot == nil {
		return forge.ForgeReviewData{}, remoteError("forgePanel/review-failed", "The change request status has not been read yet")
	}
	snapshot := target.update.Snapshot
	if snapshot.HeadSha != headSha {
		return forge.ForgeReviewData{}, remoteError("forgePanel/stale-head",
			"The change request head moved from "+headSha+" to "+snapshot.HeadSha)
	}
	key := forge.ChangeRequestKeyOf(target.ref)
	version := jsQuote(headSha) + "," + jsQuote(snapshot.UpdatedAt)
	readAt := nowMillis()
	if !fresh {
		if kept, ok := c.reviews.Get(key, version, readAt); ok {
			return kept, nil
		}
	}
	token := c.reviews.Token()
	result, err := c.forgeService().ReadReview(signal, target.ref, headSha)
	if err != nil {
		return forge.ForgeReviewData{}, err
	}
	if result.Failure != nil {
		return forge.ForgeReviewData{}, reviewError(*result.Failure)
	}
	c.reviews.Set(key, version, result.Value, readAt, token)
	return result.Value, nil
}

// publishReview publishes a comment or a completed review.
func (c *ForgePanelController) publishReview(ref forge.ChangeRequestRef, request forge.ForgeReviewRequest, signal context.Context) (forge.ForgeReviewResult, error) {
	if !isCommit(request.HeadSha) {
		return forge.ForgeReviewResult{}, errors.New("Invalid review commit")
	}
	comments := request.Comments
	if request.Kind == forge.ReviewRequestComment {
		if request.Comment == nil {
			return forge.ForgeReviewResult{}, errors.New("Invalid review comment")
		}
		comments = []forge.ForgeLineComment{*request.Comment}
	}
	for _, comment := range comments {
		if !validComment(comment) {
			return forge.ForgeReviewResult{}, errors.New("Invalid review comment")
		}
	}
	if request.Kind == forge.ReviewRequestReview && request.Event != forge.ReviewEventApprove && strings.TrimSpace(request.Body) == "" && len(comments) == 0 {
		return forge.ForgeReviewResult{}, errors.New("Empty review")
	}
	defer c.reviews.Drop(forge.ChangeRequestKeyOf(ref))
	return c.forgeService().SubmitReview(signal, ref, request)
}

// writeThreads writes to the review threads or the pending review.
func (c *ForgePanelController) writeThreads(ref forge.ChangeRequestRef, write forge.ForgeReviewWrite, signal context.Context) (forge.ForgeReviewWriteResult, error) {
	if !isCommit(write.HeadSha) {
		return forge.ForgeReviewWriteResult{}, errors.New("Invalid review commit")
	}
	if !validReviewWrite(write) {
		return forge.ForgeReviewWriteResult{}, errors.New("Invalid review write")
	}
	defer c.reviews.Drop(forge.ChangeRequestKeyOf(ref))
	return c.forgeService().WriteReview(signal, ref, write)
}

// askReviews requests reviews from the given accounts.
func (c *ForgePanelController) askReviews(ref forge.ChangeRequestRef, reviewers []forge.ReviewerSelector, signal context.Context) error {
	if len(reviewers) == 0 {
		return errors.New("Invalid reviewers")
	}
	for _, reviewer := range reviewers {
		if strings.TrimSpace(reviewer.Login) == "" {
			return errors.New("Invalid reviewers")
		}
	}
	failure, err := c.forgeService().RequestReviews(signal, ref, forge.ForgeReviewersRequest{Reviewers: reviewers})
	if err != nil {
		return err
	}
	if failure != nil {
		return actionError(failure)
	}
	return nil
}

// candidatesOf lists accounts a review can be requested from.
func (c *ForgePanelController) candidatesOf(ref forge.ChangeRequestRef, query string, signal context.Context) ([]forge.ForgeReviewerCandidate, error) {
	result, err := c.forgeService().ReviewerCandidates(signal, ref, query)
	if err != nil {
		return nil, err
	}
	if result.Failure != nil {
		return nil, remoteError("forgePanel/reviewers-failed", result.Failure.Message)
	}
	return result.Value, nil
}

// Track binds a change request to a Session by URL.
func (c *ForgePanelController) Track(signal context.Context, target *session.Session, url string) error {
	if err := abortedSignal(signal); err != nil {
		return err
	}
	if _, ok := c.forgeService().ChangeRequestFromURL(url); !ok {
		return remoteError("forgePanel/unrecognized-url", "No code host provider recognizes the change request URL")
	}
	return c.forgeSessions().Track(target, url)
}

// DiffBases lists the branches the `branch` scope can compare with.
func (c *ForgePanelController) DiffBases(signal context.Context, target *session.Session, head *string, query string) (ForgeBaseBranches, error) {
	if err := abortedSignal(signal); err != nil {
		return ForgeBaseBranches{}, err
	}
	local, err := c.localTarget(target, head, false, signal)
	if err != nil {
		return ForgeBaseBranches{}, err
	}
	config := c.config.GitConfig
	config.MaxOutputBytes = c.config.MaxDiffBytes
	git, err := GitIn(c.ctx, config, target, local.inspection.Checkout.Root, signal, nil)
	if err != nil {
		return ForgeBaseBranches{}, err
	}
	return diffing(func() (ForgeBaseBranches, error) {
		return BaseBranches(git, local.inspection, local.created, query, int(c.config.MaxBranches), local.tip, local.against)
	})
}

// WorktreeBases lists the branches that can start a worktree.
func (c *ForgePanelController) WorktreeBases(signal context.Context, target *session.Session, query string) (ForgeWorktreeBases, error) {
	if err := abortedSignal(signal); err != nil {
		return ForgeWorktreeBases{}, err
	}
	inspection, err := c.checkoutOf(target, signal)
	if err != nil {
		return ForgeWorktreeBases{}, err
	}
	config := c.config.GitConfig
	config.MaxOutputBytes = c.config.MaxDiffBytes
	git, err := GitIn(c.ctx, config, target, inspection.Checkout.Root, signal, nil)
	if err != nil {
		return ForgeWorktreeBases{}, err
	}
	args := append([]string{"for-each-ref", "--sort=-committerdate", "--format=%(refname)%00%(symref)"}, BASE_REF_PREFIXES...)
	refs, err := git("worktree-bases", args, nil, nil)
	if err != nil {
		return ForgeWorktreeBases{}, err
	}
	service := c.forgeService()
	return ParseWorktreeBases(refs.Stdout, inspection.Checkout.Branch, RemoteOrder(inspection.Upstream, inspection.Remotes), query,
		int(c.config.MaxBranches), func(remote GitRemote) *string {
			return RemoteRepository(remote, func(url string) *ForgeRepositoryName {
				repository, ok := service.RepositoryFromRemote(url)
				if !ok {
					return nil
				}
				return &ForgeRepositoryName{Owner: repository.Owner, Name: repository.Name}
			})
		}), nil
}

// localTarget resolves what a local read targets.
func (c *ForgePanelController) localTarget(
	target *session.Session, head *string, working bool, signal context.Context,
) (localTarget, error) {
	own, err := c.checkoutOf(target, signal)
	if err != nil {
		return localTarget{}, err
	}
	ownCreated := c.worktreeStates.StateOf(target).Created
	ownTarget := localTarget{inspection: own, created: ownCreated, tip: "HEAD"}
	if head == nil {
		return ownTarget, nil
	}
	config := c.config.GitConfig
	config.MaxOutputBytes = c.config.MaxDiffBytes
	git, err := GitIn(c.ctx, config, target, own.Checkout.Root, signal, nil)
	if err != nil {
		return localTarget{}, err
	}
	tip, err := BranchTip(git, *head)
	if err != nil {
		return localTarget{}, err
	}
	against, err := SessionHeadOf(git, own.Checkout)
	if err != nil {
		return localTarget{}, err
	}
	var directory *string
	if strings.HasPrefix(*head, LOCAL_REF_PREFIX) {
		trees, err := BranchWorktrees(git)
		if err != nil {
			return localTarget{}, err
		}
		if path, ok := trees[*head]; ok {
			directory = &path
		}
	}
	var inspection *Inspection
	if directory != nil {
		fileSystem, _ := cordis.Get(c.ctx, dshfs.Key)
		if fileSystem == nil {
			return localTarget{}, errors.New("forge-panel: the fs service is not available")
		}
		entry, err := fileSystem.Lstat(signal, *directory, dshfs.ResolveOptions{})
		if err != nil {
			return localTarget{}, err
		}
		if entry != nil {
			inspection, err = InspectCheckout(c.ctx, c.config.GitConfig, target, *directory, signal)
			if err != nil {
				return localTarget{}, err
			}
		}
	}
	if inspection != nil && inspection.CommonDir == own.CommonDir && inspection.Checkout.Branch != nil &&
		*inspection.Checkout.Branch == (*head)[len(LOCAL_REF_PREFIX):] {
		if inspection.Checkout.Root == own.Checkout.Root {
			return ownTarget, nil
		}
		root := inspection.Checkout.Root
		return localTarget{inspection: inspection, tip: "HEAD", worktree: &root, against: against}, nil
	}
	if working {
		return localTarget{}, remoteError("forgePanel/no-working-tree", "No worktree has the branch checked out, so it has no working tree")
	}
	return localTarget{inspection: own, tip: tip, against: against}, nil
}

// checkoutOf inspects the checkout of the Session's current directory.
func (c *ForgePanelController) checkoutOf(target *session.Session, signal context.Context) (*Inspection, error) {
	directories := c.workingDirectory()
	directory := ""
	if directories != nil {
		directory = directories.Get(target)
	}
	inspection, err := InspectCheckout(c.ctx, c.config.GitConfig, target, directory, signal)
	if err != nil {
		return nil, err
	}
	if inspection == nil {
		return nil, remoteError("forgePanel/not-a-checkout", "The Session's directory is not inside a Git checkout")
	}
	return inspection, nil
}

// LocalDiff reads the changes one scope covers.
func (c *ForgePanelController) LocalDiff(signal context.Context, target *session.Session, scope ForgeLocalScope) (ForgeLocalDiff, error) {
	if err := abortedSignal(signal); err != nil {
		return ForgeLocalDiff{}, err
	}
	local, err := c.localTarget(target, scope.Head, scope.Kind != ScopeBranch, signal)
	if err != nil {
		return ForgeLocalDiff{}, err
	}
	root := local.inspection.Checkout.Root
	git, err := GitIn(c.ctx, c.config.GitConfig, target, root, signal, nil)
	if err != nil {
		return ForgeLocalDiff{}, err
	}
	var fork *ForkPoint
	if scope.Kind == ScopeBranch {
		fork, err = diffing(func() (*ForkPoint, error) {
			if scope.Base == nil {
				return ForkPointOf(git, local.inspection, local.created, local.tip, local.against)
			}
			return ChosenForkPoint(git, *scope.Base, local.tip)
		})
		if err != nil {
			return ForgeLocalDiff{}, err
		}
	}
	diff, err := diffing(func() (ForgeLocalDiff, error) {
		return LocalDiff(c.ctx, c.config.DiffConfig, target, root, fork, scope, c.layers, signal, local.tip)
	})
	if err != nil {
		return ForgeLocalDiff{}, err
	}
	if local.worktree != nil {
		diff.Worktree = local.worktree
	}
	return diff, nil
}

// LocalCommits lists the commits of the `branch` scope.
func (c *ForgePanelController) LocalCommits(signal context.Context, target *session.Session, head, base *string) (ForgeLocalCommits, error) {
	if err := abortedSignal(signal); err != nil {
		return ForgeLocalCommits{}, err
	}
	local, err := c.localTarget(target, head, false, signal)
	if err != nil {
		return ForgeLocalCommits{}, err
	}
	config := c.config.GitConfig
	config.MaxOutputBytes = c.config.MaxDiffBytes
	git, err := GitIn(c.ctx, config, target, local.inspection.Checkout.Root, signal, nil)
	if err != nil {
		return ForgeLocalCommits{}, err
	}
	fork, err := diffing(func() (*ForkPoint, error) {
		if base == nil {
			return ForkPointOf(git, local.inspection, local.created, local.tip, local.against)
		}
		return ChosenForkPoint(git, *base, local.tip)
	})
	if err != nil {
		return ForgeLocalCommits{}, err
	}
	if fork == nil {
		return ForgeLocalCommits{}, remoteError("forgePanel/no-fork-point", "The checkout has no fork point to compare its branch with")
	}
	return diffing(func() (ForgeLocalCommits, error) {
		return LocalCommits(git, fork, int(c.config.MaxCommits), local.tip)
	})
}

// LocalText reads the new side of one changed file.
func (c *ForgePanelController) LocalText(signal context.Context, target *session.Session, scope ForgeLocalScope, path string) (string, error) {
	if err := abortedSignal(signal); err != nil {
		return "", err
	}
	local, err := c.localTarget(target, scope.Head, scope.Kind != ScopeBranch, signal)
	if err != nil {
		return "", err
	}
	return diffing(func() (string, error) {
		return LocalText(c.ctx, c.config.DiffConfig, target, local.inspection.Checkout.Root, scope, path, signal, local.tip)
	})
}

// LocalWrite writes to the index or the working tree.
func (c *ForgePanelController) LocalWrite(signal context.Context, target *session.Session, write ForgeLocalWrite) (ForgeLocalWriteResult, error) {
	if err := abortedSignal(signal); err != nil {
		return ForgeLocalWriteResult{}, err
	}
	inspection, err := c.checkoutOf(target, signal)
	if err != nil {
		return ForgeLocalWriteResult{}, err
	}
	result, writeErr := diffing(func() (ForgeLocalWriteResult, error) {
		return LocalWrite(c.ctx, c.config.DiffConfig, target, inspection.Checkout.Root, write, c.layers, signal)
	})
	var stale *LocalChangesStale
	var replaced *LocalPathReplaced
	switch {
	case errors.As(writeErr, &stale):
		writeErr = remoteError("forgePanel/local-stale", stale.Message)
	case errors.As(writeErr, &replaced):
		writeErr = remoteError("forgePanel/local-path-replaced", replaced.Message)
	}
	c.mu.Lock()
	panel := c.panels[target]
	c.mu.Unlock()
	if panel != nil {
		panel.Reinspect()
	}
	return result, writeErr
}

// ChangesLens classifies the files a changes view shows with one lens.
func (c *ForgePanelController) ChangesLens(signal context.Context, target *session.Session, request ForgeLensRequest, yield func(ForgeLensFrame) error) error {
	if err := abortedSignal(signal); err != nil {
		return err
	}
	registration := c.lenses.Get(request.Lens)
	if registration == nil {
		return remoteError("forgePanel/lens-missing", "No lens \""+request.Lens+"\" is registered")
	}
	subject, err := c.lensSubject(target, request.Source, signal)
	if err != nil {
		return err
	}
	if err := abortedSignal(signal); err != nil {
		return err
	}
	if registration.Lifetime.Err() != nil {
		return remoteError("forgePanel/lens-missing", "No lens \""+request.Lens+"\" is registered")
	}
	if LensVersion(subject.Files) != request.Version {
		return remoteError("forgePanel/lens-stale", "The changes were read again since the view showed them")
	}
	key := jsQuote(subject.key) + "," + jsQuote(request.Version) + "," + jsQuote(request.Lens) + "," + jsQuote(registration.Lens.Version)
	if kept, ok := c.lensResults.Get(key); ok {
		return yield(ForgeLensFrame{Kind: LensResult, Files: kept})
	}
	limits := LensLimits{TimeoutMs: c.config.LensTimeoutMs, MaxReadBytes: int(c.config.MaxLensReadBytes), MaxResultBytes: int(c.config.MaxCachedLensBytes)}
	frames, failures := LensFrames(func(progress func(done, total int)) (LensFiles, error) {
		return RunLens(signal, registration, subject.LensSubject, limits, progress)
	})
	for {
		select {
		case <-signal.Done():
			return context.Cause(signal)
		case frame, ok := <-frames:
			if !ok {
				if err := <-failures; err != nil {
					var withdrawn *LensWithdrawn
					var failed *LensFailed
					if errors.As(err, &withdrawn) {
						return remoteError("forgePanel/lens-missing", withdrawn.Message)
					}
					if errors.As(err, &failed) {
						return remoteError("forgePanel/lens-failed", failed.Message)
					}
					return err
				}
				return nil
			}
			if frame.Kind == LensResult {
				if request.Source.Kind == LensSourceLocal {
					now, err := c.lensSubject(target, request.Source, signal)
					if err != nil {
						return err
					}
					if LensVersion(now.Files) != request.Version {
						return remoteError("forgePanel/lens-stale", "The changes moved while the lens read them")
					}
				}
				c.lensResults.Set(key, frame.Files)
			}
			if err := yield(frame); err != nil {
				return err
			}
		}
	}
}

// registerLens is DSH `registerLens`.
func (c *ForgePanelController) RegisterLens(lens ForgeLens) (func() error, error) {
	_, dispose, err := c.lenses.Add(lens)
	return dispose, err
}

// lensSubject is the files a lens request names, with their reader.
func (c *ForgePanelController) lensSubject(target *session.Session, source ForgeLensRequestSource, signal context.Context) (*lensSubjectResult, error) {
	if source.Kind == LensSourceLocal {
		scope := *source.Scope
		local, err := c.localTarget(target, scope.Head, scope.Kind != ScopeBranch, signal)
		if err != nil {
			return nil, err
		}
		root := local.inspection.Checkout.Root
		git, err := GitIn(c.ctx, c.config.GitConfig, target, root, signal, nil)
		if err != nil {
			return nil, err
		}
		var fork *ForkPoint
		if scope.Kind == ScopeBranch {
			fork, err = diffing(func() (*ForkPoint, error) {
				if scope.Base == nil {
					return ForkPointOf(git, local.inspection, local.created, local.tip, local.against)
				}
				return ChosenForkPoint(git, *scope.Base, local.tip)
			})
			if err != nil {
				return nil, err
			}
		}
		diff, err := diffing(func() (ForgeLocalDiff, error) {
			return LocalDiff(c.ctx, c.config.DiffConfig, target, root, fork, scope, c.layers, signal, local.tip)
		})
		if err != nil {
			return nil, err
		}
		files := lensFilesOf(diff.Files)
		return &lensSubjectResult{
			key: jsQuote("local") + "," + jsQuote(string(target.ID())) + "," + sourceScopeJSON(scope),
			LensSubject: LensSubject{
				Source: ForgeLensSource{Kind: LensSourceLocal, Scope: &scope},
				Files:  files,
				Read: func(side string, file ForgeLensFile, inner context.Context) (string, bool, error) {
					if file.Binary || (side == "old" && file.Status == DiffAdded) || (side == "new" && file.Status == DiffDeleted) {
						return "", false, nil
					}
					if side == "new" {
						text, err := LocalText(c.ctx, c.config.DiffConfig, target, root, scope, file.Path, inner, local.tip)
						return text, err == nil, err
					}
					path := file.Path
					if file.PreviousPath != nil {
						path = *file.PreviousPath
					}
					text, err := LocalOldText(c.ctx, c.config.DiffConfig, target, root, scope, fork, path, inner)
					if err != nil {
						return "", false, err
					}
					if text == nil {
						return "", false, nil
					}
					return *text, true, nil
				},
			},
		}, nil
	}
	targetChange, err := c.bound(target, source.URL)
	if err != nil {
		return nil, err
	}
	if targetChange.update == nil || targetChange.update.Snapshot == nil {
		return nil, remoteError("forgePanel/lens-stale", "The change request status has not been read yet")
	}
	snapshot := targetChange.update.Snapshot
	commits := source.Commits
	var files []ForgeDiffFile
	newCommit := ""
	oldCommit := func(context.Context) (string, error) { return "", nil }
	if commits == nil {
		files, err = c.headFiles(targetChange.ref, *snapshot, signal)
		if err != nil {
			return nil, err
		}
		newCommit = snapshot.HeadSha
		oldCommit = func(inner context.Context) (string, error) {
			return c.mergeBaseOf(targetChange.ref, *snapshot, inner)
		}
	} else {
		var parent string
		files, parent, err = c.commitFiles(targetChange.ref, *commits, signal)
		if err != nil {
			return nil, err
		}
		newCommit = commits.To
		oldCommit = func(context.Context) (string, error) { return parent, nil }
	}
	key := jsQuote("change") + "," + jsQuote(string(forge.ChangeRequestKeyOf(targetChange.ref))) + "," + jsQuote(newCommit) + "," + commitsJSON(commits)
	return &lensSubjectResult{
		key: key,
		LensSubject: LensSubject{
			Source: ForgeLensSource{Kind: LensSourceChange, Ref: &targetChange.ref, HeadSha: snapshot.HeadSha, Commits: commits},
			Files:  lensFilesOf(files),
			Read: func(side string, file ForgeLensFile, inner context.Context) (string, bool, error) {
				if file.Binary || (side == "old" && file.Status == DiffAdded) || (side == "new" && file.Status == DiffDeleted) {
					return "", false, nil
				}
				commit := newCommit
				if side == "old" {
					resolved, err := oldCommit(inner)
					if err != nil {
						return "", false, err
					}
					commit = resolved
				}
				path := file.Path
				if side == "old" && file.PreviousPath != nil {
					path = *file.PreviousPath
				}
				text, err := c.forgeService().FileText(inner, targetChange.ref, commit, path)
				if err != nil {
					return "", false, err
				}
				if text.Failure == nil {
					return text.Value, true, nil
				}
				if text.Failure.Code == forge.FailureNotFound {
					return "", false, nil
				}
				return "", false, errors.New(text.Failure.Message)
			},
		},
	}, nil
}

// lensSubjectResult is a lens subject and the key results are kept under.
type lensSubjectResult struct {
	key string
	LensSubject
}

func lensFilesOf(files []ForgeDiffFile) []ForgeLensFile {
	lensFiles := make([]ForgeLensFile, 0, len(files))
	for _, file := range files {
		lensFiles = append(lensFiles, ForgeLensFile{
			Path: file.Path, PreviousPath: file.PreviousPath, Status: file.Status, Binary: file.Binary,
			Layer: file.Layer, Hunks: file.Hunks, Digest: file.Digest,
		})
	}
	return lensFiles
}

// sourceScopeJSON names a local scope for a lens result key.
func sourceScopeJSON(scope ForgeLocalScope) string {
	encoded, err := jsonMarshal(scope)
	if err != nil {
		return ""
	}
	return string(encoded)
}

func commitsJSON(commits *ForgeCommitRange) string {
	if commits == nil {
		return "null"
	}
	return sourceScopeJSON(ForgeLocalScope{Kind: ScopeBranch, Base: &commits.From, Commits: commits})
}

// mergeBaseOf is the merge base the old side of a change request's diff shows.
func (c *ForgePanelController) mergeBaseOf(ref forge.ChangeRequestRef, snapshot forge.ChangeRequestSnapshot, signal context.Context) (string, error) {
	if snapshot.BaseSha == nil {
		return "", errors.New("The code host provider reports no base commit to read the old side at")
	}
	result, err := c.forgeService().MergeBase(signal, ref, *snapshot.BaseSha, snapshot.HeadSha)
	if err != nil {
		return "", err
	}
	if result.Failure != nil {
		return "", errors.New(result.Failure.Message)
	}
	return result.Value, nil
}

// merge merges a change request.
func (c *ForgePanelController) merge(signal context.Context, boundTarget Session, url string, method forge.MergeMethod, headSha string) error {
	if err := abortedSignal(signal); err != nil {
		return err
	}
	target, err := c.actionTarget(boundRequest{session: boundTarget, url: url})
	if err != nil {
		return err
	}
	failure, err := c.forgeService().Merge(signal, target.ref, forge.MergeRequest{Method: method, HeadSha: headSha})
	if err != nil {
		return err
	}
	if failure != nil {
		return actionError(failure)
	}
	return nil
}

func (c *ForgePanelController) setAutoMerge(signal context.Context, boundTarget Session, url string, request forge.AutoMergeRequest) error {
	if err := abortedSignal(signal); err != nil {
		return err
	}
	target, err := c.actionTarget(boundRequest{session: boundTarget, url: url})
	if err != nil {
		return err
	}
	failure, err := c.forgeService().SetAutoMerge(signal, target.ref, request)
	if err != nil {
		return err
	}
	if failure != nil {
		return actionError(failure)
	}
	return nil
}

func (c *ForgePanelController) rerunChecks(signal context.Context, boundTarget Session, url string, request forge.ForgeRerunRequest) error {
	if err := abortedSignal(signal); err != nil {
		return err
	}
	target, err := c.actionTarget(boundRequest{session: boundTarget, url: url})
	if err != nil {
		return err
	}
	failure, err := c.forgeService().RerunChecks(signal, target.ref, request)
	if err != nil {
		return err
	}
	if failure != nil {
		return actionError(failure)
	}
	return nil
}

func (c *ForgePanelController) updateBranch(signal context.Context, boundTarget Session, url string, method forge.BranchUpdateMethod, headSha string) error {
	if err := abortedSignal(signal); err != nil {
		return err
	}
	target, err := c.actionTarget(boundRequest{session: boundTarget, url: url})
	if err != nil {
		return err
	}
	failure, err := c.forgeService().UpdateBranch(signal, target.ref, forge.BranchUpdateRequest{Method: method, HeadSha: headSha})
	if err != nil {
		return err
	}
	if failure != nil {
		return actionError(failure)
	}
	return nil
}

// boundRequest names how an action addresses its change request.
type boundRequest struct {
	session Session
	url     string
}

func (c *ForgePanelController) actionTarget(request boundRequest) (changeRequestTarget, error) {
	if request.session != nil {
		return c.bound(request.session, request.url)
	}
	return c.served(request.url)
}

// RequestWorktree asks for a new worktree before the Session's first turn.
func (c *ForgePanelController) RequestWorktree(signal context.Context, target *session.Session, from, name *string) error {
	if err := abortedSignal(signal); err != nil {
		return err
	}
	if from != nil && len(*from) == 0 {
		return remoteError("forgePanel/invalid-branch", "The base branch name is empty")
	}
	if _, err := c.editableWorktree(target); err != nil {
		return err
	}
	if name != nil {
		if err := c.checkBranchName(target, *name, signal); err != nil {
			return err
		}
		if _, err := c.editableWorktree(target); err != nil {
			return err
		}
	}
	c.creations.Forget(target)
	_, _ = session.AppendPluginRecord(target, WORKTREE_RECORD, map[string]any{"action": WorktreeRequest, "from": from, "name": name})
	c.creations.Recheck(target)
	return nil
}

// CancelWorktree withdraws the open worktree request of a Session.
func (c *ForgePanelController) CancelWorktree(signal context.Context, target *session.Session) error {
	if err := abortedSignal(signal); err != nil {
		return err
	}
	state, err := c.changeableWorktree(target)
	if err != nil {
		return err
	}
	if state.Request == nil {
		return nil
	}
	c.creations.Forget(target)
	_, _ = session.AppendPluginRecord(target, WORKTREE_RECORD, map[string]any{"action": WorktreeCancel})
	c.creations.Recheck(target)
	return nil
}

// RestoreWorktree checks out the created worktree again when its directory is gone.
func (c *ForgePanelController) RestoreWorktree(signal context.Context, target *session.Session) error {
	if err := abortedSignal(signal); err != nil {
		return err
	}
	created, err := c.createdWorktree(target)
	if err != nil {
		return err
	}
	worktrees, ok := ctxWorktrees(c.ctx)
	if !ok {
		return remoteError("forgePanel/worktrees-unavailable", "No worktree service is mounted")
	}
	err = c.maintain(target, func(agent coreagent.Agent, work context.Context) error {
		operation := fuseContext(signal, work)
		restoreErr := c.creations.Restore(agent, worktrees, created, operation, func() {
			c.mu.Lock()
			panel := c.panels[target]
			c.mu.Unlock()
			if panel != nil {
				panel.Restored()
			}
		}, func(check context.Context) (bool, error) {
			missing, err := MissingWorktree(c.ctx, c.config.GitConfig, target, c.worktreeStates.StateOf(target), created.Path, check)
			return err == nil && missing == nil, err
		})
		if restoreErr != nil {
			if abortErr := abortedSignal(operation); abortErr != nil {
				return abortErr
			}
			return remoteError("forgePanel/restore-failed", messageOf(restoreErr))
		}
		return nil
	})
	c.mu.Lock()
	panel := c.panels[target]
	c.mu.Unlock()
	if panel != nil {
		panel.Reinspect()
	}
	return err
}

// ContinueInProject moves a Session from its created worktree to the source
// checkout.
func (c *ForgePanelController) ContinueInProject(signal context.Context, target *session.Session) error {
	if err := abortedSignal(signal); err != nil {
		return err
	}
	created, err := c.createdWorktree(target)
	if err != nil {
		return err
	}
	return c.maintain(target, func(agent coreagent.Agent, work context.Context) error {
		directories := c.workingDirectory()
		if directories == nil {
			return errors.New("forge-panel: the workingDirectory service is not available")
		}
		_, err := directories.Set(fuseContext(signal, work), agent, created.RepositoryRoot)
		return err
	})
}

// maintain runs work as maintenance of the Session's Agent.
func (c *ForgePanelController) maintain(target *session.Session, work HeldWork) error {
	if held := c.creations.Within(target, work); held != nil {
		return held
	}
	agents, ok := cordis.Get(c.ctx, coreagent.Key)
	if !ok {
		return remoteError("forgePanel/session-busy", "The Session is not loaded")
	}
	agent, ok := agents.Get(target.ID())
	if !ok {
		return remoteError("forgePanel/session-busy", "The Session is not loaded")
	}
	_, err := agent.RunMaintenance(func(signal context.Context) (any, error) {
		return nil, work(agent, signal)
	})
	if err != nil {
		var harness interface{ Message() string }
		if errors.As(err, &harness) {
			return remoteError("forgePanel/session-busy", "The Session is busy: "+messageOf(err))
		}
		return remoteError("forgePanel/session-busy", "The Session is busy: "+messageOf(err))
	}
	return nil
}

// editableWorktree refuses a Session whose worktree can no longer change.
func (c *ForgePanelController) editableWorktree(target *session.Session) (ForgeWorktreeState, error) {
	if _, ok := ctxWorktrees(c.ctx); !ok {
		return ForgeWorktreeState{}, remoteError("forgePanel/worktrees-unavailable", "No worktree service is mounted")
	}
	return c.changeableWorktree(target)
}

func (c *ForgePanelController) changeableWorktree(target *session.Session) (ForgeWorktreeState, error) {
	state := c.worktreeStates.StateOf(target)
	if state.Locked || state.Created != nil {
		return state, remoteError("forgePanel/session-started", "The Session has started, so its worktree can no longer change")
	}
	if c.creations.Of(target) != nil {
		return state, remoteError("forgePanel/session-busy", "The worktree is being created")
	}
	return state, nil
}

func (c *ForgePanelController) createdWorktree(target *session.Session) (*ForgeSessionWorktree, error) {
	created := c.worktreeStates.StateOf(target).Created
	if created == nil {
		return nil, remoteError("forgePanel/no-worktree", "The Session has no created worktree")
	}
	return created, nil
}

// checkBranchName refuses a name that breaks a rule or exists already.
func (c *ForgePanelController) checkBranchName(target *session.Session, name string, signal context.Context) error {
	if BranchNameProblemOf(name) != "" {
		return remoteError("forgePanel/invalid-name", "The new branch name is invalid")
	}
	inspection, err := c.checkoutOf(target, signal)
	if err != nil {
		return err
	}
	exists, err := HasBranch(c.ctx, c.config.GitConfig, target, inspection.Checkout.Root, name, signal)
	if err != nil {
		return err
	}
	if exists {
		return remoteError("forgePanel/branch-exists", "A local branch named "+name+" exists")
	}
	return nil
}

// changeRequestStatesHub builds the shared change request states on first use.
func (c *ForgePanelController) changeRequestStatesHub() (*ChangeRequestStates, error) {
	c.mu.Lock()
	if c.states != nil {
		hub := c.states
		c.mu.Unlock()
		return hub, nil
	}
	c.mu.Unlock()
	sources, err := c.stateSources()
	if err != nil {
		return nil, err
	}
	hub := NewChangeRequestStates(sources)
	c.mu.Lock()
	c.states = hub
	c.mu.Unlock()
	return hub, nil
}

// service is the option every forge method carries: the Cordis key checked
// (and resolved) at call time.
var service = gateway.WithService(ServiceName)

// cancellation marks the trailing `signal` parameter of every forge method.
var cancellation = gateway.WithCancellation()

// forgeOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func forgeOf(inv *gateway.Invocation) *ForgePanelController {
	return gateway.MustReceiver[*ForgePanelController](inv)
}

// forgeMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var forgeMethods = []gateway.Method{
	gateway.Stream(ServiceName, "follow", func(inv *gateway.Invocation, a sessionArgs, yield func(ForgePanelState) error) error {
		return forgeOf(inv).Follow(inv.Signal, a.Session, yield)
	}, service, cancellation),
	gateway.Stream(ServiceName, "changeRequestStates", func(inv *gateway.Invocation, _ struct{}, yield func(ForgeChangeRequestStatesFrame) error) error {
		return forgeOf(inv).ChangeRequestStates(inv.Signal, yield)
	}, service, cancellation),
	gateway.Stream(ServiceName, "reviewLists", func(inv *gateway.Invocation, a reviewListsArgs, yield func(ForgeReviewFrame) error) error {
		return forgeOf(inv).viewerLists.Lists(inv.Signal, a.Repository, yield)
	}, service, cancellation),
	gateway.Stream(ServiceName, "reviewCount", func(inv *gateway.Invocation, _ struct{}, yield func(ForgeReviewCountFrame) error) error {
		return forgeOf(inv).viewerLists.Count(inv.Signal, yield)
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewRefresh", func(inv *gateway.Invocation, _ struct{}) (gateway.Void, error) {
		if err := abortedSignal(inv.Signal); err != nil {
			return gateway.Void{}, err
		}
		forgeOf(inv).viewerLists.Refresh()
		return gateway.Void{}, nil
	}, service, cancellation),
	gateway.Unary(ServiceName, "hostReadiness", func(inv *gateway.Invocation, a hostReadinessArgs) (forge.ForgeReadiness, error) {
		return forgeOf(inv).HostReadiness(inv.Signal, a.Forge, a.Host)
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewPoll", func(inv *gateway.Invocation, a reviewURLArgs) (gateway.Void, error) {
		if err := abortedSignal(inv.Signal); err != nil {
			return gateway.Void{}, err
		}
		target, err := forgeOf(inv).served(a.URL)
		if err != nil {
			return gateway.Void{}, err
		}
		forgeOf(inv).forgeService().Refresh(target.ref, nil)
		return gateway.Void{}, nil
	}, service, cancellation),
	gateway.Stream(ServiceName, "reviewChangeRequest", func(inv *gateway.Invocation, a reviewURLArgs, yield func(ForgeReviewChangeRequest) error) error {
		return forgeOf(inv).ReviewChangeRequest(inv.Signal, a.URL, yield)
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewDescription", func(inv *gateway.Invocation, a reviewURLArgs) (forge.ChangeRequestDescription, error) {
		return forgeOf(inv).ReviewDescription(inv.Signal, a.URL)
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewActivity", func(inv *gateway.Invocation, a reviewURLArgs) (*forge.ChangeRequestActivity, error) {
		return forgeOf(inv).ReviewActivity(inv.Signal, a.URL)
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewComment", func(inv *gateway.Invocation, a reviewURLBodyArgs) (gateway.Void, error) {
		return gateway.Void{}, forgeOf(inv).ReviewComment(inv.Signal, a.URL, a.Body)
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewChecks", func(inv *gateway.Invocation, a reviewURLHeadArgs) (forge.ChangeRequestSnapshot, error) {
		target, err := forgeOf(inv).served(a.URL)
		if err != nil {
			return forge.ChangeRequestSnapshot{}, err
		}
		return forgeOf(inv).readChecks(target.ref, a.HeadSha, inv.Signal, func() {})
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewThreads", func(inv *gateway.Invocation, a reviewURLHeadFreshArgs) (forge.ForgeReviewData, error) {
		target, err := forgeOf(inv).served(a.URL)
		if err != nil {
			return forge.ForgeReviewData{}, err
		}
		return forgeOf(inv).readThreads(target, a.HeadSha, a.Fresh, inv.Signal)
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewThreadWrite", func(inv *gateway.Invocation, a reviewWriteArgs) (forge.ForgeReviewWriteResult, error) {
		target, err := forgeOf(inv).served(a.URL)
		if err != nil {
			return forge.ForgeReviewWriteResult{}, err
		}
		return forgeOf(inv).writeThreads(target.ref, a.Write, inv.Signal)
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewSubmit", func(inv *gateway.Invocation, a reviewRequestArgs) (forge.ForgeReviewResult, error) {
		target, err := forgeOf(inv).served(a.URL)
		if err != nil {
			return forge.ForgeReviewResult{}, err
		}
		return forgeOf(inv).publishReview(target.ref, a.Request, inv.Signal)
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewDiff", func(inv *gateway.Invocation, a reviewCommitRangeArgs) (ForgeChangeRequestDiff, error) {
		target, err := forgeOf(inv).served(a.URL)
		if err != nil {
			return ForgeChangeRequestDiff{}, err
		}
		return forgeOf(inv).readDiff(target, a.Commits, inv.Signal, func(string, string) (int, bool, error) { return 0, false, nil })
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewCommits", func(inv *gateway.Invocation, a reviewURLArgs) (*forge.ForgeCommitList, error) {
		target, err := forgeOf(inv).served(a.URL)
		if err != nil {
			return nil, err
		}
		return forgeOf(inv).commitsOf(target.ref, inv.Signal)
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewText", func(inv *gateway.Invocation, a reviewTextArgs) (string, error) {
		target, err := forgeOf(inv).served(a.URL)
		if err != nil {
			return "", err
		}
		text, err := forgeOf(inv).forgeService().FileText(inv.Signal, target.ref, a.Commit, a.Path)
		if err != nil {
			return "", err
		}
		if text.Failure != nil {
			return "", readError(*text.Failure)
		}
		return text.Value, nil
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewViewed", func(inv *gateway.Invocation, a reviewURLHeadFreshArgs) (*forge.ForgeViewedFiles, error) {
		target, err := forgeOf(inv).served(a.URL)
		if err != nil {
			return nil, err
		}
		return forgeOf(inv).readViewed(target.ref, a.HeadSha, a.Fresh, inv.Signal)
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewSetViewed", func(inv *gateway.Invocation, a reviewViewedArgs) (gateway.Void, error) {
		target, err := forgeOf(inv).served(a.URL)
		if err != nil {
			return gateway.Void{}, err
		}
		return gateway.Void{}, forgeOf(inv).writeViewed(target.ref, a.Request, inv.Signal)
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewMarkReady", func(inv *gateway.Invocation, a reviewURLArgs) (gateway.Void, error) {
		target, err := forgeOf(inv).served(a.URL)
		if err != nil {
			return gateway.Void{}, err
		}
		failure, err := forgeOf(inv).forgeService().MarkReady(inv.Signal, target.ref)
		if err != nil {
			return gateway.Void{}, err
		}
		if failure != nil {
			return gateway.Void{}, actionError(failure)
		}
		return gateway.Void{}, nil
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewMerge", func(inv *gateway.Invocation, a reviewMergeArgs) (gateway.Void, error) {
		return gateway.Void{}, forgeOf(inv).merge(inv.Signal, nil, a.URL, a.Method, a.HeadSha)
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewSetAutoMerge", func(inv *gateway.Invocation, a reviewAutoMergeArgs) (gateway.Void, error) {
		return gateway.Void{}, forgeOf(inv).setAutoMerge(inv.Signal, nil, a.URL, a.Request)
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewRerunChecks", func(inv *gateway.Invocation, a reviewRerunArgs) (gateway.Void, error) {
		return gateway.Void{}, forgeOf(inv).rerunChecks(inv.Signal, nil, a.URL, a.Request)
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewRequestReviews", func(inv *gateway.Invocation, a reviewViewerArgs) (gateway.Void, error) {
		target, err := forgeOf(inv).served(a.URL)
		if err != nil {
			return gateway.Void{}, err
		}
		return gateway.Void{}, forgeOf(inv).askReviews(target.ref, a.Reviewers, inv.Signal)
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewReviewerCandidates", func(inv *gateway.Invocation, a reviewCandidateArgs) ([]forge.ForgeReviewerCandidate, error) {
		target, err := forgeOf(inv).served(a.URL)
		if err != nil {
			return nil, err
		}
		return forgeOf(inv).candidatesOf(target.ref, a.Query, inv.Signal)
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewUpdateBranch", func(inv *gateway.Invocation, a reviewBranchUpdateArgs) (gateway.Void, error) {
		return gateway.Void{}, forgeOf(inv).updateBranch(inv.Signal, nil, a.URL, a.Method, a.HeadSha)
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewStage", func(inv *gateway.Invocation, a reviewStageArgs) (gateway.Void, error) {
		if err := abortedSignal(inv.Signal); err != nil {
			return gateway.Void{}, err
		}
		if a.URL == nil {
			forgeOf(inv).mu.Lock()
			delete(forgeOf(inv).staged, session.SessionID(a.SessionID))
			forgeOf(inv).mu.Unlock()
			return gateway.Void{}, nil
		}
		if _, err := forgeOf(inv).served(*a.URL); err != nil {
			return gateway.Void{}, err
		}
		forgeOf(inv).mu.Lock()
		forgeOf(inv).staged[session.SessionID(a.SessionID)] = *a.URL
		forgeOf(inv).mu.Unlock()
		return gateway.Void{}, nil
	}, service, cancellation),
	gateway.Unary(ServiceName, "worktreeCleanup", func(inv *gateway.Invocation, a worktreeCleanupArgs) (*worktree.WorktreeCleanup, error) {
		if service, ok := cordis.Get(forgeOf(inv).ctx, worktree.Key); ok {
			return service.CleanupOf(session.SessionID(a.SessionID), a.Revision), nil
		}
		return nil, nil
	}, service),
	gateway.Unary(ServiceName, "worktreeBases", func(inv *gateway.Invocation, a sessionQueryArgs) (ForgeWorktreeBases, error) {
		return forgeOf(inv).WorktreeBases(inv.Signal, a.Session, a.Query)
	}, service, cancellation),
	gateway.Unary(ServiceName, "diffBases", func(inv *gateway.Invocation, a sessionHeadQueryArgs) (ForgeBaseBranches, error) {
		return forgeOf(inv).DiffBases(inv.Signal, a.Session, a.Head, a.Query)
	}, service, cancellation),
	gateway.Unary(ServiceName, "track", func(inv *gateway.Invocation, a sessionURLArgs) (gateway.Void, error) {
		return gateway.Void{}, forgeOf(inv).Track(inv.Signal, a.Session, a.URL)
	}, service, cancellation),
	gateway.Unary(ServiceName, "dismiss", func(inv *gateway.Invocation, a sessionURLArgs) (gateway.Void, error) {
		if err := abortedSignal(inv.Signal); err != nil {
			return gateway.Void{}, err
		}
		return gateway.Void{}, forgeOf(inv).forgeSessions().Dismiss(a.Session, a.URL)
	}, service, cancellation),
	gateway.Unary(ServiceName, "refresh", func(inv *gateway.Invocation, a sessionIDArgs) (gateway.Void, error) {
		if err := abortedSignal(inv.Signal); err != nil {
			return gateway.Void{}, err
		}
		return gateway.Void{}, forgeOf(inv).followingPanels(session.SessionID(a.SessionID), func(panel *SessionPanel) error {
			panel.Refresh()
			return nil
		})
	}, service, cancellation),
	gateway.Unary(ServiceName, "revisit", func(inv *gateway.Invocation, a sessionIDArgs) (gateway.Void, error) {
		if err := abortedSignal(inv.Signal); err != nil {
			return gateway.Void{}, err
		}
		return gateway.Void{}, forgeOf(inv).followingPanels(session.SessionID(a.SessionID), func(panel *SessionPanel) error {
			panel.Revisit()
			return nil
		})
	}, service, cancellation),
	gateway.Unary(ServiceName, "localDiff", func(inv *gateway.Invocation, a sessionLocalDiffArgs) (ForgeLocalDiff, error) {
		return forgeOf(inv).LocalDiff(inv.Signal, a.Session, a.Scope)
	}, service, cancellation),
	gateway.Unary(ServiceName, "localCommits", func(inv *gateway.Invocation, a sessionLocalCommitsArgs) (ForgeLocalCommits, error) {
		return forgeOf(inv).LocalCommits(inv.Signal, a.Session, a.Head, a.Base)
	}, service, cancellation),
	gateway.Unary(ServiceName, "localText", func(inv *gateway.Invocation, a sessionLocalTextArgs) (string, error) {
		return forgeOf(inv).LocalText(inv.Signal, a.Session, a.Scope, a.Path)
	}, service, cancellation),
	gateway.Unary(ServiceName, "localWrite", func(inv *gateway.Invocation, a sessionLocalWriteArgs) (ForgeLocalWriteResult, error) {
		return forgeOf(inv).LocalWrite(inv.Signal, a.Session, a.Write)
	}, service, cancellation),
	gateway.Unary(ServiceName, "changeRequestChecks", func(inv *gateway.Invocation, a sessionURLHeadArgs) (forge.ChangeRequestSnapshot, error) {
		target, err := forgeOf(inv).bound(a.Session, a.URL)
		if err != nil {
			return forge.ChangeRequestSnapshot{}, err
		}
		return forgeOf(inv).readChecks(target.ref, a.HeadSha, inv.Signal, func() {
			_, _ = forgeOf(inv).bound(a.Session, a.URL)
		})
	}, service, cancellation),
	gateway.Unary(ServiceName, "changeRequestCommits", func(inv *gateway.Invocation, a sessionURLArgs) (*forge.ForgeCommitList, error) {
		target, err := forgeOf(inv).bound(a.Session, a.URL)
		if err != nil {
			return nil, err
		}
		return forgeOf(inv).commitsOf(target.ref, inv.Signal)
	}, service, cancellation),
	gateway.Unary(ServiceName, "changeRequestDiff", func(inv *gateway.Invocation, a sessionCommitRangeArgs) (ForgeChangeRequestDiff, error) {
		target, err := forgeOf(inv).bound(a.Session, a.URL)
		if err != nil {
			return ForgeChangeRequestDiff{}, err
		}
		return forgeOf(inv).readDiff(target, a.Commits, inv.Signal, func(branch, headSha string) (int, bool, error) {
			git, err := GitIn(forgeOf(inv).ctx, forgeOf(inv).config.GitConfig, a.Session, forgeOf(inv).workingDirectory().Get(a.Session), inv.Signal, nil)
			if err != nil {
				return 0, false, nil
			}
			ahead, err := AheadOf(git, branch, headSha)
			if err != nil || ahead == nil {
				return 0, false, nil
			}
			return *ahead, true, nil
		})
	}, service, cancellation),
	gateway.Unary(ServiceName, "changeRequestText", func(inv *gateway.Invocation, a sessionTextArgs) (string, error) {
		target, err := forgeOf(inv).bound(a.Session, a.URL)
		if err != nil {
			return "", err
		}
		text, err := forgeOf(inv).forgeService().FileText(inv.Signal, target.ref, a.Commit, a.Path)
		if err != nil {
			return "", err
		}
		if text.Failure != nil {
			return "", readError(*text.Failure)
		}
		return text.Value, nil
	}, service, cancellation),
	gateway.Stream(ServiceName, "extensions", func(inv *gateway.Invocation, _ struct{}, yield func(ForgeExtensionState) error) error {
		for lenses := range forgeOf(inv).lenses.Follow(inv.Signal) {
			if err := yield(ForgeExtensionState{Lenses: lenses, MaxAnnotationsPerFile: int(forgeOf(inv).config.MaxAnnotationsPerFile)}); err != nil {
				return err
			}
		}
		return nil
	}, service, cancellation),
	gateway.Stream(ServiceName, "changesLens", func(inv *gateway.Invocation, a sessionLensArgs, yield func(ForgeLensFrame) error) error {
		return forgeOf(inv).ChangesLens(inv.Signal, a.Session, a.Request, yield)
	}, service, cancellation),
	gateway.Unary(ServiceName, "changeRequestViewed", func(inv *gateway.Invocation, a sessionURLHeadFreshArgs) (*forge.ForgeViewedFiles, error) {
		target, err := forgeOf(inv).bound(a.Session, a.URL)
		if err != nil {
			return nil, err
		}
		return forgeOf(inv).readViewed(target.ref, a.HeadSha, a.Fresh, inv.Signal)
	}, service, cancellation),
	gateway.Unary(ServiceName, "setFileViewed", func(inv *gateway.Invocation, a sessionViewedArgs) (gateway.Void, error) {
		target, err := forgeOf(inv).bound(a.Session, a.URL)
		if err != nil {
			return gateway.Void{}, err
		}
		return gateway.Void{}, forgeOf(inv).writeViewed(target.ref, a.Request, inv.Signal)
	}, service, cancellation),
	gateway.Unary(ServiceName, "changeRequestReview", func(inv *gateway.Invocation, a sessionURLHeadFreshArgs) (forge.ForgeReviewData, error) {
		target, err := forgeOf(inv).bound(a.Session, a.URL)
		if err != nil {
			return forge.ForgeReviewData{}, err
		}
		return forgeOf(inv).readThreads(target, a.HeadSha, a.Fresh, inv.Signal)
	}, service, cancellation),
	gateway.Unary(ServiceName, "submitReview", func(inv *gateway.Invocation, a sessionReviewRequestArgs) (forge.ForgeReviewResult, error) {
		target, err := forgeOf(inv).bound(a.Session, a.URL)
		if err != nil {
			return forge.ForgeReviewResult{}, err
		}
		return forgeOf(inv).publishReview(target.ref, a.Request, inv.Signal)
	}, service, cancellation),
	gateway.Unary(ServiceName, "changeRequestReviewWrite", func(inv *gateway.Invocation, a sessionReviewWriteArgs) (forge.ForgeReviewWriteResult, error) {
		target, err := forgeOf(inv).bound(a.Session, a.URL)
		if err != nil {
			return forge.ForgeReviewWriteResult{}, err
		}
		return forgeOf(inv).writeThreads(target.ref, a.Write, inv.Signal)
	}, service, cancellation),
	gateway.Unary(ServiceName, "markReady", func(inv *gateway.Invocation, a sessionURLArgs) (gateway.Void, error) {
		if err := abortedSignal(inv.Signal); err != nil {
			return gateway.Void{}, err
		}
		target, err := forgeOf(inv).bound(a.Session, a.URL)
		if err != nil {
			return gateway.Void{}, err
		}
		failure, err := forgeOf(inv).forgeService().MarkReady(inv.Signal, target.ref)
		if err != nil {
			return gateway.Void{}, err
		}
		if failure != nil {
			return gateway.Void{}, actionError(failure)
		}
		return gateway.Void{}, nil
	}, service, cancellation),
	gateway.Unary(ServiceName, "merge", func(inv *gateway.Invocation, a sessionMergeArgs) (gateway.Void, error) {
		return gateway.Void{}, forgeOf(inv).merge(inv.Signal, a.Session, a.URL, a.Method, a.HeadSha)
	}, service, cancellation),
	gateway.Unary(ServiceName, "setAutoMerge", func(inv *gateway.Invocation, a sessionAutoMergeArgs) (gateway.Void, error) {
		return gateway.Void{}, forgeOf(inv).setAutoMerge(inv.Signal, a.Session, a.URL, a.Request)
	}, service, cancellation),
	gateway.Unary(ServiceName, "rerunChecks", func(inv *gateway.Invocation, a sessionRerunArgs) (gateway.Void, error) {
		return gateway.Void{}, forgeOf(inv).rerunChecks(inv.Signal, a.Session, a.URL, a.Request)
	}, service, cancellation),
	gateway.Unary(ServiceName, "requestReviews", func(inv *gateway.Invocation, a sessionReviewersArgs) (gateway.Void, error) {
		target, err := forgeOf(inv).bound(a.Session, a.URL)
		if err != nil {
			return gateway.Void{}, err
		}
		return gateway.Void{}, forgeOf(inv).askReviews(target.ref, a.Reviewers, inv.Signal)
	}, service, cancellation),
	gateway.Unary(ServiceName, "reviewerCandidates", func(inv *gateway.Invocation, a sessionCandidateArgs) ([]forge.ForgeReviewerCandidate, error) {
		target, err := forgeOf(inv).bound(a.Session, a.URL)
		if err != nil {
			return nil, err
		}
		return forgeOf(inv).candidatesOf(target.ref, a.Query, inv.Signal)
	}, service, cancellation),
	gateway.Unary(ServiceName, "updateBranch", func(inv *gateway.Invocation, a sessionBranchUpdateArgs) (gateway.Void, error) {
		return gateway.Void{}, forgeOf(inv).updateBranch(inv.Signal, a.Session, a.URL, a.Method, a.HeadSha)
	}, service, cancellation),
	gateway.Unary(ServiceName, "requestWorktree", func(inv *gateway.Invocation, a sessionWorktreeArgs) (gateway.Void, error) {
		return gateway.Void{}, forgeOf(inv).RequestWorktree(inv.Signal, a.Session, a.From, a.Name)
	}, service, cancellation),
	gateway.Unary(ServiceName, "cancelWorktree", func(inv *gateway.Invocation, a sessionArgs) (gateway.Void, error) {
		return gateway.Void{}, forgeOf(inv).CancelWorktree(inv.Signal, a.Session)
	}, service, cancellation),
	gateway.Unary(ServiceName, "stopCreation", func(inv *gateway.Invocation, a sessionArgs) (gateway.Void, error) {
		if err := abortedSignal(inv.Signal); err != nil {
			return gateway.Void{}, err
		}
		forgeOf(inv).creations.Stop(a.Session)
		return gateway.Void{}, nil
	}, service, cancellation),
	gateway.Unary(ServiceName, "retryWorktree", func(inv *gateway.Invocation, a sessionRetryArgs) (gateway.Void, error) {
		if err := abortedSignal(inv.Signal); err != nil {
			return gateway.Void{}, err
		}
		if !forgeOf(inv).creations.Retry(a.Session, a.Fetch) {
			return gateway.Void{}, remoteError("forgePanel/not-waiting", "No message waits for another attempt at the worktree")
		}
		return gateway.Void{}, nil
	}, service, cancellation),
	gateway.Unary(ServiceName, "restoreWorktree", func(inv *gateway.Invocation, a sessionArgs) (gateway.Void, error) {
		return gateway.Void{}, forgeOf(inv).RestoreWorktree(inv.Signal, a.Session)
	}, service, cancellation),
	gateway.Unary(ServiceName, "continueInProject", func(inv *gateway.Invocation, a sessionArgs) (gateway.Void, error) {
		return gateway.Void{}, forgeOf(inv).ContinueInProject(inv.Signal, a.Session)
	}, service, cancellation),
}

func init() { gateway.Declare(PackageName, forgeMethods...) }
