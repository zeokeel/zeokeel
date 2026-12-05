// Port of DSH tests/writes.spec.ts.

package forgegitlab

import (
	"context"
	"reflect"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

var writesContext = context.Background()

const (
	writeHead       = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	writeDiscussion = "ffffffffffffffffffffffffffffffffffffffff"
	writeURL        = "https://gitlab.example.test/group/sub/app/-/merge_requests/6"
)

// writeFile is the one changed file the write tests place comments on.
var writeFile = VersionFile{OldPath: "src/a.ts", NewPath: "src/a.ts", Diff: "@@ -1,2 +1,2 @@\n a\n-b\n+B\n"}

// writeFiles reads the changed files of version 3.
func writeFiles(version int) (map[string]VersionFile, bool, error) {
	if version == 3 {
		return map[string]VersionFile{"src/a.ts": writeFile}, true, nil
	}
	return nil, false, nil
}

// writeVersion is the newest diff version of the write tests.
var writeVersion = map[string]any{"id": 3, "head_commit_sha": writeHead, "base_commit_sha": repeated("b"), "start_commit_sha": repeated("c")}

// writeComment is the comment the write tests place.
var writeComment = forge.ForgeLineComment{Path: "src/a.ts", Side: "R", StartLine: 2, EndLine: 2, Body: "Fix this"}

// writePosition is the position GitLab receives for that comment, in the shape
// JSON decoding produces.
var writePosition = jsonValueFor(map[string]any{
	"position_type": "text", "base_sha": repeated("b"), "start_sha": repeated("c"), "head_sha": writeHead,
	"old_path": "src/a.ts", "new_path": "src/a.ts", "old_line": nil, "new_line": 2,
})

// writeAnswer is one scripted answer per request.
type writeAnswer func() GlabOutput

// writesGitLab is a `glab` whose merge request is at writeHead unless answers
// overrides a request.
func writesGitLab(t *testing.T, answers map[string]writeAnswer) *fakeGlab {
	t.Helper()
	defaults := map[string]GlabOutput{
		"GET /versions?per_page=1": jsonOutput([]any{jsonValueFor(writeVersion)}),
		"GET /draft_notes":         jsonOutput([]any{}),
		"GET /approvals":           jsonOutput(map[string]any{"user_has_approved": false}),
	}
	return newFakeGlab(func(path string, call glabCall) (GlabOutput, error) {
		method := "GET"
		for index, arg := range call.Args {
			if arg == "-X" && index+1 < len(call.Args) {
				method = call.Args[index+1]
			}
		}
		key := method + " " + path
		if contains(path, mrPath(6)) {
			key = method + " " + path[len(mrPath(6)):]
		}
		if answer, present := answers[key]; present {
			return answer(), nil
		}
		if answer, present := defaults[key]; present {
			return answer, nil
		}
		t.Errorf("unexpected request %s", key)
		return GlabOutput{}, nil
	})
}

// sentWrite is one write request: its method, its path below the merge request,
// and its parsed body when it sent one.
type sentWrite struct {
	Method string
	Path   string
	Body   any
}

// sentWrites lists the write requests a run sent.
func sentWrites(t *testing.T, calls []glabCall) []sentWrite {
	t.Helper()
	writes := []sentWrite{}
	for _, call := range calls {
		method := ""
		path := ""
		for index, arg := range call.Args {
			if arg == "-X" && index+1 < len(call.Args) {
				method = call.Args[index+1]
				if index+2 < len(call.Args) {
					path = call.Args[index+2]
				}
			}
		}
		if method == "" {
			continue
		}
		path = trimPrefix(path, mrPath(6))
		entry := sentWrite{Method: method, Path: path}
		if call.Input != nil {
			body, ok := jsParseJSON(*call.Input)
			if !ok {
				t.Fatalf("write body is not JSON: %q", *call.Input)
			}
			entry.Body = body
		}
		writes = append(writes, entry)
	}
	return writes
}

// trimPrefix removes prefix from text when present.
func trimPrefix(text, prefix string) string {
	if len(text) >= len(prefix) && text[:len(prefix)] == prefix {
		return text[len(prefix):]
	}
	return text
}

// runWrite runs one review write.
func runWrite(t *testing.T, body forge.ForgeReviewWrite, answers map[string]writeAnswer, head string) (forge.ForgeReviewWriteResult, []sentWrite) {
	t.Helper()
	if head == "" {
		head = writeHead
	}
	glab := writesGitLab(t, answers)
	body.HeadSha = head
	result, err := WriteGitLabReview(writesContext, NewGitLabApi(glab.run), writeFiles, merge(6), body)
	if err != nil {
		t.Fatalf("WriteGitLabReview: %v", err)
	}
	return result, sentWrites(t, glab.recorded())
}

// runSubmit runs one review submission.
func runSubmit(t *testing.T, request forge.ForgeReviewRequest, answers map[string]writeAnswer) (forge.ForgeReviewResult, []sentWrite) {
	t.Helper()
	if request.HeadSha == "" {
		request.HeadSha = writeHead
	}
	glab := writesGitLab(t, answers)
	result, err := SubmitGitLabReview(writesContext, NewGitLabApi(glab.run), writeFiles, merge(6), request)
	if err != nil {
		t.Fatalf("SubmitGitLabReview: %v", err)
	}
	return result, sentWrites(t, glab.recorded())
}

func TestSendsReviewWritesThroughTheMergeRequest(t *testing.T) {
	cases := []struct {
		label   string
		body    forge.ForgeReviewWrite
		request sentWrite
	}{
		{"a reply at once", forge.ForgeReviewWrite{Kind: forge.ReviewWriteReply, Thread: writeDiscussion, Body: "Yes"},
			sentWrite{"POST", "/discussions/" + writeDiscussion + "/notes", map[string]any{"body": "Yes"}}},
		{"a pending reply", forge.ForgeReviewWrite{Kind: forge.ReviewWriteReply, Thread: writeDiscussion, Body: "Yes", Pending: true},
			sentWrite{"POST", "/draft_notes", map[string]any{"note": "Yes", "in_reply_to_discussion_id": writeDiscussion}}},
		{"a resolution", forge.ForgeReviewWrite{Kind: forge.ReviewWriteResolve, Thread: writeDiscussion, Resolved: true},
			sentWrite{"PUT", "/discussions/" + writeDiscussion, map[string]any{"resolved": true}}},
		{"an unresolution", forge.ForgeReviewWrite{Kind: forge.ReviewWriteResolve, Thread: writeDiscussion},
			sentWrite{"PUT", "/discussions/" + writeDiscussion, map[string]any{"resolved": false}}},
		{"an edit", forge.ForgeReviewWrite{Kind: forge.ReviewWriteEditComment, Comment: "12", Body: "New"},
			sentWrite{"PUT", "/notes/12", map[string]any{"body": "New"}}},
		{"a draft edit", forge.ForgeReviewWrite{Kind: forge.ReviewWriteEditComment, Comment: "draft-7", Body: "New"},
			sentWrite{"PUT", "/draft_notes/7", map[string]any{"note": "New"}}},
		{"a deletion", forge.ForgeReviewWrite{Kind: forge.ReviewWriteDeleteComment, Comment: "12"},
			sentWrite{"DELETE", "/notes/12", nil}},
		{"a draft deletion", forge.ForgeReviewWrite{Kind: forge.ReviewWriteDeleteComment, Comment: "draft-7"},
			sentWrite{"DELETE", "/draft_notes/7", nil}},
		{"a pending comment", forge.ForgeReviewWrite{Kind: forge.ReviewWriteAddPending, Line: &writeComment},
			sentWrite{"POST", "/draft_notes", map[string]any{"note": "Fix this", "position": writePosition}}},
	}
	for _, entry := range cases {
		key := entry.request.Method + " " + entry.request.Path
		result, sent := runWrite(t, entry.body, map[string]writeAnswer{key: func() GlabOutput {
			return jsonOutput(map[string]any{"id": 1})
		}}, "")
		if !result.OK {
			t.Errorf("%s: result = %+v", entry.label, result)
		}
		if len(sent) != 1 || sent[0].Method != entry.request.Method || sent[0].Path != entry.request.Path ||
			!reflect.DeepEqual(sent[0].Body, entry.request.Body) {
			t.Errorf("%s: sent = %#v; want %#v", entry.label, sent, entry.request)
		}
	}
}

func TestRefusesAMovedHeadAndUnknownIdsWithoutWriting(t *testing.T) {
	result, sent := runWrite(t, forge.ForgeReviewWrite{Kind: forge.ReviewWriteResolve, Thread: writeDiscussion}, nil, repeated("9"))
	want := forge.ForgeReviewWriteResult{OK: false, Code: "stale",
		Message: "the merge request head moved from " + repeated("9") + " to " + writeHead}
	if !reflect.DeepEqual(result, want) || len(sent) != 0 {
		t.Errorf("moved head = %+v, %#v", result, sent)
	}
	unknown := forge.ForgeReviewWriteResult{OK: false, Code: "failed", Message: "merge request 6 has no discussion or note with that id"}
	for _, body := range []forge.ForgeReviewWrite{
		{Kind: forge.ReviewWriteReply, Thread: "draft-4", Body: "x"},
		{Kind: forge.ReviewWriteResolve, Thread: "../x"},
		{Kind: forge.ReviewWriteEditComment, Comment: "1/2", Body: "x"},
		{Kind: forge.ReviewWriteDeleteComment, Comment: "note-1"},
	} {
		result, sent := runWrite(t, body, nil, "")
		if !reflect.DeepEqual(result, unknown) || len(sent) != 0 {
			t.Errorf("%+v: result = %+v, sent %#v", body, result, sent)
		}
	}
	result, sent = runWrite(t, forge.ForgeReviewWrite{Kind: forge.ReviewWriteResolve, Thread: writeDiscussion},
		map[string]writeAnswer{"GET /versions?per_page=1": func() GlabOutput { return refusedRun(500, "down") }}, "")
	want = forge.ForgeReviewWriteResult{OK: false, Code: "failed", Message: "down (HTTP 500)"}
	if !reflect.DeepEqual(result, want) || len(sent) != 0 {
		t.Errorf("failed version = %+v, %#v", result, sent)
	}
}

func TestRefusesACommentOnLinesTheNewestVersionDoesNotChange(t *testing.T) {
	elsewhere := writeComment
	elsewhere.Path = "src/b.ts"
	result, sent := runWrite(t, forge.ForgeReviewWrite{Kind: forge.ReviewWriteAddPending, Line: &elsewhere}, nil, "")
	want := forge.ForgeReviewWriteResult{OK: false, Code: "failed", Message: "merge request 6 does not change lines 2-2 of src/b.ts on that side"}
	if !reflect.DeepEqual(result, want) || len(sent) != 0 {
		t.Errorf("unplaceable = %+v, %#v", result, sent)
	}
	edited := jsonValueFor(writeVersion)
	edited.(map[string]any)["id"] = 4
	result, sent = runWrite(t, forge.ForgeReviewWrite{Kind: forge.ReviewWriteAddPending, Line: &writeComment},
		map[string]writeAnswer{"GET /versions?per_page=1": func() GlabOutput { return jsonOutput([]any{edited}) }}, "")
	want = forge.ForgeReviewWriteResult{OK: false, Code: "failed", Message: "GitLab did not list the changed files of the merge request"}
	if !reflect.DeepEqual(result, want) || len(sent) != 0 {
		t.Errorf("unlisted = %+v, %#v", result, sent)
	}
}

func TestReportsAWriteGitLabDidNotTake(t *testing.T) {
	cases := []struct {
		answer  GlabOutput
		code    string
		message string
	}{
		{refusedRun(404, ""), "failed", "no (HTTP 404)"},
		{refusedRun(401, ""), "failed", "no (HTTP 401)"},
		{failed("", 1, "glab: connection reset"), "unknown", "connection reset"},
	}
	for _, entry := range cases {
		result, _ := runWrite(t, forge.ForgeReviewWrite{Kind: forge.ReviewWriteResolve, Thread: writeDiscussion},
			map[string]writeAnswer{"PUT /discussions/" + writeDiscussion: func() GlabOutput { return entry.answer }}, "")
		if result.OK || result.Code != entry.code || result.Message != entry.message {
			t.Errorf("result = %+v; want %q %q", result, entry.code, entry.message)
		}
	}
}

func TestSubmitsThePendingReviewWithASummaryAndReviewState(t *testing.T) {
	pending := map[string]writeAnswer{
		"GET /draft_notes":               func() GlabOutput { return jsonOutput([]any{map[string]any{"id": 7}, map[string]any{"id": 8}}) },
		"POST /draft_notes/bulk_publish": func() GlabOutput { return output("") },
	}
	result, sent := runWrite(t, forge.ForgeReviewWrite{Kind: forge.ReviewWriteSubmitPending, Review: DraftReview,
		Event: forge.ReviewEventRequestChanges, Summary: "Please fix"}, pending, "")
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	want := []sentWrite{{"POST", "/draft_notes/bulk_publish", map[string]any{"note": "Please fix", "reviewer_state": "requested_changes"}}}
	if !reflect.DeepEqual(sent, want) {
		t.Errorf("sent = %#v", sent)
	}
	result, sent = runWrite(t, forge.ForgeReviewWrite{Kind: forge.ReviewWriteSubmitPending, Review: DraftReview,
		Event: forge.ReviewEventComment, Summary: " "}, pending, "")
	if !result.OK || !reflect.DeepEqual(sent, []sentWrite{{"POST", "/draft_notes/bulk_publish", map[string]any{"reviewer_state": "reviewed"}}}) {
		t.Errorf("comment publish = %+v, %#v", result, sent)
	}
}

func TestApprovesAtTheHeadBeforeItSubmitsAnApprovingReview(t *testing.T) {
	pending := map[string]writeAnswer{
		"GET /draft_notes":               func() GlabOutput { return jsonOutput([]any{map[string]any{"id": 7}}) },
		"POST /approve":                  func() GlabOutput { return jsonOutput(map[string]any{}) },
		"POST /draft_notes/bulk_publish": func() GlabOutput { return output("") },
	}
	result, sent := runWrite(t, forge.ForgeReviewWrite{Kind: forge.ReviewWriteSubmitPending, Review: DraftReview,
		Event: forge.ReviewEventApprove, Summary: "LGTM"}, pending, "")
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	want := []sentWrite{{"POST", "/approve", map[string]any{"sha": writeHead}}, {"POST", "/draft_notes/bulk_publish", map[string]any{"note": "LGTM"}}}
	if !reflect.DeepEqual(sent, want) {
		t.Errorf("sent = %#v", sent)
	}
	approvedAlready := map[string]writeAnswer{}
	for key, value := range pending {
		approvedAlready[key] = value
	}
	approvedAlready["GET /approvals"] = func() GlabOutput {
		return jsonOutput(map[string]any{"user_has_approved": true})
	}
	result, sent = runWrite(t, forge.ForgeReviewWrite{Kind: forge.ReviewWriteSubmitPending, Review: DraftReview,
		Event: forge.ReviewEventApprove}, approvedAlready, "")
	if !result.OK || !reflect.DeepEqual(sent, []sentWrite{{"POST", "/draft_notes/bulk_publish", map[string]any{}}}) {
		t.Errorf("already approved = %+v, %#v", result, sent)
	}
	staleAnswers := map[string]writeAnswer{}
	for key, value := range pending {
		staleAnswers[key] = value
	}
	staleAnswers["POST /approve"] = func() GlabOutput { return refusedRun(409, "SHA does not match") }
	result, sent = runWrite(t, forge.ForgeReviewWrite{Kind: forge.ReviewWriteSubmitPending, Review: DraftReview,
		Event: forge.ReviewEventApprove}, staleAnswers, "")
	if result.OK || result.Code != "stale" || result.Message != "SHA does not match (HTTP 409)" ||
		!reflect.DeepEqual(sent, []sentWrite{{"POST", "/approve", map[string]any{"sha": writeHead}}}) {
		t.Errorf("stale approval = %+v, %#v", result, sent)
	}
	forbidden := map[string]writeAnswer{}
	for key, value := range pending {
		forbidden[key] = value
	}
	forbidden["POST /approve"] = func() GlabOutput { return refusedRun(403, "") }
	result, _ = runWrite(t, forge.ForgeReviewWrite{Kind: forge.ReviewWriteSubmitPending, Review: DraftReview,
		Event: forge.ReviewEventApprove}, forbidden, "")
	if result.OK || result.Code != "failed" {
		t.Errorf("refused approval = %+v", result)
	}
	failedRead := map[string]writeAnswer{}
	for key, value := range pending {
		failedRead[key] = value
	}
	failedRead["GET /approvals"] = func() GlabOutput { return refusedRun(500, "down") }
	result, sent = runWrite(t, forge.ForgeReviewWrite{Kind: forge.ReviewWriteSubmitPending, Review: DraftReview,
		Event: forge.ReviewEventApprove}, failedRead, "")
	if result.OK || result.Code != "failed" || result.Message != "down (HTTP 500)" || len(sent) != 0 {
		t.Errorf("failed approval read = %+v, %#v", result, sent)
	}
	unexpected := map[string]writeAnswer{}
	for key, value := range pending {
		unexpected[key] = value
	}
	unexpected["GET /approvals"] = func() GlabOutput { return jsonOutput(map[string]any{}) }
	result, _ = runWrite(t, forge.ForgeReviewWrite{Kind: forge.ReviewWriteSubmitPending, Review: DraftReview,
		Event: forge.ReviewEventApprove}, unexpected, "")
	if result.OK || result.Code != "failed" || result.Message != "unexpected GitLab response to the approval read" {
		t.Errorf("unexpected approval read = %+v", result)
	}
}

func TestRefusesToSubmitOrDiscardAPendingReviewTheUserNoLongerHas(t *testing.T) {
	gone := "the pending review draft-notes is no longer the signed-in user's pending review"
	result, sent := runWrite(t, forge.ForgeReviewWrite{Kind: forge.ReviewWriteSubmitPending, Review: DraftReview,
		Event: forge.ReviewEventComment}, nil, "")
	if result.OK || result.Code != "failed" || result.Message != gone || len(sent) != 0 {
		t.Errorf("submit = %+v, %#v", result, sent)
	}
	result, sent = runWrite(t, forge.ForgeReviewWrite{Kind: forge.ReviewWriteDiscardPending, Review: "other"},
		map[string]writeAnswer{"GET /draft_notes": func() GlabOutput { return jsonOutput([]any{map[string]any{"id": 7}}) }}, "")
	want := "the pending review other is no longer the signed-in user's pending review"
	if result.OK || result.Message != want || len(sent) != 0 {
		t.Errorf("other review = %+v, %#v", result, sent)
	}
	result, _ = runWrite(t, forge.ForgeReviewWrite{Kind: forge.ReviewWriteDiscardPending, Review: DraftReview},
		map[string]writeAnswer{"GET /draft_notes": func() GlabOutput { return refusedRun(500, "down") }}, "")
	if result.OK || result.Code != "failed" || result.Message != "down (HTTP 500)" {
		t.Errorf("failed drafts = %+v", result)
	}
	result, _ = runWrite(t, forge.ForgeReviewWrite{Kind: forge.ReviewWriteDiscardPending, Review: DraftReview},
		map[string]writeAnswer{"GET /draft_notes": func() GlabOutput { return jsonOutput(map[string]any{"drafts": []any{}}) }}, "")
	if result.OK || result.Code != "failed" || result.Message != "unexpected GitLab response to the draft note read" {
		t.Errorf("unexpected drafts = %+v", result)
	}
}

func TestDiscardsThePendingReviewOneDraftAtATime(t *testing.T) {
	drafts := map[string]writeAnswer{
		"GET /draft_notes":      func() GlabOutput { return jsonOutput([]any{map[string]any{"id": 7}, map[string]any{"id": 8}}) },
		"DELETE /draft_notes/7": func() GlabOutput { return output("") },
		"DELETE /draft_notes/8": func() GlabOutput { return output("") },
	}
	result, sent := runWrite(t, forge.ForgeReviewWrite{Kind: forge.ReviewWriteDiscardPending, Review: DraftReview}, drafts, "")
	if !result.OK || !reflect.DeepEqual(sent, []sentWrite{{"DELETE", "/draft_notes/7", nil}, {"DELETE", "/draft_notes/8", nil}}) {
		t.Errorf("discard = %+v, %#v", result, sent)
	}
	failing := map[string]writeAnswer{"GET /draft_notes": drafts["GET /draft_notes"], "DELETE /draft_notes/7": drafts["DELETE /draft_notes/7"],
		"DELETE /draft_notes/8": func() GlabOutput { return refusedRun(404, "") }}
	result, _ = runWrite(t, forge.ForgeReviewWrite{Kind: forge.ReviewWriteDiscardPending, Review: DraftReview}, failing, "")
	if result.OK || result.Code != "failed" || result.Message != "GitLab deleted 1 of 2 pending comments: no (HTTP 404)" {
		t.Errorf("partial discard = %+v", result)
	}
	firstFails := map[string]writeAnswer{"GET /draft_notes": drafts["GET /draft_notes"],
		"DELETE /draft_notes/7": func() GlabOutput { return failed("", 1, "glab: reset") }}
	result, sent = runWrite(t, forge.ForgeReviewWrite{Kind: forge.ReviewWriteDiscardPending, Review: DraftReview}, firstFails, "")
	if result.OK || result.Code != "unknown" || result.Message != "reset" ||
		!reflect.DeepEqual(sent, []sentWrite{{"DELETE", "/draft_notes/7", nil}}) {
		t.Errorf("failed discard = %+v, %#v", result, sent)
	}
}

func TestStartsADiscussionForOneCommentAndLinksItsFirstNote(t *testing.T) {
	started := map[string]writeAnswer{"POST /discussions": func() GlabOutput {
		return jsonOutput(map[string]any{"id": "d", "notes": []any{map[string]any{"id": 41}}})
	}}
	result, sent := runSubmit(t, forge.ForgeReviewRequest{Kind: forge.ReviewRequestComment, Comment: &writeComment}, started)
	want := forge.ForgeReviewResult{OK: true, URL: writeURL + "#note_41"}
	if !reflect.DeepEqual(result, want) || !reflect.DeepEqual(sent,
		[]sentWrite{{"POST", "/discussions", map[string]any{"body": "Fix this", "position": writePosition}}}) {
		t.Errorf("comment = %+v, %#v", result, sent)
	}
	result, _ = runSubmit(t, forge.ForgeReviewRequest{Kind: forge.ReviewRequestComment, Comment: &writeComment},
		map[string]writeAnswer{"POST /discussions": func() GlabOutput { return output("") }})
	if result.OK != true || result.URL != writeURL {
		t.Errorf("answer without a note = %+v", result)
	}
	result, _ = runSubmit(t, forge.ForgeReviewRequest{Kind: forge.ReviewRequestComment, Comment: &writeComment},
		map[string]writeAnswer{"POST /discussions": func() GlabOutput { return refusedRun(400, "line_code invalid") }})
	if result.OK || result.Message != "line_code invalid (HTTP 400)" {
		t.Errorf("refused comment = %+v", result)
	}
	elsewhere := writeComment
	elsewhere.Path = "x"
	result, sent = runSubmit(t, forge.ForgeReviewRequest{Kind: forge.ReviewRequestComment, Comment: &elsewhere}, nil)
	if result.OK || len(sent) != 0 {
		t.Errorf("unplaceable comment = %+v, %#v", result, sent)
	}
	stale := writeHead
	request := forge.ForgeReviewRequest{Kind: forge.ReviewRequestComment, Comment: &writeComment, HeadSha: repeated("9")}
	result, sent = runSubmit(t, request, nil)
	_ = stale
	if result.OK || result.Code != "stale" || len(sent) != 0 {
		t.Errorf("stale comment = %+v, %#v", result, sent)
	}
}

func TestPublishesAReviewAsDraftNotesWithItsSummaryAndReviewState(t *testing.T) {
	next := 70
	answers := map[string]writeAnswer{
		"POST /draft_notes": func() GlabOutput {
			id := next
			next++
			return jsonOutput(map[string]any{"id": id})
		},
		"POST /draft_notes/bulk_publish": func() GlabOutput { return output("") },
	}
	second := writeComment
	second.Side = "L"
	second.Body = "And this"
	request := forge.ForgeReviewRequest{Kind: forge.ReviewRequestReview, Event: forge.ReviewEventComment,
		Comments: []forge.ForgeLineComment{writeComment, second}}
	result, sent := runSubmit(t, request, answers)
	if !reflect.DeepEqual(result, forge.ForgeReviewResult{OK: true, URL: writeURL}) {
		t.Fatalf("result = %+v", result)
	}
	want := []sentWrite{
		{"POST", "/draft_notes", map[string]any{"note": "Fix this", "position": writePosition}},
		{"POST", "/draft_notes", map[string]any{"note": "And this", "position": jsonValueFor(map[string]any{
			"position_type": "text", "base_sha": repeated("b"), "start_sha": repeated("c"), "head_sha": writeHead,
			"old_path": "src/a.ts", "new_path": "src/a.ts", "old_line": 2, "new_line": nil})}},
		{"POST", "/draft_notes/bulk_publish", map[string]any{"reviewer_state": "reviewed"}},
	}
	if !reflect.DeepEqual(sent, want) {
		t.Errorf("sent = %#v", sent)
	}
}

func TestApprovesAfterWritingTheDraftsAndSkipsAnEmptyApproval(t *testing.T) {
	answers := map[string]writeAnswer{
		"POST /draft_notes":              func() GlabOutput { return jsonOutput(map[string]any{"id": 70}) },
		"POST /approve":                  func() GlabOutput { return jsonOutput(map[string]any{}) },
		"POST /draft_notes/bulk_publish": func() GlabOutput { return output("") },
	}
	approved, _ := runSubmit(t, forge.ForgeReviewRequest{Kind: forge.ReviewRequestReview, Event: forge.ReviewEventApprove,
		Body: "LGTM", Comments: []forge.ForgeLineComment{writeComment}}, answers)
	if !reflect.DeepEqual(approved, forge.ForgeReviewResult{OK: true, URL: writeURL}) {
		t.Errorf("approved = %+v", approved)
	}
	_, sent := runSubmit(t, forge.ForgeReviewRequest{Kind: forge.ReviewRequestReview, Event: forge.ReviewEventApprove,
		Body: "LGTM", Comments: []forge.ForgeLineComment{writeComment}}, answers)
	paths := []string{}
	for _, entry := range sent {
		paths = append(paths, entry.Method+" "+entry.Path)
	}
	if !reflect.DeepEqual(paths, []string{"POST /draft_notes", "POST /approve", "POST /draft_notes/bulk_publish"}) {
		t.Errorf("paths = %v", paths)
	}
	if !reflect.DeepEqual(sent[2].Body, map[string]any{"note": "LGTM"}) {
		t.Errorf("publish body = %#v", sent[2].Body)
	}
	empty, sent := runSubmit(t, forge.ForgeReviewRequest{Kind: forge.ReviewRequestReview, Event: forge.ReviewEventApprove}, answers)
	if !reflect.DeepEqual(empty, forge.ForgeReviewResult{OK: true, URL: writeURL}) ||
		!reflect.DeepEqual(sent, []sentWrite{{"POST", "/approve", map[string]any{"sha": writeHead}}}) {
		t.Errorf("empty approval = %+v, %#v", empty, sent)
	}
}

func TestDeletesTheDraftsItWroteWhenGitLabRefuses(t *testing.T) {
	base := func(next *int) map[string]writeAnswer {
		return map[string]writeAnswer{
			"GET /draft_notes":       func() GlabOutput { return jsonOutput([]any{}) },
			"POST /draft_notes":      func() GlabOutput { id := *next; *next++; return jsonOutput(map[string]any{"id": id}) },
			"DELETE /draft_notes/70": func() GlabOutput { return output("") },
			"DELETE /draft_notes/71": func() GlabOutput { return output("") },
		}
	}
	two := []forge.ForgeLineComment{writeComment, {Path: writeComment.Path, Side: writeComment.Side,
		StartLine: writeComment.StartLine, EndLine: writeComment.EndLine, Body: "Again"}}
	next := 70
	answers := base(&next)
	count := 0
	answers["POST /draft_notes"] = func() GlabOutput {
		count++
		if count == 1 {
			id := next
			next++
			return jsonOutput(map[string]any{"id": id})
		}
		return refusedRun(400, "bad position")
	}
	result, sent := runSubmit(t, forge.ForgeReviewRequest{Kind: forge.ReviewRequestReview, Event: forge.ReviewEventComment, Comments: two}, answers)
	if result.OK || result.Code != "failed" || result.Message != "bad position (HTTP 400)" ||
		!reflect.DeepEqual(sent[len(sent)-1], sentWrite{"DELETE", "/draft_notes/70", nil}) {
		t.Errorf("refused draft = %+v, %#v", result, sent)
	}
	next = 70
	answers = base(&next)
	answers["POST /draft_notes"] = func() GlabOutput { return jsonOutput(map[string]any{}) }
	result, _ = runSubmit(t, forge.ForgeReviewRequest{Kind: forge.ReviewRequestReview, Event: forge.ReviewEventComment, Comments: two}, answers)
	if result.OK || result.Code != "unknown" || result.Message != "unexpected GitLab response to a draft note" {
		t.Errorf("unexpected draft = %+v", result)
	}
	next = 70
	answers = base(&next)
	answers["POST /approve"] = func() GlabOutput { return refusedRun(409, "SHA does not match") }
	result, sent = runSubmit(t, forge.ForgeReviewRequest{Kind: forge.ReviewRequestReview, Event: forge.ReviewEventApprove, Comments: two}, answers)
	if result.OK || result.Code != "stale" {
		t.Errorf("stale approval = %+v", result)
	}
	for _, want := range []sentWrite{{"DELETE", "/draft_notes/70", nil}, {"DELETE", "/draft_notes/71", nil}} {
		found := false
		for _, entry := range sent {
			if reflect.DeepEqual(entry, want) {
				found = true
			}
		}
		if !found {
			t.Errorf("no %+v in %#v", want, sent)
		}
	}
	next = 70
	answers = base(&next)
	answers["GET /draft_notes"] = listedDrafts(func() { next = 70 }, []any{}, []any{map[string]any{"id": 70}, map[string]any{"id": 71}})
	answers["POST /draft_notes/bulk_publish"] = func() GlabOutput { return refusedRun(403, "") }
	result, sent = runSubmit(t, forge.ForgeReviewRequest{Kind: forge.ReviewRequestReview, Event: forge.ReviewEventComment,
		Comments: two}, answers)
	if result.OK || result.Code != "failed" || result.Message != "no (HTTP 403)" {
		t.Errorf("refused publish = %+v", result)
	}
	for _, want := range []sentWrite{{"DELETE", "/draft_notes/70", nil}, {"DELETE", "/draft_notes/71", nil}} {
		found := false
		for _, entry := range sent {
			if reflect.DeepEqual(entry, want) {
				found = true
			}
		}
		if !found {
			t.Errorf("no %#v in %#v", want, sent)
		}
	}
	next = 70
	answers = base(&next)
	answers["POST /draft_notes/bulk_publish"] = func() GlabOutput { return failed("", 1, "glab: timeout") }
	result, sent = runSubmit(t, forge.ForgeReviewRequest{Kind: forge.ReviewRequestReview, Event: forge.ReviewEventComment,
		Comments: two}, answers)
	if result.OK || result.Code != "unknown" || result.Message != "timeout" {
		t.Errorf("uncertain publish = %+v", result)
	}
	for _, entry := range sent {
		if entry.Method == "DELETE" {
			t.Errorf("a delete was sent: %#v", entry)
		}
	}
}

// listedDrafts answers the draft note list with first, then with later.
func listedDrafts(reset func(), first, later []any) writeAnswer {
	reads := 0
	return func() GlabOutput {
		reads++
		if reads == 1 {
			return jsonOutput(first)
		}
		return jsonOutput(later)
	}
}

func TestKeepsTheDraftsWhenGitLabMayHavePublishedThem(t *testing.T) {
	message := "Note is too long (HTTP 422); GitLab may have published the comments of this review, so check the merge request before you submit again"
	two := []forge.ForgeLineComment{writeComment, {Path: writeComment.Path, Side: writeComment.Side,
		StartLine: writeComment.StartLine, EndLine: writeComment.EndLine, Body: "Again"}}
	afters := []GlabOutput{
		jsonOutput([]any{}),
		jsonOutput([]any{map[string]any{"id": 71}}),
		refusedRun(500, "down"),
	}
	for _, after := range afters {
		next := 70
		reads := 0
		answers := map[string]writeAnswer{
			"POST /draft_notes": func() GlabOutput { id := next; next++; return jsonOutput(map[string]any{"id": id}) },
			"GET /draft_notes": func() GlabOutput {
				reads++
				if reads == 1 {
					return jsonOutput([]any{})
				}
				return after
			},
			"POST /draft_notes/bulk_publish": func() GlabOutput { return refusedRun(422, "Note is too long") },
		}
		result, sent := runSubmit(t, forge.ForgeReviewRequest{Kind: forge.ReviewRequestReview, Event: forge.ReviewEventComment,
			Body: "xxxxxxxx", Comments: two}, answers)
		if result.OK || result.Code != "unknown" || result.Message != message {
			t.Errorf("after %+v: result = %+v", after, result)
		}
		paths := []string{}
		for _, entry := range sent {
			paths = append(paths, entry.Method+" "+entry.Path)
		}
		want := []string{"POST /draft_notes", "POST /draft_notes", "POST /draft_notes/bulk_publish"}
		if !reflect.DeepEqual(paths, want) {
			t.Errorf("after %+v: sent = %v", after, paths)
		}
	}
}

func TestReportsTheDraftsARollbackCouldNotDelete(t *testing.T) {
	two := []forge.ForgeLineComment{writeComment, {Path: writeComment.Path, Side: writeComment.Side,
		StartLine: writeComment.StartLine, EndLine: writeComment.EndLine, Body: "Again"}}
	next := 70
	answers := map[string]writeAnswer{
		"POST /draft_notes":      func() GlabOutput { id := next; next++; return jsonOutput(map[string]any{"id": id}) },
		"POST /approve":          func() GlabOutput { return refusedRun(409, "SHA does not match") },
		"DELETE /draft_notes/70": func() GlabOutput { return refusedRun(500, "down") },
		"DELETE /draft_notes/71": func() GlabOutput { return output("") },
	}
	result, _ := runSubmit(t, forge.ForgeReviewRequest{Kind: forge.ReviewRequestReview, Event: forge.ReviewEventApprove,
		Comments: two}, answers)
	want := "SHA does not match (HTTP 409); 1 pending comment of yours may remain on merge request 6, so check its pending comments before you submit again"
	if result.OK || result.Code != "unknown" || result.Message != want {
		t.Errorf("result = %+v", result)
	}
	next = 70
	answers["DELETE /draft_notes/70"] = func() GlabOutput { return refusedRun(500, "down") }
	answers["DELETE /draft_notes/71"] = func() GlabOutput { return failed("", 1, "glab: timeout") }
	result, _ = runSubmit(t, forge.ForgeReviewRequest{Kind: forge.ReviewRequestReview, Event: forge.ReviewEventApprove,
		Comments: two}, answers)
	if result.OK || result.Code != "unknown" || !contains(result.Message, "2 pending comments of yours may remain") {
		t.Errorf("result = %+v", result)
	}
}

func TestRefusesReviewsGitLabCannotSubmit(t *testing.T) {
	hasDrafts := map[string]writeAnswer{"GET /draft_notes": func() GlabOutput {
		return jsonOutput([]any{map[string]any{"id": 7}})
	}}
	result, sent := runSubmit(t, forge.ForgeReviewRequest{Kind: forge.ReviewRequestReview, Event: forge.ReviewEventComment,
		Body: "x"}, hasDrafts)
	want := forge.ForgeReviewResult{OK: false, Code: "failed",
		Message: "GitLab holds pending comments of yours on this merge request; submit or discard them first"}
	if !reflect.DeepEqual(result, want) || len(sent) != 0 {
		t.Errorf("drafts = %+v, %#v", result, sent)
	}
	result, sent = runSubmit(t, forge.ForgeReviewRequest{Kind: forge.ReviewRequestReview, Event: forge.ReviewEventComment,
		Body: " "}, nil)
	want = forge.ForgeReviewResult{OK: false, Code: "failed", Message: "A review without a decision needs a comment or a summary"}
	if !reflect.DeepEqual(result, want) || len(sent) != 0 {
		t.Errorf("empty review = %+v, %#v", result, sent)
	}
	elsewhere := writeComment
	elsewhere.Path = "x"
	result, sent = runSubmit(t, forge.ForgeReviewRequest{Kind: forge.ReviewRequestReview, Event: forge.ReviewEventComment,
		Comments: []forge.ForgeLineComment{writeComment, elsewhere}}, nil)
	if result.OK || len(sent) != 0 {
		t.Errorf("unplaceable = %+v, %#v", result, sent)
	}
	result, _ = runSubmit(t, forge.ForgeReviewRequest{Kind: forge.ReviewRequestReview, Event: forge.ReviewEventComment,
		Body: "x"}, map[string]writeAnswer{"GET /draft_notes": func() GlabOutput { return refusedRun(500, "down") }})
	if result.OK || result.Code != "failed" || result.Message != "down (HTTP 500)" {
		t.Errorf("failed drafts = %+v", result)
	}
	result, _ = runSubmit(t, forge.ForgeReviewRequest{Kind: forge.ReviewRequestReview, Event: forge.ReviewEventComment,
		Body: "x", HeadSha: repeated("9")}, nil)
	if result.OK || result.Code != "stale" {
		t.Errorf("stale = %+v", result)
	}
}
