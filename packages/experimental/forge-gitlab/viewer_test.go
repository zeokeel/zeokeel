// Port of DSH tests/viewer.spec.ts.

package forgegitlab

import (
	"context"
	"reflect"
	"strings"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// viewerScope is every project on host, 20 merge requests.
var viewerScope = ViewerScope{Host: host, Limit: 20}

// viewerRowJSON is one merge request as the list queries return it: in
// group/sub/app, with a passed pipeline and no reviewers.
func viewerRowJSON(iid string, overrides ...map[string]any) map[string]any {
	row := map[string]any{
		"iid": iid, "title": "Change " + iid, "webUrl": "https://" + host + "/group/sub/app/-/merge_requests/" + iid,
		"draft": false, "updatedAt": "2026-11-10T08:00:00Z", "diffHeadSha": repeated("a"), "approved": false,
		"author":       map[string]any{"username": "octo", "avatarUrl": "/uploads/-/system/user/avatar/7/octo.png", "bot": false},
		"project":      map[string]any{"fullPath": "group/sub/app"},
		"headPipeline": map[string]any{"status": "SUCCESS"}, "reviewers": map[string]any{"nodes": []any{}},
	}
	for _, override := range overrides {
		for key, value := range override {
			row[key] = value
		}
	}
	return row
}

// viewerReviewer is one reviewer of a row in reviewState, or one GitLab reports
// no interaction for.
func viewerReviewer(username string, reviewState any) map[string]any {
	var interaction any
	if reviewState != nil {
		interaction = map[string]any{"reviewState": reviewState}
	}
	return map[string]any{"username": username, "mergeRequestInteraction": interaction}
}

// listAnswer is an answer to a query of one connection as lin.
func listAnswer(nodes []any, count ...int) GlabOutput {
	total := len(nodes)
	if len(count) > 0 {
		total = count[0]
	}
	return jsonOutput(map[string]any{"data": map[string]any{"currentUser": map[string]any{"username": "lin",
		"list": map[string]any{"count": total, "nodes": nodes}}}})
}

func TestViewerQueriesSelectEachList(t *testing.T) {
	page := "state: opened, sort: UPDATED_DESC, first: $first, projectPath: $project"
	rows := "{ count nodes { ...ViewerRow } }"
	awaited := "reviewStates: [UNREVIEWED, REVIEW_STARTED]"
	reviewed := "reviewStates: [REVIEWED, REQUESTED_CHANGES, APPROVED, UNAPPROVED], not: { authorUsername: $me }"
	assigned := "not: { authorUsername: $me, reviewerUsername: $me }"
	if !strings.Contains(ViewerReviewRequestedQuery, "list: reviewRequestedMergeRequests("+page+", "+awaited+") "+rows) {
		t.Errorf("review-requested query = %s", ViewerReviewRequestedQuery)
	}
	if !strings.Contains(ViewerAuthoredQuery, "list: authoredMergeRequests("+page+") "+rows) {
		t.Errorf("authored query = %s", ViewerAuthoredQuery)
	}
	if !strings.Contains(ViewerInvolvedQuery, "reviewed: reviewRequestedMergeRequests("+page+", "+reviewed+") "+rows) {
		t.Errorf("involved query = %s", ViewerInvolvedQuery)
	}
	if !strings.Contains(ViewerInvolvedQuery, "assigned: assignedMergeRequests("+page+", "+assigned+") "+rows) {
		t.Errorf("involved query = %s", ViewerInvolvedQuery)
	}
	for _, query := range []string{ViewerReviewRequestedQuery, ViewerAuthoredQuery, ViewerInvolvedQuery} {
		if !strings.Contains(query, "reviewers(first: 20) { nodes { username mergeRequestInteraction { reviewState } } }") {
			t.Errorf("query misses the reviewer selection: %s", query)
		}
	}
	if !strings.Contains(ViewerCountQuery, "awaited: reviewRequestedMergeRequests(state: opened, "+awaited+") { count }") ||
		!strings.Contains(ViewerCountQuery, "authored: authoredMergeRequests(state: opened) { count }") ||
		!strings.Contains(ViewerCountQuery, "reviewed: reviewRequestedMergeRequests(state: opened, "+reviewed+") { count }") ||
		!strings.Contains(ViewerCountQuery, "assigned: assignedMergeRequests(state: opened, "+assigned+") { count }") {
		t.Errorf("count query = %s", ViewerCountQuery)
	}
	if strings.Contains(ViewerCountQuery, "nodes") {
		t.Error("the count query selects nodes")
	}
	for _, query := range []string{ViewerInvolvedQuery, ViewerCountQuery} {
		if strings.Contains(query, "not: { reviewStates") {
			t.Errorf("query negates a review state: %s", query)
		}
	}
	states := append(append([]string{}, AwaitedReviewStates...), GivenReviewStates...)
	sortStrings(states)
	want := []string{"APPROVED", "REQUESTED_CHANGES", "REVIEWED", "REVIEW_STARTED", "UNAPPROVED", "UNREVIEWED"}
	if !reflect.DeepEqual(states, want) {
		t.Errorf("review states = %v; want %v", states, want)
	}
}

// sortStrings sorts strings.
func sortStrings(values []string) {
	for index := 1; index < len(values); index++ {
		for cursor := index; cursor > 0 && values[cursor-1] > values[cursor]; cursor-- {
			values[cursor-1], values[cursor] = values[cursor], values[cursor-1]
		}
	}
}

func TestReadsTheMergeRequestsThatAwaitTheUsersReview(t *testing.T) {
	glab := staticGlab(listAnswer([]any{
		viewerRowJSON("8"),
		viewerRowJSON("7", map[string]any{
			"draft": true, "author": map[string]any{"username": "renovate", "avatarUrl": nil, "bot": true},
			"headPipeline": nil, "project": map[string]any{"fullPath": "group/app"},
			"reviewers": map[string]any{"nodes": []any{viewerReviewer("zhou", "REQUESTED_CHANGES"), viewerReviewer("Lin", "REVIEW_STARTED")}},
		}),
		viewerRowJSON("6", map[string]any{"author": nil, "approved": true, "headPipeline": map[string]any{"status": "FAILED"}}),
		viewerRowJSON("5", map[string]any{"project": map[string]any{"fullPath": "app"}}),
		viewerRowJSON("4", map[string]any{"project": map[string]any{"fullPath": "group/bad name/app"}}),
		viewerRowJSON("0"),
		viewerRowJSON("1e3"),
		viewerRowJSON("3", map[string]any{"diffHeadSha": nil}),
	}, 32))
	list, failure, err := ReadViewerList(context.Background(), NewGitLabApi(glab.run), forge.ViewerReviewRequested, viewerScope)
	if err != nil || failure != nil {
		t.Fatalf("ReadViewerList = %v, %v", failure, err)
	}
	wantArgs := []string{"api", "graphql", "--hostname", host, "--input", "-", "-H", "Content-Type: application/json"}
	if len(glab.recorded()) != 1 || !reflect.DeepEqual(glab.recorded()[0].Args, wantArgs) {
		t.Fatalf("calls = %+v", glab.recorded())
	}
	sentBody := sentBodyOf(t, glab.recorded()[0])
	if sentBody.Query != ViewerReviewRequestedQuery || !reflect.DeepEqual(sentBody.Variables, map[string]any{"first": float64(20), "project": nil}) {
		t.Errorf("sent = %+v", sentBody)
	}
	if list.Viewer != "lin" || list.Total != 32 || len(list.Items) != 3 {
		t.Fatalf("list = %+v", list)
	}
	octoAvatar := "https://" + host + "/uploads/-/system/user/avatar/7/octo.png"
	first := list.Items[0]
	if first.Ref != merge(8) || first.URL != "https://"+host+"/group/sub/app/-/merge_requests/8" || first.Title != "Change 8" ||
		first.Draft || first.Author == nil || first.Author.Login != "octo" || first.Author.AvatarURL == nil ||
		*first.Author.AvatarURL != octoAvatar || first.Author.Bot || first.HeadSha != repeated("a") ||
		first.ChecksRollup != forge.RollupSuccess || first.ReviewDecision != forge.DecisionNone || first.ViewerReview != nil ||
		first.ViewerRequest == nil || first.UpdatedAt != "2026-11-10T08:00:00Z" {
		t.Errorf("first item = %+v", first)
	}
	second := list.Items[1]
	if second.Ref.Repository.Owner != "group" || second.Ref.Repository.Name != "app" || !second.Draft || second.Author == nil ||
		!second.Author.Bot || second.ChecksRollup != forge.RollupNone || second.ReviewDecision != forge.DecisionChangesRequested ||
		second.ViewerReview != nil || second.ViewerRequest == nil {
		t.Errorf("second item = %+v", second)
	}
	third := list.Items[2]
	if third.Title != "Change 6" || third.Author != nil || third.ChecksRollup != forge.RollupFailure ||
		third.ReviewDecision != forge.DecisionApproved {
		t.Errorf("third item = %+v", third)
	}
}

func TestReadsTheMergeRequestsTheUserWrote(t *testing.T) {
	glab := staticGlab(listAnswer([]any{
		viewerRowJSON("9", map[string]any{"reviewers": map[string]any{"nodes": []any{viewerReviewer("zhou", "UNREVIEWED"), viewerReviewer("lin", "APPROVED")}}}),
		viewerRowJSON("8", map[string]any{"reviewers": map[string]any{"nodes": []any{viewerReviewer("lin", nil)}}}),
		viewerRowJSON("7", map[string]any{"reviewers": map[string]any{"nodes": []any{viewerReviewer("lin", "SOMETHING_NEW")}}}),
		viewerRowJSON("6", map[string]any{"reviewers": map[string]any{"nodes": []any{viewerReviewer("zhou", "REVIEWED")}}}),
	}))
	inProject := ViewerScope{Host: host, Repository: &forge.RepositoryName{Owner: "group/sub", Name: "app"}, Limit: 5}
	list, failure, err := ReadViewerList(context.Background(), NewGitLabApi(glab.run), forge.ViewerAuthored, inProject)
	if err != nil || failure != nil {
		t.Fatalf("ReadViewerList = %v, %v", failure, err)
	}
	sentBody := sentBodyOf(t, glab.recorded()[0])
	if sentBody.Query != ViewerAuthoredQuery || !reflect.DeepEqual(sentBody.Variables, map[string]any{"first": float64(5), "project": "group/sub/app"}) {
		t.Errorf("sent = %+v", sentBody)
	}
	type row struct {
		number  int
		review  *forge.ChangeRequestViewerReview
		request *forge.ViewerRequest
	}
	got := []row{}
	for _, item := range list.Items {
		got = append(got, row{number: item.Ref.Number, review: item.ViewerReview, request: item.ViewerRequest})
	}
	approved := forge.VerdictApproved
	want := []row{
		{9, &forge.ChangeRequestViewerReview{Verdict: approved}, nil},
		{8, nil, &forge.ViewerRequest{}},
		{7, nil, nil},
		{6, nil, nil},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("items = %+v\nwant %+v", got, want)
	}
	if list.Viewer != "lin" || list.Total != 4 {
		t.Errorf("list = %+v", list)
	}
}

func TestMergesTheReviewedAndAssignedMergeRequestsByUpdateTime(t *testing.T) {
	reviewedNodes := []any{
		viewerRowJSON("1", map[string]any{"updatedAt": "2026-11-10T10:00:00Z",
			"reviewers": map[string]any{"nodes": []any{viewerReviewer("lin", "REVIEWED")}}}),
		viewerRowJSON("3", map[string]any{"updatedAt": "2026-11-10T08:00:00Z"}),
		viewerRowJSON("5", map[string]any{"updatedAt": "2026-11-10T11:00:00Z", "diffHeadSha": nil}),
	}
	assignedNodes := []any{
		// An instance in another time zone reports the same instant with its
		// offset.
		viewerRowJSON("2", map[string]any{"updatedAt": "2026-11-10T17:30:00+08:00"}),
		viewerRowJSON("4", map[string]any{"updatedAt": "2026-11-10T07:00:00Z"}),
	}
	user := map[string]any{
		"username": "lin",
		"reviewed": map[string]any{"count": 4, "nodes": reviewedNodes},
		"assigned": map[string]any{"count": 5, "nodes": assignedNodes},
	}
	glab := staticGlab(jsonOutput(map[string]any{"data": map[string]any{"currentUser": user}}))
	scope := viewerScope
	scope.Limit = 3
	list, failure, err := ReadInvolvedList(context.Background(), NewGitLabApi(glab.run), scope, "lin")
	if err != nil || failure != nil {
		t.Fatalf("ReadInvolvedList = %v, %v", failure, err)
	}
	sentBody := sentBodyOf(t, glab.recorded()[0])
	if sentBody.Query != ViewerInvolvedQuery || !reflect.DeepEqual(sentBody.Variables,
		map[string]any{"first": float64(3), "project": nil, "me": "lin"}) {
		t.Errorf("sent = %+v", sentBody)
	}
	if len(glab.recorded()) != 1 {
		t.Errorf("calls = %d", len(glab.recorded()))
	}
	numbers := []int{}
	for _, item := range list.Items {
		numbers = append(numbers, item.Ref.Number)
	}
	if !reflect.DeepEqual(numbers, []int{1, 2, 3}) {
		t.Errorf("numbers = %v", numbers)
	}
	if list.Items[0].ViewerReview == nil || list.Items[0].ViewerReview.Verdict != forge.VerdictCommented {
		t.Errorf("first review = %+v", list.Items[0].ViewerReview)
	}
	if list.Viewer != "lin" || list.Total != 9 {
		t.Errorf("list = %+v", list)
	}
}

func TestRefusesAProjectPathGitLabCannotHoldWithoutARequest(t *testing.T) {
	glab := staticGlab(listAnswer([]any{}))
	api := NewGitLabApi(glab.run)
	refused := forge.ForgeFailure{Code: forge.FailureNotFound, Message: "the project path cannot be searched"}
	for _, scope := range []ViewerScope{
		{Host: host, Repository: &forge.RepositoryName{Owner: "group/bad name", Name: "app"}, Limit: 20},
		{Host: host, Repository: &forge.RepositoryName{Owner: "group", Name: "sub/app"}, Limit: 20},
	} {
		_, failure, err := ReadViewerList(context.Background(), api, forge.ViewerAuthored, scope)
		if err != nil || failure == nil || *failure != refused {
			t.Errorf("failure = %v, %v", failure, err)
		}
	}
	_, failure, err := ReadInvolvedList(context.Background(), api,
		ViewerScope{Host: host, Repository: &forge.RepositoryName{Owner: "..", Name: "app"}, Limit: 20}, "lin")
	if err != nil || failure == nil || *failure != refused {
		t.Errorf("involved failure = %v, %v", failure, err)
	}
	if len(glab.recorded()) != 0 {
		t.Errorf("calls = %d", len(glab.recorded()))
	}
}

func TestCountsEveryListInOneRequest(t *testing.T) {
	user := map[string]any{
		"username": "lin",
		"awaited":  map[string]any{"count": 32},
		"authored": map[string]any{"count": 23},
		"reviewed": map[string]any{"count": 4},
		"assigned": map[string]any{"count": 11},
	}
	glab := staticGlab(jsonOutput(map[string]any{"data": map[string]any{"currentUser": user}}))
	counts, failure, err := CountViewerLists(context.Background(), NewGitLabApi(glab.run), host, "lin")
	if err != nil || failure != nil {
		t.Fatalf("CountViewerLists = %v, %v", failure, err)
	}
	want := map[forge.ForgeViewerFilter]int{forge.ViewerReviewRequested: 32, forge.ViewerAuthored: 23, forge.ViewerInvolved: 15}
	if counts.Viewer != "lin" || !reflect.DeepEqual(counts.Counts, want) {
		t.Errorf("counts = %+v", counts)
	}
	if len(glab.recorded()) != 1 || sentBodyOf(t, glab.recorded()[0]).Query != ViewerCountQuery ||
		!reflect.DeepEqual(sentBodyOf(t, glab.recorded()[0]).Variables, map[string]any{"me": "lin"}) {
		t.Errorf("calls = %+v", glab.recorded())
	}
}

func TestReadsTheUsernameOfTheSignedInUser(t *testing.T) {
	glab := staticGlab(jsonOutput(map[string]any{"data": map[string]any{"currentUser": map[string]any{"username": "lin"}}}))
	name, failure, err := ReadViewerName(context.Background(), NewGitLabApi(glab.run), host)
	if err != nil || failure != nil || name != "lin" {
		t.Fatalf("ReadViewerName = %q, %v, %v", name, failure, err)
	}
	if len(glab.recorded()) != 1 || sentBodyOf(t, glab.recorded()[0]).Query != ViewerNameQuery {
		t.Errorf("calls = %+v", glab.recorded())
	}
	if variables := sentBodyOf(t, glab.recorded()[0]).Variables; len(variables) != 0 {
		t.Errorf("variables = %v", variables)
	}
}

func TestReportsAnAnswerWithoutASignedInUserAsUnauthenticated(t *testing.T) {
	api := func() *GitLabApi {
		return NewGitLabApi(staticGlab(jsonOutput(map[string]any{"data": map[string]any{"currentUser": nil}})).run)
	}
	signedOut := forge.ForgeFailure{Code: forge.FailureUnauthenticated, Message: "GitLab named no signed-in user on " + host}
	reads := []struct {
		label string
		read  func() (*forge.ForgeFailure, error)
	}{
		{"a list", func() (*forge.ForgeFailure, error) {
			_, failure, err := ReadViewerList(context.Background(), api(), forge.ViewerReviewRequested, viewerScope)
			return failure, err
		}},
		{"the involved list", func() (*forge.ForgeFailure, error) {
			_, failure, err := ReadInvolvedList(context.Background(), api(), viewerScope, "lin")
			return failure, err
		}},
		{"the counts", func() (*forge.ForgeFailure, error) {
			_, failure, err := CountViewerLists(context.Background(), api(), host, "lin")
			return failure, err
		}},
		{"the username", func() (*forge.ForgeFailure, error) {
			_, failure, err := ReadViewerName(context.Background(), api(), host)
			return failure, err
		}},
	}
	for _, entry := range reads {
		failure, err := entry.read()
		if err != nil || failure == nil || *failure != signedOut {
			t.Errorf("%s: failure = %v, %v", entry.label, failure, err)
		}
	}
}

func TestReportsAnAnswerItCannotReadAsUnavailable(t *testing.T) {
	cases := []struct {
		label   string
		subject string
		answer  GlabOutput
	}{
		{"a list", "merge request list", jsonOutput(map[string]any{"data": map[string]any{"currentUser": map[string]any{"username": 7}}})},
		{"the involved list", "merge request list", jsonOutput(map[string]any{"data": map[string]any{"project": nil}})},
		{"the counts", "merge request count", jsonOutput(map[string]any{"data": map[string]any{"currentUser": map[string]any{"username": 7}}})},
		{"the username", "user read", jsonOutput(map[string]any{"data": map[string]any{"project": nil}})},
	}
	for _, entry := range cases {
		api := NewGitLabApi(staticGlab(entry.answer).run)
		var failure *forge.ForgeFailure
		var err error
		switch entry.label {
		case "a list":
			_, failure, err = ReadViewerList(context.Background(), api, forge.ViewerReviewRequested, viewerScope)
		case "the involved list":
			_, failure, err = ReadInvolvedList(context.Background(), api, viewerScope, "lin")
		case "the counts":
			_, failure, err = CountViewerLists(context.Background(), api, host, "lin")
		default:
			_, failure, err = ReadViewerName(context.Background(), api, host)
		}
		want := forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitLab response to the " + entry.subject}
		if err != nil || failure == nil || *failure != want {
			t.Errorf("%s: failure = %v, %v; want %+v", entry.label, failure, err, want)
		}
	}
}

func TestReportsFailedViewerReads(t *testing.T) {
	cases := []struct {
		label  string
		answer GlabOutput
		want   forge.ForgeFailure
	}{
		{"a signed-out glab", failed("", 1, "Unauthenticated."),
			forge.ForgeFailure{Code: forge.FailureUnauthenticated, Message: "Unauthenticated."}},
		{"a gateway error", failed("", 1, "glab: 502 Bad Gateway (HTTP 502)"),
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "502 Bad Gateway (HTTP 502)"}},
		{"a query over GitLab's complexity limit",
			failed(`{"errors":[{"message":"Query has complexity of 270, which exceeds max complexity of 250"}]}`, 1, ""),
			forge.ForgeFailure{Code: forge.FailureTooLarge, Message: "Query has complexity of 270, which exceeds max complexity of 250"}},
	}
	for _, entry := range cases {
		api := NewGitLabApi(staticGlab(entry.answer).run)
		reads := []func() (*forge.ForgeFailure, error){
			func() (*forge.ForgeFailure, error) {
				_, failure, err := ReadViewerList(context.Background(), api, forge.ViewerReviewRequested, viewerScope)
				return failure, err
			},
			func() (*forge.ForgeFailure, error) {
				_, failure, err := ReadInvolvedList(context.Background(), api, viewerScope, "lin")
				return failure, err
			},
			func() (*forge.ForgeFailure, error) {
				_, failure, err := CountViewerLists(context.Background(), api, host, "lin")
				return failure, err
			},
			func() (*forge.ForgeFailure, error) {
				_, failure, err := ReadViewerName(context.Background(), api, host)
				return failure, err
			},
		}
		for _, read := range reads {
			failure, err := read()
			if err != nil || failure == nil || *failure != entry.want {
				t.Errorf("%s: failure = %v, %v; want %+v", entry.label, failure, err, entry.want)
			}
		}
	}
}
