// Port of DSH packages/experimental/forge-github/src/compare.ts.
//
// Reads GitHub's patch between two commits through the REST compare endpoint.

package forgegithub

import (
	"context"
	"fmt"
	"strings"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// GhTextReader runs one reading `gh` command and maps a refusal to a failure,
// as the provider's reads do.
type GhTextReader func(ctx context.Context, args []string) (string, *forge.ForgeFailure, error)

// allowEscapes is the `gh` option that prints a response containing terminal
// escape sequences; `gh` 2.97 added it.
const allowEscapes = "--allow-escape-sequences"

// unknownAllowEscapes is what a `gh` older than 2.97 reports for allowEscapes,
// before it sends any request.
const unknownAllowEscapes = "unknown flag: " + allowEscapes

// readComparison reads the unified patch from the merge base of `base` and
// `head` to `head`, as GitHub computes the diff of a pull request with that
// base and head commit.
func readComparison(read GhTextReader, repository forge.ForgeRepository, base, head string, signal context.Context) (string, *forge.ForgeFailure, error) {
	for _, commit := range []string{base, head} {
		if !IsCommit(commit) {
			return "", nil, fmt.Errorf("forge-github: invalid commit %s", jsonQuote(commit))
		}
	}
	request := []string{"-H", "Accept: application/vnd.github.diff",
		"repos/" + repository.Owner + "/" + repository.Name + "/compare/" + base + "..." + head}
	patch, failure, err := read(signal, append([]string{"api", "--hostname", repository.Host, allowEscapes}, request...))
	if err != nil {
		return "", nil, err
	}
	if failure == nil || !strings.HasPrefix(failure.Message, unknownAllowEscapes) {
		return patch, failure, nil
	}
	return read(signal, append([]string{"api", "--hostname", repository.Host}, request...))
}
