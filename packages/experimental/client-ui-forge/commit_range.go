// Port of DSH packages/experimental/client-ui-forge/src/commit-range.ts:
// checks of a chosen run of commits against a commit list.

package clientuiforge

import forge "github.com/zeokeel/zeokeel/packages/experimental/forge"

// ForgeCommitRange is a chosen run of commits, both ends included.
type ForgeCommitRange struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Kinds of CommitRangeStart.
const (
	// RangeStartCommit means the run is linear and starts at Start.
	RangeStartCommit = "commit"
	// RangeStartMissing means an end is not listed, or `to` is listed before `from`.
	RangeStartMissing = "missing"
	// RangeStartNotLinear means a commit of the run does not have the commit
	// listed before it as its first parent.
	RangeStartNotLinear = "not-linear"
)

// CommitRangeStart is DSH `ForgeCommit | 'missing' | 'not-linear'`.
type CommitRangeStart struct {
	Kind   string
	Commit forge.ForgeCommit
}

// RangeStart finds the first commit of a chosen run in a commit list, oldest
// first. Two ends describe the run only when each commit after the first has
// the commit listed before it as its first parent.
func RangeStart(commits []forge.ForgeCommit, chosen ForgeCommitRange) CommitRangeStart {
	first, last := -1, -1
	for index, commit := range commits {
		if commit.Sha == chosen.From && first < 0 {
			first = index
		}
		if commit.Sha == chosen.To {
			last = index
		}
	}
	if first < 0 || last < first {
		return CommitRangeStart{Kind: RangeStartMissing}
	}
	for index := first + 1; index <= last; index++ {
		parent := commits[index].Parent
		if parent == nil || *parent != commits[index-1].Sha {
			return CommitRangeStart{Kind: RangeStartNotLinear}
		}
	}
	return CommitRangeStart{Kind: RangeStartCommit, Commit: commits[first]}
}
