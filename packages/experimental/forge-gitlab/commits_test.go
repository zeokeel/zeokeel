// Port of DSH tests/commits.spec.ts.

package forgegitlab

import (
	"context"
	"encoding/json"
	"reflect"
	"regexp"
	"strconv"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// commitNodeOf is commit n of a merge request whose commits are numbered oldest
// first from 1.
func commitNodeOf(n int) map[string]any {
	parentIDs := []any{}
	if n != 1 {
		parentIDs = append(parentIDs, hexCommit(n-1), hexCommit(0xffff))
	}
	var author any
	if n%2 != 0 {
		author = "Lin"
	}
	return map[string]any{
		"id": hexCommit(n), "parent_ids": parentIDs, "title": "Commit " + jsInt(n), "author_name": author,
		"authored_date": "2026-11-0" + jsInt(n%9+1) + "T00:00:00Z",
	}
}

// hexCommit is n as a 40-digit hexadecimal object name.
func hexCommit(n int) string {
	digits := strconv.FormatInt(int64(n), 16)
	for len(digits) < 40 {
		digits = "0" + digits
	}
	return digits
}

// commitPage is a `glab api -i` page of commits newest first, total in all.
func commitPage(total *int, numbers []int) GlabOutput {
	header := "HTTP/1.1 200 OK\r\n"
	if total != nil {
		header += "X-Total: " + jsInt(*total) + "\r\n"
	}
	values := make([]any, 0, len(numbers))
	for _, number := range numbers {
		values = append(values, commitNodeOf(number))
	}
	return output(header + "\r\n" + jsonText(values))
}

// jsonText marshals a value.
func jsonText(value any) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

// commitRange is commits from down to, newest first.
func commitRange(from, to int) []int {
	numbers := make([]int, 0, from-to+1)
	for number := from; number >= to; number-- {
		numbers = append(numbers, number)
	}
	return numbers
}

func TestListsOnePageOldestFirst(t *testing.T) {
	glab := staticGlab(commitPage(intPtr(3), commitRange(3, 1)))
	listed, failure, err := ReadCommits(context.Background(), NewGitLabApi(glab.run), merge(6), 250)
	if err != nil || failure != nil {
		t.Fatalf("ReadCommits = %v, %v", failure, err)
	}
	commits := make([]forge.ForgeCommit, 0, 3)
	for _, number := range []int{1, 2, 3} {
		var parent *string
		if number != 1 {
			parent = ptr(hexCommit(number - 1))
		}
		var author *string
		if number%2 != 0 {
			author = ptr("Lin")
		}
		commits = append(commits, forge.ForgeCommit{Sha: hexCommit(number), Parent: parent, Title: "Commit " + jsInt(number),
			Author: author, AuthoredAt: "2026-11-0" + jsInt(number%9+1) + "T00:00:00Z"})
	}
	want := forge.ForgeCommitList{HeadSha: hexCommit(3), Commits: commits}
	if !reflect.DeepEqual(listed, want) {
		t.Errorf("listed = %#v; want %#v", listed, want)
	}
	if len(glab.recorded()) != 1 || lastArg(glab.recorded()[0]) != mrPath(6)+"/commits?per_page=100&page=1" {
		t.Errorf("calls = %+v", glab.recorded())
	}
}

func TestReadsThePagesThatHoldTheOldestCommits(t *testing.T) {
	glab := newFakeGlab(func(path string, _ glabCall) (GlabOutput, error) {
		page := pageNumber(path)
		from := 250 - (page-1)*100
		to := max(1, 250-page*100+1)
		return commitPage(intPtr(250), commitRange(from, to)), nil
	})
	listed, failure, err := ReadCommits(context.Background(), NewGitLabApi(glab.run), merge(6), 120)
	if err != nil || failure != nil {
		t.Fatalf("ReadCommits = %v, %v", failure, err)
	}
	if !listed.Truncated || listed.HeadSha != hexCommit(250) {
		t.Fatalf("listed = %+v", listed)
	}
	wantTitles := []string{}
	for number := 1; number <= 120; number++ {
		wantTitles = append(wantTitles, "Commit "+jsInt(number))
	}
	gotTitles := []string{}
	for _, commit := range listed.Commits {
		gotTitles = append(gotTitles, commit.Title)
	}
	if !reflect.DeepEqual(gotTitles, wantTitles) {
		t.Errorf("titles = %v; want %v", gotTitles, wantTitles)
	}
	pages := []string{}
	for _, call := range glab.recorded() {
		pages = append(pages, jsInt(pageNumber(lastArg(call))))
	}
	if !reflect.DeepEqual(pages, []string{"1", "2", "3"}) {
		t.Errorf("pages = %v", pages)
	}
}

func TestCountsTheFirstPageWhenGitLabGivesNoTotal(t *testing.T) {
	glab := staticGlab(commitPage(nil, commitRange(2, 1)))
	listed, failure, err := ReadCommits(context.Background(), NewGitLabApi(glab.run), merge(6), 250)
	if err != nil || failure != nil {
		t.Fatalf("ReadCommits = %v, %v", failure, err)
	}
	if listed.Truncated {
		t.Error("truncated = true")
	}
	if len(listed.Commits) != 2 || listed.Commits[0].Title != "Commit 1" || listed.Commits[1].Title != "Commit 2" {
		t.Errorf("commits = %+v", listed.Commits)
	}
}

func TestReportsFailingCommitListings(t *testing.T) {
	cases := []struct {
		label  string
		answer func(path string) GlabOutput
		want   forge.ForgeFailure
	}{
		{"a failed first page", func(string) GlabOutput { return failed("", 1, "glab: (HTTP 404)") },
			forge.ForgeFailure{Code: forge.FailureNotFound, Message: "(HTTP 404)"}},
		{"an unexpected first page", func(string) GlabOutput { return output("HTTP/1.1 200 OK\r\n\r\n{\"x\":1}") },
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitLab response to the commit listing"}},
		{"no commits", func(string) GlabOutput { return commitPage(intPtr(0), nil) },
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "merge request 6 lists no commits"}},
		{"a failed later page", func(path string) GlabOutput {
			if endsWith(path, "page=1") {
				return commitPage(intPtr(150), commitRange(150, 51))
			}
			return failed("", 1, "glab: (HTTP 500)")
		}, forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "(HTTP 500)"}},
		{"an unexpected later page", func(path string) GlabOutput {
			if endsWith(path, "page=1") {
				return commitPage(intPtr(150), commitRange(150, 51))
			}
			return output("HTTP/1.1 200 OK\r\n\r\n{}")
		}, forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitLab response to the commit listing"}},
	}
	for _, entry := range cases {
		glab := newFakeGlab(func(path string, _ glabCall) (GlabOutput, error) { return entry.answer(path), nil })
		_, failure, err := ReadCommits(context.Background(), NewGitLabApi(glab.run), merge(6), 250)
		if err != nil || failure == nil || *failure != entry.want {
			t.Errorf("%s: failure = %v, %v; want %+v", entry.label, failure, err, entry.want)
		}
	}
}

// ptr is a pointer to value.
func ptr[T any](value T) *T { return &value }

// pageNumber is the `page` query parameter of a path, or 0.
func pageNumber(path string) int {
	match := pageParameter.FindStringSubmatch(path)
	if match == nil {
		return 0
	}
	value, err := strconv.Atoi(match[1])
	if err != nil {
		return 0
	}
	return value
}

// pageParameter matches the `page` query parameter.
var pageParameter = regexp.MustCompile(`[?&]page=([0-9]+)`)

// endsWith reports whether text ends with suffix.
func endsWith(text, suffix string) bool {
	return len(text) >= len(suffix) && text[len(text)-len(suffix):] == suffix
}
