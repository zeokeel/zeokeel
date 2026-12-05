// Port of DSH packages/experimental/forge-gitlab/src/writes.ts.
//
// GitLab writes to merge request discussions and draft notes, each after a check
// of the head.

package forgegitlab

import (
	"context"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// VersionFiles reads the changed files of one diff version by their path on
// either side; the second result is false when GitLab does not list them.
type VersionFiles func(version int) (map[string]VersionFile, bool, error)

// reviewerStates is the review state GitLab records for a reviewer who publishes
// with a decision; an approval records its own.
var reviewerStates = map[forge.ForgeReviewEvent]string{
	forge.ReviewEventComment:        "reviewed",
	forge.ReviewEventRequestChanges: "requested_changes",
	forge.ReviewEventApprove:        "",
}

// writer sends the writes of one merge request, each once.
type writer struct {
	ctx   context.Context
	api   *GitLabApi
	ref   forge.ChangeRequestRef
	files VersionFiles
}

// refusal is a failed review write.
func refusal(failure *forge.ForgeActionFailure) forge.ForgeReviewWriteResult {
	if failure == nil {
		return forge.ForgeReviewWriteResult{OK: false, Code: string(forge.ActionFailed)}
	}
	code := string(failure.Code)
	// DSH reports missing credentials as a refusal of the write, whose result
	// codes are the review write codes.
	if code == string(forge.ActionUnauthenticated) {
		code = string(forge.ActionFailed)
	}
	return forge.ForgeReviewWriteResult{OK: false, Code: code, Message: failure.Message}
}

// version is the newest diff version once it is at headSha, else `stale` or why
// it could not be read.
func (w *writer) version(headSha string) (DiffVersion, *forge.ForgeReviewWriteResult) {
	version, failure, err := NewestVersion(w.ctx, w.api, w.ref, headSha)
	if err != nil {
		// A cancelled read fails the write as an unexpected failure; DSH rejects
		// the write itself, which the provider reports with the abort cause.
		refused := forge.ForgeReviewWriteResult{OK: false, Code: string(forge.ActionFailed), Message: err.Error()}
		return DiffVersion{}, &refused
	}
	if failure == nil {
		return version, nil
	}
	code := forge.ActionFailed
	if failure.Code == forge.FailureStale {
		code = forge.ActionStale
	}
	refused := forge.ForgeReviewWriteResult{OK: false, Code: string(code), Message: failure.Message}
	return DiffVersion{}, &refused
}

// send sends one REST write, with body as JSON on stdin when it is given.
func (w *writer) send(method, path string, body map[string]any) WriteResult {
	mrPath, err := MergeRequestPath(w.ref)
	if err != nil {
		return WriteResult{Failure: &forge.ForgeActionFailure{Code: forge.ActionFailed, Message: err.Error()}}
	}
	args := []string{"-X", method, mrPath + path}
	if body == nil {
		return w.api.Write(w.ctx, w.ref.Repository.Host, args, nil)
	}
	input := jsonCompact(body)
	args = append(args, "--input", "-", "-H", "Content-Type: application/json")
	return w.api.Write(w.ctx, w.ref.Repository.Host, args, &input)
}

// drafts is the ids of the signed-in user's draft notes, which GitLab lists at
// once.
func (w *writer) drafts() ([]int, *forge.ForgeReviewWriteResult) {
	mrPath, err := MergeRequestPath(w.ref)
	if err != nil {
		refused := refusal(&forge.ForgeActionFailure{Code: forge.ActionFailed, Message: err.Error()})
		return nil, &refused
	}
	read := w.api.Rest(w.ctx, w.ref.Repository.Host, mrPath+"/draft_notes")
	if read.Err != nil {
		refused := refusal(&forge.ForgeActionFailure{Code: forge.ActionFailed, Message: read.Err.Error()})
		return nil, &refused
	}
	if !read.OK {
		refused := refusal(&forge.ForgeActionFailure{Code: forge.ActionFailed, Message: read.Failure.Message})
		return nil, &refused
	}
	values, ok := read.Body.([]any)
	if !ok {
		refused := refusal(&forge.ForgeActionFailure{Code: forge.ActionFailed, Message: "unexpected GitLab response to the draft note read"})
		return nil, &refused
	}
	ids := make([]int, 0, len(values))
	for _, entry := range values {
		record, ok := asObject(entry)
		if !ok {
			refused := refusal(&forge.ForgeActionFailure{Code: forge.ActionFailed, Message: "unexpected GitLab response to the draft note read"})
			return nil, &refused
		}
		id, ok := record.requiredInteger("id")
		if !ok {
			refused := refusal(&forge.ForgeActionFailure{Code: forge.ActionFailed, Message: "unexpected GitLab response to the draft note read"})
			return nil, &refused
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// position is the position of a comment on the lines of version, or a refusal
// when GitLab could not place it.
func (w *writer) position(version DiffVersion, comment forge.ForgeLineComment) (map[string]any, *forge.ForgeReviewWriteResult) {
	files, ok, err := w.files(version.ID)
	if err != nil {
		refused := refusal(&forge.ForgeActionFailure{Code: forge.ActionFailed, Message: err.Error()})
		return nil, &refused
	}
	if !ok {
		refused := refusal(&forge.ForgeActionFailure{Code: forge.ActionFailed,
			Message: "GitLab did not list the changed files of the merge request"})
		return nil, &refused
	}
	var placed map[string]any
	if file, present := files[comment.Path]; present {
		placed = TextPosition(PositionVersion{Base: version.BaseCommitSha, Start: version.StartCommitSha, Head: version.HeadCommitSha}, file, comment)
	}
	if placed != nil {
		return placed, nil
	}
	refused := refusal(&forge.ForgeActionFailure{Code: forge.ActionFailed,
		Message: "merge request " + jsInt(w.ref.Number) + " does not change lines " + jsInt(comment.StartLine) + "-" +
			jsInt(comment.EndLine) + " of " + comment.Path + " on that side"})
	return nil, &refused
}

// approve approves at headSha unless the signed-in user already approved;
// GitLab refuses an approval with HTTP 409 once the head is another commit, and
// answers a second approval with HTTP 401, which this check avoids.
func (w *writer) approve(headSha string) *forge.ForgeReviewWriteResult {
	mrPath, err := MergeRequestPath(w.ref)
	if err != nil {
		refused := refusal(&forge.ForgeActionFailure{Code: forge.ActionFailed, Message: err.Error()})
		return &refused
	}
	read := w.api.Rest(w.ctx, w.ref.Repository.Host, mrPath+"/approvals")
	var approved *bool
	if read.Err != nil {
		refused := refusal(&forge.ForgeActionFailure{Code: forge.ActionFailed, Message: read.Err.Error()})
		return &refused
	}
	if read.OK {
		if record, ok := asObject(read.Body); ok {
			if value, ok := record.requiredBoolean("user_has_approved"); ok {
				approved = &value
			}
		}
	}
	if approved == nil {
		message := "unexpected GitLab response to the approval read"
		if !read.OK {
			message = read.Failure.Message
		}
		refused := refusal(&forge.ForgeActionFailure{Code: forge.ActionFailed, Message: message})
		return &refused
	}
	if *approved {
		return nil
	}
	written := w.send("POST", "/approve", map[string]any{"sha": headSha})
	if written.Err != nil {
		refused := refusal(&forge.ForgeActionFailure{Code: forge.ActionFailed, Message: written.Err.Error()})
		return &refused
	}
	if written.OK {
		return nil
	}
	if written.Status != nil && *written.Status == 409 {
		refused := refusal(&forge.ForgeActionFailure{Code: forge.ActionStale, Message: written.Failure.Message})
		return &refused
	}
	refused := refusal(written.Failure)
	return &refused
}

// discard deletes draft notes this provider created, keeping going past
// failures, since nobody else sees them. It returns the ids GitLab did not
// confirm deleting.
func (w *writer) discard(ids []int) []int {
	left := []int{}
	for _, id := range ids {
		written := w.send("DELETE", "/draft_notes/"+jsInt(id), nil)
		if !written.OK {
			left = append(left, id)
		}
	}
	return left
}

// rollBack deletes the draft notes of a review that stopped, and reports failure
// with any draft that may remain.
func (w *writer) rollBack(failure forge.ForgeReviewWriteResult, ids []int) forge.ForgeReviewWriteResult {
	left := w.discard(ids)
	if len(left) == 0 {
		return failure
	}
	noun := "comments"
	if len(left) == 1 {
		noun = "comment"
	}
	return forge.ForgeReviewWriteResult{OK: false, Code: string(forge.ActionUnknown),
		Message: failure.Message + "; " + jsInt(len(left)) + " pending " + noun + " of yours may remain on merge request " +
			jsInt(w.ref.Number) + ", so check its pending comments before you submit again"}
}

// WriteGitLabReview writes to the discussions or the draft notes of a merge
// request. The newest diff version is read first and the write is refused with
// `stale` once its head is another commit.
func WriteGitLabReview(ctx context.Context, api *GitLabApi, files VersionFiles, ref forge.ChangeRequestRef,
	write forge.ForgeReviewWrite) (forge.ForgeReviewWriteResult, error) {
	w := &writer{ctx: ctx, api: api, ref: ref, files: files}
	unknownTarget := refusal(&forge.ForgeActionFailure{Code: forge.ActionFailed,
		Message: "merge request " + jsInt(ref.Number) + " has no discussion or note with that id"})
	version, refused := w.version(write.HeadSha)
	if refused != nil {
		return *refused, nil
	}
	switch write.Kind {
	case forge.ReviewWriteReply:
		discussion, ok := DiscussionOf(write.Thread)
		if !ok {
			return unknownTarget, nil
		}
		var written WriteResult
		if write.Pending {
			written = w.send("POST", "/draft_notes", map[string]any{"note": write.Body, "in_reply_to_discussion_id": discussion})
		} else {
			written = w.send("POST", "/discussions/"+discussion+"/notes", map[string]any{"body": write.Body})
		}
		return doneWrite(written), nil
	case forge.ReviewWriteResolve:
		discussion, ok := DiscussionOf(write.Thread)
		if !ok {
			return unknownTarget, nil
		}
		return doneWrite(w.send("PUT", "/discussions/"+discussion, map[string]any{"resolved": write.Resolved})), nil
	case forge.ReviewWriteEditComment:
		draft, id, ok := NoteOf(write.Comment)
		if !ok {
			return unknownTarget, nil
		}
		if draft {
			return doneWrite(w.send("PUT", "/draft_notes/"+id, map[string]any{"note": write.Body})), nil
		}
		return doneWrite(w.send("PUT", "/notes/"+id, map[string]any{"body": write.Body})), nil
	case forge.ReviewWriteDeleteComment:
		draft, id, ok := NoteOf(write.Comment)
		if !ok {
			return unknownTarget, nil
		}
		if draft {
			return doneWrite(w.send("DELETE", "/draft_notes/"+id, nil)), nil
		}
		return doneWrite(w.send("DELETE", "/notes/"+id, nil)), nil
	case forge.ReviewWriteAddPending:
		if write.Line == nil {
			return unknownTarget, nil
		}
		placed, refused := w.position(version, *write.Line)
		if refused != nil {
			return *refused, nil
		}
		return doneWrite(w.send("POST", "/draft_notes", map[string]any{"note": write.Line.Body, "position": placed})), nil
	case forge.ReviewWriteSubmitPending:
		drafts, refused := pendingDrafts(w, write.Review)
		if refused != nil {
			return *refused, nil
		}
		_ = drafts
		if write.Event == forge.ReviewEventApprove {
			if refusal := w.approve(write.HeadSha); refusal != nil {
				return *refusal, nil
			}
		}
		return doneWrite(publish(w, write.Event, write.Summary)), nil
	case forge.ReviewWriteDiscardPending:
		drafts, refused := pendingDrafts(w, write.Review)
		if refused != nil {
			return *refused, nil
		}
		for index, id := range drafts {
			deleted := w.send("DELETE", "/draft_notes/"+jsInt(id), nil)
			if !deleted.OK {
				failure := refusal(deleted.Failure)
				if index == 0 {
					return failure, nil
				}
				failure.Message = "GitLab deleted " + jsInt(index) + " of " + jsInt(len(drafts)) + " pending comments: " + failure.Message
				return failure, nil
			}
		}
		return forge.ForgeReviewWriteResult{OK: true}, nil
	}
	return forge.ForgeReviewWriteResult{OK: false, Code: string(forge.ActionFailed),
		Message: "forge-gitlab: unknown review write " + jsQuote(write.Kind)}, nil
}

// SubmitGitLabReview publishes one comment or one complete review on a merge
// request. The newest diff version is read first and the submission is refused
// with `stale` once its head is another commit; comment positions address its
// lines, and every position is found before anything is written.
func SubmitGitLabReview(ctx context.Context, api *GitLabApi, files VersionFiles, ref forge.ChangeRequestRef,
	request forge.ForgeReviewRequest) (forge.ForgeReviewResult, error) {
	w := &writer{ctx: ctx, api: api, ref: ref, files: files}
	url := "https://" + ref.Repository.Host + "/" + ref.Repository.Owner + "/" + ref.Repository.Name +
		"/-/merge_requests/" + jsInt(ref.Number)
	version, refused := w.version(request.HeadSha)
	if refused != nil {
		return forge.ForgeReviewResult{OK: false, Code: refused.Code, Message: refused.Message}, nil
	}
	if request.Kind == forge.ReviewRequestComment {
		if request.Comment == nil {
			return forge.ForgeReviewResult{OK: false, Code: string(forge.ActionFailed),
				Message: "forge-gitlab: a comment review needs a comment"}, nil
		}
		placed, refused := w.position(version, *request.Comment)
		if refused != nil {
			return forge.ForgeReviewResult{OK: false, Code: refused.Code, Message: refused.Message}, nil
		}
		started := w.send("POST", "/discussions", map[string]any{"body": request.Comment.Body, "position": placed})
		if !started.OK {
			failure := refusal(started.Failure)
			return forge.ForgeReviewResult{OK: false, Code: failure.Code, Message: failure.Message}, nil
		}
		number := 0
		if record, ok := asObject(started.Body); ok {
			if notes, ok := record.requiredArray("notes"); ok && len(notes) > 0 {
				if note, ok := asObject(notes[0]); ok {
					if id, ok := note.requiredInteger("id"); ok {
						number = id
					}
				}
			}
		}
		if number == 0 {
			return forge.ForgeReviewResult{OK: true, URL: url}, nil
		}
		return forge.ForgeReviewResult{OK: true, URL: url + "#note_" + jsInt(number)}, nil
	}
	existing, refused := w.drafts()
	if refused != nil {
		return forge.ForgeReviewResult{OK: false, Code: refused.Code, Message: refused.Message}, nil
	}
	if len(existing) > 0 {
		return forge.ForgeReviewResult{OK: false, Code: string(forge.ActionFailed),
			Message: "GitLab holds pending comments of yours on this merge request; submit or discard them first"}, nil
	}
	if request.Event == forge.ReviewEventComment && len(request.Comments) == 0 && jsTrimSpace(request.Body) == "" {
		return forge.ForgeReviewResult{OK: false, Code: string(forge.ActionFailed),
			Message: "A review without a decision needs a comment or a summary"}, nil
	}
	positions := make([]map[string]any, 0, len(request.Comments))
	for _, comment := range request.Comments {
		placed, refused := w.position(version, comment)
		if refused != nil {
			return forge.ForgeReviewResult{OK: false, Code: refused.Code, Message: refused.Message}, nil
		}
		positions = append(positions, placed)
	}
	written := make([]int, 0, len(request.Comments))
	for index, comment := range request.Comments {
		draft := w.send("POST", "/draft_notes", map[string]any{"note": comment.Body, "position": positions[index]})
		id := 0
		if draft.OK {
			if record, ok := asObject(draft.Body); ok {
				if value, ok := record.requiredInteger("id"); ok {
					id = value
				}
			}
		}
		if id == 0 {
			failure := refusal(&forge.ForgeActionFailure{Code: forge.ActionUnknown,
				Message: "unexpected GitLab response to a draft note"})
			if !draft.OK {
				failure = refusal(draft.Failure)
			}
			rolled := w.rollBack(failure, written)
			return forge.ForgeReviewResult{OK: false, Code: rolled.Code, Message: rolled.Message}, nil
		}
		written = append(written, id)
	}
	if request.Event == forge.ReviewEventApprove {
		if rejected := w.approve(request.HeadSha); rejected != nil {
			rolled := w.rollBack(*rejected, written)
			return forge.ForgeReviewResult{OK: false, Code: rolled.Code, Message: rolled.Message}, nil
		}
		if len(written) == 0 && jsTrimSpace(request.Body) == "" {
			return forge.ForgeReviewResult{OK: true, URL: url}, nil
		}
	}
	published := publish(w, request.Event, request.Body)
	if published.OK {
		return forge.ForgeReviewResult{OK: true, URL: url}, nil
	}
	if published.Failure.Code == forge.ActionUnknown {
		failure := refusal(published.Failure)
		return forge.ForgeReviewResult{OK: false, Code: failure.Code, Message: failure.Message}, nil
	}
	after := afterRefusedPublish(w, written, refusal(published.Failure))
	return forge.ForgeReviewResult{OK: false, Code: after.Code, Message: after.Message}, nil
}

// afterRefusedPublish settles a publication GitLab refused. GitLab can publish
// the draft notes before it refuses the summary or the review state, so the
// drafts are read again: when every draft remains, nothing was published and
// they are deleted; when one is gone, the comments may be public, so none is
// deleted and the outcome is reported for the user to check.
func afterRefusedPublish(w *writer, written []int, failure forge.ForgeReviewWriteResult) forge.ForgeReviewWriteResult {
	drafts, refused := w.drafts()
	if refused == nil {
		every := true
		for _, id := range written {
			found := false
			for _, kept := range drafts {
				if kept == id {
					found = true
					break
				}
			}
			if !found {
				every = false
				break
			}
		}
		if every {
			return w.rollBack(failure, written)
		}
	}
	return forge.ForgeReviewWriteResult{OK: false, Code: string(forge.ActionUnknown),
		Message: failure.Message + "; GitLab may have published the comments of this review, so check the merge request before you submit again"}
}

// pendingDrafts is the ids of the pending review's draft notes, or a refusal when
// review is not the user's pending review.
func pendingDrafts(w *writer, review forge.ForgeReviewID) ([]int, *forge.ForgeReviewWriteResult) {
	if review != DraftReview {
		refused := refusal(&forge.ForgeActionFailure{Code: forge.ActionFailed,
			Message: "the pending review " + string(review) + " is no longer the signed-in user's pending review"})
		return nil, &refused
	}
	drafts, refused := w.drafts()
	if refused != nil {
		return nil, refused
	}
	if len(drafts) == 0 {
		missing := refusal(&forge.ForgeActionFailure{Code: forge.ActionFailed,
			Message: "the pending review " + string(review) + " is no longer the signed-in user's pending review"})
		return nil, &missing
	}
	return drafts, nil
}

// publish publishes every draft note with an optional summary and the review
// state of event.
func publish(w *writer, event forge.ForgeReviewEvent, body string) WriteResult {
	payload := map[string]any{}
	if jsTrimSpace(body) != "" {
		payload["note"] = body
	}
	if state, ok := reviewerStates[event]; ok && state != "" {
		payload["reviewer_state"] = state
	}
	return w.send("POST", "/draft_notes/bulk_publish", payload)
}

// doneWrite is the result of one write that ends a review write.
func doneWrite(written WriteResult) forge.ForgeReviewWriteResult {
	if written.OK {
		return forge.ForgeReviewWriteResult{OK: true}
	}
	return refusal(written.Failure)
}
