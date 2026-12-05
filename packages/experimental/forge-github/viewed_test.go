// Port of DSH packages/experimental/forge-github/tests/viewed.spec.ts.

package forgegithub

import (
	"context"
	"reflect"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

const viewedHead = "ffffffffffffffffffffffffffffffffffffffff"

// viewedPageFixture is one files page at head with the viewer's marks.
func viewedPageFixture(files [][2]string, head string, total int, next *string) map[string]any {
	nodes := []any{}
	for _, file := range files {
		nodes = append(nodes, map[string]any{"path": file[0], "viewerViewedState": file[1]})
	}
	if head == "" {
		head = viewedHead
	}
	info := map[string]any{"hasNextPage": next != nil, "endCursor": nil}
	if next != nil {
		info["endCursor"] = *next
	}
	return map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
		"headRefOid": head, "files": map[string]any{"totalCount": total, "pageInfo": info, "nodes": nodes}}}}}
}

func TestReadViewedReadsAcrossPages(t *testing.T) {
	provider, gh := providerFor(func(args []string, _ *string) (GhOutput, error) {
		if argsHas(args, "cursor=files-1") {
			return outputOf(viewedPageFixture([][2]string{{"src/c.ts", "LATER_STATE"}}, "", 3, nil)), nil
		}
		return outputOf(viewedPageFixture([][2]string{{"src/a.ts", "VIEWED"}, {"src/b.ts", "DISMISSED"}}, "", 3, strPtr("files-1"))), nil
	})
	result := provider.ViewedFiles(context.Background(), pull(7), upper(viewedHead))
	if result.Failure != nil {
		t.Fatalf("result = %+v", result)
	}
	if result.Value.HeadSha != viewedHead || !reflect.DeepEqual(result.Value.Files, map[string]forge.ForgeViewedState{
		"src/a.ts": forge.ViewedViewed, "src/b.ts": forge.ViewedDismissed, "src/c.ts": forge.ViewedUnviewed}) || result.Value.Truncated {
		t.Fatalf("viewed = %+v", result.Value)
	}
	calls := gh.recorded()
	if !reflect.DeepEqual(calls[0].args, []string{"api", "graphql", "--hostname", "github.com", "-f", "query=" + viewedQuery,
		"-f", "owner=octo", "-f", "name=demo", "-F", "number=7", "-F", "first=100"}) {
		t.Fatalf("call = %v", calls[0].args)
	}
	if !argsHas(calls[1].args, "cursor=files-1") {
		t.Fatalf("second call = %v", calls[1].args)
	}
}

func TestReadViewedKeepsObjectPropertyPaths(t *testing.T) {
	provider, _ := providerFor(func([]string, *string) (GhOutput, error) {
		return outputOf(viewedPageFixture([][2]string{{"__proto__", "VIEWED"}, {"constructor", "UNVIEWED"},
			{"toString", "constructor"}}, "", 3, nil)), nil
	})
	result := provider.ViewedFiles(context.Background(), pull(7), viewedHead)
	if result.Failure != nil || result.Value.Files["__proto__"] != forge.ViewedViewed ||
		result.Value.Files["constructor"] != forge.ViewedUnviewed || result.Value.Files["toString"] != forge.ViewedUnviewed {
		t.Fatalf("viewed = %+v", result)
	}
}

func TestReadViewedStopsAtLimit(t *testing.T) {
	provider, gh := providerFor(func([]string, *string) (GhOutput, error) {
		return outputOf(viewedPageFixture([][2]string{{"src/a.ts", "VIEWED"}, {"src/b.ts", "UNVIEWED"}}, "", 5, strPtr("files-1"))), nil
	})
	provider.limits.MaxViewedFiles = 2
	result := provider.ViewedFiles(context.Background(), pull(7), viewedHead)
	if result.Failure != nil || !result.Value.Truncated || len(result.Value.Files) != 2 {
		t.Fatalf("bounded = %+v", result)
	}
	if len(gh.recorded()) != 1 || gh.recorded()[0].args[len(gh.recorded()[0].args)-1] != "first=2" {
		t.Fatalf("calls = %v", gh.recorded())
	}
}

func TestReadViewedReportsFailures(t *testing.T) {
	cases := []struct {
		files   [][2]string
		head    string
		total   int
		next    *string
		failure *forge.ForgeFailure
	}{
		{nil, rep("e", 40), 0, nil, &forge.ForgeFailure{Code: forge.FailureStale,
			Message: "the pull request head moved from " + viewedHead + " to " + rep("e", 40)}},
		{nil, "", 0, nil, &forge.ForgeFailure{Code: forge.FailureUnavailable,
			Message: "unexpected GitHub response to the viewed file read"}},
	}
	for _, entry := range cases {
		provider, _ := providerFor(func([]string, *string) (GhOutput, error) {
			if entry.head == "" {
				return outputOf(map[string]any{"data": map[string]any{}}), nil
			}
			return outputOf(viewedPageFixture(entry.files, entry.head, entry.total, entry.next)), nil
		})
		result := provider.ViewedFiles(context.Background(), pull(7), viewedHead)
		if result.Failure == nil || !reflect.DeepEqual(*result.Failure, *entry.failure) {
			t.Fatalf("%+v: %+v", entry.failure, result)
		}
	}
	provider, _ := providerFor(func([]string, *string) (GhOutput, error) {
		return outputOf(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": nil}}}), nil
	})
	if result := provider.ViewedFiles(context.Background(), pull(7), viewedHead); result.Failure == nil ||
		result.Failure.Message != "pull request 7 was not found" {
		t.Fatalf("missing = %+v", result)
	}
	provider, _ = providerFor(func([]string, *string) (GhOutput, error) {
		return outputOf(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
			"headRefOid": viewedHead, "files": nil}}}}), nil
	})
	if result := provider.ViewedFiles(context.Background(), pull(7), viewedHead); result.Failure == nil ||
		result.Failure.Message != "GitHub did not list the pull request files" {
		t.Fatalf("files null = %+v", result)
	}
	provider, _ = providerFor(func([]string, *string) (GhOutput, error) {
		return outputOf(viewedPageFixture([][2]string{{"a", "VIEWED"}}, "", 9, strPtr("files-1"))), nil
	})
	if result := provider.ViewedFiles(context.Background(), pull(7), viewedHead); result.Failure == nil ||
		result.Failure.Message != "GitHub file pagination did not advance" {
		t.Fatalf("repeat = %+v", result)
	}
	if result := provider.ViewedFiles(context.Background(), pull(7), "main"); result.Failure == nil ||
		result.Failure.Message != `forge-github: invalid head commit "main"` {
		t.Fatalf("unsafe = %+v", result)
	}
}

func TestWriteViewedSendsMutationOnStdin(t *testing.T) {
	for _, entry := range []struct {
		viewed bool
		query  string
		field  string
	}{
		{true, markViewedMutation, "markFileAsViewed"},
		{false, unmarkViewedMutation, "unmarkFileAsViewed"},
	} {
		provider, gh := providerFor(func(args []string, _ *string) (GhOutput, error) {
			if argsHas(args, "--input") {
				return outputOf(map[string]any{"data": map[string]any{entry.field: map[string]any{"clientMutationId": nil}}}), nil
			}
			return outputOf(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
				"id": "PR_7", "headRefOid": viewedHead}}}}), nil
		})
		failure, err := provider.SetViewed(context.Background(), pull(7), forge.ForgeViewedRequest{
			Path: "src/a b.ts", Viewed: entry.viewed, HeadSha: viewedHead})
		if failure != nil || err != nil {
			t.Fatalf("failure = %+v err = %v", failure, err)
		}
		calls := gh.recorded()
		if !argsHas(calls[0].args, "query="+pullRequestNodeQuery) {
			t.Fatalf("check call = %v", calls[0].args)
		}
		if !reflect.DeepEqual(calls[1].args, []string{"api", "graphql", "--hostname", "github.com", "--input", "-"}) {
			t.Fatalf("mutation call = %v", calls[1].args)
		}
		body := bodyOf(t, calls[1])
		if body["query"] != entry.query {
			t.Fatalf("query = %v", body["query"])
		}
		variables, _ := asObject(body["variables"])
		if variables["id"] != "PR_7" || variables["path"] != "src/a b.ts" {
			t.Fatalf("variables = %v", variables)
		}
	}
}

func TestWriteViewedRefusesStaleHeadAndPassesRefusals(t *testing.T) {
	provider, gh := providerFor(func(args []string, _ *string) (GhOutput, error) {
		if argsHas(args, "--input") {
			return failureOutput(map[string]any{"data": nil,
				"errors": []any{map[string]any{"type": "FORBIDDEN", "message": "Resource not accessible by integration"}}}, 1, ""), nil
		}
		return outputOf(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
			"id": "PR_7", "headRefOid": rep("e", 40)}}}}), nil
	})
	failure, _ := provider.SetViewed(context.Background(), pull(7), forge.ForgeViewedRequest{Path: "a", Viewed: true, HeadSha: viewedHead})
	if failure == nil || failure.Code != forge.ActionStale {
		t.Fatalf("stale = %+v", failure)
	}
	if len(gh.recorded()) != 1 {
		t.Fatal("no mutation may be sent")
	}
	provider, _ = providerFor(func(args []string, _ *string) (GhOutput, error) {
		if argsHas(args, "--input") {
			return failureOutput(map[string]any{"data": nil,
				"errors": []any{map[string]any{"type": "FORBIDDEN", "message": "Resource not accessible by integration"}}}, 1, ""), nil
		}
		return outputOf(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
			"id": "PR_7", "headRefOid": viewedHead}}}}), nil
	})
	failure, _ = provider.SetViewed(context.Background(), pull(7), forge.ForgeViewedRequest{Path: "a", Viewed: true, HeadSha: viewedHead})
	if failure == nil || failure.Code != forge.ActionFailed || failure.Message != "Resource not accessible by integration" {
		t.Fatalf("refusal = %+v", failure)
	}
	if _, err := provider.SetViewed(context.Background(), pull(7), forge.ForgeViewedRequest{Path: "a", Viewed: true, HeadSha: "main"}); err == nil ||
		err.Error() != `forge-github: invalid head commit "main"` {
		t.Fatalf("error = %v", err)
	}
}
