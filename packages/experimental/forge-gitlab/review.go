// Port of DSH packages/experimental/forge-gitlab/src/review.ts.
//
// GitLab merge request discussions and the signed-in user's draft notes, mapped
// to forge review threads at one head commit.

package forgegitlab

import (
	"context"
	"regexp"
	"strings"
	"time"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// discussionsPage is the discussions per page; GitLab's REST and GraphQL
// maximum.
const discussionsPage = 100

// versionPage is the diff versions read to find the version an outdated thread's
// lines were last seen at.
const versionPage = 100

// DraftReview is the one pending review a GitLab user has per merge request:
// their draft notes, which GitLab publishes together and keeps without an
// identity of their own.
const DraftReview forge.ForgeReviewID = "draft-notes"

// draftPrefix is the prefix of the comment and thread ids of draft notes, which
// share no id space with published notes.
const draftPrefix = "draft-"

var (
	// commentIDPattern matches a note or draft note id this provider issued.
	commentIDPattern = regexp.MustCompile(`^(?:draft-)?[1-9][0-9]{0,17}$`)
	// discussionIDPattern matches a GitLab discussion id.
	discussionIDPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// DraftCommentID is the comment id of a draft note.
func DraftCommentID(id int) forge.ForgeCommentID {
	return forge.ForgeCommentID(draftPrefix + jsInt(id))
}

// draftThreadID is the thread id of a draft note that starts a thread; writes to
// it are refused, as GitLab has no discussion for it yet.
func draftThreadID(id int) forge.ForgeThreadID {
	return forge.ForgeThreadID(draftPrefix + jsInt(id))
}

// NoteOf reads a comment id. It returns whether the id names a draft note and
// the GitLab note id, or false for an id this provider never issued.
func NoteOf(id forge.ForgeCommentID) (bool, string, bool) {
	text := string(id)
	if !commentIDPattern.MatchString(text) {
		return false, "", false
	}
	draft := strings.HasPrefix(text, draftPrefix)
	if draft {
		return true, text[len(draftPrefix):], true
	}
	return false, text, true
}

// DiscussionOf reads a thread id, returning GitLab's discussion id or false for
// a draft note's thread or an id this provider never issued.
func DiscussionOf(id forge.ForgeThreadID) (string, bool) {
	text := string(id)
	if !discussionIDPattern.MatchString(text) {
		return "", false
	}
	return text, true
}

// reviewLine is one line of a line range.
type reviewLine struct {
	oldLine *int
	newLine *int
}

// reviewPosition is the position a published note or a draft note reports.
type reviewPosition struct {
	baseSha      *string
	headSha      *string
	positionType *string
	oldPath      *string
	newPath      *string
	oldLine      *int
	newLine      *int
	lineRange    *reviewLineRange
}

// reviewLineRange is a published note's line range.
type reviewLineRange struct {
	start reviewLine
	end   reviewLine
}

// reviewNote is one note of a discussion.
type reviewNote struct {
	id        int
	kind      *string
	body      string
	system    bool
	createdAt string
	resolved  *bool
	author    *reviewAuthor
	position  *reviewPosition
}

// reviewAuthor is the account of one note.
type reviewAuthor struct {
	username  string
	avatarURL *string
}

// reviewDiscussion is one discussion as GitLab lists it.
type reviewDiscussion struct {
	id    string
	notes []reviewNote
}

// reviewDraft is one draft note as GitLab lists it.
type reviewDraft struct {
	id           int
	discussionID *string
	note         string
	position     *reviewPosition
}

// ReviewLimits are the bounds of one review read.
type ReviewLimits struct {
	// MaxReviewThreads is the most threads one read returns.
	MaxReviewThreads int
	// MaxOutputBytes is the most JSON bytes of all discussion pages one read
	// keeps, and of the threads it returns.
	MaxOutputBytes int
	// MaxConcurrentRequests is the most outdated threads whose hunks are read
	// at once.
	MaxConcurrentRequests int
}

// PositionFile is one file of the diff a thread position was last seen in.
type PositionFile struct {
	// Version is the diff version at the position's head when GitLab still
	// keeps that version's files, nil otherwise.
	Version *int
	// BaseSha is the merge base the position's diff starts at.
	BaseSha string
	// HeadSha is the head the position's diff ends at.
	HeadSha string
	// OldPath is the path on the old side.
	OldPath string
	// NewPath is the path on the new side.
	NewPath string
}

// VersionFilePatch reads the unified patch of one file of a position's diff; the
// second result is false when it cannot be read.
type VersionFilePatch func(file PositionFile) (string, bool, error)

// rights is the signed-in user and what they may do with the threads of one
// merge request.
type rights struct {
	viewer    *reviewAuthor
	reviewer  bool
	comment   bool
	resolve   map[string]bool
	admin     map[string]bool
	truncated bool
}

// reviewNow is the clock of a read (`new Date().toISOString()`); DSH's spec
// freezes it with fake timers.
var reviewNow = func() time.Time { return time.Now() }

// isoNow is `new Date().toISOString()`.
func isoNow() string {
	return reviewNow().UTC().Format("2006-01-02T15:04:05.000") + "Z"
}

// parseReviewLine validates one line of a line range.
func parseReviewLine(value any) (reviewLine, bool) {
	record, ok := asObject(value)
	if !ok {
		return reviewLine{}, false
	}
	oldLine, ok := record.optionalInteger("old_line")
	if !ok {
		return reviewLine{}, false
	}
	newLine, ok := record.optionalInteger("new_line")
	if !ok {
		return reviewLine{}, false
	}
	return reviewLine{oldLine: oldLine, newLine: newLine}, true
}

// parseReviewPosition validates a position with the given required-ness of its
// commits: a published note names both, a draft note may name neither.
func parseReviewPosition(value any, commitsNullable bool) (reviewPosition, bool) {
	record, ok := asObject(value)
	if !ok {
		return reviewPosition{}, false
	}
	var base, head *string
	if commitsNullable {
		base, ok = record.nullableString("base_sha")
		if !ok {
			return reviewPosition{}, false
		}
		head, ok = record.nullableString("head_sha")
		if !ok {
			return reviewPosition{}, false
		}
	} else {
		baseText, ok := record.requiredString("base_sha")
		if !ok {
			return reviewPosition{}, false
		}
		base = &baseText
		headText, ok := record.requiredString("head_sha")
		if !ok {
			return reviewPosition{}, false
		}
		head = &headText
	}
	var positionType *string
	if commitsNullable {
		positionType, ok = record.nullableString("position_type")
	} else {
		kind, required := record.requiredString("position_type")
		if required {
			positionType = &kind
		}
		ok = required
	}
	if !ok {
		return reviewPosition{}, false
	}
	oldPath, ok := record.nullableString("old_path")
	if !ok {
		return reviewPosition{}, false
	}
	newPath, ok := record.nullableString("new_path")
	if !ok {
		return reviewPosition{}, false
	}
	oldLine, ok := record.optionalInteger("old_line")
	if !ok {
		return reviewPosition{}, false
	}
	newLine, ok := record.optionalInteger("new_line")
	if !ok {
		return reviewPosition{}, false
	}
	var lineRange *reviewLineRange
	rangeValue := record["line_range"]
	if rangeValue != nil {
		rangeRecord, ok := asObject(rangeValue)
		if !ok {
			return reviewPosition{}, false
		}
		start, ok := parseReviewLine(rangeRecord["start"])
		if !ok {
			return reviewPosition{}, false
		}
		end, ok := parseReviewLine(rangeRecord["end"])
		if !ok {
			return reviewPosition{}, false
		}
		lineRange = &reviewLineRange{start: start, end: end}
	}
	return reviewPosition{baseSha: base, headSha: head, positionType: positionType, oldPath: oldPath,
		newPath: newPath, oldLine: oldLine, newLine: newLine, lineRange: lineRange}, true
}

// parseReviewNote validates one note.
func parseReviewNote(value any) (reviewNote, bool) {
	record, ok := asObject(value)
	if !ok {
		return reviewNote{}, false
	}
	id, ok := record.requiredInteger("id")
	if !ok {
		return reviewNote{}, false
	}
	kind, ok := record.nullableString("type")
	if !ok {
		return reviewNote{}, false
	}
	body, ok := record.requiredString("body")
	if !ok {
		return reviewNote{}, false
	}
	system, ok := record.requiredBoolean("system")
	if !ok {
		return reviewNote{}, false
	}
	createdAt, ok := record.requiredString("created_at")
	if !ok {
		return reviewNote{}, false
	}
	resolved, ok := record.optionalBoolean("resolved")
	if !ok {
		return reviewNote{}, false
	}
	authorValue, present := record["author"]
	if !present {
		return reviewNote{}, false
	}
	var author *reviewAuthor
	if authorValue != nil {
		authorRecord, ok := asObject(authorValue)
		if !ok {
			return reviewNote{}, false
		}
		username, ok := authorRecord.requiredString("username")
		if !ok {
			return reviewNote{}, false
		}
		avatar, ok := authorRecord.nullableString("avatar_url")
		if !ok {
			return reviewNote{}, false
		}
		author = &reviewAuthor{username: username, avatarURL: avatar}
	}
	positionValue := record["position"]
	var position *reviewPosition
	if positionValue != nil {
		parsed, ok := parseReviewPosition(positionValue, false)
		if !ok {
			return reviewNote{}, false
		}
		position = &parsed
	}
	return reviewNote{id: id, kind: kind, body: body, system: system, createdAt: createdAt, resolved: resolved,
		author: author, position: position}, true
}

// parseReviewDiscussion validates one discussion.
func parseReviewDiscussion(value any) (reviewDiscussion, bool) {
	record, ok := asObject(value)
	if !ok {
		return reviewDiscussion{}, false
	}
	id, ok := record.requiredString("id")
	if !ok {
		return reviewDiscussion{}, false
	}
	nodes, ok := record.requiredArray("notes")
	if !ok {
		return reviewDiscussion{}, false
	}
	notes := make([]reviewNote, 0, len(nodes))
	for _, entry := range nodes {
		note, ok := parseReviewNote(entry)
		if !ok {
			return reviewDiscussion{}, false
		}
		notes = append(notes, note)
	}
	return reviewDiscussion{id: id, notes: notes}, true
}

// parseReviewDraft validates one draft note.
func parseReviewDraft(value any) (reviewDraft, bool) {
	record, ok := asObject(value)
	if !ok {
		return reviewDraft{}, false
	}
	id, ok := record.requiredInteger("id")
	if !ok {
		return reviewDraft{}, false
	}
	discussionID, ok := record.nullableString("discussion_id")
	if !ok {
		return reviewDraft{}, false
	}
	note, ok := record.requiredString("note")
	if !ok {
		return reviewDraft{}, false
	}
	positionValue := record["position"]
	var position *reviewPosition
	if positionValue != nil {
		parsed, ok := parseReviewPosition(positionValue, true)
		if !ok {
			return reviewDraft{}, false
		}
		position = &parsed
	}
	return reviewDraft{id: id, discussionID: discussionID, note: note, position: position}, true
}

// placement is where a thread is: its file, side, lines at the head and as last
// seen, and the hunk of an outdated thread.
type placement struct {
	Path     string
	Side     string
	Subject  string
	Current  *forge.ForgeAnchor
	Original *forge.ForgeAnchor
	DiffHunk *string
}

// ReadReviewThreads reads the review threads of a merge request at head commit
// `headSha`. Discussions are read in pages of 100 up to `MaxReviewThreads`
// threads, beside the signed-in user's draft notes, their approval, and GraphQL
// pages of the rights they hold on each discussion and note; the diff versions
// are read last, and the newest version must be at `headSha`, else the read is
// `stale`. A thread is a discussion whose first note is a diff note on a file.
func ReadReviewThreads(ctx context.Context, api *GitLabApi, ref forge.ChangeRequestRef, headSha string, limits ReviewLimits,
	filePatch VersionFilePatch) (forge.ForgeReviewData, *forge.ForgeFailure, error) {
	host := ref.Repository.Host
	unexpected := "unexpected GitLab response to the discussion read"
	path, err := MergeRequestPath(ref)
	if err != nil {
		return forge.ForgeReviewData{}, nil, err
	}
	discussions, truncated, failure, err := readDiscussions(ctx, api, ref, limits)
	if err != nil {
		return forge.ForgeReviewData{}, nil, err
	}
	if failure != nil {
		return forge.ForgeReviewData{}, failure, nil
	}
	listedDrafts := api.Rest(ctx, host, path+"/draft_notes")
	if listedDrafts.Err != nil {
		return forge.ForgeReviewData{}, nil, listedDrafts.Err
	}
	if !listedDrafts.OK {
		return forge.ForgeReviewData{}, listedDrafts.Failure, nil
	}
	drafts := []reviewDraft{}
	if draftValues, ok := listedDrafts.Body.([]any); ok {
		for _, entry := range draftValues {
			draft, ok := parseReviewDraft(entry)
			if !ok {
				return forge.ForgeReviewData{}, unavailable("unexpected GitLab response to the draft note read"), nil
			}
			drafts = append(drafts, draft)
		}
	} else {
		return forge.ForgeReviewData{}, unavailable("unexpected GitLab response to the draft note read"), nil
	}
	approvals := api.Rest(ctx, host, path+"/approvals")
	if approvals.Err != nil {
		return forge.ForgeReviewData{}, nil, approvals.Err
	}
	rightsState, failure, err := readRights(ctx, api, ref, limits)
	if err != nil {
		return forge.ForgeReviewData{}, nil, err
	}
	if failure != nil {
		return forge.ForgeReviewData{}, failure, nil
	}
	kept := discussions
	if len(kept) > limits.MaxReviewThreads {
		kept = kept[:limits.MaxReviewThreads]
	}
	versionsRead := api.Rest(ctx, host, path+"/versions?per_page="+jsInt(versionPage))
	if versionsRead.Err != nil {
		return forge.ForgeReviewData{}, nil, versionsRead.Err
	}
	if !versionsRead.OK {
		return forge.ForgeReviewData{}, versionsRead.Failure, nil
	}
	versionValues, ok := versionsRead.Body.([]any)
	if !ok {
		return forge.ForgeReviewData{}, unavailable(unexpected), nil
	}
	versionOf := map[string]*int{}
	newest := ""
	for _, entry := range versionValues {
		record, ok := asObject(entry)
		if !ok {
			return forge.ForgeReviewData{}, unavailable(unexpected), nil
		}
		id, ok := record.requiredInteger("id")
		if !ok {
			return forge.ForgeReviewData{}, unavailable(unexpected), nil
		}
		head, ok := record.requiredString("head_commit_sha")
		if !ok {
			return forge.ForgeReviewData{}, unavailable(unexpected), nil
		}
		state, ok := record.optionalString("state")
		if !ok {
			return forge.ForgeReviewData{}, unavailable(unexpected), nil
		}
		if newest == "" && len(versionValues) > 0 {
			newest = head
		}
		if state != nil && *state == "without_files" {
			versionOf[jsLower(head)] = nil
		} else {
			copied := id
			versionOf[jsLower(head)] = &copied
		}
	}
	if jsLower(newest) != jsLower(headSha) {
		shown := newest
		if shown == "" {
			shown = "no diff version"
		}
		return forge.ForgeReviewData{}, &forge.ForgeFailure{Code: forge.FailureStale,
			Message: "the merge request head moved from " + headSha + " to " + shown}, nil
	}
	versionAt := func(head string) *int {
		value, present := versionOf[jsLower(head)]
		if !present {
			return nil
		}
		return value
	}
	viewer := rightsState.viewer
	var author *forge.ForgeCommentAuthor
	if viewer != nil {
		author = &forge.ForgeCommentAuthor{Login: viewer.username, AvatarURL: AvatarURLOf(host, viewer.avatarURL), Bot: false}
	}
	readAt := isoNow()
	pending := func(draft reviewDraft) forge.ForgeReviewComment {
		return forge.ForgeReviewComment{ID: DraftCommentID(draft.id), Author: author, Body: draft.note, CreatedAt: readAt,
			Pending: true, URL: nil, ViewerCanEdit: true, ViewerCanDelete: true}
	}
	replies := map[string][]forge.ForgeReviewComment{}
	opened := []struct {
		draft    reviewDraft
		position reviewPosition
	}{}
	for _, draft := range drafts {
		position, ok := draftPosition(draft)
		if draft.discussionID != nil {
			replies[*draft.discussionID] = append(replies[*draft.discussionID], pending(draft))
			continue
		}
		if ok {
			opened = append(opened, struct {
				draft    reviewDraft
				position reviewPosition
			}{draft: draft, position: position})
		}
	}
	type source struct {
		position reviewPosition
		rest     forge.ForgeReviewThread
	}
	sources := make([]source, 0, len(kept)+len(opened))
	for _, discussion := range kept {
		first := discussion.notes[0]
		comments := []forge.ForgeReviewComment{}
		for _, note := range discussion.notes {
			if note.system {
				continue
			}
			comments = append(comments, commentOf(ref, note, rightsState.admin[tailOf(jsInt(note.id))]))
		}
		comments = append(comments, replies[discussion.id]...)
		resolved := first.resolved != nil && *first.resolved
		sources = append(sources, source{
			position: *first.position,
			rest: forge.ForgeReviewThread{
				ID: forge.ForgeThreadID(discussion.id), Resolved: resolved,
				ViewerCanReply: rightsState.comment, ViewerCanResolve: rightsState.resolve[tailOf(discussion.id)],
				Comments: comments,
			},
		})
	}
	for _, entry := range opened {
		sources = append(sources, source{
			position: entry.position,
			rest: forge.ForgeReviewThread{
				ID: draftThreadID(entry.draft.id), Resolved: false, ViewerCanReply: false, ViewerCanResolve: false,
				Comments: []forge.ForgeReviewComment{pending(entry.draft)},
			},
		})
	}
	placed := make([]forge.ForgeReviewThread, len(sources))
	indices := make([]int, len(sources))
	for index := range indices {
		indices[index] = index
	}
	err = Pool(indices, limits.MaxConcurrentRequests, func(index int) error {
		place, err := placementOf(sources[index].position, headSha, versionAt, filePatch)
		if err != nil {
			return err
		}
		thread := sources[index].rest
		thread.Path = place.Path
		thread.Side = place.Side
		thread.Subject = place.Subject
		thread.Current = place.Current
		thread.Original = place.Original
		thread.DiffHunk = place.DiffHunk
		placed[index] = thread
		return nil
	})
	if err != nil {
		return forge.ForgeReviewData{}, nil, err
	}
	threads := withinBytes(placed, limits.MaxOutputBytes)
	var approve *bool
	var approveCan *bool
	if approvals.OK {
		if record, ok := asObject(approvals.Body); ok {
			hasApproved, okApproved := record.requiredBoolean("user_has_approved")
			canApprove, okCan := record.requiredBoolean("user_can_approve")
			if okApproved && okCan {
				approve, approveCan = &hasApproved, &canApprove
			}
		}
	}
	reviewEvents := []forge.ForgeReviewEvent{}
	if rightsState.comment {
		reviewEvents = append(reviewEvents, forge.ReviewEventComment)
		if (approveCan != nil && *approveCan) || (approve != nil && *approve) {
			reviewEvents = append(reviewEvents, forge.ReviewEventApprove)
		}
		if rightsState.reviewer {
			reviewEvents = append(reviewEvents, forge.ReviewEventRequestChanges)
		}
	}
	var pendingReview *forge.ForgePendingReview
	if len(drafts) > 0 {
		pendingReview = &forge.ForgePendingReview{ID: DraftReview, Comments: len(drafts)}
	}
	var viewerName *string
	if viewer != nil {
		viewerName = &viewer.username
	}
	return forge.ForgeReviewData{
		HeadSha: headSha, Viewer: viewerName, Threads: threads,
		Truncated:     truncated || rightsState.truncated || len(threads) < len(placed),
		PendingReview: pendingReview, ViewerCanReview: rightsState.comment, ReviewEvents: reviewEvents,
	}, nil, nil
}

// tailOf is the last path segment of a GitLab global id, which is the REST id.
func tailOf(id string) string {
	if index := strings.LastIndex(id, "/"); index >= 0 {
		return id[index+1:]
	}
	return id
}

// withinBytes keeps the leading threads whose JSON fits maxOutputBytes.
func withinBytes(threads []forge.ForgeReviewThread, maxOutputBytes int) []forge.ForgeReviewThread {
	bytes := 0
	for index, thread := range threads {
		bytes += jsJSONBytes(thread)
		if bytes > maxOutputBytes {
			return threads[:index]
		}
	}
	return append([]forge.ForgeReviewThread{}, threads...)
}

// readDiscussions reads discussion pages until the threads pass
// maxReviewThreads, a page is the last, or the pages pass maxOutputBytes.
func readDiscussions(ctx context.Context, api *GitLabApi, ref forge.ChangeRequestRef,
	limits ReviewLimits) ([]reviewDiscussion, bool, *forge.ForgeFailure, error) {
	discussions := []reviewDiscussion{}
	bytes := 0
	path, err := MergeRequestPath(ref)
	if err != nil {
		return nil, false, nil, err
	}
	for page := 1; ; page++ {
		read := api.Rest(ctx, ref.Repository.Host, path+"/discussions?per_page="+jsInt(discussionsPage)+"&page="+jsInt(page))
		if read.Err != nil {
			return nil, false, nil, read.Err
		}
		if !read.OK {
			return nil, false, read.Failure, nil
		}
		values, ok := read.Body.([]any)
		if !ok {
			return nil, false, unavailable("unexpected GitLab response to the discussion read"), nil
		}
		parsed := make([]reviewDiscussion, 0, len(values))
		for _, entry := range values {
			discussion, ok := parseReviewDiscussion(entry)
			if !ok {
				return nil, false, unavailable("unexpected GitLab response to the discussion read"), nil
			}
			parsed = append(parsed, discussion)
		}
		bytes += jsJSONBytes(read.Body)
		if bytes > limits.MaxOutputBytes {
			if page == 1 {
				return nil, false, &forge.ForgeFailure{Code: forge.FailureTooLarge,
					Message: "the discussions of merge request " + jsInt(ref.Number) + " exceed maxOutputBytes"}, nil
			}
			return discussions, true, nil, nil
		}
		for _, discussion := range parsed {
			if isThread(discussion) {
				discussions = append(discussions, discussion)
			}
		}
		if len(discussions) > limits.MaxReviewThreads {
			return discussions, true, nil, nil
		}
		if len(parsed) < discussionsPage {
			return discussions, false, nil, nil
		}
	}
}

// readRights reads the signed-in user, whether they may comment and are a
// reviewer, and their rights on every discussion and note, in GraphQL pages of
// 100 discussions until GitLab lists no more or the pages pass maxOutputBytes.
func readRights(ctx context.Context, api *GitLabApi, ref forge.ChangeRequestRef,
	limits ReviewLimits) (rights, *forge.ForgeFailure, error) {
	unexpected := "unexpected GitLab response to the permission read"
	resolve := map[string]bool{}
	admin := map[string]bool{}
	state := rights{resolve: resolve, admin: admin}
	known := false
	var cursor *string
	bytes := 0
	unread := false
	path, err := CheckedProject(ref)
	if err != nil {
		return rights{}, nil, err
	}
	for {
		variables := map[string]any{"path": path, "iid": jsInt(ref.Number), "cursor": nil}
		if cursor != nil {
			variables["cursor"] = *cursor
		}
		read := api.Graphql(ctx, ref.Repository.Host, PermissionsQuery, variables)
		if read.Err != nil {
			return rights{}, nil, read.Err
		}
		if !read.OK {
			return rights{}, read.Failure, nil
		}
		request, viewer, ok := parsePermissionsPage(read.Body)
		if !ok {
			return rights{}, unavailable(unexpected), nil
		}
		if !known {
			known = true
			state.viewer = viewer
			state.comment = request.createNote
			state.reviewer = viewer != nil && request.reviewerOfUser
		}
		for _, discussion := range request.discussions {
			if discussion.resolvable && discussion.resolveNote {
				resolve[tailOf(discussion.id)] = true
			}
			for _, note := range discussion.notes {
				if note.adminNote {
					admin[tailOf(note.id)] = true
				}
			}
			if discussion.moreNotes {
				unread = true
			}
		}
		bytes += jsJSONBytes(read.Body)
		if request.hasNext {
			cursor = request.endCursor
		} else {
			cursor = nil
		}
		if cursor == nil || bytes > limits.MaxOutputBytes {
			break
		}
	}
	state.truncated = unread || cursor != nil
	return state, nil, nil
}

// permissionDiscussion is one discussion of the permission query.
type permissionDiscussion struct {
	id          string
	resolvable  bool
	resolveNote bool
	moreNotes   bool
	notes       []permissionNote
}

// permissionNote is one note of the permission query.
type permissionNote struct {
	id        string
	adminNote bool
}

// permissionsRequest is one page of the permission query.
type permissionsRequest struct {
	createNote     bool
	reviewerOfUser bool
	discussions    []permissionDiscussion
	hasNext        bool
	endCursor      *string
}

// PermissionsQuery is the signed-in user, their rights on a merge request, and
// one page of its discussions with the rights on each; variables `path` and
// `iid` are strings, `cursor` a string or null.
var PermissionsQuery = `query($path: ID!, $iid: String!, $cursor: String) {
  currentUser { username avatarUrl }
  project(fullPath: $path) { mergeRequest(iid: $iid) {
    userPermissions { createNote }
    reviewers(first: ` + jsInt(discussionsPage) + `) { nodes { username } }
    discussions(first: ` + jsInt(discussionsPage) + `, after: $cursor) {
      pageInfo { hasNextPage endCursor }
      nodes {
        id resolvable userPermissions { resolveNote }
        notes(first: ` + jsInt(discussionsPage) + `) { pageInfo { hasNextPage } nodes { id userPermissions { adminNote } } }
      }
    }
  } }
}`

// parsePermissionsPage validates one page of the permission query.
func parsePermissionsPage(body any) (permissionsRequest, *reviewAuthor, bool) {
	record, ok := asObject(body)
	if !ok {
		return permissionsRequest{}, nil, false
	}
	var viewer *reviewAuthor
	viewerValue, present := record["currentUser"]
	if !present {
		return permissionsRequest{}, nil, false
	}
	if viewerValue != nil {
		viewerRecord, ok := asObject(viewerValue)
		if !ok {
			return permissionsRequest{}, nil, false
		}
		username, ok := viewerRecord.requiredString("username")
		if !ok {
			return permissionsRequest{}, nil, false
		}
		avatar, ok := viewerRecord.nullableString("avatarUrl")
		if !ok {
			return permissionsRequest{}, nil, false
		}
		viewer = &reviewAuthor{username: username, avatarURL: avatar}
	}
	request := permissionsRequest{}
	projectValue, present := record["project"]
	if !present {
		return permissionsRequest{}, nil, false
	}
	if projectValue == nil {
		return permissionsRequest{}, nil, false
	}
	project, ok := asObject(projectValue)
	if !ok {
		return permissionsRequest{}, nil, false
	}
	mergeValue, present := project["mergeRequest"]
	if !present || mergeValue == nil {
		return permissionsRequest{}, nil, false
	}
	merge, ok := asObject(mergeValue)
	if !ok {
		return permissionsRequest{}, nil, false
	}
	permissions, ok := merge.requiredObject("userPermissions")
	if !ok {
		return permissionsRequest{}, nil, false
	}
	request.createNote, ok = permissions.requiredBoolean("createNote")
	if !ok {
		return permissionsRequest{}, nil, false
	}
	reviewers, ok := merge.requiredObject("reviewers")
	if !ok {
		return permissionsRequest{}, nil, false
	}
	reviewerNodes, ok := reviewers.requiredArray("nodes")
	if !ok {
		return permissionsRequest{}, nil, false
	}
	if viewer != nil {
		for _, entry := range reviewerNodes {
			node, ok := asObject(entry)
			if !ok {
				return permissionsRequest{}, nil, false
			}
			username, ok := node.requiredString("username")
			if !ok {
				return permissionsRequest{}, nil, false
			}
			if jsLower(username) == jsLower(viewer.username) {
				request.reviewerOfUser = true
			}
		}
	}
	discussions, ok := merge.requiredObject("discussions")
	if !ok {
		return permissionsRequest{}, nil, false
	}
	page, ok := parsePageInfoFrom(discussions["pageInfo"], "hasNextPage", "endCursor")
	if !ok {
		return permissionsRequest{}, nil, false
	}
	request.hasNext = page.next
	request.endCursor = page.cursor
	nodes, ok := discussions.requiredArray("nodes")
	if !ok {
		return permissionsRequest{}, nil, false
	}
	for _, entry := range nodes {
		node, ok := asObject(entry)
		if !ok {
			return permissionsRequest{}, nil, false
		}
		discussion := permissionDiscussion{}
		discussion.id, ok = node.requiredString("id")
		if !ok {
			return permissionsRequest{}, nil, false
		}
		discussion.resolvable, ok = node.requiredBoolean("resolvable")
		if !ok {
			return permissionsRequest{}, nil, false
		}
		discussionPermissions, ok := node.requiredObject("userPermissions")
		if !ok {
			return permissionsRequest{}, nil, false
		}
		discussion.resolveNote, ok = discussionPermissions.requiredBoolean("resolveNote")
		if !ok {
			return permissionsRequest{}, nil, false
		}
		notes, ok := node.requiredObject("notes")
		if !ok {
			return permissionsRequest{}, nil, false
		}
		notesPage, ok := parsePageInfoFrom(notes["pageInfo"], "hasNextPage", "")
		if !ok {
			return permissionsRequest{}, nil, false
		}
		discussion.moreNotes = notesPage.next
		noteNodes, ok := notes.requiredArray("nodes")
		if !ok {
			return permissionsRequest{}, nil, false
		}
		for _, noteEntry := range noteNodes {
			note, ok := asObject(noteEntry)
			if !ok {
				return permissionsRequest{}, nil, false
			}
			permission := permissionNote{}
			permission.id, ok = note.requiredString("id")
			if !ok {
				return permissionsRequest{}, nil, false
			}
			notePermissions, ok := note.requiredObject("userPermissions")
			if !ok {
				return permissionsRequest{}, nil, false
			}
			permission.adminNote, ok = notePermissions.requiredBoolean("adminNote")
			if !ok {
				return permissionsRequest{}, nil, false
			}
			discussion.notes = append(discussion.notes, permission)
		}
		request.discussions = append(request.discussions, discussion)
	}
	return request, viewer, true
}

// pageFields is a parsed `pageInfo` with a named cursor.
type pageFields struct {
	next   bool
	cursor *string
}

// parsePageInfoFrom reads a page cursor whose cursor field is named.
func parsePageInfoFrom(value any, nextKey, cursorKey string) (pageFields, bool) {
	record, ok := asObject(value)
	if !ok {
		return pageFields{}, false
	}
	next, ok := record.requiredBoolean(nextKey)
	if !ok {
		return pageFields{}, false
	}
	fields := pageFields{next: next}
	if cursorKey != "" {
		cursor, ok := record.nullableString(cursorKey)
		if !ok {
			return pageFields{}, false
		}
		fields.cursor = cursor
	}
	return fields, true
}

// isThread reports whether a discussion starts with a diff note on a text or
// file position.
func isThread(discussion reviewDiscussion) bool {
	if len(discussion.notes) == 0 {
		return false
	}
	first := discussion.notes[0]
	return first.kind != nil && *first.kind == "DiffNote" && first.position != nil && isFilePosition(first.position.positionType)
}

// isFilePosition reports whether a position is on a file's lines or the whole
// file, rather than an image.
func isFilePosition(kind *string) bool {
	if kind == nil {
		return false
	}
	return *kind == "text" || *kind == "file"
}

// draftPosition is the file position of a draft that starts a thread, or false
// for a reply or a draft on the overview or an image.
func draftPosition(draft reviewDraft) (reviewPosition, bool) {
	position := draft.position
	if position == nil || position.baseSha == nil || position.headSha == nil || !isFilePosition(position.positionType) {
		return reviewPosition{}, false
	}
	return *position, true
}

// placementOf places a thread by its position.
func placementOf(position reviewPosition, headSha string, versionOf func(head string) *int,
	filePatch VersionFilePatch) (placement, error) {
	side := "R"
	if position.newLine == nil && position.oldLine != nil {
		side = "L"
	}
	var path string
	if side == "L" {
		path = stringOr(position.oldPath, stringOr(position.newPath, ""))
	} else {
		path = stringOr(position.newPath, stringOr(position.oldPath, ""))
	}
	var anchor *forge.ForgeAnchor
	if position.positionType != nil && *position.positionType == "text" {
		anchor = anchorOf(position, side)
	}
	var current *forge.ForgeAnchor
	if anchor != nil && jsLower(*position.headSha) == jsLower(headSha) {
		copied := *anchor
		copied.Commit = headSha
		current = &copied
	}
	var diffHunk *string
	if anchor != nil && current == nil {
		file := PositionFile{
			Version: versionOf(anchor.Commit),
			BaseSha: *position.baseSha,
			HeadSha: *position.headSha,
			OldPath: stringOr(position.oldPath, path),
			NewPath: stringOr(position.newPath, path),
		}
		patch, ok, err := filePatch(file)
		if err != nil {
			return placement{}, err
		}
		if ok {
			diffHunk = HunkUntil(&patch, side, anchor.EndLine)
		} else {
			diffHunk = HunkUntil(nil, side, anchor.EndLine)
		}
	}
	return placement{Path: path, Side: side, Subject: subjectOf(anchor), Current: current, Original: anchor, DiffHunk: diffHunk}, nil
}

// subjectOf names a thread's subject: `line` for a text position, `file` for a
// whole-file one.
func subjectOf(anchor *forge.ForgeAnchor) string {
	if anchor == nil {
		return "file"
	}
	return "line"
}

// anchorOf is the lines of a text position on the commit it names, its first
// line found from the range's length.
func anchorOf(position reviewPosition, side string) *forge.ForgeAnchor {
	end := position.newLine
	if side == "L" {
		end = position.oldLine
	}
	if end == nil {
		return nil
	}
	start := *end
	if position.lineRange != nil {
		lineOf := func(line reviewLine) *int {
			if side == "R" {
				return line.newLine
			}
			return line.oldLine
		}
		rangeStart := lineOf(position.lineRange.start)
		rangeEnd := lineOf(position.lineRange.end)
		if rangeStart != nil && rangeEnd != nil && *rangeEnd >= *rangeStart {
			value := max(1, *end-(*rangeEnd-*rangeStart))
			start = value
		}
	}
	return &forge.ForgeAnchor{Commit: *position.headSha, StartLine: start, EndLine: *end}
}

// commentOf maps one published note to a comment.
func commentOf(ref forge.ChangeRequestRef, note reviewNote, admin bool) forge.ForgeReviewComment {
	host := ref.Repository.Host
	var author *forge.ForgeCommentAuthor
	if note.author != nil {
		author = &forge.ForgeCommentAuthor{Login: note.author.username, AvatarURL: AvatarURLOf(host, note.author.avatarURL), Bot: false}
	}
	url := "https://" + host + "/" + ref.Repository.Owner + "/" + ref.Repository.Name + "/-/merge_requests/" +
		jsInt(ref.Number) + "#note_" + jsInt(note.id)
	return forge.ForgeReviewComment{
		ID: forge.ForgeCommentID(jsInt(note.id)), Author: author, Body: note.body, CreatedAt: note.createdAt,
		Pending: false, URL: &url, ViewerCanEdit: admin, ViewerCanDelete: admin,
	}
}

// HunkUntil cuts the hunk of a one-file patch that holds a line, ending at that
// line, with a header that counts the kept lines. patch is nil when the patch is
// unknown.
func HunkUntil(patch *string, side string, line int) *string {
	if patch == nil {
		return nil
	}
	hunks, err := jsdiffParseHunks(*patch)
	if err != nil {
		// A patch whose hunk counts disagree with its lines places no line.
		return nil
	}
	for _, hunk := range hunks {
		oldLine, newLine := hunk.oldStart, hunk.newStart
		kept := []string{}
		for _, text := range hunk.lines {
			if strings.HasPrefix(text, "\\") {
				continue
			}
			atLine := (side == "R" && !strings.HasPrefix(text, "-") && newLine == line) ||
				(side == "L" && !strings.HasPrefix(text, "+") && oldLine == line)
			kept = append(kept, text)
			if atLine {
				oldCount, newCount := 0, 0
				for _, entry := range kept {
					if !strings.HasPrefix(entry, "+") {
						oldCount++
					}
					if !strings.HasPrefix(entry, "-") {
						newCount++
					}
				}
				// Git numbers a side without lines from the line before it, as
				// an added file's old side starts at 0.
				start := func(line, count int) int {
					if count == 0 {
						return line - 1
					}
					return line
				}
				cut := "@@ -" + jsInt(start(hunk.oldStart, oldCount)) + "," + jsInt(oldCount) +
					" +" + jsInt(start(hunk.newStart, newCount)) + "," + jsInt(newCount) + " @@\n" + strings.Join(kept, "\n")
				return &cut
			}
			if !strings.HasPrefix(text, "+") {
				oldLine++
			}
			if !strings.HasPrefix(text, "-") {
				newLine++
			}
		}
	}
	return nil
}
