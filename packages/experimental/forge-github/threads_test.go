// Port of DSH packages/experimental/forge-github/tests/threads.spec.ts.

package forgegithub

import (
	"context"
	"reflect"
	"strings"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// threadCommentFixture is one review comment node as the thread query selects
// it.
func threadCommentFixture(id string, overrides map[string]any) map[string]any {
	node := map[string]any{"id": id, "state": "SUBMITTED", "createdAt": "2026-11-05T08:00:00Z",
		"url": "https://github.com/octo/demo/pull/7#discussion_" + id, "body": "Body of " + id,
		"viewerCanUpdate": false, "viewerCanDelete": false,
		"author": map[string]any{"__typename": "User", "login": "reviewer",
			"avatarUrl": "https://avatars.githubusercontent.com/u/1?s=48&v=4"}}
	for key, value := range overrides {
		node[key] = value
	}
	return node
}

// threadNodeFixture is one review thread node on a new-side line at the head,
// with one comment.
func threadNodeFixture(id string, overrides map[string]any, rootOverrides map[string]any) map[string]any {
	head := rep("c", 40)
	root := map[string]any{"diffHunk": "@@ -10,2 +10,3 @@\n a\n+b\n c", "commit": map[string]any{"oid": head},
		"originalCommit": map[string]any{"oid": head}}
	for key, value := range rootOverrides {
		root[key] = value
	}
	node := map[string]any{"id": id, "isOutdated": false, "isResolved": false, "path": "src/a.ts",
		"diffSide": "RIGHT", "startDiffSide": nil, "line": 12, "startLine": nil, "originalLine": 12,
		"originalStartLine": nil, "subjectType": "LINE", "viewerCanReply": true, "viewerCanResolve": true,
		"viewerCanUnresolve": false, "root": map[string]any{"nodes": []any{root}},
		"comments": pageOf([]any{threadCommentFixture(id+"-1", nil)}, nil)}
	for key, value := range overrides {
		node[key] = value
	}
	return node
}

// pageOf builds one connection page.
func pageOf(nodes []any, next *string) map[string]any {
	info := map[string]any{"hasNextPage": next != nil, "endCursor": nil}
	if next != nil {
		info["endCursor"] = *next
	}
	return map[string]any{"pageInfo": info, "nodes": nodes}
}

// reviewFirstPageFixture is the first page of the review query.
func reviewFirstPageFixture(threads map[string]any, headRefOid string, viewer any, pull map[string]any, repository map[string]any) map[string]any {
	if viewer == nil {
		viewer = map[string]any{"login": "octo"}
	}
	repositoryValue := map[string]any{"isArchived": false, "viewerPermission": "READ", "pullRequest": map[string]any{
		"id": "pull-7", "headRefOid": headRefOid, "locked": false, "viewerDidAuthor": false,
		"reviews": map[string]any{"nodes": []any{}}, "reviewThreads": threads}}
	for key, value := range pull {
		repositoryValue["pullRequest"].(map[string]any)[key] = value
	}
	for key, value := range repository {
		repositoryValue[key] = value
	}
	return map[string]any{"data": map[string]any{"viewer": viewer, "repository": repositoryValue}}
}

// reviewNextPageFixture is a following thread page.
func reviewNextPageFixture(threads map[string]any, headRefOid string) map[string]any {
	return map[string]any{"data": map[string]any{"node": map[string]any{"headRefOid": headRefOid, "reviewThreads": threads}}}
}

// threadReader answers the review queries from scripted maps.
type threadReader struct {
	first    any
	later    map[string]any
	comments map[string]any
	calls    [][]string
}

// read implements GraphqlReader.
func (r *threadReader) read(_ context.Context, args []string) (any, *forge.ForgeFailure, error) {
	r.calls = append(r.calls, args)
	cursor := ""
	for _, arg := range args {
		if strings.HasPrefix(arg, "cursor=") {
			cursor = strings.TrimPrefix(arg, "cursor=")
		}
	}
	switch {
	case argsHas(args, "query="+reviewQuery):
		return parsed(r.first), nil, nil
	case argsHas(args, "query="+reviewThreadsQuery):
		return parsed(r.later[cursor]), nil, nil
	case argsHas(args, "query="+threadCommentsQuery):
		return parsed(r.comments[cursor]), nil, nil
	}
	return nil, &forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected command"}, nil
}

func TestReadReviewThreadsMapsAThreadAtTheHead(t *testing.T) {
	head := rep("c", 40)
	reader := &threadReader{first: reviewFirstPageFixture(pageOf([]any{threadNodeFixture("t1",
		map[string]any{"isResolved": true}, nil)}, nil), head, nil, nil, nil)}
	provider := NewGitHubProvider((&scriptedGh{}).run, []string{"github.com"}, defaultLimits())
	result := provider.readReviewWith(reader.read, pull(7), head)
	if result.Failure != nil {
		t.Fatalf("result = %+v", result)
	}
	review := result.Value
	if review.HeadSha != head || review.Viewer == nil || *review.Viewer != "octo" || review.Truncated ||
		review.PendingReview != nil || !review.ViewerCanReview ||
		!reflect.DeepEqual(review.ReviewEvents, []forge.ForgeReviewEvent{forge.ReviewEventComment,
			forge.ReviewEventApprove, forge.ReviewEventRequestChanges}) {
		t.Fatalf("review = %+v", review)
	}
	if len(review.Threads) != 1 {
		t.Fatalf("threads = %+v", review.Threads)
	}
	thread := review.Threads[0]
	if thread.ID != "t1" || thread.Path != "src/a.ts" || thread.Side != "R" || thread.Subject != "line" ||
		thread.Current == nil || *thread.Current != (forge.ForgeAnchor{Commit: head, StartLine: 12, EndLine: 12}) ||
		thread.Original == nil || thread.DiffHunk == nil || !thread.Resolved || !thread.ViewerCanReply || thread.ViewerCanResolve {
		t.Fatalf("thread = %+v", thread)
	}
	if len(thread.Comments) != 1 {
		t.Fatalf("comments = %+v", thread.Comments)
	}
	comment := thread.Comments[0]
	if comment.ID != "t1-1" || comment.Author == nil || comment.Author.Login != "reviewer" || comment.Author.Bot ||
		comment.Pending || comment.URL == nil || comment.ViewerCanEdit || comment.ViewerCanDelete {
		t.Fatalf("comment = %+v", comment)
	}
}

func TestReadReviewThreadsMapsPositions(t *testing.T) {
	head, older := rep("c", 40), rep("a", 40)
	cases := []struct {
		thread map[string]any
		root   map[string]any
		hasCur bool
	}{
		{map[string]any{"originalLine": 9, "isOutdated": true, "line": nil}, nil, false},
		{map[string]any{"originalLine": 9, "isOutdated": true, "line": 303, "startLine": 294}, nil, false},
		{map[string]any{"originalLine": 9, "line": nil}, nil, false},
		{map[string]any{"originalLine": 9}, map[string]any{"commit": map[string]any{"oid": older}, "originalCommit": map[string]any{"oid": older}}, false},
		{map[string]any{"originalLine": 9}, map[string]any{"commit": nil}, false},
	}
	for _, entry := range cases {
		thread := threadNodeFixture("old", entry.thread, entry.root)
		if entry.hasCur {
			t.Fatal("no case expects a current position")
		}
		reader := &threadReader{first: reviewFirstPageFixture(pageOf([]any{thread}, nil), head, nil, nil, nil)}
		provider := NewGitHubProvider((&scriptedGh{}).run, []string{"github.com"}, defaultLimits())
		result := provider.readReviewWith(reader.read, pull(7), head)
		if result.Failure != nil {
			t.Fatalf("result = %+v", result)
		}
		mapped := result.Value.Threads[0]
		if mapped.Current != nil || mapped.Original == nil || mapped.Original.StartLine != 9 || mapped.Original.EndLine != 9 {
			t.Fatalf("%v: thread = %+v", entry.thread, mapped)
		}
	}
}

func TestReadReviewThreadsMapsFileAndRangeThreads(t *testing.T) {
	head := rep("c", 40)
	reader := &threadReader{first: reviewFirstPageFixture(pageOf([]any{
		threadNodeFixture("file", map[string]any{"subjectType": "FILE", "line": nil, "originalLine": nil},
			map[string]any{"diffHunk": ""}),
		threadNodeFixture("left", map[string]any{"diffSide": "LEFT", "startDiffSide": "LEFT", "startLine": 3,
			"line": 5, "originalStartLine": 3, "originalLine": 5}, nil),
		threadNodeFixture("cross", map[string]any{"diffSide": "RIGHT", "startDiffSide": "LEFT", "startLine": 4,
			"line": 6, "originalStartLine": 4, "originalLine": 6}, nil),
		threadNodeFixture("reversed", map[string]any{"startLine": 8, "line": 6, "originalStartLine": 0,
			"originalLine": 6}, nil),
	}, nil), head, nil, nil, nil)}
	provider := NewGitHubProvider((&scriptedGh{}).run, []string{"github.com"}, defaultLimits())
	result := provider.readReviewWith(reader.read, pull(7), head)
	if result.Failure != nil {
		t.Fatalf("result = %+v", result)
	}
	threads := result.Value.Threads
	if threads[0].Subject != "file" || threads[0].Current != nil || threads[0].Original != nil || threads[0].DiffHunk != nil {
		t.Fatalf("file thread = %+v", threads[0])
	}
	if threads[1].Side != "L" || threads[1].Current == nil || threads[1].Current.StartLine != 3 || threads[1].Current.EndLine != 5 ||
		threads[1].Original == nil || threads[1].Original.StartLine != 3 {
		t.Fatalf("left thread = %+v", threads[1])
	}
	if threads[2].Current == nil || threads[2].Current.StartLine != 6 || threads[2].Current.EndLine != 6 {
		t.Fatalf("cross thread = %+v", threads[2])
	}
	if threads[3].Current == nil || threads[3].Current.StartLine != 6 || threads[3].Original == nil || threads[3].Original.StartLine != 6 {
		t.Fatalf("reversed thread = %+v", threads[3])
	}
}

func TestReadReviewThreadsMapsPendingCommentsAndDropsEmptyThreads(t *testing.T) {
	head := rep("c", 40)
	reader := &threadReader{first: reviewFirstPageFixture(pageOf([]any{
		threadNodeFixture("t1", map[string]any{"comments": pageOf([]any{
			threadCommentFixture("c1", map[string]any{"author": map[string]any{"__typename": "Bot", "login": "ci", "avatarUrl": nil}}),
			threadCommentFixture("c2", map[string]any{"state": "PENDING", "author": nil, "url": nil}),
		}, nil)}, nil),
		threadNodeFixture("empty", map[string]any{"comments": pageOf([]any{}, nil)}, nil),
	}, nil), head, nil, nil, nil)}
	provider := NewGitHubProvider((&scriptedGh{}).run, []string{"github.com"}, defaultLimits())
	result := provider.readReviewWith(reader.read, pull(7), head)
	if result.Failure != nil {
		t.Fatalf("result = %+v", result)
	}
	if len(result.Value.Threads) != 1 {
		t.Fatalf("threads = %+v", result.Value.Threads)
	}
	comments := result.Value.Threads[0].Comments
	if comments[0].Author == nil || !comments[0].Author.Bot || comments[1].Author != nil || !comments[1].Pending || comments[1].URL != nil {
		t.Fatalf("comments = %+v", comments)
	}
}

func TestReadReviewThreadsReportsPendingAndPermissions(t *testing.T) {
	head := rep("c", 40)
	reviews := map[string]any{"nodes": []any{
		map[string]any{"id": "review-other", "viewerDidAuthor": false, "comments": map[string]any{"totalCount": 5}},
		map[string]any{"id": "review-1", "viewerDidAuthor": true, "comments": map[string]any{"totalCount": 2}},
	}}
	reader := &threadReader{first: reviewFirstPageFixture(pageOf([]any{}, nil), head, nil,
		map[string]any{"reviews": reviews}, nil)}
	provider := NewGitHubProvider((&scriptedGh{}).run, []string{"github.com"}, defaultLimits())
	result := provider.readReviewWith(reader.read, pull(7), head)
	if result.Failure != nil || result.Value.PendingReview == nil || string(result.Value.PendingReview.ID) != "review-1" ||
		result.Value.PendingReview.Comments != 2 {
		t.Fatalf("result = %+v", result)
	}
	cases := []struct {
		pull       map[string]any
		repository map[string]any
		can        bool
		events     []forge.ForgeReviewEvent
	}{
		{nil, nil, true, []forge.ForgeReviewEvent{forge.ReviewEventComment, forge.ReviewEventApprove, forge.ReviewEventRequestChanges}},
		{nil, map[string]any{"isArchived": true, "viewerPermission": "ADMIN"}, false, []forge.ForgeReviewEvent{}},
		{map[string]any{"locked": true}, map[string]any{"viewerPermission": "TRIAGE"}, false, []forge.ForgeReviewEvent{}},
		{map[string]any{"locked": true}, map[string]any{"viewerPermission": nil}, false, []forge.ForgeReviewEvent{}},
		{map[string]any{"locked": true}, map[string]any{"viewerPermission": "WRITE"}, true,
			[]forge.ForgeReviewEvent{forge.ReviewEventComment, forge.ReviewEventApprove, forge.ReviewEventRequestChanges}},
		{map[string]any{"viewerDidAuthor": true}, nil, true, []forge.ForgeReviewEvent{forge.ReviewEventComment}},
	}
	for _, entry := range cases {
		reader := &threadReader{first: reviewFirstPageFixture(pageOf([]any{}, nil), head, nil, entry.pull, entry.repository)}
		result := provider.readReviewWith(reader.read, pull(7), head)
		if result.Failure != nil || result.Value.ViewerCanReview != entry.can || !reflect.DeepEqual(result.Value.ReviewEvents, entry.events) {
			t.Fatalf("%v: %+v", entry.repository, result.Value)
		}
	}
}

func TestReadReviewThreadsReadsFollowingPages(t *testing.T) {
	head := rep("c", 40)
	reader := &threadReader{
		first: reviewFirstPageFixture(pageOf([]any{threadNodeFixture("t1",
			map[string]any{"comments": pageOf([]any{threadCommentFixture("c1", nil)}, strPtr("comments-1"))}, nil)}, strPtr("threads-1")),
			head, nil, nil, nil),
		later: map[string]any{"threads-1": reviewNextPageFixture(pageOf([]any{threadNodeFixture("t2", nil, nil)}, strPtr("threads-2")), head)},
		comments: map[string]any{"comments-1": map[string]any{"data": map[string]any{"node": map[string]any{
			"comments": pageOf([]any{threadCommentFixture("c2", nil)}, nil)}}}},
	}
	// threadReader is the GraphqlReader double; wire it into a provider.
	provider := NewGitHubProvider((&scriptedGh{}).run, []string{"github.com"}, defaultLimits())
	provider.limits.MaxReviewThreads = 2
	result := provider.readReviewWith(reader.read, pull(7), head)
	if result.Failure != nil {
		t.Fatalf("result = %+v", result)
	}
	if !result.Value.Truncated || len(result.Value.Threads) != 2 || len(result.Value.Threads[0].Comments) != 2 {
		t.Fatalf("review = %+v", result.Value)
	}
	if len(reader.calls) != 3 {
		t.Fatalf("calls = %v", reader.calls)
	}
	if !reflect.DeepEqual(reader.calls[1][4:], []string{"-f", "query=" + threadCommentsQuery, "-f", "id=t1", "-f", "cursor=comments-1"}) {
		t.Fatalf("comment call = %v", reader.calls[1])
	}
	if !reflect.DeepEqual(reader.calls[2][4:], []string{"-f", "query=" + reviewThreadsQuery, "-f", "id=pull-7",
		"-f", "cursor=threads-1", "-F", "first=1"}) {
		t.Fatalf("thread call = %v", reader.calls[2])
	}
}

func TestReadReviewThreadsReportsStaleHeads(t *testing.T) {
	head, pushed := rep("c", 40), rep("d", 40)
	reader := &threadReader{first: reviewFirstPageFixture(pageOf([]any{threadNodeFixture("t1", nil, nil)}, nil), pushed, nil, nil, nil)}
	provider := NewGitHubProvider((&scriptedGh{}).run, []string{"github.com"}, defaultLimits())
	result := provider.readReviewWith(reader.read, pull(7), head)
	if result.Failure == nil || result.Failure.Code != forge.FailureStale ||
		result.Failure.Message != "the pull request head moved from "+head+" to "+pushed {
		t.Fatalf("result = %+v", result)
	}
	reader = &threadReader{first: reviewFirstPageFixture(pageOf([]any{threadNodeFixture("t1", nil, nil)}, strPtr("threads-1")),
		head, nil, nil, nil), later: map[string]any{"threads-1": reviewNextPageFixture(pageOf([]any{}, nil), pushed)}}
	result = provider.readReviewWith(reader.read, pull(7), upper(head))
	if result.Failure == nil || result.Failure.Code != forge.FailureStale {
		t.Fatalf("later page = %+v", result)
	}
}

func TestReadReviewThreadsFailsPagination(t *testing.T) {
	head := rep("c", 40)
	provider := NewGitHubProvider((&scriptedGh{}).run, []string{"github.com"}, defaultLimits())
	cases := []struct {
		first   map[string]any
		later   map[string]any
		message string
	}{
		{reviewFirstPageFixture(map[string]any{"pageInfo": map[string]any{"hasNextPage": true, "endCursor": nil}, "nodes": []any{}}, head, nil, nil, nil),
			nil, "GitHub review thread pagination did not advance"},
		{reviewFirstPageFixture(pageOf([]any{}, strPtr("threads-1")), head, nil, nil, nil),
			map[string]any{"threads-1": reviewNextPageFixture(pageOf([]any{}, strPtr("threads-1")), head)},
			"GitHub review thread pagination did not advance"},
		{reviewFirstPageFixture(pageOf([]any{threadNodeFixture("t1", map[string]any{"comments": pageOf(
			[]any{threadCommentFixture("c1", nil)}, strPtr("comments-1"))}, nil)}, nil), head, nil, nil, nil),
			nil, "GitHub review comment pagination did not advance"},
	}
	for _, entry := range cases {
		reader := &threadReader{first: entry.first, later: entry.later, comments: map[string]any{
			"comments-1": map[string]any{"data": map[string]any{"node": map[string]any{
				"comments": pageOf([]any{}, strPtr("comments-1"))}}}}}
		result := provider.readReviewWith(reader.read, pull(7), head)
		if result.Failure == nil || result.Failure.Message != entry.message {
			t.Fatalf("%s: %+v", entry.message, result)
		}
	}
}

func TestReadReviewThreadsReportsMissingAndUnexpected(t *testing.T) {
	head := rep("c", 40)
	provider := NewGitHubProvider((&scriptedGh{}).run, []string{"github.com"}, defaultLimits())
	cases := []struct {
		first any
		want  forge.ForgeFailure
	}{
		{map[string]any{"data": map[string]any{"viewer": map[string]any{"login": "octo"}, "repository": map[string]any{
			"isArchived": false, "viewerPermission": "READ", "pullRequest": nil}}},
			forge.ForgeFailure{Code: forge.FailureNotFound, Message: "pull request 7 was not found"}},
		{map[string]any{"data": map[string]any{"viewer": map[string]any{"login": "octo"}, "repository": nil}},
			forge.ForgeFailure{Code: forge.FailureNotFound, Message: "pull request 7 was not found"}},
		{map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{"id": "pull-7"}}}},
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitHub response to the review thread read"}},
	}
	for _, entry := range cases {
		reader := &threadReader{first: entry.first}
		result := provider.readReviewWith(reader.read, pull(7), head)
		if result.Failure == nil || !reflect.DeepEqual(*result.Failure, entry.want) {
			t.Fatalf("%v: %+v", entry.want, result)
		}
	}
}

// readReviewWith runs the review read through a reader double.
func (p *GitHubProvider) readReviewWith(reader GraphqlReader, ref forge.ChangeRequestRef, headSha string) forge.Result[forge.ForgeReviewData] {
	value, failure, err := readReviewThreads(reader, ref, headSha, ReviewLimits{
		MaxReviewThreads: p.limits.MaxReviewThreads, MaxOutputBytes: p.limits.MaxOutputBytes}, context.Background())
	if err != nil {
		return forge.Failed[forge.ForgeReviewData](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure != nil {
		return forge.Failed[forge.ForgeReviewData](*failure)
	}
	return forge.Read(value)
}

func TestReadReviewRefusesUnconfiguredHostAndUnsafeHead(t *testing.T) {
	provider := NewGitHubProvider((&scriptedGh{}).run, []string{"github.com"}, defaultLimits())
	foreign := forge.ForgeRepository{Forge: "github", Host: "ghe.other.example", Owner: "octo", Name: "demo"}
	result := provider.ReadReview(context.Background(), pull(7, foreign), rep("c", 40))
	if result.Failure == nil || result.Failure.Message != `forge-github: host "ghe.other.example" is not configured` {
		t.Fatalf("foreign = %+v", result)
	}
	result = provider.ReadReview(context.Background(), pull(7), "main")
	if result.Failure == nil || result.Failure.Message != `forge-github: invalid head commit "main"` {
		t.Fatalf("unsafe = %+v", result)
	}
}

func TestReadReviewThreadsKeepsThreadsBeforeABudgetPage(t *testing.T) {
	head := rep("c", 40)
	first := reviewFirstPageFixture(pageOf([]any{threadNodeFixture("t1",
		map[string]any{"comments": pageOf([]any{threadCommentFixture("c1", nil)}, strPtr("comments-1"))}, nil)}, strPtr("threads-1")),
		head, nil, nil, nil)
	size := len(compactJSON(parsed(first)))
	comments := map[string]any{"comments-1": map[string]any{"data": map[string]any{"node": map[string]any{
		"comments": pageOf([]any{threadCommentFixture("c2", nil)}, nil)}}}}
	threads := map[string]any{"threads-1": reviewNextPageFixture(pageOf([]any{threadNodeFixture("t2", nil, nil)}, nil), head)}
	provider := NewGitHubProvider((&scriptedGh{}).run, []string{"github.com"}, defaultLimits())
	provider.limits.MaxOutputBytes = size + 10
	result := provider.readReviewWith((&threadReader{first: first, later: threads, comments: comments}).read, pull(7), head)
	if result.Failure != nil || !result.Value.Truncated || len(result.Value.Threads) != 0 {
		t.Fatalf("comment budget: %+v", result)
	}
	commentBytes := len(compactJSON(parsed(comments["comments-1"])))
	provider.limits.MaxOutputBytes = size + commentBytes + 10
	result = provider.readReviewWith((&threadReader{first: first, later: threads, comments: comments}).read, pull(7), head)
	if result.Failure != nil || !result.Value.Truncated || len(result.Value.Threads) != 1 {
		t.Fatalf("thread budget: %+v", result)
	}
}

func TestReadReviewThreadsReportsNoViewerAndForeignPendingReview(t *testing.T) {
	head := rep("c", 40)
	node := reviewFirstPageFixture(pageOf([]any{}, nil), head, nil, map[string]any{"reviews": map[string]any{"nodes": []any{
		map[string]any{"id": "review-2", "viewerDidAuthor": false, "comments": map[string]any{"totalCount": 1}}}}}, nil)
	node["data"].(map[string]any)["viewer"] = nil
	provider := NewGitHubProvider((&scriptedGh{}).run, []string{"github.com"}, defaultLimits())
	result := provider.readReviewWith((&threadReader{first: node}).read, pull(7), head)
	if result.Failure != nil || result.Value.Viewer != nil || result.Value.PendingReview != nil {
		t.Fatalf("result = %+v", result)
	}
}
