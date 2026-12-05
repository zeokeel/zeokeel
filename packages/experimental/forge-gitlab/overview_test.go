// Port of DSH tests/overview.spec.ts.

package forgegitlab

import (
	"context"
	"reflect"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

var overviewContext = context.Background()

// headSha is the confirmed head of the overview tests.
var headSha = repeated("a")

// checkOfStateWithRerun is one check that names rerun.
func checkOfStateWithRerun(state forge.CheckState, rerun *forge.ForgeCheckID) forge.ChangeRequestCheck {
	return forge.ChangeRequestCheck{Name: string(state), State: state, Rerun: rerun}
}

// refusedRun is a `glab` run GitLab refused with an HTTP status.
func refusedRun(status int, message string) GlabOutput {
	if message == "" {
		message = "no"
	}
	return failed(`{"message":"`+message+`"}`, 1, "glab: "+message+" (HTTP "+jsInt(status)+")")
}

// checkOfState is one check of a snapshot, naming the head pipeline as its rerun.
func checkOfState(state forge.CheckState) forge.ChangeRequestCheck {
	value := forge.ForgeCheckID(pipelineID)
	return forge.ChangeRequestCheck{Name: string(state), State: state, Rerun: &value}
}

// checkOfStateWithoutRerun is one check no rerun names.
func checkOfStateWithoutRerun(state forge.CheckState) forge.ChangeRequestCheck {
	return forge.ChangeRequestCheck{Name: string(state), State: state}
}

func TestRetriesTheHeadPipelineOnceItHasFailedJobsAndNonePending(t *testing.T) {
	other := forge.ForgeCheckID("other")
	snapshot := forge.ChangeRequestSnapshot{HeadSha: headSha, Checks: []forge.ChangeRequestCheck{
		checkOfState(forge.CheckSuccess), checkOfState(forge.CheckFailure), checkOfState(forge.CheckCancelled),
		checkOfStateWithRerun(forge.CheckFailure, &other), checkOfStateWithoutRerun(forge.CheckPending),
	}}
	glab := staticGlab(jsonOutput(map[string]any{"id": 77}))
	result, err := RerunGitLabChecks(overviewContext, NewGitLabApi(glab.run),
		func() (forge.ChangeRequestSnapshot, *forge.ForgeFailure, error) {
			return snapshot, nil, nil
		}, merge(6), forge.ForgeRerunRequest{HeadSha: headSha})
	if err != nil || result != nil {
		t.Fatalf("RerunGitLabChecks = %v, %v", result, err)
	}
	if len(glab.recorded()) != 1 || !reflect.DeepEqual(glab.recorded()[0].Args[3:], []string{"-X", "POST", "projects/group%2Fsub%2Fapp/pipelines/77/retry"}) {
		t.Errorf("calls = %+v", glab.recorded())
	}
}

func TestRefusesAPipelineThatCannotBeRetried(t *testing.T) {
	noFailed := forge.ChangeRequestSnapshot{HeadSha: headSha, Checks: []forge.ChangeRequestCheck{
		checkOfState(forge.CheckSuccess), checkOfStateWithoutRerun(forge.CheckFailure),
	}}
	cases := []struct {
		label    string
		snapshot forge.ChangeRequestSnapshot
		message  string
	}{
		{"no failed job", noFailed, "No failed GitLab job of the head pipeline can be retried"},
		{"a pending job", forge.ChangeRequestSnapshot{HeadSha: headSha, Checks: []forge.ChangeRequestCheck{
			checkOfState(forge.CheckFailure), checkOfState(forge.CheckPending),
		}}, "The head pipeline still runs jobs; retry its failed jobs once they finish"},
	}
	for _, entry := range cases {
		glab := staticGlab(jsonOutput(map[string]any{"id": 77}))
		snapshot := entry.snapshot
		result, err := RerunGitLabChecks(overviewContext, NewGitLabApi(glab.run),
			func() (forge.ChangeRequestSnapshot, *forge.ForgeFailure, error) { return snapshot, nil, nil },
			merge(6), forge.ForgeRerunRequest{HeadSha: headSha})
		if err != nil || result == nil || result.Message != entry.message {
			t.Errorf("%s: result = %v, %v; want %q", entry.label, result, err, entry.message)
		}
		_ = entry.label
	}
	// A pipeline whose only failed job names no retry refuses with the first
	// message.
	glab := staticGlab(jsonOutput(map[string]any{"id": 77}))
	result, err := RerunGitLabChecks(overviewContext, NewGitLabApi(glab.run),
		func() (forge.ChangeRequestSnapshot, *forge.ForgeFailure, error) {
			return forge.ChangeRequestSnapshot{HeadSha: headSha, Checks: []forge.ChangeRequestCheck{
				checkOfState(forge.CheckSuccess), checkOfState(forge.CheckFailure),
			}}, nil, nil
		}, merge(6), forge.ForgeRerunRequest{HeadSha: headSha})
	if err != nil || result != nil {
		t.Errorf("a pipeline with a pending job result = %v, %v", result, err)
	}
}

func TestRefusesAMovedHeadAndReportsFailedRetries(t *testing.T) {
	read := func(snapshot forge.ChangeRequestSnapshot) func() (forge.ChangeRequestSnapshot, *forge.ForgeFailure, error) {
		return func() (forge.ChangeRequestSnapshot, *forge.ForgeFailure, error) { return snapshot, nil, nil }
	}
	glab := staticGlab(jsonOutput(map[string]any{"id": 77}))
	result, err := RerunGitLabChecks(overviewContext, NewGitLabApi(glab.run),
		read(forge.ChangeRequestSnapshot{HeadSha: headSha, Checks: []forge.ChangeRequestCheck{checkOfState(forge.CheckFailure)}}),
		merge(6), forge.ForgeRerunRequest{HeadSha: repeated("9")})
	if err != nil || result == nil || result.Code != forge.ActionStale ||
		result.Message != "the merge request head moved from "+repeated("9")+" to "+headSha {
		t.Errorf("moved head = %v, %v", result, err)
	}
	if len(glab.recorded()) != 0 {
		t.Errorf("calls = %d", len(glab.recorded()))
	}
	glab = staticGlab(refusedRun(403, ""))
	result, err = RerunGitLabChecks(overviewContext, NewGitLabApi(glab.run),
		read(forge.ChangeRequestSnapshot{HeadSha: headSha, Checks: []forge.ChangeRequestCheck{checkOfState(forge.CheckFailure)}}),
		merge(6), forge.ForgeRerunRequest{HeadSha: headSha})
	if err != nil || result == nil || result.Code != forge.ActionFailed || result.Message != "no (HTTP 403)" {
		t.Errorf("refused retry = %v, %v", result, err)
	}
	// A failed read reports its own code.
	for _, entry := range []struct {
		failure forge.ForgeFailure
		code    forge.ActionFailureCode
	}{
		{forge.ForgeFailure{Code: forge.FailureUnauthenticated, Message: "sign in"}, forge.ActionUnauthenticated},
		{forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "down"}, forge.ActionFailed},
	} {
		failure := entry.failure
		glab := staticGlab(jsonOutput(map[string]any{"id": 77}))
		result, err := RerunGitLabChecks(overviewContext, NewGitLabApi(glab.run),
			func() (forge.ChangeRequestSnapshot, *forge.ForgeFailure, error) {
				return forge.ChangeRequestSnapshot{}, &failure, nil
			}, merge(6), forge.ForgeRerunRequest{HeadSha: headSha})
		if err != nil || result == nil || result.Code != entry.code || result.Message != failure.Message {
			t.Errorf("failed read = %v, %v", result, err)
		}
	}
}

// reviewersAnswer is an answer to ReviewersQuery.
func reviewersAnswer(nodes []any, allowsMultiple bool) GlabOutput {
	return jsonOutput(map[string]any{"data": map[string]any{"project": map[string]any{"mergeRequest": map[string]any{
		"allowsMultipleReviewers": allowsMultiple, "reviewers": map[string]any{"nodes": nodes},
	}}}})
}

// requestReviews runs one request and reports the mutations it sent.
func requestReviews(t *testing.T, logins []forge.ReviewerSelector, current GlabOutput,
	mutation func(field string) GlabOutput) (*forge.ForgeActionFailure, error, []sentBody) {
	t.Helper()
	if mutation == nil {
		mutation = func(field string) GlabOutput {
			return jsonOutput(map[string]any{"data": map[string]any{field: map[string]any{"errors": []any{}}}})
		}
	}
	glab := newFakeGlab(func(_ string, call glabCall) (GlabOutput, error) {
		body := sentBodyOf(t, call)
		if body.Query == ReviewersQuery {
			return current, nil
		}
		field := "mergeRequestReviewerRereview"
		if body.Query == SetReviewersMutation {
			field = "mergeRequestSetReviewers"
		}
		return mutation(field), nil
	})
	result, err := RequestGitLabReviews(overviewContext, NewGitLabApi(glab.run), merge(6), forge.ForgeReviewersRequest{Reviewers: logins})
	mutations := []sentBody{}
	for _, call := range glab.recorded() {
		body := sentBodyOf(t, call)
		if body.Query != ReviewersQuery {
			mutations = append(mutations, body)
		}
	}
	return result, err, mutations
}

func TestAddsNewReviewersOnceEachAndAsksCurrentReviewersAgain(t *testing.T) {
	result, err, mutations := requestReviews(t, []forge.ReviewerSelector{
		{Kind: forge.ReviewerUser, Login: "Lin"}, {Kind: forge.ReviewerBot, Login: "ci-bot"},
		{Kind: forge.ReviewerUser, Login: "lin"}, {Kind: forge.ReviewerUser, Login: "ZHOU"},
	}, reviewersAnswer([]any{map[string]any{"id": "gid://gitlab/User/5", "username": "zhou"}}, true),
		func(field string) GlabOutput {
			return jsonOutput(map[string]any{"data": map[string]any{field: map[string]any{"errors": []any{}}}})
		})
	if err != nil || result != nil {
		t.Fatalf("result = %v, %v", result, err)
	}
	want := []sentBody{
		{Query: SetReviewersMutation, Variables: map[string]any{"path": "group/sub/app", "iid": "6", "usernames": []any{"Lin", "ci-bot"}}},
		{Query: RereviewMutation, Variables: map[string]any{"path": "group/sub/app", "iid": "6", "user": "gid://gitlab/User/5"}},
	}
	if !reflect.DeepEqual(mutations, want) {
		t.Errorf("mutations = %+v\nwant %+v", mutations, want)
	}
}

func TestRefusesImpossibleReviewRequests(t *testing.T) {
	one := reviewersAnswer([]any{map[string]any{"id": "u1", "username": "zhou"}}, false)
	result, _, mutations := requestReviews(t, []forge.ReviewerSelector{{Kind: forge.ReviewerUser, Login: "lin"}}, one, nil)
	if result == nil || result.Message != "This GitLab merge request takes one reviewer; change its reviewer on GitLab" || len(mutations) != 0 {
		t.Errorf("second reviewer = %v, %d mutations", result, len(mutations))
	}
	result, _, _ = requestReviews(t, []forge.ReviewerSelector{{Kind: forge.ReviewerUser, Login: "zhou"}}, one, nil)
	if result != nil {
		t.Errorf("existing reviewer = %v", result)
	}
	result, _, mutations = requestReviews(t, []forge.ReviewerSelector{{Kind: forge.ReviewerTeam, Login: "group/team"}},
		reviewersAnswer([]any{}, true), nil)
	if result == nil || result.Message != "GitLab has no team reviewers" || len(mutations) != 0 {
		t.Errorf("team reviewer = %v", result)
	}
	result, _, _ = requestReviews(t, []forge.ReviewerSelector{}, reviewersAnswer([]any{}, true), nil)
	if result == nil || result.Message != "No reviewer was named" {
		t.Errorf("empty request = %v", result)
	}
}

func TestReportsAFailedReviewerReadAndARefusedRequest(t *testing.T) {
	reviewer := []forge.ReviewerSelector{{Kind: forge.ReviewerUser, Login: "lin"}}
	result, _, _ := requestReviews(t, reviewer, failed("", 1, "glab: (HTTP 401)"), nil)
	if result == nil || result.Code != forge.ActionUnauthenticated {
		t.Errorf("credentials = %v", result)
	}
	result, _, _ = requestReviews(t, reviewer, failed("", 1, "glab: (HTTP 404)"), nil)
	if result == nil || result.Code != forge.ActionFailed {
		t.Errorf("refused read = %v", result)
	}
	result, _, _ = requestReviews(t, reviewer, jsonOutput(map[string]any{"data": map[string]any{"project": nil}}), nil)
	if result == nil || result.Message != "unexpected GitLab response to the reviewer read" {
		t.Errorf("unexpected read = %v", result)
	}
	refusing := func(field string) GlabOutput {
		return jsonOutput(map[string]any{"data": map[string]any{field: map[string]any{"errors": []any{"nope"}}}})
	}
	result, _, _ = requestReviews(t, reviewer, reviewersAnswer([]any{}, true), refusing)
	if result == nil || result.Message != "nope" {
		t.Errorf("refused set = %v", result)
	}
	result, _, _ = requestReviews(t, []forge.ReviewerSelector{{Kind: forge.ReviewerUser, Login: "zhou"}},
		reviewersAnswer([]any{map[string]any{"id": "u1", "username": "zhou"}}, true), refusing)
	if result == nil || result.Message != "nope" {
		t.Errorf("refused rereview = %v", result)
	}
}

func TestListsReviewerCandidatesWithoutTheAuthor(t *testing.T) {
	users := []any{
		map[string]any{"username": "octo", "name": "Octo", "avatarUrl": nil},
		map[string]any{"username": "lin", "name": "Lin", "avatarUrl": "/uploads/-/system/user/avatar/1/a.png"},
	}
	for index := 0; index < 25; index++ {
		users = append(users, map[string]any{"username": "u" + jsInt(index), "name": "U " + jsInt(index), "avatarUrl": "https://avatar/u"})
	}
	answer := jsonOutput(map[string]any{"data": map[string]any{"project": map[string]any{
		"autocompleteUsers": users, "mergeRequest": map[string]any{"author": map[string]any{"username": "OCTO"}},
	}}})
	glab := staticGlab(answer)
	candidates, failure, err := GitLabReviewerCandidates(overviewContext, NewGitLabApi(glab.run), merge(6), " li ")
	if err != nil || failure != nil {
		t.Fatalf("GitLabReviewerCandidates = %v, %v", failure, err)
	}
	sentBody := sentBodyOf(t, glab.recorded()[0])
	if sentBody.Query != CandidatesQuery || !reflect.DeepEqual(sentBody.Variables,
		map[string]any{"path": "group/sub/app", "iid": "6", "search": "li"}) {
		t.Errorf("sent = %+v", sentBody)
	}
	avatar := "https://" + host + "/uploads/-/system/user/avatar/1/a.png"
	want := []forge.ForgeReviewerCandidate{{Login: "lin", Name: ptr("Lin"), AvatarURL: &avatar}}
	if len(candidates) != 20 || !reflect.DeepEqual(candidates[0], want[0]) || candidates[1].Login != "u0" {
		t.Errorf("candidates = %+v", candidates[:2])
	}
}

func TestListsNoOneForAProjectWithoutMatches(t *testing.T) {
	cases := []struct {
		label  string
		answer GlabOutput
		check  func(t *testing.T, candidates []forge.ForgeReviewerCandidate, failure *forge.ForgeFailure, err error)
	}{
		{"no matches", jsonOutput(map[string]any{"data": map[string]any{"project": map[string]any{
			"autocompleteUsers": nil, "mergeRequest": nil}}}),
			func(t *testing.T, candidates []forge.ForgeReviewerCandidate, failure *forge.ForgeFailure, err error) {
				if err != nil || failure != nil || len(candidates) != 0 {
					t.Errorf("candidates = %+v, %v, %v", candidates, failure, err)
				}
			}},
		{"no author", jsonOutput(map[string]any{"data": map[string]any{"project": map[string]any{
			"autocompleteUsers": []any{map[string]any{"username": "a", "name": "A", "avatarUrl": nil}},
			"mergeRequest":      map[string]any{"author": nil}}}}),
			func(t *testing.T, candidates []forge.ForgeReviewerCandidate, failure *forge.ForgeFailure, err error) {
				if err != nil || failure != nil || len(candidates) != 1 || candidates[0].Login != "a" || candidates[0].AvatarURL != nil {
					t.Errorf("candidates = %+v, %v, %v", candidates, failure, err)
				}
			}},
		{"a hidden project", jsonOutput(map[string]any{"data": map[string]any{"project": nil}}),
			func(t *testing.T, candidates []forge.ForgeReviewerCandidate, failure *forge.ForgeFailure, err error) {
				if failure == nil || failure.Code != forge.FailureNotFound || failure.Message != "project group/sub/app is not visible" {
					t.Errorf("failure = %v, %v", failure, err)
				}
			}},
		{"an unexpected project", jsonOutput(map[string]any{"data": map[string]any{"project": "nope"}}),
			func(t *testing.T, candidates []forge.ForgeReviewerCandidate, failure *forge.ForgeFailure, err error) {
				if failure == nil || failure.Code != forge.FailureUnavailable {
					t.Errorf("failure = %v, %v", failure, err)
				}
			}},
		{"a refused read", failed("", 1, "glab: (HTTP 404)"),
			func(t *testing.T, candidates []forge.ForgeReviewerCandidate, failure *forge.ForgeFailure, err error) {
				if failure == nil || failure.Code != forge.FailureNotFound {
					t.Errorf("failure = %v, %v", failure, err)
				}
			}},
	}
	for _, entry := range cases {
		glab := staticGlab(entry.answer)
		candidates, failure, err := GitLabReviewerCandidates(overviewContext, NewGitLabApi(glab.run), merge(6), "li")
		entry.check(t, candidates, failure, err)
	}
}

// updateBranch runs one branch update and reports the calls it made.
func updateBranch(t *testing.T, answers map[string]GlabOutput, method forge.BranchUpdateMethod, head string) (*forge.ForgeActionFailure, error, [][]string) {
	t.Helper()
	glab := newFakeGlab(func(path string, _ glabCall) (GlabOutput, error) {
		if answer, present := answers[path]; present {
			return answer, nil
		}
		return jsonOutput(map[string]any{}), nil
	})
	result, err := UpdateGitLabBranch(overviewContext, NewGitLabApi(glab.run), merge(6), forge.BranchUpdateRequest{Method: method, HeadSha: head})
	calls := [][]string{}
	for _, call := range glab.recorded() {
		calls = append(calls, call.Args[3:])
	}
	return result, err, calls
}

func TestReadsTheHeadAndRebasesWhileItIsTheConfirmedCommit(t *testing.T) {
	readPath := mrPath(6) + "?include_rebase_in_progress=true"
	result, err, calls := updateBranch(t, map[string]GlabOutput{
		readPath:              jsonOutput(map[string]any{"sha": myUpper(headSha), "rebase_in_progress": false}),
		mrPath(6) + "/rebase": jsonOutput(map[string]any{"rebase_in_progress": true}),
	}, forge.BranchUpdateRebase, headSha)
	if err != nil || result != nil {
		t.Fatalf("UpdateGitLabBranch = %v, %v", result, err)
	}
	want := [][]string{{readPath}, {"-X", "PUT", mrPath(6) + "/rebase"}}
	if !reflect.DeepEqual(calls, want) {
		t.Errorf("calls = %v; want %v", calls, want)
	}
}

// myUpper uppercases a string.
func myUpper(text string) string {
	upper := []byte(text)
	for index := range upper {
		if upper[index] >= 'a' && upper[index] <= 'z' {
			upper[index] -= 'a' - 'A'
		}
	}
	return string(upper)
}

func TestRefusesImpossibleBranchUpdates(t *testing.T) {
	readPath := mrPath(6) + "?include_rebase_in_progress=true"
	result, _, calls := updateBranch(t, map[string]GlabOutput{}, forge.BranchUpdateMerge, headSha)
	if result == nil || result.Message != "GitLab updates a merge request branch only by rebasing it" || len(calls) != 0 {
		t.Errorf("merge = %v, %v", result, calls)
	}
	result, _, _ = updateBranch(t, map[string]GlabOutput{readPath: jsonOutput(map[string]any{"sha": repeated("9")})},
		forge.BranchUpdateRebase, headSha)
	if result == nil || result.Code != forge.ActionStale ||
		result.Message != "the merge request head moved from "+headSha+" to "+repeated("9") {
		t.Errorf("moved head = %v", result)
	}
	result, _, _ = updateBranch(t, map[string]GlabOutput{readPath: jsonOutput(map[string]any{"sha": headSha, "rebase_in_progress": true})},
		forge.BranchUpdateRebase, headSha)
	if result == nil || result.Message != "GitLab is already rebasing the merge request" {
		t.Errorf("rebase in progress = %v", result)
	}
	result, _, _ = updateBranch(t, map[string]GlabOutput{readPath: jsonOutput(map[string]any{"id": 1})}, forge.BranchUpdateRebase, headSha)
	if result == nil || result.Message != "unexpected GitLab response to the merge request read" {
		t.Errorf("unexpected read = %v", result)
	}
	result, _, _ = updateBranch(t, map[string]GlabOutput{readPath: failed("", 1, "glab: (HTTP 401)")}, forge.BranchUpdateRebase, headSha)
	if result == nil || result.Code != forge.ActionUnauthenticated {
		t.Errorf("credentials = %v", result)
	}
	result, _, _ = updateBranch(t, map[string]GlabOutput{readPath: failed("", 1, "glab: (HTTP 404)")}, forge.BranchUpdateRebase, headSha)
	if result == nil || result.Code != forge.ActionFailed {
		t.Errorf("refused read = %v", result)
	}
	result, _, _ = updateBranch(t, map[string]GlabOutput{readPath: jsonOutput(map[string]any{"sha": headSha}),
		mrPath(6) + "/rebase": refusedRun(403, "")}, forge.BranchUpdateRebase, headSha)
	if result == nil || result.Code != forge.ActionFailed || result.Message != "no (HTTP 403)" {
		t.Errorf("refused rebase = %v", result)
	}
}

// setAutoMerge runs one automatic merge request.
func setAutoMerge(t *testing.T, request forge.AutoMergeRequest, answer GlabOutput) (*forge.ForgeActionFailure, error, []glabCall) {
	t.Helper()
	glab := staticGlab(answer)
	result, err := SetGitLabAutoMerge(overviewContext, NewGitLabApi(glab.run), merge(6), request)
	return result, err, glab.recorded()
}

func TestTurnsTheAutomaticMergeOnAtTheConfirmedHead(t *testing.T) {
	cases := []struct {
		method forge.MergeMethod
		squash bool
	}{
		{forge.MergeMethodSquash, true}, {forge.MergeMethodMerge, false}, {forge.MergeMethodRebase, false},
	}
	for _, entry := range cases {
		result, err, calls := setAutoMerge(t, forge.AutoMergeRequest{Enabled: true, Method: entry.method, HeadSha: headSha},
			jsonOutput(map[string]any{"data": map[string]any{"mergeRequestAccept": map[string]any{"errors": []any{}}}}))
		if err != nil || result != nil {
			t.Fatalf("SetGitLabAutoMerge = %v, %v", result, err)
		}
		if len(calls) != 1 || !reflect.DeepEqual(calls[0].Args[3:], []string{"graphql", "--input", "-", "-H", "Content-Type: application/json"}) {
			t.Errorf("calls = %+v", calls)
		}
		sentBody := sentBodyOf(t, calls[0])
		if sentBody.Query != AutoMergeMutation || !reflect.DeepEqual(sentBody.Variables,
			map[string]any{"path": "group/sub/app", "iid": "6", "sha": headSha, "squash": entry.squash}) {
			t.Errorf("sent = %+v", sentBody)
		}
	}
	if !contains(AutoMergeMutation, "strategy: MERGE_WHEN_CHECKS_PASS") {
		t.Error("the mutation does not wait for the merge checks")
	}
}

func TestReportsAutomaticMergeFailures(t *testing.T) {
	refusing := func(error string) GlabOutput {
		return jsonOutput(map[string]any{"data": map[string]any{"mergeRequestAccept": map[string]any{"errors": []any{error}}}})
	}
	moved := "The merge-head is not at the anticipated SHA"
	scheduled := "The merge request is already scheduled to be merged"
	forbidden := failed(`{"errors":[{"message":"no permission"}],"data":{"mergeRequestAccept":null}}`, 1, "")
	cases := []struct {
		label  string
		answer GlabOutput
		want   forge.ForgeActionFailure
	}{
		{"a moved head", refusing(moved), forge.ForgeActionFailure{Code: forge.ActionStale, Message: moved}},
		{"an automatic merge that is on", refusing(scheduled), forge.ForgeActionFailure{Code: forge.ActionFailed, Message: scheduled}},
		{"a merge request the user may not merge", forbidden, forge.ForgeActionFailure{Code: forge.ActionFailed, Message: "no permission"}},
		{"rejected credentials", refusedRun(401, "401 Unauthorized"), forge.ForgeActionFailure{Code: forge.ActionUnauthenticated,
			Message: "401 Unauthorized (HTTP 401)"}},
		{"a server error", refusedRun(502, "502 Bad Gateway"), forge.ForgeActionFailure{Code: forge.ActionUnknown,
			Message: "502 Bad Gateway (HTTP 502)"}},
		{"an answer without the mutation", jsonOutput(map[string]any{"data": map[string]any{}}),
			forge.ForgeActionFailure{Code: forge.ActionUnknown, Message: "unexpected GitLab response to mergeRequestAccept"}},
	}
	for _, entry := range cases {
		result, err, calls := setAutoMerge(t, forge.AutoMergeRequest{Enabled: true, Method: forge.MergeMethodMerge, HeadSha: headSha}, entry.answer)
		if err != nil || result == nil || *result != entry.want {
			t.Errorf("%s: result = %v, %v; want %+v", entry.label, result, err, entry.want)
		}
		if len(calls) != 1 {
			t.Errorf("%s: calls = %d", entry.label, len(calls))
		}
	}
}

func TestTurnsTheAutomaticMergeOffThroughOneRequest(t *testing.T) {
	result, err, calls := setAutoMerge(t, forge.AutoMergeRequest{Enabled: false},
		jsonOutput(map[string]any{"iid": 6, "merge_when_pipeline_succeeds": false}))
	if err != nil || result != nil {
		t.Fatalf("SetGitLabAutoMerge = %v, %v", result, err)
	}
	if len(calls) != 1 || !reflect.DeepEqual(calls[0].Args, []string{"api", "--hostname", host, "-X", "POST", mrPath(6) + "/cancel_auto_merge"}) {
		t.Errorf("calls = %+v", calls)
	}
	if calls[0].Input != nil {
		t.Errorf("input = %v", *calls[0].Input)
	}
}

func TestReportsAutomaticMergeCancellationFailures(t *testing.T) {
	cases := []struct {
		label  string
		answer GlabOutput
		want   forge.ForgeActionFailure
	}{
		{"an automatic merge that is off", refusedRun(409, "409 Conflict"), forge.ForgeActionFailure{Code: forge.ActionFailed,
			Message: "409 Conflict (HTTP 409)"}},
		{"a user who may not cancel it", refusedRun(403, "403 Forbidden"), forge.ForgeActionFailure{Code: forge.ActionFailed,
			Message: "403 Forbidden (HTTP 403)"}},
		{"a GitLab without the request", refusedRun(404, "404 Not Found"), forge.ForgeActionFailure{Code: forge.ActionFailed,
			Message: "404 Not Found (HTTP 404)"}},
		{"rejected credentials", refusedRun(401, "401 Unauthorized"), forge.ForgeActionFailure{Code: forge.ActionUnauthenticated,
			Message: "401 Unauthorized (HTTP 401)"}},
		{"a server error", refusedRun(502, "502 Bad Gateway"), forge.ForgeActionFailure{Code: forge.ActionUnknown,
			Message: "502 Bad Gateway (HTTP 502)"}},
	}
	for _, entry := range cases {
		result, err, calls := setAutoMerge(t, forge.AutoMergeRequest{Enabled: false}, entry.answer)
		if err != nil || result == nil || *result != entry.want {
			t.Errorf("%s: result = %v, %v; want %+v", entry.label, result, err, entry.want)
		}
		if len(calls) != 1 {
			t.Errorf("%s: calls = %d", entry.label, len(calls))
		}
	}
}
