// Port of DSH packages/experimental/forge-github/src/viewed.ts.
//
// The signed-in user's viewed marks on pull request files through GraphQL,
// pinned to one head commit.

package forgegithub

import (
	"context"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// viewedPage is the number of files GitHub returns per GraphQL page, its
// connection maximum.
const viewedPage = 100

// viewedQuery reads one page of a pull request's files with the viewer's marks
// and its head.
const viewedQuery = `query($owner: String!, $name: String!, $number: Int!, $first: Int!, $cursor: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      headRefOid
      files(first: $first, after: $cursor) { totalCount pageInfo { hasNextPage endCursor } nodes { path viewerViewedState } }
    }
  }
}`

// markViewedMutation marks one file viewed.
const markViewedMutation = `mutation($id: ID!, $path: String!) {
  markFileAsViewed(input: { pullRequestId: $id, path: $path }) { clientMutationId }
}`

// unmarkViewedMutation clears one file's viewed mark.
const unmarkViewedMutation = `mutation($id: ID!, $path: String!) {
  unmarkFileAsViewed(input: { pullRequestId: $id, path: $path }) { clientMutationId }
}`

// viewedStates maps GitHub's viewerViewedState values.
var viewedStates = map[string]forge.ForgeViewedState{
	"VIEWED": forge.ViewedViewed, "UNVIEWED": forge.ViewedUnviewed, "DISMISSED": forge.ViewedDismissed,
}

// readViewed reads the viewer's marks on a pull request's files, at most limit.
func readViewed(read GraphqlReader, ref forge.ChangeRequestRef, headSha string, limit int, signal context.Context) (forge.ForgeViewedFiles, *forge.ForgeFailure, error) {
	repository, err := CheckedRepository(ref)
	if err != nil {
		return forge.ForgeViewedFiles{}, nil, err
	}
	if !IsCommit(headSha) {
		return forge.ForgeViewedFiles{}, nil, invalidHeadCommitError(headSha)
	}
	files := map[string]forge.ForgeViewedState{}
	listed := 0
	cursors := map[string]bool{}
	var cursor *string
	for {
		args := []string{"api", "graphql", "--hostname", repository.Host, "-f", "query=" + viewedQuery,
			"-f", "owner=" + repository.Owner, "-f", "name=" + repository.Name,
			"-F", "number=" + itoa(ref.Number), "-F", "first=" + itoa(minInt(viewedPage, limit-listed))}
		if cursor != nil {
			args = append(args, "-f", "cursor="+*cursor)
		}
		body, failure, readErr := read(signal, args)
		if readErr != nil {
			return forge.ForgeViewedFiles{}, nil, readErr
		}
		if failure != nil {
			return forge.ForgeViewedFiles{}, failure, nil
		}
		page, ok := decodeViewedPage(body)
		if !ok {
			return forge.ForgeViewedFiles{}, &forge.ForgeFailure{Code: forge.FailureUnavailable,
				Message: "unexpected GitHub response to the viewed file read"}, nil
		}
		if page == nil {
			return forge.ForgeViewedFiles{}, &forge.ForgeFailure{Code: forge.FailureNotFound,
				Message: "pull request " + itoa(ref.Number) + " was not found"}, nil
		}
		if !equalFold(page.HeadRefOid, headSha) {
			return forge.ForgeViewedFiles{}, &forge.ForgeFailure{Code: forge.FailureStale,
				Message: "the pull request head moved from " + headSha + " to " + page.HeadRefOid}, nil
		}
		if page.Files == nil {
			return forge.ForgeViewedFiles{}, &forge.ForgeFailure{Code: forge.FailureUnavailable,
				Message: "GitHub did not list the pull request files"}, nil
		}
		for _, node := range page.Files.Nodes {
			state, known := viewedStates[node.ViewerViewedState]
			if !known {
				state = forge.ViewedUnviewed
			}
			files[node.Path] = state
		}
		listed += len(page.Files.Nodes)
		if !page.Files.PageInfo.HasNextPage || listed >= limit {
			return forge.ForgeViewedFiles{HeadSha: page.HeadRefOid, Files: files,
				Truncated: page.Files.TotalCount > listed}, nil, nil
		}
		if page.Files.PageInfo.EndCursor == nil || cursors[*page.Files.PageInfo.EndCursor] {
			return forge.ForgeViewedFiles{}, &forge.ForgeFailure{Code: forge.FailureUnavailable,
				Message: "GitHub file pagination did not advance"}, nil
		}
		cursor = page.Files.PageInfo.EndCursor
		cursors[*cursor] = true
	}
}

// viewedPageAnswer is one validated files page.
type viewedPageAnswer struct {
	HeadRefOid string
	Files      *viewedFiles
}

type viewedFiles struct {
	TotalCount int
	PageInfo   pageInfo
	Nodes      []viewedFileNode
}

type viewedFileNode struct {
	Path              string
	ViewerViewedState string
}

// decodeViewedPage validates viewedQuery's answer; a nil result with ok reports
// a missing repository or pull request.
func decodeViewedPage(body any) (*viewedPageAnswer, bool) {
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
	answer := &viewedPageAnswer{HeadRefOid: head}
	if rawFiles, exists := pull["files"]; exists && rawFiles != nil {
		files, ok := asObject(rawFiles)
		if !ok {
			return nil, false
		}
		parsed := &viewedFiles{}
		if parsed.TotalCount, ok = asNonNegativeInt(files["totalCount"]); !ok {
			return nil, false
		}
		if parsed.PageInfo, ok = decodePageInfo(files["pageInfo"]); !ok {
			return nil, false
		}
		rawNodes, ok := asArray(files["nodes"])
		if !ok {
			return nil, false
		}
		for _, raw := range rawNodes {
			node, ok := asObject(raw)
			if !ok {
				return nil, false
			}
			entry := viewedFileNode{}
			if entry.Path, ok = asString(node["path"]); !ok {
				return nil, false
			}
			if entry.ViewerViewedState, ok = asString(node["viewerViewedState"]); !ok {
				return nil, false
			}
			parsed.Nodes = append(parsed.Nodes, entry)
		}
		answer.Files = parsed
	} else if !exists {
		return nil, false
	}
	return answer, true
}

// writeViewed sets or clears the viewer's mark on one file.
func writeViewed(read GraphqlReader, write GraphqlWriter, ref forge.ChangeRequestRef, request forge.ForgeViewedRequest, signal context.Context) (*forge.ForgeActionFailure, error) {
	if !IsCommit(request.HeadSha) {
		return nil, invalidHeadCommitError(request.HeadSha)
	}
	id, failure, err := pullRequestNode(read, ref, &request.HeadSha, signal)
	if err != nil {
		return nil, err
	}
	if failure != nil {
		return failure, nil
	}
	mutation := GraphqlMutation{Query: unmarkViewedMutation, Field: "unmarkFileAsViewed",
		Variables: newOrderedObject().Set("id", id).Set("path", request.Path)}
	if request.Viewed {
		mutation = GraphqlMutation{Query: markViewedMutation, Field: "markFileAsViewed",
			Variables: newOrderedObject().Set("id", id).Set("path", request.Path)}
	}
	return write(signal, ref.Repository.Host, mutation)
}
