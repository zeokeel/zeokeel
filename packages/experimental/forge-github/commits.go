// Port of DSH packages/experimental/forge-github/src/commits.ts.
//
// GitHub pull request commit listing through GraphQL, pinned to one head commit
// across pages.

package forgegithub

import (
	"context"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// commitsPage is the number of commits GitHub returns per GraphQL page, its
// connection maximum.
const commitsPage = 100

// commitsQuery reads one page of a pull request's commits with its head;
// `cursor` continues after the previous page.
const commitsQuery = `query($owner: String!, $name: String!, $number: Int!, $first: Int!, $cursor: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      headRefOid
      commits(first: $first, after: $cursor) {
        totalCount
        pageInfo { hasNextPage endCursor }
        nodes { commit { oid messageHeadline authoredDate author { name user { login } } parents(first: 1) { nodes { oid } } } }
      }
    }
  }
}`

// GraphqlReader runs one `gh` GraphQL request; it resolves to its parsed JSON
// body, to why GitHub did not answer it, or to a thrown failure (cancellation
// and defects included).
type GraphqlReader func(ctx context.Context, args []string) (any, *forge.ForgeFailure, error)

// listCommits lists a pull request's commits oldest first, at most limit,
// reading pages until the limit or the last commit.
func listCommits(read GraphqlReader, ref forge.ChangeRequestRef, limit int, signal context.Context) (forge.ForgeCommitList, *forge.ForgeFailure, error) {
	repository, err := CheckedRepository(ref)
	if err != nil {
		return forge.ForgeCommitList{}, nil, err
	}
	commits := []forge.ForgeCommit{}
	cursors := map[string]bool{}
	var firstHead string
	var firstTotal int
	haveFirst := false
	var cursor *string
	for {
		args := []string{"api", "graphql", "--hostname", repository.Host, "-f", "query=" + commitsQuery,
			"-f", "owner=" + repository.Owner, "-f", "name=" + repository.Name,
			"-F", "number=" + itoa(ref.Number), "-F", "first=" + itoa(minInt(commitsPage, limit-len(commits)))}
		if cursor != nil {
			args = append(args, "-f", "cursor="+*cursor)
		}
		body, failure, readErr := read(signal, args)
		if readErr != nil {
			return forge.ForgeCommitList{}, nil, readErr
		}
		if failure != nil {
			return forge.ForgeCommitList{}, failure, nil
		}
		pull, ok := decodeCommitsPage(body)
		if !ok {
			return forge.ForgeCommitList{}, &forge.ForgeFailure{Code: forge.FailureUnavailable,
				Message: "unexpected GitHub response to the commit listing"}, nil
		}
		if pull == nil {
			return forge.ForgeCommitList{}, &forge.ForgeFailure{Code: forge.FailureNotFound,
				Message: "pull request " + itoa(ref.Number) + " was not found"}, nil
		}
		if !haveFirst {
			firstHead, firstTotal, haveFirst = pull.Head, pull.Total, true
		}
		if pull.Head != firstHead || pull.Total != firstTotal {
			return forge.ForgeCommitList{}, &forge.ForgeFailure{Code: forge.FailureUnavailable,
				Message: "The pull request head changed while its commits were read"}, nil
		}
		commits = append(commits, pull.Commits...)
		if !pull.HasNextPage || len(commits) >= limit {
			return forge.ForgeCommitList{HeadSha: pull.Head, Commits: commits, Truncated: pull.Total > len(commits)}, nil, nil
		}
		if pull.EndCursor == nil || cursors[*pull.EndCursor] {
			return forge.ForgeCommitList{}, &forge.ForgeFailure{Code: forge.FailureUnavailable,
				Message: "GitHub commit pagination did not advance"}, nil
		}
		cursors[*pull.EndCursor] = true
		cursor = pull.EndCursor
	}
}

// commitsPageResult is one validated commits page.
type commitsPageResult struct {
	Head        string
	Total       int
	HasNextPage bool
	EndCursor   *string
	Commits     []forge.ForgeCommit
}

// decodeCommitsPage validates one page of commitsQuery; a nil result with ok
// reports a missing pull request or repository.
func decodeCommitsPage(body any) (*commitsPageResult, bool) {
	object, ok := asObject(body)
	if !ok {
		return nil, false
	}
	data, ok := asObject(object["data"])
	if !ok {
		return nil, false
	}
	rawRepository, exists := data["repository"]
	if !exists {
		return nil, false
	}
	if rawRepository == nil {
		return nil, true
	}
	repository, ok := asObject(rawRepository)
	if !ok {
		return nil, false
	}
	rawPull, exists := repository["pullRequest"]
	if !exists {
		return nil, false
	}
	if rawPull == nil {
		return nil, true
	}
	pull, ok := asObject(rawPull)
	if !ok {
		return nil, false
	}
	head, ok := asString(pull["headRefOid"])
	if !ok {
		return nil, false
	}
	commits, ok := asObject(pull["commits"])
	if !ok {
		return nil, false
	}
	total, ok := asNonNegativeInt(commits["totalCount"])
	if !ok {
		return nil, false
	}
	info, ok := decodePageInfo(commits["pageInfo"])
	if !ok {
		return nil, false
	}
	rawNodes, ok := asArray(commits["nodes"])
	if !ok {
		return nil, false
	}
	result := &commitsPageResult{Head: head, Total: total, HasNextPage: info.HasNextPage, EndCursor: info.EndCursor}
	for _, raw := range rawNodes {
		node, ok := asObject(raw)
		if !ok {
			return nil, false
		}
		commit, ok := asObject(node["commit"])
		if !ok {
			return nil, false
		}
		oid, ok := asString(commit["oid"])
		if !ok {
			return nil, false
		}
		title, ok := asString(commit["messageHeadline"])
		if !ok {
			return nil, false
		}
		authoredAt, ok := asString(commit["authoredDate"])
		if !ok {
			return nil, false
		}
		var author *string
		if rawAuthor, exists := commit["author"]; exists && rawAuthor != nil {
			entry, ok := asObject(rawAuthor)
			if !ok {
				return nil, false
			}
			if rawName, exists := entry["name"]; exists && rawName != nil {
				name, ok := asString(rawName)
				if !ok {
					return nil, false
				}
				author = &name
			} else if !exists {
				return nil, false
			}
			if rawUser, exists := entry["user"]; exists && rawUser != nil {
				user, ok := asObject(rawUser)
				if !ok {
					return nil, false
				}
				login, ok := asString(user["login"])
				if !ok {
					return nil, false
				}
				author = &login
			} else if !exists {
				return nil, false
			}
		} else if !exists {
			return nil, false
		}
		parents, ok := asObject(commit["parents"])
		if !ok {
			return nil, false
		}
		rawParents, ok := asArray(parents["nodes"])
		if !ok {
			return nil, false
		}
		var parent *string
		if len(rawParents) > 0 {
			entry, ok := asObject(rawParents[0])
			if !ok {
				return nil, false
			}
			oid, ok := asString(entry["oid"])
			if !ok {
				return nil, false
			}
			parent = &oid
		}
		result.Commits = append(result.Commits, forge.ForgeCommit{Sha: oid, Parent: parent, Title: title,
			Author: author, AuthoredAt: authoredAt})
	}
	return result, true
}

// minInt returns the smaller of two integers.
func minInt(left, right int) int {
	if left < right {
		return left
	}
	return right
}
