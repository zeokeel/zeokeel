// Port of DSH packages/experimental/forge-gitlab/src/commits.ts.
//
// The commits of a merge request through the REST commit listing, oldest first.

package forgegitlab

import (
	"context"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// commitsPage is the commits per page; GitLab's REST maximum.
const commitsPage = 100

// commitNode is one commit as the REST listing reports it.
type commitNode struct {
	id           string
	parentIDs    []string
	title        string
	authorName   *string
	authoredDate string
}

// parseCommitNode validates one commit of the REST listing.
func parseCommitNode(value any) (commitNode, bool) {
	record, ok := asObject(value)
	if !ok {
		return commitNode{}, false
	}
	id, ok := record.requiredString("id")
	if !ok {
		return commitNode{}, false
	}
	parents, ok := record.requiredArray("parent_ids")
	if !ok {
		return commitNode{}, false
	}
	parentIDs := make([]string, 0, len(parents))
	for _, entry := range parents {
		parent, ok := entry.(string)
		if !ok {
			return commitNode{}, false
		}
		parentIDs = append(parentIDs, parent)
	}
	title, ok := record.requiredString("title")
	if !ok {
		return commitNode{}, false
	}
	author, ok := record.nullableString("author_name")
	if !ok {
		return commitNode{}, false
	}
	authored, ok := record.requiredString("authored_date")
	if !ok {
		return commitNode{}, false
	}
	return commitNode{id: id, parentIDs: parentIDs, title: title, authorName: author, authoredDate: authored}, true
}

// parseCommitList validates one page of commits.
func parseCommitList(value any) ([]commitNode, bool) {
	list, ok := value.([]any)
	if !ok {
		return nil, false
	}
	commits := make([]commitNode, 0, len(list))
	for _, entry := range list {
		commit, ok := parseCommitNode(entry)
		if !ok {
			return nil, false
		}
		commits = append(commits, commit)
	}
	return commits, true
}

// ReadCommits lists a merge request's commits at its current head, at most
// limit of them. GitLab lists them newest first with the total in `X-Total`, so
// a longer list reads the pages that hold the oldest limit commits.
func ReadCommits(ctx context.Context, api *GitLabApi, ref forge.ChangeRequestRef, limit int) (forge.ForgeCommitList, *forge.ForgeFailure, error) {
	unexpected := "unexpected GitLab response to the commit listing"
	host := ref.Repository.Host
	path, err := MergeRequestPath(ref)
	if err != nil {
		return forge.ForgeCommitList{}, nil, err
	}
	path += "/commits?per_page=" + jsInt(commitsPage)
	first := api.RestPage(ctx, host, path+"&page=1")
	if first.Err != nil {
		return forge.ForgeCommitList{}, nil, first.Err
	}
	if !first.OK {
		return forge.ForgeCommitList{}, first.Failure, nil
	}
	newestPage, ok := parseCommitList(first.Body)
	if !ok {
		return forge.ForgeCommitList{}, unavailable(unexpected), nil
	}
	if len(newestPage) == 0 {
		return forge.ForgeCommitList{}, unavailable("merge request " + jsInt(ref.Number) + " lists no commits"), nil
	}
	newest := newestPage[0]
	total := len(newestPage)
	if first.Total != nil {
		total = *first.Total
	}
	// Entries are numbered newest first from 0; the oldest limit start at
	// total-limit.
	skip := max(0, total-limit)
	pages := map[int][]commitNode{1: newestPage}
	for page := skip/commitsPage + 1; (page-1)*commitsPage < total; page++ {
		if _, present := pages[page]; present {
			continue
		}
		next := api.RestPage(ctx, host, path+"&page="+jsInt(page))
		if next.Err != nil {
			return forge.ForgeCommitList{}, nil, next.Err
		}
		if !next.OK {
			return forge.ForgeCommitList{}, next.Failure, nil
		}
		listed, ok := parseCommitList(next.Body)
		if !ok {
			return forge.ForgeCommitList{}, unavailable(unexpected), nil
		}
		pages[page] = listed
	}
	order := make([]int, 0, len(pages))
	for page := range pages {
		order = append(order, page)
	}
	sortInts(order)
	commits := make([]forge.ForgeCommit, 0, total)
	for _, page := range order {
		for index, entry := range pages[page] {
			position := (page-1)*commitsPage + index
			if position < skip {
				continue
			}
			var parent *string
			if len(entry.parentIDs) > 0 {
				first := entry.parentIDs[0]
				parent = &first
			}
			commits = append(commits, forge.ForgeCommit{
				Sha: entry.id, Parent: parent, Title: entry.title, Author: entry.authorName, AuthoredAt: entry.authoredDate,
			})
		}
	}
	// GitLab lists newest first; the contract lists oldest first.
	for left, right := 0, len(commits)-1; left < right; left, right = left+1, right-1 {
		commits[left], commits[right] = commits[right], commits[left]
	}
	return forge.ForgeCommitList{HeadSha: newest.id, Commits: commits, Truncated: total > limit}, nil, nil
}

// sortInts orders a page list ascending.
func sortInts(values []int) {
	for index := 1; index < len(values); index++ {
		for cursor := index; cursor > 0 && values[cursor-1] > values[cursor]; cursor-- {
			values[cursor-1], values[cursor] = values[cursor], values[cursor-1]
		}
	}
}
