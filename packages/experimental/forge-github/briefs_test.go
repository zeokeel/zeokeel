// Port of DSH packages/experimental/forge-github/tests/briefs.spec.ts.

package forgegithub

import (
	"context"
	"reflect"
	"strings"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// briefOf is the brief of briefNodeFixture(number).
func briefOf(target forge.ChangeRequestRef, overrides forge.ChangeRequestBrief) forge.ChangeRequestBrief {
	brief := forge.ChangeRequestBrief{Ref: target, URL: "https://github.com/octo/demo/pull/" + itoa(target.Number),
		Title: "Change " + itoa(target.Number), State: forge.StateOpen, Mergeability: forge.Mergeable,
		ReviewDecision: forge.DecisionNone, ChecksRollup: forge.RollupSuccess}
	if overrides.URL != "" {
		brief.URL = overrides.URL
	}
	if overrides.Title != "" {
		brief.Title = overrides.Title
	}
	if overrides.State != "" {
		brief.State = overrides.State
	}
	brief.Draft = overrides.Draft
	if overrides.Mergeability != "" {
		brief.Mergeability = overrides.Mergeability
	}
	if overrides.ReviewDecision != "" {
		brief.ReviewDecision = overrides.ReviewDecision
	}
	if overrides.ChecksRollup != "" {
		brief.ChecksRollup = overrides.ChecksRollup
	}
	return brief
}

// queriedNumbers reads the pull request numbers of one brief query.
func queriedNumbers(args []string) []int {
	for _, arg := range args {
		if strings.HasPrefix(arg, "query=") {
			matches := pullRequestNumberPattern.FindAllStringSubmatch(arg, -1)
			numbers := []int{}
			for _, match := range matches {
				value, _ := strconvAtoi(match[1])
				numbers = append(numbers, value)
			}
			return numbers
		}
	}
	return nil
}

func TestBriefQueryReadsBriefFields(t *testing.T) {
	query, err := BriefQuery([]forge.ChangeRequestRef{pull(1), pull(2), pull(7, func() forge.ForgeRepository {
		other := demo
		other.Name = "other"
		return other
	}())})
	if err != nil {
		t.Fatal(err)
	}
	aliases := []string{}
	for _, target := range query.Targets {
		aliases = append(aliases, target.Alias)
	}
	if !reflect.DeepEqual(aliases, []string{"r0.p0", "r0.p1", "r1.p0"}) {
		t.Fatalf("targets = %v", aliases)
	}
	if !strings.Contains(query.Document, `r0: repository(owner: "octo", name: "demo") {  p0: pullRequest(number: 1) { ...ChangeRequestFields } p1: pullRequest(number: 2) { ...ChangeRequestFields } }`) {
		t.Fatal("document lacks the repository aliases")
	}
	if !strings.Contains(query.Document, "fragment ChangeRequestFields on PullRequest { url title state isDraft mergeable reviewDecision "+
		"commits(last: 1) { nodes { commit { statusCheckRollup { state } } } } }") {
		t.Fatal("document lacks the brief fields")
	}
	unsafe := demo
	unsafe.Owner = `oc"to`
	if _, err := BriefQuery([]forge.ChangeRequestRef{pull(1, unsafe)}); err == nil {
		t.Fatal("an unsafe owner must be refused")
	}
}

func TestMapBriefResponse(t *testing.T) {
	query, err := BriefQuery([]forge.ChangeRequestRef{pull(1), pull(2), pull(3), pull(4), pull(5)})
	if err != nil {
		t.Fatal(err)
	}
	merged := briefNodeFixture(2, map[string]any{"state": "MERGED", "mergeable": "UNKNOWN", "reviewDecision": "APPROVED"})
	merged["commits"] = map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{"statusCheckRollup": nil}}}}
	closed := briefNodeFixture(3, map[string]any{"state": "CLOSED", "isDraft": true, "mergeable": "CONFLICTING",
		"reviewDecision": "CHANGES_REQUESTED"})
	closed["commits"] = map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{
		"statusCheckRollup": map[string]any{"state": "FAILURE"}}}}}
	required := briefNodeFixture(4, map[string]any{"reviewDecision": "REVIEW_REQUIRED"})
	required["commits"] = map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{
		"statusCheckRollup": map[string]any{"state": "PENDING"}}}}}
	empty := briefNodeFixture(5, nil)
	empty["commits"] = map[string]any{"nodes": []any{}}
	body := parsed(map[string]any{"data": map[string]any{"r0": map[string]any{
		"p0": briefNodeFixture(1, nil), "p1": merged, "p2": closed, "p3": required, "p4": empty,
	}}})
	results := mapBriefResponse(body, query)
	want := []forge.ChangeRequestBrief{
		briefOf(pull(1), forge.ChangeRequestBrief{}),
		briefOf(pull(2), forge.ChangeRequestBrief{State: forge.StateMerged, Mergeability: forge.Unknown,
			ReviewDecision: forge.DecisionApproved, ChecksRollup: forge.RollupNone}),
		briefOf(pull(3), forge.ChangeRequestBrief{State: forge.StateClosed, Draft: true, Mergeability: forge.Conflicting,
			ReviewDecision: forge.DecisionChangesRequested, ChecksRollup: forge.RollupFailure}),
		briefOf(pull(4), forge.ChangeRequestBrief{ReviewDecision: forge.DecisionReviewRequired, ChecksRollup: forge.RollupPending}),
		briefOf(pull(5), forge.ChangeRequestBrief{ChecksRollup: forge.RollupNone}),
	}
	for index, ref := range []forge.ChangeRequestRef{pull(1), pull(2), pull(3), pull(4), pull(5)} {
		result := results[forge.ChangeRequestKeyOf(ref)]
		if result.Failure != nil || !reflect.DeepEqual(result.Value, want[index]) {
			t.Fatalf("pull %d = %+v", ref.Number, result)
		}
	}
}

func TestMapBriefResponseFailsNamedTargets(t *testing.T) {
	other := demo
	other.Name = "other"
	query, err := BriefQuery([]forge.ChangeRequestRef{pull(1), pull(2), pull(3), pull(4), pull(7, other)})
	if err != nil {
		t.Fatal(err)
	}
	body := parsed(map[string]any{
		"data": map[string]any{"r0": map[string]any{
			"p0": briefNodeFixture(1, nil), "p1": nil, "p2": nil, "p3": map[string]any{"title": 4}}, "r1": nil},
		"errors": []any{
			map[string]any{"type": "NOT_FOUND", "path": []any{"r0", "p1"},
				"message": "Could not resolve to a PullRequest with the number of 2."},
			map[string]any{"type": "RATE_LIMITED", "path": []any{"r1"}, "message": "API rate limit exceeded"},
		},
	})
	results := mapBriefResponse(body, query)
	if results[forge.ChangeRequestKeyOf(pull(1))].Failure != nil {
		t.Fatal("pull 1 must map")
	}
	expected := []forge.ForgeFailure{
		{Code: forge.FailureNotFound, Message: "Could not resolve to a PullRequest with the number of 2."},
		{Code: forge.FailureNotFound, Message: "pull request not found"},
		{Code: forge.FailureUnavailable, Message: "unexpected pull request fields"},
		{Code: forge.FailureRateLimited, Message: "API rate limit exceeded"},
	}
	for index, ref := range []forge.ChangeRequestRef{pull(2), pull(3), pull(4), pull(7, other)} {
		failure := results[forge.ChangeRequestKeyOf(ref)].Failure
		if failure == nil || !reflect.DeepEqual(*failure, expected[index]) {
			t.Fatalf("pull %d = %+v", ref.Number, failure)
		}
	}
}

func TestMapBriefResponseAppliesPathlessErrors(t *testing.T) {
	query, err := BriefQuery([]forge.ChangeRequestRef{pull(1), pull(2)})
	if err != nil {
		t.Fatal(err)
	}
	timeout := forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "Something went wrong while executing your query."}
	results := mapBriefResponse(parsed(map[string]any{"data": nil,
		"errors": []any{map[string]any{"message": timeout.Message}}}), query)
	for _, result := range results {
		if result.Failure == nil || !reflect.DeepEqual(*result.Failure, timeout) {
			t.Fatalf("result = %+v", result)
		}
	}
	results = mapBriefResponse(parsed([]any{}), query)
	for _, result := range results {
		if result.Failure == nil || result.Failure.Message != "unexpected GitHub response" {
			t.Fatalf("result = %+v", result)
		}
	}
}

func TestFetchBriefsReadsInConfiguredBatches(t *testing.T) {
	cases := []struct {
		count int
		size  int
		sizes []int
	}{
		{1, 50, []int{1}}, {50, 50, []int{50}}, {51, 50, []int{50, 1}},
		{7, 3, []int{3, 3, 1}}, {3, 1, []int{1, 1, 1}},
	}
	for _, entry := range cases {
		provider, gh := providerFor(func(args []string, _ *string) (GhOutput, error) {
			numbers := queriedNumbers(args)
			fields := map[string]any{}
			for index, number := range numbers {
				fields["p"+itoa(index)] = briefNodeFixture(number, nil)
			}
			return outputOf(map[string]any{"data": map[string]any{"r0": fields}}), nil
		})
		provider.limits.BriefBatchSize = entry.size
		refs := []forge.ChangeRequestRef{}
		for index := 1; index <= entry.count; index++ {
			refs = append(refs, pull(index))
		}
		results, err := provider.FetchBriefs(context.Background(), refs)
		if err != nil {
			t.Fatal(err)
		}
		sizes := []int{}
		numbers := []int{}
		for _, call := range gh.recorded() {
			queried := queriedNumbers(call.args)
			sizes = append(sizes, len(queried))
			numbers = append(numbers, queried...)
		}
		if !reflect.DeepEqual(sizes, entry.sizes) {
			t.Fatalf("count %d size %d: sizes = %v", entry.count, entry.size, sizes)
		}
		for index, ref := range refs {
			if numbers[index] != ref.Number {
				t.Fatalf("order = %v", numbers)
			}
			if result := results[forge.ChangeRequestKeyOf(ref)]; result.Failure != nil ||
				!reflect.DeepEqual(result.Value, briefOf(ref, forge.ChangeRequestBrief{})) {
				t.Fatalf("brief %d = %+v", ref.Number, result)
			}
		}
	}
}

func TestFetchBriefsFailsOnlyItsOwnQuery(t *testing.T) {
	cases := []struct {
		label   string
		fail    func() (GhOutput, error)
		code    forge.FailureCode
		message string
	}{
		{"times out", func() (GhOutput, error) { return GhOutput{}, &GhTimeoutError{"gh api timed out after 30000ms"} },
			forge.FailureUnavailable, "gh api timed out after 30000ms"},
		{"prints over its limit", func() (GhOutput, error) {
			return GhOutput{}, &GhOutputLimitError{"gh api output exceeds maxOutputBytes"}
		},
			forge.FailureTooLarge, "gh api output exceeds maxOutputBytes"},
		{"cannot start", func() (GhOutput, error) {
			return GhOutput{}, &GhUnavailableError{"gh could not start: spawn gh ENOENT"}
		},
			forge.FailureUnavailable, "gh could not start: spawn gh ENOENT"},
		{"is refused", func() (GhOutput, error) {
			return GhOutput{ExitCode: 1, Stderr: "HTTP 502: Bad Gateway (https://api.github.com/graphql)"}, nil
		}, forge.FailureUnavailable, "HTTP 502: Bad Gateway (https://api.github.com/graphql)"},
	}
	for _, entry := range cases {
		provider, gh := providerFor(func(args []string, _ *string) (GhOutput, error) {
			numbers := queriedNumbers(args)
			if len(numbers) > 0 && numbers[0] == 3 {
				return entry.fail()
			}
			fields := map[string]any{}
			for index, number := range numbers {
				fields["p"+itoa(index)] = briefNodeFixture(number, nil)
			}
			return outputOf(map[string]any{"data": map[string]any{"r0": fields}}), nil
		})
		provider.limits.BriefBatchSize = 2
		results, err := provider.FetchBriefs(context.Background(), []forge.ChangeRequestRef{
			pull(1), pull(2), pull(3), pull(4), pull(5), pull(6)})
		if err != nil {
			t.Fatalf("%s: %v", entry.label, err)
		}
		if len(gh.recorded()) != 3 {
			t.Fatalf("%s: %d calls", entry.label, len(gh.recorded()))
		}
		for _, number := range []int{3, 4} {
			failure := results[forge.ChangeRequestKeyOf(pull(number))].Failure
			if failure == nil || failure.Code != entry.code || failure.Message != entry.message {
				t.Fatalf("%s pull %d = %+v", entry.label, number, failure)
			}
		}
		for _, number := range []int{1, 2, 5, 6} {
			if results[forge.ChangeRequestKeyOf(pull(number))].Failure != nil {
				t.Fatalf("%s pull %d must map", entry.label, number)
			}
		}
	}
}

func TestFetchBriefsStopsWhenCancelled(t *testing.T) {
	provider, gh := providerFor(func(args []string, _ *string) (GhOutput, error) {
		numbers := queriedNumbers(args)
		fields := map[string]any{}
		for index, number := range numbers {
			fields["p"+itoa(index)] = briefNodeFixture(number, nil)
		}
		return outputOf(map[string]any{"data": map[string]any{"r0": fields}}), nil
	})
	provider.limits.BriefBatchSize = 2
	ctx, cancel := context.WithCancelCause(context.Background())
	gh.handler = func(args []string, input *string) (GhOutput, error) {
		numbers := queriedNumbers(args)
		if len(numbers) > 0 && numbers[0] == 3 {
			cancel(errKilled)
			return GhOutput{}, errKilled
		}
		fields := map[string]any{}
		for index, number := range numbers {
			fields["p"+itoa(index)] = briefNodeFixture(number, nil)
		}
		return outputOf(map[string]any{"data": map[string]any{"r0": fields}}), nil
	}
	_, err := provider.FetchBriefs(ctx, []forge.ChangeRequestRef{pull(1), pull(2), pull(3), pull(4), pull(5), pull(6)})
	if err == nil || err.Error() != "cancelled" {
		t.Fatalf("error = %v", err)
	}
	if len(gh.recorded()) != 2 {
		t.Fatalf("calls = %d", len(gh.recorded()))
	}
}

func TestFetchBriefsBuildsEveryQueryBeforeRequesting(t *testing.T) {
	provider, gh := providerFor(func(args []string, _ *string) (GhOutput, error) {
		return outputOf(map[string]any{"data": map[string]any{"r0": map[string]any{}}}), nil
	})
	unsafe := enterprise
	unsafe.Owner = `te"am`
	_, err := provider.FetchBriefs(context.Background(), []forge.ChangeRequestRef{pull(1), pull(2, unsafe)})
	if err == nil || !strings.Contains(err.Error(), "invalid repository") {
		t.Fatalf("error = %v", err)
	}
	if len(gh.recorded()) != 0 {
		t.Fatal("no request may be sent")
	}
}

func TestFetchBriefsFailsOtherHostsWithoutRequest(t *testing.T) {
	provider, gh := providerFor(func(args []string, _ *string) (GhOutput, error) {
		numbers := queriedNumbers(args)
		fields := map[string]any{}
		for index, number := range numbers {
			fields["p"+itoa(index)] = briefNodeFixture(number, nil)
		}
		return outputOf(map[string]any{"data": map[string]any{"r0": fields}}), nil
	})
	denied := pull(9, forge.ForgeRepository{Forge: "github", Host: "unconfigured.example", Owner: "octo", Name: "demo"})
	results, err := provider.FetchBriefs(context.Background(), []forge.ChangeRequestRef{
		pull(1), denied, pull(2, enterprise), pull(3)})
	if err != nil {
		t.Fatal(err)
	}
	hosts := []string{}
	for _, call := range gh.recorded() {
		hosts = append(hosts, call.args[3])
	}
	if !reflect.DeepEqual(hosts, []string{"github.com", "ghe.corp.example"}) {
		t.Fatalf("hosts = %v", hosts)
	}
	failure := results[forge.ChangeRequestKeyOf(denied)].Failure
	if failure == nil || failure.Message != `forge-github: host "unconfigured.example" is not configured` {
		t.Fatalf("denied = %+v", failure)
	}
	if results[forge.ChangeRequestKeyOf(pull(3))].Failure != nil || len(results) != 4 {
		t.Fatalf("results = %v", results)
	}
}
