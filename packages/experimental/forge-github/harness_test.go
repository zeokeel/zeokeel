// Harness for the forge-github specs: the fixtures GitHub returns, and a
// scripted `gh` runner that records arguments and stdin.

package forgegithub

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"sync"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// demo is the repository on github.com used across the provider tests.
var demo = forge.ForgeRepository{Forge: "github", Host: "github.com", Owner: "octo", Name: "demo"}

// enterprise is the GitHub Enterprise repository used across the provider
// tests.
var enterprise = forge.ForgeRepository{Forge: "github", Host: "ghe.corp.example", Owner: "team", Name: "svc"}

// pull builds a pull request reference in demo or another repository.
func pull(number int, repository ...forge.ForgeRepository) forge.ChangeRequestRef {
	repo := demo
	if len(repository) > 0 {
		repo = repository[0]
	}
	return forge.ChangeRequestRef{Repository: repo, Number: number}
}

// defaultLimits are the limits the provider tests use.
func defaultLimits() GitHubLimits {
	return GitHubLimits{MaxOutputBytes: 8_388_608, MaxReviewThreads: 1_000, SnapshotBatchSize: 8, BriefBatchSize: 50,
		MaxCommits: 250, MaxViewedFiles: 3_000, MaxViewerItems: 50}
}

// checkRunFixture is one CheckRun context node as GitHub returns it.
func checkRunFixture(name, status string, conclusion *string, workflow *string) map[string]any {
	var startedAt any
	if status != "QUEUED" {
		startedAt = "2026-10-09T01:00:00Z"
	}
	var completedAt any
	if status == "COMPLETED" {
		completedAt = "2026-10-09T01:02:07Z"
	}
	suite := map[string]any{"app": map[string]any{"id": "github-actions"},
		"workflowRun": map[string]any{"databaseId": 7, "event": "pull_request",
			"workflow": map[string]any{"id": "ci", "name": "ci"}}}
	if workflow != nil {
		suite = map[string]any{"app": map[string]any{"id": "github-actions"},
			"workflowRun": map[string]any{"databaseId": 7, "event": "pull_request",
				"workflow": map[string]any{"id": *workflow, "name": *workflow}}}
	}
	return map[string]any{
		"__typename": "CheckRun", "id": "check-1", "databaseId": 1, "name": name, "status": status,
		"conclusion": conclusion, "detailsUrl": "https://github.com/octo/demo/actions/runs/1/job/" + name,
		"startedAt": startedAt, "completedAt": completedAt, "checkSuite": suite,
	}
}

// statusContextFixture is one StatusContext node as GitHub returns it.
func statusContextFixture(name, state string) map[string]any {
	return map[string]any{"__typename": "StatusContext", "context": name, "state": state, "targetUrl": nil,
		"createdAt": "2026-10-09T01:00:00Z"}
}

// repositorySettingsFixture is the merge settings of a repository that allows
// squash and merge commits and whose viewer may merge.
func repositorySettingsFixture(overrides map[string]any) map[string]any {
	settings := map[string]any{"squashMergeAllowed": true, "mergeCommitAllowed": true, "rebaseMergeAllowed": false,
		"viewerPermission": "WRITE", "viewerDefaultMergeMethod": "MERGE"}
	for key, value := range overrides {
		settings[key] = value
	}
	return settings
}

// briefNodeFixture is one pull request node as a brief query returns it.
func briefNodeFixture(number int, overrides map[string]any) map[string]any {
	node := map[string]any{
		"url": "https://github.com/octo/demo/pull/" + itoa(number), "title": "Change " + itoa(number),
		"state": "OPEN", "isDraft": false, "mergeable": "MERGEABLE", "reviewDecision": nil,
		"commits": map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{
			"statusCheckRollup": map[string]any{"state": "SUCCESS"}}}}},
	}
	for key, value := range overrides {
		node[key] = value
	}
	return node
}

// threadFixture is one review thread connection page with the threads'
// resolution, followed by the page after next when it is a cursor.
func threadFixture(resolved []bool, next *string) map[string]any {
	nodes := make([]any, 0, len(resolved))
	for _, value := range resolved {
		nodes = append(nodes, map[string]any{"isResolved": value})
	}
	info := map[string]any{"hasNextPage": next != nil, "endCursor": nil}
	if next != nil {
		info["endCursor"] = *next
	}
	return map[string]any{"pageInfo": info, "nodes": nodes}
}

// pullRequestNodeFixture is a pull request node with the fields the snapshot
// query selects.
// noRollup marks a fixture head commit without a status check rollup.
const noRollup = "\x00no-rollup"

// pullRequestNodeFixture builds one snapshot node; rollupState is the rollup
// state, noRollup for none, and nil for SUCCESS.
func pullRequestNodeFixture(number int, overrides map[string]any, contexts []any, rollupState *string) map[string]any {
	if rollupState == nil {
		rollupState = strPtr("SUCCESS")
	}
	if contexts == nil {
		contexts = []any{}
	}
	var rollup any
	if *rollupState != noRollup {
		rollup = map[string]any{"id": "rollup-" + itoa(number), "state": *rollupState,
			"contexts": map[string]any{"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil}, "nodes": contexts}}
	}
	node := map[string]any{
		"id": "pull-" + itoa(number), "number": number, "url": "https://github.com/octo/demo/pull/" + itoa(number),
		"title": "Change " + itoa(number), "state": "OPEN", "isDraft": false, "updatedAt": "2026-10-09T01:02:03Z",
		"closedAt": nil, "author": map[string]any{"login": "octo"}, "headRefName": "topic-" + itoa(number),
		"headRefOid": rep("f", 40), "baseRefName": "master", "baseRefOid": rep("b", 40),
		"additions": 128, "deletions": 14, "mergeable": "MERGEABLE", "mergeStateStatus": "CLEAN",
		"reviewDecision": nil, "viewerCanUpdateBranch": false, "canBeRebased": false,
		"viewerCanEnableAutoMerge": false, "viewerCanDisableAutoMerge": false, "isMergeQueueEnabled": false,
		"autoMergeRequest": nil, "reviewThreads": threadFixture([]bool{true, false, false}, nil),
		"reviewRequests":           map[string]any{"totalCount": 0, "nodes": []any{}},
		"latestReviews":            map[string]any{"totalCount": 0, "nodes": []any{}},
		"latestOpinionatedReviews": map[string]any{"totalCount": 0, "nodes": []any{}},
		"closingIssuesReferences":  map[string]any{"totalCount": 0, "nodes": []any{}},
		"commits":                  map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{"statusCheckRollup": rollup}}}},
	}
	for key, value := range overrides {
		node[key] = value
	}
	return node
}

// rep repeats one character.
func rep(value string, count int) string {
	out := ""
	for index := 0; index < count; index++ {
		out += value
	}
	return out
}

// strPtr returns a pointer to value.
func strPtr(value string) *string { return &value }

// intPtr returns a pointer to value.
func intPtr(value int) *int { return &value }

// ghCall is one recorded `gh` run.
type ghCall struct {
	args  []string
	input *string
}

// scriptedGh is a GhRunner double: handler answers each call, and every call is
// recorded.
type scriptedGh struct {
	mu      sync.Mutex
	calls   []ghCall
	handler func(args []string, input *string) (GhOutput, error)
}

// run implements GhRunner.
func (g *scriptedGh) run(_ context.Context, args []string, input *string) (GhOutput, error) {
	g.mu.Lock()
	g.calls = append(g.calls, ghCall{args: append([]string{}, args...), input: input})
	g.mu.Unlock()
	return g.handler(args, input)
}

// recorded returns the calls made so far.
func (g *scriptedGh) recorded() []ghCall {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]ghCall{}, g.calls...)
}

// outputOf builds one `gh` output whose stdout is the JSON form of value.
func outputOf(value any) GhOutput {
	return GhOutput{ExitCode: 0, Stdout: marshalJSON(value)}
}

// failureOutput builds a failed `gh` output.
func failureOutput(value any, exitCode int, stderr string) GhOutput {
	return GhOutput{ExitCode: exitCode, Stdout: marshalJSON(value), Stderr: stderr}
}

// providerFor builds a provider served on github.com and the enterprise host.
func providerFor(handler func(args []string, input *string) (GhOutput, error)) (*GitHubProvider, *scriptedGh) {
	gh := &scriptedGh{handler: handler}
	return NewGitHubProvider(gh.run, []string{"github.com", "GHE.corp.example"}, defaultLimits()), gh
}

// bodyOf parses one JSON body from a recorded stdin.
func bodyOf(t *testing.T, call ghCall) map[string]any {
	t.Helper()
	if call.input == nil {
		t.Fatalf("call %v carried no stdin", call.args)
	}
	parsed, ok := parseJSON(*call.input)
	if !ok {
		t.Fatalf("stdin is not JSON: %s", *call.input)
	}
	object, ok := asObject(parsed)
	if !ok {
		t.Fatalf("stdin is not an object: %s", *call.input)
	}
	return object
}

// failureOf returns the failure of one failed result, failing the test for a
// success.
func failureOf[T any](t *testing.T, result forge.Result[T]) forge.ForgeFailure {
	t.Helper()
	if result.Failure == nil {
		t.Fatalf("expected a failure, got %+v", result.Value)
	}
	return *result.Failure
}

// mustEqual fails the test when two values are not deeply equal.
func mustEqual(t *testing.T, label string, got, want any) {
	t.Helper()
	if fmt.Sprintf("%v", got) != fmt.Sprintf("%v", want) {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
}

// pullRequestNumberPattern matches the numbers of the aliased pull requests in
// one status query.
var pullRequestNumberPattern = regexp.MustCompile(`pullRequest\(number: (\d+)\)`)

// strconvAtoi parses a decimal integer.
func strconvAtoi(text string) (int, error) { return strconv.Atoi(text) }

// errKilled is the abort reason used by cancellation tests.
var errKilled = errors.New("cancelled")
