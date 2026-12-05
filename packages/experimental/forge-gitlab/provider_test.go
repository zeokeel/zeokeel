// Port of DSH tests/provider.spec.ts.

package forgegitlab

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

var providerContext = context.Background()

// providerLimits are the bounds of the provider tests.
var providerLimits = GitLabLimits{
	MaxOutputBytes: 8_000_000, MaxReviewThreads: 1000, MaxCommits: 250, StatusBatchSize: 2,
	MaxConcurrentRequests: 2, MaxCachedVersionBytes: 1_000_000,
}

// providerOf builds a provider over a scripted `glab`.
func providerOf(t *testing.T, answer func(path string, call glabCall) (GlabOutput, error),
	overrides ...GitLabLimits) (*GitLabProvider, *fakeGlab) {
	t.Helper()
	limits := providerLimits
	for _, override := range overrides {
		limits = override
	}
	glab := newFakeGlab(answer)
	return NewGitLabProvider(glab.run, []string{host, "GitLab.com", "gitlab.com"}, limits), glab
}

// statusAnswerFor gives merge request iid its node, null for a missing project or
// merge request, and names viewer as the signed-in user when given.
func statusAnswerFor(t *testing.T, call glabCall, nodes map[string]any, viewer *string) GlabOutput {
	t.Helper()
	data := map[string]any{}
	if viewer != nil {
		data["currentUser"] = map[string]any{"username": *viewer}
	}
	for name, value := range sentBodyOf(t, call).Variables {
		if len(name) == 0 || name[0] != 'i' {
			continue
		}
		iid, ok := value.(string)
		if !ok {
			continue
		}
		node, present := nodes[iid]
		if !present {
			data["m"+name[1:]] = map[string]any{"mergeRequestsFfOnlyEnabled": false, "mergeRequest": nil}
			continue
		}
		data["m"+name[1:]] = node
	}
	return jsonOutput(map[string]any{"data": data})
}

// statusProject is the project of a status answer with one merge request node.
func statusProject(node any, fastForwardOnly bool) map[string]any {
	return map[string]any{"mergeRequestsFfOnlyEnabled": fastForwardOnly, "mergeRequest": node}
}

// noIssues answers a closing issue read with an empty list.
func noIssues() GlabOutput { return jsonOutput([]any{}) }

// sortQueries orders status queries by their first alias.
func sortQueries(queries []map[string]any) {
	for index := 1; index < len(queries); index++ {
		for cursor := index; cursor > 0 && jsIntOf(queries[cursor-1]["i0"]) > jsIntOf(queries[cursor]["i0"]); cursor-- {
			queries[cursor-1], queries[cursor] = queries[cursor], queries[cursor-1]
		}
	}
}

// jsIntOf reads one query variable as a number.
func jsIntOf(value any) int {
	text, ok := value.(string)
	if !ok {
		return 0
	}
	number := 0
	for index := 0; index < len(text); index++ {
		if text[index] < '0' || text[index] > '9' {
			return number
		}
		number = number*10 + int(text[index]-'0')
	}
	return number
}

// providerPipeline is a head pipeline the signed-in user may retry.
func providerPipeline(page map[string]any, statuses ...string) map[string]any {
	status := "SUCCESS"
	if len(statuses) > 0 {
		status = statuses[0]
	}
	return map[string]any{"id": pipelineID, "status": status, "userPermissions": map[string]any{"updatePipeline": true}, "jobs": page}
}

// jobsPageOf is one page of a pipeline's jobs.
func jobsPageOf(t *testing.T, names []string, next any) map[string]any {
	nodes := []any{}
	for _, name := range names {
		nodes = append(nodes, jsonValueFor(statusJobJSON(t, name, "SUCCESS")))
	}
	return map[string]any{"pageInfo": map[string]any{"hasNextPage": next != nil, "endCursor": next}, "nodes": nodes}
}

// statusJobJSON is one job's JSON.
func statusJobJSON(t *testing.T, name, status string) map[string]any {
	t.Helper()
	_ = t
	return map[string]any{"name": name, "status": status, "allowFailure": false, "stage": map[string]any{"name": "test"},
		"webPath": "/group/sub/app/-/jobs/" + name, "startedAt": "2026-11-10T08:01:00Z", "finishedAt": "2026-11-10T08:02:00Z"}
}

// jobsPageAnswer is one answer of JobsQuery: the head commit (nil for none) and
// one page of jobs.
func jobsPageAnswer(head *string, nodes []any, pageInfo map[string]any) GlabOutput {
	merge := map[string]any{"headPipeline": map[string]any{"jobs": map[string]any{"pageInfo": pageInfo, "nodes": nodes}}}
	if head == nil {
		merge["diffRefs"] = nil
	} else {
		merge["diffRefs"] = map[string]any{"headSha": *head}
	}
	return jsonOutput(map[string]any{"data": map[string]any{"project": map[string]any{"mergeRequest": merge}}})
}

// noPipelineAnswer is a JobsQuery answer whose merge request names no pipeline.
func noPipelineAnswer() GlabOutput {
	return jsonOutput(map[string]any{"data": map[string]any{"project": map[string]any{"mergeRequest": map[string]any{
		"diffRefs": nil, "headPipeline": nil}}}})
}

// reviewSideAnswer answers the review read's permission page, draft notes, and
// approvals, or reports false for another path.
func reviewSideAnswer(path string) (GlabOutput, bool) {
	switch {
	case path == "graphql":
		return jsonOutput(map[string]any{"data": map[string]any{"currentUser": map[string]any{"username": "lin", "avatarUrl": nil},
			"project": map[string]any{"mergeRequest": map[string]any{
				"userPermissions": map[string]any{"createNote": true}, "reviewers": map[string]any{"nodes": []any{}},
				"discussions": map[string]any{"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil}, "nodes": []any{}},
			}}}}), true
	case endsWith(path, "/draft_notes"):
		return jsonOutput([]any{}), true
	case endsWith(path, "/approvals"):
		return jsonOutput(map[string]any{"user_has_approved": false, "user_can_approve": true}), true
	}
	return GlabOutput{}, false
}

func TestProviderListsItsHostsOnceEachAndNamesGitLabMergeRequests(t *testing.T) {
	provider, _ := providerOf(t, func(string, glabCall) (GlabOutput, error) { return jsonOutput(map[string]any{}), nil })
	if !reflect.DeepEqual(provider.Hosts(), []string{host, "gitlab.com"}) {
		t.Errorf("hosts = %v", provider.Hosts())
	}
	if provider.Label() != "GitLab" || provider.ChangeRequestNoun() != forge.NounMergeRequest {
		t.Errorf("label = %q, noun = %q", provider.Label(), provider.ChangeRequestNoun())
	}
	if capability := provider.ViewerCapability(); !reflect.DeepEqual(capability.Hosts, []string{host, "gitlab.com"}) ||
		!reflect.DeepEqual(capability.Filters, []forge.ForgeViewerFilter{forge.ViewerReviewRequested, forge.ViewerAuthored, forge.ViewerInvolved}) ||
		capability.MaxItems != 100 {
		t.Errorf("capability = %+v", capability)
	}
}

func TestProviderServesRemotesAndMergeRequestURLs(t *testing.T) {
	provider, _ := providerOf(t, func(string, glabCall) (GlabOutput, error) { return jsonOutput(map[string]any{}), nil })
	if repository, ok := provider.MapRemote("git@" + host + ":group/sub/app.git"); !ok || repository != app {
		t.Errorf("MapRemote = %+v, %v", repository, ok)
	}
	if _, ok := provider.MapRemote("git@elsewhere.test:group/app.git"); ok {
		t.Error("MapRemote served another host")
	}
	if _, ok := provider.MapRemote("/local/repo"); ok {
		t.Error("MapRemote served a local path")
	}
	if ref, ok := provider.ChangeRequestFromURL("https://" + host + "/group/sub/app/-/merge_requests/6/diffs"); !ok || ref != merge(6) {
		t.Errorf("ChangeRequestFromURL = %+v, %v", ref, ok)
	}
	if _, ok := provider.ChangeRequestFromURL("https://elsewhere.test/group/app/-/merge_requests/6"); ok {
		t.Error("ChangeRequestFromURL served another host")
	}
	if _, ok := provider.ChangeRequestFromURL("https://github.com/octo/demo/pull/6"); ok {
		t.Error("ChangeRequestFromURL served a pull request")
	}
	if got := provider.ChangeRequestURL(merge(6)); got != "https://"+host+"/group/sub/app/-/merge_requests/6" {
		t.Errorf("ChangeRequestURL = %q", got)
	}
	if got := provider.FileURL(merge(6), repeated("a"), "docs/a b.md"); got != "https://"+host+"/group/sub/app/-/blob/"+repeated("a")+"/docs/a%20b.md" {
		t.Errorf("FileURL = %q", got)
	}
}

func TestProviderReadsMergeRequestsInBatches(t *testing.T) {
	provider, glab := providerOf(t, func(path string, call glabCall) (GlabOutput, error) {
		if path == "graphql" {
			return statusAnswerFor(t, call, map[string]any{
				"1": statusProject(jsonValueFor(mergeRequestNodeJSON(map[string]any{"iid": "1"})), false),
				"2": statusProject(jsonValueFor(mergeRequestNodeJSON(map[string]any{"iid": "2"})), true),
				"3": nil,
			}, nil), nil
		}
		return jsonOutput([]any{map[string]any{"iid": 9, "title": "Bug", "state": "opened",
			"web_url": "https://" + host + "/group/sub/app/-/issues/9"}}), nil
	})
	results, err := provider.Fetch(providerContext, []forge.ChangeRequestRef{
		merge(1), merge(2), merge(3), merge(4),
		merge(5, forge.ForgeRepository{Forge: "gitlab", Host: "elsewhere.test", Owner: "group/sub", Name: "app"}),
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	first := results[forge.ChangeRequestKeyOf(merge(1))]
	if first.Failure != nil || first.Value.State != forge.StateOpen ||
		!reflect.DeepEqual(first.Value.MergeMethods, []forge.MergeMethod{forge.MergeMethodMerge, forge.MergeMethodSquash}) ||
		len(first.Value.ClosingIssues) != 1 || first.Value.ClosingIssues[0].Number != 9 {
		t.Errorf("first = %+v", first)
	}
	second := results[forge.ChangeRequestKeyOf(merge(2))]
	if second.Failure != nil || !reflect.DeepEqual(second.Value.MergeMethods, []forge.MergeMethod{forge.MergeMethodRebase, forge.MergeMethodSquash}) {
		t.Errorf("second = %+v", second)
	}
	for _, entry := range []struct {
		ref  forge.ChangeRequestRef
		want forge.ForgeFailure
	}{
		{merge(3), forge.ForgeFailure{Code: forge.FailureNotFound, Message: "merge request 3 was not found"}},
		{merge(4), forge.ForgeFailure{Code: forge.FailureNotFound, Message: "merge request 4 was not found"}},
		{merge(5, forge.ForgeRepository{Forge: "gitlab", Host: "elsewhere.test", Owner: "group/sub", Name: "app"}),
			forge.ForgeFailure{Code: forge.FailureUnavailable,
				Message: "forge-gitlab does not serve elsewhere.test; add it to the provider's hosts setting"}},
	} {
		result := results[forge.ChangeRequestKeyOf(entry.ref)]
		if result.Failure == nil || *result.Failure != entry.want {
			t.Errorf("%+v = %+v", entry.ref, result)
		}
	}
	variables := [][]map[string]any{}
	paths := []string{}
	for _, call := range glab.recorded() {
		if contains(joinArgs(call.Args), "graphql") {
			variables = append(variables, nil)
			continue
		}
		paths = append(paths, lastArg(call))
	}
	queried := []map[string]any{}
	for _, call := range glab.recorded() {
		if contains(joinArgs(call.Args), "graphql") {
			queried = append(queried, sentBodyOf(t, call).Variables)
		}
	}
	wantQueries := []map[string]any{
		{"jobs": float64(50), "p0": "group/sub/app", "i0": "1", "p1": "group/sub/app", "i1": "2"},
		{"jobs": float64(50), "p0": "group/sub/app", "i0": "3", "p1": "group/sub/app", "i1": "4"},
	}
	// The queries of one poll run side by side, so their order varies.
	sortQueries(queried)
	if !reflect.DeepEqual(queried, wantQueries) {
		t.Errorf("queries = %v", queried)
	}
	for _, want := range []string{mrPath(1) + "/closes_issues?per_page=26", mrPath(2) + "/closes_issues?per_page=26"} {
		found := false
		for _, path := range paths {
			if path == want {
				found = true
			}
		}
		if !found {
			t.Errorf("no closing issue read for %q in %v", want, paths)
		}
	}
	_ = variables
}

func TestProviderHalvesABatchGitLabRefuses(t *testing.T) {
	provider, glab := providerOf(t, func(path string, call glabCall) (GlabOutput, error) {
		if path != "graphql" {
			return noIssues(), nil
		}
		count := 0
		for name := range sentBodyOf(t, call).Variables {
			if len(name) > 0 && name[0] == 'i' {
				count++
			}
		}
		if count > 1 {
			return failed(`{"errors":[{"message":"Query has complexity of 270, which exceeds max complexity of 250"}]}`, 1, ""), nil
		}
		if sentBodyOf(t, call).Variables["i0"] == "3" {
			return failed("", 1, "glab: 502 Bad Gateway (HTTP 502)"), nil
		}
		return statusAnswerFor(t, call, map[string]any{
			"1": statusProject(jsonValueFor(mergeRequestNodeJSON()), false),
			"2": statusProject(jsonValueFor(mergeRequestNodeJSON()), false),
		}, nil), nil
	}, GitLabLimits{MaxOutputBytes: 8_000_000, MaxReviewThreads: 1000, MaxCommits: 250, StatusBatchSize: 3,
		MaxConcurrentRequests: 2, MaxCachedVersionBytes: 1_000_000})
	results, err := provider.Fetch(providerContext, []forge.ChangeRequestRef{merge(1), merge(2), merge(3)})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	got := []string{}
	for _, ref := range []forge.ChangeRequestRef{merge(1), merge(2), merge(3)} {
		result := results[forge.ChangeRequestKeyOf(ref)]
		if result.Failure != nil {
			got = append(got, string(result.Failure.Code))
		} else {
			got = append(got, string(result.Value.State))
		}
	}
	if !reflect.DeepEqual(got, []string{"open", "open", "unavailable"}) {
		t.Errorf("results = %v", got)
	}
	queries := 0
	for _, call := range glab.recorded() {
		if contains(joinArgs(call.Args), "graphql") {
			queries++
		}
	}
	if queries != 5 {
		t.Errorf("queries = %d; want 5", queries)
	}
}

func TestProviderAsksGitLabToCheckAnUncheckedMergeRequest(t *testing.T) {
	provider, glab := providerOf(t, func(path string, call glabCall) (GlabOutput, error) {
		if path == "graphql" {
			return statusAnswerFor(t, call, map[string]any{
				"1": statusProject(jsonValueFor(mergeRequestNodeJSON(map[string]any{"mergeStatusEnum": "CANNOT_BE_MERGED_RECHECK", "detailedMergeStatus": "CONFLICT"})), false),
				"2": statusProject(jsonValueFor(mergeRequestNodeJSON()), false),
			}, nil), nil
		}
		if path == mrPath(1) {
			return jsonOutput(map[string]any{"iid": 1}), nil
		}
		return noIssues(), nil
	})
	results, err := provider.Fetch(providerContext, []forge.ChangeRequestRef{merge(1), merge(2)})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	got := []forge.Mergeability{}
	for _, ref := range []forge.ChangeRequestRef{merge(1), merge(2)} {
		got = append(got, results[forge.ChangeRequestKeyOf(ref)].Value.Mergeability)
	}
	if !reflect.DeepEqual(got, []forge.Mergeability{forge.Unknown, forge.Mergeable}) {
		t.Errorf("mergeability = %v", got)
	}
	checks := map[string]int{}
	for _, call := range glab.recorded() {
		checks[lastArg(call)]++
	}
	if checks[mrPath(1)] != 1 || checks[mrPath(2)] != 0 {
		t.Errorf("merge request reads = %v", checks)
	}
}

func TestProviderLetsTheAuthorTurnOffAnAutomaticMerge(t *testing.T) {
	on := jsonValueFor(mergeRequestNodeJSON(map[string]any{"autoMergeEnabled": true,
		"mergeUser":       map[string]any{"username": "lin"},
		"userPermissions": map[string]any{"canMerge": false, "pushToSourceBranch": true, "updateMergeRequest": true}}))
	readAs := func(viewer string) forge.Result[forge.ChangeRequestSnapshot] {
		provider, _ := providerOf(t, func(path string, call glabCall) (GlabOutput, error) {
			if path == "graphql" {
				return statusAnswerFor(t, call, map[string]any{"1": statusProject(on, false)}, &viewer), nil
			}
			return noIssues(), nil
		})
		results, err := provider.Fetch(providerContext, []forge.ChangeRequestRef{merge(1)})
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		return results[forge.ChangeRequestKeyOf(merge(1))]
	}
	octo := readAs("octo")
	if octo.Value.AutoMerge == nil || !octo.Value.AutoMerge.Enabled || octo.Value.AutoMerge.CanDisable != true ||
		octo.Value.AutoMerge.EnabledBy == nil || *octo.Value.AutoMerge.EnabledBy != "lin" {
		t.Errorf("author = %+v", octo.Value.AutoMerge)
	}
	zhou := readAs("zhou")
	if zhou.Value.AutoMerge == nil || zhou.Value.AutoMerge.CanDisable {
		t.Errorf("other = %+v", zhou.Value.AutoMerge)
	}
}

func TestProviderReportsAnAnswerItCannotRead(t *testing.T) {
	provider, _ := providerOf(t, func(path string, call glabCall) (GlabOutput, error) {
		if path == "graphql" {
			return statusAnswerFor(t, call, map[string]any{"1": map[string]any{"mergeRequestsFfOnlyEnabled": "no"}}, nil), nil
		}
		return noIssues(), nil
	})
	results, err := provider.Fetch(providerContext, []forge.ChangeRequestRef{merge(1)})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	result := results[forge.ChangeRequestKeyOf(merge(1))]
	want := forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitLab response to the status read"}
	if result.Failure == nil || *result.Failure != want {
		t.Errorf("failure = %v", result.Failure)
	}
}

func TestProviderReusesClosingIssuesAndKeepsTheLastList(t *testing.T) {
	updatedAt := "T1"
	issues := jsonOutput([]any{map[string]any{"iid": 9, "title": "Bug", "state": "closed",
		"web_url": "https://" + host + "/group/sub/app/-/issues/9"}})
	provider, glab := providerOf(t, func(path string, call glabCall) (GlabOutput, error) {
		if path == "graphql" {
			return statusAnswerFor(t, call, map[string]any{"1": statusProject(
				jsonValueFor(mergeRequestNodeJSON(map[string]any{"updatedAt": updatedAt})), false)}, nil), nil
		}
		return issues, nil
	})
	closing := func() []int {
		results, err := provider.Fetch(providerContext, []forge.ChangeRequestRef{merge(1)})
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		snapshot := results[forge.ChangeRequestKeyOf(merge(1))]
		numbers := []int{}
		for _, issue := range snapshot.Value.ClosingIssues {
			numbers = append(numbers, issue.Number)
		}
		return numbers
	}
	if got := closing(); !reflect.DeepEqual(got, []int{9}) {
		t.Errorf("first = %v", got)
	}
	if got := closing(); !reflect.DeepEqual(got, []int{9}) {
		t.Errorf("second = %v", got)
	}
	reads := 0
	for _, call := range glab.recorded() {
		if contains(lastArg(call), "closes_issues") {
			reads++
		}
	}
	if reads != 1 {
		t.Errorf("closing issue reads = %d", reads)
	}
	updatedAt = "T2"
	issues = failed("", 1, "glab: (HTTP 500)")
	results, err := provider.Fetch(providerContext, []forge.ChangeRequestRef{merge(1)})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	kept := results[forge.ChangeRequestKeyOf(merge(1))].Value
	if len(kept.ClosingIssues) != 1 || !kept.ClosingIssuesTruncated {
		t.Errorf("kept = %+v", kept.ClosingIssues)
	}
	fresh, _ := providerOf(t, func(path string, call glabCall) (GlabOutput, error) {
		if path == "graphql" {
			return statusAnswerFor(t, call, map[string]any{"1": statusProject(
				jsonValueFor(mergeRequestNodeJSON()), false)}, nil), nil
		}
		return jsonOutput(map[string]any{"unexpected": true}), nil
	})
	results, err = fresh.Fetch(providerContext, []forge.ChangeRequestRef{merge(1)})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if got := results[forge.ChangeRequestKeyOf(merge(1))].Value; len(got.ClosingIssues) != 0 || !got.ClosingIssuesTruncated {
		t.Errorf("fresh = %+v", got)
	}
}

func TestProviderReadsEveryJobPageForACompleteCheckRead(t *testing.T) {
	provider, glab := providerOf(t, func(path string, call glabCall) (GlabOutput, error) {
		if path != "graphql" {
			return noIssues(), nil
		}
		if contains(sentBodyOf(t, call).Query, "after: $cursor") {
			cursor := sentBodyOf(t, call).Variables["cursor"]
			page := jobsPageOf(t, []string{"b"}, "c2")
			if cursor == "c2" {
				page = jobsPageOf(t, []string{"c"}, nil)
			}
			return jsonOutput(map[string]any{"data": map[string]any{"project": map[string]any{"mergeRequest": map[string]any{
				"diffRefs":     map[string]any{"headSha": repeated("a")},
				"headPipeline": map[string]any{"jobs": page},
			}}}}), nil
		}
		return statusAnswerFor(t, call, map[string]any{"6": statusProject(
			jsonValueFor(mergeRequestNodeJSON(map[string]any{"headPipeline": providerPipeline(jobsPageOf(t, []string{"a"}, "c1"))})), false)}, nil), nil
	})
	result := provider.FetchChecks(providerContext, merge(6))
	if result.Failure != nil {
		t.Fatalf("FetchChecks = %v", result.Failure)
	}
	names := []string{}
	for _, check := range result.Value.Checks {
		names = append(names, check.Name)
	}
	if !reflect.DeepEqual(names, []string{"a", "b", "c"}) || result.Value.ChecksTruncated {
		t.Errorf("checks = %v", names)
	}
	for _, call := range glab.recorded() {
		if contains(joinArgs(call.Args), "graphql") {
			if jobs, ok := sentBodyOf(t, call).Variables["jobs"]; ok && jobs != float64(100) {
				t.Errorf("jobs variable = %v", jobs)
			}
		}
	}
}

func TestProviderFailsACompleteCheckRead(t *testing.T) {
	cases := []struct {
		label    string
		next     func() GlabOutput
		pageInfo map[string]any
		want     forge.ForgeFailure
	}{
		{"a page without a cursor", func() GlabOutput { return jsonOutput(map[string]any{}) }, map[string]any{"hasNextPage": true, "endCursor": nil},
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "GitLab job pagination did not advance"}},
		{"a failed page", func() GlabOutput { return failed("", 1, "glab: (HTTP 500)") }, nil,
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "(HTTP 500)"}},
		{"an unexpected page", func() GlabOutput { return jsonOutput(map[string]any{"data": map[string]any{"project": nil}}) }, nil,
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitLab response to the job read"}},
		{"a page that is not a project", func() GlabOutput { return jsonOutput(map[string]any{"data": map[string]any{"project": 5}}) }, nil,
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitLab response to the job read"}},
		{"a page without jobs", func() GlabOutput { return noPipelineAnswer() }, nil, forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitLab response to the job read"}},
		{"a moved head", func() GlabOutput {
			return jobsPageAnswer(ptr(repeated("d")), []any{}, map[string]any{"hasNextPage": false})
		}, nil, forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "the merge request head moved while its checks were read"}},
		{"pages over maxOutputBytes", func() GlabOutput {
			return jobsPageAnswer(ptr(repeated("a")), []any{statusJobJSON(t, strings.Repeat("x", 5000), "SUCCESS")},
				map[string]any{"hasNextPage": false})
		}, nil, forge.ForgeFailure{Code: forge.FailureTooLarge, Message: "the checks of merge request 6 exceed maxOutputBytes"}},
	}
	for _, entry := range cases {
		limits := providerLimits
		limits.MaxOutputBytes = 4000
		provider, _ := providerOf(t, func(path string, call glabCall) (GlabOutput, error) {
			if path != "graphql" {
				return noIssues(), nil
			}
			if contains(sentBodyOf(t, call).Query, "after: $cursor") {
				return entry.next(), nil
			}
			pageInfo := entry.pageInfo
			if pageInfo == nil {
				pageInfo = map[string]any{"hasNextPage": true, "endCursor": "c1"}
			}
			page := map[string]any{"pageInfo": pageInfo, "nodes": []any{}}
			return statusAnswerFor(t, call, map[string]any{"6": statusProject(
				jsonValueFor(mergeRequestNodeJSON(map[string]any{"headPipeline": providerPipeline(page)})), false)}, nil), nil
		}, limits)
		result := provider.FetchChecks(providerContext, merge(6))
		if result.Failure == nil || *result.Failure != entry.want {
			t.Errorf("%s: failure = %v; want %+v", entry.label, result.Failure, entry.want)
		}
	}
}

func TestProviderReadsAMergeRequestWithoutAPipeline(t *testing.T) {
	provider, _ := providerOf(t, func(path string, call glabCall) (GlabOutput, error) {
		if path == "graphql" {
			return statusAnswerFor(t, call, map[string]any{"6": statusProject(
				jsonValueFor(mergeRequestNodeJSON(map[string]any{"headPipeline": nil})), false)}, nil), nil
		}
		return noIssues(), nil
	})
	result := provider.FetchChecks(providerContext, merge(6))
	if result.Failure != nil || len(result.Value.Checks) != 0 || result.Value.ChecksRollup != forge.RollupNone {
		t.Errorf("result = %+v", result)
	}
}

func TestProviderRefusesACheckReadOnAnUnservedHost(t *testing.T) {
	provider, _ := providerOf(t, func(string, glabCall) (GlabOutput, error) { return jsonOutput(map[string]any{}), nil })
	result := provider.FetchChecks(providerContext, merge(6, forge.ForgeRepository{Forge: "gitlab", Host: "elsewhere.test", Owner: "group/sub", Name: "app"}))
	if result.Failure == nil || result.Failure.Code != forge.FailureUnavailable {
		t.Errorf("result = %+v", result)
	}
}

func TestProviderFindsOpenMergeRequestsOfABranch(t *testing.T) {
	provider, glab := providerOf(t, func(path string, _ glabCall) (GlabOutput, error) {
		if endsWith(path, "group%2Fsub%2Fapp") {
			return jsonOutput(map[string]any{"default_branch": "main"}), nil
		}
		return jsonOutput([]any{
			map[string]any{"iid": 7, "source_project_id": 1, "target_project_id": 1},
			map[string]any{"iid": 8, "source_project_id": 2, "target_project_id": 1},
		}), nil
	})
	found, err := provider.FindByHead(providerContext, app, "feat/x")
	if err != nil || !reflect.DeepEqual(found, []forge.ChangeRequestRef{merge(7)}) {
		t.Errorf("FindByHead = %+v, %v", found, err)
	}
	if empty, err := provider.FindByHead(providerContext, app, "main"); err != nil || len(empty) != 0 {
		t.Errorf("default branch = %+v, %v", empty, err)
	}
	want := "projects/group%2Fsub%2Fapp/merge_requests?state=opened&source_branch=feat%2Fx&order_by=created_at&sort=desc&per_page=20"
	if lastArg(glab.recorded()[1]) != want {
		t.Errorf("path = %q; want %q", lastArg(glab.recorded()[1]), want)
	}
}

func TestProviderRejectsALookupGitLabDidNotAnswer(t *testing.T) {
	cases := []struct {
		answer  func(path string) GlabOutput
		message string
	}{
		{func(path string) GlabOutput {
			if endsWith(path, "app") {
				return failed("", 1, "glab: (HTTP 404)")
			}
			return jsonOutput([]any{})
		}, "forge-gitlab: head branch lookup failed: (HTTP 404)"},
		{func(path string) GlabOutput {
			if endsWith(path, "app") {
				return jsonOutput(map[string]any{"default_branch": nil})
			}
			return failed("", 1, "glab: (HTTP 500)")
		}, "forge-gitlab: head branch lookup failed: (HTTP 500)"},
		{func(path string) GlabOutput {
			if endsWith(path, "app") {
				return jsonOutput(map[string]any{})
			}
			return jsonOutput([]any{})
		}, "forge-gitlab: unexpected GitLab response to the head branch lookup"},
	}
	for _, entry := range cases {
		provider, _ := providerOf(t, func(path string, _ glabCall) (GlabOutput, error) { return entry.answer(path), nil })
		_, err := provider.FindByHead(providerContext, app, "feat")
		if err == nil || err.Error() != entry.message {
			t.Errorf("error = %v; want %q", err, entry.message)
		}
	}
	provider, _ := providerOf(t, func(string, glabCall) (GlabOutput, error) { return jsonOutput([]any{}), nil })
	_, err := provider.FindByHead(providerContext, forge.ForgeRepository{Forge: "gitlab", Host: "elsewhere.test", Owner: "group/sub", Name: "app"}, "feat")
	if err == nil || !contains(err.Error(), "does not serve elsewhere.test") {
		t.Errorf("error = %v", err)
	}
}

func TestProviderReportsReadinessWithTheSignInCommand(t *testing.T) {
	provider, _ := providerOf(t, func(string, glabCall) (GlabOutput, error) {
		return jsonOutput(map[string]any{"username": "lin"}), nil
	})
	ready, err := provider.Readiness(providerContext, host)
	if err != nil || ready.State != forge.ReadinessReady || ready.Message != nil || ready.SignIn != nil {
		t.Errorf("ready = %+v, %v", ready, err)
	}
	signedOut, _ := providerOf(t, func(string, glabCall) (GlabOutput, error) {
		return failed("", 1, "   ERROR  \n Unauthenticated. "), nil
	})
	readiness, err := signedOut.Readiness(providerContext, "gitlab.com")
	if err != nil || readiness.State != forge.ReadinessUnauthenticated || readiness.Message == nil ||
		*readiness.Message != "Unauthenticated." || readiness.SignIn == nil ||
		readiness.SignIn.Command != "glab auth login --hostname gitlab.com" {
		t.Errorf("signed out = %+v, %v", readiness, err)
	}
	unavailableRead, _ := providerOf(t, func(string, glabCall) (GlabOutput, error) {
		return failed("", 1, "glab: dial tcp: lookup failed"), nil
	})
	readiness, err = unavailableRead.Readiness(providerContext, host)
	if err != nil || readiness.State != forge.ReadinessUnavailable || readiness.Message == nil ||
		*readiness.Message != "dial tcp: lookup failed" || readiness.SignIn != nil {
		t.Errorf("unavailable = %+v, %v", readiness, err)
	}
	unserved, _ := providerOf(t, func(string, glabCall) (GlabOutput, error) { return jsonOutput(map[string]any{}), nil })
	readiness, err = unserved.Readiness(providerContext, "elsewhere.test")
	if err != nil || readiness.State != forge.ReadinessUnavailable || readiness.SignIn != nil {
		t.Errorf("unserved = %+v, %v", readiness, err)
	}
}

func TestProviderMarksADraftReadyThroughGraphQL(t *testing.T) {
	provider, glab := providerOf(t, func(string, glabCall) (GlabOutput, error) {
		return jsonOutput(map[string]any{"data": map[string]any{"mergeRequestSetDraft": map[string]any{"errors": []any{}}}}), nil
	})
	if result, err := provider.MarkReady(providerContext, merge(6)); err != nil || result != nil {
		t.Fatalf("MarkReady = %v, %v", result, err)
	}
	want := []string{"api", "--hostname", host, "graphql", "--input", "-", "-H", "Content-Type: application/json"}
	if !reflect.DeepEqual(glab.recorded()[0].Args, want) {
		t.Errorf("args = %v", glab.recorded()[0].Args)
	}
	if variables := sentBodyOf(t, glab.recorded()[0]).Variables; !reflect.DeepEqual(variables, map[string]any{"path": "group/sub/app", "iid": "6"}) {
		t.Errorf("variables = %v", variables)
	}
}

func TestProviderReportsAReadyMarkGitLabDidNotTake(t *testing.T) {
	cases := []struct {
		answer GlabOutput
		want   forge.ForgeActionFailure
	}{
		{jsonOutput(map[string]any{"data": map[string]any{"mergeRequestSetDraft": map[string]any{"errors": []any{"You cannot do that"}}}}),
			forge.ForgeActionFailure{Code: forge.ActionFailed, Message: "You cannot do that"}},
		{failed(`{"errors":[{"message":"does not exist"}],"data":{"mergeRequestSetDraft":null}}`, 1, ""),
			forge.ForgeActionFailure{Code: forge.ActionFailed, Message: "does not exist"}},
		{jsonOutput(map[string]any{"unexpected": true}),
			forge.ForgeActionFailure{Code: forge.ActionUnknown, Message: "unexpected GitLab response to mergeRequestSetDraft"}},
		{refusedRun(401, "401 Unauthorized"),
			forge.ForgeActionFailure{Code: forge.ActionUnauthenticated, Message: "401 Unauthorized (HTTP 401)"}},
	}
	for _, entry := range cases {
		provider, _ := providerOf(t, func(string, glabCall) (GlabOutput, error) { return entry.answer, nil })
		result, err := provider.MarkReady(providerContext, merge(6))
		if err != nil || result == nil || *result != entry.want {
			t.Errorf("result = %v, %v; want %+v", result, err, entry.want)
		}
	}
}

func TestProviderMergesAtTheConfirmedHead(t *testing.T) {
	provider, glab := providerOf(t, func(string, glabCall) (GlabOutput, error) {
		return jsonOutput(map[string]any{"state": "merged"}), nil
	})
	if result, err := provider.Merge(providerContext, merge(6), forge.MergeRequest{Method: forge.MergeMethodSquash, HeadSha: repeated("a")}); err != nil || result != nil {
		t.Fatalf("Merge = %v, %v", result, err)
	}
	if result, err := provider.Merge(providerContext, merge(6), forge.MergeRequest{Method: forge.MergeMethodRebase, HeadSha: repeated("a")}); err != nil || result != nil {
		t.Fatalf("Merge = %v, %v", result, err)
	}
	want := [][]string{
		{"-X", "PUT", mrPath(6) + "/merge", "-f", "sha=" + repeated("a"), "-F", "squash=true"},
		{"-X", "PUT", mrPath(6) + "/merge", "-f", "sha=" + repeated("a"), "-F", "squash=false"},
	}
	got := [][]string{}
	for _, call := range glab.recorded() {
		got = append(got, call.Args[3:])
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("calls = %v", got)
	}
}

func TestProviderReportsAMergeGitLabRefused(t *testing.T) {
	stale, _ := providerOf(t, func(string, glabCall) (GlabOutput, error) {
		return failed("", 1, "glab: 409 SHA does not match HEAD of source branch (HTTP 409)"), nil
	})
	result, err := stale.Merge(providerContext, merge(6), forge.MergeRequest{Method: forge.MergeMethodMerge, HeadSha: repeated("a")})
	if err != nil || result == nil || result.Code != forge.ActionStale ||
		result.Message != "409 SHA does not match HEAD of source branch (HTTP 409)" {
		t.Errorf("stale = %v, %v", result, err)
	}
	refused, _ := providerOf(t, func(string, glabCall) (GlabOutput, error) {
		return failed("", 1, "glab: 405 Method Not Allowed (HTTP 405)"), nil
	})
	result, err = refused.Merge(providerContext, merge(6), forge.MergeRequest{Method: forge.MergeMethodMerge, HeadSha: repeated("a")})
	if err != nil || result == nil || result.Code != forge.ActionFailed || result.Message != "405 Method Not Allowed (HTTP 405)" {
		t.Errorf("refused = %v, %v", result, err)
	}
	unserved, _ := providerOf(t, func(string, glabCall) (GlabOutput, error) { return jsonOutput(map[string]any{}), nil })
	unservedRef := merge(6, forge.ForgeRepository{Forge: "gitlab", Host: "elsewhere.test", Owner: "group/sub", Name: "app"})
	result, err = unserved.Merge(providerContext, unservedRef, forge.MergeRequest{Method: forge.MergeMethodMerge, HeadSha: repeated("a")})
	if err != nil || result == nil || result.Code != forge.ActionFailed {
		t.Errorf("unserved = %v, %v", result, err)
	}
	result, err = unserved.MarkReady(providerContext, unservedRef)
	if err != nil || result == nil || result.Code != forge.ActionFailed {
		t.Errorf("unserved ready = %v, %v", result, err)
	}
	_, err = unserved.Merge(providerContext, merge(6), forge.MergeRequest{Method: forge.MergeMethodMerge, HeadSha: "HEAD"})
	if err == nil || err.Error() != `forge-gitlab: invalid head commit "HEAD"` {
		t.Errorf("invalid head = %v", err)
	}
}

func TestProviderTurnsTheAutomaticMergeOnAndOff(t *testing.T) {
	accepted := jsonOutput(map[string]any{"data": map[string]any{"mergeRequestAccept": map[string]any{"errors": []any{}}}})
	provider, glab := providerOf(t, func(path string, _ glabCall) (GlabOutput, error) {
		if path == "graphql" {
			return accepted, nil
		}
		return jsonOutput(map[string]any{"iid": 6}), nil
	})
	if result, err := provider.SetAutoMerge(providerContext, merge(6), forge.AutoMergeRequest{Enabled: true,
		Method: forge.MergeMethodSquash, HeadSha: repeated("a")}); err != nil || result != nil {
		t.Fatalf("SetAutoMerge = %v, %v", result, err)
	}
	if result, err := provider.SetAutoMerge(providerContext, merge(6), forge.AutoMergeRequest{Enabled: false}); err != nil || result != nil {
		t.Fatalf("SetAutoMerge = %v, %v", result, err)
	}
	got := [][]string{}
	for _, call := range glab.recorded() {
		got = append(got, call.Args[3:])
	}
	want := [][]string{{"graphql", "--input", "-", "-H", "Content-Type: application/json"},
		{"-X", "POST", mrPath(6) + "/cancel_auto_merge"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("calls = %v", got)
	}
	if variables := sentBodyOf(t, glab.recorded()[0]).Variables; !reflect.DeepEqual(variables,
		map[string]any{"path": "group/sub/app", "iid": "6", "sha": repeated("a"), "squash": true}) {
		t.Errorf("variables = %v", variables)
	}
}

func TestProviderRefusesAnAutomaticMergeOnAnUnservedHostOrInvalidHead(t *testing.T) {
	provider, glab := providerOf(t, func(string, glabCall) (GlabOutput, error) { return jsonOutput(map[string]any{}), nil })
	unserved := merge(6, forge.ForgeRepository{Forge: "gitlab", Host: "elsewhere.test", Owner: "group/sub", Name: "app"})
	for _, request := range []forge.AutoMergeRequest{
		{Enabled: true, Method: forge.MergeMethodMerge, HeadSha: repeated("a")}, {Enabled: false},
	} {
		result, err := provider.SetAutoMerge(providerContext, unserved, request)
		if err != nil || result == nil || *result != (forge.ForgeActionFailure{Code: forge.ActionFailed,
			Message: "forge-gitlab does not serve elsewhere.test; add it to the provider's hosts setting"}) {
			t.Errorf("unserved = %v, %v", result, err)
		}
	}
	_, err := provider.SetAutoMerge(providerContext, merge(6), forge.AutoMergeRequest{Enabled: true, Method: forge.MergeMethodMerge, HeadSha: "HEAD"})
	if err == nil || err.Error() != `forge-gitlab: invalid head commit "HEAD"` {
		t.Errorf("invalid head = %v", err)
	}
	if len(glab.recorded()) != 0 {
		t.Errorf("calls = %d", len(glab.recorded()))
	}
}

func TestProviderAddsAComment(t *testing.T) {
	provider, glab := providerOf(t, func(string, glabCall) (GlabOutput, error) {
		return jsonOutput(map[string]any{"id": 41, "body": "Thanks.\n\nMerging after the pipeline."}), nil
	})
	if result, err := provider.AddComment(providerContext, merge(6), "Thanks.\n\nMerging after the pipeline."); err != nil || result != nil {
		t.Fatalf("AddComment = %v, %v", result, err)
	}
	want := []string{"api", "--hostname", host, "-X", "POST", mrPath(6) + "/notes", "--input", "-", "-H", "Content-Type: application/json"}
	if len(glab.recorded()) != 1 || !reflect.DeepEqual(glab.recorded()[0].Args, want) {
		t.Fatalf("calls = %+v", glab.recorded())
	}
	if body, ok := jsParseJSON(*glab.recorded()[0].Input); !ok || !reflect.DeepEqual(body,
		map[string]any{"body": "Thanks.\n\nMerging after the pipeline."}) {
		t.Errorf("body = %v", body)
	}
}

func TestProviderReportsACommentGitLabDidNotTake(t *testing.T) {
	cases := []struct {
		answer GlabOutput
		want   forge.ForgeActionFailure
	}{
		{failed(`{"message":"400 Bad request - Note {:note=>[\"can't be blank\"]}"}`, 1, "glab: 400 Bad request (HTTP 400)"),
			forge.ForgeActionFailure{Code: forge.ActionFailed, Message: "400 Bad request (HTTP 400)"}},
		{failed("", 1, "glab: 401 Unauthorized (HTTP 401)"),
			forge.ForgeActionFailure{Code: forge.ActionUnauthenticated, Message: "401 Unauthorized (HTTP 401)"}},
		{failed("", 1, "glab: 502 Bad Gateway (HTTP 502)"),
			forge.ForgeActionFailure{Code: forge.ActionUnknown, Message: "502 Bad Gateway (HTTP 502)"}},
		{jsonOutput(map[string]any{"commands_changes": map[string]any{}, "summary": []any{"Closed this merge request."}}),
			forge.ForgeActionFailure{Code: forge.ActionUnknown, Message: "unexpected GitLab response to the comment"}},
	}
	for _, entry := range cases {
		provider, glab := providerOf(t, func(string, glabCall) (GlabOutput, error) { return entry.answer, nil })
		result, err := provider.AddComment(providerContext, merge(6), "/close")
		if err != nil || result == nil || *result != entry.want {
			t.Errorf("result = %v, %v; want %+v", result, err, entry.want)
		}
		if len(glab.recorded()) != 1 {
			t.Errorf("calls = %d", len(glab.recorded()))
		}
	}
	provider, glab := providerOf(t, func(string, glabCall) (GlabOutput, error) { return jsonOutput(map[string]any{"id": 41}), nil })
	unserved := merge(6, forge.ForgeRepository{Forge: "gitlab", Host: "elsewhere.test", Owner: "group/sub", Name: "app"})
	result, err := provider.AddComment(providerContext, unserved, "Thanks.")
	if err != nil || result == nil || *result != (forge.ForgeActionFailure{Code: forge.ActionFailed,
		Message: "forge-gitlab does not serve elsewhere.test; add it to the provider's hosts setting"}) {
		t.Errorf("unserved = %v, %v", result, err)
	}
	if len(glab.recorded()) != 0 {
		t.Errorf("calls = %d", len(glab.recorded()))
	}
}

// versionBodyOf is the REST body of a diff version at repeated("a") from
// repeated("b") that changes diffs.
func versionBodyOf(diffs []any) GlabOutput {
	files := []any{}
	for _, diff := range diffs {
		file := map[string]any{"a_mode": "100644", "b_mode": "100644", "new_file": false, "renamed_file": false, "deleted_file": false}
		for key, value := range diff.(map[string]any) {
			file[key] = value
		}
		files = append(files, file)
	}
	return jsonOutput(map[string]any{"base_commit_sha": repeated("b"), "head_commit_sha": repeated("a"),
		"start_commit_sha": repeated("b"), "diffs": files})
}

func TestProviderReadsThePatchOfTheNewestVersion(t *testing.T) {
	versions := jsonOutput([]any{map[string]any{"id": 41, "head_commit_sha": repeated("a"), "base_commit_sha": repeated("b"),
		"start_commit_sha": repeated("b"), "real_size": "1"}})
	provider, glab := providerOf(t, func(path string, _ glabCall) (GlabOutput, error) {
		switch {
		case endsWith(path, "versions?per_page=1"):
			return versions, nil
		case contains(path, "/raw?ref="):
			if contains(path, repeated("b")) {
				return output("a\n"), nil
			}
			return output("b\n"), nil
		}
		return versionBodyOf([]any{map[string]any{"old_path": "a.ts", "new_path": "a.ts", "diff": "", "collapsed": true}}), nil
	})
	result := provider.Diff(providerContext, merge(6), repeated("a"), nil)
	if result.Failure != nil || result.Value != "diff --git a/a.ts b/a.ts\n--- a/a.ts\n+++ b/a.ts\n@@ -1,1 +1,1 @@\n-a\n+b\n" {
		t.Fatalf("Diff = %q, %v", result.Value, result.Failure)
	}
	paths := []string{}
	for _, call := range glab.recorded() {
		paths = append(paths, lastArg(call))
	}
	found := false
	for _, path := range paths {
		if path == mrPath(6)+"/versions/41?unidiff=true" {
			found = true
		}
	}
	if !found {
		t.Errorf("paths = %v", paths)
	}
}

func TestProviderReportsAMovedHeadAndRefusesInvalidCommits(t *testing.T) {
	versions := jsonOutput([]any{map[string]any{"id": 41, "head_commit_sha": repeated("a"), "base_commit_sha": repeated("b"),
		"start_commit_sha": repeated("b"), "real_size": "1"}})
	moved, _ := providerOf(t, func(string, glabCall) (GlabOutput, error) { return versions, nil })
	result := moved.Diff(providerContext, merge(6), repeated("d"), nil)
	if result.Failure == nil || result.Failure.Code != forge.FailureStale {
		t.Errorf("moved = %+v", result)
	}
	provider, _ := providerOf(t, func(string, glabCall) (GlabOutput, error) { return jsonOutput(map[string]any{}), nil })
	unserved := merge(6, forge.ForgeRepository{Forge: "gitlab", Host: "elsewhere.test", Owner: "group/sub", Name: "app"})
	reads := []forge.Result[any]{
		wrapResult(provider.Diff(providerContext, unserved, repeated("a"), nil)),
		wrapResult(provider.FileText(providerContext, unserved, repeated("a"), "a")),
		wrapResult(provider.Commits(providerContext, unserved)),
		wrapResult(provider.Compare(providerContext, unserved, repeated("a"), repeated("b"))),
		wrapResult(provider.MergeBase(providerContext, unserved, repeated("a"), repeated("b"))),
		wrapResult(provider.ReadReview(providerContext, unserved, repeated("a"))),
	}
	for _, read := range reads {
		if read.Failure == nil || read.Failure.Code != forge.FailureUnavailable {
			t.Errorf("unserved = %+v", read)
		}
	}
	if result := provider.Diff(providerContext, merge(6), "HEAD", nil); result.Failure == nil ||
		result.Failure.Message != `forge-gitlab: invalid head commit "HEAD"` {
		t.Errorf("invalid head = %+v", result)
	}
	if result := provider.FileText(providerContext, merge(6), "HEAD", "a"); result.Failure == nil ||
		result.Failure.Message != `forge-gitlab: invalid commit "HEAD"` {
		t.Errorf("invalid commit = %+v", result)
	}
	if result := provider.Compare(providerContext, merge(6), "HEAD", repeated("a")); result.Failure == nil ||
		!contains(result.Failure.Message, "forge-gitlab: invalid commits") {
		t.Errorf("invalid commits = %+v", result)
	}
	if result := provider.MergeBase(providerContext, merge(6), repeated("a"), "HEAD"); result.Failure == nil ||
		!contains(result.Failure.Message, "forge-gitlab: invalid commits") {
		t.Errorf("invalid commits = %+v", result)
	}
}

// wrapResult renders a result of any value as a result of any.
func wrapResult[T any](result forge.Result[T]) forge.Result[any] {
	if result.Failure != nil {
		return forge.Failed[any](*result.Failure)
	}
	var value any = result.Value
	return forge.Read(value)
}

func TestProviderReadsFileTextsCommitsComparisonsAndMergeBases(t *testing.T) {
	provider, _ := providerOf(t, func(path string, _ glabCall) (GlabOutput, error) {
		switch {
		case contains(path, "/raw?ref="):
			return output("text"), nil
		case contains(path, "/commits?"):
			return output("HTTP/1.1 200 OK\r\nX-Total: 1\r\n\r\n" + jsonText([]any{map[string]any{"id": repeated("a"),
				"parent_ids": []any{repeated("b")}, "title": "T", "author_name": "Lin", "authored_date": "D"}})), nil
		case contains(path, "merge_base"):
			return jsonOutput(map[string]any{"id": repeated("c")}), nil
		case contains(path, "/compare?"):
			return jsonOutput(map[string]any{"diffs": []any{}, "compare_timeout": false}), nil
		}
		return jsonOutput(map[string]any{}), nil
	})
	if result := provider.FileText(providerContext, merge(6), repeated("a"), "a.ts"); result.Failure != nil || result.Value != "text" {
		t.Errorf("FileText = %+v", result)
	}
	if result := provider.Commits(providerContext, merge(6)); result.Failure != nil || result.Value.HeadSha != repeated("a") ||
		result.Value.Truncated {
		t.Errorf("Commits = %+v", result)
	}
	if result := provider.Compare(providerContext, merge(6), repeated("b"), repeated("a")); result.Failure != nil || result.Value != "" {
		t.Errorf("Compare = %+v", result)
	}
	collapsed, _ := providerOf(t, func(path string, _ glabCall) (GlabOutput, error) {
		if contains(path, "/raw?ref=") {
			return output("x\n"), nil
		}
		return jsonOutput(map[string]any{"diffs": []any{map[string]any{"old_path": "a.ts", "new_path": "a.ts",
			"a_mode": "100644", "b_mode": "100644", "new_file": true, "renamed_file": false, "deleted_file": false,
			"diff": "", "collapsed": true}}}), nil
	})
	if result := collapsed.Compare(providerContext, merge(6), repeated("b"), repeated("a")); result.Failure != nil ||
		result.Value != "diff --git a/a.ts b/a.ts\nnew file mode 100644\n--- /dev/null\n+++ b/a.ts\n@@ -0,0 +1,1 @@\n+x\n" {
		t.Errorf("collapsed = %q, %v", result.Value, result.Failure)
	}
	if result := provider.MergeBase(providerContext, merge(6), repeated("b"), repeated("a")); result.Failure != nil || result.Value != repeated("c") {
		t.Errorf("MergeBase = %+v", result)
	}
}

// outdatedAnswer answers a review read whose only thread is outdated at version
// versionState.
func outdatedAnswer(t *testing.T, versionState string, versionDiff func() GlabOutput, raw func(path string) GlabOutput) func(path string, call glabCall) (GlabOutput, error) {
	return func(path string, call glabCall) (GlabOutput, error) {
		if side, ok := reviewSideAnswer(path); ok {
			return side, nil
		}
		if contains(path, "/discussions?") {
			return jsonOutput([]any{map[string]any{"id": "d1", "notes": []any{map[string]any{
				"id": 1, "type": "DiffNote", "body": "b", "system": false, "created_at": "C", "resolved": false, "author": nil,
				"position": map[string]any{"base_sha": repeated("8"), "head_sha": repeated("9"), "old_path": "a.ts",
					"new_path": "a.ts", "position_type": "text", "old_line": nil, "new_line": 2},
			}}}}), nil
		}
		if endsWith(path, "/versions?per_page=100") {
			return jsonOutput([]any{map[string]any{"id": 41, "head_commit_sha": repeated("a")},
				map[string]any{"id": 40, "head_commit_sha": repeated("9"), "state": versionState}}), nil
		}
		if contains(path, "/versions/40") {
			return versionDiff(), nil
		}
		return raw(path), nil
	}
}

// hunkOf is the first thread's hunk.
func hunkOf(t *testing.T, result forge.Result[forge.ForgeReviewData]) *string {
	t.Helper()
	if result.Failure != nil {
		return nil
	}
	if len(result.Value.Threads) == 0 {
		return nil
	}
	return result.Value.Threads[0].DiffHunk
}

func TestProviderCutsAnOutdatedThreadsHunkAndKeepsTheVersion(t *testing.T) {
	provider, glab := providerOf(t, outdatedAnswer(t, "collected",
		func() GlabOutput {
			return versionBodyOf([]any{map[string]any{"old_path": "a.ts", "new_path": "a.ts",
				"diff": "--- a/a.ts\n+++ b/a.ts\n@@ -1,2 +1,2 @@\n a\n-b\n+B\n"}})
		}, func(string) GlabOutput { return output("") }))
	hunk := hunkOf(t, provider.ReadReview(providerContext, merge(6), repeated("a")))
	if hunk == nil || *hunk != "@@ -1,2 +1,2 @@\n a\n-b\n+B" {
		t.Fatalf("hunk = %v", hunk)
	}
	again := hunkOf(t, provider.ReadReview(providerContext, merge(6), repeated("a")))
	if again == nil || *again != *hunk {
		t.Errorf("second hunk = %v", again)
	}
	reads := 0
	for _, call := range glab.recorded() {
		if contains(lastArg(call), "/versions/40") {
			reads++
		}
	}
	if reads != 1 {
		t.Errorf("version reads = %d", reads)
	}
}

func TestProviderComparesTextsWhenGitLabDroppedTheVersionsFiles(t *testing.T) {
	raw := func(path string) GlabOutput {
		if contains(path, repeated("8")) {
			return output("a\nb\n")
		}
		return output("a\nB\n")
	}
	dropped, glab := providerOf(t, outdatedAnswer(t, "without_files", func() GlabOutput { return failed("", 1, "not read") }, raw))
	if hunk := hunkOf(t, dropped.ReadReview(providerContext, merge(6), repeated("a"))); hunk == nil || *hunk != "@@ -1,2 +1,2 @@\n a\n-b\n+B" {
		t.Errorf("dropped hunk = %v", hunk)
	}
	for _, call := range glab.recorded() {
		if contains(lastArg(call), "/versions/40") {
			t.Error("the dropped version was read")
		}
	}
	empty, _ := providerOf(t, outdatedAnswer(t, "collected", func() GlabOutput { return versionBodyOf([]any{}) }, raw))
	if hunk := hunkOf(t, empty.ReadReview(providerContext, merge(6), repeated("a"))); hunk == nil || *hunk != "@@ -1,2 +1,2 @@\n a\n-b\n+B" {
		t.Errorf("empty hunk = %v", hunk)
	}
	unreadable, _ := providerOf(t, outdatedAnswer(t, "collected", func() GlabOutput { return failed("", 1, "glab: (HTTP 500)") }, raw))
	if hunk := hunkOf(t, unreadable.ReadReview(providerContext, merge(6), repeated("a"))); hunk == nil || *hunk != "@@ -1,2 +1,2 @@\n a\n-b\n+B" {
		t.Errorf("unreadable hunk = %v", hunk)
	}
	added, _ := providerOf(t, outdatedAnswer(t, "without_files", func() GlabOutput { return jsonOutput(map[string]any{}) }, func(path string) GlabOutput {
		if contains(path, repeated("8")) {
			return failed("", 1, "glab: (HTTP 404)")
		}
		return output("a\nB\n")
	}))
	if hunk := hunkOf(t, added.ReadReview(providerContext, merge(6), repeated("a"))); hunk == nil || *hunk != "@@ -0,0 +1,2 @@\n+a\n+B" {
		t.Errorf("added hunk = %v", hunk)
	}
	failing, _ := providerOf(t, outdatedAnswer(t, "without_files", func() GlabOutput { return jsonOutput(map[string]any{}) },
		func(string) GlabOutput { return failed("", 1, "glab: (HTTP 500)") }))
	if hunk := hunkOf(t, failing.ReadReview(providerContext, merge(6), repeated("a"))); hunk != nil {
		t.Errorf("failing hunk = %v", hunk)
	}
}

func TestProviderSharesOneCacheFillAndDropsLeastRecentlyRead(t *testing.T) {
	var mu sync.Mutex
	releases := []func(){}
	reads := []string{}
	answer := func(path string) (GlabOutput, error) {
		if side, ok := reviewSideAnswer(path); ok {
			return side, nil
		}
		if contains(path, "/discussions?") {
			note := func(id int, head, file string) map[string]any {
				return map[string]any{"id": "d" + jsInt(id), "notes": []any{map[string]any{"id": id, "type": "DiffNote",
					"body": "b", "system": false, "created_at": "C", "author": nil,
					"position": map[string]any{"base_sha": repeated("8"), "head_sha": head, "old_path": file,
						"new_path": file, "position_type": "text", "old_line": nil, "new_line": 1}}}}
			}
			return jsonOutput([]any{note(1, repeated("9"), "a.ts"), note(2, repeated("9"), "a.ts"), note(3, repeated("7"), "b.ts")}), nil
		}
		if endsWith(path, "/versions?per_page=100") {
			return jsonOutput([]any{map[string]any{"id": 41, "head_commit_sha": repeated("a")},
				map[string]any{"id": 40, "head_commit_sha": repeated("9")},
				map[string]any{"id": 39, "head_commit_sha": repeated("7")}}), nil
		}
		mu.Lock()
		reads = append(reads, path)
		mu.Unlock()
		file := "b.ts"
		if contains(path, "/versions/40") {
			file = "a.ts"
		}
		done := make(chan GlabOutput, 1)
		mu.Lock()
		releases = append(releases, func() {
			done <- versionBodyOf([]any{map[string]any{"old_path": file, "new_path": file,
				"diff": "@@ -0,0 +1 @@\n+" + strings.Repeat("x", 40) + "\n"}})
		})
		mu.Unlock()
		return <-done, nil
	}
	limits := providerLimits
	limits.MaxCachedVersionBytes = 60
	limits.MaxConcurrentRequests = 3
	provider, _ := providerOf(t, func(path string, _ glabCall) (GlabOutput, error) { return answer(path) }, limits)
	first := make(chan forge.Result[forge.ForgeReviewData], 1)
	go func() { first <- provider.ReadReview(providerContext, merge(6), repeated("a")) }()
	timeSleepMs(20)
	mu.Lock()
	for _, release := range releases {
		release()
	}
	releases = []func(){}
	mu.Unlock()
	result := <-first
	if result.Failure != nil {
		t.Fatalf("ReadReview = %v", result.Failure)
	}
	heads := []string{}
	for _, thread := range result.Value.Threads {
		if thread.DiffHunk == nil {
			t.Errorf("thread without a hunk: %+v", thread)
			continue
		}
		heads = append(heads, strings.SplitN(*thread.DiffHunk, "\n", 2)[0])
	}
	if !reflect.DeepEqual(heads, []string{"@@ -0,0 +1,1 @@", "@@ -0,0 +1,1 @@", "@@ -0,0 +1,1 @@"}) {
		t.Errorf("hunks = %v", heads)
	}
	mu.Lock()
	version40 := 0
	for _, path := range reads {
		if contains(path, "/versions/40") {
			version40++
		}
	}
	mu.Unlock()
	if version40 != 1 {
		t.Errorf("version 40 reads = %d", version40)
	}
	again := make(chan struct{}, 1)
	go func() { provider.ReadReview(providerContext, merge(6), repeated("a")); again <- struct{}{} }()
	timeSleepMs(20)
	mu.Lock()
	for _, release := range releases {
		release()
	}
	mu.Unlock()
	<-again
	mu.Lock()
	total := 0
	for _, path := range reads {
		if contains(path, "/versions/40") || contains(path, "/versions/39") {
			total++
		}
	}
	mu.Unlock()
	if total != 3 {
		t.Errorf("version reads = %d; want 3", total)
	}
}

// timeSleepMs waits milliseconds.
func timeSleepMs(milliseconds int) { timeSleep(time.Duration(milliseconds) * 1000 * 1000) }

func TestProviderWritesPlaceCommentsOnTheNewestVersion(t *testing.T) {
	versions := jsonOutput([]any{map[string]any{"id": 41, "head_commit_sha": repeated("a"),
		"base_commit_sha": repeated("b"), "start_commit_sha": repeated("c")}})
	fileList := versionBodyOf([]any{map[string]any{"old_path": "a.ts", "new_path": "a.ts", "diff": "@@ -1,1 +1,1 @@\n-a\n+b\n"}})
	comment := forge.ForgeLineComment{Path: "a.ts", Side: "R", StartLine: 1, EndLine: 1, Body: "Why?"}
	provider, glab := providerOf(t, func(path string, _ glabCall) (GlabOutput, error) {
		switch {
		case endsWith(path, "versions?per_page=1"):
			return versions, nil
		case endsWith(path, "/versions/41?unidiff=true"):
			return fileList, nil
		case endsWith(path, "/discussions"):
			return jsonOutput(map[string]any{"id": "d", "notes": []any{map[string]any{"id": 9}}}), nil
		}
		return jsonOutput(map[string]any{"id": 3}), nil
	})
	if result := provider.WriteReview(providerContext, merge(6), forge.ForgeReviewWrite{Kind: forge.ReviewWriteAddPending,
		HeadSha: repeated("a"), Line: &comment}); !result.OK {
		t.Fatalf("WriteReview = %+v", result)
	}
	if result := provider.SubmitReview(providerContext, merge(6), forge.ForgeReviewRequest{Kind: forge.ReviewRequestComment,
		HeadSha: repeated("a"), Comment: &comment}); !result.OK || result.URL != "https://"+host+"/group/sub/app/-/merge_requests/6#note_9" {
		t.Fatalf("SubmitReview = %+v", result)
	}
	files := 0
	for _, call := range glab.recorded() {
		if endsWith(lastArg(call), "/versions/41?unidiff=true") {
			files++
		}
	}
	if files != 1 {
		t.Errorf("version file reads = %d", files)
	}
	for _, call := range glab.recorded() {
		if endsWith(pathOf(call.Args), "/draft_notes") && call.Input != nil {
			body, ok := jsParseJSON(*call.Input)
			if !ok {
				t.Fatalf("draft body is not JSON")
			}
			record, _ := asObject(body)
			position, _ := asObject(record["position"])
			if position["new_line"] != float64(1) || position["old_line"] != nil {
				t.Errorf("position = %v", position)
			}
		}
	}
}

func TestProviderServesAVersionOverTheCacheLimitWithoutKeepingIt(t *testing.T) {
	versions := jsonOutput([]any{map[string]any{"id": 41, "head_commit_sha": repeated("a"),
		"base_commit_sha": repeated("b"), "start_commit_sha": repeated("c")}})
	big := versionBodyOf([]any{map[string]any{"old_path": "a.ts", "new_path": "a.ts", "diff": "@@ -1,1 +1,1 @@\n-a\n+" + strings.Repeat("b", 40) + "\n"}})
	limits := providerLimits
	limits.MaxCachedVersionBytes = 32
	comment := forge.ForgeLineComment{Path: "a.ts", Side: "R", StartLine: 1, EndLine: 1, Body: "Why?"}
	provider, glab := providerOf(t, func(path string, _ glabCall) (GlabOutput, error) {
		switch {
		case endsWith(path, "versions?per_page=1"):
			return versions, nil
		case endsWith(path, "/versions/41?unidiff=true"):
			return big, nil
		}
		return jsonOutput(map[string]any{"id": 3}), nil
	}, limits)
	for write := 0; write < 2; write++ {
		if result := provider.WriteReview(providerContext, merge(6), forge.ForgeReviewWrite{Kind: forge.ReviewWriteAddPending,
			HeadSha: repeated("a"), Line: &comment}); !result.OK {
			t.Fatalf("WriteReview = %+v", result)
		}
	}
	reads := 0
	for _, call := range glab.recorded() {
		if endsWith(lastArg(call), "/versions/41?unidiff=true") {
			reads++
		}
	}
	if reads != 2 {
		t.Errorf("version reads = %d", reads)
	}
}

func TestProviderPlacesACommentOnTheFileANewPathNames(t *testing.T) {
	versions := jsonOutput([]any{map[string]any{"id": 41, "head_commit_sha": repeated("a"),
		"base_commit_sha": repeated("b"), "start_commit_sha": repeated("c")}})
	renamed := versionBodyOf([]any{
		map[string]any{"old_path": "a.txt", "new_path": "b.txt", "renamed_file": true, "diff": "@@ -1,1 +1,1 @@\n-a\n+b\n"},
		map[string]any{"old_path": "b.txt", "new_path": "c.txt", "renamed_file": true, "diff": "@@ -1,1 +1,1 @@\n-x\n+c\n"},
	})
	comment := forge.ForgeLineComment{Path: "b.txt", Side: "R", StartLine: 1, EndLine: 1, Body: "Why?"}
	provider, glab := providerOf(t, func(path string, _ glabCall) (GlabOutput, error) {
		switch {
		case endsWith(path, "versions?per_page=1"):
			return versions, nil
		case endsWith(path, "/versions/41?unidiff=true"):
			return renamed, nil
		}
		return jsonOutput(map[string]any{"id": 3}), nil
	})
	if result := provider.WriteReview(providerContext, merge(6), forge.ForgeReviewWrite{Kind: forge.ReviewWriteAddPending,
		HeadSha: repeated("a"), Line: &comment}); !result.OK {
		t.Fatalf("WriteReview = %+v", result)
	}
	for _, call := range glab.recorded() {
		if endsWith(pathOf(call.Args), "/draft_notes") && call.Input != nil {
			body, _ := jsParseJSON(*call.Input)
			record, _ := asObject(body)
			position, _ := asObject(record["position"])
			if position["old_path"] != "a.txt" || position["new_path"] != "b.txt" {
				t.Errorf("position = %v", position)
			}
		}
	}
}

func TestProviderPlacesACommentOnACollapsedFile(t *testing.T) {
	versions := jsonOutput([]any{map[string]any{"id": 41, "head_commit_sha": repeated("a"),
		"base_commit_sha": repeated("b"), "start_commit_sha": repeated("c")}})
	collapsed := versionBodyOf([]any{map[string]any{"old_path": "a.ts", "new_path": "a.ts", "diff": "", "collapsed": true}})
	comment := forge.ForgeLineComment{Path: "a.ts", Side: "R", StartLine: 2, EndLine: 2, Body: "Why?"}
	answer := func(raw func(path string) GlabOutput) func(path string, _ glabCall) (GlabOutput, error) {
		return func(path string, _ glabCall) (GlabOutput, error) {
			switch {
			case endsWith(path, "versions?per_page=1"):
				return versions, nil
			case endsWith(path, "/versions/41?unidiff=true"):
				return collapsed, nil
			case contains(path, "/raw?ref="):
				return raw(path), nil
			}
			return jsonOutput(map[string]any{"id": 3}), nil
		}
	}
	readable, glab := providerOf(t, answer(func(path string) GlabOutput {
		if contains(path, repeated("b")) {
			return output("a\n")
		}
		return output("a\nb\n")
	}))
	if result := readable.WriteReview(providerContext, merge(6), forge.ForgeReviewWrite{Kind: forge.ReviewWriteAddPending,
		HeadSha: repeated("a"), Line: &comment}); !result.OK {
		t.Fatalf("WriteReview = %+v", result)
	}
	for _, call := range glab.recorded() {
		if endsWith(pathOf(call.Args), "/draft_notes") && call.Input != nil {
			body, _ := jsParseJSON(*call.Input)
			record, _ := asObject(body)
			position, _ := asObject(record["position"])
			if position["new_line"] != float64(2) {
				t.Errorf("position = %v", position)
			}
		}
	}
	unreadable, _ := providerOf(t, answer(func(string) GlabOutput { return failed("", 1, "glab: (HTTP 500)") }))
	one := comment
	one.StartLine, one.EndLine = 1, 1
	result := unreadable.WriteReview(providerContext, merge(6), forge.ForgeReviewWrite{Kind: forge.ReviewWriteAddPending,
		HeadSha: repeated("a"), Line: &one})
	if result.OK || result.Message != "GitLab did not list the changed files of the merge request" {
		t.Errorf("unreadable = %+v", result)
	}
}

func TestProviderRerunsChecksRequestsReviewsListsCandidatesAndRebases(t *testing.T) {
	provider, glab := providerOf(t, func(path string, call glabCall) (GlabOutput, error) {
		if path == "graphql" {
			query := sentBodyOf(t, call).Query
			switch {
			case contains(query, "allowsMultipleReviewers"):
				return jsonOutput(map[string]any{"data": map[string]any{"project": map[string]any{"mergeRequest": map[string]any{
					"allowsMultipleReviewers": true, "reviewers": map[string]any{"nodes": []any{}}}}}}), nil
			case contains(query, "mergeRequestSetReviewers"):
				return jsonOutput(map[string]any{"data": map[string]any{"mergeRequestSetReviewers": map[string]any{"errors": []any{}}}}), nil
			case contains(query, "autocompleteUsers"):
				return jsonOutput(map[string]any{"data": map[string]any{"project": map[string]any{
					"autocompleteUsers": []any{map[string]any{"username": "zhou", "name": "Zhou", "avatarUrl": nil}},
					"mergeRequest":      nil}}}), nil
			}
			failedJobs := jobsPageOf(t, []string{"test"}, nil)
			for index := range failedJobs["nodes"].([]any) {
				failedJobs["nodes"].([]any)[index].(map[string]any)["status"] = "FAILED"
			}
			return statusAnswerFor(t, call, map[string]any{"6": statusProject(
				jsonValueFor(mergeRequestNodeJSON(map[string]any{"headPipeline": providerPipeline(failedJobs, "FAILED")})), false)}, nil), nil
		}
		if endsWith(path, "?include_rebase_in_progress=true") {
			return jsonOutput(map[string]any{"sha": repeated("a")}), nil
		}
		if endsWith(path, "/closes_issues?per_page=26") {
			return noIssues(), nil
		}
		return jsonOutput(map[string]any{}), nil
	})
	if result, err := provider.RerunChecks(providerContext, merge(6), forge.ForgeRerunRequest{HeadSha: repeated("a")}); err != nil || result != nil {
		t.Fatalf("RerunChecks = %v, %v", result, err)
	}
	if result, err := provider.RequestReviews(providerContext, merge(6), forge.ForgeReviewersRequest{
		Reviewers: []forge.ReviewerSelector{{Kind: forge.ReviewerUser, Login: "zhou"}}}); err != nil || result != nil {
		t.Fatalf("RequestReviews = %v, %v", result, err)
	}
	candidates := provider.ReviewerCandidates(providerContext, merge(6), "zh")
	if candidates.Failure != nil || len(candidates.Value) != 1 || candidates.Value[0].Login != "zhou" {
		t.Errorf("candidates = %+v", candidates)
	}
	if result, err := provider.UpdateBranch(providerContext, merge(6), forge.BranchUpdateRequest{Method: forge.BranchUpdateRebase,
		HeadSha: repeated("a")}); err != nil || result != nil {
		t.Fatalf("UpdateBranch = %v, %v", result, err)
	}
	writes := [][]string{}
	for _, call := range glab.recorded() {
		if contains(joinArgs(call.Args), "-X") {
			writes = append(writes, call.Args[3:6])
		}
	}
	want := [][]string{{"-X", "POST", "projects/group%2Fsub%2Fapp/pipelines/77/retry"}, {"-X", "PUT", mrPath(6) + "/rebase"}}
	if !reflect.DeepEqual(writes, want) {
		t.Errorf("writes = %v", writes)
	}
	for _, call := range glab.recorded() {
		if contains(sentBodyOf(t, call).Query, "mergeRequestSetReviewers") {
			if usernames, ok := sentBodyOf(t, call).Variables["usernames"].([]any); !ok || len(usernames) != 1 || usernames[0] != "zhou" {
				t.Errorf("usernames = %v", sentBodyOf(t, call).Variables["usernames"])
			}
		}
	}
}

func TestProviderRefusesWritesOnAnUnservedHostAndInvalidHeads(t *testing.T) {
	provider, glab := providerOf(t, func(string, glabCall) (GlabOutput, error) { return jsonOutput(map[string]any{}), nil })
	unserved := merge(6, forge.ForgeRepository{Forge: "gitlab", Host: "elsewhere.test", Owner: "group/sub", Name: "app"})
	comment := forge.ForgeLineComment{Path: "a.ts", Side: "R", StartLine: 1, EndLine: 1, Body: "Why?"}
	refused := forge.ForgeActionFailure{Code: forge.ActionFailed,
		Message: "forge-gitlab does not serve elsewhere.test; add it to the provider's hosts setting"}
	if result := provider.WriteReview(providerContext, unserved, forge.ForgeReviewWrite{Kind: forge.ReviewWriteAddPending,
		HeadSha: repeated("a"), Line: &comment}); result.OK || result.Code != "failed" || result.Message != refused.Message {
		t.Errorf("write = %+v", result)
	}
	if result := provider.SubmitReview(providerContext, unserved, forge.ForgeReviewRequest{Kind: forge.ReviewRequestComment,
		HeadSha: repeated("a"), Comment: &comment}); result.OK || result.Code != "failed" || result.Message != refused.Message {
		t.Errorf("submit = %+v", result)
	}
	for _, action := range []func() (*forge.ForgeActionFailure, error){
		func() (*forge.ForgeActionFailure, error) {
			return provider.RerunChecks(providerContext, unserved, forge.ForgeRerunRequest{HeadSha: repeated("a")})
		},
		func() (*forge.ForgeActionFailure, error) {
			return provider.RequestReviews(providerContext, unserved, forge.ForgeReviewersRequest{})
		},
		func() (*forge.ForgeActionFailure, error) {
			return provider.UpdateBranch(providerContext, unserved, forge.BranchUpdateRequest{Method: forge.BranchUpdateRebase, HeadSha: repeated("a")})
		},
	} {
		result, err := action()
		if err != nil || result == nil || result.Code != forge.ActionFailed {
			t.Errorf("action = %v, %v", result, err)
		}
	}
	if candidates := provider.ReviewerCandidates(providerContext, unserved, ""); candidates.Failure == nil ||
		candidates.Failure.Code != forge.FailureUnavailable {
		t.Errorf("candidates = %+v", candidates)
	}
	write := provider.WriteReview(providerContext, merge(6), forge.ForgeReviewWrite{Kind: forge.ReviewWriteAddPending, HeadSha: "HEAD", Line: &comment})
	if write.OK || !contains(write.Message, "invalid head commit") {
		t.Errorf("invalid write head = %+v", write)
	}
	submit := provider.SubmitReview(providerContext, merge(6), forge.ForgeReviewRequest{Kind: forge.ReviewRequestComment, HeadSha: "HEAD", Comment: &comment})
	if submit.OK || !contains(submit.Message, "invalid head commit") {
		t.Errorf("invalid submit head = %+v", submit)
	}
	if result, err := provider.RerunChecks(providerContext, merge(6), forge.ForgeRerunRequest{HeadSha: "HEAD"}); err == nil || result != nil {
		t.Errorf("invalid rerun head = %v, %v", result, err)
	}
	if result, err := provider.UpdateBranch(providerContext, merge(6), forge.BranchUpdateRequest{Method: forge.BranchUpdateRebase, HeadSha: "HEAD"}); err == nil || result != nil {
		t.Errorf("invalid update head = %v, %v", result, err)
	}
	if len(glab.recorded()) != 0 {
		t.Errorf("calls = %d", len(glab.recorded()))
	}
}

func TestProviderOffersTheThreeViewerLists(t *testing.T) {
	provider, _ := providerOf(t, func(string, glabCall) (GlabOutput, error) { return jsonOutput(map[string]any{}), nil })
	capability := provider.ViewerCapability()
	if !reflect.DeepEqual(capability.Filters, []forge.ForgeViewerFilter{forge.ViewerReviewRequested, forge.ViewerAuthored, forge.ViewerInvolved}) ||
		capability.MaxItems != 100 {
		t.Errorf("capability = %+v", capability)
	}
}

func TestProviderRefusesViewerReadsOnAnUnservedHost(t *testing.T) {
	provider, glab := providerOf(t, func(string, glabCall) (GlabOutput, error) { return jsonOutput(map[string]any{}), nil })
	refused := forge.ForgeFailure{Code: forge.FailureUnavailable,
		Message: "forge-gitlab does not serve elsewhere.test; add it to the provider's hosts setting"}
	unserved := merge(6, forge.ForgeRepository{Forge: "gitlab", Host: "elsewhere.test", Owner: "group/sub", Name: "app"})
	if result := provider.ListForViewer(providerContext, forge.ForgeViewerQuery{Host: "elsewhere.test",
		Filter: forge.ViewerInvolved, Limit: 20}); result.Failure == nil || *result.Failure != refused {
		t.Errorf("list = %+v", result)
	}
	if result := provider.CountForViewer(providerContext, "elsewhere.test"); result.Failure == nil || *result.Failure != refused {
		t.Errorf("count = %+v", result)
	}
	if result := provider.ReadDescription(providerContext, unserved); result.Failure == nil || *result.Failure != refused {
		t.Errorf("description = %+v", result)
	}
	if result := provider.ReadActivity(providerContext, unserved); result.Failure == nil || *result.Failure != refused {
		t.Errorf("activity = %+v", result)
	}
	if len(glab.recorded()) != 0 {
		t.Errorf("calls = %d", len(glab.recorded()))
	}
}

func TestProviderRejectsAListLimitOutsideOneTo100(t *testing.T) {
	provider, glab := providerOf(t, func(string, glabCall) (GlabOutput, error) { return jsonOutput(map[string]any{}), nil })
	for _, limit := range []int{0, -1, 101} {
		result := provider.ListForViewer(providerContext, forge.ForgeViewerQuery{Host: host, Filter: forge.ViewerAuthored, Limit: limit})
		if result.Failure == nil || result.Failure.Message != "forge-gitlab: viewer list limit must be a positive integer no greater than 100" {
			t.Errorf("limit %d: result = %+v", limit, result)
		}
	}
	if len(glab.recorded()) != 0 {
		t.Errorf("calls = %d", len(glab.recorded()))
	}
}

// viewerAnswerFor answers any viewer query as name, whose lists hold no merge
// requests.
func viewerAnswerFor(t *testing.T, call glabCall, name *string) GlabOutput {
	t.Helper()
	if name == nil {
		return jsonOutput(map[string]any{"data": map[string]any{"currentUser": nil}})
	}
	page := map[string]any{"count": 0, "nodes": []any{}}
	user := map[string]any{"username": *name, "list": page, "reviewed": page, "assigned": page}
	body := sentBodyOf(t, call)
	switch body.Query {
	case ViewerNameQuery:
	case ViewerCountQuery:
		reviewed := 10
		if body.Variables["me"] == "lin" {
			reviewed = 1
		}
		user["awaited"] = map[string]any{"count": 2}
		user["authored"] = map[string]any{"count": 2}
		user["reviewed"] = map[string]any{"count": reviewed}
		user["assigned"] = map[string]any{"count": 4}
		user["list"] = nil
	}
	return jsonOutput(map[string]any{"data": map[string]any{"currentUser": user}})
}

// viewerRequests lists each viewer call as its query name and variables.
func viewerRequests(t *testing.T, calls []glabCall) []any {
	t.Helper()
	names := map[string]string{
		ViewerNameQuery: "name", ViewerCountQuery: "count", ViewerInvolvedQuery: "involved",
		ViewerReviewRequestedQuery: "review-requested", ViewerAuthoredQuery: "authored",
	}
	requests := []any{}
	for _, call := range calls {
		body := sentBodyOf(t, call)
		requests = append(requests, []any{names[body.Query], body.Variables})
	}
	return requests
}

func TestProviderReadsAListOf100InOneRequest(t *testing.T) {
	lin := "lin"
	provider, glab := providerOf(t, func(_ string, call glabCall) (GlabOutput, error) { return viewerAnswerFor(t, call, &lin), nil })
	list := provider.ListForViewer(providerContext, forge.ForgeViewerQuery{Host: host, Filter: forge.ViewerAuthored,
		Repository: &forge.RepositoryName{Owner: "group/sub", Name: "app"}, Limit: 100})
	if list.Failure != nil || list.Value.Viewer != "lin" || len(list.Value.Items) != 0 || list.Value.Total != 0 {
		t.Fatalf("list = %+v", list)
	}
	want := []any{[]any{"authored", map[string]any{"first": float64(100), "project": "group/sub/app"}}}
	if got := viewerRequests(t, glab.recorded()); !reflect.DeepEqual(got, want) {
		t.Errorf("requests = %v", got)
	}
}

func TestProviderReadsTheUsernameOnceAndKeepsIt(t *testing.T) {
	lin := "lin"
	provider, glab := providerOf(t, func(_ string, call glabCall) (GlabOutput, error) { return viewerAnswerFor(t, call, &lin), nil })
	counted := func() map[forge.ForgeViewerFilter]int {
		result := provider.CountForViewer(providerContext, host)
		if result.Failure != nil {
			t.Fatalf("CountForViewer = %+v", result)
		}
		return result.Value
	}
	want := map[forge.ForgeViewerFilter]int{forge.ViewerReviewRequested: 2, forge.ViewerAuthored: 2, forge.ViewerInvolved: 5}
	if got := counted(); !reflect.DeepEqual(got, want) {
		t.Errorf("counts = %v", got)
	}
	involved := provider.ListForViewer(providerContext, forge.ForgeViewerQuery{Host: host, Filter: forge.ViewerInvolved, Limit: 20})
	if involved.Failure != nil || involved.Value.Viewer != "lin" {
		t.Fatalf("involved = %+v", involved)
	}
	if got := counted(); !reflect.DeepEqual(got, want) {
		t.Errorf("counts = %v", got)
	}
	wantRequests := []any{
		[]any{"name", map[string]any{}},
		[]any{"count", map[string]any{"me": "lin"}},
		[]any{"involved", map[string]any{"first": float64(20), "project": nil, "me": "lin"}},
		[]any{"count", map[string]any{"me": "lin"}},
	}
	if got := viewerRequests(t, glab.recorded()); !reflect.DeepEqual(got, wantRequests) {
		t.Errorf("requests = %v", got)
	}
}

func TestProviderKeepsTheUsernamePerHost(t *testing.T) {
	lin, zhou := "lin", "zhou"
	provider, glab := providerOf(t, func(_ string, call glabCall) (GlabOutput, error) {
		name := zhou
		for _, arg := range call.Args {
			if arg == host {
				name = lin
			}
		}
		return viewerAnswerFor(t, call, &name), nil
	})
	if result := provider.ListForViewer(providerContext, forge.ForgeViewerQuery{Host: host, Filter: forge.ViewerReviewRequested, Limit: 20}); result.Failure != nil {
		t.Fatalf("list = %+v", result)
	}
	first := provider.CountForViewer(providerContext, host)
	second := provider.CountForViewer(providerContext, "gitlab.com")
	if first.Failure != nil || second.Failure != nil || first.Value[forge.ViewerInvolved] != 5 || second.Value[forge.ViewerInvolved] != 14 {
		t.Errorf("counts = %+v, %+v", first, second)
	}
	want := []any{
		[]any{"review-requested", map[string]any{"first": float64(20), "project": nil}},
		[]any{"count", map[string]any{"me": "lin"}},
		[]any{"name", map[string]any{}},
		[]any{"count", map[string]any{"me": "zhou"}},
	}
	if got := viewerRequests(t, glab.recorded()); !reflect.DeepEqual(got, want) {
		t.Errorf("requests = %v", got)
	}
	hosts := []string{}
	for _, call := range glab.recorded() {
		hosts = append(hosts, call.Args[3])
	}
	if !reflect.DeepEqual(hosts, []string{host, host, "gitlab.com", "gitlab.com"}) {
		t.Errorf("hosts = %v", hosts)
	}
}

func TestProviderReadsOnceMoreAsTheUserGitLabAnsweredAs(t *testing.T) {
	lin, zhou := "lin", "zhou"
	current := &lin
	provider, glab := providerOf(t, func(_ string, call glabCall) (GlabOutput, error) { return viewerAnswerFor(t, call, current), nil })
	if result := provider.CountForViewer(providerContext, host); result.Failure != nil {
		t.Fatalf("count = %+v", result)
	}
	current = &zhou
	result := provider.CountForViewer(providerContext, host)
	if result.Failure != nil || result.Value[forge.ViewerInvolved] != 14 {
		t.Fatalf("count = %+v", result)
	}
	if involved := provider.ListForViewer(providerContext, forge.ForgeViewerQuery{Host: host, Filter: forge.ViewerInvolved, Limit: 20}); involved.Failure != nil ||
		involved.Value.Viewer != "zhou" {
		t.Errorf("involved = %+v", involved)
	}
	want := []any{
		[]any{"count", map[string]any{"me": "lin"}},
		[]any{"count", map[string]any{"me": "zhou"}},
		[]any{"involved", map[string]any{"first": float64(20), "project": nil, "me": "zhou"}},
	}
	if got := viewerRequests(t, glab.recorded())[2:]; !reflect.DeepEqual(got, want) {
		t.Errorf("requests = %v", got)
	}
}

func TestProviderReadsAtMostTwiceWhenEveryAnswerNamesAnotherUser(t *testing.T) {
	users := []string{"lin", "zhou", "wang"}
	next := func() *string {
		if len(users) == 0 {
			return ptr("chen")
		}
		name := users[0]
		users = users[1:]
		return &name
	}
	provider, glab := providerOf(t, func(_ string, call glabCall) (GlabOutput, error) {
		return viewerAnswerFor(t, call, next()), nil
	})
	result := provider.ListForViewer(providerContext, forge.ForgeViewerQuery{Host: host, Filter: forge.ViewerInvolved, Limit: 20})
	if result.Failure != nil || result.Value.Viewer != "wang" {
		t.Fatalf("involved = %+v", result)
	}
	want := []any{
		[]any{"name", map[string]any{}},
		[]any{"involved", map[string]any{"first": float64(20), "project": nil, "me": "lin"}},
		[]any{"involved", map[string]any{"first": float64(20), "project": nil, "me": "zhou"}},
	}
	if got := viewerRequests(t, glab.recorded()); !reflect.DeepEqual(got, want) {
		t.Errorf("requests = %v", got)
	}
}

func TestProviderKeepsNoUsernameFromAReadGitLabDidNotAnswer(t *testing.T) {
	var name *string
	provider, glab := providerOf(t, func(_ string, call glabCall) (GlabOutput, error) { return viewerAnswerFor(t, call, name), nil })
	signedOut := forge.ForgeFailure{Code: forge.FailureUnauthenticated, Message: "GitLab named no signed-in user on " + host}
	if result := provider.ListForViewer(providerContext, forge.ForgeViewerQuery{Host: host, Filter: forge.ViewerAuthored, Limit: 20}); result.Failure == nil || *result.Failure != signedOut {
		t.Errorf("list = %+v", result)
	}
	if result := provider.CountForViewer(providerContext, host); result.Failure == nil || *result.Failure != signedOut {
		t.Errorf("count = %+v", result)
	}
	lin := "lin"
	name = &lin
	if result := provider.CountForViewer(providerContext, host); result.Failure != nil {
		t.Fatalf("count = %+v", result)
	}
	name = nil
	if result := provider.ListForViewer(providerContext, forge.ForgeViewerQuery{Host: host, Filter: forge.ViewerInvolved, Limit: 20}); result.Failure == nil || *result.Failure != signedOut {
		t.Errorf("involved = %+v", result)
	}
	want := []any{
		[]any{"authored", map[string]any{"first": float64(20), "project": nil}},
		[]any{"name", map[string]any{}},
		[]any{"name", map[string]any{}},
		[]any{"count", map[string]any{"me": "lin"}},
		[]any{"involved", map[string]any{"first": float64(20), "project": nil, "me": "lin"}},
	}
	if got := viewerRequests(t, glab.recorded()); !reflect.DeepEqual(got, want) {
		t.Errorf("requests = %v", got)
	}
}

func TestProviderReadsADescriptionThroughOneRequest(t *testing.T) {
	provider, glab := providerOf(t, func(string, glabCall) (GlabOutput, error) {
		return jsonOutput(map[string]any{"data": map[string]any{"project": map[string]any{"id": "gid://gitlab/Project/278",
			"mergeRequest": map[string]any{"description": "Why", "createdAt": "2026-11-08T12:00:00Z",
				"labels": map[string]any{"count": 1, "nodes": []any{map[string]any{"title": "bug", "color": "#d9534f"}}}}}}}), nil
	})
	result := provider.ReadDescription(providerContext, merge(6))
	if result.Failure != nil {
		t.Fatalf("ReadDescription = %+v", result.Failure)
	}
	color := "d9534f"
	want := forge.ChangeRequestDescription{Body: "Why", Labels: []forge.ChangeRequestLabel{{Name: "bug", Color: &color}},
		Images: map[string]string{}, CreatedAt: "2026-11-08T12:00:00Z"}
	if !reflect.DeepEqual(result.Value, want) {
		t.Errorf("description = %+v", result.Value)
	}
	if len(glab.recorded()) != 1 || !reflect.DeepEqual(sentBodyOf(t, glab.recorded()[0]).Variables,
		map[string]any{"path": "group/sub/app", "iid": "6"}) {
		t.Errorf("calls = %+v", glab.recorded())
	}
}

func TestProviderReadsActivityThroughTwoRequests(t *testing.T) {
	author := map[string]any{"username": "lin", "avatarUrl": nil, "bot": false}
	provider, glab := providerOf(t, func(path string, _ glabCall) (GlabOutput, error) {
		if path != "graphql" {
			return jsonOutput([]any{}), nil
		}
		return jsonOutput(map[string]any{"data": map[string]any{"project": map[string]any{"id": activityProject,
			"mergeRequest": map[string]any{"userPermissions": map[string]any{"createNote": true},
				"notes": map[string]any{"pageInfo": map[string]any{"hasPreviousPage": false}, "nodes": []any{map[string]any{
					"system": false, "body": "Ready for another look.", "createdAt": "2026-11-08T12:00:00Z", "url": nil,
					"author": author, "position": nil, "systemNoteMetadata": nil}}}}}}}), nil
	})
	result := provider.ReadActivity(providerContext, merge(6))
	if result.Failure != nil {
		t.Fatalf("ReadActivity = %+v", result.Failure)
	}
	actor := &forge.ForgeCommentAuthor{Login: "lin"}
	want := []forge.ChangeRequestActivityItem{{At: "2026-11-08T12:00:00Z", Actor: actor, Kind: forge.ActivityComment,
		Body: "Ready for another look."}}
	if !reflect.DeepEqual(result.Value.Items, want) || result.Value.Truncated || !result.Value.ViewerCanComment {
		t.Errorf("activity = %+v", result.Value)
	}
	if paths := glab.calledPaths(); !reflect.DeepEqual(paths, []string{"graphql", mrPath(6) + "/resource_state_events?per_page=100"}) {
		t.Errorf("paths = %v", paths)
	}
}

func TestProviderNamesTheCommitsOfAnActivityInFull(t *testing.T) {
	pushed := map[string]any{"username": "lin", "avatarUrl": nil, "bot": false}
	notes := jsonOutput(map[string]any{"data": map[string]any{"project": map[string]any{"id": activityProject,
		"mergeRequest": map[string]any{"userPermissions": map[string]any{"createNote": false},
			"notes": map[string]any{"pageInfo": map[string]any{"hasPreviousPage": false}, "nodes": []any{map[string]any{
				"system": true, "body": "added 2 commits\n\n<ul><li>aaaaaaaa - Fix the parser</li><li>99999999 - Dropped by a later push</li></ul>",
				"createdAt": "2026-11-08T12:00:00Z", "url": nil, "author": pushed, "position": nil,
				"systemNoteMetadata": map[string]any{"action": "commit"}}}}}}}})
	listing := "HTTP/1.1 200 OK\r\nX-Total: 1\r\n\r\n" + jsonText([]any{map[string]any{"id": repeated("a"),
		"parent_ids": []any{repeated("b")}, "title": "Fix the parser", "author_name": "Lin", "authored_date": "D"}})
	read := func(commits GlabOutput) ([]string, []string) {
		provider, glab := providerOf(t, func(path string, _ glabCall) (GlabOutput, error) {
			switch {
			case path == "graphql":
				return notes, nil
			case contains(path, "/commits?"):
				return commits, nil
			}
			return jsonOutput([]any{}), nil
		})
		activity := provider.ReadActivity(providerContext, merge(6))
		if activity.Failure != nil {
			t.Fatalf("ReadActivity = %+v", activity.Failure)
		}
		names := []string{}
		for _, item := range activity.Value.Items {
			if item.Kind == forge.ActivityCommit {
				names = append(names, item.Sha)
			} else {
				names = append(names, string(item.Kind))
			}
		}
		return names, glab.calledPaths()
	}
	names, paths := read(output(listing))
	if !reflect.DeepEqual(names, []string{repeated("a"), "99999999"}) {
		t.Errorf("names = %v", names)
	}
	want := []string{"graphql", mrPath(6) + "/resource_state_events?per_page=100", mrPath(6) + "/commits?per_page=100&page=1"}
	if !reflect.DeepEqual(paths, want) {
		t.Errorf("paths = %v", paths)
	}
	names, _ = read(jsonOutput(map[string]any{"message": "500 Internal Server Error"}))
	if !reflect.DeepEqual(names, []string{"aaaaaaaa", "99999999"}) {
		t.Errorf("names = %v", names)
	}
}

// timeSleep waits duration.
func timeSleep(duration time.Duration) { time.Sleep(duration) }
