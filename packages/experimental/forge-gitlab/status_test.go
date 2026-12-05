// Port of DSH tests/status.spec.ts.

package forgegitlab

import (
	"reflect"
	"strings"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// pipelineID is the global id of the head pipeline of the fixture merge request.
const pipelineID = "gid://gitlab/Ci::Pipeline/77"

// mergeRequestNodeJSON is a merge request node as the status query returns it,
// open and mergeable by default.
func mergeRequestNodeJSON(overrides ...map[string]any) map[string]any {
	node := map[string]any{
		"iid": "6", "title": "Add it", "webUrl": "https://" + host + "/group/sub/app/-/merge_requests/6", "state": "opened", "draft": false,
		"updatedAt": "2026-11-10T08:00:00Z", "closedAt": nil, "mergedAt": nil, "author": map[string]any{"username": "octo"},
		"sourceBranch": "feat", "targetBranch": "main", "diffRefs": map[string]any{"baseSha": repeated("b"), "headSha": repeated("a")},
		"diffStatsSummary": map[string]any{"additions": 12, "deletions": 3}, "detailedMergeStatus": "MERGEABLE",
		"mergeStatusEnum": "CAN_BE_MERGED", "conflicts": false, "divergedFromTargetBranch": false, "rebaseInProgress": false,
		"autoMergeEnabled": false, "availableAutoMergeStrategies": []any{}, "mergeUser": nil, "squash": false, "squashOnMerge": false,
		"squashReadOnly": false, "approved": false, "resolvableDiscussionsCount": 3, "resolvedDiscussionsCount": 1,
		"userPermissions": map[string]any{"canMerge": true, "pushToSourceBranch": true, "updateMergeRequest": true},
		"approvedBy":      map[string]any{"pageInfo": map[string]any{"hasNextPage": false}, "nodes": []any{}},
		"reviewers":       map[string]any{"pageInfo": map[string]any{"hasNextPage": false}, "nodes": []any{}},
		"headPipeline": map[string]any{"id": pipelineID, "status": "SUCCESS", "userPermissions": map[string]any{"updatePipeline": true},
			"jobs": map[string]any{"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil}, "nodes": []any{}}},
	}
	for _, override := range overrides {
		for key, value := range override {
			node[key] = value
		}
	}
	return node
}

// nodeOf parses the fixture merge request with overrides.
func nodeOf(t *testing.T, overrides ...map[string]any) MergeRequestNode {
	t.Helper()
	node, ok := ParseMergeRequestNode(jsonValue(t, mergeRequestNodeJSON(overrides...)))
	if !ok {
		t.Fatal("the fixture merge request does not parse")
	}
	return node
}

// jobNode is one job as GitLab returns it.
func jobNode(t *testing.T, name string, status *string, overrides ...map[string]any) JobNode {
	var statusValue any
	if status != nil {
		statusValue = *status
	}
	job := map[string]any{
		"name": name, "status": statusValue, "allowFailure": false, "stage": map[string]any{"name": "test"},
		"webPath": "/group/sub/app/-/jobs/" + name, "startedAt": "2026-11-10T08:01:00Z", "finishedAt": "2026-11-10T08:02:00Z",
	}
	for _, override := range overrides {
		for key, value := range override {
			job[key] = value
		}
	}
	parsed, ok := parseJob(jsonValue(t, job))
	if !ok {
		panic("the fixture job does not parse")
	}
	return parsed
}

// statusParts is the fixture parts with overrides.
func statusParts(t *testing.T, overrides map[string]any, parts StatusParts) StatusParts {
	parts.Ref = merge(6)
	parts.Node = nodeOf(t, overrides)
	if parts.Jobs == nil {
		parts.Jobs = []JobNode{}
	}
	if parts.ClosingIssues == nil {
		parts.ClosingIssues = []forge.ChangeRequestIssue{}
	}
	return parts
}

// snapshotFixture maps the fixture parts.
func snapshotFixture(t *testing.T, overrides map[string]any, parts StatusParts) (forge.ChangeRequestSnapshot, *forge.ForgeFailure) {
	return SnapshotOf(statusParts(t, overrides, parts))
}

func TestStatusQueryReadsEachMergeRequestUnderItsOwnAlias(t *testing.T) {
	query := StatusQuery(2)
	if !strings.Contains(query, "query($jobs: Int!, $p0: ID!, $i0: String!, $p1: ID!, $i1: String!)") {
		t.Error("the query does not declare the aliases' variables")
	}
	if !strings.Contains(query, "m1: project(fullPath: $p1) { mergeRequestsFfOnlyEnabled mergeRequest(iid: $i1) { ...MergeRequestStatus } }") {
		t.Error("the query does not select the second merge request under its alias")
	}
	if !strings.Contains(query, "fragment MergeRequestStatus on MergeRequest") {
		t.Error("the query does not carry the fragment")
	}
	// GitLab lists a job a retry replaced beside its retry unless asked not to.
	if !strings.Contains(query, "jobs(first: $jobs, retried: false)") || !strings.Contains(JobsQuery, "retried: false") {
		t.Error("the queries do not exclude replaced jobs")
	}
	if strings.Index(query, "detailedMergeStatus") > strings.Index(query, "diffStatsSummary") {
		t.Error("diffStatsSummary comes before the merge status")
	}
	if strings.Count(query, "currentUser { username }") != 1 {
		t.Error("the query does not read the signed-in user once")
	}
	if !strings.Contains(query, "autoMergeEnabled availableAutoMergeStrategies mergeUser { username }") {
		t.Error("the query does not read the automatic merge")
	}
}

func TestStatusViewerNamesTheSignedInUser(t *testing.T) {
	cases := []struct {
		data   map[string]any
		viewer *string
	}{
		{map[string]any{"currentUser": map[string]any{"username": "lin"}}, ptr("lin")},
		{map[string]any{"currentUser": nil}, nil},
		{map[string]any{}, nil},
	}
	for _, entry := range cases {
		got := StatusViewer(entry.data)
		if !reflect.DeepEqual(got, entry.viewer) {
			t.Errorf("StatusViewer(%v) = %v; want %v", entry.data, got, entry.viewer)
		}
	}
}

func TestMapsAnOpenMergeableMergeRequest(t *testing.T) {
	snapshot, failure := snapshotFixture(t, nil, StatusParts{Jobs: []JobNode{jobNode(t, "lint", ptr("SUCCESS"))}, ClosingIssuesTruncated: true})
	if failure != nil {
		t.Fatalf("snapshot failure = %v", failure)
	}
	rerun := forge.ForgeCheckID(pipelineID)
	pipelineURL := "https://" + host + "/group/sub/app/-/jobs/lint"
	workflow := "test"
	want := forge.ChangeRequestSnapshot{
		Ref: merge(6), URL: "https://" + host + "/group/sub/app/-/merge_requests/6", Title: "Add it", State: forge.StateOpen,
		Draft: false, Author: ptr("octo"), HeadBranch: "feat", HeadSha: repeated("a"), BaseBranch: "main", BaseSha: ptr(repeated("b")),
		Additions: 12, Deletions: 3, Mergeability: forge.Mergeable, MergeReady: true,
		MergeMethods:  []forge.MergeMethod{forge.MergeMethodMerge, forge.MergeMethodSquash},
		AutoMerge:     &forge.ChangeRequestAutoMerge{Enabled: false},
		BranchUpdates: []forge.BranchUpdateMethod{}, ReviewDecision: forge.DecisionNone,
		Reviewers: []forge.ChangeRequestReviewer{}, ReviewersTruncated: false, CanRequestReviews: true,
		Checks: []forge.ChangeRequestCheck{{Name: "lint", State: forge.CheckSuccess, URL: &pipelineURL, Workflow: &workflow,
			StartedAt: ptr("2026-11-10T08:01:00Z"), CompletedAt: ptr("2026-11-10T08:02:00Z"), Rerun: &rerun}},
		ChecksRollup: forge.RollupSuccess, ChecksTruncated: false, CanRerunChecks: true, UnresolvedThreads: 2,
		ClosingIssues: []forge.ChangeRequestIssue{}, ClosingIssuesTruncated: true, UpdatedAt: "2026-11-10T08:00:00Z",
	}
	if !reflect.DeepEqual(snapshot, want) {
		t.Errorf("snapshot = %#v\nwant %#v", snapshot, want)
	}
}

func TestMapsStatesCloseTimesAndABareMergeRequest(t *testing.T) {
	merged, _ := snapshotFixture(t, map[string]any{"state": "merged", "mergedAt": "M", "closedAt": "C", "divergedFromTargetBranch": true}, StatusParts{})
	if merged.State != forge.StateMerged || merged.ClosedAt == nil || *merged.ClosedAt != "M" || merged.MergeReady ||
		len(merged.BranchUpdates) != 0 || merged.CanRequestReviews || merged.CanRerunChecks {
		t.Errorf("merged = %+v", merged)
	}
	fallback, _ := snapshotFixture(t, map[string]any{"state": "merged", "mergedAt": nil, "closedAt": "C"}, StatusParts{})
	if fallback.ClosedAt == nil || *fallback.ClosedAt != "C" {
		t.Errorf("merged without a merge time = %v", fallback.ClosedAt)
	}
	closed, _ := snapshotFixture(t, map[string]any{"state": "closed", "closedAt": "C"}, StatusParts{})
	if closed.State != forge.StateClosed || closed.ClosedAt == nil || *closed.ClosedAt != "C" {
		t.Errorf("closed = %+v", closed)
	}
	locked, _ := snapshotFixture(t, map[string]any{"state": "locked"}, StatusParts{})
	if locked.State != forge.StateOpen {
		t.Errorf("locked state = %q", locked.State)
	}
	bare, _ := snapshotFixture(t, map[string]any{
		"author": nil, "diffRefs": map[string]any{"baseSha": nil, "headSha": repeated("a")}, "diffStatsSummary": nil,
		"resolvableDiscussionsCount": nil, "resolvedDiscussionsCount": 2, "detailedMergeStatus": nil, "approvedBy": nil, "headPipeline": nil,
	}, StatusParts{})
	if bare.Author != nil || bare.Additions != 0 || bare.Deletions != 0 || bare.UnresolvedThreads != 0 ||
		bare.Mergeability != forge.Unknown || bare.ChecksRollup != forge.RollupNone || bare.ReviewersTruncated || bare.CanRerunChecks {
		t.Errorf("bare = %+v", bare)
	}
	if bare.BaseSha != nil {
		t.Error("a merge request without a base names one")
	}
	four, _ := snapshotFixture(t, map[string]any{"resolvableDiscussionsCount": 4, "resolvedDiscussionsCount": nil}, StatusParts{})
	if four.UnresolvedThreads != 4 {
		t.Errorf("unresolved threads = %d", four.UnresolvedThreads)
	}
}

func TestRefusesAMergeRequestWithoutADiff(t *testing.T) {
	_, failure := snapshotFixture(t, map[string]any{"diffRefs": nil}, StatusParts{})
	want := forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "merge request 6 has no diff yet"}
	if failure == nil || *failure != want {
		t.Fatalf("failure = %v; want %+v", failure, want)
	}
}

func TestDecidesMergeabilityAndReadiness(t *testing.T) {
	cases := []struct {
		overrides    map[string]any
		mergeability forge.Mergeability
		mergeReady   bool
	}{
		{map[string]any{"conflicts": true}, forge.Conflicting, false},
		{map[string]any{"detailedMergeStatus": "CONFLICT"}, forge.Conflicting, false},
		{map[string]any{"detailedMergeStatus": "CHECKING"}, forge.Unknown, false},
		{map[string]any{"detailedMergeStatus": "UNCHECKED", "conflicts": true}, forge.Unknown, false},
		{map[string]any{"detailedMergeStatus": "CONFLICT", "mergeStatusEnum": "CANNOT_BE_MERGED_RECHECK"}, forge.Unknown, false},
		{map[string]any{"mergeStatusEnum": "CHECKING"}, forge.Unknown, false},
		{map[string]any{"detailedMergeStatus": "CONFLICT", "mergeStatusEnum": nil}, forge.Conflicting, false},
		{map[string]any{"detailedMergeStatus": "NEED_REBASE"}, forge.Mergeable, false},
		{map[string]any{"draft": true}, forge.Mergeable, false},
		{map[string]any{"userPermissions": map[string]any{"canMerge": false, "pushToSourceBranch": true, "updateMergeRequest": true}}, forge.Mergeable, false},
	}
	for _, entry := range cases {
		snapshot, _ := snapshotFixture(t, entry.overrides, StatusParts{})
		if snapshot.Mergeability != entry.mergeability || snapshot.MergeReady != entry.mergeReady {
			t.Errorf("%v: mergeability = %q, ready = %v", entry.overrides, snapshot.Mergeability, snapshot.MergeReady)
		}
	}
}

func TestOffersARebaseOnlyWhenTheBranchesDivergedCleanly(t *testing.T) {
	cases := []struct {
		overrides map[string]any
		updates   []forge.BranchUpdateMethod
	}{
		{map[string]any{"divergedFromTargetBranch": true}, []forge.BranchUpdateMethod{forge.BranchUpdateRebase}},
		{map[string]any{"divergedFromTargetBranch": true, "rebaseInProgress": true}, []forge.BranchUpdateMethod{}},
		{map[string]any{"divergedFromTargetBranch": true, "conflicts": true}, []forge.BranchUpdateMethod{}},
		{map[string]any{"divergedFromTargetBranch": true, "userPermissions": map[string]any{"canMerge": true, "pushToSourceBranch": false, "updateMergeRequest": true}}, []forge.BranchUpdateMethod{}},
		{map[string]any{"divergedFromTargetBranch": false}, []forge.BranchUpdateMethod{}},
	}
	for _, entry := range cases {
		snapshot, _ := snapshotFixture(t, entry.overrides, StatusParts{})
		if !reflect.DeepEqual(snapshot.BranchUpdates, entry.updates) {
			t.Errorf("%v: branch updates = %v; want %v", entry.overrides, snapshot.BranchUpdates, entry.updates)
		}
	}
}

func TestOffersToTurnTheAutomaticMergeOn(t *testing.T) {
	waiting := map[string]any{"detailedMergeStatus": "CI_STILL_RUNNING", "availableAutoMergeStrategies": []any{"merge_when_checks_pass"}}
	noMerge := map[string]any{"canMerge": false, "pushToSourceBranch": true, "updateMergeRequest": true}
	cases := []struct {
		overrides map[string]any
		canEnable bool
	}{
		{map[string]any{}, true},
		{map[string]any{"draft": true}, false},
		{map[string]any{"state": "closed"}, false},
		{map[string]any{"userPermissions": noMerge}, false},
		{map[string]any{"autoMergeEnabled": true}, false},
		{map[string]any{"availableAutoMergeStrategies": []any{"merge_train", "add_to_merge_train_when_checks_pass"}}, false},
		{map[string]any{"availableAutoMergeStrategies": []any{}}, false},
		{map[string]any{"availableAutoMergeStrategies": nil}, false},
	}
	for _, entry := range cases {
		merged := map[string]any{}
		for key, value := range waiting {
			merged[key] = value
		}
		for key, value := range entry.overrides {
			merged[key] = value
		}
		snapshot, _ := snapshotFixture(t, merged, StatusParts{})
		if snapshot.AutoMerge == nil || snapshot.AutoMerge.CanEnable != entry.canEnable {
			t.Errorf("%v: canEnable = %v", entry.overrides, snapshot.AutoMerge)
		}
	}
}

func TestNamesTheAccountAndMethodOfAnAutomaticMerge(t *testing.T) {
	waiting := map[string]any{"detailedMergeStatus": "CI_STILL_RUNNING", "availableAutoMergeStrategies": []any{"merge_when_checks_pass"},
		"autoMergeEnabled": true, "mergeUser": map[string]any{"username": "lin"}}
	cases := []struct {
		fastForwardOnly bool
		overrides       map[string]any
		method          forge.MergeMethod
	}{
		{false, map[string]any{}, forge.MergeMethodMerge},
		{true, map[string]any{}, forge.MergeMethodRebase},
		{true, map[string]any{"squashOnMerge": true}, forge.MergeMethodSquash},
	}
	for _, entry := range cases {
		merged := map[string]any{}
		for key, value := range waiting {
			merged[key] = value
		}
		for key, value := range entry.overrides {
			merged[key] = value
		}
		snapshot, _ := snapshotFixture(t, merged, StatusParts{FastForwardOnly: entry.fastForwardOnly})
		if snapshot.AutoMerge == nil || !snapshot.AutoMerge.Enabled || snapshot.AutoMerge.Method == nil ||
			*snapshot.AutoMerge.Method != entry.method || snapshot.AutoMerge.EnabledBy == nil || *snapshot.AutoMerge.EnabledBy != "lin" ||
			snapshot.AutoMerge.CanEnable || !snapshot.AutoMerge.CanDisable {
			t.Errorf("%v: auto merge = %+v", entry.overrides, snapshot.AutoMerge)
		}
	}
}

func TestReportsAnAutomaticMergeAsOffOnceTheMergeRequestClosed(t *testing.T) {
	withUser := mergeRequestNodeJSON(map[string]any{"detailedMergeStatus": "CI_STILL_RUNNING", "autoMergeEnabled": true,
		"mergeUser": nil})
	node, _ := ParseMergeRequestNode(jsonValue(t, withUser))
	snapshot, _ := SnapshotOf(StatusParts{Ref: merge(6), Node: node})
	if snapshot.AutoMerge == nil || !snapshot.AutoMerge.Enabled || snapshot.AutoMerge.EnabledBy != nil {
		t.Errorf("auto merge = %+v", snapshot.AutoMerge)
	}
	closedJSON := mergeRequestNodeJSON(map[string]any{"detailedMergeStatus": "CI_STILL_RUNNING", "autoMergeEnabled": true,
		"mergeUser": map[string]any{"username": "lin"}, "state": "merged"})
	closed, _ := ParseMergeRequestNode(jsonValue(t, closedJSON))
	closedSnapshot, _ := SnapshotOf(StatusParts{Ref: merge(6), Node: closed})
	if closedSnapshot.AutoMerge == nil || closedSnapshot.AutoMerge.Enabled || closedSnapshot.AutoMerge.Method != nil ||
		closedSnapshot.AutoMerge.EnabledBy != nil || closedSnapshot.AutoMerge.CanEnable || closedSnapshot.AutoMerge.CanDisable {
		t.Errorf("closed auto merge = %+v", closedSnapshot.AutoMerge)
	}
}

func TestLetsTheAuthorTurnOffAnAutomaticMerge(t *testing.T) {
	noMerge := map[string]any{"canMerge": false, "pushToSourceBranch": true, "updateMergeRequest": true}
	cases := []struct {
		viewer     *string
		author     any
		canDisable bool
	}{
		{ptr("octo"), map[string]any{"username": "octo"}, true},
		{ptr("lin"), map[string]any{"username": "octo"}, false},
		{nil, map[string]any{"username": "octo"}, false},
		{nil, nil, false},
	}
	for _, entry := range cases {
		node := nodeOf(t, map[string]any{"detailedMergeStatus": "CI_STILL_RUNNING", "autoMergeEnabled": true,
			"author": entry.author, "userPermissions": noMerge})
		snapshot, _ := SnapshotOf(StatusParts{Ref: merge(6), Viewer: entry.viewer, Node: node})
		if snapshot.AutoMerge == nil || snapshot.AutoMerge.CanDisable != entry.canDisable {
			t.Errorf("viewer %v author %v: auto merge = %+v", entry.viewer, entry.author, snapshot.AutoMerge)
		}
	}
}

func TestLetsTheSignedInUserRequestReviewsAndRerunChecks(t *testing.T) {
	denied := nodeOf(t, map[string]any{
		"userPermissions": map[string]any{"canMerge": true, "pushToSourceBranch": true, "updateMergeRequest": false},
		"headPipeline":    map[string]any{"id": pipelineID, "status": "FAILED", "userPermissions": map[string]any{"updatePipeline": false}, "jobs": nil},
	})
	snapshot, _ := SnapshotOf(StatusParts{Ref: merge(6), Node: denied})
	if snapshot.CanRequestReviews || snapshot.CanRerunChecks {
		t.Errorf("snapshot = %+v", snapshot)
	}
}

func TestOffersMergeMethods(t *testing.T) {
	cases := []struct {
		fastForwardOnly bool
		overrides       map[string]any
		methods         []forge.MergeMethod
	}{
		{false, map[string]any{}, []forge.MergeMethod{forge.MergeMethodMerge, forge.MergeMethodSquash}},
		{true, map[string]any{}, []forge.MergeMethod{forge.MergeMethodRebase, forge.MergeMethodSquash}},
		{false, map[string]any{"squash": true}, []forge.MergeMethod{forge.MergeMethodSquash, forge.MergeMethodMerge}},
		{false, map[string]any{"squashReadOnly": true, "squashOnMerge": true}, []forge.MergeMethod{forge.MergeMethodSquash}},
		{true, map[string]any{"squashReadOnly": true, "squashOnMerge": false}, []forge.MergeMethod{forge.MergeMethodRebase}},
	}
	for _, entry := range cases {
		snapshot, _ := snapshotFixture(t, entry.overrides, StatusParts{FastForwardOnly: entry.fastForwardOnly})
		if !reflect.DeepEqual(snapshot.MergeMethods, entry.methods) {
			t.Errorf("%v: merge methods = %v; want %v", entry.overrides, snapshot.MergeMethods, entry.methods)
		}
	}
}

func TestListsReviewersThenApproversOnceEachWithoutTheAuthor(t *testing.T) {
	reviewer := func(username string, state any, bot bool) map[string]any {
		var interaction any
		if state != nil {
			interaction = map[string]any{"reviewState": state}
		}
		return map[string]any{"username": username, "avatarUrl": nil, "bot": bot, "mergeRequestInteraction": interaction}
	}
	person := func(username string, avatar any, bot bool) map[string]any {
		return map[string]any{"username": username, "avatarUrl": avatar, "bot": bot}
	}
	node := nodeOf(t, map[string]any{
		"approved": true,
		"reviewers": map[string]any{"pageInfo": map[string]any{"hasNextPage": false}, "nodes": []any{
			reviewer("lin", "UNREVIEWED", false), reviewer("ci-bot", "REVIEWED", true), reviewer("zhou", "APPROVED", false),
			reviewer("wang", "UNAPPROVED", false), reviewer("li", "REVIEW_STARTED", false), reviewer("chen", "SOMETHING_NEW", false),
			map[string]any{"username": "OCTO", "avatarUrl": nil, "bot": false, "mergeRequestInteraction": nil},
		}},
		"approvedBy": map[string]any{"pageInfo": map[string]any{"hasNextPage": true}, "nodes": []any{
			person("Zhou", "a.png", false), person("sun", "/uploads/-/system/user/avatar/7/sun.png", false), person("merge-bot", nil, true),
		}},
	})
	snapshot, _ := SnapshotOf(StatusParts{Ref: merge(6), Node: node})
	// An uploaded avatar is a path on the host.
	for _, entry := range snapshot.Reviewers {
		if entry.Login == "sun" {
			want := "https://" + host + "/uploads/-/system/user/avatar/7/sun.png"
			if entry.AvatarURL == nil || *entry.AvatarURL != want {
				t.Errorf("sun avatar = %v; want %s", entry.AvatarURL, want)
			}
		}
	}
	if snapshot.ReviewDecision != forge.DecisionApproved || !snapshot.ReviewersTruncated {
		t.Errorf("decision = %q, truncated = %v", snapshot.ReviewDecision, snapshot.ReviewersTruncated)
	}
	type row struct {
		login     string
		kind      forge.ReviewerKind
		requested bool
		verdict   *forge.ReviewVerdict
	}
	got := []row{}
	for _, entry := range snapshot.Reviewers {
		got = append(got, row{login: entry.Login, kind: entry.Kind, requested: entry.Requested, verdict: entry.Verdict})
	}
	commented := forge.VerdictCommented
	approved := forge.VerdictApproved
	dismissed := forge.VerdictDismissed
	want := []row{
		{"lin", forge.ReviewerUser, true, nil}, {"ci-bot", forge.ReviewerBot, false, &commented},
		{"zhou", forge.ReviewerUser, false, &approved}, {"wang", forge.ReviewerUser, false, &dismissed},
		{"li", forge.ReviewerUser, true, nil}, {"chen", forge.ReviewerUser, false, nil},
		{"sun", forge.ReviewerUser, false, &approved}, {"merge-bot", forge.ReviewerBot, false, &approved},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("reviewers = %+v\nwant %+v", got, want)
	}
}

func TestDecidesTheReviewOutcome(t *testing.T) {
	changes := nodeOf(t, map[string]any{
		"reviewers": map[string]any{"pageInfo": map[string]any{"hasNextPage": true}, "nodes": []any{
			map[string]any{"username": "lin", "avatarUrl": nil, "bot": false, "mergeRequestInteraction": map[string]any{"reviewState": "REQUESTED_CHANGES"}},
		}},
		"approved": true,
	})
	if snapshot, _ := SnapshotOf(StatusParts{Ref: merge(6), Node: changes}); snapshot.ReviewDecision != forge.DecisionChangesRequested {
		t.Errorf("decision = %q", snapshot.ReviewDecision)
	}
	if snapshot, _ := snapshotFixture(t, map[string]any{"detailedMergeStatus": "NOT_APPROVED"}, StatusParts{}); snapshot.ReviewDecision != forge.DecisionReviewRequired {
		t.Errorf("decision = %q", snapshot.ReviewDecision)
	}
	if snapshot, _ := snapshotFixture(t, nil, StatusParts{}); snapshot.ReviewDecision != forge.DecisionNone {
		t.Errorf("decision = %q", snapshot.ReviewDecision)
	}
}

func TestMapsJobStatesAndPipelineOutcomes(t *testing.T) {
	status := func(value string) *string { return &value }
	jobs := []JobNode{
		jobNode(t, "ok", status("SUCCESS")), jobNode(t, "broken", status("FAILED")),
		jobNode(t, "flaky", status("FAILED"), map[string]any{"allowFailure": true}), jobNode(t, "stopped", status("CANCELED")),
		jobNode(t, "stopping", status("CANCELING")), jobNode(t, "skipped", status("SKIPPED")), jobNode(t, "gate", status("MANUAL")),
		jobNode(t, "optional", status("MANUAL"), map[string]any{"allowFailure": true}),
		jobNode(t, "queued", status("PENDING"), map[string]any{"webPath": nil, "stage": nil, "startedAt": nil, "finishedAt": nil}),
		jobNode(t, "unknown", nil),
	}
	node := nodeOf(t, map[string]any{"headPipeline": map[string]any{"id": pipelineID, "status": "RUNNING",
		"userPermissions": map[string]any{"updatePipeline": true}, "jobs": nil}})
	snapshot, _ := SnapshotOf(StatusParts{Ref: merge(6), Node: node, Jobs: jobs, JobsTruncated: true})
	states := []forge.CheckState{}
	for _, check := range snapshot.Checks {
		states = append(states, check.State)
	}
	want := []forge.CheckState{forge.CheckSuccess, forge.CheckFailure, forge.CheckNeutral, forge.CheckCancelled, forge.CheckCancelled,
		forge.CheckSkipped, forge.CheckPending, forge.CheckSkipped, forge.CheckPending, forge.CheckPending}
	if !reflect.DeepEqual(states, want) {
		t.Errorf("states = %v; want %v", states, want)
	}
	if snapshot.ChecksRollup != forge.RollupPending || !snapshot.ChecksTruncated {
		t.Errorf("rollup = %q, truncated = %v", snapshot.ChecksRollup, snapshot.ChecksTruncated)
	}
	queued := snapshot.Checks[8]
	if queued.URL != nil || queued.Workflow != nil || queued.StartedAt != nil || queued.CompletedAt != nil {
		t.Errorf("queued check = %+v", queued)
	}
	for _, entry := range []struct {
		status string
		rollup forge.ChecksRollup
	}{{"SKIPPED", forge.RollupSuccess}, {"FAILED", forge.RollupFailure}, {"CANCELED", forge.RollupFailure}, {"MANUAL", forge.RollupPending}} {
		withPipeline := nodeOf(t, map[string]any{"headPipeline": map[string]any{"id": pipelineID, "status": entry.status,
			"userPermissions": map[string]any{"updatePipeline": true}, "jobs": nil}})
		snapshot, _ := SnapshotOf(StatusParts{Ref: merge(6), Node: withPipeline})
		if snapshot.ChecksRollup != entry.rollup {
			t.Errorf("%s rollup = %q", entry.status, snapshot.ChecksRollup)
		}
	}
}

func TestMapsClosingIssuesWhosePageNamesAProject(t *testing.T) {
	issue := func(iid int, state, url string) map[string]any {
		return map[string]any{"iid": iid, "title": "Issue " + jsInt(iid), "state": state, "web_url": url}
	}
	body := []any{
		issue(1, "opened", "https://"+host+"/group/sub/app/-/issues/1"),
		issue(2, "closed", "https://"+host+"/group/other/-/work_items/2"),
		issue(3, "opened", "https://elsewhere.test/not-an-issue"),
		issue(4, "opened", "https://"+host+"/group/sub/app/-/issues/4"),
	}
	listed, ok := ClosingIssuesOf(jsonValue(t, body), 2)
	if !ok {
		t.Fatal("ClosingIssuesOf failed")
	}
	want := []forge.ChangeRequestIssue{
		{Repository: forge.ForgeRepository{Forge: "gitlab", Host: host, Owner: "group/sub", Name: "app"}, Number: 1,
			Title: "Issue 1", State: "open", URL: "https://" + host + "/group/sub/app/-/issues/1"},
		{Repository: forge.ForgeRepository{Forge: "gitlab", Host: host, Owner: "group", Name: "other"}, Number: 2,
			Title: "Issue 2", State: "closed", URL: "https://" + host + "/group/other/-/work_items/2"},
	}
	if !reflect.DeepEqual(listed.Issues, want) || !listed.Truncated {
		t.Errorf("closing issues = %+v", listed)
	}
	empty, ok := ClosingIssuesOf([]any{}, 25)
	if !ok || len(empty.Issues) != 0 || empty.Truncated {
		t.Errorf("empty = %+v", empty)
	}
	if _, ok := ClosingIssuesOf(map[string]any{"message": "nope"}, 25); ok {
		t.Error("a message parsed as an issue list")
	}
}
