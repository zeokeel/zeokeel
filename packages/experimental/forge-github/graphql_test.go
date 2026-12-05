// Port of DSH packages/experimental/forge-github/tests/graphql.spec.ts.

package forgegithub

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

const maxThreads = 1_000

// parsed converts one fixture into the parsed JSON shape the mappers accept.
func parsed(value any) any {
	result, ok := parseJSON(marshalJSON(value))
	if !ok {
		panic("fixture is not JSON")
	}
	return result
}

// noMorePages is a SnapshotPages that refuses every continuation read.
func noMorePages(t *testing.T) SnapshotPages {
	t.Helper()
	return SnapshotPages{
		Threads: func(string, string, int) PageResult[threadNodeBrief] {
			t.Fatal("unexpected review thread page")
			return PageResult[threadNodeBrief]{}
		},
		Checks: func(string, string) PageResult[any] {
			t.Fatal("unexpected check page")
			return PageResult[any]{}
		},
	}
}

// single maps one pull request node of a repository with merge settings.
func single(t *testing.T, node any, settings map[string]any) forge.ChangeRequestSnapshot {
	t.Helper()
	return mapSingle(t, node, settings, false)
}

// singleWithoutSettings maps one pull request node of a repository whose merge
// settings are unreadable.
func singleWithoutSettings(t *testing.T, node any) forge.ChangeRequestSnapshot {
	t.Helper()
	return mapSingle(t, node, nil, true)
}

// mapSingle maps one pull request node.
func mapSingle(t *testing.T, node any, settings map[string]any, unreadable bool) forge.ChangeRequestSnapshot {
	t.Helper()
	query, err := SnapshotQueryOf([]forge.ChangeRequestRef{pull(1)}, maxThreads)
	if err != nil {
		t.Fatal(err)
	}
	repository := map[string]any{}
	if !unreadable {
		repository = repositorySettingsFixture(settings)
	}
	repository["p0"] = node
	body := parsed(map[string]any{"data": map[string]any{"r0": repository}})
	results := mapSnapshotResponse(body, query, noMorePages(t))
	result, ok := results[forge.ChangeRequestKeyOf(pull(1))]
	if !ok || result.Failure != nil {
		t.Fatalf("expected a snapshot, received %+v", result)
	}
	return result.Value
}

func TestSnapshotQueryGroupsByRepository(t *testing.T) {
	upper := demo
	upper.Owner, upper.Name = "Octo", "Demo"
	other := demo
	other.Name = "other"
	query, err := SnapshotQueryOf([]forge.ChangeRequestRef{pull(1), pull(2, upper), pull(1, upper), pull(7, other)}, maxThreads)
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
	settings := "squashMergeAllowed mergeCommitAllowed rebaseMergeAllowed viewerPermission viewerDefaultMergeMethod"
	for _, want := range []string{
		`r0: repository(owner: "octo", name: "demo") { ` + settings + ` p0: pullRequest(number: 1) { ...ChangeRequestFields } p1: pullRequest(number: 2) { ...ChangeRequestFields } }`,
		`r1: repository(owner: "octo", name: "other") { ` + settings + ` p0: pullRequest(number: 7) { ...ChangeRequestFields } }`,
		"fragment ChangeRequestFields on PullRequest {",
	} {
		if !strings.Contains(query.Document, want) {
			t.Fatalf("document lacks %q", want)
		}
	}
}

func TestSnapshotQueryRefusesUnsafeParts(t *testing.T) {
	unsafe := demo
	unsafe.Owner = `oc"to`
	if _, err := SnapshotQueryOf([]forge.ChangeRequestRef{pull(1, unsafe)}, maxThreads); err == nil ||
		err.Error() != `forge-github: invalid repository "oc\"to/demo"` {
		t.Fatalf("error = %v", err)
	}
	for _, number := range []int{0} {
		if _, err := SnapshotQueryOf([]forge.ChangeRequestRef{pull(number)}, maxThreads); err == nil ||
			!strings.Contains(err.Error(), "invalid pull request number") {
			t.Fatalf("error = %v", err)
		}
	}
}

func TestSnapshotKeepsStatusWithoutBaseCommit(t *testing.T) {
	for _, baseRefOid := range []any{nil, "HEAD~1"} {
		snapshot := single(t, pullRequestNodeFixture(1, map[string]any{"baseRefOid": baseRefOid}, nil, nil), nil)
		if snapshot.BaseSha != nil {
			t.Fatalf("baseRefOid %v: baseSha = %v", baseRefOid, *snapshot.BaseSha)
		}
		if snapshot.HeadSha != rep("f", 40) {
			t.Fatalf("head = %s", snapshot.HeadSha)
		}
	}
	missing := pullRequestNodeFixture(1, nil, nil, nil)
	delete(missing, "baseRefOid")
	if snapshot := single(t, missing, nil); snapshot.BaseSha != nil {
		t.Fatal("a missing base commit must stay absent")
	}
}

func TestSnapshotMapsPullRequestFields(t *testing.T) {
	snapshot := single(t, pullRequestNodeFixture(1, nil, []any{checkRunFixture("lint", "COMPLETED", strPtr("SUCCESS"), nil)}, nil), nil)
	author := "octo"
	baseSha := rep("b", 40)
	want := forge.ChangeRequestSnapshot{
		Ref: pull(1), URL: "https://github.com/octo/demo/pull/1", Title: "Change 1", State: forge.StateOpen,
		Draft: false, Author: &author, HeadBranch: "topic-1", HeadSha: rep("f", 40), BaseBranch: "master",
		BaseSha: &baseSha, Additions: 128, Deletions: 14, Mergeability: forge.Mergeable, MergeReady: true,
		MergeMethods:   []forge.MergeMethod{forge.MergeMethodMerge, forge.MergeMethodSquash},
		AutoMerge:      &forge.ChangeRequestAutoMerge{},
		BranchUpdates:  []forge.BranchUpdateMethod{},
		ReviewDecision: forge.DecisionNone, Reviewers: []forge.ChangeRequestReviewer{}, ReviewersTruncated: false,
		CanRequestReviews: true,
		Checks: []forge.ChangeRequestCheck{{Name: "lint", State: forge.CheckSuccess,
			URL: strPtr("https://github.com/octo/demo/actions/runs/1/job/lint"), Workflow: strPtr("ci"),
			StartedAt: strPtr("2026-10-09T01:00:00Z"), CompletedAt: strPtr("2026-10-09T01:02:07Z"),
			Rerun: func() *forge.ForgeCheckID { id := forge.ForgeCheckID("actions:7"); return &id }()}},
		ChecksRollup: forge.RollupSuccess, ChecksTruncated: false, CanRerunChecks: true,
		UnresolvedThreads: 2, ThreadsTruncated: false, ClosingIssues: []forge.ChangeRequestIssue{},
		ClosingIssuesTruncated: false, UpdatedAt: "2026-10-09T01:02:03Z", ClosedAt: nil,
	}
	if !reflect.DeepEqual(snapshot, want) {
		t.Fatalf("snapshot = %#v\nwant %#v", snapshot, want)
	}
}

func TestSnapshotKeepsClosedTime(t *testing.T) {
	snapshot := single(t, pullRequestNodeFixture(1, map[string]any{"state": "MERGED", "closedAt": "2026-10-09T02:00:00Z"}, nil, nil), nil)
	if snapshot.ClosedAt == nil || *snapshot.ClosedAt != "2026-10-09T02:00:00Z" {
		t.Fatalf("closedAt = %v", snapshot.ClosedAt)
	}
}

func TestSnapshotKeepsCheckTimes(t *testing.T) {
	snapshot := single(t, pullRequestNodeFixture(1, nil, []any{
		checkRunFixture("build", "IN_PROGRESS", nil, nil), checkRunFixture("test", "QUEUED", nil, nil)}, nil), nil)
	want := [][2]any{{"2026-10-09T01:00:00Z", nil}, {nil, nil}}
	for index, check := range snapshot.Checks {
		got := [2]any{nil, nil}
		if check.StartedAt != nil {
			got[0] = *check.StartedAt
		}
		if check.CompletedAt != nil {
			got[1] = *check.CompletedAt
		}
		if !reflect.DeepEqual(got, want[index]) {
			t.Fatalf("check %d times = %v, want %v", index, got, want[index])
		}
	}
}

func TestSnapshotKeepsNewestRunAndSeparatesWorkflows(t *testing.T) {
	old := checkRunFixture("build", "COMPLETED", strPtr("FAILURE"), nil)
	newer := checkRunFixture("build", "QUEUED", nil, nil)
	newer["databaseId"] = 9
	suite := func(app, workflow, event string) map[string]any {
		return map[string]any{"app": map[string]any{"id": app},
			"workflowRun": map[string]any{"databaseId": 7, "event": event,
				"workflow": map[string]any{"id": workflow, "name": "CI"}}}
	}
	copyWith := func(source map[string]any, overrides map[string]any) map[string]any {
		copy := map[string]any{}
		for key, value := range source {
			copy[key] = value
		}
		for key, value := range overrides {
			copy[key] = value
		}
		return copy
	}
	snapshot := single(t, pullRequestNodeFixture(1, nil, []any{
		old, newer, copyWith(old, map[string]any{"databaseId": 2}),
		copyWith(old, map[string]any{"checkSuite": suite("github-actions", "ci", "push")}),
		copyWith(old, map[string]any{"checkSuite": suite("github-actions", "other-workflow", "pull_request")}),
		copyWith(old, map[string]any{"checkSuite": suite("other-app", "ci", "pull_request")}),
		statusContextFixture("build", "FAILURE"),
		copyWith(statusContextFixture("build", "SUCCESS"), map[string]any{"createdAt": "2026-10-10T00:00:00Z"}),
	}, nil), nil)
	states := []forge.CheckState{}
	for _, check := range snapshot.Checks {
		states = append(states, check.State)
	}
	if !reflect.DeepEqual(states, []forge.CheckState{forge.CheckPending, forge.CheckFailure, forge.CheckFailure,
		forge.CheckFailure, forge.CheckSuccess}) {
		t.Fatalf("states = %v", states)
	}
}

func TestSnapshotUsesRunIDForEqualStartTimes(t *testing.T) {
	first := checkRunFixture("test", "COMPLETED", strPtr("FAILURE"), nil)
	second := checkRunFixture("test", "COMPLETED", strPtr("SUCCESS"), nil)
	second["databaseId"] = 2
	snapshot := single(t, pullRequestNodeFixture(1, nil, []any{first, second}, nil), nil)
	if len(snapshot.Checks) != 1 || snapshot.Checks[0].State != forge.CheckSuccess {
		t.Fatalf("checks = %+v", snapshot.Checks)
	}
}

func TestSnapshotSummarizesLatestRun(t *testing.T) {
	cases := []struct {
		status     string
		conclusion *string
		want       forge.ChecksRollup
	}{
		{"QUEUED", nil, forge.RollupPending},
		{"COMPLETED", strPtr("SUCCESS"), forge.RollupSuccess},
		{"COMPLETED", strPtr("CANCELLED"), forge.RollupFailure},
		{"COMPLETED", strPtr("ACTION_REQUIRED"), forge.RollupFailure},
	}
	for _, entry := range cases {
		old := checkRunFixture("build", "COMPLETED", strPtr("FAILURE"), nil)
		newer := checkRunFixture("build", entry.status, entry.conclusion, nil)
		newer["databaseId"] = 2
		snapshot := single(t, pullRequestNodeFixture(1, nil, []any{old, newer}, strPtr("FAILURE")), nil)
		if len(snapshot.Checks) != 1 || snapshot.ChecksRollup != entry.want {
			t.Fatalf("%s/%v: checks %+v rollup %s", entry.status, entry.conclusion, snapshot.Checks, snapshot.ChecksRollup)
		}
	}
}

func TestSnapshotDoesNotReportUnknownConclusionAsPassing(t *testing.T) {
	for _, conclusion := range []*string{nil, strPtr("STALE"), strPtr("FUTURE_CONCLUSION")} {
		snapshot := single(t, pullRequestNodeFixture(1, nil, []any{checkRunFixture("build", "COMPLETED", conclusion, nil)}, strPtr("SUCCESS")), nil)
		if snapshot.ChecksRollup != forge.RollupPending {
			t.Fatalf("conclusion %v: rollup = %s", conclusion, snapshot.ChecksRollup)
		}
	}
}

func TestSnapshotRetainsUnrankedRunsByNodeID(t *testing.T) {
	queued := checkRunFixture("build", "QUEUED", nil, nil)
	queued["id"], queued["databaseId"] = "queued", nil
	failed := checkRunFixture("build", "COMPLETED", strPtr("FAILURE"), nil)
	failed["id"], failed["databaseId"] = "failed", nil
	passed := checkRunFixture("build", "COMPLETED", strPtr("SUCCESS"), nil)
	passed["databaseId"] = 9
	snapshot := single(t, pullRequestNodeFixture(1, nil, []any{queued, failed, queued, passed}, nil), nil)
	states := []forge.CheckState{}
	for _, check := range snapshot.Checks {
		states = append(states, check.State)
	}
	if !reflect.DeepEqual(states, []forge.CheckState{forge.CheckPending, forge.CheckFailure, forge.CheckSuccess}) ||
		snapshot.ChecksRollup != forge.RollupFailure || snapshot.ChecksTruncated {
		t.Fatalf("states %v rollup %s truncated %v", states, snapshot.ChecksRollup, snapshot.ChecksTruncated)
	}
	if got := single(t, pullRequestNodeFixture(1, nil, []any{queued, passed}, nil), nil); got.ChecksRollup != forge.RollupPending {
		t.Fatalf("queued rollup = %s", got.ChecksRollup)
	}
	if got := single(t, pullRequestNodeFixture(1, nil, []any{failed}, nil), nil); got.ChecksRollup != forge.RollupFailure {
		t.Fatalf("failed rollup = %s", got.ChecksRollup)
	}
}

func TestSnapshotReportsMalformedKnownCheck(t *testing.T) {
	for _, databaseID := range []any{-1, "1"} {
		context := checkRunFixture("build", "COMPLETED", strPtr("SUCCESS"), nil)
		context["databaseId"] = databaseID
		node := pullRequestNodeFixture(1, nil, []any{context}, nil)
		query, err := SnapshotQueryOf([]forge.ChangeRequestRef{pull(1)}, maxThreads)
		if err != nil {
			t.Fatal(err)
		}
		body := parsed(map[string]any{"data": map[string]any{"r0": map[string]any{
			"squashMergeAllowed": true, "mergeCommitAllowed": true, "rebaseMergeAllowed": false,
			"viewerPermission": "WRITE", "viewerDefaultMergeMethod": "MERGE", "p0": node}}})
		result := mapSnapshotResponse(body, query, noMorePages(t))[forge.ChangeRequestKeyOf(pull(1))]
		if result.Failure == nil || result.Failure.Message != "unexpected GitHub check fields" {
			t.Fatalf("databaseId %v: %+v", databaseID, result)
		}
	}
}

func TestSnapshotPreservesRawRollupWithUnknownContext(t *testing.T) {
	for _, state := range []string{"FAILURE", "PENDING"} {
		snapshot := single(t, pullRequestNodeFixture(1, nil, []any{
			checkRunFixture("build", "COMPLETED", strPtr("SUCCESS"), nil),
			map[string]any{"__typename": "FutureContext"},
		}, strPtr(state)), nil)
		want := forge.RollupPending
		if state == "FAILURE" {
			want = forge.RollupFailure
		}
		if snapshot.ChecksRollup != want || snapshot.ChecksTruncated {
			t.Fatalf("state %s: rollup %s truncated %v", state, snapshot.ChecksRollup, snapshot.ChecksTruncated)
		}
	}
}

func TestSnapshotMapsStateAndMergeability(t *testing.T) {
	for state, want := range map[string]forge.ChangeRequestState{"OPEN": forge.StateOpen, "CLOSED": forge.StateClosed, "MERGED": forge.StateMerged} {
		if got := single(t, pullRequestNodeFixture(1, map[string]any{"state": state}, nil, nil), nil); got.State != want {
			t.Fatalf("state %s = %s", state, got.State)
		}
	}
	for value, want := range map[string]forge.Mergeability{"MERGEABLE": forge.Mergeable, "CONFLICTING": forge.Conflicting, "UNKNOWN": forge.Unknown} {
		if got := single(t, pullRequestNodeFixture(1, map[string]any{"mergeable": value}, nil, nil), nil); got.Mergeability != want {
			t.Fatalf("mergeable %s = %s", value, got.Mergeability)
		}
	}
	for value, want := range map[string]forge.ReviewDecision{"APPROVED": forge.DecisionApproved,
		"CHANGES_REQUESTED": forge.DecisionChangesRequested, "REVIEW_REQUIRED": forge.DecisionReviewRequired} {
		if got := single(t, pullRequestNodeFixture(1, map[string]any{"reviewDecision": value}, nil, nil), nil); got.ReviewDecision != want {
			t.Fatalf("review decision %s = %s", value, got.ReviewDecision)
		}
	}
	if got := single(t, pullRequestNodeFixture(1, nil, nil, nil), nil); got.ReviewDecision != forge.DecisionNone {
		t.Fatalf("null decision = %s", got.ReviewDecision)
	}
}

func TestSnapshotMapsCheckRunStates(t *testing.T) {
	cases := []struct {
		status     string
		conclusion *string
		want       forge.CheckState
	}{
		{"COMPLETED", strPtr("SUCCESS"), forge.CheckSuccess}, {"COMPLETED", strPtr("FAILURE"), forge.CheckFailure},
		{"COMPLETED", strPtr("TIMED_OUT"), forge.CheckFailure}, {"COMPLETED", strPtr("STARTUP_FAILURE"), forge.CheckFailure},
		{"COMPLETED", strPtr("ACTION_REQUIRED"), forge.CheckFailure}, {"COMPLETED", strPtr("CANCELLED"), forge.CheckCancelled},
		{"COMPLETED", strPtr("SKIPPED"), forge.CheckSkipped}, {"COMPLETED", strPtr("NEUTRAL"), forge.CheckNeutral},
		{"COMPLETED", strPtr("STALE"), forge.CheckPending}, {"COMPLETED", nil, forge.CheckPending},
		{"COMPLETED", strPtr("FUTURE_CONCLUSION"), forge.CheckPending}, {"IN_PROGRESS", nil, forge.CheckPending},
		{"QUEUED", nil, forge.CheckPending},
	}
	for _, entry := range cases {
		snapshot := single(t, pullRequestNodeFixture(1, nil, []any{
			checkRunFixture("build", entry.status, entry.conclusion, nil)}, nil), nil)
		if len(snapshot.Checks) != 1 || snapshot.Checks[0].State != entry.want {
			t.Fatalf("%s/%v = %+v", entry.status, entry.conclusion, snapshot.Checks)
		}
	}
}

func TestSnapshotMapsStatusContexts(t *testing.T) {
	for state, want := range map[string]forge.CheckState{"SUCCESS": forge.CheckSuccess, "FAILURE": forge.CheckFailure,
		"ERROR": forge.CheckFailure, "PENDING": forge.CheckPending, "EXPECTED": forge.CheckPending} {
		snapshot := single(t, pullRequestNodeFixture(1, nil, []any{statusContextFixture("deploy", state)}, nil), nil)
		wantCheck := forge.ChangeRequestCheck{Name: "deploy", State: want}
		if len(snapshot.Checks) != 1 || !reflect.DeepEqual(snapshot.Checks[0], wantCheck) {
			t.Fatalf("state %s = %+v", state, snapshot.Checks)
		}
	}
}

func TestSnapshotMapsRollups(t *testing.T) {
	for state, want := range map[string]forge.ChecksRollup{"SUCCESS": forge.RollupSuccess, "FAILURE": forge.RollupFailure,
		"ERROR": forge.RollupFailure, "PENDING": forge.RollupPending, "EXPECTED": forge.RollupPending} {
		if got := single(t, pullRequestNodeFixture(1, nil, nil, strPtr(state)), nil); got.ChecksRollup != want {
			t.Fatalf("rollup %s = %s", state, got.ChecksRollup)
		}
	}
	if got := single(t, pullRequestNodeFixture(1, map[string]any{"commits": map[string]any{"nodes": []any{}}}, nil, nil), nil); got.ChecksRollup != forge.RollupNone {
		t.Fatalf("none rollup = %s", got.ChecksRollup)
	}
}

func TestSnapshotReadsWorkflowsOnlyWhenReported(t *testing.T) {
	noRun := checkRunFixture("a", "COMPLETED", strPtr("SUCCESS"), nil)
	noRun["checkSuite"] = map[string]any{"app": map[string]any{"id": "github-actions"}, "workflowRun": nil}
	noSuite := checkRunFixture("b", "COMPLETED", strPtr("SUCCESS"), nil)
	noSuite["checkSuite"] = nil
	snapshot := single(t, pullRequestNodeFixture(1, nil, []any{
		noRun, noSuite,
		map[string]any{"__typename": "FutureContext", "name": "c"},
	}, nil), nil)
	pairs := [][2]any{}
	for _, check := range snapshot.Checks {
		var workflow any
		if check.Workflow != nil {
			workflow = *check.Workflow
		}
		pairs = append(pairs, [2]any{check.Name, workflow})
	}
	want := [][2]any{{"a", nil}, {"b", nil}}
	if !reflect.DeepEqual(pairs, want) {
		t.Fatalf("pairs = %v", pairs)
	}
}

func TestSnapshotOffersMergeOnlyWhenGitHubWould(t *testing.T) {
	cases := []struct {
		node     map[string]any
		settings map[string]any
		ready    bool
	}{
		{map[string]any{}, nil, true},
		{map[string]any{"mergeStateStatus": "HAS_HOOKS"}, nil, true},
		{map[string]any{"mergeStateStatus": "UNSTABLE"}, nil, true},
		{map[string]any{"mergeStateStatus": "BLOCKED"}, nil, false},
		{map[string]any{"mergeStateStatus": "BEHIND"}, nil, false},
		{map[string]any{"mergeStateStatus": "DIRTY"}, nil, false},
		{map[string]any{"mergeStateStatus": "UNKNOWN"}, nil, false},
		{map[string]any{"isDraft": true}, nil, false},
		{map[string]any{"state": "MERGED"}, nil, false},
		{map[string]any{"state": "CLOSED"}, nil, false},
		{map[string]any{}, map[string]any{"viewerPermission": "MAINTAIN"}, true},
		{map[string]any{}, map[string]any{"viewerPermission": "ADMIN"}, true},
		{map[string]any{}, map[string]any{"viewerPermission": "TRIAGE"}, false},
		{map[string]any{}, map[string]any{"viewerPermission": "READ"}, false},
		{map[string]any{}, map[string]any{"viewerPermission": nil}, false},
	}
	for _, entry := range cases {
		if got := single(t, pullRequestNodeFixture(1, entry.node, nil, nil), entry.settings).MergeReady; got != entry.ready {
			t.Fatalf("node %v settings %v: mergeReady = %v", entry.node, entry.settings, got)
		}
	}
}

func TestSnapshotListsAllowedMergeMethods(t *testing.T) {
	cases := []struct {
		settings map[string]any
		methods  []forge.MergeMethod
	}{
		{map[string]any{"rebaseMergeAllowed": true, "viewerDefaultMergeMethod": "REBASE"},
			[]forge.MergeMethod{forge.MergeMethodRebase, forge.MergeMethodSquash, forge.MergeMethodMerge}},
		{map[string]any{"rebaseMergeAllowed": true, "viewerDefaultMergeMethod": "SQUASH"},
			[]forge.MergeMethod{forge.MergeMethodSquash, forge.MergeMethodMerge, forge.MergeMethodRebase}},
		{map[string]any{"mergeCommitAllowed": false, "rebaseMergeAllowed": true},
			[]forge.MergeMethod{forge.MergeMethodSquash, forge.MergeMethodRebase}},
		{map[string]any{"squashMergeAllowed": false, "mergeCommitAllowed": false, "rebaseMergeAllowed": false},
			[]forge.MergeMethod{}},
	}
	for _, entry := range cases {
		if got := single(t, pullRequestNodeFixture(1, nil, nil, nil), entry.settings).MergeMethods; !reflect.DeepEqual(got, entry.methods) {
			t.Fatalf("settings %v: methods = %v", entry.settings, got)
		}
	}
}

func TestSnapshotOffersNoMergeWithoutReadableSettings(t *testing.T) {
	snapshot := singleWithoutSettings(t, pullRequestNodeFixture(1, nil, nil, nil))
	if snapshot.MergeReady || len(snapshot.MergeMethods) != 0 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	broken := single(t, pullRequestNodeFixture(1, nil, nil, nil), map[string]any{"squashMergeAllowed": "yes"})
	if broken.MergeReady || len(broken.MergeMethods) != 0 {
		t.Fatalf("broken settings = %+v", broken)
	}
}

func TestSnapshotQueryReadsAutoMergeFields(t *testing.T) {
	query, err := SnapshotQueryOf([]forge.ChangeRequestRef{pull(1)}, maxThreads)
	if err != nil {
		t.Fatal(err)
	}
	want := "viewerCanEnableAutoMerge viewerCanDisableAutoMerge isMergeQueueEnabled autoMergeRequest { mergeMethod enabledBy { login } }"
	if !strings.Contains(query.Document, want) {
		t.Fatal("document lacks the auto-merge fields")
	}
}

func TestSnapshotReportsAutoMerge(t *testing.T) {
	cases := []struct {
		node map[string]any
		want forge.ChangeRequestAutoMerge
	}{
		{map[string]any{"mergeStateStatus": "BLOCKED", "viewerCanEnableAutoMerge": true},
			forge.ChangeRequestAutoMerge{CanEnable: true}},
		{map[string]any{"viewerCanDisableAutoMerge": true, "autoMergeRequest": map[string]any{
			"mergeMethod": "SQUASH", "enabledBy": map[string]any{"login": "mona"}}},
			forge.ChangeRequestAutoMerge{Enabled: true, Method: methodPtr(forge.MergeMethodSquash),
				EnabledBy: strPtr("mona"), CanDisable: true}},
		{map[string]any{"autoMergeRequest": map[string]any{"mergeMethod": "MERGE", "enabledBy": nil}},
			forge.ChangeRequestAutoMerge{Enabled: true, Method: methodPtr(forge.MergeMethodMerge)}},
		{map[string]any{"viewerCanEnableAutoMerge": true, "isMergeQueueEnabled": true},
			forge.ChangeRequestAutoMerge{}},
	}
	for _, entry := range cases {
		got := single(t, pullRequestNodeFixture(1, entry.node, nil, nil), nil).AutoMerge
		if !reflect.DeepEqual(got, &entry.want) {
			t.Fatalf("node %v: autoMerge = %+v", entry.node, got)
		}
	}
	for method, want := range map[string]*forge.MergeMethod{"SQUASH": methodPtr(forge.MergeMethodSquash),
		"MERGE": methodPtr(forge.MergeMethodMerge), "REBASE": methodPtr(forge.MergeMethodRebase), "FUTURE_METHOD": nil} {
		got := single(t, pullRequestNodeFixture(1, map[string]any{"autoMergeRequest": map[string]any{
			"mergeMethod": method, "enabledBy": map[string]any{"login": "mona"}}}, nil, nil), nil).AutoMerge
		if !reflect.DeepEqual(got.Method, want) {
			t.Fatalf("method %s = %v", method, got.Method)
		}
	}
}

func TestSnapshotKeepsHiddenAuthorDraftsAndMissingRollup(t *testing.T) {
	snapshot := single(t, pullRequestNodeFixture(1, map[string]any{"isDraft": true, "author": nil}, nil, nil), nil)
	if !snapshot.Draft || snapshot.Author != nil {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	noCommits := single(t, pullRequestNodeFixture(1, map[string]any{"commits": map[string]any{"nodes": []any{}}}, nil, nil), nil)
	if len(noCommits.Checks) != 0 || noCommits.ChecksRollup != forge.RollupNone || noCommits.ChecksTruncated {
		t.Fatalf("no commits = %+v", noCommits)
	}
}

func TestSnapshotMapsPartialErrors(t *testing.T) {
	other := demo
	other.Name = "other"
	query, err := SnapshotQueryOf([]forge.ChangeRequestRef{pull(1), pull(2), pull(7, other)}, maxThreads)
	if err != nil {
		t.Fatal(err)
	}
	body := parsed(map[string]any{
		"data": map[string]any{"r0": map[string]any{"p0": pullRequestNodeFixture(1, nil, nil, nil), "p1": nil}, "r1": nil},
		"errors": []any{
			map[string]any{"type": "NOT_FOUND", "path": []any{"r0", "p1"}, "locations": []any{map[string]any{"line": 1, "column": 72}},
				"message": "Could not resolve to a PullRequest with the number of 2."},
			map[string]any{"type": "FORBIDDEN", "path": []any{"r1"}, "message": "Resource not accessible by integration"},
		},
	})
	results := mapSnapshotResponse(body, query, noMorePages(t))
	if results[forge.ChangeRequestKeyOf(pull(1))].Failure != nil {
		t.Fatal("pull 1 must map")
	}
	if got := results[forge.ChangeRequestKeyOf(pull(2))].Failure; got == nil || got.Code != forge.FailureNotFound ||
		got.Message != "Could not resolve to a PullRequest with the number of 2." {
		t.Fatalf("pull 2 = %+v", got)
	}
	if got := results[forge.ChangeRequestKeyOf(pull(7, other))].Failure; got == nil || got.Code != forge.FailureUnavailable ||
		got.Message != "Resource not accessible by integration" {
		t.Fatalf("pull 7 = %+v", got)
	}
}

func TestSnapshotAppliesPathlessErrorsToEveryTarget(t *testing.T) {
	query, err := SnapshotQueryOf([]forge.ChangeRequestRef{pull(1), pull(2)}, maxThreads)
	if err != nil {
		t.Fatal(err)
	}
	body := parsed(map[string]any{"data": nil, "errors": []any{map[string]any{"message": "API rate limit exceeded"}}})
	results := mapSnapshotResponse(body, query, noMorePages(t))
	for _, result := range results {
		if result.Failure == nil || result.Failure.Message != "API rate limit exceeded" ||
			result.Failure.Code != forge.FailureUnavailable {
			t.Fatalf("result = %+v", result)
		}
	}
}

func TestSnapshotReportsFragmentPathErrors(t *testing.T) {
	query, err := SnapshotQueryOf([]forge.ChangeRequestRef{pull(1)}, maxThreads)
	if err != nil {
		t.Fatal(err)
	}
	body := parsed(map[string]any{"errors": []any{map[string]any{"path": []any{"fragment ChangeRequestFields", "invalidField"},
		"message": "Field invalidField does not exist"}}})
	results := mapSnapshotResponse(body, query, noMorePages(t))
	for _, result := range results {
		if result.Failure == nil || result.Failure.Message != "Field invalidField does not exist" {
			t.Fatalf("result = %+v", result)
		}
	}
}

func TestSnapshotReportsMissingMalformedAndInvalidBodies(t *testing.T) {
	query, err := SnapshotQueryOf([]forge.ChangeRequestRef{pull(1), pull(2)}, maxThreads)
	if err != nil {
		t.Fatal(err)
	}
	values := func(body any) []forge.ForgeFailure {
		out := []forge.ForgeFailure{}
		for _, target := range query.Targets {
			failure := mapSnapshotResponse(body, query, noMorePages(t))[forge.ChangeRequestKeyOf(target.Ref)].Failure
			out = append(out, *failure)
		}
		return out
	}
	got := values(parsed(map[string]any{"data": map[string]any{"r0": map[string]any{"p0": nil, "p1": map[string]any{"title": 7}}}}))
	want := []forge.ForgeFailure{{Code: forge.FailureNotFound, Message: "pull request not found"},
		{Code: forge.FailureUnavailable, Message: "unexpected pull request fields"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	for _, body := range []any{parsed(map[string]any{}), "not json"} {
		for _, failure := range values(body) {
			if failure.Message != "unexpected GitHub response" {
				t.Fatalf("failure = %+v", failure)
			}
		}
	}
}

func TestSnapshotCountsThreadsAcrossPages(t *testing.T) {
	hundred := func(unresolved int) []bool {
		out := make([]bool, 100)
		for index := range out {
			out[index] = index >= unresolved
		}
		return out
	}
	// counted maps pull request 1, whose first page holds first and whose
	// following pages hold rest, counting at most max threads.
	counted := func(max int, first []bool, rest [][]bool) (forge.Result[forge.ChangeRequestSnapshot], [][3]any) {
		reads := [][3]any{}
		threads := func(id, cursor string, size int) PageResult[threadNodeBrief] {
			reads = append(reads, [3]any{id, cursor, size})
			index, _ := strconv.Atoi(strings.TrimPrefix(cursor, "page-"))
			if index < 1 || index > len(rest) {
				t.Fatalf("unexpected review thread page %s", cursor)
			}
			resolved := rest[index-1]
			nodes := make([]threadNodeBrief, 0, size)
			for _, value := range resolved[:minInt(size, len(resolved))] {
				nodes = append(nodes, threadNodeBrief{IsResolved: value})
			}
			more := index < len(rest) || size < len(resolved)
			var next *string
			if more {
				next = strPtr("page-" + itoa(index+1))
			}
			return forge.Read(pageContent[threadNodeBrief]{Nodes: nodes, PageInfo: pageInfo{HasNextPage: more, EndCursor: next}})
		}
		query, err := SnapshotQueryOf([]forge.ChangeRequestRef{pull(1)}, max)
		if err != nil {
			t.Fatal(err)
		}
		var firstNext *string
		if len(rest) > 0 {
			firstNext = strPtr("page-1")
		}
		node := pullRequestNodeFixture(1, map[string]any{"reviewThreads": threadFixture(first, firstNext)}, nil, nil)
		settings := repositorySettingsFixture(nil)
		settings["p0"] = node
		body := parsed(map[string]any{"data": map[string]any{"r0": settings}})
		result := mapSnapshotResponse(body, query, SnapshotPages{Threads: threads})[forge.ChangeRequestKeyOf(pull(1))]
		return result, reads
	}
	result, reads := counted(maxThreads, hundred(1), [][]bool{hundred(2), {false, true, false}})
	if result.Failure != nil || result.Value.UnresolvedThreads != 5 || result.Value.ThreadsTruncated {
		t.Fatalf("result = %+v", result)
	}
	if !reflect.DeepEqual(reads, [][3]any{{"pull-1", "page-1", 100}, {"pull-1", "page-2", 100}}) {
		t.Fatalf("reads = %v", reads)
	}
	bounded := []struct {
		max        int
		unresolved int
		truncated  bool
		sizes      []any
	}{
		{203, 5, false, []any{100, 3}},
		{202, 4, true, []any{100, 2}},
		{150, 3, true, []any{50}},
	}
	for _, entry := range bounded {
		result, reads := counted(entry.max, hundred(1), [][]bool{hundred(2), {false, true, false}})
		if result.Failure != nil || result.Value.UnresolvedThreads != entry.unresolved || result.Value.ThreadsTruncated != entry.truncated {
			t.Fatalf("max %d: %+v", entry.max, result)
		}
		sizes := []any{}
		for _, read := range reads {
			sizes = append(sizes, read[2])
		}
		if !reflect.DeepEqual(sizes, entry.sizes) {
			t.Fatalf("max %d: sizes = %v, want %v", entry.max, sizes, entry.sizes)
		}
	}
	small, reads := counted(2, []bool{false, false}, [][]bool{{false}})
	if small.Failure != nil || small.Value.UnresolvedThreads != 2 || !small.Value.ThreadsTruncated || len(reads) != 0 {
		t.Fatalf("small bound: result %+v reads %v", small, reads)
	}
	query, err := SnapshotQueryOf([]forge.ChangeRequestRef{pull(1)}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(query.Document, "reviewThreads(first: 2)") {
		t.Fatal("a bound below 100 must shrink the first page")
	}
	query, err = SnapshotQueryOf([]forge.ChangeRequestRef{pull(1)}, maxThreads)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(query.Document, "reviewThreads(first: 100)") {
		t.Fatal("the first page is bounded by 100")
	}
}

func TestSnapshotFailsAThreadPageThatDoesNotAdvance(t *testing.T) {
	query, err := SnapshotQueryOf([]forge.ChangeRequestRef{pull(1), pull(2)}, maxThreads)
	if err != nil {
		t.Fatal(err)
	}
	settings := repositorySettingsFixture(nil)
	settings["p0"] = pullRequestNodeFixture(1, map[string]any{"reviewThreads": threadFixture([]bool{false}, strPtr("page-1"))}, nil, nil)
	settings["p1"] = pullRequestNodeFixture(2, nil, nil, nil)
	body := parsed(map[string]any{"data": map[string]any{"r0": settings}})
	for _, page := range []PageResult[threadNodeBrief]{
		forge.Failed[pageContent[threadNodeBrief]](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "Rate limited"}),
		forge.Read(pageContent[threadNodeBrief]{Nodes: []threadNodeBrief{{}}, PageInfo: pageInfo{HasNextPage: true, EndCursor: strPtr("page-1")}}),
		forge.Read(pageContent[threadNodeBrief]{Nodes: nil, PageInfo: pageInfo{HasNextPage: true, EndCursor: nil}}),
	} {
		results := mapSnapshotResponse(body, query, SnapshotPages{Threads: func(string, string, int) PageResult[threadNodeBrief] {
			return page
		}})
		if got := results[forge.ChangeRequestKeyOf(pull(1))].Failure; got == nil {
			t.Fatalf("pull 1 must fail for %+v", page)
		}
		if got := results[forge.ChangeRequestKeyOf(pull(2))].Failure; got != nil {
			t.Fatalf("pull 2 must map: %+v", got)
		}
	}
}

func TestMapCheckPageResponse(t *testing.T) {
	page := map[string]any{"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
		"nodes": []any{statusContextFixture("ci", "SUCCESS")}}
	result := MapCheckPageResponse(parsed(map[string]any{"data": map[string]any{"node": map[string]any{"contexts": page}}}))
	if result.Failure != nil || len(result.Value.Nodes) != 1 || !reflect.DeepEqual(result.Value.Nodes[0], parsed(statusContextFixture("ci", "SUCCESS"))) {
		t.Fatalf("result = %+v", result)
	}
	cases := []struct {
		body    any
		message string
	}{
		{map[string]any{"data": map[string]any{"node": nil}}, "GitHub check page is unavailable"},
		{map[string]any{"errors": []any{map[string]any{"message": "Rate limited"}}}, "Rate limited"},
		{map[string]any{"data": map[string]any{"node": map[string]any{"contexts": map[string]any{}}}}, "unexpected GitHub check page"},
	}
	for _, entry := range cases {
		result := MapCheckPageResponse(parsed(entry.body))
		if result.Failure == nil || result.Failure.Message != entry.message || result.Failure.Code != forge.FailureUnavailable {
			t.Fatalf("body %v: %+v", entry.body, result)
		}
	}
}

func TestMapThreadPageResponse(t *testing.T) {
	page := threadFixture([]bool{true, false}, strPtr("next"))
	result := MapThreadPageResponse(parsed(map[string]any{"data": map[string]any{"node": map[string]any{"reviewThreads": page}}}))
	if result.Failure != nil || len(result.Value.Nodes) != 2 {
		t.Fatalf("result = %+v", result)
	}
	cases := []struct {
		body    any
		message string
	}{
		{map[string]any{"data": map[string]any{"node": nil}}, "GitHub review thread page is unavailable"},
		{map[string]any{"data": map[string]any{"node": map[string]any{"reviewThreads": threadFixture([]bool{true}, nil)}},
			"errors": []any{map[string]any{"message": "Rate limited"}}}, "Rate limited"},
		{map[string]any{"data": map[string]any{"node": map[string]any{"reviewThreads": map[string]any{"nodes": []any{}}}}},
			"unexpected GitHub review thread page"},
	}
	for _, entry := range cases {
		result := MapThreadPageResponse(parsed(entry.body))
		if result.Failure == nil || result.Failure.Message != entry.message {
			t.Fatalf("body %v: %+v", entry.body, result)
		}
	}
}

func TestMapPullRequestCommitsResponse(t *testing.T) {
	answer := func(head, base string) any {
		return parsed(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
			"headRefOid": head, "baseRefOid": base}}}})
	}
	if got, ok := MapPullRequestCommitsResponse(answer(rep("a", 40), rep("b", 64))); !ok || got.Head != rep("a", 40) || got.Base != rep("b", 64) {
		t.Fatalf("got %+v %v", got, ok)
	}
	for _, body := range []any{
		answer(rep("a", 40), "main"),
		answer("HEAD", rep("b", 40)),
		parsed(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": nil}}}),
		"not json",
	} {
		if _, ok := MapPullRequestCommitsResponse(body); ok {
			t.Fatalf("body %v must not map", body)
		}
	}
}

func TestMapHeadResponse(t *testing.T) {
	body := func(defaultBranch any, nodes []any) any {
		return parsed(map[string]any{"data": map[string]any{"repository": map[string]any{
			"defaultBranchRef": defaultBranch, "pullRequests": map[string]any{"nodes": nodes}}}})
	}
	refs, err := MapHeadResponse(body(map[string]any{"name": "master"}, []any{
		map[string]any{"number": 9, "isCrossRepository": false},
		map[string]any{"number": 8, "isCrossRepository": true}}), demo, "topic")
	if err != nil || !reflect.DeepEqual(refs, []forge.ChangeRequestRef{pull(9)}) {
		t.Fatalf("refs = %v err = %v", refs, err)
	}
	refs, err = MapHeadResponse(body(nil, []any{map[string]any{"number": 9, "isCrossRepository": false}}), demo, "topic")
	if err != nil || !reflect.DeepEqual(refs, []forge.ChangeRequestRef{pull(9)}) {
		t.Fatalf("nil default: refs = %v err = %v", refs, err)
	}
	refs, err = MapHeadResponse(body(map[string]any{"name": "master"}, []any{
		map[string]any{"number": 9, "isCrossRepository": false}}), demo, "master")
	if err != nil || len(refs) != 0 {
		t.Fatalf("default branch: refs = %v err = %v", refs, err)
	}
	if _, err := MapHeadResponse(parsed(map[string]any{"data": map[string]any{"repository": nil}}), demo, "topic"); err == nil ||
		err.Error() != "forge-github: repository octo/demo is not visible" {
		t.Fatalf("invisible repository: %v", err)
	}
	if _, err := MapHeadResponse(parsed(map[string]any{"data": map[string]any{}}), demo, "topic"); err == nil ||
		err.Error() != "forge-github: unexpected GitHub response to the head branch lookup" {
		t.Fatalf("malformed: %v", err)
	}
}

func TestSnapshotListsReviewers(t *testing.T) {
	user := func(login string) map[string]any {
		return map[string]any{"__typename": "User", "login": login, "avatarUrl": "https://avatars.example/" + login}
	}
	review := func(state string, author any, oid *string) map[string]any {
		var commit any
		if oid != nil {
			commit = map[string]any{"oid": *oid}
		}
		return map[string]any{"state": state, "commit": commit, "author": author}
	}
	snapshot := single(t, pullRequestNodeFixture(1, map[string]any{
		"reviewRequests": map[string]any{"totalCount": 4, "nodes": []any{
			map[string]any{"asCodeOwner": false, "requestedReviewer": user("lin")},
			map[string]any{"asCodeOwner": true, "requestedReviewer": map[string]any{
				"__typename": "Team", "combinedSlug": "octo/forge", "avatarUrl": nil}},
			map[string]any{"asCodeOwner": false, "requestedReviewer": map[string]any{
				"__typename": "Bot", "login": "copilot", "avatarUrl": nil}},
			map[string]any{"asCodeOwner": false, "requestedReviewer": map[string]any{"__typename": "Mannequin", "login": "ghost"}},
			map[string]any{"asCodeOwner": false, "requestedReviewer": nil},
		}},
		"latestReviews": map[string]any{"totalCount": 4, "nodes": []any{
			review("COMMENTED", map[string]any{"__typename": "Bot", "login": "review-bot", "avatarUrl": nil}, strPtr(rep("f", 40))),
			review("COMMENTED", user("zhou"), strPtr(rep("e", 40))),
			review("COMMENTED", user("octo"), nil),
			review("PENDING", user("qian"), nil),
			review("COMMENTED", nil, nil),
		}},
		"latestOpinionatedReviews": map[string]any{"totalCount": 2, "nodes": []any{
			review("CHANGES_REQUESTED", user("zhou"), strPtr(rep("e", 40))),
			review("APPROVED", user("LIN"), nil),
		}},
	}, nil, nil), nil)
	approved := forge.VerdictApproved
	commented := forge.VerdictCommented
	changes := forge.VerdictChangesRequested
	want := []forge.ChangeRequestReviewer{
		{Kind: forge.ReviewerUser, Login: "LIN", AvatarURL: strPtr("https://avatars.example/lin"),
			Requested: true, Verdict: &approved},
		{Kind: forge.ReviewerTeam, Login: "octo/forge", Requested: true, CodeOwner: true},
		{Kind: forge.ReviewerBot, Login: "copilot", Requested: true},
		{Kind: forge.ReviewerBot, Login: "review-bot", Verdict: &commented, ReviewedSha: strPtr(rep("f", 40))},
		{Kind: forge.ReviewerUser, Login: "zhou", AvatarURL: strPtr("https://avatars.example/zhou"),
			Verdict: &changes, ReviewedSha: strPtr(rep("e", 40))},
	}
	if !reflect.DeepEqual(snapshot.Reviewers, want) {
		t.Fatalf("reviewers = %+v", snapshot.Reviewers)
	}
	if snapshot.ReviewersTruncated {
		t.Fatal("reviewers must not be truncated")
	}
	for _, overrides := range []map[string]any{
		{"reviewRequests": map[string]any{"totalCount": 30, "nodes": []any{}}},
		{"latestReviews": map[string]any{"totalCount": 30, "nodes": []any{}}},
		{"latestOpinionatedReviews": map[string]any{"totalCount": 30, "nodes": []any{}}},
	} {
		if !single(t, pullRequestNodeFixture(1, overrides, nil, nil), nil).ReviewersTruncated {
			t.Fatalf("%v: reviewers must be truncated", overrides)
		}
	}
}

func TestSnapshotOffersBranchUpdates(t *testing.T) {
	cases := []struct {
		overrides map[string]any
		updates   []forge.BranchUpdateMethod
	}{
		{map[string]any{}, []forge.BranchUpdateMethod{forge.BranchUpdateMerge}},
		{map[string]any{"canBeRebased": true}, []forge.BranchUpdateMethod{forge.BranchUpdateMerge, forge.BranchUpdateRebase}},
		{map[string]any{"mergeable": "CONFLICTING"}, []forge.BranchUpdateMethod{}},
		{map[string]any{"state": "CLOSED"}, []forge.BranchUpdateMethod{}},
		{map[string]any{"viewerCanUpdateBranch": false}, []forge.BranchUpdateMethod{}},
		{map[string]any{"mergeStateStatus": "BLOCKED"}, []forge.BranchUpdateMethod{forge.BranchUpdateMerge}},
	}
	for _, entry := range cases {
		overrides := map[string]any{"viewerCanUpdateBranch": true}
		for key, value := range entry.overrides {
			overrides[key] = value
		}
		if got := single(t, pullRequestNodeFixture(1, overrides, nil, nil), nil).BranchUpdates; !reflect.DeepEqual(got, entry.updates) {
			t.Fatalf("%v: updates = %v", entry.overrides, got)
		}
	}
}

func TestSnapshotReportsPermissions(t *testing.T) {
	cases := []struct {
		permission string
		state      string
		requests   bool
		reruns     bool
	}{
		{"TRIAGE", "OPEN", true, false}, {"WRITE", "OPEN", true, true}, {"READ", "OPEN", false, false}, {"ADMIN", "MERGED", false, true},
	}
	for _, entry := range cases {
		snapshot := single(t, pullRequestNodeFixture(1, map[string]any{"state": entry.state}, nil, nil),
			map[string]any{"viewerPermission": entry.permission})
		if snapshot.CanRequestReviews != entry.requests || snapshot.CanRerunChecks != entry.reruns {
			t.Fatalf("%s/%s = %v/%v", entry.permission, entry.state, snapshot.CanRequestReviews, snapshot.CanRerunChecks)
		}
	}
	none := singleWithoutSettings(t, pullRequestNodeFixture(1, nil, nil, nil))
	if none.CanRequestReviews || none.CanRerunChecks {
		t.Fatal("no settings must grant nothing")
	}
}

func TestSnapshotNamesRerunOnlyForWorkflowRuns(t *testing.T) {
	withoutRun := checkRunFixture("test", "COMPLETED", strPtr("FAILURE"), nil)
	withoutRun["checkSuite"] = map[string]any{"app": map[string]any{"id": "github-actions"}, "workflowRun": nil}
	noDatabase := checkRunFixture("e2e", "COMPLETED", strPtr("FAILURE"), nil)
	noDatabase["checkSuite"] = map[string]any{"app": map[string]any{"id": "github-actions"},
		"workflowRun": map[string]any{"databaseId": nil, "event": "pull_request",
			"workflow": map[string]any{"id": "e2e", "name": "e2e"}}}
	snapshot := single(t, pullRequestNodeFixture(1, nil, []any{
		checkRunFixture("lint", "COMPLETED", strPtr("FAILURE"), nil), withoutRun, noDatabase}, nil), nil)
	pairs := [][2]any{}
	for _, check := range snapshot.Checks {
		var rerun any
		if check.Rerun != nil {
			rerun = string(*check.Rerun)
		}
		pairs = append(pairs, [2]any{check.Name, rerun})
	}
	want := [][2]any{{"lint", "actions:7"}, {"test", nil}, {"e2e", nil}}
	if !reflect.DeepEqual(pairs, want) {
		t.Fatalf("pairs = %v", pairs)
	}
	if run, ok := actionsRunOf("actions:7"); !ok || run != 7 {
		t.Fatalf("actionsRunOf = %v %v", run, ok)
	}
	if _, ok := actionsRunOf("status:7"); ok {
		t.Fatal("a status identity names no rerun")
	}
}

func TestSnapshotMapsClosingIssues(t *testing.T) {
	snapshot := single(t, pullRequestNodeFixture(1, map[string]any{
		"closingIssuesReferences": map[string]any{"totalCount": 3, "nodes": []any{
			map[string]any{"number": 6, "title": "Show progress", "state": "OPEN",
				"url": "https://github.com/octo/demo/issues/6", "repository": map[string]any{"name": "demo", "owner": map[string]any{"login": "octo"}}},
			map[string]any{"number": 2, "title": "Rerun", "state": "CLOSED",
				"url": "https://github.com/octo/tracker/issues/2", "repository": map[string]any{"name": "tracker", "owner": map[string]any{"login": "octo"}}},
		}},
	}, nil, nil), nil)
	tracker := demo
	tracker.Name = "tracker"
	want := []forge.ChangeRequestIssue{
		{Repository: demo, Number: 6, Title: "Show progress", State: "open", URL: "https://github.com/octo/demo/issues/6"},
		{Repository: tracker, Number: 2, Title: "Rerun", State: "closed", URL: "https://github.com/octo/tracker/issues/2"},
	}
	if !reflect.DeepEqual(snapshot.ClosingIssues, want) || !snapshot.ClosingIssuesTruncated {
		t.Fatalf("issues = %+v truncated %v", snapshot.ClosingIssues, snapshot.ClosingIssuesTruncated)
	}
}

// methodPtr returns a pointer to value.
func methodPtr(value forge.MergeMethod) *forge.MergeMethod { return &value }
