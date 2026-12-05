// Port of DSH packages/experimental/forge-github/tests/review-writes.spec.ts.

package forgegithub

import (
	"context"
	"reflect"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

const (
	writeHead  = "cccccccccccccccccccccccccccccccccccccccc"
	writeMoved = "dddddddddddddddddddddddddddddddddddddddd"
)

// writeDouble answers the check read, then each mutation in turn.
type writeDouble struct {
	check     GhOutput
	mutations []any
	calls     []ghCall
}

func (d *writeDouble) run(_ context.Context, args []string, input *string) (GhOutput, error) {
	d.calls = append(d.calls, ghCall{args: append([]string{}, args...), input: input})
	if input == nil {
		return d.check, nil
	}
	if len(d.mutations) == 0 {
		return GhOutput{}, nil
	}
	next := d.mutations[0]
	d.mutations = d.mutations[1:]
	if err, ok := next.(error); ok {
		return GhOutput{}, err
	}
	return next.(GhOutput), nil
}

// checkedAnswer is the check's answer: the head, the pending review, and the
// pull request that holds the write's thread or comment.
func checkedAnswer(pending *string, headRefOid string, viewerDidAuthor bool, target any) GhOutput {
	reviews := []any{}
	if pending != nil {
		reviews = append(reviews, map[string]any{"id": *pending, "viewerDidAuthor": viewerDidAuthor})
	}
	answer := map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
		"id": "pull-7", "headRefOid": headRefOid, "reviews": map[string]any{"nodes": reviews}}}}}
	answer["target"] = target
	return outputOf(answer)
}

// writeProvider wires a writeDouble into a provider.
func writeProvider(double *writeDouble) *GitHubProvider {
	return NewGitHubProvider(double.run, []string{"github.com"}, defaultLimits())
}

// mutationBody returns the JSON body of the mutation at index.
func mutationBody(t *testing.T, double *writeDouble, index int) map[string]any {
	t.Helper()
	if index >= len(double.calls) {
		t.Fatalf("missing call %d: %v", index, double.calls)
	}
	return bodyOf(t, double.calls[index])
}

func TestWriteReviewRepliesAtOnce(t *testing.T) {
	double := &writeDouble{check: checkedAnswer(nil, writeHead, false, map[string]any{"pullRequest": map[string]any{"id": "pull-7"}}),
		mutations: []any{payloadOf("addPullRequestReviewThreadReply", map[string]any{"comment": map[string]any{"id": "reply-1"}})}}
	result := writeProvider(double).WriteReview(context.Background(), pull(7), forge.ForgeReviewWrite{
		Kind: forge.ReviewWriteReply, HeadSha: writeHead, Thread: "thread-1", Body: "Fixed in `$(x)`"})
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	want := []string{"api", "graphql", "--hostname", "github.com", "-f", "query=" + writeTargetCheckQuery,
		"-f", "owner=octo", "-f", "name=demo", "-F", "number=7", "-f", "target=thread-1"}
	if !reflect.DeepEqual(double.calls[0].args, want) || double.calls[0].input != nil {
		t.Fatalf("check = %v", double.calls[0])
	}
	body := mutationBody(t, double, 1)
	if body["query"] != replyMutation {
		t.Fatalf("query = %v", body["query"])
	}
	variables, _ := asObject(body["variables"])
	if variables["thread"] != "thread-1" || variables["body"] != "Fixed in `$(x)`" || variables["review"] != nil {
		t.Fatalf("variables = %v", variables)
	}
}

func TestWriteReviewRefusesReplyBesidePendingReview(t *testing.T) {
	pending := "review-9"
	double := &writeDouble{check: checkedAnswer(&pending, writeHead, true, map[string]any{"pullRequest": map[string]any{"id": "pull-7"}})}
	result := writeProvider(double).WriteReview(context.Background(), pull(7), forge.ForgeReviewWrite{
		Kind: forge.ReviewWriteReply, HeadSha: writeHead, Thread: "thread-1", Body: "Now"})
	if result.OK || result.Code != "failed" ||
		result.Message != "GitHub adds a reply to the pending review while one exists; submit or discard it first" ||
		len(double.calls) != 1 {
		t.Fatalf("result = %+v calls %d", result, len(double.calls))
	}
}

func TestWriteReviewRepliesInsidePendingReview(t *testing.T) {
	pending := "review-9"
	double := &writeDouble{check: checkedAnswer(&pending, writeHead, true, map[string]any{"pullRequest": map[string]any{"id": "pull-7"}}),
		mutations: []any{payloadOf("addPullRequestReviewThreadReply", map[string]any{"comment": map[string]any{"id": "r"}})}}
	if result := writeProvider(double).WriteReview(context.Background(), pull(7), forge.ForgeReviewWrite{
		Kind: forge.ReviewWriteReply, HeadSha: writeHead, Thread: "thread-1", Body: "Later", Pending: true}); !result.OK {
		t.Fatalf("result = %+v", result)
	}
	variables, _ := asObject(mutationBody(t, double, 1)["variables"])
	if variables["review"] != "review-9" {
		t.Fatalf("variables = %v", variables)
	}
}

func TestWriteReviewStartsAPendingReview(t *testing.T) {
	other := "review-of-other"
	double := &writeDouble{check: checkedAnswer(&other, writeHead, false, map[string]any{"pullRequest": map[string]any{"id": "pull-7"}}),
		mutations: []any{payloadOf("addPullRequestReview", map[string]any{"pullRequestReview": map[string]any{"id": "review-new"}}),
			payloadOf("addPullRequestReviewThreadReply", map[string]any{"comment": map[string]any{"id": "r"}})}}
	result := writeProvider(double).WriteReview(context.Background(), pull(7), forge.ForgeReviewWrite{
		Kind: forge.ReviewWriteReply, HeadSha: writeHead, Thread: "thread-1", Body: "Later", Pending: true})
	if !result.OK || len(double.calls) != 3 {
		t.Fatalf("result = %+v calls %d", result, len(double.calls))
	}
	start := mutationBody(t, double, 1)
	if start["query"] != addReviewMutation {
		t.Fatalf("start query = %v", start["query"])
	}
	startVariables, _ := asObject(start["variables"])
	if startVariables["pull"] != "pull-7" || startVariables["commit"] != writeHead || startVariables["threads"] != nil {
		t.Fatalf("start variables = %v", startVariables)
	}
	replyVariables, _ := asObject(mutationBody(t, double, 2)["variables"])
	if replyVariables["review"] != "review-new" {
		t.Fatalf("reply variables = %v", replyVariables)
	}
}

func TestWriteReviewReportsFailedPendingStart(t *testing.T) {
	write := forge.ForgeReviewWrite{Kind: forge.ReviewWriteReply, HeadSha: writeHead, Thread: "thread-1", Body: "Later", Pending: true}
	double := &writeDouble{check: checkedAnswer(nil, writeHead, false, map[string]any{"pullRequest": map[string]any{"id": "pull-7"}}),
		mutations: []any{outputOf(map[string]any{"data": map[string]any{"addPullRequestReview": nil},
			"errors": []any{map[string]any{"type": "UNPROCESSABLE", "message": "Pull request is locked"}}})}}
	result := writeProvider(double).WriteReview(context.Background(), pull(7), write)
	if result.OK || result.Code != "failed" || result.Message != "Pull request is locked" || len(double.calls) != 2 {
		t.Fatalf("result = %+v calls %d", result, len(double.calls))
	}
	double = &writeDouble{check: checkedAnswer(nil, writeHead, false, map[string]any{"pullRequest": map[string]any{"id": "pull-7"}}),
		mutations: []any{payloadOf("addPullRequestReview", map[string]any{"pullRequestReview": nil})}}
	result = writeProvider(double).WriteReview(context.Background(), pull(7), write)
	if result.OK || result.Code != "unknown" || result.Message != "unexpected GitHub response to starting a pending review" {
		t.Fatalf("odd = %+v", result)
	}
}

func TestWriteReviewResolvesThreads(t *testing.T) {
	for _, entry := range []struct {
		resolved bool
		query    string
		field    string
	}{
		{true, resolveMutation, "resolveReviewThread"}, {false, unresolveMutation, "unresolveReviewThread"},
	} {
		double := &writeDouble{check: checkedAnswer(nil, writeHead, false, map[string]any{"pullRequest": map[string]any{"id": "pull-7"}}),
			mutations: []any{payloadOf(entry.field, map[string]any{"thread": map[string]any{"id": "thread-1"}})}}
		result := writeProvider(double).WriteReview(context.Background(), pull(7), forge.ForgeReviewWrite{
			Kind: forge.ReviewWriteResolve, HeadSha: writeHead, Thread: "thread-1", Resolved: entry.resolved})
		if !result.OK {
			t.Fatalf("%v: %+v", entry.resolved, result)
		}
		body := mutationBody(t, double, 1)
		if body["query"] != entry.query {
			t.Fatalf("query = %v", body["query"])
		}
		variables, _ := asObject(body["variables"])
		if variables["thread"] != "thread-1" {
			t.Fatalf("variables = %v", variables)
		}
	}
}

func TestWriteReviewEditsAndDeletesComments(t *testing.T) {
	double := &writeDouble{check: checkedAnswer(nil, writeHead, false, map[string]any{"pullRequest": map[string]any{"id": "pull-7"}}),
		mutations: []any{payloadOf("updatePullRequestReviewComment", map[string]any{"pullRequestReviewComment": map[string]any{"id": "c"}})}}
	if result := writeProvider(double).WriteReview(context.Background(), pull(7), forge.ForgeReviewWrite{
		Kind: forge.ReviewWriteEditComment, HeadSha: writeHead, Comment: "comment-1", Body: "Reworded"}); !result.OK {
		t.Fatalf("edit = %+v", result)
	}
	variables, _ := asObject(mutationBody(t, double, 1)["variables"])
	if variables["comment"] != "comment-1" || variables["body"] != "Reworded" {
		t.Fatalf("edit variables = %v", variables)
	}
	double = &writeDouble{check: checkedAnswer(nil, writeHead, false, map[string]any{"pullRequest": map[string]any{"id": "pull-7"}}),
		mutations: []any{payloadOf("deletePullRequestReviewComment", map[string]any{"clientMutationId": nil})}}
	if result := writeProvider(double).WriteReview(context.Background(), pull(7), forge.ForgeReviewWrite{
		Kind: forge.ReviewWriteDeleteComment, HeadSha: writeHead, Comment: "comment-1"}); !result.OK {
		t.Fatalf("delete = %+v", result)
	}
	if mutationBody(t, double, 1)["query"] != deleteCommentMutation {
		t.Fatal("delete query mismatch")
	}
}

func TestWriteReviewAddsPendingComments(t *testing.T) {
	comment := forge.ForgeLineComment{Path: "src/a.ts", Side: "L", StartLine: 3, EndLine: 5, Body: "Range"}
	double := &writeDouble{check: checkedAnswer(nil, writeHead, false, map[string]any{"pullRequest": map[string]any{"id": "pull-7"}}),
		mutations: []any{payloadOf("addPullRequestReview", map[string]any{"pullRequestReview": map[string]any{"id": "review-new"}})}}
	if result := writeProvider(double).WriteReview(context.Background(), pull(7), forge.ForgeReviewWrite{
		Kind: forge.ReviewWriteAddPending, HeadSha: writeHead, Line: &comment}); !result.OK {
		t.Fatalf("result = %+v", result)
	}
	startVariables, _ := asObject(mutationBody(t, double, 1)["variables"])
	threads, _ := asArray(startVariables["threads"])
	if len(threads) != 1 {
		t.Fatalf("threads = %v", threads)
	}
	thread, _ := asObject(threads[0])
	if thread["path"] != "src/a.ts" || thread["body"] != "Range" || thread["line"] != float64(5) ||
		thread["side"] != "LEFT" || thread["startLine"] != float64(3) || thread["startSide"] != "LEFT" {
		t.Fatalf("thread = %v", thread)
	}
	pending := "review-9"
	double = &writeDouble{check: checkedAnswer(&pending, writeHead, true, map[string]any{"pullRequest": map[string]any{"id": "pull-7"}}),
		mutations: []any{payloadOf("addPullRequestReviewThread", map[string]any{"thread": map[string]any{"id": "thread-new"}})}}
	single := forge.ForgeLineComment{Path: "src/a.ts", Side: "R", StartLine: 8, EndLine: 8, Body: "Line"}
	if result := writeProvider(double).WriteReview(context.Background(), pull(7), forge.ForgeReviewWrite{
		Kind: forge.ReviewWriteAddPending, HeadSha: writeHead, Line: &single}); !result.OK {
		t.Fatalf("single = %+v", result)
	}
	threadVariables, _ := asObject(mutationBody(t, double, 1)["variables"])
	if threadVariables["review"] != "review-9" || threadVariables["side"] != "RIGHT" || threadVariables["line"] != float64(8) ||
		threadVariables["startLine"] != nil || threadVariables["startSide"] != nil {
		t.Fatalf("thread variables = %v", threadVariables)
	}
}

func TestWriteReviewSubmitsAndDiscardsPendingReviews(t *testing.T) {
	reviewID := "review-1"
	for event, graphqlEvent := range map[forge.ForgeReviewEvent]string{forge.ReviewEventComment: "COMMENT",
		forge.ReviewEventApprove: "APPROVE", forge.ReviewEventRequestChanges: "REQUEST_CHANGES"} {
		double := &writeDouble{check: checkedAnswer(&reviewID, writeHead, true, map[string]any{"pullRequest": map[string]any{"id": "pull-7"}}),
			mutations: []any{payloadOf("submitPullRequestReview", map[string]any{"pullRequestReview": map[string]any{"id": reviewID}})}}
		result := writeProvider(double).WriteReview(context.Background(), pull(7), forge.ForgeReviewWrite{
			Kind: forge.ReviewWriteSubmitPending, HeadSha: writeHead, Review: "review-1", Event: event, Summary: "Summary"})
		if !result.OK {
			t.Fatalf("%s: %+v", event, result)
		}
		variables, _ := asObject(mutationBody(t, double, 1)["variables"])
		if variables["review"] != reviewID || variables["event"] != graphqlEvent || variables["body"] != "Summary" {
			t.Fatalf("%s: variables = %v", event, variables)
		}
	}
	double := &writeDouble{check: checkedAnswer(&reviewID, writeHead, true, map[string]any{"pullRequest": map[string]any{"id": "pull-7"}}),
		mutations: []any{payloadOf("deletePullRequestReview", map[string]any{"pullRequestReview": map[string]any{"id": reviewID}})}}
	if result := writeProvider(double).WriteReview(context.Background(), pull(7), forge.ForgeReviewWrite{
		Kind: forge.ReviewWriteDiscardPending, HeadSha: writeHead, Review: "review-1"}); !result.OK {
		t.Fatalf("discard = %+v", result)
	}
}

func TestWriteReviewRefusesForeignPendingReviews(t *testing.T) {
	for _, write := range []forge.ForgeReviewWrite{
		{Kind: forge.ReviewWriteSubmitPending, HeadSha: writeHead, Review: "review-1", Event: forge.ReviewEventComment},
		{Kind: forge.ReviewWriteDiscardPending, HeadSha: writeHead, Review: "review-1"},
	} {
		for _, pending := range []*string{nil, strPtr("review-other")} {
			double := &writeDouble{check: checkedAnswer(pending, writeHead, false, map[string]any{"pullRequest": map[string]any{"id": "pull-7"}})}
			result := writeProvider(double).WriteReview(context.Background(), pull(7), write)
			if result.OK || result.Code != "failed" ||
				result.Message != "the pending review review-1 is no longer the signed-in user's pending review" ||
				len(double.calls) != 1 {
				t.Fatalf("%v: %+v", pending, result)
			}
		}
	}
}

func TestWriteReviewRefusesMovedHeadsAndForeignTargets(t *testing.T) {
	write := forge.ForgeReviewWrite{Kind: forge.ReviewWriteResolve, HeadSha: writeHead, Thread: "thread-1", Resolved: true}
	double := &writeDouble{check: checkedAnswer(nil, writeMoved, false, map[string]any{"pullRequest": map[string]any{"id": "pull-7"}})}
	result := writeProvider(double).WriteReview(context.Background(), pull(7), write)
	if result.OK || result.Code != "stale" || result.Message != "the pull request head moved from "+writeHead+" to "+writeMoved ||
		len(double.calls) != 1 {
		t.Fatalf("moved = %+v", result)
	}
	double = &writeDouble{check: checkedAnswer(nil, upper(writeHead), false, map[string]any{"pullRequest": map[string]any{"id": "pull-7"}}),
		mutations: []any{payloadOf("resolveReviewThread", map[string]any{})}}
	if result := writeProvider(double).WriteReview(context.Background(), pull(7), write); !result.OK {
		t.Fatalf("upper = %+v", result)
	}
	for _, target := range []any{map[string]any{"pullRequest": map[string]any{"id": "pull-8"}}, nil, map[string]any{}} {
		double := &writeDouble{check: checkedAnswer(nil, writeHead, false, target)}
		result := writeProvider(double).WriteReview(context.Background(), pull(7), write)
		if result.OK || result.Code != "failed" || result.Message != "thread-1 is not a review thread or comment of pull request 7" {
			t.Fatalf("%v: %+v", target, result)
		}
	}
}

func TestWriteReviewChecksWithoutTarget(t *testing.T) {
	reviewID := "review-1"
	double := &writeDouble{check: checkedAnswer(&reviewID, writeHead, true, nil),
		mutations: []any{payloadOf("deletePullRequestReview", map[string]any{})}}
	writeProvider(double).WriteReview(context.Background(), pull(7), forge.ForgeReviewWrite{
		Kind: forge.ReviewWriteDiscardPending, HeadSha: writeHead, Review: "review-1"})
	want := []string{"api", "graphql", "--hostname", "github.com", "-f", "query=" + writeCheckQuery,
		"-f", "owner=octo", "-f", "name=demo", "-F", "number=7"}
	if !reflect.DeepEqual(double.calls[0].args, want) {
		t.Fatalf("check = %v", double.calls[0].args)
	}
}

func TestWriteReviewReportsCheckFailures(t *testing.T) {
	write := forge.ForgeReviewWrite{Kind: forge.ReviewWriteResolve, HeadSha: writeHead, Thread: "thread-1", Resolved: true}
	double := &writeDouble{check: GhOutput{ExitCode: 1, Stderr: "gh: Server Error (HTTP 502)"}}
	if result := writeProvider(double).WriteReview(context.Background(), pull(7), write); result.OK || result.Code != "failed" ||
		result.Message != "gh: Server Error (HTTP 502)" {
		t.Fatalf("down = %+v", result)
	}
	double = &writeDouble{check: outputOf(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": nil}}})}
	if result := writeProvider(double).WriteReview(context.Background(), pull(7), write); result.OK || result.Code != "failed" ||
		result.Message != "unexpected GitHub response to the pull request check" {
		t.Fatalf("odd = %+v", result)
	}
}

func TestWriteReviewReportsMutationOutcomes(t *testing.T) {
	cases := []struct {
		answer  any
		code    string
		message string
	}{
		{&GhUnavailableError{"gh could not start: ENOENT"}, "failed", "gh could not start: ENOENT"},
		{&GhTimeoutError{"gh api timed out after 30000ms"}, "unknown", "gh api timed out after 30000ms"},
		{outputOf(map[string]any{"data": map[string]any{"resolveReviewThread": nil},
			"errors": []any{map[string]any{"type": "NOT_FOUND", "message": "one"},
				map[string]any{"type": "FORBIDDEN", "message": "two"}}}), "failed", "one; two"},
		{outputOf(map[string]any{"data": nil,
			"errors": []any{map[string]any{"message": "Something went wrong while executing your query"}}}), "unknown",
			"Something went wrong while executing your query"},
		{outputOf(map[string]any{"errors": []any{map[string]any{"type": "UNPROCESSABLE", "message": "one"},
			map[string]any{"type": "INTERNAL", "message": "two"}}}), "unknown", "one; two"},
		{GhOutput{ExitCode: 1, Stderr: "gh: Validation Failed (HTTP 422)"}, "failed", "gh: Validation Failed (HTTP 422)"},
		{GhOutput{ExitCode: 1, Stderr: "gh: Server Error (HTTP 502)"}, "unknown", "gh: Server Error (HTTP 502)"},
		{GhOutput{ExitCode: 1, Stdout: "connection reset"}, "unknown", "connection reset"},
		{GhOutput{ExitCode: 1}, "unknown", "gh exited with 1"},
		{GhOutput{Stdout: "<html>"}, "unknown", "unexpected GitHub response to resolveReviewThread"},
		{payloadOf("resolveReviewThread", nil), "unknown", "unexpected GitHub response to resolveReviewThread"},
	}
	for _, entry := range cases {
		d := &writeDouble{check: checkedAnswer(nil, writeHead, false, map[string]any{"pullRequest": map[string]any{"id": "pull-7"}})}
		switch value := entry.answer.(type) {
		case error:
			d.mutations = []any{value}
		case GhOutput:
			d.mutations = []any{value}
		}
		result := writeProvider(d).WriteReview(context.Background(), pull(7), forge.ForgeReviewWrite{
			Kind: forge.ReviewWriteResolve, HeadSha: writeHead, Thread: "thread-1", Resolved: true})
		if result.OK || result.Code != entry.code || result.Message != entry.message {
			t.Fatalf("%s: %+v", entry.message, result)
		}
	}
	// A payload beside errors about its fields counts as applied.
	double := &writeDouble{check: checkedAnswer(nil, writeHead, false, map[string]any{"pullRequest": map[string]any{"id": "pull-7"}}),
		mutations: []any{outputOf(map[string]any{"data": map[string]any{"resolveReviewThread": map[string]any{"thread": nil}},
			"errors": []any{map[string]any{"message": "thread is not visible"}}})}}
	if result := writeProvider(double).WriteReview(context.Background(), pull(7), forge.ForgeReviewWrite{
		Kind: forge.ReviewWriteResolve, HeadSha: writeHead, Thread: "thread-1", Resolved: true}); !result.OK {
		t.Fatalf("payload = %+v", result)
	}
}

func TestWriteReviewThrowsOnCancelBeforeMutation(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errKilled)
	provider := NewGitHubProvider(func(context.Context, []string, *string) (GhOutput, error) {
		return checkedAnswer(nil, writeHead, false, map[string]any{"pullRequest": map[string]any{"id": "pull-7"}}), nil
	}, []string{"github.com"}, defaultLimits())
	result := provider.WriteReview(ctx, pull(7), forge.ForgeReviewWrite{
		Kind: forge.ReviewWriteResolve, HeadSha: writeHead, Thread: "thread-1", Resolved: true})
	if result.OK || result.Message != "cancelled" {
		t.Fatalf("result = %+v", result)
	}
}

func TestWriteReviewRefusesUnconfiguredHostAndUnsafeHead(t *testing.T) {
	dh := &writeDouble{check: checkedAnswer(nil, writeHead, false, nil)}
	provider := writeProvider(dh)
	foreign := forge.ForgeRepository{Forge: "github", Host: "ghe.other.example", Owner: "octo", Name: "demo"}
	if result := provider.WriteReview(context.Background(), forge.ChangeRequestRef{Repository: foreign, Number: 7},
		forge.ForgeReviewWrite{Kind: forge.ReviewWriteResolve, HeadSha: writeHead, Thread: "t"}); result.OK ||
		result.Message != `forge-github: host "ghe.other.example" is not configured` {
		t.Fatalf("foreign = %+v", result)
	}
	if result := provider.WriteReview(context.Background(), pull(7), forge.ForgeReviewWrite{
		Kind: forge.ReviewWriteResolve, HeadSha: "main", Thread: "t"}); result.OK ||
		result.Message != `forge-github: invalid head commit "main"` {
		t.Fatalf("unsafe = %+v", result)
	}
	if len(dh.calls) != 0 {
		t.Fatal("no request may be sent")
	}
}
