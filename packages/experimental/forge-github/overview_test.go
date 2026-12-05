// Port of DSH packages/experimental/forge-github/tests/overview.spec.ts.

package forgegithub

import (
	"context"
	"reflect"
	"regexp"
	"strings"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

const overviewHead = "ffffffffffffffffffffffffffffffffffffffff"

// nodeAnswer is the pull request node read.
func nodeAnswer(head string) map[string]any {
	return map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
		"id": "PR_7", "headRefOid": head}}}}
}

// overviewDouble answers GraphQL reads from reads and records mutation stdin.
type overviewDouble struct {
	reads  func(query string) (any, *forge.ForgeFailure)
	writes func(body map[string]any) GhOutput
	calls  []ghCall
	inputs []map[string]any
}

func (d *overviewDouble) run(_ context.Context, args []string, input *string) (GhOutput, error) {
	d.calls = append(d.calls, ghCall{args: append([]string{}, args...), input: input})
	if argsHas(args, "--input") {
		parsed, _ := parseJSON(*input)
		body, _ := asObject(parsed)
		d.inputs = append(d.inputs, body)
		return d.writes(body), nil
	}
	query := ""
	for _, arg := range args {
		if strings.HasPrefix(arg, "query=") {
			query = strings.TrimPrefix(arg, "query=")
		}
	}
	body, failure := d.reads(query)
	if failure != nil {
		return GhOutput{ExitCode: 1, Stderr: failure.Message}, nil
	}
	return outputOf(body), nil
}

// overviewProvider wires an overviewDouble into a provider.
func overviewProvider(double *overviewDouble) *GitHubProvider {
	return NewGitHubProvider(double.run, []string{"github.com", "ghe.corp.example"}, defaultLimits())
}

// payloadOf builds a mutation answer with one payload field.
func payloadOf(field string, value any) GhOutput {
	return outputOf(map[string]any{"data": map[string]any{field: value}})
}

// mutationPayloadOf answers the mutation in body with an empty payload of its
// field.
func mutationPayloadOf(body map[string]any) GhOutput {
	query, _ := asString(body["query"])
	match := regexp.MustCompile(`\{\s*(\w+)\(input:`).FindStringSubmatch(query)
	if match == nil {
		return GhOutput{}
	}
	return payloadOf(match[1], map[string]any{})
}

func TestRequestReviewsAsksUsersTeamsThenBots(t *testing.T) {
	double := &overviewDouble{
		reads: func(query string) (any, *forge.ForgeFailure) {
			if strings.HasPrefix(query, "query($u0") {
				return map[string]any{"data": map[string]any{"u0": map[string]any{"id": "U_mona"},
					"u1": map[string]any{"id": "U_lin"}, "t0": map[string]any{"team": map[string]any{"id": "T_forge"}}}}, nil
			}
			return nodeAnswer(overviewHead), nil
		},
		writes: mutationPayloadOf,
	}
	provider := overviewProvider(double)
	reviewers := []forge.ReviewerSelector{
		{Kind: forge.ReviewerUser, Login: "mona"}, {Kind: forge.ReviewerBot, Login: "copilot"},
		{Kind: forge.ReviewerBot, Login: "helper[bot]"}, {Kind: forge.ReviewerTeam, Login: "octo/forge"},
		{Kind: forge.ReviewerUser, Login: "lin"},
	}
	failure, err := provider.RequestReviews(context.Background(), pull(7), forge.ForgeReviewersRequest{Reviewers: reviewers})
	if failure != nil || err != nil {
		t.Fatalf("failure = %+v err = %v", failure, err)
	}
	lookup := double.calls[1]
	wantQuery := "query($u0: String!, $u1: String!, $o0: String!, $t0: String!) { u0: user(login: $u0) { id } u1: user(login: $u1) { id } " +
		"t0: organization(login: $o0) { team(slug: $t0) { id } } }"
	if !reflect.DeepEqual(lookup.args[4:], []string{"-f", "query=" + wantQuery, "-f", "u0=mona", "-f", "u1=lin",
		"-f", "o0=octo", "-f", "t0=forge"}) {
		t.Fatalf("lookup = %v", lookup.args[4:])
	}
	if len(double.inputs) != 2 {
		t.Fatalf("inputs = %v", double.inputs)
	}
	firstVariables, _ := asObject(double.inputs[0]["variables"])
	firstInput, _ := asObject(firstVariables["input"])
	if firstInput["pullRequestId"] != "PR_7" || firstInput["union"] != true ||
		!reflect.DeepEqual(firstInput["userIds"], []any{"U_mona", "U_lin"}) ||
		!reflect.DeepEqual(firstInput["teamIds"], []any{"T_forge"}) {
		t.Fatalf("first input = %v", firstInput)
	}
	secondVariables, _ := asObject(double.inputs[1]["variables"])
	second, _ := asObject(secondVariables["input"])
	if second["pullRequestId"] != "PR_7" || !reflect.DeepEqual(second["botLogins"], []any{"copilot[bot]", "helper[bot]"}) {
		t.Fatalf("second input = %v", second)
	}
	if double.inputs[1]["query"] != requestBotReviewsMutation {
		t.Fatalf("second query = %v", double.inputs[1]["query"])
	}
}

func TestRequestReviewsNamesKindsAndStopsAtRefusal(t *testing.T) {
	double := &overviewDouble{
		reads: func(string) (any, *forge.ForgeFailure) { return nodeAnswer(rep("e", 40)), nil },
		writes: func(map[string]any) GhOutput {
			return outputOf(map[string]any{"data": map[string]any{"requestReviews": nil},
				"errors": []any{map[string]any{"type": "FORBIDDEN", "message": "Could not resolve user"}}})
		},
	}
	provider := overviewProvider(double)
	double.reads = func(query string) (any, *forge.ForgeFailure) {
		if strings.HasPrefix(query, "query($u0") {
			return map[string]any{"data": map[string]any{"u0": map[string]any{"id": "U_mona"}}}, nil
		}
		return nodeAnswer(rep("e", 40)), nil
	}
	failure, _ := provider.RequestReviews(context.Background(), pull(7), forge.ForgeReviewersRequest{Reviewers: []forge.ReviewerSelector{
		{Kind: forge.ReviewerUser, Login: "mona"}, {Kind: forge.ReviewerBot, Login: "copilot"}}})
	if failure == nil || failure.Code != forge.ActionFailed || failure.Message != "Could not resolve user" {
		t.Fatalf("failure = %+v", failure)
	}
	if len(double.inputs) != 1 {
		t.Fatalf("inputs = %v", double.inputs)
	}
	variables, _ := asObject(double.inputs[0]["variables"])
	input, _ := asObject(variables["input"])
	if !reflect.DeepEqual(input["userIds"], []any{"U_mona"}) {
		t.Fatalf("input = %v", input)
	}
	// Bots only: no lookup read.
	bots := &overviewDouble{reads: func(string) (any, *forge.ForgeFailure) { return nodeAnswer(overviewHead), nil },
		writes: mutationPayloadOf}
	if failure, _ := overviewProvider(bots).RequestReviews(context.Background(), pull(7),
		forge.ForgeReviewersRequest{Reviewers: []forge.ReviewerSelector{{Kind: forge.ReviewerBot, Login: "copilot"}}}); failure != nil {
		t.Fatalf("bots = %+v", failure)
	}
	if len(bots.calls) != 2 || len(bots.inputs) != 1 {
		t.Fatalf("bot calls = %v", bots.calls)
	}
}

func TestRequestReviewsRefusesInvalidInputs(t *testing.T) {
	cases := []struct {
		reviewers []forge.ReviewerSelector
		ids       any
		message   string
	}{
		{[]forge.ReviewerSelector{{Kind: forge.ReviewerUser, Login: "ghost"}}, map[string]any{"data": map[string]any{"u0": nil}},
			"GitHub has no user ghost"},
		{[]forge.ReviewerSelector{{Kind: forge.ReviewerTeam, Login: "octo/secret"}},
			map[string]any{"data": map[string]any{"t0": map[string]any{"team": nil}}},
			"GitHub shows the signed-in user no team octo/secret"},
		{[]forge.ReviewerSelector{{Kind: forge.ReviewerUser, Login: "mona"}}, map[string]any{"errors": []any{}},
			"unexpected GitHub response to the reviewer lookup"},
	}
	for _, entry := range cases {
		double := &overviewDouble{}
		double.reads = func(query string) (any, *forge.ForgeFailure) {
			if strings.HasPrefix(query, "query($") && strings.Contains(query, "user(login") {
				return entry.ids, nil
			}
			return nodeAnswer(overviewHead), nil
		}
		double.writes = mutationPayloadOf
		failure, _ := overviewProvider(double).RequestReviews(context.Background(), pull(7),
			forge.ForgeReviewersRequest{Reviewers: entry.reviewers})
		if failure == nil || failure.Message != entry.message || len(double.inputs) != 0 {
			t.Fatalf("%s: %+v inputs %v", entry.message, failure, double.inputs)
		}
	}
	for _, login := range []string{"octo", "octo/", "/forge", "octo/forge/extra"} {
		double := &overviewDouble{}
		failure, _ := overviewProvider(double).RequestReviews(context.Background(), pull(7),
			forge.ForgeReviewersRequest{Reviewers: []forge.ReviewerSelector{{Kind: forge.ReviewerTeam, Login: login}}})
		if failure == nil || failure.Message != "Team "+jsonQuote(login)+" is not named organization/slug" || len(double.calls) != 0 {
			t.Fatalf("%s: %+v", login, failure)
		}
	}
	double := &overviewDouble{}
	if failure, _ := overviewProvider(double).RequestReviews(context.Background(), pull(7),
		forge.ForgeReviewersRequest{}); failure == nil || failure.Message != "No reviewer was named" || len(double.calls) != 0 {
		t.Fatalf("empty = %+v", failure)
	}
	down := &overviewDouble{reads: func(string) (any, *forge.ForgeFailure) {
		return nil, &forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "down"}
	}}
	failure, _ := overviewProvider(down).RequestReviews(context.Background(), pull(7),
		forge.ForgeReviewersRequest{Reviewers: []forge.ReviewerSelector{{Kind: forge.ReviewerUser, Login: "mona"}}})
	if failure == nil || failure.Message != "down" || len(down.inputs) != 0 {
		t.Fatalf("down = %+v", failure)
	}
}

func TestUpdateBranchSendsUpdateMethod(t *testing.T) {
	for _, entry := range []struct{ method, updateMethod string }{
		{string(forge.BranchUpdateMerge), "MERGE"}, {string(forge.BranchUpdateRebase), "REBASE"},
	} {
		double := &overviewDouble{reads: func(string) (any, *forge.ForgeFailure) { return nodeAnswer(overviewHead), nil },
			writes: mutationPayloadOf}
		failure, _ := overviewProvider(double).UpdateBranch(context.Background(), pull(7),
			forge.BranchUpdateRequest{Method: forge.BranchUpdateMethod(entry.method), HeadSha: overviewHead})
		if failure != nil || len(double.inputs) != 1 {
			t.Fatalf("%s: %+v", entry.method, failure)
		}
		variables, _ := asObject(double.inputs[0]["variables"])
		input, _ := asObject(variables["input"])
		if input["pullRequestId"] != "PR_7" || input["expectedHeadOid"] != overviewHead || input["updateMethod"] != entry.updateMethod {
			t.Fatalf("%s: input = %v", entry.method, input)
		}
	}
	double := &overviewDouble{reads: func(string) (any, *forge.ForgeFailure) { return nodeAnswer(rep("e", 40)), nil }}
	failure, _ := overviewProvider(double).UpdateBranch(context.Background(), pull(7),
		forge.BranchUpdateRequest{Method: forge.BranchUpdateMerge, HeadSha: overviewHead})
	if failure == nil || failure.Code != forge.ActionStale || len(double.inputs) != 0 {
		t.Fatalf("stale = %+v", failure)
	}
	if _, err := overviewProvider(&overviewDouble{}).UpdateBranch(context.Background(), pull(7),
		forge.BranchUpdateRequest{Method: forge.BranchUpdateMerge, HeadSha: "main"}); err == nil ||
		err.Error() != `forge-github: invalid head commit "main"` {
		t.Fatalf("error = %v", err)
	}
}

func TestSetAutoMerge(t *testing.T) {
	head := overviewHead
	for _, method := range []forge.MergeMethod{forge.MergeMethodSquash, forge.MergeMethodMerge, forge.MergeMethodRebase} {
		double := &overviewDouble{reads: func(string) (any, *forge.ForgeFailure) { return nodeAnswer(head), nil },
			writes: mutationPayloadOf}
		failure, _ := overviewProvider(double).SetAutoMerge(context.Background(), pull(7),
			forge.AutoMergeRequest{Enabled: true, Method: method, HeadSha: head})
		if failure != nil || len(double.inputs) != 1 {
			t.Fatalf("%s: %+v", method, failure)
		}
		variables, _ := asObject(double.inputs[0]["variables"])
		input, _ := asObject(variables["input"])
		if input["mergeMethod"] != mergeMethodNames[method] || input["expectedHeadOid"] != head {
			t.Fatalf("%s: input = %v", method, input)
		}
		if double.inputs[0]["query"] != enableAutoMergeMutation {
			t.Fatalf("query = %v", double.inputs[0]["query"])
		}
	}
	double := &overviewDouble{reads: func(string) (any, *forge.ForgeFailure) { return nodeAnswer(rep("e", 40)), nil },
		writes: mutationPayloadOf}
	if failure, _ := overviewProvider(double).SetAutoMerge(context.Background(), pull(7), forge.AutoMergeRequest{}); failure != nil {
		t.Fatalf("off = %+v", failure)
	}
	variables, _ := asObject(double.inputs[0]["variables"])
	input, _ := asObject(variables["input"])
	if input["pullRequestId"] != "PR_7" || double.inputs[0]["query"] != disableAutoMergeMutation {
		t.Fatalf("off input = %v", input)
	}
}

func TestSetAutoMergeRefusals(t *testing.T) {
	head := overviewHead
	moved := rep("e", 40)
	on := forge.AutoMergeRequest{Enabled: true, Method: forge.MergeMethodSquash, HeadSha: head}
	refusal := forge.ForgeActionFailure{Code: forge.ActionFailed, Message: "Pull request Pull request is in clean status"}
	refused := outputOf(map[string]any{"data": map[string]any{"enablePullRequestAutoMerge": nil},
		"errors": []any{map[string]any{"type": "UNPROCESSABLE", "message": refusal.Message}}})
	cases := []struct {
		label   string
		second  map[string]any
		answer  GhOutput
		failure forge.ForgeActionFailure
	}{
		{"stays", nodeAnswer(head), refused, refusal},
		{"moved", nodeAnswer(moved), refused, forge.ForgeActionFailure{Code: forge.ActionStale,
			Message: "the pull request head moved from " + head + " to " + moved}},
		{"unknown", nil, outputOf(map[string]any{"data": nil,
			"errors": []any{map[string]any{"message": "Something went wrong"}}}),
			forge.ForgeActionFailure{Code: forge.ActionUnknown, Message: "Something went wrong"}},
	}
	for _, entry := range cases {
		reads := 0
		double := &overviewDouble{reads: func(string) (any, *forge.ForgeFailure) {
			reads++
			if reads > 1 && entry.second != nil {
				return entry.second, nil
			}
			return nodeAnswer(head), nil
		}, writes: func(map[string]any) GhOutput { return entry.answer }}
		failure, err := overviewProvider(double).SetAutoMerge(context.Background(), pull(7), on)
		if err != nil || failure == nil || !reflect.DeepEqual(*failure, entry.failure) {
			t.Fatalf("%s: %+v %v", entry.label, failure, err)
		}
		if len(double.inputs) != 1 {
			t.Fatalf("%s: inputs = %v", entry.label, double.inputs)
		}
	}
}

func TestReviewerCandidatesListsSuggestionsAndAccounts(t *testing.T) {
	account := func(login string, name any) map[string]any {
		return map[string]any{"login": login, "name": name, "avatarUrl": nil}
	}
	listing := func(suggested, users []any, author any) map[string]any {
		reviewers := []any{}
		for _, reviewer := range suggested {
			reviewers = append(reviewers, map[string]any{"reviewer": reviewer})
		}
		return map[string]any{"data": map[string]any{"repository": map[string]any{
			"assignableUsers": map[string]any{"nodes": users},
			"pullRequest":     map[string]any{"author": author, "suggestedReviewers": reviewers}}}}
	}
	double := &overviewDouble{reads: func(string) (any, *forge.ForgeFailure) {
		return listing([]any{account("lin", "Lin"), account("octo", nil)},
			[]any{account("LIN", nil), account("mona", "Mona"), account("octo", nil)}, map[string]any{"login": "Octo"}), nil
	}}
	result := overviewProvider(double).ReviewerCandidates(context.Background(), pull(7), " ")
	if result.Failure != nil {
		t.Fatalf("result = %+v", result)
	}
	want := []forge.ForgeReviewerCandidate{{Login: "lin", Name: strPtr("Lin"), Suggested: true},
		{Login: "mona", Name: strPtr("Mona")}}
	if !reflect.DeepEqual(result.Value, want) {
		t.Fatalf("candidates = %+v", result.Value)
	}
	if !reflect.DeepEqual(double.calls[0].args, []string{"api", "graphql", "--hostname", "github.com",
		"-f", "query=" + candidatesQuery, "-f", "owner=octo", "-f", "name=demo", "-F", "number=7", "-f", "search="}) {
		t.Fatalf("call = %v", double.calls[0].args)
	}
	users := []any{}
	for index := 0; index < 25; index++ {
		users = append(users, account("user"+itoa(index), nil))
	}
	double = &overviewDouble{reads: func(string) (any, *forge.ForgeFailure) { return listing([]any{account("lin", nil)}, users, nil), nil }}
	result = overviewProvider(double).ReviewerCandidates(context.Background(), pull(7), "user")
	if result.Failure != nil || len(result.Value) != 20 || result.Value[0].Login != "user0" {
		t.Fatalf("bounded = %+v", result.Value)
	}
	double = &overviewDouble{reads: func(string) (any, *forge.ForgeFailure) {
		return map[string]any{"data": map[string]any{"repository": map[string]any{
			"assignableUsers": map[string]any{"nodes": []any{account("mona", nil)}}, "pullRequest": nil}}}, nil
	}}
	result = overviewProvider(double).ReviewerCandidates(context.Background(), pull(7), "")
	if result.Failure != nil || len(result.Value) != 1 || result.Value[0].Suggested {
		t.Fatalf("gone = %+v", result.Value)
	}
}

func TestReviewerCandidatesReportsFailures(t *testing.T) {
	cases := []struct {
		body    any
		failure forge.ForgeFailure
	}{
		{map[string]any{"data": map[string]any{}},
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitHub response to the reviewer listing"}},
		{map[string]any{"data": map[string]any{"repository": nil}},
			forge.ForgeFailure{Code: forge.FailureNotFound, Message: "repository octo/demo is not visible"}},
	}
	for _, entry := range cases {
		double := &overviewDouble{reads: func(string) (any, *forge.ForgeFailure) { return entry.body, nil }}
		result := overviewProvider(double).ReviewerCandidates(context.Background(), pull(7), "")
		if result.Failure == nil || !reflect.DeepEqual(*result.Failure, entry.failure) {
			t.Fatalf("%+v: %+v", entry.failure, result)
		}
	}
	double := &overviewDouble{reads: func(string) (any, *forge.ForgeFailure) {
		return nil, &forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "down"}
	}}
	result := overviewProvider(double).ReviewerCandidates(context.Background(), pull(7), "")
	if result.Failure == nil || result.Failure.Message != "down" {
		t.Fatalf("down = %+v", result)
	}
}
