// Port of DSH packages/experimental/forge-github/tests/viewer.spec.ts.

package forgegithub

import (
	"context"
	"reflect"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// viewerRowFixture is one search result node with the fields the viewer list
// query selects.
func viewerRowFixture(number int, overrides map[string]any) map[string]any {
	node := map[string]any{
		"__typename": "PullRequest", "number": number, "title": "Change " + itoa(number),
		"url": "https://github.com/octo/demo/pull/" + itoa(number), "isDraft": false,
		"updatedAt": "2026-11-10T09:29:00Z", "headRefOid": rep("f", 40), "reviewDecision": nil,
		"repository":                map[string]any{"name": "demo", "owner": map[string]any{"login": "octo"}},
		"author":                    map[string]any{"__typename": "User", "login": "turtle", "avatarUrl": "https://avatars.example/turtle"},
		"commits":                   map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{"statusCheckRollup": map[string]any{"state": "FAILURE"}}}}},
		"viewerLatestReview":        nil,
		"viewerLatestReviewRequest": map[string]any{"requestedReviewer": map[string]any{"__typename": "User"}},
	}
	for key, value := range overrides {
		node[key] = value
	}
	return node
}

// viewerListBody builds one search answer.
func viewerListBody(nodes []any, issueCount int) map[string]any {
	return map[string]any{"data": map[string]any{"viewer": map[string]any{"login": "LegGasai"},
		"search": map[string]any{"issueCount": issueCount, "nodes": nodes}}}
}

func TestViewerDeclaresListsAndBuildsSearches(t *testing.T) {
	provider, _ := providerFor(func([]string, *string) (GhOutput, error) { return outputOf(""), nil })
	capability := provider.ViewerCapability()
	if !reflect.DeepEqual(capability.Hosts, []string{"github.com", "ghe.corp.example"}) ||
		!reflect.DeepEqual(capability.Filters, ViewerFilters) || capability.MaxItems != 50 {
		t.Fatalf("capability = %+v", capability)
	}
	cases := []struct {
		filter     forge.ForgeViewerFilter
		repository *forge.RepositoryName
		want       string
	}{
		{forge.ViewerReviewRequested, nil, "is:pr is:open archived:false review-requested:@me sort:updated-desc"},
		{forge.ViewerAuthored, &forge.RepositoryName{Owner: "octo", Name: "demo"},
			"is:pr is:open archived:false author:@me repo:octo/demo sort:updated-desc"},
		{forge.ViewerInvolved, nil, "is:pr is:open archived:false involves:@me -author:@me -review-requested:@me sort:updated-desc"},
	}
	for _, entry := range cases {
		got, ok := SearchText(entry.filter, entry.repository)
		if !ok || got != entry.want {
			t.Fatalf("%s: %q", entry.filter, got)
		}
	}
	for _, repository := range []forge.RepositoryName{{Owner: "octo demo", Name: "x"}, {Owner: "octo", Name: "a:b"}} {
		if _, ok := SearchText(forge.ViewerAuthored, &repository); ok {
			t.Fatalf("%+v must not be searchable", repository)
		}
	}
}

func TestListForViewerMapsRows(t *testing.T) {
	provider, gh := providerFor(func([]string, *string) (GhOutput, error) {
		return outputOf(viewerListBody([]any{
			viewerRowFixture(8225, nil),
			viewerRowFixture(7155, map[string]any{"isDraft": true, "reviewDecision": "CHANGES_REQUESTED",
				"author":                    map[string]any{"__typename": "Bot", "login": "dependabot", "avatarUrl": nil},
				"commits":                   map[string]any{"nodes": []any{}},
				"viewerLatestReview":        map[string]any{"state": "CHANGES_REQUESTED", "commit": map[string]any{"oid": rep("2", 40)}},
				"viewerLatestReviewRequest": map[string]any{"requestedReviewer": map[string]any{"__typename": "Team", "combinedSlug": "octo/core"}}}),
			viewerRowFixture(6, map[string]any{"author": nil,
				"viewerLatestReview": map[string]any{"state": "PENDING", "commit": nil}, "viewerLatestReviewRequest": nil}),
			viewerRowFixture(7, map[string]any{"viewerLatestReview": map[string]any{"state": "COMMENTED", "commit": nil},
				"viewerLatestReviewRequest": map[string]any{"requestedReviewer": map[string]any{"__typename": "Team"}}}),
			viewerRowFixture(8, map[string]any{"viewerLatestReviewRequest": map[string]any{"requestedReviewer": nil}}),
			viewerRowFixture(9, map[string]any{"repository": map[string]any{"name": "bad name", "owner": map[string]any{"login": "octo"}}}),
			map[string]any{"__typename": "Issue"},
			map[string]any{},
		}, 32)), nil
	})
	result := provider.ListForViewer(context.Background(), forge.ForgeViewerQuery{Host: "github.com",
		Filter: forge.ViewerReviewRequested, Limit: 20})
	if result.Failure != nil {
		t.Fatalf("result = %+v", result)
	}
	if !reflect.DeepEqual(gh.recorded()[0].args, []string{"api", "graphql", "--hostname", "github.com",
		"-f", "query=" + viewerListQuery, "-f", "q=is:pr is:open archived:false review-requested:@me sort:updated-desc",
		"-F", "first=20"}) {
		t.Fatalf("call = %v", gh.recorded()[0].args)
	}
	if result.Value.Viewer != "LegGasai" || result.Value.Total != 32 || len(result.Value.Items) != 5 {
		t.Fatalf("list = %+v", result.Value)
	}
	first := result.Value.Items[0]
	if first.Ref != pull(8225) || first.Title != "Change 8225" || first.Draft || first.Author == nil ||
		first.Author.Login != "turtle" || first.Author.Bot || first.ChecksRollup != forge.RollupFailure ||
		first.ReviewDecision != forge.DecisionNone || first.ViewerReview != nil ||
		first.ViewerRequest == nil || first.ViewerRequest.Team != nil {
		t.Fatalf("first = %+v", first)
	}
	second := result.Value.Items[1]
	if !second.Draft || second.Author == nil || !second.Author.Bot || second.ChecksRollup != forge.RollupNone ||
		second.ReviewDecision != forge.DecisionChangesRequested || second.ViewerReview == nil ||
		second.ViewerReview.Verdict != forge.VerdictChangesRequested || second.ViewerReview.ReviewedSha == nil ||
		second.ViewerRequest == nil || second.ViewerRequest.Team == nil || *second.ViewerRequest.Team != "octo/core" {
		t.Fatalf("second = %+v", second)
	}
	if third := result.Value.Items[2]; third.Author != nil || third.ViewerReview != nil || third.ViewerRequest != nil {
		t.Fatalf("third = %+v", third)
	}
	if fourth := result.Value.Items[3]; fourth.ViewerReview == nil || fourth.ViewerReview.ReviewedSha != nil ||
		fourth.ViewerRequest == nil || fourth.ViewerRequest.Team != nil {
		t.Fatalf("fourth = %+v", fourth)
	}
	if fifth := result.Value.Items[4]; fifth.ViewerRequest != nil {
		t.Fatalf("fifth = %+v", fifth)
	}
}

func TestListForViewerScopesAndRefusesNames(t *testing.T) {
	provider, gh := providerFor(func([]string, *string) (GhOutput, error) { return outputOf(viewerListBody([]any{}, 0)), nil })
	query := forge.ForgeViewerQuery{Host: "github.com", Filter: forge.ViewerAuthored, Limit: 20,
		Repository: &forge.RepositoryName{Owner: "octo", Name: "demo"}}
	if result := provider.ListForViewer(context.Background(), query); result.Failure != nil {
		t.Fatalf("result = %+v", result)
	}
	if !argsHas(gh.recorded()[0].args, "q=is:pr is:open archived:false author:@me repo:octo/demo sort:updated-desc") {
		t.Fatalf("call = %v", gh.recorded()[0].args)
	}
	query.Repository = &forge.RepositoryName{Owner: "octo", Name: "a b"}
	result := provider.ListForViewer(context.Background(), query)
	if result.Failure == nil || result.Failure.Code != forge.FailureNotFound || result.Failure.Message != "the repository name cannot be searched" {
		t.Fatalf("refused = %+v", result)
	}
	if len(gh.recorded()) != 1 {
		t.Fatal("no second request")
	}
	for _, limit := range []int{0, -1, 51} {
		if result := provider.ListForViewer(context.Background(), forge.ForgeViewerQuery{Host: "github.com",
			Filter: forge.ViewerReviewRequested, Limit: limit}); result.Failure == nil ||
			result.Failure.Message != "forge-github: viewer list limit must be a positive integer no greater than 50" {
			t.Fatalf("limit %d: %+v", limit, result)
		}
	}
}

func TestListForViewerReportsFailures(t *testing.T) {
	cases := []struct {
		answer  GhOutput
		failure forge.ForgeFailure
	}{
		{outputOf(map[string]any{"data": map[string]any{"viewer": map[string]any{"login": "octo"}}}),
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitHub response to the pull request search"}},
		{failureOutput(map[string]any{"errors": []any{map[string]any{"type": "RATE_LIMITED",
			"message": "API rate limit exceeded for user ID 1."}}}, 1, "gh: API rate limit exceeded for user ID 1."),
			forge.ForgeFailure{Code: forge.FailureRateLimited, Message: "gh: API rate limit exceeded for user ID 1."}},
		{failureOutput(map[string]any{"message": "You have exceeded a secondary rate limit."}, 1,
			"gh: You have exceeded a secondary rate limit. (HTTP 403)"),
			forge.ForgeFailure{Code: forge.FailureRateLimited, Message: "You have exceeded a secondary rate limit."}},
		{GhOutput{ExitCode: 1, Stderr: "gh: Too Many Requests (HTTP 429)"},
			forge.ForgeFailure{Code: forge.FailureRateLimited, Message: "gh: Too Many Requests (HTTP 429)"}},
		{outputOf(map[string]any{"data": nil, "errors": []any{map[string]any{"type": "RATE_LIMITED", "message": "Throttled"}}}),
			forge.ForgeFailure{Code: forge.FailureRateLimited, Message: "Throttled"}},
		{failureOutput(map[string]any{"message": "Bad credentials"}, 1, "gh: Bad credentials (HTTP 401)"),
			forge.ForgeFailure{Code: forge.FailureUnauthenticated, Message: "Bad credentials"}},
	}
	provider, _ := providerFor(func([]string, *string) (GhOutput, error) { return GhOutput{}, nil })
	for _, entry := range cases {
		provider.handlerForTest(entry.answer)
		result := provider.ListForViewer(context.Background(), forge.ForgeViewerQuery{Host: "github.com",
			Filter: forge.ViewerReviewRequested, Limit: 20})
		if result.Failure == nil || !reflect.DeepEqual(*result.Failure, entry.failure) {
			t.Fatalf("%+v: %+v", entry.failure, result)
		}
	}
}

// handlerForTest replaces the provider's runner with one answer.
func (p *GitHubProvider) handlerForTest(answer GhOutput) {
	p.gh = func(context.Context, []string, *string) (GhOutput, error) { return answer, nil }
}

func TestCountForViewer(t *testing.T) {
	provider, gh := providerFor(func([]string, *string) (GhOutput, error) {
		return outputOf(map[string]any{"data": map[string]any{
			"review": map[string]any{"issueCount": 32}, "authored": map[string]any{"issueCount": 23},
			"involved": map[string]any{"issueCount": 15}}}), nil
	})
	result := provider.CountForViewer(context.Background(), "ghe.corp.example")
	if result.Failure != nil || !reflect.DeepEqual(result.Value, map[forge.ForgeViewerFilter]int{
		forge.ViewerReviewRequested: 32, forge.ViewerAuthored: 23, forge.ViewerInvolved: 15}) {
		t.Fatalf("result = %+v", result)
	}
	want := []string{"api", "graphql", "--hostname", "ghe.corp.example", "-f", "query=" + viewerCountQuery,
		"-f", "review=is:pr is:open archived:false review-requested:@me",
		"-f", "authored=is:pr is:open archived:false author:@me",
		"-f", "involved=is:pr is:open archived:false involves:@me -author:@me -review-requested:@me"}
	if !reflect.DeepEqual(gh.recorded()[0].args, want) {
		t.Fatalf("call = %v", gh.recorded()[0].args)
	}
	provider, _ = providerFor(func([]string, *string) (GhOutput, error) {
		return GhOutput{ExitCode: 1, Stderr: "gh: Something went wrong (HTTP 502)"}, nil
	})
	if result := provider.CountForViewer(context.Background(), "github.com"); result.Failure == nil ||
		result.Failure.Message != "gh: Something went wrong (HTTP 502)" {
		t.Fatalf("refused = %+v", result)
	}
	provider, _ = providerFor(func([]string, *string) (GhOutput, error) {
		return outputOf(map[string]any{"data": map[string]any{"review": map[string]any{"issueCount": 1}}}), nil
	})
	if result := provider.CountForViewer(context.Background(), "github.com"); result.Failure == nil ||
		result.Failure.Message != "unexpected GitHub response to the pull request count" {
		t.Fatalf("unexpected = %+v", result)
	}
}

func TestViewerRefusesUnconfiguredHosts(t *testing.T) {
	provider, gh := providerFor(func([]string, *string) (GhOutput, error) { return outputOf(viewerListBody([]any{}, 0)), nil })
	denied := forge.ForgeFailure{Code: forge.FailureUnavailable, Message: `forge-github: host "unconfigured.example" is not configured`}
	if result := provider.ListForViewer(context.Background(), forge.ForgeViewerQuery{Host: "unconfigured.example",
		Filter: forge.ViewerReviewRequested, Limit: 20}); result.Failure == nil || !reflect.DeepEqual(*result.Failure, denied) {
		t.Fatalf("list = %+v", result)
	}
	if result := provider.CountForViewer(context.Background(), "unconfigured.example"); result.Failure == nil ||
		!reflect.DeepEqual(*result.Failure, denied) {
		t.Fatalf("count = %+v", result)
	}
	if len(gh.recorded()) != 0 {
		t.Fatal("no request may be sent")
	}
}
