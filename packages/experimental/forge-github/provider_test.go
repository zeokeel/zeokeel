// Port of DSH packages/experimental/forge-github/tests/provider.spec.ts.

package forgegithub

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

func TestProviderAddressing(t *testing.T) {
	provider, _ := providerFor(func([]string, *string) (GhOutput, error) { return outputOf(""), nil })
	if got, ok := provider.MapRemote("git@github.com:octo/demo.git"); !ok || got != demo {
		t.Fatalf("remote = %+v %v", got, ok)
	}
	if got, ok := provider.MapRemote("https://ghe.corp.example/team/svc"); !ok || got != enterprise {
		t.Fatalf("enterprise remote = %+v %v", got, ok)
	}
	if _, ok := provider.MapRemote("https://gitlab.com/octo/demo"); ok {
		t.Fatal("gitlab must not map")
	}
	if _, ok := provider.MapRemote("/local/repo"); ok {
		t.Fatal("a local path must not map")
	}
	if got, ok := provider.ChangeRequestFromURL("https://github.com/octo/demo/pull/4"); !ok || got != pull(4) {
		t.Fatalf("change request = %+v %v", got, ok)
	}
	if _, ok := provider.ChangeRequestFromURL("https://gitlab.com/octo/demo/pull/4"); ok {
		t.Fatal("gitlab URL must not map")
	}
	if _, ok := provider.ChangeRequestFromURL("https://github.com/octo/demo/issues/4"); ok {
		t.Fatal("an issue URL must not map")
	}
	if got := provider.ChangeRequestURL(pull(4, enterprise)); got != "https://ghe.corp.example/team/svc/pull/4" {
		t.Fatalf("url = %s", got)
	}
}

func TestProviderListsHostsOnceLowercase(t *testing.T) {
	gh := &scriptedGh{handler: func([]string, *string) (GhOutput, error) { return outputOf(""), nil }}
	provider := NewGitHubProvider(gh.run, []string{"github.com", "GHE.corp.example", "ghe.corp.example"}, defaultLimits())
	if !reflect.DeepEqual(provider.Hosts(), []string{"github.com", "ghe.corp.example"}) {
		t.Fatalf("hosts = %v", provider.Hosts())
	}
	if provider.Label() != "GitHub" || provider.ChangeRequestNoun() != forge.NounPullRequest {
		t.Fatalf("label/noun = %s/%s", provider.Label(), provider.ChangeRequestNoun())
	}
}

func TestProviderUsesConfiguredHTTPPort(t *testing.T) {
	var hosts []string
	gh := &scriptedGh{handler: func(args []string, _ *string) (GhOutput, error) {
		hosts = append(hosts, args[3])
		return outputOf(map[string]any{"data": map[string]any{"r0": map[string]any{"p0": pullRequestNodeFixture(1, nil, nil, nil)}}}), nil
	}}
	provider := NewGitHubProvider(gh.run, []string{"ghe.example.com:8443"}, defaultLimits())
	repository, ok := provider.MapRemote("https://ghe.example.com:8443/team/repo.git")
	if !ok {
		t.Fatal("remote must map")
	}
	ref := forge.ChangeRequestRef{Repository: repository, Number: 1}
	if back, ok := provider.ChangeRequestFromURL(provider.ChangeRequestURL(ref)); !ok || back != ref {
		t.Fatalf("url round trip = %+v %v", back, ok)
	}
	if _, err := provider.Fetch(context.Background(), []forge.ChangeRequestRef{ref}); err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 1 || hosts[0] != "ghe.example.com:8443" {
		t.Fatalf("hosts = %v", hosts)
	}
}

// firstCheckPage is a pull request whose rollup has a next check page.
func firstCheckPage() map[string]any {
	contexts := []any{}
	for index := 0; index < 100; index++ {
		context := checkRunFixture("lint", "COMPLETED", strPtr("FAILURE"), nil)
		context["databaseId"] = index + 1
		contexts = append(contexts, context)
	}
	rollup := map[string]any{"id": "fixed-rollup", "state": "SUCCESS",
		"contexts": map[string]any{"pageInfo": map[string]any{"hasNextPage": true, "endCursor": "page-1"},
			"nodes": contexts}}
	commits := map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{"statusCheckRollup": rollup}}}}
	return pullRequestNodeFixture(1, map[string]any{"commits": commits}, nil, nil)
}

func TestFetchPublishesFirstCheckPageWithoutContinuation(t *testing.T) {
	provider, gh := providerFor(func([]string, *string) (GhOutput, error) {
		return outputOf(map[string]any{"data": map[string]any{"r0": map[string]any{
			"p0": firstCheckPage(), "p1": pullRequestNodeFixture(2, nil, nil, nil)}}}), nil
	})
	results, err := provider.Fetch(context.Background(), []forge.ChangeRequestRef{pull(1), pull(2)})
	if err != nil {
		t.Fatal(err)
	}
	first := results[forge.ChangeRequestKeyOf(pull(1))].Value
	if !first.ChecksTruncated || first.ChecksRollup != forge.RollupSuccess || len(first.Checks) != 1 {
		t.Fatalf("pull 1 = %+v", first)
	}
	if second := results[forge.ChangeRequestKeyOf(pull(2))].Value; second.Title != "Change 2" || second.ChecksTruncated {
		t.Fatalf("pull 2 = %+v", second)
	}
	if len(gh.recorded()) != 1 {
		t.Fatalf("calls = %d", len(gh.recorded()))
	}
}

func TestFetchCountsThreadPagesWhilePolling(t *testing.T) {
	resolved := make([]bool, 100)
	for index := range resolved {
		resolved[index] = true
	}
	many := pullRequestNodeFixture(1, map[string]any{"reviewThreads": threadFixture(resolved, strPtr("threads-1"))}, nil, nil)
	provider, gh := providerFor(func(args []string, _ *string) (GhOutput, error) {
		if args[5] == "query="+threadsQuery {
			return outputOf(map[string]any{"data": map[string]any{"node": map[string]any{
				"reviewThreads": threadFixture([]bool{false, false}, strPtr("threads-2"))}}}), nil
		}
		return outputOf(map[string]any{"data": map[string]any{"r0": map[string]any{
			"p0": many, "p1": pullRequestNodeFixture(2, nil, nil, nil)}}}), nil
	})
	provider.limits.MaxReviewThreads = 102
	results, err := provider.Fetch(context.Background(), []forge.ChangeRequestRef{pull(1), pull(2)})
	if err != nil {
		t.Fatal(err)
	}
	if got := results[forge.ChangeRequestKeyOf(pull(1))].Value; got.UnresolvedThreads != 2 || !got.ThreadsTruncated {
		t.Fatalf("pull 1 = %+v", got)
	}
	calls := gh.recorded()
	if len(calls) != 2 {
		t.Fatalf("calls = %d", len(calls))
	}
	want := []string{"api", "graphql", "--hostname", "github.com", "-f", "query=" + threadsQuery, "-f", "id=pull-1",
		"-f", "cursor=threads-1", "-F", "first=2"}
	if !reflect.DeepEqual(calls[1].args, want) {
		t.Fatalf("continuation = %v", calls[1].args)
	}
}

func TestFetchContainsThreadPageFailures(t *testing.T) {
	many := pullRequestNodeFixture(1, map[string]any{"reviewThreads": threadFixture([]bool{true}, strPtr("threads-1"))}, nil, nil)
	cases := []struct {
		err  error
		code forge.FailureCode
	}{
		{&GhTimeoutError{"timed out"}, forge.FailureUnavailable},
		{&GhOutputLimitError{"too much output"}, forge.FailureTooLarge},
		{&GhUnavailableError{"gh missing"}, forge.FailureUnavailable},
	}
	for _, entry := range cases {
		provider, _ := providerFor(func(args []string, _ *string) (GhOutput, error) {
			if args[5] == "query="+threadsQuery {
				return GhOutput{}, entry.err
			}
			return outputOf(map[string]any{"data": map[string]any{"r0": map[string]any{
				"p0": many, "p1": pullRequestNodeFixture(2, nil, nil, nil)}}}), nil
		})
		results, err := provider.Fetch(context.Background(), []forge.ChangeRequestRef{pull(1), pull(2)})
		if err != nil {
			t.Fatal(err)
		}
		failure := results[forge.ChangeRequestKeyOf(pull(1))].Failure
		if failure == nil || failure.Code != entry.code || failure.Message != entry.err.Error() {
			t.Fatalf("%v: %+v", entry.err, failure)
		}
		if results[forge.ChangeRequestKeyOf(pull(2))].Failure != nil {
			t.Fatal("pull 2 must map")
		}
	}
}

func TestFetchChecksReportsRateLimitedThreadPage(t *testing.T) {
	provider, _ := providerFor(func(args []string, _ *string) (GhOutput, error) {
		if args[5] == "query="+threadsQuery {
			return failureOutput(map[string]any{"message": "API rate limit exceeded"}, 1, "gh: API rate limit exceeded (HTTP 403)"), nil
		}
		return outputOf(map[string]any{"data": map[string]any{"r0": map[string]any{
			"p0": pullRequestNodeFixture(1, map[string]any{"reviewThreads": threadFixture([]bool{true}, strPtr("threads-1"))}, nil, nil)}}}), nil
	})
	result := provider.FetchChecks(context.Background(), pull(1))
	if result.Failure == nil || result.Failure.Code != forge.FailureRateLimited ||
		result.Failure.Message != "gh: API rate limit exceeded (HTTP 403)" {
		t.Fatalf("result = %+v", result)
	}
}

func TestFetchChecksReportsProcessFailures(t *testing.T) {
	cases := []struct {
		err  error
		code forge.FailureCode
	}{
		{&GhTimeoutError{"timed out"}, forge.FailureUnavailable},
		{&GhOutputLimitError{"too much output"}, forge.FailureTooLarge},
		{&GhUnavailableError{"gh missing"}, forge.FailureUnavailable},
	}
	for _, entry := range cases {
		provider, _ := providerFor(func([]string, *string) (GhOutput, error) { return GhOutput{}, entry.err })
		result := provider.FetchChecks(context.Background(), pull(1))
		if result.Failure == nil || result.Failure.Code != entry.code || result.Failure.Message != entry.err.Error() {
			t.Fatalf("%v: %+v", entry.err, result)
		}
	}
}

func TestFetchChecksRefusesUnconfiguredHost(t *testing.T) {
	provider, gh := providerFor(func([]string, *string) (GhOutput, error) { return outputOf(""), nil })
	foreign := forge.ForgeRepository{Forge: "github", Host: "unconfigured.example", Owner: "octo", Name: "demo"}
	result := provider.FetchChecks(context.Background(), pull(1, foreign))
	if result.Failure == nil || result.Failure.Code != forge.FailureUnavailable {
		t.Fatalf("result = %+v", result)
	}
	if len(gh.recorded()) != 0 {
		t.Fatal("no request may be sent")
	}
}

func TestFetchChecksBoundsCompleteRead(t *testing.T) {
	first := outputOf(map[string]any{"data": map[string]any{"r0": map[string]any{"p0": firstCheckPage()}}})
	last := outputOf(map[string]any{"data": map[string]any{"node": map[string]any{"contexts": map[string]any{
		"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
		"nodes":    []any{checkRunFixture("检查", "COMPLETED", strPtr("SUCCESS"), nil)}}}}})
	total := len(first.Stdout) + len(last.Stdout)
	for _, limit := range []int{total, total - 1, len(first.Stdout) - 1} {
		provider, gh := providerFor(func(args []string, _ *string) (GhOutput, error) {
			if argsHas(args, "id=fixed-rollup") {
				return last, nil
			}
			return first, nil
		})
		provider.limits.MaxOutputBytes = limit
		result := provider.FetchChecks(context.Background(), pull(1))
		if limit == total {
			if result.Failure != nil || result.Value.ChecksTruncated {
				t.Fatalf("limit %d: %+v", limit, result)
			}
		} else if result.Failure == nil || result.Failure.Code != forge.FailureTooLarge {
			t.Fatalf("limit %d: %+v", limit, result)
		}
		want := 2
		if limit < len(first.Stdout) {
			want = 1
		}
		if len(gh.recorded()) != want {
			t.Fatalf("limit %d: calls %d", limit, len(gh.recorded()))
		}
	}
}

func argsHas(args []string, value string) bool {
	for _, arg := range args {
		if arg == value {
			return true
		}
	}
	return false
}

func TestFetchChecksCountsThreadPagesTowardBudget(t *testing.T) {
	first := outputOf(map[string]any{"data": map[string]any{"r0": map[string]any{
		"p0": pullRequestNodeFixture(1, map[string]any{"reviewThreads": threadFixture([]bool{true}, strPtr("threads-1"))}, nil, nil)}}})
	page := outputOf(map[string]any{"data": map[string]any{"node": map[string]any{
		"reviewThreads": threadFixture([]bool{false, false}, nil)}}})
	total := len(first.Stdout) + len(page.Stdout)
	for _, limit := range []int{total, total - 1} {
		provider, _ := providerFor(func(args []string, _ *string) (GhOutput, error) {
			if args[5] == "query="+threadsQuery {
				return page, nil
			}
			return first, nil
		})
		provider.limits.MaxOutputBytes = limit
		result := provider.FetchChecks(context.Background(), pull(1))
		if limit == total {
			if result.Failure != nil || result.Value.UnresolvedThreads != 2 || result.Value.ThreadsTruncated {
				t.Fatalf("limit %d: %+v", limit, result)
			}
		} else if result.Failure == nil || result.Failure.Code != forge.FailureTooLarge ||
			result.Failure.Message != "GitHub check details exceed the output size limit" {
			t.Fatalf("limit %d: %+v", limit, result)
		}
		polled, err := provider.Fetch(context.Background(), []forge.ChangeRequestRef{pull(1)})
		if err != nil {
			t.Fatal(err)
		}
		if got := polled[forge.ChangeRequestKeyOf(pull(1))].Value; got.UnresolvedThreads != 2 {
			t.Fatalf("limit %d polled = %+v", limit, got)
		}
	}
}

func TestFetchReadsPastHundredChecks(t *testing.T) {
	provider, gh := providerFor(func(args []string, _ *string) (GhOutput, error) {
		if argsHas(args, "id=fixed-rollup") {
			context := checkRunFixture("lint", "COMPLETED", strPtr("SUCCESS"), nil)
			context["databaseId"] = 101
			return outputOf(map[string]any{"data": map[string]any{"node": map[string]any{"contexts": map[string]any{
				"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
				"nodes":    []any{context, checkRunFixture("test", "COMPLETED", strPtr("SUCCESS"), nil)}}}}}), nil
		}
		return outputOf(map[string]any{"data": map[string]any{"r0": map[string]any{"p0": firstCheckPage()}}}), nil
	})
	result := provider.FetchChecks(context.Background(), pull(1))
	if result.Failure != nil || result.Value.ChecksTruncated || len(result.Value.Checks) != 2 ||
		result.Value.Checks[0].Name != "lint" || result.Value.Checks[1].Name != "test" {
		t.Fatalf("result = %+v", result)
	}
	calls := gh.recorded()
	if len(calls) != 2 || !argsHas(calls[1].args, "cursor=page-1") || !strings.Contains(calls[1].args[5], "node(id: $id)") {
		t.Fatalf("calls = %v", calls)
	}
}

func TestFetchChecksRejectsIncompleteRead(t *testing.T) {
	cases := []struct {
		page    GhOutput
		code    forge.FailureCode
		message string
	}{
		{failureOutput(map[string]any{"message": "API rate limit exceeded"}, 1, ""), forge.FailureRateLimited, "API rate limit exceeded"},
		{failureOutput(map[string]any{"errors": []any{map[string]any{"message": "Check page failed"}}}, 1, ""), forge.FailureUnavailable, "Check page failed"},
		{outputOf(map[string]any{"data": map[string]any{"node": map[string]any{"contexts": map[string]any{
			"pageInfo": map[string]any{"hasNextPage": true, "endCursor": "page-1"}, "nodes": []any{}}}}}),
			forge.FailureUnavailable, "GitHub check pagination did not advance"},
		{outputOf(map[string]any{"data": map[string]any{"node": map[string]any{"contexts": map[string]any{
			"pageInfo": map[string]any{"hasNextPage": true, "endCursor": nil}, "nodes": []any{}}}}}),
			forge.FailureUnavailable, "GitHub check pagination did not advance"},
	}
	for _, entry := range cases {
		provider, _ := providerFor(func(args []string, _ *string) (GhOutput, error) {
			if argsHas(args, "id=fixed-rollup") {
				return entry.page, nil
			}
			return outputOf(map[string]any{"data": map[string]any{"r0": map[string]any{
				"p0": firstCheckPage(), "p1": pullRequestNodeFixture(2, nil, nil, nil)}}}), nil
		})
		details := provider.FetchChecks(context.Background(), pull(1))
		if details.Failure == nil || details.Failure.Code != entry.code || details.Failure.Message != entry.message {
			t.Fatalf("%+v: %+v", entry.page, details)
		}
		results, err := provider.Fetch(context.Background(), []forge.ChangeRequestRef{pull(1), pull(2)})
		if err != nil {
			t.Fatal(err)
		}
		if results[forge.ChangeRequestKeyOf(pull(2))].Failure != nil {
			t.Fatal("pull 2 must map")
		}
	}
}

func TestFetchChecksStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	provider, gh := providerFor(func([]string, *string) (GhOutput, error) {
		cancel(errKilled)
		return outputOf(map[string]any{"data": map[string]any{"r0": map[string]any{"p0": firstCheckPage()}}}), nil
	})
	result := provider.FetchChecks(ctx, pull(1))
	if result.Failure == nil || result.Failure.Message != "cancelled" {
		t.Fatalf("result = %+v", result)
	}
	if len(gh.recorded()) != 1 {
		t.Fatalf("calls = %d", len(gh.recorded()))
	}
}

func TestFetchChecksPropagatesUnexpectedDefects(t *testing.T) {
	provider, _ := providerFor(func(args []string, _ *string) (GhOutput, error) {
		if argsHas(args, "id=fixed-rollup") {
			return GhOutput{}, errors.New("unexpected")
		}
		return outputOf(map[string]any{"data": map[string]any{"r0": map[string]any{"p0": firstCheckPage()}}}), nil
	})
	result := provider.FetchChecks(context.Background(), pull(1))
	if result.Failure == nil || result.Failure.Message != "unexpected" {
		t.Fatalf("result = %+v", result)
	}
}

func TestFetchPreservesHTTPDiagnostics(t *testing.T) {
	cases := []struct {
		body     any
		exitCode int
		stderr   string
		code     forge.FailureCode
		message  string
	}{
		{map[string]any{"message": "Bad credentials"}, 1, "gh: Bad credentials (HTTP 401)", forge.FailureUnauthenticated, "gh: Bad credentials (HTTP 401)"},
		{map[string]any{"message": "API rate limit exceeded"}, 1, "gh: API rate limit exceeded (HTTP 403)", forge.FailureRateLimited, "gh: API rate limit exceeded (HTTP 403)"},
		{map[string]any{"message": "Bad credentials"}, 1, "", forge.FailureUnauthenticated, "Bad credentials"},
		{map[string]any{"message": ""}, 0, "", forge.FailureUnavailable, "unexpected GitHub response"},
		{nil, 1, "", forge.FailureUnavailable, "gh exited with 1"},
		{[]any{}, 0, "", forge.FailureUnavailable, "unexpected GitHub response"},
	}
	for _, entry := range cases {
		var body GhOutput
		if entry.body == nil {
			body = GhOutput{ExitCode: entry.exitCode, Stdout: "null", Stderr: entry.stderr}
		} else {
			body = failureOutput(entry.body, entry.exitCode, entry.stderr)
		}
		provider, _ := providerFor(func([]string, *string) (GhOutput, error) { return body, nil })
		results, err := provider.Fetch(context.Background(), []forge.ChangeRequestRef{pull(1)})
		if err != nil {
			t.Fatal(err)
		}
		failure := results[forge.ChangeRequestKeyOf(pull(1))].Failure
		if failure == nil || failure.Code != entry.code || failure.Message != entry.message {
			t.Fatalf("body %v: %+v", entry.body, failure)
		}
		if _, err := provider.FindByHead(context.Background(), demo, "topic"); err == nil ||
			err.Error() != "forge-github: head branch lookup failed: "+entry.message {
			t.Fatalf("body %v: findByHead = %v", entry.body, err)
		}
	}
}

func TestFetchReportsGraphqlRateLimit(t *testing.T) {
	provider, _ := providerFor(func([]string, *string) (GhOutput, error) {
		return outputOf(map[string]any{"data": map[string]any{"r0": nil},
			"errors": []any{map[string]any{"type": "RATE_LIMITED", "path": []any{"r0"}, "message": "API rate limit exceeded"}}}), nil
	})
	results, err := provider.Fetch(context.Background(), []forge.ChangeRequestRef{pull(1)})
	if err != nil {
		t.Fatal(err)
	}
	failure := results[forge.ChangeRequestKeyOf(pull(1))].Failure
	if failure == nil || failure.Code != forge.FailureRateLimited || failure.Message != "API rate limit exceeded" {
		t.Fatalf("failure = %+v", failure)
	}
}

func TestFetchRejectsUnconfiguredHostsAndMergesHosts(t *testing.T) {
	provider, gh := providerFor(func(args []string, _ *string) (GhOutput, error) {
		number := 1
		if args[3] != "github.com" {
			number = 2
		}
		return outputOf(map[string]any{"data": map[string]any{"r0": map[string]any{"p0": pullRequestNodeFixture(number, nil, nil, nil)}}}), nil
	})
	denied := pull(9, forge.ForgeRepository{Forge: "github", Host: "unconfigured.example", Owner: "octo", Name: "demo"})
	results, err := provider.Fetch(context.Background(), []forge.ChangeRequestRef{pull(1), pull(2, enterprise), denied})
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
	if results[forge.ChangeRequestKeyOf(pull(1))].Value.Title != "Change 1" ||
		results[forge.ChangeRequestKeyOf(pull(2, enterprise))].Value.Title != "Change 2" {
		t.Fatal("both hosts must map")
	}
}

func TestFetchReportsRetainedReferencesOfRemovedHosts(t *testing.T) {
	provider, gh := providerFor(func([]string, *string) (GhOutput, error) { return outputOf(""), nil })
	retained, ok := provider.ChangeRequestFromURL("https://ghe.corp.example/team/svc/pull/2")
	if !ok {
		t.Fatal("retained ref must parse")
	}
	replacement := NewGitHubProvider(gh.run, []string{"github.com"}, defaultLimits())
	results, err := replacement.Fetch(context.Background(), []forge.ChangeRequestRef{retained})
	if err != nil {
		t.Fatal(err)
	}
	if results[forge.ChangeRequestKeyOf(retained)].Failure == nil {
		t.Fatal("the retained reference must fail")
	}
	if len(gh.recorded()) != 0 {
		t.Fatal("no request may be sent")
	}
}

func TestFetchMapsPartialErrorsThatExitWithOne(t *testing.T) {
	provider, _ := providerFor(func([]string, *string) (GhOutput, error) {
		return failureOutput(map[string]any{"data": map[string]any{"r0": map[string]any{"p0": nil}},
			"errors": []any{map[string]any{"type": "NOT_FOUND", "path": []any{"r0", "p0"},
				"message": "Could not resolve to a PullRequest with the number of 1."}}}, 1,
			"gh: Could not resolve to a PullRequest with the number of 1."), nil
	})
	results, err := provider.Fetch(context.Background(), []forge.ChangeRequestRef{pull(1)})
	if err != nil {
		t.Fatal(err)
	}
	failure := results[forge.ChangeRequestKeyOf(pull(1))].Failure
	if failure == nil || failure.Code != forge.FailureNotFound ||
		failure.Message != "Could not resolve to a PullRequest with the number of 1." {
		t.Fatalf("failure = %+v", failure)
	}
}

func TestFetchClassifiesFailuresWithoutJSON(t *testing.T) {
	cases := []struct {
		stderr string
		code   forge.FailureCode
	}{
		{"To get started with GitHub CLI, please run:  gh auth login", forge.FailureUnauthenticated},
		{"HTTP 401: Bad credentials (https://api.github.com/graphql)", forge.FailureUnauthenticated},
		{"error connecting to api.github.com", forge.FailureUnavailable},
	}
	for _, entry := range cases {
		provider, _ := providerFor(func([]string, *string) (GhOutput, error) {
			return GhOutput{ExitCode: 1, Stdout: "", Stderr: "\n" + entry.stderr + "\n"}, nil
		})
		results, err := provider.Fetch(context.Background(), []forge.ChangeRequestRef{pull(1), pull(2)})
		if err != nil {
			t.Fatal(err)
		}
		for _, result := range results {
			if result.Failure == nil || result.Failure.Code != entry.code || result.Failure.Message != entry.stderr {
				t.Fatalf("%q: %+v", entry.stderr, result)
			}
		}
	}
}

func TestFetchNamesExitCodeAndPropagatesDefects(t *testing.T) {
	provider, _ := providerFor(func([]string, *string) (GhOutput, error) { return GhOutput{ExitCode: 4}, nil })
	results, err := provider.Fetch(context.Background(), []forge.ChangeRequestRef{pull(1)})
	if err != nil {
		t.Fatal(err)
	}
	if failure := results[forge.ChangeRequestKeyOf(pull(1))].Failure; failure == nil || failure.Message != "gh exited with 4" {
		t.Fatalf("failure = %+v", failure)
	}
	provider, _ = providerFor(func([]string, *string) (GhOutput, error) { return GhOutput{}, errors.New("aborted") })
	if _, err := provider.Fetch(context.Background(), []forge.ChangeRequestRef{pull(1)}); err == nil || err.Error() != "aborted" {
		t.Fatalf("error = %v", err)
	}
}

func TestFetchBatchesInOrder(t *testing.T) {
	cases := []struct {
		count     int
		overrides int
		sizes     []int
	}{
		{1, 0, []int{1}}, {8, 0, []int{8}}, {9, 0, []int{8, 1}}, {17, 0, []int{8, 8, 1}},
		{7, 3, []int{3, 3, 1}}, {3, 1, []int{1, 1, 1}},
	}
	for _, entry := range cases {
		provider, gh := providerFor(func(args []string, _ *string) (GhOutput, error) {
			numbers := queriedNumbers(args)
			fields := map[string]any{}
			for index, number := range numbers {
				fields["p"+itoa(index)] = pullRequestNodeFixture(number, nil, nil, nil)
			}
			return outputOf(map[string]any{"data": map[string]any{"r0": fields}}), nil
		})
		if entry.overrides > 0 {
			provider.limits.SnapshotBatchSize = entry.overrides
		}
		refs := []forge.ChangeRequestRef{}
		for index := 1; index <= entry.count; index++ {
			refs = append(refs, pull(index))
		}
		results, err := provider.Fetch(context.Background(), refs)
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
			t.Fatalf("count %d: sizes = %v", entry.count, sizes)
		}
		for index, ref := range refs {
			if numbers[index] != ref.Number || results[forge.ChangeRequestKeyOf(ref)].Value.Title != "Change "+itoa(ref.Number) {
				t.Fatalf("count %d: order %v", entry.count, numbers)
			}
		}
	}
}

func TestFetchSendsOneQueryAtATime(t *testing.T) {
	first := make(chan struct{})
	var once sync.Once
	provider, gh := providerFor(func(args []string, _ *string) (GhOutput, error) {
		numbers := queriedNumbers(args)
		if len(numbers) > 0 && numbers[0] == 1 {
			once.Do(func() { close(first) })
			<-first
			time.Sleep(20 * time.Millisecond)
		}
		fields := map[string]any{}
		for index, number := range numbers {
			fields["p"+itoa(index)] = pullRequestNodeFixture(number, nil, nil, nil)
		}
		return outputOf(map[string]any{"data": map[string]any{"r0": fields}}), nil
	})
	refs := []forge.ChangeRequestRef{}
	for index := 1; index <= 9; index++ {
		refs = append(refs, pull(index))
	}
	results, err := provider.Fetch(context.Background(), refs)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 9 || len(gh.recorded()) != 2 {
		t.Fatalf("results %d calls %d", len(results), len(gh.recorded()))
	}
}

func TestFetchFailsOnlyItsQuery(t *testing.T) {
	cases := []struct {
		fail    func() (GhOutput, error)
		code    forge.FailureCode
		message string
	}{
		{func() (GhOutput, error) { return GhOutput{}, &GhTimeoutError{"gh api timed out after 30000ms"} },
			forge.FailureUnavailable, "gh api timed out after 30000ms"},
		{func() (GhOutput, error) {
			return GhOutput{}, &GhOutputLimitError{"gh api output exceeds maxOutputBytes"}
		},
			forge.FailureTooLarge, "gh api output exceeds maxOutputBytes"},
		{func() (GhOutput, error) {
			return GhOutput{}, &GhUnavailableError{"gh could not start: spawn gh ENOENT"}
		},
			forge.FailureUnavailable, "gh could not start: spawn gh ENOENT"},
		{func() (GhOutput, error) {
			return GhOutput{ExitCode: 1, Stderr: "HTTP 502: Bad Gateway (https://api.github.com/graphql)"}, nil
		}, forge.FailureUnavailable, "HTTP 502: Bad Gateway (https://api.github.com/graphql)"},
		{func() (GhOutput, error) {
			return outputOf(map[string]any{"data": nil,
				"errors": []any{map[string]any{"message": "Something went wrong while executing your query."}}}), nil
		}, forge.FailureUnavailable, "Something went wrong while executing your query."},
	}
	for _, entry := range cases {
		provider, gh := providerFor(func(args []string, _ *string) (GhOutput, error) {
			numbers := queriedNumbers(args)
			if len(numbers) > 0 && numbers[0] == 9 {
				return entry.fail()
			}
			fields := map[string]any{}
			for index, number := range numbers {
				fields["p"+itoa(index)] = pullRequestNodeFixture(number, nil, nil, nil)
			}
			return outputOf(map[string]any{"data": map[string]any{"r0": fields}}), nil
		})
		refs := []forge.ChangeRequestRef{}
		for index := 1; index <= 17; index++ {
			refs = append(refs, pull(index))
		}
		results, err := provider.Fetch(context.Background(), refs)
		if err != nil {
			t.Fatal(err)
		}
		if len(gh.recorded()) != 3 {
			t.Fatalf("%v: calls %d", entry.code, len(gh.recorded()))
		}
		for _, ref := range refs {
			result := results[forge.ChangeRequestKeyOf(ref)]
			if ref.Number >= 9 && ref.Number <= 16 {
				if result.Failure == nil || result.Failure.Code != entry.code || result.Failure.Message != entry.message {
					t.Fatalf("%v pull %d = %+v", entry.code, ref.Number, result)
				}
			} else if result.Failure != nil {
				t.Fatalf("%v pull %d must map", entry.code, ref.Number)
			}
		}
	}
}

func TestFetchStopsWhenCancelled(t *testing.T) {
	for _, during := range []bool{false, true} {
		ctx, cancel := context.WithCancelCause(context.Background())
		provider, gh := providerFor(func(args []string, _ *string) (GhOutput, error) {
			numbers := queriedNumbers(args)
			if len(numbers) > 0 && numbers[0] == 9 {
				cancel(errKilled)
				if during {
					return GhOutput{}, errKilled
				}
			}
			fields := map[string]any{}
			for index, number := range numbers {
				fields["p"+itoa(index)] = pullRequestNodeFixture(number, nil, nil, nil)
			}
			return outputOf(map[string]any{"data": map[string]any{"r0": fields}}), nil
		})
		refs := []forge.ChangeRequestRef{}
		for index := 1; index <= 17; index++ {
			refs = append(refs, pull(index))
		}
		if _, err := provider.Fetch(ctx, refs); err == nil || err.Error() != "cancelled" {
			t.Fatalf("during %v: error = %v", during, err)
		}
		if len(gh.recorded()) != 2 {
			t.Fatalf("during %v: calls %d", during, len(gh.recorded()))
		}
	}
}

func TestFetchRejectsUnsafeReferencesBeforeRequesting(t *testing.T) {
	cases := []([]forge.ChangeRequestRef){
		append(func() []forge.ChangeRequestRef {
			refs := []forge.ChangeRequestRef{}
			for index := 1; index <= 8; index++ {
				refs = append(refs, pull(index))
			}
			unsafe := demo
			unsafe.Owner = `oc"to`
			return append(refs, pull(9, unsafe))
		}(), []forge.ChangeRequestRef{}...),
		{pull(1), pull(2, func() forge.ForgeRepository { unsafe := enterprise; unsafe.Owner = `te"am`; return unsafe }())},
	}
	for _, refs := range cases {
		provider, gh := providerFor(func(args []string, _ *string) (GhOutput, error) { return outputOf(""), nil })
		if _, err := provider.Fetch(context.Background(), refs); err == nil || !strings.Contains(err.Error(), "invalid repository") {
			t.Fatalf("error = %v", err)
		}
		if len(gh.recorded()) != 0 {
			t.Fatal("no request may be sent")
		}
	}
}

func TestFindByHeadPassesVariables(t *testing.T) {
	provider, gh := providerFor(func([]string, *string) (GhOutput, error) {
		return outputOf(map[string]any{"data": map[string]any{"repository": map[string]any{
			"defaultBranchRef": map[string]any{"name": "master"},
			"pullRequests":     map[string]any{"nodes": []any{map[string]any{"number": 5, "isCrossRepository": false}}}}}}), nil
	})
	refs, err := provider.FindByHead(context.Background(), demo, "topic")
	if err != nil || !reflect.DeepEqual(refs, []forge.ChangeRequestRef{pull(5)}) {
		t.Fatalf("refs = %v err = %v", refs, err)
	}
	calls := gh.recorded()
	if len(calls) != 1 || !reflect.DeepEqual(calls[0].args[:4], []string{"api", "graphql", "--hostname", "github.com"}) ||
		!reflect.DeepEqual(calls[0].args[6:], []string{"-f", "owner=octo", "-f", "name=demo", "-f", "branch=topic"}) {
		t.Fatalf("call = %v", calls[0].args)
	}
}

func TestFindByHeadReportsDiagnostics(t *testing.T) {
	provider, _ := providerFor(func([]string, *string) (GhOutput, error) {
		return GhOutput{ExitCode: 1, Stderr: "HTTP 502"}, nil
	})
	if _, err := provider.FindByHead(context.Background(), demo, "topic"); err == nil ||
		err.Error() != "forge-github: head branch lookup failed: HTTP 502" {
		t.Fatalf("error = %v", err)
	}
	provider, _ = providerFor(func([]string, *string) (GhOutput, error) { return GhOutput{ExitCode: 2}, nil })
	if _, err := provider.FindByHead(context.Background(), demo, "topic"); err == nil ||
		err.Error() != "forge-github: head branch lookup failed: gh exited with 2" {
		t.Fatalf("error = %v", err)
	}
}

func TestReadiness(t *testing.T) {
	provider, gh := providerFor(func([]string, *string) (GhOutput, error) {
		return GhOutput{ExitCode: 0, Stdout: "Logged in to github.com"}, nil
	})
	ready, err := provider.Readiness(context.Background(), "github.com")
	if err != nil || ready.State != forge.ReadinessReady || ready.Message != nil || ready.SignIn != nil {
		t.Fatalf("ready = %+v err = %v", ready, err)
	}
	if !reflect.DeepEqual(gh.recorded()[0].args, []string{"auth", "status", "--hostname", "github.com"}) {
		t.Fatalf("call = %v", gh.recorded()[0].args)
	}
	provider, _ = providerFor(func([]string, *string) (GhOutput, error) {
		return GhOutput{ExitCode: 1, Stderr: "You are not logged into any GitHub hosts.\nRun gh auth login"}, nil
	})
	notSignedIn, _ := provider.Readiness(context.Background(), "github.com")
	if notSignedIn.State != forge.ReadinessUnauthenticated ||
		notSignedIn.Message == nil || *notSignedIn.Message != "You are not logged into any GitHub hosts." ||
		notSignedIn.SignIn == nil || notSignedIn.SignIn.Command != "gh auth login --hostname github.com" {
		t.Fatalf("unauthenticated = %+v", notSignedIn)
	}
	provider, _ = providerFor(func([]string, *string) (GhOutput, error) {
		return GhOutput{ExitCode: 1, Stdout: "github.com\n  X Failed to log in"}, nil
	})
	fromStdout, _ := provider.Readiness(context.Background(), "github.com")
	if fromStdout.Message == nil || *fromStdout.Message != "github.com" {
		t.Fatalf("stdout message = %+v", fromStdout)
	}
	provider, _ = providerFor(func([]string, *string) (GhOutput, error) { return GhOutput{ExitCode: 1}, nil })
	fallback, _ := provider.Readiness(context.Background(), "github.com")
	if fallback.Message == nil || *fallback.Message != "gh is not signed in to github.com" {
		t.Fatalf("fallback = %+v", fallback)
	}
}

func TestReadinessUnavailableAndDefects(t *testing.T) {
	provider, _ := providerFor(func([]string, *string) (GhOutput, error) {
		return GhOutput{}, &GhUnavailableError{"gh could not start: spawn gh ENOENT"}
	})
	unavailable, err := provider.Readiness(context.Background(), "github.com")
	if err != nil || unavailable.State != forge.ReadinessUnavailable || unavailable.Message == nil ||
		*unavailable.Message != "gh could not start: spawn gh ENOENT" {
		t.Fatalf("unavailable = %+v err = %v", unavailable, err)
	}
	provider, _ = providerFor(func([]string, *string) (GhOutput, error) { return GhOutput{}, errors.New("timed out") })
	if _, err := provider.Readiness(context.Background(), "github.com"); err == nil || err.Error() != "timed out" {
		t.Fatalf("error = %v", err)
	}
}

func TestActionsMarkReadyAndMerge(t *testing.T) {
	provider, gh := providerFor(func([]string, *string) (GhOutput, error) { return outputOf(""), nil })
	if failure, err := provider.MarkReady(context.Background(), pull(7, enterprise)); failure != nil || err != nil {
		t.Fatalf("markReady = %+v %v", failure, err)
	}
	if !reflect.DeepEqual(gh.recorded()[0].args, []string{"pr", "ready", "7", "--repo", "ghe.corp.example/team/svc"}) {
		t.Fatalf("call = %v", gh.recorded()[0].args)
	}
	head := rep("c", 40)
	provider, gh = providerFor(func([]string, *string) (GhOutput, error) {
		return outputOf(map[string]any{"sha": rep("d", 40), "merged": true, "message": "Pull Request successfully merged"}), nil
	})
	if failure, err := provider.Merge(context.Background(), pull(7), forge.MergeRequest{Method: forge.MergeMethodSquash, HeadSha: head}); failure != nil || err != nil {
		t.Fatalf("merge = %+v %v", failure, err)
	}
	want := []string{"api", "--hostname", "github.com", "--method", "PUT", "repos/octo/demo/pulls/7/merge",
		"-f", "merge_method=squash", "-f", "sha=" + head}
	if !reflect.DeepEqual(gh.recorded()[0].args, want) {
		t.Fatalf("call = %v", gh.recorded()[0].args)
	}
}

func TestMergeRefusals(t *testing.T) {
	cases := []struct {
		body    any
		stderr  string
		failure forge.ForgeActionFailure
	}{
		{map[string]any{"message": "Head branch was modified. Review and try the merge again."},
			"gh: Head branch was modified. Review and try the merge again. (HTTP 409)",
			forge.ForgeActionFailure{Code: forge.ActionStale, Message: "Head branch was modified. Review and try the merge again."}},
		{map[string]any{"message": "Pull Request is not mergeable"}, "gh: Pull Request is not mergeable (HTTP 405)",
			forge.ForgeActionFailure{Code: forge.ActionFailed, Message: "Pull Request is not mergeable"}},
		{map[string]any{"message": "Bad credentials"}, "gh: Bad credentials (HTTP 401)",
			forge.ForgeActionFailure{Code: forge.ActionUnauthenticated, Message: "Bad credentials"}},
		{map[string]any{"errors": []any{}}, "gh: Validation Failed (HTTP 422)",
			forge.ForgeActionFailure{Code: forge.ActionFailed, Message: "gh: Validation Failed (HTTP 422)"}},
		{map[string]any{"message": " "}, "gh: Not Found (HTTP 404)",
			forge.ForgeActionFailure{Code: forge.ActionFailed, Message: "gh: Not Found (HTTP 404)"}},
		{"", "",
			forge.ForgeActionFailure{Code: forge.ActionFailed, Message: "gh exited with 1"}},
	}
	head := rep("c", 40)
	for _, entry := range cases {
		provider, _ := providerFor(func([]string, *string) (GhOutput, error) {
			return failureOutput(entry.body, 1, entry.stderr), nil
		})
		failure, err := provider.Merge(context.Background(), pull(7), forge.MergeRequest{Method: forge.MergeMethodMerge, HeadSha: head})
		if err != nil || failure == nil || !reflect.DeepEqual(*failure, entry.failure) {
			t.Fatalf("%+v: %+v %v", entry.failure, failure, err)
		}
	}
}

func TestMarkReadyRefusals(t *testing.T) {
	provider, _ := providerFor(func([]string, *string) (GhOutput, error) {
		return GhOutput{ExitCode: 1, Stderr: "\nGraphQL: Resource not accessible by integration (markPullRequestReadyForReview)\n"}, nil
	})
	failure, _ := provider.MarkReady(context.Background(), pull(7))
	if failure == nil || failure.Code != forge.ActionFailed ||
		failure.Message != "GraphQL: Resource not accessible by integration (markPullRequestReadyForReview)" {
		t.Fatalf("failure = %+v", failure)
	}
	provider, _ = providerFor(func([]string, *string) (GhOutput, error) {
		return GhOutput{ExitCode: 4, Stderr: "To get started with GitHub CLI, please run:  gh auth login"}, nil
	})
	failure, _ = provider.MarkReady(context.Background(), pull(7))
	if failure == nil || failure.Code != forge.ActionUnauthenticated ||
		failure.Message != "To get started with GitHub CLI, please run:  gh auth login" {
		t.Fatalf("failure = %+v", failure)
	}
}

func TestActionsReportUnavailableAndDefects(t *testing.T) {
	provider, _ := providerFor(func([]string, *string) (GhOutput, error) {
		return GhOutput{}, &GhUnavailableError{"gh could not start: spawn gh ENOENT"}
	})
	failure, err := provider.MarkReady(context.Background(), pull(7))
	if err != nil || failure == nil || failure.Code != forge.ActionFailed ||
		failure.Message != "gh could not start: spawn gh ENOENT" {
		t.Fatalf("failure = %+v err = %v", failure, err)
	}
	provider, _ = providerFor(func([]string, *string) (GhOutput, error) { return GhOutput{}, errors.New("aborted") })
	if _, err := provider.Merge(context.Background(), pull(7), forge.MergeRequest{Method: forge.MergeMethodRebase, HeadSha: rep("c", 40)}); err == nil ||
		err.Error() != "aborted" {
		t.Fatalf("error = %v", err)
	}
}

func TestActionsRefuseUnsafeParts(t *testing.T) {
	provider, gh := providerFor(func([]string, *string) (GhOutput, error) { return outputOf(""), nil })
	head := rep("c", 40)
	unsafe := demo
	unsafe.Owner = "oc/to"
	if _, err := provider.MarkReady(context.Background(), pull(7, unsafe)); err == nil ||
		err.Error() != `forge-github: invalid repository "oc/to/demo"` {
		t.Fatalf("error = %v", err)
	}
	if _, err := provider.Merge(context.Background(), pull(0), forge.MergeRequest{Method: forge.MergeMethodMerge, HeadSha: head}); err == nil {
		t.Fatal("invalid number must be refused")
	}
	if _, err := provider.Merge(context.Background(), pull(7), forge.MergeRequest{Method: forge.MergeMethodMerge, HeadSha: "HEAD"}); err == nil ||
		err.Error() != `forge-github: invalid head commit "HEAD"` {
		t.Fatalf("error = %v", err)
	}
	if failure, err := provider.Merge(context.Background(), pull(7), forge.MergeRequest{Method: forge.MergeMethodMerge, HeadSha: rep("e", 64)}); failure != nil || err != nil {
		t.Fatalf("64-digit commit = %+v %v", failure, err)
	}
	if len(gh.recorded()) != 1 {
		t.Fatalf("calls = %d", len(gh.recorded()))
	}
}

// pinnedGh answers the pull request commit read with commits, and every other
// command with other.
func pinnedGh(commits PullRequestCommits, other func(args []string) GhOutput) func(args []string, input *string) (GhOutput, error) {
	return func(args []string, _ *string) (GhOutput, error) {
		if !argsHas(args, "query="+pullRequestCommitsQuery) {
			return other(args), nil
		}
		return outputOf(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
			"headRefOid": commits.Head, "baseRefOid": commits.Base}}}}), nil
	}
}

func TestDiffReadsComparisonFromRecordedBase(t *testing.T) {
	head, base := rep("c", 40), rep("b", 40)
	provider, gh := providerFor(pinnedGh(PullRequestCommits{Head: head, Base: base}, func([]string) GhOutput {
		return GhOutput{Stdout: "diff --git a/x b/x\n"}
	}))
	result := provider.Diff(context.Background(), pull(7, enterprise), head, nil)
	if result.Failure != nil || result.Value != "diff --git a/x b/x\n" {
		t.Fatalf("result = %+v", result)
	}
	calls := gh.recorded()
	if len(calls) != 2 {
		t.Fatalf("calls = %d", len(calls))
	}
	if !reflect.DeepEqual(calls[0].args, []string{"api", "graphql", "--hostname", "ghe.corp.example",
		"-f", "query=" + pullRequestCommitsQuery, "-f", "owner=team", "-f", "name=svc", "-F", "number=7"}) {
		t.Fatalf("commit read = %v", calls[0].args)
	}
	if !reflect.DeepEqual(calls[1].args, []string{"api", "--hostname", "ghe.corp.example", "--allow-escape-sequences",
		"-H", "Accept: application/vnd.github.diff", "repos/team/svc/compare/" + base + "..." + head}) {
		t.Fatalf("compare = %v", calls[1].args)
	}
}

func TestDiffComparesHeadWithoutRegardToCase(t *testing.T) {
	head, base := rep("c", 40), rep("b", 40)
	provider, gh := providerFor(pinnedGh(PullRequestCommits{Head: head, Base: base}, func([]string) GhOutput {
		return GhOutput{Stdout: "diff\n"}
	}))
	if result := provider.Diff(context.Background(), pull(7), upper(head), nil); result.Failure != nil {
		t.Fatalf("result = %+v", result)
	}
	calls := gh.recorded()
	if got := calls[len(calls)-1].args[len(calls[len(calls)-1].args)-1]; got != "repos/octo/demo/compare/"+base+"..."+upper(head) {
		t.Fatalf("compare target = %s", got)
	}
}

// upper upper-cases ASCII letters.
func upper(value string) string {
	out := []byte(value)
	for index := range out {
		if out[index] >= 'a' && out[index] <= 'z' {
			out[index] -= 'a' - 'A'
		}
	}
	return string(out)
}

func TestDiffStartsComparisonFromRecordedBase(t *testing.T) {
	head, base := rep("c", 40), rep("b", 40)
	confirmed := make(chan struct{})
	release := make(chan struct{})
	started := make(chan struct{}, 2)
	provider, gh := providerFor(func(args []string, _ *string) (GhOutput, error) {
		if argsHas(args, "query="+pullRequestCommitsQuery) {
			started <- struct{}{}
			<-confirmed
			return outputOf(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
				"headRefOid": head, "baseRefOid": upper(base)}}}}), nil
		}
		started <- struct{}{}
		<-release
		return GhOutput{Stdout: "diff --git a/x b/x\n"}, nil
	})
	go func() {
		<-started
		<-started
		close(release)
		close(confirmed)
	}()
	result := provider.Diff(context.Background(), pull(7), head, &base)
	if result.Failure != nil || result.Value != "diff --git a/x b/x\n" {
		t.Fatalf("result = %+v", result)
	}
	if len(gh.recorded()) != 2 {
		t.Fatalf("calls = %d", len(gh.recorded()))
	}
}

func TestDiffReportsStaleHeadWithoutReadingComparison(t *testing.T) {
	head, pushed, base := rep("c", 40), rep("d", 40), rep("b", 40)
	provider, gh := providerFor(pinnedGh(PullRequestCommits{Head: pushed, Base: base}, func([]string) GhOutput { return GhOutput{} }))
	result := provider.Diff(context.Background(), pull(7), head, nil)
	if result.Failure == nil || result.Failure.Code != forge.FailureStale ||
		result.Failure.Message != "the pull request head moved from "+head+" to "+pushed {
		t.Fatalf("result = %+v", result)
	}
	if len(gh.recorded()) != 1 {
		t.Fatalf("calls = %d", len(gh.recorded()))
	}
}

func TestDiffReportsCommitReadFailures(t *testing.T) {
	head := rep("c", 40)
	cases := []struct {
		output  GhOutput
		failure forge.ForgeFailure
	}{
		{failureOutput(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": nil}},
			"errors": []any{map[string]any{"type": "NOT_FOUND", "message": "Could not resolve"}}}, 1,
			"gh: Could not resolve to a PullRequest with the number of 7."),
			forge.ForgeFailure{Code: forge.FailureNotFound, Message: "gh: Could not resolve to a PullRequest with the number of 7."}},
		{failureOutput(map[string]any{"message": "Server Error"}, 1, "gh: Server Error (HTTP 502)"),
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "Server Error"}},
		{outputOf(map[string]any{"data": map[string]any{"repository": map[string]any{}}}),
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitHub response to the pull request commit read"}},
		{outputOf(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
			"headRefOid": head, "baseRefOid": "main"}}}}),
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitHub response to the pull request commit read"}},
	}
	for _, entry := range cases {
		provider, gh := providerFor(func(args []string, _ *string) (GhOutput, error) {
			if argsHas(args, "query="+pullRequestCommitsQuery) {
				return entry.output, nil
			}
			return GhOutput{Stdout: "diff\n"}, nil
		})
		result := provider.Diff(context.Background(), pull(7), head, nil)
		if result.Failure == nil || !reflect.DeepEqual(*result.Failure, entry.failure) {
			t.Fatalf("%+v: %+v", entry.failure, result)
		}
		if len(gh.recorded()) != 1 {
			t.Fatalf("calls = %d", len(gh.recorded()))
		}
	}
}

func TestDiffRepeatsReadForOlderGh(t *testing.T) {
	head, base := rep("c", 40), rep("b", 40)
	provider, gh := providerFor(pinnedGh(PullRequestCommits{Head: head, Base: base}, func(args []string) GhOutput {
		if argsHas(args, allowEscapes) {
			return GhOutput{ExitCode: 1, Stderr: "unknown flag: --allow-escape-sequences\n\nUsage:  gh api <endpoint> [flags]\n"}
		}
		return GhOutput{Stdout: "diff --git a/x b/x\n"}
	}))
	result := provider.Diff(context.Background(), pull(7), head, nil)
	if result.Failure != nil || result.Value != "diff --git a/x b/x\n" {
		t.Fatalf("result = %+v", result)
	}
	flags := []bool{}
	for _, call := range gh.recorded() {
		flags = append(flags, argsHas(call.args, allowEscapes))
	}
	if !reflect.DeepEqual(flags, []bool{false, true, false}) {
		t.Fatalf("flags = %v", flags)
	}
}

func TestDiffRefusesUnsafeCommits(t *testing.T) {
	provider, gh := providerFor(func([]string, *string) (GhOutput, error) { return outputOf(""), nil })
	head := rep("c", 40)
	if result := provider.Diff(context.Background(), pull(7), "HEAD", nil); result.Failure == nil ||
		result.Failure.Message != `forge-github: invalid head commit "HEAD"` {
		t.Fatalf("head = %+v", result)
	}
	bad := "HEAD~1"
	if result := provider.Diff(context.Background(), pull(7), head, &bad); result.Failure == nil ||
		result.Failure.Message != `forge-github: invalid base commit "HEAD~1"` {
		t.Fatalf("base = %+v", result)
	}
	if len(gh.recorded()) != 0 {
		t.Fatal("no request may be sent")
	}
}

func TestFileTextAndURL(t *testing.T) {
	head := rep("c", 40)
	provider, gh := providerFor(func([]string, *string) (GhOutput, error) { return GhOutput{Stdout: "line\n"}, nil })
	result := provider.FileText(context.Background(), pull(7), head, "docs/中文 notes/#1.md")
	if result.Failure != nil || result.Value != "line\n" {
		t.Fatalf("result = %+v", result)
	}
	want := []string{"api", "--hostname", "github.com", "-H", "Accept: application/vnd.github.raw+json",
		"repos/octo/demo/contents/docs/%E4%B8%AD%E6%96%87%20notes/%231.md?ref=" + head}
	if !reflect.DeepEqual(gh.recorded()[0].args, want) {
		t.Fatalf("call = %v", gh.recorded()[0].args)
	}
	if got := provider.FileURL(pull(7), head, "src/a b.ts"); got != "https://github.com/octo/demo/blob/"+head+"/src/a%20b.ts" {
		t.Fatalf("file URL = %s", got)
	}
}

func TestReadRefusals(t *testing.T) {
	head := rep("c", 40)
	cases := []struct {
		body    any
		stderr  string
		failure forge.ForgeFailure
	}{
		{"", "GraphQL: Could not resolve to a PullRequest with the number of 7. (repository.pullRequest)",
			forge.ForgeFailure{Code: forge.FailureNotFound, Message: "GraphQL: Could not resolve to a PullRequest with the number of 7. (repository.pullRequest)"}},
		{map[string]any{"message": "Not Found"}, "gh: Not Found (HTTP 404)",
			forge.ForgeFailure{Code: forge.FailureNotFound, Message: "Not Found"}},
		{map[string]any{"message": "Sorry, the diff exceeded the maximum number of files (300). Consider using 'List pull requests files' API or locally cloning the repository instead.",
			"errors": []any{map[string]any{"resource": "PullRequest", "field": "diff", "code": "too_large"}}, "status": "406"},
			"gh: Sorry, the diff exceeded the maximum number of files (300). Consider using 'List pull requests files' API or locally cloning the repository instead. (HTTP 406)",
			forge.ForgeFailure{Code: forge.FailureTooLarge, Message: "Sorry, the diff exceeded the maximum number of files (300). Consider using 'List pull requests files' API or locally cloning the repository instead."}},
		{map[string]any{"message": "Not Acceptable"}, "gh: Not Acceptable (HTTP 406)",
			forge.ForgeFailure{Code: forge.FailureTooLarge, Message: "Not Acceptable"}},
		{map[string]any{"message": "This API returns blobs up to 1 MB in size. The requested blob is too large to fetch via the API.",
			"errors": []any{map[string]any{"resource": "Blob", "field": "data", "code": "too_large"}}},
			"gh: This API returns blobs up to 1 MB in size. The requested blob is too large to fetch via the API. (HTTP 403)",
			forge.ForgeFailure{Code: forge.FailureTooLarge, Message: "This API returns blobs up to 1 MB in size. The requested blob is too large to fetch via the API."}},
		{map[string]any{"message": "Server Error"}, "gh: Server Error (HTTP 502)",
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "Server Error"}},
		{"", "To get started with GitHub CLI, please run:  gh auth login",
			forge.ForgeFailure{Code: forge.FailureUnauthenticated, Message: "To get started with GitHub CLI, please run:  gh auth login"}},
		{"", "", forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "gh exited with 1"}},
	}
	for _, entry := range cases {
		provider, _ := providerFor(pinnedGh(PullRequestCommits{Head: head, Base: rep("b", 40)}, func([]string) GhOutput {
			return failureOutput(entry.body, 1, entry.stderr)
		}))
		result := provider.Diff(context.Background(), pull(7), head, nil)
		if result.Failure == nil || !reflect.DeepEqual(*result.Failure, entry.failure) {
			t.Fatalf("%+v: %+v", entry.failure, result)
		}
	}
}

func TestReadReportsUnavailableAndDefects(t *testing.T) {
	head := rep("c", 40)
	provider, _ := providerFor(func([]string, *string) (GhOutput, error) {
		return GhOutput{}, &GhUnavailableError{"gh could not start: spawn gh ENOENT"}
	})
	if result := provider.Diff(context.Background(), pull(7), head, nil); result.Failure == nil ||
		result.Failure.Code != forge.FailureUnavailable || result.Failure.Message != "gh could not start: spawn gh ENOENT" {
		t.Fatalf("result = %+v", result)
	}
	provider, _ = providerFor(func([]string, *string) (GhOutput, error) { return GhOutput{}, errors.New("aborted") })
	if result := provider.FileText(context.Background(), pull(7), head, "a"); result.Failure == nil ||
		result.Failure.Message != "aborted" {
		t.Fatalf("result = %+v", result)
	}
	if result := provider.FileText(context.Background(), pull(7), "main", "a"); result.Failure == nil ||
		result.Failure.Message != `forge-github: invalid commit "main"` {
		t.Fatalf("result = %+v", result)
	}
	provider, _ = providerFor(func([]string, *string) (GhOutput, error) {
		return GhOutput{}, &GhOutputLimitError{"gh api output exceeds maxOutputBytes"}
	})
	if result := provider.FileText(context.Background(), pull(7), head, "a"); result.Failure == nil ||
		result.Failure.Code != forge.FailureTooLarge {
		t.Fatalf("result = %+v", result)
	}
	provider, _ = providerFor(func([]string, *string) (GhOutput, error) {
		return GhOutput{}, &GhTimeoutError{"gh api timed out after 30000ms"}
	})
	if result := provider.FileText(context.Background(), pull(7), head, "a"); result.Failure == nil ||
		result.Failure.Code != forge.FailureUnavailable {
		t.Fatalf("result = %+v", result)
	}
}

func TestCommitsListsAcrossPages(t *testing.T) {
	sha := func(n int) string { return strings.Repeat(itoa(n), 40)[:40] }
	node := func(n int, author any) map[string]any {
		parentNodes := []any{}
		if n != 1 {
			parentNodes = []any{map[string]any{"oid": sha(n - 1)}}
		}
		return map[string]any{"commit": map[string]any{"oid": sha(n), "messageHeadline": "commit " + itoa(n),
			"authoredDate": "2026-10-0" + itoa(n) + "T00:00:00Z", "author": author,
			"parents": map[string]any{"nodes": parentNodes}}}
	}
	page := func(nodes []any, next *string, head string, total int) GhOutput {
		info := map[string]any{"hasNextPage": next != nil, "endCursor": nil}
		if next != nil {
			info["endCursor"] = *next
		}
		return outputOf(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
			"headRefOid": head, "commits": map[string]any{"totalCount": total, "pageInfo": info, "nodes": nodes}}}}})
	}
	head := sha(3)
	provider, gh := providerFor(func(args []string, _ *string) (GhOutput, error) {
		if argsHas(args, "cursor=page-1") {
			return page([]any{node(3, map[string]any{"name": "Ann", "user": nil})}, nil, head, 3), nil
		}
		return page([]any{node(1, map[string]any{"name": "Octo Cat", "user": map[string]any{"login": "octo"}}), node(2, nil)}, strPtr("page-1"), head, 3), nil
	})
	result := provider.Commits(context.Background(), pull(7))
	if result.Failure != nil {
		t.Fatalf("result = %+v", result)
	}
	want := forge.ForgeCommitList{HeadSha: head, Truncated: false, Commits: []forge.ForgeCommit{
		{Sha: sha(1), Title: "commit 1", Author: strPtr("octo"), AuthoredAt: "2026-10-01T00:00:00Z"},
		{Sha: sha(2), Parent: strPtr(sha(1)), Title: "commit 2", AuthoredAt: "2026-10-02T00:00:00Z"},
		{Sha: sha(3), Parent: strPtr(sha(2)), Title: "commit 3", Author: strPtr("Ann"), AuthoredAt: "2026-10-03T00:00:00Z"},
	}}
	if !reflect.DeepEqual(result.Value, want) {
		t.Fatalf("commits = %+v", result.Value)
	}
	calls := gh.recorded()
	if !argsHas(calls[0].args, "first=100") || argsHas(calls[0].args, "cursor=page-1") || !argsHas(calls[1].args, "cursor=page-1") {
		t.Fatalf("calls = %v", calls)
	}
	bounded, _ := providerFor(func(args []string, _ *string) (GhOutput, error) {
		return page([]any{node(1, nil), node(2, nil)}, strPtr("page-1"), head, 3), nil
	})
	bounded.limits.MaxCommits = 2
	result = bounded.Commits(context.Background(), pull(7))
	if result.Failure != nil || !result.Value.Truncated || len(result.Value.Commits) != 2 {
		t.Fatalf("bounded = %+v", result)
	}
}

func TestCommitsRefusesMovingPages(t *testing.T) {
	head := rep("f", 40)
	node := map[string]any{"commit": map[string]any{"oid": rep("a", 40), "messageHeadline": "x",
		"authoredDate": "2026-10-01T00:00:00Z", "author": nil, "parents": map[string]any{"nodes": []any{}}}}
	page := func(next *string, headValue string, total int, nodes []any) GhOutput {
		info := map[string]any{"hasNextPage": next != nil, "endCursor": nil}
		if next != nil {
			info["endCursor"] = *next
		}
		return outputOf(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
			"headRefOid": headValue, "commits": map[string]any{"totalCount": total, "pageInfo": info, "nodes": nodes}}}}})
	}
	cases := []struct {
		first  GhOutput
		second GhOutput
		code   forge.FailureCode
		msg    string
	}{
		{page(strPtr("page-1"), head, 3, []any{node}), page(nil, rep("e", 40), 3, []any{node}), forge.FailureUnavailable,
			"The pull request head changed while its commits were read"},
		{page(strPtr("page-1"), head, 3, []any{node}), page(nil, head, 4, []any{node}), forge.FailureUnavailable,
			"The pull request head changed while its commits were read"},
		{page(strPtr("page-1"), head, 3, []any{node}), page(strPtr("page-1"), head, 3, []any{}), forge.FailureUnavailable,
			"GitHub commit pagination did not advance"},
	}
	for _, entry := range cases {
		var calls int
		provider, _ := providerFor(func(args []string, _ *string) (GhOutput, error) {
			calls++
			if argsHas(args, "cursor=page-1") {
				return entry.second, nil
			}
			return entry.first, nil
		})
		result := provider.Commits(context.Background(), pull(7))
		if result.Failure == nil || result.Failure.Code != entry.code || result.Failure.Message != entry.msg {
			t.Fatalf("%s: %+v", entry.msg, result)
		}
	}
	endless, _ := providerFor(func([]string, *string) (GhOutput, error) {
		return page(nil, head, 3, []any{node}), nil
	})
	// A page that claims another page without a cursor ends the listing.
	provider, _ := providerFor(func([]string, *string) (GhOutput, error) {
		return outputOf(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
			"headRefOid": head, "commits": map[string]any{"totalCount": 3,
				"pageInfo": map[string]any{"hasNextPage": true, "endCursor": nil}, "nodes": []any{node}}}}}}), nil
	})
	result := provider.Commits(context.Background(), pull(7))
	if result.Failure == nil || result.Failure.Message != "GitHub commit pagination did not advance" {
		t.Fatalf("endless = %+v", result)
	}
	_ = endless
}

func TestCommitsReportsMissingAndUnexpected(t *testing.T) {
	cases := []struct {
		body    any
		failure forge.ForgeFailure
	}{
		{map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": nil}}},
			forge.ForgeFailure{Code: forge.FailureNotFound, Message: "pull request 7 was not found"}},
		{map[string]any{"data": map[string]any{"repository": nil}},
			forge.ForgeFailure{Code: forge.FailureNotFound, Message: "pull request 7 was not found"}},
		{map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{"headRefOid": 1}}}},
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitHub response to the commit listing"}},
		{map[string]any{"errors": []any{map[string]any{"type": "FORBIDDEN", "message": "Resource not accessible"}}},
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "Resource not accessible"}},
	}
	for _, entry := range cases {
		provider, _ := providerFor(func([]string, *string) (GhOutput, error) { return outputOf(entry.body), nil })
		result := provider.Commits(context.Background(), pull(7))
		if result.Failure == nil || !reflect.DeepEqual(*result.Failure, entry.failure) {
			t.Fatalf("%+v: %+v", entry.failure, result)
		}
	}
	provider, _ := providerFor(func([]string, *string) (GhOutput, error) { return GhOutput{Stdout: "not json"}, nil })
	result := provider.Commits(context.Background(), pull(7))
	if result.Failure == nil || result.Failure.Message != "unexpected GitHub response" {
		t.Fatalf("not json = %+v", result)
	}
}

func TestCompareReadsDiff(t *testing.T) {
	first, third := rep("1", 40), rep("3", 40)
	provider, gh := providerFor(func([]string, *string) (GhOutput, error) { return GhOutput{Stdout: "diff --git a/x b/x\n"}, nil })
	result := provider.Compare(context.Background(), pull(7, enterprise), first, third)
	if result.Failure != nil || result.Value != "diff --git a/x b/x\n" {
		t.Fatalf("result = %+v", result)
	}
	want := []string{"api", "--hostname", "ghe.corp.example", "--allow-escape-sequences",
		"-H", "Accept: application/vnd.github.diff", "repos/team/svc/compare/" + first + "..." + third}
	if !reflect.DeepEqual(gh.recorded()[0].args, want) {
		t.Fatalf("call = %v", gh.recorded()[0].args)
	}
	provider, _ = providerFor(func([]string, *string) (GhOutput, error) {
		return failureOutput(map[string]any{"message": "Sorry, this diff is taking too long to generate."}, 1,
			"gh: Sorry, this diff is taking too long to generate. (HTTP 406)"), nil
	})
	result = provider.Compare(context.Background(), pull(7), first, third)
	if result.Failure == nil || result.Failure.Code != forge.FailureTooLarge ||
		result.Failure.Message != "Sorry, this diff is taking too long to generate." {
		t.Fatalf("refused = %+v", result)
	}
	if result := provider.Compare(context.Background(), pull(7), "main", third); result.Failure == nil ||
		result.Failure.Message != `forge-github: invalid commit "main"` {
		t.Fatalf("unsafe base = %+v", result)
	}
	if result := provider.Compare(context.Background(), pull(7), first, "HEAD~1"); result.Failure == nil ||
		result.Failure.Message != `forge-github: invalid commit "HEAD~1"` {
		t.Fatalf("unsafe head = %+v", result)
	}
}

func TestMergeBaseReadsSecondPage(t *testing.T) {
	base, head := rep("b", 40), rep("c", 40)
	provider, gh := providerFor(func([]string, *string) (GhOutput, error) {
		return GhOutput{Stdout: strings.ToUpper(rep("a", 40)) + "\n"}, nil
	})
	result := provider.MergeBase(context.Background(), pull(7, enterprise), base, head)
	if result.Failure != nil || result.Value != rep("a", 40) {
		t.Fatalf("result = %+v", result)
	}
	want := []string{"api", "--hostname", "ghe.corp.example", "--jq", ".merge_base_commit.sha",
		"repos/team/svc/compare/" + base + "..." + head + "?page=2&per_page=1"}
	if !reflect.DeepEqual(gh.recorded()[0].args, want) {
		t.Fatalf("call = %v", gh.recorded()[0].args)
	}
	provider, _ = providerFor(func([]string, *string) (GhOutput, error) {
		return GhOutput{ExitCode: 1, Stderr: "gh: No common ancestor (HTTP 404)"}, nil
	})
	if result := provider.MergeBase(context.Background(), pull(7), base, head); result.Failure == nil ||
		result.Failure.Code != forge.FailureNotFound {
		t.Fatalf("refused = %+v", result)
	}
	provider, _ = providerFor(func([]string, *string) (GhOutput, error) { return GhOutput{Stdout: "null\n"}, nil })
	if result := provider.MergeBase(context.Background(), pull(7), base, head); result.Failure == nil ||
		result.Failure.Message != "unexpected GitHub response to the merge base read" {
		t.Fatalf("null = %+v", result)
	}
	if result := provider.MergeBase(context.Background(), pull(7), "main", head); result.Failure == nil ||
		result.Failure.Message != `forge-github: invalid commit "main"` {
		t.Fatalf("unsafe = %+v", result)
	}
}

func TestDiffCancelsEarlyComparisonWhenTheHeadMoved(t *testing.T) {
	head, pushed, base := rep("c", 40), rep("e", 40), rep("b", 40)
	cancelled := make(chan struct{}, 1)
	provider := NewGitHubProvider(func(ctx context.Context, args []string, input *string) (GhOutput, error) {
		if argsHas(args, "query="+pullRequestCommitsQuery) {
			return outputOf(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
				"headRefOid": pushed, "baseRefOid": base}}}}), nil
		}
		// The early comparison runs until the provider cancels it.
		<-ctx.Done()
		cancelled <- struct{}{}
		return GhOutput{}, context.Cause(ctx)
	}, []string{"github.com"}, defaultLimits())
	result := provider.Diff(context.Background(), pull(7), head, &base)
	if result.Failure == nil || result.Failure.Code != forge.FailureStale ||
		result.Failure.Message != "the pull request head moved from "+head+" to "+pushed {
		t.Fatalf("result = %+v", result)
	}
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("the early comparison was not cancelled")
	}
}
