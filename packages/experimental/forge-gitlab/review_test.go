// Port of DSH tests/review.spec.ts.

package forgegitlab

import (
	"context"
	"encoding/json"
	"reflect"
	"sync"
	"testing"
	"time"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

var reviewContext = context.Background()

const (
	reviewHead = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	reviewOld  = "9999999999999999999999999999999999999999"
)

// reviewLimits are the bounds of the review tests.
var reviewLimits = ReviewLimits{MaxReviewThreads: 1000, MaxOutputBytes: 8_000_000, MaxConcurrentRequests: 2}

// reviewPositionJSON is a diff note position on the new side of src/a.ts at head.
func reviewPositionJSON(overrides ...map[string]any) map[string]any {
	position := map[string]any{
		"base_sha": repeated("b"), "start_sha": repeated("b"), "head_sha": reviewHead, "old_path": "src/a.ts",
		"new_path": "src/a.ts", "position_type": "text", "old_line": nil, "new_line": 12, "line_range": nil,
	}
	for _, override := range overrides {
		for key, value := range override {
			position[key] = value
		}
	}
	return position
}

// reviewNoteJSON is one note, a diff note on position unless overridden.
func reviewNoteJSON(id int, overrides ...map[string]any) map[string]any {
	note := map[string]any{
		"id": id, "type": "DiffNote", "body": "Note " + jsInt(id), "system": false, "created_at": "2026-11-10T08:00:00Z",
		"resolved": false, "author": map[string]any{"username": "lin", "avatar_url": "https://avatar/lin"},
		"position": reviewPositionJSON(),
	}
	for _, override := range overrides {
		for key, value := range override {
			note[key] = value
		}
	}
	return note
}

// reviewRightsPage is one page of the permission query.
func reviewRightsPage(overrides ...map[string]any) GlabOutput {
	viewer := any(map[string]any{"username": "octo", "avatarUrl": "https://avatar/octo"})
	createNote := false
	reviewers := []any{}
	discussions := []any{}
	var next any
	fields := map[string]any{}
	for _, override := range overrides {
		for key, value := range override {
			fields[key] = value
		}
	}
	if value, present := fields["viewer"]; present {
		viewer = value
	}
	if value, present := fields["createNote"]; present {
		createNote = value.(bool)
	}
	if value, present := fields["reviewers"]; present {
		for _, username := range value.([]string) {
			reviewers = append(reviewers, map[string]any{"username": username})
		}
	}
	if value, present := fields["discussions"]; present {
		discussions = value.([]any)
	}
	if value, present := fields["next"]; present {
		next = value
	}
	return jsonOutput(map[string]any{"data": map[string]any{
		"currentUser": viewer,
		"project": map[string]any{"mergeRequest": map[string]any{
			"userPermissions": map[string]any{"createNote": createNote},
			"reviewers":       map[string]any{"nodes": reviewers},
			"discussions": map[string]any{
				"pageInfo": map[string]any{"hasNextPage": next != nil, "endCursor": next},
				"nodes":    discussions,
			},
		}},
	}})
}

// rightsOf is the rights the permission query lists on one discussion and its
// notes.
func rightsOf(id string, resolve bool, admin []int, resolvable bool, others []int, moreNotes bool) map[string]any {
	nodes := []any{}
	for _, note := range admin {
		nodes = append(nodes, map[string]any{"id": "gid://gitlab/DiffNote/" + jsInt(note), "userPermissions": map[string]any{"adminNote": true}})
	}
	for _, note := range others {
		nodes = append(nodes, map[string]any{"id": "gid://gitlab/DiffNote/" + jsInt(note), "userPermissions": map[string]any{"adminNote": false}})
	}
	return map[string]any{"id": "gid://gitlab/Discussion/" + id, "resolvable": resolvable,
		"userPermissions": map[string]any{"resolveNote": resolve},
		"notes":           map[string]any{"pageInfo": map[string]any{"hasNextPage": moreNotes}, "nodes": nodes}}
}

// reviewGitLab answers discussions pages, versions, rights, drafts, and
// approvals.
type reviewAnswers struct {
	rights    func(cursor any) GlabOutput
	drafts    GlabOutput
	approvals GlabOutput
}

// reviewGlab is the fake `glab` of the review tests.
func reviewGlab(t *testing.T, pages [][]any, versions any, answers reviewAnswers) *fakeGlab {
	t.Helper()
	if versions == nil {
		versions = []any{map[string]any{"id": 2, "head_commit_sha": reviewHead, "state": "collected"}}
	}
	return newFakeGlab(func(path string, call glabCall) (GlabOutput, error) {
		switch {
		case path == "graphql":
			if answers.rights != nil {
				return answers.rights(sentBodyOf(t, call).Variables["cursor"]), nil
			}
			return reviewRightsPage(), nil
		case endsWith(path, "/draft_notes"):
			if answers.drafts.Stdout != "" || answers.drafts.Stderr != "" || answers.drafts.ExitCode != 0 {
				return answers.drafts, nil
			}
			return jsonOutput([]any{}), nil
		case endsWith(path, "/approvals"):
			if answers.approvals.Stdout != "" || answers.approvals.Stderr != "" || answers.approvals.ExitCode != 0 {
				return answers.approvals, nil
			}
			return jsonOutput(map[string]any{"user_has_approved": false, "user_can_approve": false}), nil
		case contains(path, "/versions"):
			return jsonOutput(versions), nil
		}
		page := pageNumber(path)
		if page >= 1 && page <= len(pages) {
			return jsonOutput(pages[page-1]), nil
		}
		return jsonOutput([]any{}), nil
	})
}

// discussionOfNotes is one discussion whose notes are given.
func discussionOfNotes(id string, notes []any) map[string]any {
	return map[string]any{"id": id, "notes": notes}
}

// reviewThreadsOf reads the threads of the fixture merge request.
func reviewThreadsOf(t *testing.T, glab *fakeGlab, limits ReviewLimits,
	filePatch VersionFilePatch) (forge.ForgeReviewData, *forge.ForgeFailure, error) {
	t.Helper()
	if filePatch == nil {
		filePatch = func(PositionFile) (string, bool, error) {
			t.Error("the file patch was read")
			return "", false, nil
		}
	}
	return ReadReviewThreads(reviewContext, NewGitLabApi(glab.run), merge(6), reviewHead, limits, filePatch)
}

func TestMapsDiscussionsOnFilesToThreadsAtTheHead(t *testing.T) {
	glab := reviewGlab(t, [][]any{{
		discussionOfNotes("d1", []any{reviewNoteJSON(1, map[string]any{"resolved": true}),
			reviewNoteJSON(2, map[string]any{"type": "DiffNote", "system": true, "body": "changed this line"}),
			reviewNoteJSON(3, map[string]any{"position": nil, "author": nil})}),
		discussionOfNotes("d2", []any{reviewNoteJSON(4, map[string]any{"type": nil, "position": nil})}),
		discussionOfNotes("d3", []any{reviewNoteJSON(5, map[string]any{"position": reviewPositionJSON(map[string]any{"position_type": "image"})})}),
		discussionOfNotes("d4", []any{}),
		discussionOfNotes("d5", []any{reviewNoteJSON(6, map[string]any{"position": reviewPositionJSON(map[string]any{"position_type": "file", "new_line": nil})})}),
		discussionOfNotes("d6", []any{reviewNoteJSON(7, map[string]any{"position": reviewPositionJSON(map[string]any{
			"old_line": 4, "new_line": nil, "old_path": "src/old.ts", "new_path": "src/new.ts"})})}),
		discussionOfNotes("d7", []any{reviewNoteJSON(8, map[string]any{"position": reviewPositionJSON(map[string]any{
			"old_line": 5, "new_line": nil, "old_path": nil, "new_path": "src/b.ts"})})}),
		discussionOfNotes("d8", []any{reviewNoteJSON(9, map[string]any{"position": reviewPositionJSON(map[string]any{
			"new_path": nil, "old_path": "src/gone.ts"})})}),
		discussionOfNotes("d9", []any{reviewNoteJSON(10, map[string]any{"position": reviewPositionJSON(map[string]any{
			"new_path": nil, "old_path": nil, "new_line": nil})})}),
	}}, nil, reviewAnswers{})
	read, failure, err := reviewThreadsOf(t, glab, reviewLimits, nil)
	if err != nil || failure != nil {
		t.Fatalf("ReadReviewThreads = %v, %v", failure, err)
	}
	if read.HeadSha != reviewHead || read.Viewer == nil || *read.Viewer != "octo" || read.Truncated ||
		read.PendingReview != nil || read.ViewerCanReview || len(read.ReviewEvents) != 0 {
		t.Fatalf("read = %+v", read)
	}
	if len(read.Threads) != 6 {
		t.Fatalf("threads = %d", len(read.Threads))
	}
	head := reviewHead
	first := read.Threads[0]
	if first.ID != "d1" || first.Path != "src/a.ts" || first.Side != "R" || first.Subject != "line" || !first.Resolved ||
		first.ViewerCanReply || first.ViewerCanResolve || first.DiffHunk != nil {
		t.Errorf("first thread = %+v", first)
	}
	wantAnchor := forge.ForgeAnchor{Commit: head, StartLine: 12, EndLine: 12}
	if first.Current == nil || *first.Current != wantAnchor || first.Original == nil || *first.Original != wantAnchor {
		t.Errorf("first anchor = %+v / %+v", first.Current, first.Original)
	}
	if len(first.Comments) != 2 {
		t.Fatalf("first comments = %+v", first.Comments)
	}
	url := "https://" + host + "/group/sub/app/-/merge_requests/6#note_1"
	avatar := "https://avatar/lin"
	wantComment := forge.ForgeReviewComment{ID: "1", Author: &forge.ForgeCommentAuthor{Login: "lin", AvatarURL: &avatar},
		Body: "Note 1", CreatedAt: "2026-11-10T08:00:00Z", URL: &url}
	if !reflect.DeepEqual(first.Comments[0], wantComment) {
		t.Errorf("first comment = %#v\nwant %#v", first.Comments[0], wantComment)
	}
	if first.Comments[1].Author != nil || first.Comments[1].ID != "3" {
		t.Errorf("second comment = %+v", first.Comments[1])
	}
	byID := map[forge.ForgeThreadID]forge.ForgeReviewThread{}
	for _, thread := range read.Threads {
		byID[thread.ID] = thread
	}
	if thread := byID["d5"]; thread.Path != "src/a.ts" || thread.Side != "R" || thread.Subject != "file" ||
		thread.Current != nil || thread.Original != nil || thread.DiffHunk != nil {
		t.Errorf("d5 = %+v", thread)
	}
	if thread := byID["d6"]; thread.Path != "src/old.ts" || thread.Side != "L" || thread.Current == nil ||
		thread.Current.StartLine != 4 || thread.Current.EndLine != 4 {
		t.Errorf("d6 = %+v", thread)
	}
	if thread := byID["d7"]; thread.Path != "src/b.ts" || thread.Side != "L" {
		t.Errorf("d7 = %+v", thread)
	}
	if thread := byID["d8"]; thread.Path != "src/gone.ts" || thread.Side != "R" || thread.Subject != "line" {
		t.Errorf("d8 = %+v", thread)
	}
	if thread := byID["d9"]; thread.Path != "" || thread.Side != "R" || thread.Subject != "file" ||
		thread.Current != nil || thread.Original != nil {
		t.Errorf("d9 = %+v", thread)
	}
	paths := []string{}
	for _, call := range glab.recorded() {
		paths = append(paths, lastArg(call))
	}
	for _, want := range []string{mrPath(6) + "/discussions?per_page=100&page=1", mrPath(6) + "/versions?per_page=100",
		mrPath(6) + "/draft_notes", mrPath(6) + "/approvals"} {
		found := false
		for _, path := range paths {
			if path == want {
				found = true
			}
		}
		if !found {
			t.Errorf("no call for %q in %v", want, paths)
		}
	}
	for _, call := range glab.recorded() {
		if contains(joinArgs(call.Args), "graphql") {
			body := sentBodyOf(t, call)
			if body.Query != PermissionsQuery || !reflect.DeepEqual(body.Variables,
				map[string]any{"path": "group/sub/app", "iid": "6", "cursor": nil}) {
				t.Errorf("permissions read = %+v", body)
			}
		}
	}
}

// joinArgs joins args with spaces.
func joinArgs(args []string) string {
	result := ""
	for index, arg := range args {
		if index > 0 {
			result += " "
		}
		result += arg
	}
	return result
}

func TestFindsARangesFirstLineFromItsLength(t *testing.T) {
	rangeOf := func(start, end map[string]any) map[string]any {
		return map[string]any{"start": start, "end": end}
	}
	glab := reviewGlab(t, [][]any{{
		discussionOfNotes("moved", []any{reviewNoteJSON(1, map[string]any{"position": reviewPositionJSON(map[string]any{
			"new_line": 20, "line_range": rangeOf(map[string]any{"old_line": nil, "new_line": 9}, map[string]any{"old_line": nil, "new_line": 14})})})}),
		discussionOfNotes("top", []any{reviewNoteJSON(2, map[string]any{"position": reviewPositionJSON(map[string]any{
			"new_line": 3, "line_range": rangeOf(map[string]any{"old_line": nil, "new_line": 10}, map[string]any{"old_line": nil, "new_line": 14})})})}),
		discussionOfNotes("mixed", []any{reviewNoteJSON(3, map[string]any{"position": reviewPositionJSON(map[string]any{
			"new_line": 8, "line_range": rangeOf(map[string]any{"old_line": 7, "new_line": nil}, map[string]any{"old_line": nil, "new_line": 8})})})}),
		discussionOfNotes("backwards", []any{reviewNoteJSON(4, map[string]any{"position": reviewPositionJSON(map[string]any{
			"new_line": 8, "line_range": rangeOf(map[string]any{"old_line": nil, "new_line": 9}, map[string]any{"old_line": nil, "new_line": 5})})})}),
		discussionOfNotes("left", []any{reviewNoteJSON(5, map[string]any{"position": reviewPositionJSON(map[string]any{
			"old_line": 6, "new_line": nil, "line_range": rangeOf(map[string]any{"old_line": 4, "new_line": nil}, map[string]any{"old_line": 6, "new_line": nil})})})}),
	}}, nil, reviewAnswers{})
	read, failure, err := reviewThreadsOf(t, glab, reviewLimits, nil)
	if err != nil || failure != nil {
		t.Fatalf("ReadReviewThreads = %v, %v", failure, err)
	}
	type lines struct {
		id         forge.ForgeThreadID
		start, end int
	}
	got := []lines{}
	for _, thread := range read.Threads {
		if thread.Current == nil {
			t.Errorf("thread %s has no current position", thread.ID)
			continue
		}
		got = append(got, lines{thread.ID, thread.Current.StartLine, thread.Current.EndLine})
	}
	want := []lines{{"moved", 15, 20}, {"top", 1, 3}, {"mixed", 8, 8}, {"backwards", 8, 8}, {"left", 4, 6}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ranges = %v; want %v", got, want)
	}
}

func TestGivesOutdatedThreadsTheHunkOfTheirPosition(t *testing.T) {
	versions := []any{
		map[string]any{"id": 3, "head_commit_sha": reviewHead, "state": "collected"},
		map[string]any{"id": 2, "head_commit_sha": reviewOld, "state": "collected"},
		map[string]any{"id": 1, "head_commit_sha": repeated("8")},
		map[string]any{"id": 0, "head_commit_sha": repeated("7"), "state": "without_files"},
	}
	glab := reviewGlab(t, [][]any{{
		discussionOfNotes("kept", []any{reviewNoteJSON(1, map[string]any{"position": reviewPositionJSON(map[string]any{"head_sha": reviewOld, "new_line": 2})})}),
		discussionOfNotes("dropped", []any{reviewNoteJSON(2, map[string]any{"position": reviewPositionJSON(map[string]any{
			"head_sha": repeated("7"), "base_sha": repeated("6"), "new_line": 2})})}),
		discussionOfNotes("unknown", []any{reviewNoteJSON(3, map[string]any{"position": reviewPositionJSON(map[string]any{
			"head_sha": repeated("5"), "new_line": 2, "old_path": nil})})}),
		discussionOfNotes("renamed", []any{reviewNoteJSON(4, map[string]any{"position": reviewPositionJSON(map[string]any{
			"head_sha": repeated("5"), "new_line": 2, "new_path": nil, "old_path": "src/was.ts"})})}),
	}}, versions, reviewAnswers{})
	patch := "--- a/src/a.ts\n+++ b/src/a.ts\n@@ -1,2 +1,2 @@\n a\n-b\n+B\n"
	files := []PositionFile{}
	var filesMu sync.Mutex
	filePatch := func(file PositionFile) (string, bool, error) {
		filesMu.Lock()
		files = append(files, file)
		filesMu.Unlock()
		return patch, true, nil
	}
	read, failure, err := reviewThreadsOf(t, glab, reviewLimits, filePatch)
	if err != nil || failure != nil {
		t.Fatalf("ReadReviewThreads = %v, %v", failure, err)
	}
	hunk := "@@ -1,2 +1,2 @@\n a\n-b\n+B"
	type row struct {
		id      forge.ForgeThreadID
		current *forge.ForgeAnchor
		commit  string
		hunk    *string
	}
	got := []row{}
	for _, thread := range read.Threads {
		commit := ""
		if thread.Original != nil {
			commit = thread.Original.Commit
		}
		got = append(got, row{thread.ID, thread.Current, commit, thread.DiffHunk})
	}
	want := []row{
		{"kept", nil, reviewOld, &hunk},
		{"dropped", nil, repeated("7"), &hunk},
		{"unknown", nil, repeated("5"), &hunk},
		{"renamed", nil, repeated("5"), &hunk},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("threads = %v; want %v", got, want)
	}
	two := 2
	wantFiles := []PositionFile{
		{Version: &two, BaseSha: repeated("b"), HeadSha: reviewOld, OldPath: "src/a.ts", NewPath: "src/a.ts"},
		{Version: nil, BaseSha: repeated("6"), HeadSha: repeated("7"), OldPath: "src/a.ts", NewPath: "src/a.ts"},
		{Version: nil, BaseSha: repeated("b"), HeadSha: repeated("5"), OldPath: "src/a.ts", NewPath: "src/a.ts"},
		{Version: nil, BaseSha: repeated("b"), HeadSha: repeated("5"), OldPath: "src/was.ts", NewPath: "src/was.ts"},
	}
	for _, wantFile := range wantFiles {
		found := false
		for _, file := range files {
			if reflect.DeepEqual(file, wantFile) {
				found = true
			}
		}
		if !found {
			t.Errorf("no patch read for %+v in %+v", wantFile, files)
		}
	}
}

func TestReadsFurtherPagesAndStopsAtTheLimits(t *testing.T) {
	full := []any{}
	for index := 0; index < 100; index++ {
		full = append(full, discussionOfNotes("p1-"+jsInt(index), []any{reviewNoteJSON(index)}))
	}
	second := []any{discussionOfNotes("p2-0", []any{reviewNoteJSON(200)})}
	read, failure, err := reviewThreadsOf(t, reviewGlab(t, [][]any{full, second}, nil, reviewAnswers{}), reviewLimits, nil)
	if err != nil || failure != nil {
		t.Fatalf("ReadReviewThreads = %v, %v", failure, err)
	}
	if read.Truncated || len(read.Threads) != 101 {
		t.Errorf("read = truncated %v, %d threads", read.Truncated, len(read.Threads))
	}
	capped := reviewLimits
	capped.MaxReviewThreads = 3
	read, failure, err = reviewThreadsOf(t, reviewGlab(t, [][]any{full, second}, nil, reviewAnswers{}), capped, nil)
	if err != nil || failure != nil {
		t.Fatalf("capped ReadReviewThreads = %v, %v", failure, err)
	}
	if !read.Truncated || len(read.Threads) != 3 {
		t.Errorf("capped = truncated %v, %d threads", read.Truncated, len(read.Threads))
	}
	bytes := jsJSONBytes(jsonValueFor(full))
	over := reviewLimits
	over.MaxOutputBytes = bytes + 10
	read, failure, err = reviewThreadsOf(t, reviewGlab(t, [][]any{full, second}, nil, reviewAnswers{}), over, nil)
	if err != nil || failure != nil {
		t.Fatalf("over ReadReviewThreads = %v, %v", failure, err)
	}
	if !read.Truncated || len(read.Threads) == 0 {
		t.Errorf("over = truncated %v, %d threads", read.Truncated, len(read.Threads))
	}
	kept := 0
	for _, thread := range read.Threads {
		kept += jsJSONBytes(thread)
	}
	if kept > bytes+10 {
		t.Errorf("kept threads hold %d bytes over the %d limit", kept, bytes+10)
	}
	tight := reviewLimits
	tight.MaxOutputBytes = 10
	_, failure, err = reviewThreadsOf(t, reviewGlab(t, [][]any{full}, nil, reviewAnswers{}), tight, nil)
	if err != nil || failure == nil || *failure != (forge.ForgeFailure{Code: forge.FailureTooLarge,
		Message: "the discussions of merge request 6 exceed maxOutputBytes"}) {
		t.Errorf("tight = %v, %v", failure, err)
	}
}

func TestReportsAMovedHeadAfterTheDiscussions(t *testing.T) {
	cases := []struct {
		label    string
		versions any
		want     forge.ForgeFailure
	}{
		{"moved head", []any{map[string]any{"id": 3, "head_commit_sha": repeated("c")}},
			forge.ForgeFailure{Code: forge.FailureStale, Message: "the merge request head moved from " + reviewHead + " to " + repeated("c")}},
		{"no versions", []any{},
			forge.ForgeFailure{Code: forge.FailureStale, Message: "the merge request head moved from " + reviewHead + " to no diff version"}},
		{"an unexpected listing", map[string]any{"message": "nope"},
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitLab response to the discussion read"}},
	}
	for _, entry := range cases {
		glab := reviewGlab(t, [][]any{{}}, entry.versions, reviewAnswers{})
		_, failure, err := reviewThreadsOf(t, glab, reviewLimits, nil)
		if err != nil || failure == nil || *failure != entry.want {
			t.Errorf("%s: failure = %v, %v; want %+v", entry.label, failure, err, entry.want)
		}
	}
}

func TestReportsFailedAndUnexpectedReviewReads(t *testing.T) {
	read := func(glab *fakeGlab) (forge.ForgeReviewData, *forge.ForgeFailure, error) {
		return reviewThreadsOf(t, glab, reviewLimits, nil)
	}
	notFound := forge.ForgeFailure{Code: forge.FailureNotFound, Message: "(HTTP 404)"}
	unexpected := forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitLab response to the discussion read"}
	permission := forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitLab response to the permission read"}
	cases := []struct {
		label  string
		answer func(path string, call glabCall) (GlabOutput, error)
		want   forge.ForgeFailure
	}{
		{"a refused discussion", func(path string, call glabCall) (GlabOutput, error) {
			if path == "graphql" {
				return reviewRightsPage(), nil
			}
			return failed("", 1, "glab: (HTTP 404)"), nil
		}, notFound},
		{"an unexpected discussion", func(path string, call glabCall) (GlabOutput, error) {
			if path == "graphql" {
				return reviewRightsPage(), nil
			}
			return jsonOutput(map[string]any{"discussions": "nope"}), nil
		}, unexpected},
		{"a refused draft read", func(path string, call glabCall) (GlabOutput, error) {
			if endsWith(path, "/draft_notes") {
				return failed("", 1, "glab: (HTTP 403)"), nil
			}
			return reviewReadDefault(path, call), nil
		}, forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "(HTTP 403)"}},
		{"an unexpected draft read", func(path string, call glabCall) (GlabOutput, error) {
			if endsWith(path, "/draft_notes") {
				return jsonOutput(map[string]any{"drafts": "nope"}), nil
			}
			return reviewReadDefault(path, call), nil
		}, forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitLab response to the draft note read"}},
		{"a refused permission read", func(path string, call glabCall) (GlabOutput, error) {
			if path == "graphql" {
				return failed("", 1, "glab: (HTTP 404)"), nil
			}
			return reviewReadDefault(path, call), nil
		}, notFound},
		{"an unexpected permission read", func(path string, call glabCall) (GlabOutput, error) {
			if path == "graphql" {
				return jsonOutput(map[string]any{"data": map[string]any{"currentUser": nil, "project": nil}}), nil
			}
			return reviewReadDefault(path, call), nil
		}, permission},
		{"a permission read that is not a project", func(path string, call glabCall) (GlabOutput, error) {
			if path == "graphql" {
				return jsonOutput(map[string]any{"data": map[string]any{"project": "nope"}}), nil
			}
			return reviewReadDefault(path, call), nil
		}, permission},
		{"a refused version read", func(path string, call glabCall) (GlabOutput, error) {
			if contains(path, "/versions") {
				return failed("", 1, "glab: (HTTP 500)"), nil
			}
			return reviewReadDefault(path, call), nil
		}, forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "(HTTP 500)"}},
	}
	for _, entry := range cases {
		glab := newFakeGlab(entry.answer)
		_, failure, err := read(glab)
		if err != nil || failure == nil || *failure != entry.want {
			t.Errorf("%s: failure = %v, %v; want %+v", entry.label, failure, err, entry.want)
		}
	}
	// A read without a viewer names none.
	anonymous := reviewGlab(t, [][]any{{}}, nil, reviewAnswers{rights: func(any) GlabOutput {
		return reviewRightsPage(map[string]any{"viewer": nil})
	}})
	read2, failure, err := reviewThreadsOf(t, anonymous, reviewLimits, nil)
	if err != nil || failure != nil || read2.Viewer != nil {
		t.Errorf("anonymous read = %v, %v", failure, err)
	}
}

// reviewReadDefault is the default answer of a review read.
func reviewReadDefault(path string, call glabCall) GlabOutput {
	switch {
	case path == "graphql":
		return reviewRightsPage()
	case endsWith(path, "/draft_notes"):
		return jsonOutput([]any{})
	case endsWith(path, "/approvals"):
		return jsonOutput(map[string]any{"user_has_approved": false, "user_can_approve": false})
	case contains(path, "/versions"):
		return jsonOutput([]any{map[string]any{"id": 2, "head_commit_sha": reviewHead, "state": "collected"}})
	}
	return jsonOutput([]any{})
}

func TestGrantsTheRightsGitLabListsAndNonePastTheLimit(t *testing.T) {
	pages := map[string]GlabOutput{
		"":   reviewRightsPage(map[string]any{"createNote": true, "next": "c1", "discussions": []any{rightsOf("d1", true, []int{1}, true, []int{2}, false), rightsOf("d2", true, []int{}, false, []int{}, false)}}),
		"c1": reviewRightsPage(map[string]any{"createNote": false, "discussions": []any{rightsOf("d3", false, []int{4}, true, []int{}, false)}}),
	}
	glab := reviewGlab(t, [][]any{{discussionOfNotes("d1", []any{reviewNoteJSON(1), reviewNoteJSON(2)}),
		discussionOfNotes("d2", []any{reviewNoteJSON(3)}), discussionOfNotes("d3", []any{reviewNoteJSON(4)})}}, nil,
		reviewAnswers{rights: func(cursor any) GlabOutput {
			key := ""
			if cursor != nil {
				key = cursor.(string)
			}
			if page, present := pages[key]; present {
				return page
			}
			return jsonOutput(map[string]any{})
		}})
	read, failure, err := reviewThreadsOf(t, glab, reviewLimits, nil)
	if err != nil || failure != nil {
		t.Fatalf("ReadReviewThreads = %v, %v", failure, err)
	}
	type row struct {
		id             forge.ForgeThreadID
		reply, resolve bool
		edits          []bool
	}
	got := []row{}
	for _, thread := range read.Threads {
		edits := []bool{}
		for _, comment := range thread.Comments {
			edits = append(edits, comment.ViewerCanEdit)
		}
		got = append(got, row{thread.ID, thread.ViewerCanReply, thread.ViewerCanResolve, edits})
	}
	want := []row{{"d1", true, true, []bool{true, false}}, {"d2", true, false, []bool{false}}, {"d3", true, false, []bool{true}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rights = %v; want %v", got, want)
	}
	if !read.ViewerCanReview || !reflect.DeepEqual(read.ReviewEvents, []forge.ForgeReviewEvent{forge.ReviewEventComment}) {
		t.Errorf("review rights = %+v", read)
	}
	// The first page alone passes the byte limit, so the rights of the later
	// page are left unread.
	wide := reviewRightsPage(map[string]any{"discussions": discussionsOf(rightsOf, 20), "next": "c1"})
	answer, _ := jsParseJSON(wide.Stdout)
	data := answer.(map[string]any)["data"]
	bytes := jsJSONBytes(data)
	capped := reviewLimits
	capped.MaxOutputBytes = bytes - 1
	limited := reviewGlab(t, [][]any{{discussionOfNotes("d3", []any{reviewNoteJSON(4)})}}, nil,
		reviewAnswers{rights: func(cursor any) GlabOutput {
			if cursor == nil {
				return wide
			}
			return pages["c1"]
		}})
	short, failure, err := reviewThreadsOf(t, limited, capped, nil)
	if err != nil || failure != nil {
		t.Fatalf("capped ReadReviewThreads = %v, %v", failure, err)
	}
	if len(short.Threads) != 1 || len(short.Threads[0].Comments) != 1 || short.Threads[0].Comments[0].ViewerCanEdit {
		t.Errorf("capped threads = %+v", short.Threads)
	}
	if !short.Truncated {
		t.Error("capped read is not truncated")
	}
	graphqlCalls := 0
	for _, call := range limited.recorded() {
		if contains(joinArgs(call.Args), "graphql") {
			graphqlCalls++
		}
	}
	if graphqlCalls != 1 {
		t.Errorf("permission reads = %d", graphqlCalls)
	}
	// A discussion with more notes than one page leaves their rights unread.
	long := reviewGlab(t, [][]any{{discussionOfNotes("d1", []any{reviewNoteJSON(1)})}}, nil,
		reviewAnswers{rights: func(any) GlabOutput {
			return reviewRightsPage(map[string]any{"discussions": []any{rightsOf("d1", true, []int{1}, true, []int{}, true)}})
		}})
	longRead, failure, err := reviewThreadsOf(t, long, reviewLimits, nil)
	if err != nil || failure != nil || !longRead.Truncated {
		t.Errorf("long notes read = %v, %v, truncated %v", failure, err, longRead.Truncated)
	}
	plain, failure, err := reviewThreadsOf(t, glab, reviewLimits, nil)
	if err != nil || failure != nil || plain.Truncated {
		t.Errorf("plain read truncated = %v", plain.Truncated)
	}
}

// discussionsOf builds count discussions with their rights.
func discussionsOf(rights func(string, bool, []int, bool, []int, bool) map[string]any, count int) []any {
	list := []any{}
	for index := 0; index < count; index++ {
		list = append(list, rights("x"+jsInt(index), true, []int{100 + index}, true, []int{}, false))
	}
	return list
}

func TestDropsTheThreadsWhoseHunksPassTheLimit(t *testing.T) {
	outdated := func(id string, line int) map[string]any {
		return discussionOfNotes(id, []any{reviewNoteJSON(line, map[string]any{"position": reviewPositionJSON(map[string]any{
			"head_sha": reviewOld, "new_line": line})})})
	}
	lines := ""
	for line := 0; line < 40; line++ {
		lines += " " + padRight("x", 40, "x") + jsInt(line) + "\n"
	}
	hunk := "--- a/src/a.ts\n+++ b/src/a.ts\n@@ -1,40 +1,40 @@\n" + lines
	versions := []any{map[string]any{"id": 3, "head_commit_sha": reviewHead}, map[string]any{"id": 2, "head_commit_sha": reviewOld}}
	glab := reviewGlab(t, [][]any{{outdated("d1", 39), outdated("d2", 40)}}, versions, reviewAnswers{})
	limits := reviewLimits
	limits.MaxOutputBytes = 3000
	read, failure, err := reviewThreadsOf(t, glab, limits, func(PositionFile) (string, bool, error) { return hunk, true, nil })
	if err != nil || failure != nil {
		t.Fatalf("ReadReviewThreads = %v, %v", failure, err)
	}
	if !read.Truncated || len(read.Threads) != 1 || read.Threads[0].ID != "d1" {
		t.Errorf("threads = %+v", read.Threads)
	}
}

func TestOffersReviewDecisions(t *testing.T) {
	cases := []struct {
		label     string
		rights    map[string]any
		approvals GlabOutput
		events    []forge.ForgeReviewEvent
	}{
		{"a user who may only comment", map[string]any{}, jsonOutput(map[string]any{"user_has_approved": false, "user_can_approve": false}),
			[]forge.ForgeReviewEvent{forge.ReviewEventComment}},
		{"a user who may approve", map[string]any{}, jsonOutput(map[string]any{"user_has_approved": false, "user_can_approve": true}),
			[]forge.ForgeReviewEvent{forge.ReviewEventComment, forge.ReviewEventApprove}},
		{"a user who approved", map[string]any{}, jsonOutput(map[string]any{"user_has_approved": true, "user_can_approve": false}),
			[]forge.ForgeReviewEvent{forge.ReviewEventComment, forge.ReviewEventApprove}},
		{"a reviewer", map[string]any{"reviewers": []string{"other", "OCTO"}},
			jsonOutput(map[string]any{"user_has_approved": false, "user_can_approve": false}),
			[]forge.ForgeReviewEvent{forge.ReviewEventComment, forge.ReviewEventRequestChanges}},
		{"a reviewer GitLab names no user for", map[string]any{"reviewers": []string{"octo"}, "viewer": nil}, jsonOutput(map[string]any{}),
			[]forge.ForgeReviewEvent{forge.ReviewEventComment}},
	}
	for _, entry := range cases {
		rightsFields := map[string]any{"createNote": true}
		for key, value := range entry.rights {
			rightsFields[key] = value
		}
		glab := reviewGlab(t, [][]any{{}}, nil, reviewAnswers{rights: func(any) GlabOutput { return reviewRightsPage(rightsFields) },
			approvals: entry.approvals})
		read, failure, err := reviewThreadsOf(t, glab, reviewLimits, nil)
		if err != nil || failure != nil {
			t.Fatalf("%s: ReadReviewThreads = %v, %v", entry.label, failure, err)
		}
		if !reflect.DeepEqual(read.ReviewEvents, entry.events) {
			t.Errorf("%s: events = %v; want %v", entry.label, read.ReviewEvents, entry.events)
		}
	}
}

func TestOffersNoDecisionToAUserWhoMayNotComment(t *testing.T) {
	silent := reviewGlab(t, [][]any{{}}, nil, reviewAnswers{approvals: jsonOutput(map[string]any{
		"user_can_approve": true, "user_has_approved": false})})
	read, failure, err := reviewThreadsOf(t, silent, reviewLimits, nil)
	if err != nil || failure != nil || read.ViewerCanReview || len(read.ReviewEvents) != 0 {
		t.Errorf("silent read = %+v, %v, %v", read, failure, err)
	}
	failing := reviewGlab(t, [][]any{{}}, nil, reviewAnswers{rights: func(any) GlabOutput { return reviewRightsPage(map[string]any{"createNote": true}) },
		approvals: failed("", 1, "glab: (HTTP 500)")})
	read, failure, err = reviewThreadsOf(t, failing, reviewLimits, nil)
	if err != nil || failure != nil || !reflect.DeepEqual(read.ReviewEvents, []forge.ForgeReviewEvent{forge.ReviewEventComment}) {
		t.Errorf("failing approval read = %+v, %v, %v", read, failure, err)
	}
}

func TestShowsTheSignedInUsersDraftNotesAsTheirPendingReview(t *testing.T) {
	saved := reviewNow
	reviewNow = func() time.Time { return time.Date(2026, 11, 11, 8, 0, 0, 0, time.UTC) }
	defer func() { reviewNow = saved }()
	reply := map[string]any{"id": 41, "discussion_id": "d1", "note": "Draft reply", "position": map[string]any{
		"base_sha": nil, "head_sha": nil, "old_path": nil, "new_path": nil, "position_type": "text"}}
	opened := map[string]any{"id": 42, "discussion_id": nil, "note": "Draft thread", "position": reviewPositionJSON(map[string]any{
		"new_line": 9, "line_range": map[string]any{"start": map[string]any{"new_line": 7}, "end": map[string]any{"new_line": 9}}})}
	stale := map[string]any{"id": 43, "discussion_id": nil, "note": "Old draft", "position": reviewPositionJSON(map[string]any{
		"head_sha": reviewOld, "new_line": 2})}
	overview := map[string]any{"id": 44, "discussion_id": nil, "note": "Overview draft", "position": nil}
	image := map[string]any{"id": 45, "discussion_id": nil, "note": "Image draft", "position": map[string]any{
		"base_sha": repeated("b"), "head_sha": reviewHead, "old_path": "src/a.ts", "new_path": "src/a.ts", "position_type": "image"}}
	elsewhere := map[string]any{"id": 46, "discussion_id": "gone", "note": "Reply elsewhere"}
	versions := []any{map[string]any{"id": 3, "head_commit_sha": reviewHead}, map[string]any{"id": 2, "head_commit_sha": reviewOld}}
	glab := reviewGlab(t, [][]any{{discussionOfNotes("d1", []any{reviewNoteJSON(1)})}}, versions, reviewAnswers{
		rights: func(any) GlabOutput { return reviewRightsPage(map[string]any{"createNote": true}) },
		drafts: jsonOutput([]any{reply, opened, stale, overview, image, elsewhere}),
	})
	files := []PositionFile{}
	read, failure, err := reviewThreadsOf(t, glab, reviewLimits, func(file PositionFile) (string, bool, error) {
		files = append(files, file)
		return "--- a/src/a.ts\n+++ b/src/a.ts\n@@ -1,2 +1,2 @@\n a\n-b\n+B\n", true, nil
	})
	if err != nil || failure != nil {
		t.Fatalf("ReadReviewThreads = %v, %v", failure, err)
	}
	if read.PendingReview == nil || read.PendingReview.ID != DraftReview || read.PendingReview.Comments != 6 {
		t.Errorf("pending review = %+v", read.PendingReview)
	}
	pending := func(id int, body string) forge.ForgeReviewComment {
		avatar := "https://avatar/octo"
		return forge.ForgeReviewComment{ID: DraftCommentID(id), Author: &forge.ForgeCommentAuthor{Login: "octo", AvatarURL: &avatar},
			Body: body, CreatedAt: "2026-11-11T08:00:00.000Z", Pending: true, ViewerCanEdit: true, ViewerCanDelete: true}
	}
	if len(read.Threads) != 3 {
		t.Fatalf("threads = %+v", read.Threads)
	}
	first := read.Threads[0]
	if first.ID != "d1" || len(first.Comments) != 2 || first.Comments[1].ID != "draft-41" || first.Comments[1].Body != "Draft reply" {
		t.Errorf("first thread = %+v", first)
	}
	second := read.Threads[1]
	if !reflect.DeepEqual(second, forge.ForgeReviewThread{ID: "draft-42", Path: "src/a.ts", Side: "R", Subject: "line",
		Current:  &forge.ForgeAnchor{Commit: reviewHead, StartLine: 7, EndLine: 9},
		Original: &forge.ForgeAnchor{Commit: reviewHead, StartLine: 7, EndLine: 9},
		Comments: []forge.ForgeReviewComment{pending(42, "Draft thread")}}) {
		t.Errorf("second thread = %#v", second)
	}
	third := read.Threads[2]
	if third.ID != "draft-43" || third.Current != nil || third.Original == nil || third.Original.Commit != reviewOld ||
		third.DiffHunk == nil || *third.DiffHunk != "@@ -1,2 +1,2 @@\n a\n-b\n+B" {
		t.Errorf("third thread = %+v", third)
	}
	two := 2
	wantFiles := []PositionFile{{Version: &two, BaseSha: repeated("b"), HeadSha: reviewOld, OldPath: "src/a.ts", NewPath: "src/a.ts"}}
	if !reflect.DeepEqual(files, wantFiles) {
		t.Errorf("files = %+v", files)
	}
	anonymous := reviewGlab(t, [][]any{{}}, nil, reviewAnswers{
		rights: func(any) GlabOutput { return reviewRightsPage(map[string]any{"viewer": nil}) },
		drafts: jsonOutput([]any{opened}),
	})
	unsigned, failure, err := reviewThreadsOf(t, anonymous, reviewLimits, nil)
	if err != nil || failure != nil || len(unsigned.Threads) != 1 || len(unsigned.Threads[0].Comments) != 1 ||
		unsigned.Threads[0].Comments[0].Author != nil {
		t.Errorf("unsigned read = %+v, %v, %v", unsigned.Threads, failure, err)
	}
}

func TestResolvesUploadedAvatarURLsInThreads(t *testing.T) {
	glab := reviewGlab(t, [][]any{{discussionOfNotes("d1", []any{reviewNoteJSON(1, map[string]any{
		"author": map[string]any{"username": "lin", "avatar_url": "/uploads/lin.png"}})})}}, nil, reviewAnswers{
		rights: func(any) GlabOutput {
			return reviewRightsPage(map[string]any{"viewer": map[string]any{"username": "octo", "avatarUrl": "/uploads/octo.png"}, "createNote": true})
		},
		drafts: jsonOutput([]any{map[string]any{"id": 41, "discussion_id": "d1", "note": "Draft reply"}}),
	})
	read, failure, err := reviewThreadsOf(t, glab, reviewLimits, func(PositionFile) (string, bool, error) { return "", false, nil })
	if err != nil || failure != nil {
		t.Fatalf("ReadReviewThreads = %v, %v", failure, err)
	}
	if len(read.Threads) != 1 {
		t.Fatalf("threads = %+v", read.Threads)
	}
	avatars := []*string{}
	for _, comment := range read.Threads[0].Comments {
		if comment.Author == nil {
			t.Fatal("comment without an author")
		}
		avatars = append(avatars, comment.Author.AvatarURL)
	}
	first := "https://" + host + "/uploads/lin.png"
	second := "https://" + host + "/uploads/octo.png"
	if len(avatars) != 2 || avatars[0] == nil || *avatars[0] != first || avatars[1] == nil || *avatars[1] != second {
		t.Errorf("avatars = %v", avatars)
	}
}

func TestReadsTheIdsThisProviderIssues(t *testing.T) {
	if DraftCommentID(7) != "draft-7" {
		t.Errorf("DraftCommentID = %q", DraftCommentID(7))
	}
	if draft, id, ok := NoteOf("721587"); !ok || draft || id != "721587" {
		t.Errorf("NoteOf(721587) = %v, %q, %v", draft, id, ok)
	}
	if draft, id, ok := NoteOf("draft-4646"); !ok || !draft || id != "4646" {
		t.Errorf("NoteOf(draft-4646) = %v, %q, %v", draft, id, ok)
	}
	for _, id := range []string{"", "0", "draft-", "draft-x", "1/2", "../1", "12345678901234567890"} {
		if _, _, ok := NoteOf(forge.ForgeCommentID(id)); ok {
			t.Errorf("NoteOf(%q) was accepted", id)
		}
	}
	if got, ok := DiscussionOf(forge.ForgeThreadID(repeated("a"))); !ok || got != repeated("a") {
		t.Errorf("DiscussionOf = %q, %v", got, ok)
	}
	for _, id := range []string{"draft-42", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "a" /* too short */, repeated("a") + "/notes"} {
		if _, ok := DiscussionOf(forge.ForgeThreadID(id)); ok {
			t.Errorf("DiscussionOf(%q) was accepted", id)
		}
	}
}

func TestCutsTheHunkThatHoldsALine(t *testing.T) {
	patch := "--- a/f\n+++ b/f\n@@ -1,3 +1,3 @@\n a\n-b\n+B\n c\n\\ No newline at end of file\n@@ -10,2 +10,3 @@\n x\n+y\n z\n"
	cases := []struct {
		side string
		line int
		want string
	}{
		{"R", 2, "@@ -1,2 +1,2 @@\n a\n-b\n+B"},
		{"L", 2, "@@ -1,2 +1,1 @@\n a\n-b"},
		{"R", 11, "@@ -10,1 +10,2 @@\n x\n+y"},
		{"R", 3, "@@ -1,3 +1,3 @@\n a\n-b\n+B\n c"},
	}
	for _, entry := range cases {
		got := HunkUntil(&patch, entry.side, entry.line)
		if got == nil || *got != entry.want {
			t.Errorf("hunkUntil(%s, %d) = %v; want %q", entry.side, entry.line, got, entry.want)
		}
	}
	if HunkUntil(nil, "R", 1) != nil {
		t.Error("a nil patch placed a hunk")
	}
	if HunkUntil(&patch, "R", 7) != nil {
		t.Error("line 7 found a hunk")
	}
	empty := ""
	if HunkUntil(&empty, "R", 1) != nil {
		t.Error("an empty patch placed a hunk")
	}
	broken := "@@ -1,5 +1,5 @@\n a\n@@ -9 +9 @@\n b\n"
	if HunkUntil(&broken, "R", 1) != nil {
		t.Error("an unparseable patch placed a hunk")
	}
}

// jsonMarshalText renders a value as JSON text.
func jsonMarshalText(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(encoded)
}
