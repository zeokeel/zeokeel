// Port of DSH packages/experimental/forge-github/tests/review.spec.ts.

package forgegithub

import (
	"context"
	"reflect"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

const reviewHead = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// reviewFixture answers the preflight read with an open pull request at head,
// and every later call with success.
type reviewFixture struct {
	head    string
	state   string
	success GhOutput
	calls   []ghCall
}

func (f *reviewFixture) run(_ context.Context, args []string, input *string) (GhOutput, error) {
	f.calls = append(f.calls, ghCall{args: append([]string{}, args...), input: input})
	if len(f.calls) == 1 {
		return outputOf(map[string]any{"head": map[string]any{"sha": f.head}, "state": f.state}), nil
	}
	return f.success, nil
}

// reviewProvider wires a fixture into a provider.
func (f *reviewFixture) provider() *GitHubProvider {
	return NewGitHubProvider(f.run, []string{"github.com"}, defaultLimits())
}

// reviewComment is the multiline left-side comment the specs post.
func reviewComment() forge.ForgeLineComment {
	return forge.ForgeLineComment{Path: "src/space name.ts", Side: "L", StartLine: 3, EndLine: 5,
		Body: "Check `$(secret)`\n第二行"}
}

func reviewSuccess() GhOutput {
	return outputOf(map[string]any{"html_url": "https://github.com/octo/demo/pull/7#discussion_r1"})
}

func TestSubmitReviewPostsOneComment(t *testing.T) {
	fixture := &reviewFixture{head: reviewHead, state: "open", success: reviewSuccess()}
	result := fixture.provider().SubmitReview(context.Background(), pull(7),
		forge.ForgeReviewRequest{Kind: forge.ReviewRequestComment, HeadSha: reviewHead, Comment: func() *forge.ForgeLineComment {
			comment := reviewComment()
			return &comment
		}()})
	if !result.OK || result.URL != "https://github.com/octo/demo/pull/7#discussion_r1" {
		t.Fatalf("result = %+v", result)
	}
	if len(fixture.calls) != 2 {
		t.Fatalf("calls = %v", fixture.calls)
	}
	want := []string{"api", "--hostname", "github.com", "--method", "POST", "repos/octo/demo/pulls/7/comments", "--input", "-"}
	if !reflect.DeepEqual(fixture.calls[1].args, want) {
		t.Fatalf("call = %v", fixture.calls[1].args)
	}
	wantBody := `{"commit_id":"` + reviewHead + `","path":"src/space name.ts","side":"LEFT","line":5,"body":"Check ` +
		"`$(secret)`" + `\n第二行","start_line":3,"start_side":"LEFT"}`
	if fixture.calls[1].input == nil || *fixture.calls[1].input != wantBody {
		t.Fatalf("stdin = %v", fixture.calls[1].input)
	}
}

func TestSubmitReviewSendsReviews(t *testing.T) {
	wantEvent := map[forge.ForgeReviewEvent]string{forge.ReviewEventComment: "COMMENT",
		forge.ReviewEventApprove: "APPROVE", forge.ReviewEventRequestChanges: "REQUEST_CHANGES"}
	for event, graphqlEvent := range wantEvent {
		fixture := &reviewFixture{head: reviewHead, state: "open", success: reviewSuccess()}
		second := reviewComment()
		second.Side = "R"
		second.StartLine = 5
		result := fixture.provider().SubmitReview(context.Background(), pull(7), forge.ForgeReviewRequest{
			Kind: forge.ReviewRequestReview, HeadSha: reviewHead, Event: event, Body: "Summary",
			Comments: []forge.ForgeLineComment{reviewComment(), second}})
		if !result.OK || len(fixture.calls) != 2 {
			t.Fatalf("%s: %+v", event, result)
		}
		body := bodyOf(t, fixture.calls[1])
		if body["commit_id"] != reviewHead || body["event"] != graphqlEvent || body["body"] != "Summary" {
			t.Fatalf("%s: body = %v", event, body)
		}
		comments, _ := asArray(body["comments"])
		if len(comments) != 2 {
			t.Fatalf("%s: comments = %v", event, comments)
		}
		first, _ := asObject(comments[0])
		if first["path"] != "src/space name.ts" || first["side"] != "LEFT" || first["line"] != float64(5) ||
			first["start_line"] != float64(3) || first["start_side"] != "LEFT" {
			t.Fatalf("%s: first = %v", event, first)
		}
		secondValue, _ := asObject(comments[1])
		if secondValue["side"] != "RIGHT" || secondValue["line"] != float64(5) || secondValue["start_line"] != nil {
			t.Fatalf("%s: second = %v", event, secondValue)
		}
		if !argsHas(fixture.calls[1].args, "repos/octo/demo/pulls/7/reviews") {
			t.Fatalf("%s: call = %v", event, fixture.calls[1].args)
		}
	}
}

func TestSubmitReviewRefusesChangedHeads(t *testing.T) {
	fixture := &reviewFixture{head: reviewHead, state: "open", success: reviewSuccess()}
	result := fixture.provider().SubmitReview(context.Background(), pull(7),
		forge.ForgeReviewRequest{Kind: forge.ReviewRequestComment, HeadSha: rep("b", 40), Comment: func() *forge.ForgeLineComment {
			comment := reviewComment()
			return &comment
		}()})
	if result.OK || result.Code != "stale" || result.Message != "The pull request head has changed" {
		t.Fatalf("result = %+v", result)
	}
	if len(fixture.calls) != 1 {
		t.Fatalf("calls = %d", len(fixture.calls))
	}
}

func TestSubmitReviewClassifiesRefusals(t *testing.T) {
	cases := []struct {
		stderr string
		code   string
	}{
		{"gh: Validation failed (HTTP 422)", "failed"},
		{"gh: Bad credentials (HTTP 401)", "failed"},
		{"gh: Server error (HTTP 503)", "unknown"},
	}
	for _, entry := range cases {
		fixture := &reviewFixture{head: reviewHead, state: "open",
			success: GhOutput{ExitCode: 1, Stderr: entry.stderr}}
		result := fixture.provider().SubmitReview(context.Background(), pull(7), forge.ForgeReviewRequest{
			Kind: forge.ReviewRequestComment, HeadSha: reviewHead, Comment: func() *forge.ForgeLineComment {
				comment := reviewComment()
				return &comment
			}()})
		if result.OK || result.Code != entry.code || len(fixture.calls) != 2 {
			t.Fatalf("%s: %+v", entry.stderr, result)
		}
	}
}

func TestSubmitReviewRetainsUncertainty(t *testing.T) {
	cases := []struct {
		err  error
		code string
	}{
		{&GhTimeoutError{"timed out"}, "unknown"},
		{&GhUnavailableError{"missing"}, "failed"},
	}
	for _, entry := range cases {
		calls := 0
		provider := NewGitHubProvider(func(ctx context.Context, args []string, input *string) (GhOutput, error) {
			calls++
			if calls == 1 {
				return outputOf(map[string]any{"head": map[string]any{"sha": reviewHead}, "state": "open"}), nil
			}
			return GhOutput{}, entry.err
		}, []string{"github.com"}, defaultLimits())
		result := provider.SubmitReview(context.Background(), pull(7), forge.ForgeReviewRequest{
			Kind: forge.ReviewRequestComment, HeadSha: reviewHead, Comment: func() *forge.ForgeLineComment {
				comment := reviewComment()
				return &comment
			}()})
		if result.OK || result.Code != entry.code || calls != 2 {
			t.Fatalf("%v: %+v calls %d", entry.err, result, calls)
		}
	}
}

func TestSubmitReviewRejectsUnexpectedReceipts(t *testing.T) {
	for _, receipt := range []string{"{}", `{"html_url":"http://github.com/octo/demo/pull/7"}`,
		`{"html_url":"https://elsewhere.test/review"}`} {
		fixture := &reviewFixture{head: reviewHead, state: "open", success: GhOutput{Stdout: receipt}}
		result := fixture.provider().SubmitReview(context.Background(), pull(7), forge.ForgeReviewRequest{
			Kind: forge.ReviewRequestComment, HeadSha: reviewHead, Comment: func() *forge.ForgeLineComment {
				comment := reviewComment()
				return &comment
			}()})
		if result.OK || result.Code != "unknown" || len(fixture.calls) != 2 {
			t.Fatalf("%s: %+v", receipt, result)
		}
	}
}

func TestSubmitReviewDoesNotWriteAfterBadPreflight(t *testing.T) {
	cases := []struct {
		value any
	}{
		{map[string]any{"head": map[string]any{"sha": reviewHead}, "state": "closed"}},
		{map[string]any{"head": nil}},
	}
	for _, entry := range cases {
		fixture := &reviewFixture{head: reviewHead, state: "open", success: reviewSuccess()}
		provider := NewGitHubProvider(func(ctx context.Context, args []string, input *string) (GhOutput, error) {
			fixture.calls = append(fixture.calls, ghCall{args: args})
			return outputOf(entry.value), nil
		}, []string{"github.com"}, defaultLimits())
		result := provider.SubmitReview(context.Background(), pull(7), forge.ForgeReviewRequest{
			Kind: forge.ReviewRequestComment, HeadSha: reviewHead, Comment: func() *forge.ForgeLineComment {
				comment := reviewComment()
				return &comment
			}()})
		if result.OK || result.Code != "failed" || len(fixture.calls) != 1 {
			t.Fatalf("%v: %+v calls %d", entry.value, result, len(fixture.calls))
		}
	}
}

func TestSubmitReviewReportsPreflightRefusals(t *testing.T) {
	cases := []struct {
		stderr  string
		stdout  string
		message string
	}{
		{"detail", "", "detail"},
		{"", "stdout detail", "stdout detail"},
		{"", "", "GitHub request failed"},
	}
	for _, entry := range cases {
		provider := NewGitHubProvider(func(context.Context, []string, *string) (GhOutput, error) {
			return GhOutput{ExitCode: 1, Stderr: entry.stderr, Stdout: entry.stdout}, nil
		}, []string{"github.com"}, defaultLimits())
		result := provider.SubmitReview(context.Background(), pull(7), forge.ForgeReviewRequest{
			Kind: forge.ReviewRequestComment, HeadSha: reviewHead, Comment: func() *forge.ForgeLineComment {
				comment := reviewComment()
				return &comment
			}()})
		if result.OK || result.Code != "failed" || result.Message != entry.message {
			t.Fatalf("%q/%q: %+v", entry.stderr, entry.stdout, result)
		}
	}
}

func TestSubmitReviewPropagatesCancellationAndHostFailures(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errKilled)
	provider := NewGitHubProvider(func(context.Context, []string, *string) (GhOutput, error) {
		return outputOf(map[string]any{"head": map[string]any{"sha": reviewHead}, "state": "open"}), nil
	}, []string{"github.com"}, defaultLimits())
	if result := provider.SubmitReview(ctx, pull(7), forge.ForgeReviewRequest{Kind: forge.ReviewRequestComment,
		HeadSha: reviewHead, Comment: func() *forge.ForgeLineComment { comment := reviewComment(); return &comment }()}); result.OK ||
		result.Code != "failed" || result.Message != "cancelled" {
		t.Fatalf("cancelled = %+v", result)
	}
	foreign := forge.ForgeRepository{Forge: "github", Host: "enterprise.test", Owner: "octo", Name: "demo"}
	result := NewGitHubProvider((&scriptedGh{}).run, []string{"enterprise.test"}, defaultLimits()).
		SubmitReview(context.Background(), forge.ChangeRequestRef{Repository: demo, Number: 7}, forge.ForgeReviewRequest{
			Kind: forge.ReviewRequestComment, HeadSha: reviewHead, Comment: func() *forge.ForgeLineComment {
				comment := reviewComment()
				return &comment
			}()})
	_ = foreign
	if result.OK || result.Code != "failed" || result.Message != `forge-github: host "github.com" is not configured` {
		t.Fatalf("foreign = %+v", result)
	}
}
