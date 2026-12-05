// Port of DSH packages/experimental/forge-github/tests/compare.spec.ts.

package forgegithub

import (
	"context"
	"reflect"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

func TestReadComparisonReadsTheDiffMediaType(t *testing.T) {
	base, head := rep("a", 40), rep("b", 64)
	calls := [][]string{}
	answer := "diff --git a/x b/x\n"
	refused := &forge.ForgeFailure{Code: forge.FailureTooLarge, Message: "Not Acceptable"}
	read := func(_ context.Context, args []string) (string, *forge.ForgeFailure, error) {
		calls = append(calls, append([]string{}, args...))
		if answer != "" {
			return answer, nil, nil
		}
		return "", refused, nil
	}
	patch, failure, err := readComparison(read, demo, base, head, context.Background())
	if err != nil || failure != nil || patch != "diff --git a/x b/x\n" {
		t.Fatalf("patch = %q failure %+v err %v", patch, failure, err)
	}
	want := []string{"api", "--hostname", "github.com", "--allow-escape-sequences",
		"-H", "Accept: application/vnd.github.diff", "repos/octo/demo/compare/" + base + "..." + head}
	if !reflect.DeepEqual(calls[0], want) {
		t.Fatalf("call = %v", calls[0])
	}
	answer = ""
	if _, failure, _ := readComparison(read, demo, base, head, context.Background()); failure == nil || !reflect.DeepEqual(*failure, *refused) {
		t.Fatalf("failure = %+v", failure)
	}
}

func TestReadComparisonRepeatsForOlderGh(t *testing.T) {
	base, head := rep("a", 40), rep("b", 64)
	calls := [][]string{}
	answers := []struct {
		patch   string
		failure *forge.ForgeFailure
	}{
		{"", &forge.ForgeFailure{Code: forge.FailureUnavailable, Message: unknownAllowEscapes}},
		{"diff --git a/x b/x\n", nil},
		{"", &forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "Server Error"}},
	}
	read := func(_ context.Context, args []string) (string, *forge.ForgeFailure, error) {
		calls = append(calls, append([]string{}, args...))
		entry := answers[0]
		answers = answers[1:]
		return entry.patch, entry.failure, nil
	}
	patch, failure, err := readComparison(read, demo, base, head, context.Background())
	if err != nil || failure != nil || patch != "diff --git a/x b/x\n" {
		t.Fatalf("patch = %q failure %+v", patch, failure)
	}
	want := []string{"api", "--hostname", "github.com", "-H", "Accept: application/vnd.github.diff",
		"repos/octo/demo/compare/" + base + "..." + head}
	if !reflect.DeepEqual(calls[1], want) {
		t.Fatalf("retry = %v", calls[1])
	}
	if _, failure, _ := readComparison(read, demo, base, head, context.Background()); failure == nil || failure.Message != "Server Error" {
		t.Fatalf("failure = %+v", failure)
	}
	if len(calls) != 3 {
		t.Fatalf("calls = %d", len(calls))
	}
}

func TestReadComparisonRefusesUnsafeCommits(t *testing.T) {
	base, head := rep("a", 40), rep("b", 64)
	calls := 0
	read := func(context.Context, []string) (string, *forge.ForgeFailure, error) {
		calls++
		return "", nil, nil
	}
	for _, commits := range [][2]string{{"main", head}, {base, "HEAD"}} {
		_, _, err := readComparison(read, demo, commits[0], commits[1], context.Background())
		invalid := commits[0]
		if commits[0] == base {
			invalid = commits[1]
		}
		if err == nil || err.Error() != `forge-github: invalid commit "`+invalid+`"` {
			t.Fatalf("error = %v", err)
		}
	}
	if calls != 0 {
		t.Fatalf("calls = %d", calls)
	}
}
