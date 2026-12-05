// Port of DSH packages/experimental/forge-github/src/threads.ts.
//
// Reads the review threads of a GitHub pull request at one head commit through
// GraphQL.

package forgegithub

import (
	"context"
	"strings"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// COMMENT_FIELDS selects the fields of one review comment.
const threadCommentFields = "id state createdAt url body viewerCanUpdate viewerCanDelete author { __typename login avatarUrl(size: 48) }"

const threadCommentPage = "comments(first: " + "100" + ", after: $cursor) { pageInfo { hasNextPage endCursor } nodes { " +
	threadCommentFields + " } }"

// threadSelection selects one review thread; `root` reads the commits and diff
// hunk of the first comment once, since replies repeat them.
const threadSelection = `id isOutdated isResolved path diffSide startDiffSide line startLine originalLine originalStartLine subjectType
  viewerCanReply viewerCanResolve viewerCanUnresolve
  root: comments(first: 1) { nodes { diffHunk commit { oid } originalCommit { oid } } }
  ` + "comments(first: 100) { pageInfo { hasNextPage endCursor } nodes { " + threadCommentFields + " } }"

const threadPageSelection = "pageInfo { hasNextPage endCursor } nodes { " + threadSelection + " }"

// reviewQuery reads the first thread page with the head, the viewer, whether
// the viewer may comment, and the viewer's pending review.
const reviewQuery = `query($owner: String!, $name: String!, $number: Int!, $first: Int!) {
  viewer { login }
  repository(owner: $owner, name: $name) {
    isArchived viewerPermission
    pullRequest(number: $number) {
      id headRefOid locked viewerDidAuthor
      reviews(states: PENDING, first: 100) { nodes { id viewerDidAuthor comments { totalCount } } }
      reviewThreads(first: $first) { ` + threadPageSelection + ` }
    }
  }
}`

// reviewThreadsQuery reads a following thread page with the head it was read
// at.
const reviewThreadsQuery = `query($id: ID!, $cursor: String!, $first: Int!) {
  node(id: $id) { ... on PullRequest { headRefOid reviewThreads(first: $first, after: $cursor) { ` + threadPageSelection + ` } } }
}`

// threadCommentsQuery reads a following comment page of one thread.
const threadCommentsQuery = `query($id: ID!, $cursor: String!) {
  node(id: $id) { ... on PullRequestReviewThread { ` + threadCommentPage + ` } }
}`

// ReviewLimits are the bounds of one review read.
type ReviewLimits struct {
	// MaxReviewThreads is the most threads read.
	MaxReviewThreads int
	// MaxOutputBytes is the most JSON bytes of all pages together.
	MaxOutputBytes int
}

// reviewCommentNode is one review comment node.
type reviewCommentNode struct {
	ID              string
	State           string
	CreatedAt       string
	URL             *string
	Body            string
	ViewerCanUpdate bool
	ViewerCanDelete bool
	Author          *actor
}

// reviewThreadNode is one review thread node of the review read.
type reviewThreadNode struct {
	ID                 string
	IsOutdated         bool
	IsResolved         bool
	Path               string
	DiffSide           string
	StartDiffSide      *string
	Line               *int
	StartLine          *int
	OriginalLine       *int
	OriginalStartLine  *int
	SubjectType        string
	ViewerCanReply     bool
	ViewerCanResolve   bool
	ViewerCanUnresolve bool
	RootDiffHunk       *string
	RootCommit         *string
	RootOriginalCommit *string
	HasRoot            bool
	Comments           pageContent[reviewCommentNode]
}

// readReviewThreads reads the review threads of a pull request while its head
// is headSha.
func readReviewThreads(read GraphqlReader, ref forge.ChangeRequestRef, headSha string, limits ReviewLimits, signal context.Context) (forge.ForgeReviewData, *forge.ForgeFailure, error) {
	repository, err := CheckedRepository(ref)
	if err != nil {
		return forge.ForgeReviewData{}, nil, err
	}
	graphql := func(variables []string) (any, int, *forge.ForgeFailure, error) {
		body, failure, readErr := read(signal, append([]string{"api", "graphql", "--hostname", repository.Host}, variables...))
		if readErr != nil {
			return nil, 0, nil, readErr
		}
		if failure != nil {
			return nil, 0, failure, nil
		}
		return body, len([]byte(compactJSON(body))), nil, nil
	}
	unexpected := &forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitHub response to the review thread read"}
	stale := func(head string) *forge.ForgeFailure {
		if strings.EqualFold(head, headSha) {
			return nil
		}
		return &forge.ForgeFailure{Code: forge.FailureStale,
			Message: "the pull request head moved from " + headSha + " to " + head}
	}
	firstLimit := limits.MaxReviewThreads
	if firstLimit > pageSize {
		firstLimit = pageSize
	}
	firstBody, firstBytes, failure, readErr := graphql([]string{"-f", "query=" + reviewQuery,
		"-f", "owner=" + repository.Owner, "-f", "name=" + repository.Name,
		"-F", "number=" + itoa(ref.Number), "-F", "first=" + itoa(firstLimit)})
	if readErr != nil {
		return forge.ForgeReviewData{}, nil, readErr
	}
	if failure != nil {
		return forge.ForgeReviewData{}, failure, nil
	}
	first, ok := decodeReviewFirstPage(firstBody)
	if !ok {
		return forge.ForgeReviewData{}, unexpected, nil
	}
	if first.Pull == nil {
		return forge.ForgeReviewData{}, &forge.ForgeFailure{Code: forge.FailureNotFound,
			Message: "pull request " + itoa(ref.Number) + " was not found"}, nil
	}
	if moved := stale(first.Pull.HeadRefOid); moved != nil {
		return forge.ForgeReviewData{}, moved, nil
	}
	bytesRead := firstBytes
	page := first.Pull.ReviewThreads
	threads := []forge.ForgeReviewThread{}
	viewer := first.Viewer
	var pendingReview *forge.ForgePendingReview
	for _, review := range first.Pull.Reviews {
		if review.ViewerDidAuthor {
			id := forge.ForgeReviewID(review.ID)
			pendingReview = &forge.ForgePendingReview{ID: id, Comments: review.Comments}
			break
		}
	}
	viewerCanReview := viewerMayComment(first.IsArchived, first.ViewerPermission, first.Pull.Locked)
	reviewEvents := []forge.ForgeReviewEvent{}
	if viewerCanReview {
		reviewEvents = append(reviewEvents, forge.ReviewEventComment)
		if !first.Pull.ViewerDidAuthor {
			reviewEvents = append(reviewEvents, forge.ReviewEventApprove, forge.ReviewEventRequestChanges)
		}
	}
	result := func(truncated bool) forge.ForgeReviewData {
		return forge.ForgeReviewData{HeadSha: headSha, Viewer: viewer, Threads: threads, Truncated: truncated,
			PendingReview: pendingReview, ViewerCanReview: viewerCanReview, ReviewEvents: reviewEvents}
	}
	threadCursors := map[string]bool{}
	for {
		remaining := limits.MaxReviewThreads - len(threads)
		take := len(page.Nodes)
		if take > remaining {
			take = remaining
		}
		for _, node := range page.Nodes[:take] {
			comments := append([]reviewCommentNode{}, node.Comments.Nodes...)
			commentCursors := map[string]bool{}
			more := node.Comments.PageInfo
			for more.HasNextPage {
				if more.EndCursor == nil || commentCursors[*more.EndCursor] {
					return forge.ForgeReviewData{}, &forge.ForgeFailure{Code: forge.FailureUnavailable,
						Message: "GitHub review comment pagination did not advance"}, nil
				}
				cursor := *more.EndCursor
				commentCursors[cursor] = true
				nextBody, nextBytes, nextFailure, nextErr := graphql([]string{"-f", "query=" + threadCommentsQuery,
					"-f", "id=" + node.ID, "-f", "cursor=" + cursor})
				if nextErr != nil {
					return forge.ForgeReviewData{}, nil, nextErr
				}
				if nextFailure != nil {
					return forge.ForgeReviewData{}, nextFailure, nil
				}
				comment, ok := decodeThreadCommentsPage(nextBody)
				if !ok {
					return forge.ForgeReviewData{}, unexpected, nil
				}
				bytesRead += nextBytes
				if bytesRead > limits.MaxOutputBytes {
					return result(true), nil, nil
				}
				comments = append(comments, comment.Nodes...)
				more = comment.PageInfo
			}
			if len(comments) > 0 {
				threads = append(threads, toThread(node, comments, headSha))
			}
		}
		if len(threads) >= limits.MaxReviewThreads || !page.PageInfo.HasNextPage {
			return result(page.PageInfo.HasNextPage), nil, nil
		}
		if page.PageInfo.EndCursor == nil || threadCursors[*page.PageInfo.EndCursor] {
			return forge.ForgeReviewData{}, &forge.ForgeFailure{Code: forge.FailureUnavailable,
				Message: "GitHub review thread pagination did not advance"}, nil
		}
		cursor := *page.PageInfo.EndCursor
		threadCursors[cursor] = true
		nextLimit := limits.MaxReviewThreads - len(threads)
		if nextLimit > pageSize {
			nextLimit = pageSize
		}
		nextBody, nextBytes, nextFailure, nextErr := graphql([]string{"-f", "query=" + reviewThreadsQuery,
			"-f", "id=" + first.Pull.ID, "-f", "cursor=" + cursor, "-F", "first=" + itoa(nextLimit)})
		if nextErr != nil {
			return forge.ForgeReviewData{}, nil, nextErr
		}
		if nextFailure != nil {
			return forge.ForgeReviewData{}, nextFailure, nil
		}
		following, ok := decodeReviewThreadsPage(nextBody)
		if !ok {
			return forge.ForgeReviewData{}, unexpected, nil
		}
		if moved := stale(following.HeadRefOid); moved != nil {
			return forge.ForgeReviewData{}, moved, nil
		}
		bytesRead += nextBytes
		if bytesRead > limits.MaxOutputBytes {
			return result(true), nil, nil
		}
		page = following.ReviewThreads
	}
}

// reviewFirstPage is the validated first page of reviewQuery.
type reviewFirstPage struct {
	Viewer           *string
	IsArchived       bool
	ViewerPermission *string
	Pull             *reviewFirstPull
}

type reviewFirstPull struct {
	ID              string
	HeadRefOid      string
	Locked          bool
	ViewerDidAuthor bool
	Reviews         []reviewPendingNode
	ReviewThreads   pageContent[reviewThreadNode]
}

type reviewPendingNode struct {
	ID              string
	ViewerDidAuthor bool
	Comments        int
}

// decodeReviewFirstPage validates reviewQuery's answer.
func decodeReviewFirstPage(body any) (reviewFirstPage, bool) {
	object, ok := asObject(body)
	if !ok {
		return reviewFirstPage{}, false
	}
	data, ok := asObject(object["data"])
	if !ok {
		return reviewFirstPage{}, false
	}
	result := reviewFirstPage{}
	if rawViewer, exists := data["viewer"]; exists && rawViewer != nil {
		viewer, ok := asObject(rawViewer)
		if !ok {
			return reviewFirstPage{}, false
		}
		login, ok := asString(viewer["login"])
		if !ok {
			return reviewFirstPage{}, false
		}
		result.Viewer = &login
	} else if !exists {
		return reviewFirstPage{}, false
	}
	rawRepository, exists := data["repository"]
	if !exists {
		return reviewFirstPage{}, false
	}
	if rawRepository == nil {
		return reviewFirstPage{}, true
	}
	repository, ok := asObject(rawRepository)
	if !ok {
		return reviewFirstPage{}, false
	}
	if result.IsArchived, ok = asBool(repository["isArchived"]); !ok {
		return reviewFirstPage{}, false
	}
	permission := nullableString(repository, "viewerPermission")
	if permission.bad {
		return reviewFirstPage{}, false
	}
	result.ViewerPermission = permission.value
	rawPull, exists := repository["pullRequest"]
	if !exists {
		return reviewFirstPage{}, false
	}
	if rawPull == nil {
		return reviewFirstPage{}, true
	}
	pull, ok := asObject(rawPull)
	if !ok {
		return reviewFirstPage{}, false
	}
	parsed := &reviewFirstPull{}
	if parsed.ID, ok = asString(pull["id"]); !ok {
		return reviewFirstPage{}, false
	}
	if parsed.HeadRefOid, ok = asString(pull["headRefOid"]); !ok {
		return reviewFirstPage{}, false
	}
	if parsed.Locked, ok = asBool(pull["locked"]); !ok {
		return reviewFirstPage{}, false
	}
	if parsed.ViewerDidAuthor, ok = asBool(pull["viewerDidAuthor"]); !ok {
		return reviewFirstPage{}, false
	}
	reviews, ok := asObject(pull["reviews"])
	if !ok {
		return reviewFirstPage{}, false
	}
	rawReviews, ok := asArray(reviews["nodes"])
	if !ok {
		return reviewFirstPage{}, false
	}
	for _, raw := range rawReviews {
		node, ok := asObject(raw)
		if !ok {
			return reviewFirstPage{}, false
		}
		entry := reviewPendingNode{}
		if entry.ID, ok = asString(node["id"]); !ok {
			return reviewFirstPage{}, false
		}
		if entry.ViewerDidAuthor, ok = asBool(node["viewerDidAuthor"]); !ok {
			return reviewFirstPage{}, false
		}
		comments, ok := asObject(node["comments"])
		if !ok {
			return reviewFirstPage{}, false
		}
		if entry.Comments, ok = asNonNegativeInt(comments["totalCount"]); !ok {
			return reviewFirstPage{}, false
		}
		parsed.Reviews = append(parsed.Reviews, entry)
	}
	if parsed.ReviewThreads, ok = decodeReviewThreadNodePage(pull["reviewThreads"]); !ok {
		return reviewFirstPage{}, false
	}
	result.Pull = parsed
	return result, true
}

// reviewThreadsPage is one validated following thread page.
type reviewThreadsPage struct {
	HeadRefOid    string
	ReviewThreads pageContent[reviewThreadNode]
}

// decodeReviewThreadsPage validates reviewThreadsQuery's answer.
func decodeReviewThreadsPage(body any) (reviewThreadsPage, bool) {
	object, ok := asObject(body)
	if !ok {
		return reviewThreadsPage{}, false
	}
	data, ok := asObject(object["data"])
	if !ok {
		return reviewThreadsPage{}, false
	}
	node, ok := asObject(data["node"])
	if !ok {
		return reviewThreadsPage{}, false
	}
	head, ok := asString(node["headRefOid"])
	if !ok {
		return reviewThreadsPage{}, false
	}
	threads, ok := decodeReviewThreadNodePage(node["reviewThreads"])
	if !ok {
		return reviewThreadsPage{}, false
	}
	return reviewThreadsPage{HeadRefOid: head, ReviewThreads: threads}, true
}

// decodeReviewThreadNodePage validates a page of full review thread nodes.
func decodeReviewThreadNodePage(value any) (pageContent[reviewThreadNode], bool) {
	object, ok := asObject(value)
	if !ok {
		return pageContent[reviewThreadNode]{}, false
	}
	info, ok := decodePageInfo(object["pageInfo"])
	if !ok {
		return pageContent[reviewThreadNode]{}, false
	}
	rawNodes, ok := asArray(object["nodes"])
	if !ok {
		return pageContent[reviewThreadNode]{}, false
	}
	nodes := make([]reviewThreadNode, 0, len(rawNodes))
	for _, raw := range rawNodes {
		node, ok := decodeReviewThreadNode(raw)
		if !ok {
			return pageContent[reviewThreadNode]{}, false
		}
		nodes = append(nodes, node)
	}
	return pageContent[reviewThreadNode]{Nodes: nodes, PageInfo: info}, true
}

// decodeReviewThreadNode validates one full review thread node.
func decodeReviewThreadNode(value any) (reviewThreadNode, bool) {
	object, ok := asObject(value)
	if !ok {
		return reviewThreadNode{}, false
	}
	node := reviewThreadNode{}
	if node.ID, ok = asString(object["id"]); !ok {
		return reviewThreadNode{}, false
	}
	for _, field := range []struct {
		key    string
		target *bool
	}{
		{"isOutdated", &node.IsOutdated},
		{"isResolved", &node.IsResolved},
		{"viewerCanReply", &node.ViewerCanReply},
		{"viewerCanResolve", &node.ViewerCanResolve},
		{"viewerCanUnresolve", &node.ViewerCanUnresolve},
	} {
		if *field.target, ok = asBool(object[field.key]); !ok {
			return reviewThreadNode{}, false
		}
	}
	if node.Path, ok = asString(object["path"]); !ok {
		return reviewThreadNode{}, false
	}
	if node.DiffSide, ok = asString(object["diffSide"]); !ok {
		return reviewThreadNode{}, false
	}
	startSide := nullableString(object, "startDiffSide")
	if startSide.bad {
		return reviewThreadNode{}, false
	}
	node.StartDiffSide = startSide.value
	for _, field := range []struct {
		key    string
		target **int
	}{
		{"line", &node.Line},
		{"startLine", &node.StartLine},
		{"originalLine", &node.OriginalLine},
		{"originalStartLine", &node.OriginalStartLine},
	} {
		raw, exists := object[field.key]
		if !exists {
			return reviewThreadNode{}, false
		}
		if raw == nil {
			continue
		}
		number, ok := asInt(raw)
		if !ok {
			return reviewThreadNode{}, false
		}
		*field.target = &number
	}
	if node.SubjectType, ok = asString(object["subjectType"]); !ok {
		return reviewThreadNode{}, false
	}
	root, ok := asObject(object["root"])
	if !ok {
		return reviewThreadNode{}, false
	}
	rawRootNodes, ok := asArray(root["nodes"])
	if !ok {
		return reviewThreadNode{}, false
	}
	if len(rawRootNodes) > 0 {
		node.HasRoot = true
		entry, ok := asObject(rawRootNodes[0])
		if !ok {
			return reviewThreadNode{}, false
		}
		hunk, ok := asString(entry["diffHunk"])
		if !ok {
			return reviewThreadNode{}, false
		}
		node.RootDiffHunk = &hunk
		if rawCommit, exists := entry["commit"]; exists && rawCommit != nil {
			commit, ok := asObject(rawCommit)
			if !ok {
				return reviewThreadNode{}, false
			}
			oid, ok := asString(commit["oid"])
			if !ok || !IsCommit(oid) {
				return reviewThreadNode{}, false
			}
			node.RootCommit = &oid
		} else if !exists {
			return reviewThreadNode{}, false
		}
		if rawCommit, exists := entry["originalCommit"]; exists && rawCommit != nil {
			commit, ok := asObject(rawCommit)
			if !ok {
				return reviewThreadNode{}, false
			}
			oid, ok := asString(commit["oid"])
			if !ok || !IsCommit(oid) {
				return reviewThreadNode{}, false
			}
			node.RootOriginalCommit = &oid
		} else if !exists {
			return reviewThreadNode{}, false
		}
	}
	comments, ok := decodeReviewCommentPage(object["comments"])
	if !ok {
		return reviewThreadNode{}, false
	}
	node.Comments = comments
	return node, true
}

// decodeReviewCommentPage validates a page of review comments.
func decodeReviewCommentPage(value any) (pageContent[reviewCommentNode], bool) {
	object, ok := asObject(value)
	if !ok {
		return pageContent[reviewCommentNode]{}, false
	}
	info, ok := decodePageInfo(object["pageInfo"])
	if !ok {
		return pageContent[reviewCommentNode]{}, false
	}
	rawNodes, ok := asArray(object["nodes"])
	if !ok {
		return pageContent[reviewCommentNode]{}, false
	}
	nodes := make([]reviewCommentNode, 0, len(rawNodes))
	for _, raw := range rawNodes {
		node, ok := decodeReviewCommentNode(raw)
		if !ok {
			return pageContent[reviewCommentNode]{}, false
		}
		nodes = append(nodes, node)
	}
	return pageContent[reviewCommentNode]{Nodes: nodes, PageInfo: info}, true
}

// decodeReviewCommentNode validates one review comment node.
func decodeReviewCommentNode(value any) (reviewCommentNode, bool) {
	object, ok := asObject(value)
	if !ok {
		return reviewCommentNode{}, false
	}
	node := reviewCommentNode{}
	if node.ID, ok = asString(object["id"]); !ok {
		return reviewCommentNode{}, false
	}
	if node.State, ok = asString(object["state"]); !ok {
		return reviewCommentNode{}, false
	}
	if node.CreatedAt, ok = asString(object["createdAt"]); !ok {
		return reviewCommentNode{}, false
	}
	url := nullableString(object, "url")
	if url.bad {
		return reviewCommentNode{}, false
	}
	node.URL = url.value
	if node.Body, ok = asString(object["body"]); !ok {
		return reviewCommentNode{}, false
	}
	if node.ViewerCanUpdate, ok = asBool(object["viewerCanUpdate"]); !ok {
		return reviewCommentNode{}, false
	}
	if node.ViewerCanDelete, ok = asBool(object["viewerCanDelete"]); !ok {
		return reviewCommentNode{}, false
	}
	if raw, exists := object["author"]; exists && raw != nil {
		author, ok := decodeActor(raw)
		if !ok {
			return reviewCommentNode{}, false
		}
		node.Author = &author
	} else if !exists {
		return reviewCommentNode{}, false
	}
	return node, true
}

// decodeThreadCommentsPage validates threadCommentsQuery's answer.
func decodeThreadCommentsPage(body any) (pageContent[reviewCommentNode], bool) {
	object, ok := asObject(body)
	if !ok {
		return pageContent[reviewCommentNode]{}, false
	}
	data, ok := asObject(object["data"])
	if !ok {
		return pageContent[reviewCommentNode]{}, false
	}
	node, ok := asObject(data["node"])
	if !ok {
		return pageContent[reviewCommentNode]{}, false
	}
	return decodeReviewCommentPage(node["comments"])
}

// toThread maps one thread.
func toThread(node reviewThreadNode, comments []reviewCommentNode, head string) forge.ForgeReviewThread {
	line := node.SubjectType != "FILE"
	sameSide := node.StartDiffSide == nil || *node.StartDiffSide == node.DiffSide
	placed := line && !node.IsOutdated && node.Line != nil && node.RootCommit != nil &&
		strings.EqualFold(*node.RootCommit, head)
	var current *forge.ForgeAnchor
	if placed && node.Line != nil {
		anchor := anchorOf(head, optionalStart(node, sameSide), *node.Line)
		current = &anchor
	}
	var original *forge.ForgeAnchor
	if line && node.OriginalLine != nil && node.RootOriginalCommit != nil {
		anchor := anchorOf(*node.RootOriginalCommit, optionalOriginalStart(node, sameSide), *node.OriginalLine)
		original = &anchor
	}
	var diffHunk *string
	if node.RootDiffHunk != nil && *node.RootDiffHunk != "" {
		diffHunk = node.RootDiffHunk
	}
	side := "R"
	if node.DiffSide == "LEFT" {
		side = "L"
	}
	subject := "line"
	if !line {
		subject = "file"
	}
	canResolve := node.ViewerCanResolve
	if node.IsResolved {
		canResolve = node.ViewerCanUnresolve
	}
	mapped := make([]forge.ForgeReviewComment, 0, len(comments))
	for _, comment := range comments {
		mapped = append(mapped, forge.ForgeReviewComment{
			ID: forge.ForgeCommentID(comment.ID), Author: commentAuthorOf(comment.Author), Body: comment.Body,
			CreatedAt: comment.CreatedAt, Pending: comment.State == "PENDING", URL: comment.URL,
			ViewerCanEdit: comment.ViewerCanUpdate, ViewerCanDelete: comment.ViewerCanDelete,
		})
	}
	return forge.ForgeReviewThread{
		ID: forge.ForgeThreadID(node.ID), Path: node.Path, Side: side, Subject: subject, Current: current,
		Original: original, DiffHunk: diffHunk, Resolved: node.IsResolved, ViewerCanReply: node.ViewerCanReply,
		ViewerCanResolve: canResolve, Comments: mapped,
	}
}

func optionalStart(node reviewThreadNode, sameSide bool) *int {
	if sameSide {
		return node.StartLine
	}
	return nil
}

func optionalOriginalStart(node reviewThreadNode, sameSide bool) *int {
	if sameSide {
		return node.OriginalStartLine
	}
	return nil
}

// anchorOf builds an anchor whose start falls back to the end line.
func anchorOf(commit string, start *int, end int) forge.ForgeAnchor {
	startLine := end
	if start != nil && *start >= 1 && *start <= end {
		startLine = *start
	}
	return forge.ForgeAnchor{Commit: commit, StartLine: startLine, EndLine: end}
}

// commentAuthorOf maps one comment author.
func commentAuthorOf(author *actor) *forge.ForgeCommentAuthor {
	if author == nil {
		return nil
	}
	return &forge.ForgeCommentAuthor{Login: author.Login, AvatarURL: author.AvatarURL, Bot: author.Typename == "Bot"}
}
