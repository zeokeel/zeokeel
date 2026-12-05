// Port of DSH tests/activity.spec.ts.

package forgegitlab

import (
	"context"
	"reflect"
	"strconv"
	"strings"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// activityProject is the global id of the project the notes belong to.
const activityProject = "gid://gitlab/Project/278"

// activityAt is the time of a note unless a test gives it another.
const activityAt = "2026-11-08T12:00:00+08:00"

// pageOfNote is the web page of the note with id.
func pageOfNote(id int) string {
	return "https://" + host + "/group/sub/app/-/merge_requests/6#note_" + jsInt(id)
}

// activityAuthor is one note author.
type activityAuthor struct {
	username  string
	avatarURL any
	bot       bool
}

var (
	linAuthor   = activityAuthor{username: "lin", avatarURL: "/uploads/-/system/user/avatar/7/lin.png"}
	zhouAuthor  = activityAuthor{username: "zhou", avatarURL: "https://assets.example.test/zhou.png"}
	robotAuthor = activityAuthor{username: "project_278_bot", avatarURL: nil, bot: true}
)

// activityNoteOf is a note a person wrote outside the diff, with any other
// fields.
func activityNoteOf(t *testing.T, overrides ...map[string]any) ActivityNote {
	t.Helper()
	fields := map[string]any{
		"system": false, "body": "Looks right.", "createdAt": activityAt, "url": pageOfNote(1),
		"author":   map[string]any{"username": linAuthor.username, "avatarUrl": linAuthor.avatarURL, "bot": linAuthor.bot},
		"position": nil, "systemNoteMetadata": nil,
	}
	for _, override := range overrides {
		for key, value := range override {
			fields[key] = value
		}
	}
	note, ok := parseActivityNote(jsonValue(t, fields))
	if !ok {
		t.Fatalf("the fixture note does not parse: %v", fields)
	}
	return note
}

// systemNoteOf is a system note that records action with the sentence body.
func systemNoteOf(t *testing.T, action any, body string, overrides ...map[string]any) ActivityNote {
	fields := []map[string]any{{"system": true, "body": body}}
	if action == nil {
		fields = append(fields, map[string]any{"systemNoteMetadata": nil})
	} else {
		fields = append(fields, map[string]any{"systemNoteMetadata": map[string]any{"action": action}})
	}
	fields = append(fields, overrides...)
	return activityNoteOf(t, fields...)
}

// actorOf is the actor of an entry by author.
func actorOf(author *activityAuthor) *forge.ForgeCommentAuthor {
	if author == nil {
		return nil
	}
	var avatar any = author.avatarURL
	if text, ok := avatar.(string); ok && strings.HasPrefix(text, "/") {
		avatar = "https://" + host + text
	}
	actor := &forge.ForgeCommentAuthor{Login: author.username, Bot: author.bot}
	if text, ok := avatar.(string); ok {
		actor.AvatarURL = &text
	}
	return actor
}

// detailOf is what an entry holds besides its time and its actor.
type detailOf = forge.ChangeRequestActivityItem

// activityEntry is an entry at activityAt by author.
func activityEntry(detail detailOf, author *activityAuthor, at string) forge.ChangeRequestActivityItem {
	if at == "" {
		at = activityAt
	}
	detail.At = at
	detail.Actor = actorOf(author)
	return detail
}

// notesAnswer is the note query's answer for a merge request with nodes.
func notesAnswer(nodes []any, options ...any) GlabOutput {
	cut := false
	createNote := true
	if len(options) > 0 {
		cut = options[0].(bool)
	}
	if len(options) > 1 {
		createNote = options[1].(bool)
	}
	return jsonOutput(map[string]any{"data": map[string]any{"project": map[string]any{"id": activityProject,
		"mergeRequest": map[string]any{
			"userPermissions": map[string]any{"createNote": createNote},
			"notes":           map[string]any{"pageInfo": map[string]any{"hasPreviousPage": cut}, "nodes": nodes},
		}}}})
}

// stateEventOf is one state change as the REST list reports it.
func stateEventOf(state, at string, user *activityAuthor) map[string]any {
	var userValue any
	if user != nil {
		userValue = map[string]any{"id": 7, "username": user.username, "avatar_url": user.avatarURL}
	}
	return map[string]any{"id": 1, "state": state, "created_at": at, "user": userValue}
}

// activityGitLab answers the note query with notes and the state change read
// with states.
func activityGitLab(t *testing.T, notes GlabOutput, states GlabOutput) (*fakeGlab, *GitLabApi) {
	if states.Stdout == "" && states.Stderr == "" && states.ExitCode == 0 {
		states = jsonOutput([]any{})
	}
	glab := newFakeGlab(func(path string, _ glabCall) (GlabOutput, error) {
		if path == "graphql" {
			return notes, nil
		}
		return states, nil
	})
	return glab, NewGitLabApi(glab.run)
}

func TestReadsTheLatestNotesAndStateChangesAndOrdersThemByTime(t *testing.T) {
	upload := "0123456789abcdef0123456789abcdef"
	notes := []any{
		map[string]any{"system": false, "body": "Please split the parser.\n\n![shot](/uploads/" + upload + "/shot.png)",
			"createdAt": "2026-11-08T12:00:00+08:00", "url": pageOfNote(1),
			"author":   map[string]any{"username": "lin", "avatarUrl": linAuthor.avatarURL, "bot": false},
			"position": nil, "systemNoteMetadata": nil},
		systemNoteJSON("approved", "approved this merge request", "2026-11-08T12:05:00+08:00", pageOfNote(2), zhouAuthor),
		map[string]any{"system": false, "body": "Rebased.", "createdAt": "2026-11-08T12:07:00+08:00", "url": nil,
			"author": nil, "position": nil, "systemNoteMetadata": nil},
		map[string]any{"system": false, "body": "Pipeline passed.", "createdAt": "2026-11-08T12:08:00+08:00", "url": pageOfNote(4),
			"author":   map[string]any{"username": "project_278_bot", "avatarUrl": nil, "bot": true},
			"position": nil, "systemNoteMetadata": nil},
	}
	states := []any{
		stateEventOf("closed", "2026-11-08T12:02:10.500+08:00", &linAuthor),
		stateEventOf("reopened", "2026-11-08T12:03:00.000+08:00", nil),
		stateEventOf("locked", "2026-11-08T12:06:00.000+08:00", &zhouAuthor),
		stateEventOf("merged", "2026-11-08T12:09:00.250+08:00", &zhouAuthor),
	}
	glab, api := activityGitLab(t, notesAnswer(notes), jsonOutput(states))
	result, failure, err := ReadActivity(context.Background(), api, merge(6))
	if err != nil || failure != nil {
		t.Fatalf("ReadActivity = %v, %v", failure, err)
	}
	wantArgs := [][]string{
		{"api", "graphql", "--hostname", host, "--input", "-", "-H", "Content-Type: application/json"},
		{"api", "--hostname", host, mrPath(6) + "/resource_state_events?per_page=100"},
	}
	gotArgs := [][]string{}
	for _, call := range glab.recorded() {
		gotArgs = append(gotArgs, call.Args)
	}
	if !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Errorf("calls = %v", gotArgs)
	}
	body := sentBodyOf(t, glab.recorded()[0])
	if body.Query != ActivityQuery || !reflect.DeepEqual(body.Variables, map[string]any{"path": "group/sub/app", "iid": "6"}) {
		t.Errorf("sent = %+v", body)
	}
	shot := "https://" + host + "/-/project/278/uploads/" + upload + "/shot.png"
	want := []forge.ChangeRequestActivityItem{
		activityEntry(detailOf{Kind: forge.ActivityComment, Body: "Please split the parser.\n\n![shot](" + shot + ")", URL: ptr(pageOfNote(1))}, &linAuthor, ""),
		activityEntry(detailOf{Kind: forge.ActivityClosed}, &linAuthor, "2026-11-08T12:02:10.500+08:00"),
		activityEntry(detailOf{Kind: forge.ActivityReopened}, nil, "2026-11-08T12:03:00.000+08:00"),
		activityEntry(detailOf{Kind: forge.ActivityReview, Verdict: forge.VerdictApproved, URL: ptr(pageOfNote(2))}, &zhouAuthor,
			"2026-11-08T12:05:00+08:00"),
		activityEntry(detailOf{Kind: forge.ActivityOther, Text: "locked"}, &zhouAuthor, "2026-11-08T12:06:00.000+08:00"),
		activityEntry(detailOf{Kind: forge.ActivityComment, Body: "Rebased."}, nil, "2026-11-08T12:07:00+08:00"),
		activityEntry(detailOf{Kind: forge.ActivityComment, Body: "Pipeline passed.", URL: ptr(pageOfNote(4))}, &robotAuthor,
			"2026-11-08T12:08:00+08:00"),
		activityEntry(detailOf{Kind: forge.ActivityMerged}, &zhouAuthor, "2026-11-08T12:09:00.250+08:00"),
	}
	if !reflect.DeepEqual(result.Items, want) {
		t.Errorf("items = %#v\nwant %#v", result.Items, want)
	}
	if result.Truncated || !result.ViewerCanComment {
		t.Errorf("result = %+v", result)
	}
}

// systemNoteJSON is one system note's JSON.
func systemNoteJSON(action, body, at, url string, author activityAuthor) map[string]any {
	var actionValue any
	if action != "" {
		actionValue = action
	}
	return map[string]any{"system": true, "body": body, "createdAt": at, "url": url,
		"author":   map[string]any{"username": author.username, "avatarUrl": author.avatarURL, "bot": author.bot},
		"position": nil, "systemNoteMetadata": map[string]any{"action": actionValue}}
}

func TestListsANoteBeforeAStateChangeOfItsSecond(t *testing.T) {
	_, api := activityGitLab(t, notesAnswer([]any{map[string]any{"system": false, "body": "Looks right.", "createdAt": activityAt,
		"url": pageOfNote(1), "author": map[string]any{"username": "lin", "avatarUrl": linAuthor.avatarURL, "bot": false},
		"position": nil, "systemNoteMetadata": nil}}, false, false),
		jsonOutput([]any{stateEventOf("closed", "2026-11-08T11:59:59.900+08:00", &linAuthor),
			stateEventOf("reopened", "2026-11-08T12:00:00.400+08:00", &linAuthor)}))
	result, failure, err := ReadActivity(context.Background(), api, merge(6))
	if err != nil || failure != nil {
		t.Fatalf("ReadActivity = %v, %v", failure, err)
	}
	if result.ViewerCanComment || result.Truncated {
		t.Errorf("result = %+v", result)
	}
	kinds := []forge.ActivityItemKind{}
	for _, item := range result.Items {
		kinds = append(kinds, item.Kind)
	}
	want := []forge.ActivityItemKind{forge.ActivityClosed, forge.ActivityComment, forge.ActivityReopened}
	if !reflect.DeepEqual(kinds, want) {
		t.Errorf("kinds = %v; want %v", kinds, want)
	}
}

func TestDropsStateChangesBeforeTheFirstNoteOfACutPage(t *testing.T) {
	_, api := activityGitLab(t, notesAnswer([]any{map[string]any{"system": false, "body": "Looks right.",
		"createdAt": "2026-11-08T12:10:00+08:00", "url": pageOfNote(1),
		"author":   map[string]any{"username": "lin", "avatarUrl": linAuthor.avatarURL, "bot": false},
		"position": nil, "systemNoteMetadata": nil}}, true),
		jsonOutput([]any{stateEventOf("closed", "2026-11-08T12:00:00.000+08:00", &linAuthor),
			stateEventOf("reopened", "2026-11-08T12:20:00.000+08:00", &linAuthor)}))
	result, failure, err := ReadActivity(context.Background(), api, merge(6))
	if err != nil || failure != nil {
		t.Fatalf("ReadActivity = %v, %v", failure, err)
	}
	if !result.Truncated {
		t.Error("truncated = false")
	}
	kinds := []forge.ActivityItemKind{}
	for _, item := range result.Items {
		kinds = append(kinds, item.Kind)
	}
	if !reflect.DeepEqual(kinds, []forge.ActivityItemKind{forge.ActivityComment, forge.ActivityReopened}) {
		t.Errorf("kinds = %v", kinds)
	}
}

func TestSkipsANullNoteKeepingStateChanges(t *testing.T) {
	_, api := activityGitLab(t, notesAnswer([]any{nil}, true),
		jsonOutput([]any{stateEventOf("closed", "2026-11-08T12:00:00.000+08:00", &linAuthor)}))
	result, failure, err := ReadActivity(context.Background(), api, merge(6))
	if err != nil || failure != nil {
		t.Fatalf("ReadActivity = %v, %v", failure, err)
	}
	want := []forge.ChangeRequestActivityItem{
		activityEntry(detailOf{Kind: forge.ActivityClosed}, &linAuthor, "2026-11-08T12:00:00.000+08:00"),
	}
	if !reflect.DeepEqual(result.Items, want) || !result.Truncated || !result.ViewerCanComment {
		t.Errorf("result = %+v", result)
	}
}

func TestReturnsTheLatest100Entries(t *testing.T) {
	commits := strings.Builder{}
	for index := 0; index < 101; index++ {
		commits.WriteString("<li>")
		commits.WriteString(strconv.FormatInt(int64(index+0x10000000), 16))
		commits.WriteString(" - step ")
		commits.WriteString(jsInt(index))
		commits.WriteString("</li>")
	}
	_, api := activityGitLab(t, notesAnswer([]any{
		systemNoteJSON("commit", "added 101 commits\n\n<ul>"+commits.String()+"</ul>", activityAt, pageOfNote(1), linAuthor),
		map[string]any{"system": false, "body": "Looks right.", "createdAt": "2026-11-08T12:01:00+08:00", "url": pageOfNote(1),
			"author":   map[string]any{"username": "lin", "avatarUrl": linAuthor.avatarURL, "bot": false},
			"position": nil, "systemNoteMetadata": nil},
	}), jsonOutput([]any{}))
	result, failure, err := ReadActivity(context.Background(), api, merge(6))
	if err != nil || failure != nil {
		t.Fatalf("ReadActivity = %v, %v", failure, err)
	}
	if !result.Truncated || len(result.Items) != 100 {
		t.Fatalf("result = truncated %v, %d items", result.Truncated, len(result.Items))
	}
	first := result.Items[0]
	if first.Kind != forge.ActivityCommit || first.Sha != "10000002" || first.Title != "step 2" {
		t.Errorf("first item = %+v", first)
	}
	if result.Items[99].Kind != forge.ActivityComment {
		t.Errorf("last item = %+v", result.Items[99])
	}
}

func TestReportsActivityGitLabDidNotProvide(t *testing.T) {
	cases := []struct {
		label  string
		notes  GlabOutput
		states GlabOutput
		want   forge.ForgeFailure
	}{
		{"a missing merge request", jsonOutput(map[string]any{"data": map[string]any{"project": map[string]any{"id": activityProject, "mergeRequest": nil}}}), jsonOutput([]any{}),
			forge.ForgeFailure{Code: forge.FailureNotFound, Message: "merge request 3 was not found"}},
		{"a missing project", jsonOutput(map[string]any{"data": map[string]any{"project": nil}}), failed("", 1, "glab: 404 Project Not Found (HTTP 404)"),
			forge.ForgeFailure{Code: forge.FailureNotFound, Message: "merge request 3 was not found"}},
		{"an unexpected answer", jsonOutput(map[string]any{"data": map[string]any{"project": map[string]any{"id": activityProject, "mergeRequest": map[string]any{"notes": 1}}}}), jsonOutput([]any{}),
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitLab response to the activity read"}},
		{"a note without a time", notesAnswer([]any{map[string]any{"system": false, "body": "x", "createdAt": "yesterday", "url": nil,
			"author": nil, "position": nil, "systemNoteMetadata": nil}}), jsonOutput([]any{}),
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitLab response to the activity read"}},
		{"a refused note read", failed("", 1, "glab: 502 Bad Gateway (HTTP 502)"), jsonOutput([]any{}),
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "502 Bad Gateway (HTTP 502)"}},
		{"a refused state change read", notesAnswer([]any{activityNoteJSON(t)}), failed("", 1, "glab: 500 Internal Server Error (HTTP 500)"),
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "500 Internal Server Error (HTTP 500)"}},
		{"an unexpected state change answer", notesAnswer([]any{activityNoteJSON(t)}), jsonOutput([]any{map[string]any{"state": "closed"}}),
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitLab response to the state change read"}},
	}
	for _, entry := range cases {
		_, api := activityGitLab(t, entry.notes, entry.states)
		_, failure, err := ReadActivity(context.Background(), api, merge(3))
		if err != nil || failure == nil || *failure != entry.want {
			t.Errorf("%s: failure = %v, %v; want %+v", entry.label, failure, err, entry.want)
		}
	}
}

// activityNoteJSON is one person's note in JSON.
func activityNoteJSON(t *testing.T) map[string]any {
	t.Helper()
	return map[string]any{"system": false, "body": "Looks right.", "createdAt": activityAt, "url": pageOfNote(1),
		"author":   map[string]any{"username": "lin", "avatarUrl": linAuthor.avatarURL, "bot": false},
		"position": nil, "systemNoteMetadata": nil}
}

func TestActivityRejectsAProjectPathGitLabCannotHoldBeforeAnyRequest(t *testing.T) {
	glab := staticGlab(notesAnswer([]any{}))
	_, _, err := ReadActivity(context.Background(), NewGitLabApi(glab.run),
		merge(6, forge.ForgeRepository{Forge: "gitlab", Host: host, Owner: "group/sub", Name: "a b"}))
	if err == nil || err.Error() != `forge-gitlab: invalid project "group/sub/a b"` {
		t.Fatalf("error = %v", err)
	}
	if len(glab.recorded()) != 0 {
		t.Errorf("calls = %d", len(glab.recorded()))
	}
}

func TestGivesAnEntryTheFullNameOfTheOneListedCommitItsAbbreviationStarts(t *testing.T) {
	listed := func(sha string) forge.ForgeCommit {
		return forge.ForgeCommit{Sha: sha, Title: "T", AuthoredAt: "D"}
	}
	commit := func(sha string) forge.ChangeRequestActivityItem {
		return forge.ChangeRequestActivityItem{At: "D", Kind: forge.ActivityCommit, Sha: sha, Title: "T"}
	}
	closed := forge.ChangeRequestActivityItem{At: "D", Kind: forge.ActivityClosed}
	commits := []forge.ForgeCommit{listed(padRight("1a2b3c4d", 40, "0")), listed(padRight("5e6f0000", 40, "1")), listed(padRight("5e6f0000", 40, "2"))}
	got := WithListedCommitNames([]forge.ChangeRequestActivityItem{commit("1a2b3c4d"), closed, commit("5e6f0000"), commit("77777777")}, commits)
	want := []forge.ChangeRequestActivityItem{commit(padRight("1a2b3c4d", 40, "0")), closed, commit("5e6f0000"), commit("77777777")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("names = %+v\nwant %+v", got, want)
	}
}

// padRight pads text with filler up to length.
func padRight(text string, length int, filler string) string {
	for len(text) < length {
		text += filler
	}
	return text
}

func TestCountsDiffCommentsOneAuthorWroteInARowAsOneReview(t *testing.T) {
	onDiff := map[string]any{"positionType": "text"}
	noteAt := func(id int, createdAt string, author *activityAuthor) map[string]any {
		var authorValue any
		if author != nil {
			authorValue = map[string]any{"username": author.username, "avatarUrl": author.avatarURL, "bot": author.bot}
		}
		return map[string]any{"system": false, "body": "Looks right.", "createdAt": createdAt, "url": pageOfNote(id),
			"author": authorValue, "position": onDiff, "systemNoteMetadata": nil}
	}
	notes := []ActivityNote{
		activityNoteOf(t, map[string]any{"position": onDiff, "url": pageOfNote(1)}),
		activityNoteOf(t, map[string]any{"position": onDiff, "url": pageOfNote(2), "createdAt": "2026-11-08T12:00:05+08:00"}),
		activityNoteOf(t, map[string]any{"position": onDiff, "url": pageOfNote(3), "author": map[string]any{"username": "zhou", "avatarUrl": zhouAuthor.avatarURL, "bot": false}}),
		activityNoteOf(t, map[string]any{"position": onDiff, "url": pageOfNote(4)}),
		systemNoteOf(t, "outdated", "changed this line in [version 2 of the diff](/group/sub/app/-/merge_requests/6/diffs)",
			map[string]any{"position": onDiff}),
		activityNoteOf(t, map[string]any{"position": onDiff, "url": pageOfNote(6)}),
		activityNoteOf(t, map[string]any{"body": "Two questions above.", "url": pageOfNote(7)}),
		activityNoteOf(t, map[string]any{"position": onDiff, "url": pageOfNote(8), "author": nil}),
		activityNoteOf(t, map[string]any{"position": onDiff, "url": pageOfNote(9), "author": nil}),
	}
	_ = noteAt
	review := func(comments int, url string) detailOf {
		return detailOf{Kind: forge.ActivityReview, Verdict: forge.VerdictCommented, URL: ptr(url), Comments: comments}
	}
	want := []forge.ChangeRequestActivityItem{
		activityEntry(review(2, pageOfNote(1)), &linAuthor, ""),
		activityEntry(review(1, pageOfNote(3)), &zhouAuthor, ""),
		activityEntry(review(1, pageOfNote(4)), &linAuthor, ""),
		activityEntry(review(1, pageOfNote(6)), &linAuthor, ""),
		activityEntry(detailOf{Kind: forge.ActivityComment, Body: "Two questions above.", URL: ptr(pageOfNote(7))}, &linAuthor, ""),
		activityEntry(review(2, pageOfNote(8)), nil, ""),
	}
	got := NoteEntries(host, activityProject, notes)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("entries = %#v\nwant %#v", got, want)
	}
}

func TestMapsSystemNotes(t *testing.T) {
	type expected struct {
		label   string
		action  string
		body    string
		details []detailOf
	}
	renamed := func(from, to string) detailOf {
		return detailOf{Kind: forge.ActivityRenamed, From: from, To: to}
	}
	cases := []expected{
		{"an approval", "approved", "approved this merge request",
			[]detailOf{{Kind: forge.ActivityReview, Verdict: forge.VerdictApproved, URL: ptr(pageOfNote(1))}}},
		{"a change request", "requested_changes", "requested changes",
			[]detailOf{{Kind: forge.ActivityReview, Verdict: forge.VerdictChangesRequested, URL: ptr(pageOfNote(1))}}},
		{"a review without a decision", "reviewed", "left review comments",
			[]detailOf{{Kind: forge.ActivityReview, Verdict: forge.VerdictCommented, URL: ptr(pageOfNote(1))}}},
		{"review requests", "reviewer", "requested review from @lin, @zhou.yu, and @wang-",
			[]detailOf{{Kind: forge.ActivityReviewRequested, Reviewer: ptr("lin")}, {Kind: forge.ActivityReviewRequested, Reviewer: ptr("zhou.yu")},
				{Kind: forge.ActivityReviewRequested, Reviewer: ptr("wang-")}}},
		{"a review request beside a withdrawn one", "reviewer", "requested review from @l and removed review request for @zhou",
			[]detailOf{{Kind: forge.ActivityReviewRequested, Reviewer: ptr("l")},
				{Kind: forge.ActivityOther, Text: "removed review request for @zhou"}}},
		{"a withdrawn review request", "reviewer", "removed review request for @zhou",
			[]detailOf{{Kind: forge.ActivityOther, Text: "removed review request for @zhou"}}},
		{"a review request in the language of the user who asked again", "reviewer", "请求审核 @lin",
			[]detailOf{{Kind: forge.ActivityReviewRequested, Reviewer: ptr("lin")}}},
		{"a reviewer note that names no account", "reviewer", "changed the reviewers",
			[]detailOf{{Kind: forge.ActivityOther, Text: "changed the reviewers"}}},
		{"a cleared draft mark", "title", "marked this merge request as **ready**",
			[]detailOf{{Kind: forge.ActivityReadyForReview}}},
		{"a draft mark", "title", "marked this merge request as **draft**",
			[]detailOf{{Kind: forge.ActivityConvertedToDraft}}},
		{"a title change written as HTML", "title",
			`<p>changed title from <code class="idiff">Draft: <span class="idiff left right deletion">Add</span> parser &amp; lexer</code> to <code class="idiff">Draft: <span class="idiff left right addition">Split the</span> parser &amp; lexer</code></p>`,
			[]detailOf{renamed("Draft: Add parser & lexer", "Draft: Split the parser & lexer")}},
		{"a title change written as Markdown", "title", "changed title from **{-Add-} parser** to **{+Split the+} parser{+ and lexer+}**",
			[]detailOf{renamed("Add parser", "Split the parser and lexer")}},
		{"a title note in other words", "title", "marked this merge request as **blocked**",
			[]detailOf{{Kind: forge.ActivityOther, Text: "marked this merge request as blocked"}}},
		{"added commits", "commit",
			"added 15 commits\n\n<ul><li>1a2b3c4d - 1 commit from branch <code>main</code></li><li>2b3c4d5e...3c4d5e6f - 12 earlier commits</li><li>4d5e6f7a - fix: don&#39;t drop &lt;T&gt; &amp; &quot;U&quot;</li><li>5e6f7a8b - test: cover it</li></ul>\n\n[Compare with previous version](/group/sub/app/-/merge_requests/6/diffs?diff_id=9&start_sha=" + repeated("b") + ")",
			[]detailOf{
				{Kind: forge.ActivityOther, Text: "1a2b3c4d - 1 commit from branch main"},
				{Kind: forge.ActivityOther, Text: "2b3c4d5e...3c4d5e6f - 12 earlier commits"},
				{Kind: forge.ActivityCommit, Sha: "4d5e6f7a", Title: `fix: don't drop <T> & "U"`},
				{Kind: forge.ActivityCommit, Sha: "5e6f7a8b", Title: "test: cover it"},
			}},
		{"a commit note without a list", "commit",
			"added 2 commits\n\n[Compare with previous version](/group/sub/app/-/merge_requests/6/diffs)",
			[]detailOf{{Kind: forge.ActivityOther, Text: "added 2 commits Compare with previous version"}}},
		{"an enabled automatic merge", "merge", "enabled an automatic merge when all merge checks for " + repeated("a") + " pass",
			[]detailOf{{Kind: forge.ActivityAutoMergeEnabled}}},
		{"a cancelled automatic merge", "merge", "canceled the automatic merge",
			[]detailOf{{Kind: forge.ActivityAutoMergeDisabled}}},
		{"an aborted automatic merge", "merge",
			"aborted the automatic merge because the source branch was updated. [Learn more](https://gitlab.example.test/help/merge).",
			[]detailOf{{Kind: forge.ActivityAutoMergeDisabled}}},
		{"another note about merging", "merge", "started a merge train",
			[]detailOf{{Kind: forge.ActivityOther, Text: "started a merge train"}}},
		{"an action without a kind of its own", "branch", "changed target branch from `main` to `release/2`",
			[]detailOf{{Kind: forge.ActivityOther, Text: "changed target branch from main to release/2"}}},
		{"a sentence with Markdown", "task", "marked the checklist item **Add the [guide](https://example.test/guide)** as completed",
			[]detailOf{{Kind: forge.ActivityOther, Text: "marked the checklist item Add the guide as completed"}}},
		{"a sentence with HTML", "pinned_embed",
			"<p>moved the <code>cache</code> setting</p>\n\n<ul><li>first</li><li>second &amp; last</li></ul>",
			[]detailOf{{Kind: forge.ActivityOther, Text: "moved the cache setting first second & last"}}},
	}
	for _, entry := range cases {
		note := systemNoteOf(t, entry.action, entry.body)
		got := NoteEntries(host, activityProject, []ActivityNote{note})
		want := make([]forge.ChangeRequestActivityItem, 0, len(entry.details))
		for _, detail := range entry.details {
			want = append(want, activityEntry(detail, &linAuthor, ""))
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: entries = %#v\nwant %#v", entry.label, got, want)
		}
	}
}

func TestMapsASystemNoteWithoutAnActionAsARecordInGitLabsWords(t *testing.T) {
	note := activityNoteOf(t, map[string]any{"system": true, "body": "resolved all threads",
		"systemNoteMetadata": map[string]any{"action": nil}})
	got := NoteEntries(host, activityProject, []ActivityNote{note})
	want := []forge.ChangeRequestActivityItem{activityEntry(detailOf{Kind: forge.ActivityOther, Text: "resolved all threads"}, &linAuthor, "")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("entries = %#v", got)
	}
}
