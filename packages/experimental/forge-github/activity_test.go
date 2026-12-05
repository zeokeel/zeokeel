// Port of DSH packages/experimental/forge-github/tests/activity.spec.ts.

package forgegithub

import (
	"context"
	"reflect"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// activityEvent is one timeline event that carries only its time and actor.
func activityEvent(typename, createdAt string, actor any) map[string]any {
	return map[string]any{"__typename": typename, "createdAt": createdAt, "actor": actor}
}

// activityCommit is one PullRequestCommit timeline entry.
func activityCommit(oid, committedDate string, author any, headline string) map[string]any {
	return map[string]any{"__typename": "PullRequestCommit", "commit": map[string]any{"oid": oid,
		"messageHeadline": headline, "committedDate": committedDate, "author": author}}
}

// activityReview is one PullRequestReview timeline entry.
func activityReview(state string, overrides map[string]any) map[string]any {
	node := map[string]any{"__typename": "PullRequestReview", "createdAt": "2026-11-02T08:00:00Z",
		"submittedAt": "2026-11-02T09:00:00Z", "url": "https://github.com/octo/demo/pull/7#pullrequestreview-" + state,
		"body": "", "state": state, "author": activityUser("octo"), "comments": map[string]any{"totalCount": 0}}
	for key, value := range overrides {
		node[key] = value
	}
	return node
}

// activityUser is one User account.
func activityUser(login string) map[string]any {
	return map[string]any{"__typename": "User", "login": login, "avatarUrl": "https://avatars.example/" + login}
}

// activityBody is an activity answer for a pull request with nodes as its latest
// timeline entries.
func activityBody(nodes []any, overrides map[string]any) map[string]any {
	isArchived := any(false)
	viewerPermission := any("READ")
	locked := any(false)
	merged := any(false)
	hasPreviousPage := any(false)
	for key, value := range overrides {
		switch key {
		case "isArchived":
			isArchived = value
		case "viewerPermission":
			viewerPermission = value
		case "locked":
			locked = value
		case "merged":
			merged = value
		case "hasPreviousPage":
			hasPreviousPage = value
		}
	}
	return map[string]any{"data": map[string]any{"repository": map[string]any{
		"isArchived": isArchived, "viewerPermission": viewerPermission, "pullRequest": map[string]any{
			"locked": locked, "merged": merged, "timelineItems": map[string]any{
				"pageInfo": map[string]any{"hasPreviousPage": hasPreviousPage}, "nodes": nodes}}}}}
}

// activityKinds reads the activity and returns its kinds (or the failure).
func activityKinds(t *testing.T, body any) any {
	t.Helper()
	provider, _ := providerFor(func([]string, *string) (GhOutput, error) { return outputOf(body), nil })
	result := provider.ReadActivity(context.Background(), pull(7))
	if result.Failure != nil {
		return *result.Failure
	}
	kinds := []forge.ActivityItemKind{}
	for _, item := range result.Value.Items {
		kinds = append(kinds, item.Kind)
	}
	return kinds
}

func TestReadActivityMapsEveryKind(t *testing.T) {
	octo := activityUser("octo")
	actions := map[string]any{"__typename": "Bot", "login": "github-actions", "avatarUrl": "https://avatars.example/actions"}
	reader := &scriptedGh{handler: func([]string, *string) (GhOutput, error) {
		return outputOf(activityBody([]any{
			activityCommit(rep("a", 40), "2026-11-01T08:00:00Z", map[string]any{"user": octo}, "feat: add the panel"),
			activityCommit(rep("b", 40), "2026-11-01T08:01:00Z", map[string]any{"user": map[string]any{
				"__typename": "User", "login": "dependabot[bot]", "avatarUrl": nil}}, ""),
			activityCommit(rep("c", 40), "2026-11-01T08:02:00Z", map[string]any{"user": nil}, ""),
			activityCommit(rep("d", 40), "2026-11-01T08:03:00Z", nil, ""),
			map[string]any{"__typename": "IssueComment", "createdAt": "2026-11-01T09:00:00Z",
				"url": "https://github.com/octo/demo/pull/7#issuecomment-1", "body": "Coverage **92%**", "author": actions},
			map[string]any{"__typename": "IssueComment", "createdAt": "2026-11-01T09:01:00Z",
				"url": "https://github.com/octo/demo/pull/7#issuecomment-2", "body": "from a deleted account", "author": nil},
			withKeys(activityEvent("RenamedTitleEvent", "2026-11-01T10:00:00Z", octo),
				map[string]any{"previousTitle": "Old title", "currentTitle": "New title"}),
			activityEvent("ReadyForReviewEvent", "2026-11-01T10:01:00Z", octo),
			activityEvent("ConvertToDraftEvent", "2026-11-01T10:02:00Z", octo),
			withKeys(activityEvent("ReviewRequestedEvent", "2026-11-01T10:03:00Z", octo),
				map[string]any{"requestedReviewer": map[string]any{"login": "hubot"}}),
			withKeys(activityEvent("ReviewRequestedEvent", "2026-11-01T10:04:00Z", octo),
				map[string]any{"requestedReviewer": map[string]any{"combinedSlug": "octo/reviewers"}}),
			withKeys(activityEvent("ReviewRequestedEvent", "2026-11-01T10:05:00Z", octo),
				map[string]any{"requestedReviewer": nil}),
			withKeys(activityEvent("ReviewRequestedEvent", "2026-11-01T10:06:00Z", nil),
				map[string]any{"requestedReviewer": map[string]any{}}),
			activityReview("COMMENTED", map[string]any{"body": "Two notes", "comments": map[string]any{"totalCount": 2}}),
			activityReview("CHANGES_REQUESTED", nil),
			activityReview("DISMISSED", nil),
			activityReview("APPROVED", map[string]any{"createdAt": "2026-11-02T10:00:00Z", "submittedAt": nil, "author": nil}),
			activityEvent("HeadRefForcePushedEvent", "2026-11-03T08:00:00Z", octo),
			activityEvent("AutoMergeEnabledEvent", "2026-11-03T08:01:00Z", octo),
			activityEvent("AutoMergeDisabledEvent", "2026-11-03T08:02:00Z", octo),
			activityEvent("ClosedEvent", "2026-11-03T08:03:00Z", octo),
			activityEvent("ReopenedEvent", "2026-11-03T08:04:00Z", octo),
			activityEvent("MergedEvent", "2026-11-03T08:05:00Z", octo),
		}, nil)), nil
	}}
	provider := NewGitHubProvider(reader.run, []string{"github.com"}, defaultLimits())
	result := provider.ReadActivity(context.Background(), pull(7))
	if result.Failure != nil {
		t.Fatalf("result = %+v", result)
	}
	octoActor := &forge.ForgeCommentAuthor{Login: "octo", AvatarURL: strPtr("https://avatars.example/octo")}
	actionsActor := &forge.ForgeCommentAuthor{Login: "github-actions",
		AvatarURL: strPtr("https://avatars.example/actions"), Bot: true}
	reviewURL := func(state string) *string {
		return strPtr("https://github.com/octo/demo/pull/7#pullrequestreview-" + state)
	}
	review := func(state string, verdict forge.ReviewVerdict, body string, comments int, at string, actor *forge.ForgeCommentAuthor) forge.ChangeRequestActivityItem {
		return forge.ChangeRequestActivityItem{Kind: forge.ActivityReview, At: at, Actor: actor, Verdict: verdict,
			Body: body, Comments: comments, URL: reviewURL(state)}
	}
	want := []forge.ChangeRequestActivityItem{
		{Kind: forge.ActivityCommit, At: "2026-11-01T08:00:00Z", Actor: octoActor, Sha: rep("a", 40), Title: "feat: add the panel"},
		{Kind: forge.ActivityCommit, At: "2026-11-01T08:01:00Z",
			Actor: &forge.ForgeCommentAuthor{Login: "dependabot[bot]", Bot: true}, Sha: rep("b", 40)},
		{Kind: forge.ActivityCommit, At: "2026-11-01T08:02:00Z", Sha: rep("c", 40)},
		{Kind: forge.ActivityCommit, At: "2026-11-01T08:03:00Z", Sha: rep("d", 40)},
		{Kind: forge.ActivityComment, At: "2026-11-01T09:00:00Z", Actor: actionsActor, Body: "Coverage **92%**",
			URL: strPtr("https://github.com/octo/demo/pull/7#issuecomment-1")},
		{Kind: forge.ActivityComment, At: "2026-11-01T09:01:00Z", Body: "from a deleted account",
			URL: strPtr("https://github.com/octo/demo/pull/7#issuecomment-2")},
		{Kind: forge.ActivityRenamed, At: "2026-11-01T10:00:00Z", Actor: octoActor, From: "Old title", To: "New title"},
		{Kind: forge.ActivityReadyForReview, At: "2026-11-01T10:01:00Z", Actor: octoActor},
		{Kind: forge.ActivityConvertedToDraft, At: "2026-11-01T10:02:00Z", Actor: octoActor},
		{Kind: forge.ActivityReviewRequested, At: "2026-11-01T10:03:00Z", Actor: octoActor, Reviewer: strPtr("hubot")},
		{Kind: forge.ActivityReviewRequested, At: "2026-11-01T10:04:00Z", Actor: octoActor, Reviewer: strPtr("octo/reviewers")},
		{Kind: forge.ActivityReviewRequested, At: "2026-11-01T10:05:00Z", Actor: octoActor},
		{Kind: forge.ActivityReviewRequested, At: "2026-11-01T10:06:00Z"},
		review("COMMENTED", forge.VerdictCommented, "Two notes", 2, "2026-11-02T09:00:00Z", octoActor),
		review("CHANGES_REQUESTED", forge.VerdictChangesRequested, "", 0, "2026-11-02T09:00:00Z", octoActor),
		review("DISMISSED", forge.VerdictDismissed, "", 0, "2026-11-02T09:00:00Z", octoActor),
		review("APPROVED", forge.VerdictApproved, "", 0, "2026-11-02T10:00:00Z", nil),
		{Kind: forge.ActivityForcePushed, At: "2026-11-03T08:00:00Z", Actor: octoActor},
		{Kind: forge.ActivityAutoMergeEnabled, At: "2026-11-03T08:01:00Z", Actor: octoActor},
		{Kind: forge.ActivityAutoMergeDisabled, At: "2026-11-03T08:02:00Z", Actor: octoActor},
		{Kind: forge.ActivityClosed, At: "2026-11-03T08:03:00Z", Actor: octoActor},
		{Kind: forge.ActivityReopened, At: "2026-11-03T08:04:00Z", Actor: octoActor},
		{Kind: forge.ActivityMerged, At: "2026-11-03T08:05:00Z", Actor: octoActor},
	}
	if !reflect.DeepEqual(result.Value.Items, want) {
		t.Fatalf("items = %+v", result.Value.Items)
	}
	if result.Value.Truncated || !result.Value.ViewerCanComment {
		t.Fatalf("activity = %+v", result.Value)
	}
}

// withKeys copies source and sets keys.
func withKeys(source map[string]any, keys map[string]any) map[string]any {
	for key, value := range keys {
		source[key] = value
	}
	return source
}

func TestActivityQueryNamesEveryTimelineType(t *testing.T) {
	if !contains(activityQuery, "timelineItems(last: 100, itemTypes: [") {
		t.Fatal("the query must ask for the latest 100 entries")
	}
	for _, typename := range []string{"PullRequestCommit", "IssueComment", "PullRequestReview", "ReviewRequestedEvent",
		"RenamedTitleEvent", "MergedEvent", "ClosedEvent", "ReopenedEvent", "ReadyForReviewEvent", "ConvertToDraftEvent",
		"HeadRefForcePushedEvent", "AutoMergeEnabledEvent", "AutoMergeDisabledEvent"} {
		if !contains(activityQuery, "... on "+typename+" {") {
			t.Fatalf("query lacks %s", typename)
		}
	}
}

// contains reports whether text contains value.
func contains(text, value string) bool {
	for index := 0; index+len(value) <= len(text); index++ {
		if text[index:index+len(value)] == value {
			return true
		}
	}
	return false
}

func TestReadActivityLeavesOutPendingAndUnshownEntries(t *testing.T) {
	if got := activityKinds(t, activityBody([]any{
		activityReview("PENDING", map[string]any{"submittedAt": nil}), nil, activityReview("APPROVED", nil)}, nil)); !reflect.DeepEqual(got, []forge.ActivityItemKind{forge.ActivityReview}) {
		t.Fatalf("kinds = %v", got)
	}
}

func TestReadActivityLeavesOutTheCloseOfAMerge(t *testing.T) {
	closed := activityEvent("ClosedEvent", "2026-11-03T08:00:00Z", activityUser("octo"))
	reopened := activityEvent("ReopenedEvent", "2026-11-03T08:01:00Z", activityUser("octo"))
	merged := activityEvent("MergedEvent", "2026-11-03T08:02:00Z", activityUser("octo"))
	implied := activityEvent("ClosedEvent", "2026-11-03T08:03:00Z", activityUser("octo"))
	if got := activityKinds(t, activityBody([]any{merged, implied}, map[string]any{"merged": true})); !reflect.DeepEqual(got, []forge.ActivityItemKind{forge.ActivityMerged}) {
		t.Fatalf("merged first = %v", got)
	}
	if got := activityKinds(t, activityBody([]any{implied, merged}, map[string]any{"merged": true})); !reflect.DeepEqual(got, []forge.ActivityItemKind{forge.ActivityMerged}) {
		t.Fatalf("merged last = %v", got)
	}
	if got := activityKinds(t, activityBody([]any{closed, reopened, merged, implied}, map[string]any{"merged": true})); !reflect.DeepEqual(got,
		[]forge.ActivityItemKind{forge.ActivityClosed, forge.ActivityReopened, forge.ActivityMerged}) {
		t.Fatalf("reopened = %v", got)
	}
	if got := activityKinds(t, activityBody([]any{implied, activityReview("APPROVED", nil)},
		map[string]any{"merged": true, "hasPreviousPage": true})); !reflect.DeepEqual(got, []forge.ActivityItemKind{forge.ActivityReview}) {
		t.Fatalf("older merge = %v", got)
	}
	if got := activityKinds(t, activityBody([]any{closed, reopened, implied}, nil)); !reflect.DeepEqual(got,
		[]forge.ActivityItemKind{forge.ActivityClosed, forge.ActivityReopened, forge.ActivityClosed}) {
		t.Fatalf("open = %v", got)
	}
}

func TestReadActivityReportsTruncationAndCommenting(t *testing.T) {
	for _, entry := range []struct {
		overrides map[string]any
		can       bool
	}{
		{nil, true},
		{map[string]any{"isArchived": true, "viewerPermission": "ADMIN"}, false},
		{map[string]any{"locked": true}, false},
		{map[string]any{"locked": true, "viewerPermission": nil}, false},
		{map[string]any{"locked": true, "viewerPermission": "WRITE"}, true},
	} {
		provider, _ := providerFor(func([]string, *string) (GhOutput, error) {
			return outputOf(activityBody([]any{}, entry.overrides)), nil
		})
		result := provider.ReadActivity(context.Background(), pull(7))
		if result.Failure != nil || result.Value.ViewerCanComment != entry.can {
			t.Fatalf("%v: %+v", entry.overrides, result)
		}
	}
	provider, _ := providerFor(func([]string, *string) (GhOutput, error) {
		return outputOf(activityBody([]any{}, map[string]any{"hasPreviousPage": true})), nil
	})
	if result := provider.ReadActivity(context.Background(), pull(7)); !result.Value.Truncated {
		t.Fatal("activity must be truncated")
	}
}

func TestReadActivityReportsFailures(t *testing.T) {
	cases := []struct {
		answer  GhOutput
		failure forge.ForgeFailure
	}{
		{outputOf(map[string]any{"data": map[string]any{"repository": map[string]any{"isArchived": false, "viewerPermission": "READ", "pullRequest": nil}}}),
			forge.ForgeFailure{Code: forge.FailureNotFound, Message: "pull request 7 was not found"}},
		{outputOf(map[string]any{"data": map[string]any{"repository": nil}}),
			forge.ForgeFailure{Code: forge.FailureNotFound, Message: "pull request 7 was not found"}},
		{outputOf(activityBody([]any{activityEvent("LockedEvent", "2026-11-03T08:00:00Z", activityUser("octo"))}, nil)),
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitHub response to the activity read"}},
		{outputOf(activityBody([]any{map[string]any{"__typename": "IssueComment"}}, nil)),
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitHub response to the activity read"}},
		{GhOutput{ExitCode: 1, Stderr: "gh: Something went wrong (HTTP 502)"},
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "gh: Something went wrong (HTTP 502)"}},
	}
	for _, entry := range cases {
		provider, _ := providerFor(func([]string, *string) (GhOutput, error) { return entry.answer, nil })
		result := provider.ReadActivity(context.Background(), pull(7))
		if result.Failure == nil || !reflect.DeepEqual(*result.Failure, entry.failure) {
			t.Fatalf("%+v: %+v", entry.failure, result)
		}
	}
	provider, gh := providerFor(func([]string, *string) (GhOutput, error) { return outputOf(""), nil })
	foreign := forge.ForgeRepository{Forge: "github", Host: "other.example", Owner: "octo", Name: "demo"}
	result := provider.ReadActivity(context.Background(), pull(1, foreign))
	if result.Failure == nil || result.Failure.Message != `forge-github: host "other.example" is not configured` || len(gh.recorded()) != 0 {
		t.Fatalf("foreign = %+v", result)
	}
}

func TestAddCommentPostsOnce(t *testing.T) {
	saved := map[string]any{"id": 6939417101, "html_url": "https://github.com/octo/demo/pull/7#issuecomment-6939417101", "body": "Looks right"}
	provider, gh := providerFor(func([]string, *string) (GhOutput, error) { return outputOf(saved), nil })
	body := "Looks right\n\n- [ ] one \"quoted\" `-F field=@file`"
	if failure, err := provider.AddComment(context.Background(), pull(7), body); failure != nil || err != nil {
		t.Fatalf("failure = %+v err = %v", failure, err)
	}
	calls := gh.recorded()
	if len(calls) != 1 || !reflect.DeepEqual(calls[0].args, []string{"api", "--hostname", "github.com", "--method", "POST",
		"repos/octo/demo/issues/7/comments", "--input", "-"}) {
		t.Fatalf("calls = %v", calls)
	}
	if calls[0].input == nil || *calls[0].input != `{"body":"Looks right\n\n- [ ] one \"quoted\" `+"`-F field=@file`"+`"}` {
		t.Fatalf("input = %v", calls[0].input)
	}
}

func TestAddCommentReportsRefusals(t *testing.T) {
	cases := []struct {
		answer  GhOutput
		failure forge.ForgeActionFailure
	}{
		{failureOutput(map[string]any{"message": "The conversation is locked."}, 1, "gh: The conversation is locked. (HTTP 403)"),
			forge.ForgeActionFailure{Code: forge.ActionFailed, Message: "The conversation is locked."}},
		{failureOutput(map[string]any{"message": "Not Found"}, 1, "gh: Not Found (HTTP 404)"),
			forge.ForgeActionFailure{Code: forge.ActionFailed, Message: "Not Found"}},
		{failureOutput(map[string]any{"message": "Validation Failed"}, 1, "gh: Validation Failed (HTTP 422)"),
			forge.ForgeActionFailure{Code: forge.ActionFailed, Message: "Validation Failed"}},
		{failureOutput(map[string]any{"message": "Bad credentials"}, 1, "gh: Bad credentials (HTTP 401)"),
			forge.ForgeActionFailure{Code: forge.ActionUnauthenticated, Message: "Bad credentials"}},
		{GhOutput{ExitCode: 4, Stderr: "To get started with GitHub CLI, please run:  gh auth login"},
			forge.ForgeActionFailure{Code: forge.ActionUnauthenticated, Message: "To get started with GitHub CLI, please run:  gh auth login"}},
	}
	for _, entry := range cases {
		provider, gh := providerFor(func([]string, *string) (GhOutput, error) { return entry.answer, nil })
		failure, err := provider.AddComment(context.Background(), pull(7), "Looks right")
		if err != nil || failure == nil || !reflect.DeepEqual(*failure, entry.failure) || len(gh.recorded()) != 1 {
			t.Fatalf("%+v: %+v %v", entry.failure, failure, err)
		}
	}
}

func TestAddCommentReportsUnknownOutcome(t *testing.T) {
	cases := []struct {
		answer  func() (GhOutput, error)
		message string
	}{
		{func() (GhOutput, error) {
			return GhOutput{ExitCode: 1, Stderr: "gh: Something went wrong (HTTP 502)"}, nil
		},
			"gh: Something went wrong (HTTP 502)"},
		{func() (GhOutput, error) { return outputOf(map[string]any{"message": "accepted"}), nil },
			"unexpected GitHub response to the comment"},
		{func() (GhOutput, error) { return GhOutput{Stdout: "<html>"}, nil }, "unexpected GitHub response to the comment"},
		{func() (GhOutput, error) { return GhOutput{}, &GhTimeoutError{"gh api timed out after 30000ms"} },
			"gh api timed out after 30000ms"},
	}
	for _, entry := range cases {
		provider, gh := providerFor(func([]string, *string) (GhOutput, error) { return entry.answer() })
		failure, err := provider.AddComment(context.Background(), pull(7), "Looks right")
		if err != nil || failure == nil || failure.Code != forge.ActionUnknown || failure.Message != entry.message {
			t.Fatalf("%s: %+v %v", entry.message, failure, err)
		}
		if len(gh.recorded()) != 1 {
			t.Fatalf("%s: calls = %d", entry.message, len(gh.recorded()))
		}
	}
}

func TestAddCommentUnavailableAndUnsafe(t *testing.T) {
	provider, _ := providerFor(func([]string, *string) (GhOutput, error) {
		return GhOutput{}, &GhUnavailableError{"gh could not start: spawn gh ENOENT"}
	})
	failure, _ := provider.AddComment(context.Background(), pull(7), "Looks right")
	if failure == nil || failure.Code != forge.ActionFailed || failure.Message != "gh could not start: spawn gh ENOENT" {
		t.Fatalf("failure = %+v", failure)
	}
	provider, gh := providerFor(func([]string, *string) (GhOutput, error) {
		return outputOf(map[string]any{"id": 1}), nil
	})
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errKilled)
	if _, err := provider.AddComment(ctx, pull(7), "Looks right"); err == nil || err.Error() != "cancelled" {
		t.Fatalf("error = %v", err)
	}
	foreign := forge.ForgeRepository{Forge: "github", Host: "other.example", Owner: "octo", Name: "demo"}
	failure, _ = provider.AddComment(context.Background(), pull(7, foreign), "Looks right")
	if failure == nil || failure.Message != `forge-github: host "other.example" is not configured` {
		t.Fatalf("foreign = %+v", failure)
	}
	unsafe := demo
	unsafe.Name = "de/mo"
	if _, err := provider.AddComment(context.Background(), pull(7, unsafe), "Looks right"); err == nil ||
		err.Error() != `forge-github: invalid repository "octo/de/mo"` {
		t.Fatalf("error = %v", err)
	}
	if len(gh.recorded()) != 0 {
		t.Fatal("no request may be sent")
	}
}
