// Port of DSH packages/experimental/forge-github/src/review-writes.ts.
//
// GitHub writes to review threads and the pending review through GraphQL
// mutations, each after a check of the head.

package forgegithub

import (
	"context"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// checkedPull selects the pull request fields every write checks.
const checkedPull = "id headRefOid reviews(states: PENDING, first: 100) { nodes { id viewerDidAuthor } }"

// writeCheckQuery reads the pull request, its head, and the signed-in user's
// pending review.
const writeCheckQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) { pullRequest(number: $number) { ` + checkedPull + ` } }
}`

// writeTargetCheckQuery reads the same check plus the pull request that holds
// the thread or comment target.
const writeTargetCheckQuery = `query($owner: String!, $name: String!, $number: Int!, $target: ID!) {
  repository(owner: $owner, name: $name) { pullRequest(number: $number) { ` + checkedPull + ` } }
  target: node(id: $target) { ... on PullRequestReviewThread { pullRequest { id } } ... on PullRequestReviewComment { pullRequest { id } } }
}`

// addReviewMutation starts a pending review at a commit, with the line threads
// of `threads`.
const addReviewMutation = `mutation($pull: ID!, $commit: GitObjectID!, $threads: [DraftPullRequestReviewThread]) {
  addPullRequestReview(input: { pullRequestId: $pull, commitOID: $commit, threads: $threads }) { pullRequestReview { id } }
}`

// addThreadMutation adds one line thread to a pending review.
const addThreadMutation = `mutation($review: ID!, $path: String!, $body: String!, $line: Int!, $side: DiffSide!, $startLine: Int, $startSide: DiffSide) {
  addPullRequestReviewThread(input: {
    pullRequestReviewId: $review, path: $path, body: $body, line: $line, side: $side, startLine: $startLine, startSide: $startSide
  }) { thread { id } }
}`

// replyMutation replies to a thread, inside the pending review `review` when it
// is set.
const replyMutation = `mutation($thread: ID!, $body: String!, $review: ID) {
  addPullRequestReviewThreadReply(input: { pullRequestReviewThreadId: $thread, body: $body, pullRequestReviewId: $review }) { comment { id } }
}`

// resolveMutation marks a thread resolved.
const resolveMutation = "mutation($thread: ID!) { resolveReviewThread(input: { threadId: $thread }) { thread { id } } }"

// unresolveMutation marks a thread unresolved.
const unresolveMutation = "mutation($thread: ID!) { unresolveReviewThread(input: { threadId: $thread }) { thread { id } } }"

// editCommentMutation replaces the text of a review comment.
const editCommentMutation = `mutation($comment: ID!, $body: String!) {
  updatePullRequestReviewComment(input: { pullRequestReviewCommentId: $comment, body: $body }) { pullRequestReviewComment { id } }
}`

// deleteCommentMutation deletes a review comment.
const deleteCommentMutation = "mutation($comment: ID!) { deletePullRequestReviewComment(input: { id: $comment }) { clientMutationId } }"

// submitReviewMutation submits a pending review with a decision and summary.
const submitReviewMutation = `mutation($review: ID!, $event: PullRequestReviewEvent!, $body: String) {
  submitPullRequestReview(input: { pullRequestReviewId: $review, event: $event, body: $body }) { pullRequestReview { id } }
}`

// deleteReviewMutation deletes a pending review with its comments.
const deleteReviewMutation = "mutation($review: ID!) { deletePullRequestReview(input: { pullRequestReviewId: $review }) { pullRequestReview { id } } }"

// writeCheck is the validated preflight answer of one review write.
type writeCheck struct {
	PullID        string
	HeadRefOid    string
	PendingReview *string
	TargetPullID  *string
}

// writeGitHubReview writes to the review threads or the pending review of a
// pull request.
func writeGitHubReview(read GraphqlReader, gh GhRunner, ref forge.ChangeRequestRef, write forge.ForgeReviewWrite, signal context.Context) (forge.ForgeReviewWriteResult, error) {
	repository, err := CheckedRepository(ref)
	if err != nil {
		return forge.ForgeReviewWriteResult{}, err
	}
	target, ok := writeTargetOf(write)
	if !ok {
		return forge.ForgeReviewWriteResult{Code: "failed", Message: "unexpected review write kind"}, nil
	}
	query := writeCheckQuery
	args := []string{"api", "graphql", "--hostname", repository.Host, "-f", "query=" + query,
		"-f", "owner=" + repository.Owner, "-f", "name=" + repository.Name, "-F", "number=" + itoa(ref.Number)}
	if target != "" {
		query = writeTargetCheckQuery
		args = []string{"api", "graphql", "--hostname", repository.Host, "-f", "query=" + query,
			"-f", "owner=" + repository.Owner, "-f", "name=" + repository.Name, "-F", "number=" + itoa(ref.Number),
			"-f", "target=" + target}
	}
	body, failure, readErr := read(signal, args)
	if readErr != nil {
		return forge.ForgeReviewWriteResult{}, readErr
	}
	if failure != nil {
		return forge.ForgeReviewWriteResult{Code: "failed", Message: failure.Message}, nil
	}
	checked, ok := decodeWriteCheck(body)
	if !ok {
		return forge.ForgeReviewWriteResult{Code: "failed", Message: "unexpected GitHub response to the pull request check"}, nil
	}
	if !equalFold(checked.HeadRefOid, write.HeadSha) {
		return forge.ForgeReviewWriteResult{Code: "stale",
			Message: "the pull request head moved from " + write.HeadSha + " to " + checked.HeadRefOid}, nil
	}
	if target != "" && (checked.TargetPullID == nil || *checked.TargetPullID != checked.PullID) {
		return forge.ForgeReviewWriteResult{Code: "failed",
			Message: target + " is not a review thread or comment of pull request " + itoa(ref.Number)}, nil
	}
	if signal.Err() != nil {
		return forge.ForgeReviewWriteResult{}, abortError(signal)
	}
	send := func(mutation GraphqlMutation) MutationResult {
		sent, sendErr := SendMutation(gh, repository.Host, mutation, signal)
		if sendErr != nil {
			return MutationResult{Code: "unknown", Message: sendErr.Error()}
		}
		return sent
	}
	done := func(sent MutationResult) forge.ForgeReviewWriteResult {
		if sent.OK {
			return forge.ForgeReviewWriteResult{OK: true}
		}
		return forge.ForgeReviewWriteResult{Code: sent.Code, Message: sent.Message}
	}
	startPending := func() (string, *forge.ForgeReviewWriteResult) {
		if checked.PendingReview != nil {
			return *checked.PendingReview, nil
		}
		sent := send(GraphqlMutation{Query: addReviewMutation, Field: "addPullRequestReview",
			Variables: newOrderedObject().Set("pull", checked.PullID).Set("commit", write.HeadSha).Set("threads", nil)})
		if !sent.OK {
			result := done(sent)
			return "", &result
		}
		review, ok := asObject(sent.Payload)
		if ok {
			entry, ok := asObject(review["pullRequestReview"])
			if ok {
				if id, ok := asString(entry["id"]); ok {
					return id, nil
				}
			}
		}
		return "", &forge.ForgeReviewWriteResult{Code: "unknown",
			Message: "unexpected GitHub response to starting a pending review"}
	}
	switch write.Kind {
	case forge.ReviewWriteReply:
		if !write.Pending && checked.PendingReview != nil {
			return forge.ForgeReviewWriteResult{Code: "failed",
				Message: "GitHub adds a reply to the pending review while one exists; submit or discard it first"}, nil
		}
		reviewID := any(nil)
		if write.Pending {
			id, failure := startPending()
			if failure != nil {
				return *failure, nil
			}
			reviewID = id
		}
		return done(send(GraphqlMutation{Query: replyMutation, Field: "addPullRequestReviewThreadReply",
			Variables: newOrderedObject().Set("thread", string(write.Thread)).Set("body", write.Body).Set("review", reviewID)})), nil
	case forge.ReviewWriteResolve:
		mutation := GraphqlMutation{Query: unresolveMutation, Field: "unresolveReviewThread",
			Variables: newOrderedObject().Set("thread", string(write.Thread))}
		if write.Resolved {
			mutation = GraphqlMutation{Query: resolveMutation, Field: "resolveReviewThread",
				Variables: newOrderedObject().Set("thread", string(write.Thread))}
		}
		return done(send(mutation)), nil
	case forge.ReviewWriteEditComment:
		return done(send(GraphqlMutation{Query: editCommentMutation, Field: "updatePullRequestReviewComment",
			Variables: newOrderedObject().Set("comment", string(write.Comment)).Set("body", write.Body)})), nil
	case forge.ReviewWriteDeleteComment:
		return done(send(GraphqlMutation{Query: deleteCommentMutation, Field: "deletePullRequestReviewComment",
			Variables: newOrderedObject().Set("comment", string(write.Comment))})), nil
	case forge.ReviewWriteAddPending:
		if write.Line == nil {
			return forge.ForgeReviewWriteResult{Code: "failed", Message: "The pending review comment is missing"}, nil
		}
		thread := draftThreadOf(*write.Line)
		if checked.PendingReview == nil {
			return done(send(GraphqlMutation{Query: addReviewMutation, Field: "addPullRequestReview",
				Variables: newOrderedObject().Set("pull", checked.PullID).Set("commit", write.HeadSha).
					Set("threads", []any{thread})})), nil
		}
		variables := newOrderedObject().Set("review", *checked.PendingReview)
		for _, key := range thread.keys {
			variables.Set(key, thread.values[key])
		}
		return done(send(GraphqlMutation{Query: addThreadMutation, Field: "addPullRequestReviewThread",
			Variables: variables})), nil
	case forge.ReviewWriteSubmitPending:
		if checked.PendingReview == nil || *checked.PendingReview != string(write.Review) {
			return missingReview(write.Review), nil
		}
		summary := write.Summary
		if summary == "" {
			summary = write.Body
		}
		return done(send(GraphqlMutation{Query: submitReviewMutation, Field: "submitPullRequestReview",
			Variables: newOrderedObject().Set("review", string(write.Review)).
				Set("event", writeReviewEvents[write.Event]).Set("body", summary)})), nil
	case forge.ReviewWriteDiscardPending:
		if checked.PendingReview == nil || *checked.PendingReview != string(write.Review) {
			return missingReview(write.Review), nil
		}
		return done(send(GraphqlMutation{Query: deleteReviewMutation, Field: "deletePullRequestReview",
			Variables: newOrderedObject().Set("review", string(write.Review))})), nil
	}
	return forge.ForgeReviewWriteResult{Code: "failed", Message: "unexpected review write kind"}, nil
}

// writeReviewEvents maps a review write's event to GitHub's.
var writeReviewEvents = map[forge.ForgeReviewEvent]string{
	forge.ReviewEventComment: "COMMENT", forge.ReviewEventApprove: "APPROVE",
	forge.ReviewEventRequestChanges: "REQUEST_CHANGES",
}

// writeTargetOf names the thread or comment a write changes, or "" for a write
// to the pull request's pending review.
func writeTargetOf(write forge.ForgeReviewWrite) (string, bool) {
	switch write.Kind {
	case forge.ReviewWriteReply, forge.ReviewWriteResolve:
		return string(write.Thread), true
	case forge.ReviewWriteEditComment, forge.ReviewWriteDeleteComment:
		return string(write.Comment), true
	case forge.ReviewWriteAddPending, forge.ReviewWriteSubmitPending, forge.ReviewWriteDiscardPending:
		return "", true
	}
	return "", false
}

// draftThreadOf builds the fields of a line thread in a pending review.
func draftThreadOf(comment forge.ForgeLineComment) *orderedObject {
	side := "RIGHT"
	if comment.Side == "L" {
		side = "LEFT"
	}
	thread := newOrderedObject().Set("path", comment.Path).Set("body", comment.Body).Set("line", comment.EndLine).Set("side", side)
	if comment.StartLine == comment.EndLine {
		thread.Set("startLine", nil).Set("startSide", nil)
	} else {
		thread.Set("startLine", comment.StartLine).Set("startSide", side)
	}
	return thread
}

// missingReview reports a pending review that is no longer the viewer's.
func missingReview(review forge.ForgeReviewID) forge.ForgeReviewWriteResult {
	return forge.ForgeReviewWriteResult{Code: "failed",
		Message: "the pending review " + string(review) + " is no longer the signed-in user's pending review"}
}

// decodeWriteCheck validates the write check's answer.
func decodeWriteCheck(body any) (writeCheck, bool) {
	object, ok := asObject(body)
	if !ok {
		return writeCheck{}, false
	}
	data, ok := asObject(object["data"])
	if !ok {
		return writeCheck{}, false
	}
	repository, ok := asObject(data["repository"])
	if !ok {
		return writeCheck{}, false
	}
	pull, ok := asObject(repository["pullRequest"])
	if !ok {
		return writeCheck{}, false
	}
	checked := writeCheck{}
	if checked.PullID, ok = asString(pull["id"]); !ok {
		return writeCheck{}, false
	}
	if checked.HeadRefOid, ok = asString(pull["headRefOid"]); !ok {
		return writeCheck{}, false
	}
	reviews, ok := asObject(pull["reviews"])
	if !ok {
		return writeCheck{}, false
	}
	rawNodes, ok := asArray(reviews["nodes"])
	if !ok {
		return writeCheck{}, false
	}
	for _, raw := range rawNodes {
		node, ok := asObject(raw)
		if !ok {
			return writeCheck{}, false
		}
		id, ok := asString(node["id"])
		if !ok {
			return writeCheck{}, false
		}
		authored, ok := asBool(node["viewerDidAuthor"])
		if !ok {
			return writeCheck{}, false
		}
		if authored && checked.PendingReview == nil {
			checked.PendingReview = &id
		}
	}
	if rawTarget, exists := object["target"]; exists && rawTarget != nil {
		target, ok := asObject(rawTarget)
		if !ok {
			return writeCheck{}, false
		}
		if rawPull, exists := target["pullRequest"]; exists && rawPull != nil {
			entry, ok := asObject(rawPull)
			if !ok {
				return writeCheck{}, false
			}
			id, ok := asString(entry["id"])
			if !ok {
				return writeCheck{}, false
			}
			checked.TargetPullID = &id
		}
	}
	return checked, true
}
