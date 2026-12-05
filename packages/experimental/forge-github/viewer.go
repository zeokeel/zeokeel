// Port of DSH packages/experimental/forge-github/src/viewer.ts.
//
// Lists of the signed-in user's open pull requests through the GitHub GraphQL
// search.

package forgegithub

import (
	"context"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// ViewerFilters are the lists GitHub search reads.
var ViewerFilters = []forge.ForgeViewerFilter{
	forge.ViewerReviewRequested, forge.ViewerAuthored, forge.ViewerInvolved,
}

// viewerQualifiers are the search qualifiers of each list.
var viewerQualifiers = map[forge.ForgeViewerFilter]string{
	forge.ViewerReviewRequested: "review-requested:@me",
	forge.ViewerAuthored:        "author:@me",
	forge.ViewerInvolved:        "involves:@me -author:@me -review-requested:@me",
}

const viewerRowFields = `number title url isDraft updatedAt headRefOid reviewDecision
  repository { name owner { login } }
  author { __typename login avatarUrl }
  commits(last: 1) { nodes { commit { statusCheckRollup { state } } } }
  viewerLatestReview { state commit { oid } }
  viewerLatestReviewRequest { requestedReviewer { __typename ... on Team { combinedSlug } } }`

// viewerListQuery reads one page of one list with the signed-in user.
const viewerListQuery = `query($q: String!, $first: Int!) {
  viewer { login }
  search(type: ISSUE, query: $q, first: $first) { issueCount nodes { __typename ... on PullRequest { ` + viewerRowFields + ` } } }
}`

// viewerCountQuery reads the size of every list in one request.
const viewerCountQuery = `query($review: String!, $authored: String!, $involved: String!) {
  review: search(type: ISSUE, query: $review, first: 0) { issueCount }
  authored: search(type: ISSUE, query: $authored, first: 0) { issueCount }
  involved: search(type: ISSUE, query: $involved, first: 0) { issueCount }
}`

// SearchText builds the search text of one list.
func SearchText(filter forge.ForgeViewerFilter, repository *forge.RepositoryName) (string, bool) {
	if repository != nil && (!IsSegment(repository.Owner) || !IsSegment(repository.Name)) {
		return "", false
	}
	scope := ""
	if repository != nil {
		scope = " repo:" + repository.Owner + "/" + repository.Name
	}
	qualifier, known := viewerQualifiers[filter]
	if !known {
		return "", false
	}
	return "is:pr is:open archived:false " + qualifier + scope + " sort:updated-desc", true
}

// readViewerList reads one list through one search request.
func readViewerList(read GraphqlReader, query forge.ForgeViewerQuery, signal context.Context) (forge.ForgeViewerList, *forge.ForgeFailure, error) {
	text, ok := SearchText(query.Filter, query.Repository)
	if !ok {
		return forge.ForgeViewerList{}, &forge.ForgeFailure{Code: forge.FailureNotFound,
			Message: "the repository name cannot be searched"}, nil
	}
	body, failure, readErr := read(signal, []string{"api", "graphql", "--hostname", query.Host, "-f", "query=" + viewerListQuery,
		"-f", "q=" + text, "-F", "first=" + itoa(query.Limit)})
	if readErr != nil {
		return forge.ForgeViewerList{}, nil, readErr
	}
	if failure != nil {
		return forge.ForgeViewerList{}, failure, nil
	}
	list, ok := decodeViewerList(body)
	if !ok {
		return forge.ForgeViewerList{}, &forge.ForgeFailure{Code: forge.FailureUnavailable,
			Message: "unexpected GitHub response to the pull request search"}, nil
	}
	items := []forge.ChangeRequestSummary{}
	for _, raw := range list.Nodes {
		row, ok := decodeViewerRow(raw)
		if !ok {
			continue
		}
		item, ok := summaryOf(query.Host, row)
		if ok {
			items = append(items, item)
		}
	}
	return forge.ForgeViewerList{Viewer: list.Viewer, Items: items, Total: list.Total}, nil, nil
}

// countViewerLists counts every list on one host in one request.
func countViewerLists(read GraphqlReader, host string, signal context.Context) (map[forge.ForgeViewerFilter]int, *forge.ForgeFailure, error) {
	text := func(filter forge.ForgeViewerFilter) string {
		return "is:pr is:open archived:false " + viewerQualifiers[filter]
	}
	body, failure, readErr := read(signal, []string{"api", "graphql", "--hostname", host, "-f", "query=" + viewerCountQuery,
		"-f", "review=" + text(forge.ViewerReviewRequested), "-f", "authored=" + text(forge.ViewerAuthored),
		"-f", "involved=" + text(forge.ViewerInvolved)})
	if readErr != nil {
		return nil, nil, readErr
	}
	if failure != nil {
		return nil, failure, nil
	}
	counts, ok := decodeViewerCounts(body)
	if !ok {
		return nil, &forge.ForgeFailure{Code: forge.FailureUnavailable,
			Message: "unexpected GitHub response to the pull request count"}, nil
	}
	return counts, nil, nil
}

// viewerListAnswer is one validated viewer list page.
type viewerListAnswer struct {
	Viewer string
	Total  int
	Nodes  []any
}

// decodeViewerList validates viewerListQuery's answer.
func decodeViewerList(body any) (viewerListAnswer, bool) {
	object, ok := asObject(body)
	if !ok {
		return viewerListAnswer{}, false
	}
	data, ok := asObject(object["data"])
	if !ok {
		return viewerListAnswer{}, false
	}
	viewer, ok := asObject(data["viewer"])
	if !ok {
		return viewerListAnswer{}, false
	}
	login, ok := asString(viewer["login"])
	if !ok {
		return viewerListAnswer{}, false
	}
	search, ok := asObject(data["search"])
	if !ok {
		return viewerListAnswer{}, false
	}
	total, ok := asNonNegativeInt(search["issueCount"])
	if !ok {
		return viewerListAnswer{}, false
	}
	nodes, ok := asArray(search["nodes"])
	if !ok {
		return viewerListAnswer{}, false
	}
	return viewerListAnswer{Viewer: login, Total: total, Nodes: nodes}, true
}

// decodeViewerCounts validates viewerCountQuery's answer.
func decodeViewerCounts(body any) (map[forge.ForgeViewerFilter]int, bool) {
	object, ok := asObject(body)
	if !ok {
		return nil, false
	}
	data, ok := asObject(object["data"])
	if !ok {
		return nil, false
	}
	counts := map[forge.ForgeViewerFilter]int{}
	for filter, key := range map[forge.ForgeViewerFilter]string{
		forge.ViewerReviewRequested: "review", forge.ViewerAuthored: "authored", forge.ViewerInvolved: "involved",
	} {
		search, ok := asObject(data[key])
		if !ok {
			return nil, false
		}
		count, ok := asNonNegativeInt(search["issueCount"])
		if !ok {
			return nil, false
		}
		counts[filter] = count
	}
	return counts, true
}

// viewerRow is one validated search result.
type viewerRow struct {
	Number          int
	Title           string
	URL             string
	IsDraft         bool
	UpdatedAt       string
	HeadRefOid      string
	ReviewDecision  *string
	Owner           string
	Name            string
	Author          *actor
	RollupState     *string
	ReviewState     *string
	ReviewCommit    *string
	RequestTypename *string
	RequestTeam     *string
}

// decodeViewerRow validates one search result node.
func decodeViewerRow(value any) (viewerRow, bool) {
	object, ok := asObject(value)
	if !ok {
		return viewerRow{}, false
	}
	typename, ok := asString(object["__typename"])
	if !ok || typename != "PullRequest" {
		return viewerRow{}, false
	}
	row := viewerRow{}
	if row.Number, ok = asPositiveInt(object["number"]); !ok {
		return viewerRow{}, false
	}
	if row.Title, ok = asString(object["title"]); !ok {
		return viewerRow{}, false
	}
	if row.URL, ok = asString(object["url"]); !ok {
		return viewerRow{}, false
	}
	if row.IsDraft, ok = asBool(object["isDraft"]); !ok {
		return viewerRow{}, false
	}
	if row.UpdatedAt, ok = asString(object["updatedAt"]); !ok {
		return viewerRow{}, false
	}
	if row.HeadRefOid, ok = asString(object["headRefOid"]); !ok {
		return viewerRow{}, false
	}
	decision := nullableString(object, "reviewDecision")
	if decision.bad {
		return viewerRow{}, false
	}
	row.ReviewDecision = decision.value
	repository, ok := asObject(object["repository"])
	if !ok {
		return viewerRow{}, false
	}
	if row.Name, ok = asString(repository["name"]); !ok {
		return viewerRow{}, false
	}
	owner, ok := asObject(repository["owner"])
	if !ok {
		return viewerRow{}, false
	}
	if row.Owner, ok = asString(owner["login"]); !ok {
		return viewerRow{}, false
	}
	if raw, exists := object["author"]; exists && raw != nil {
		author, ok := decodeActor(raw)
		if !ok {
			return viewerRow{}, false
		}
		row.Author = &author
	} else if !exists {
		return viewerRow{}, false
	}
	commits, ok := asObject(object["commits"])
	if !ok {
		return viewerRow{}, false
	}
	rawNodes, ok := asArray(commits["nodes"])
	if !ok {
		return viewerRow{}, false
	}
	for _, raw := range rawNodes {
		entry, ok := asObject(raw)
		if !ok {
			return viewerRow{}, false
		}
		commit, ok := asObject(entry["commit"])
		if !ok {
			return viewerRow{}, false
		}
		if rawRollup, exists := commit["statusCheckRollup"]; exists && rawRollup != nil {
			rollupValue, ok := asObject(rawRollup)
			if !ok {
				return viewerRow{}, false
			}
			state, ok := asString(rollupValue["state"])
			if !ok {
				return viewerRow{}, false
			}
			row.RollupState = &state
		} else if !exists {
			return viewerRow{}, false
		}
	}
	if rawReview, exists := object["viewerLatestReview"]; exists && rawReview != nil {
		review, ok := asObject(rawReview)
		if !ok {
			return viewerRow{}, false
		}
		state, ok := asString(review["state"])
		if !ok {
			return viewerRow{}, false
		}
		row.ReviewState = &state
		if rawCommit, exists := review["commit"]; exists && rawCommit != nil {
			commit, ok := asObject(rawCommit)
			if !ok {
				return viewerRow{}, false
			}
			oid, ok := asString(commit["oid"])
			if !ok {
				return viewerRow{}, false
			}
			row.ReviewCommit = &oid
		} else if !exists {
			return viewerRow{}, false
		}
	} else if !exists {
		return viewerRow{}, false
	}
	if rawRequest, exists := object["viewerLatestReviewRequest"]; exists && rawRequest != nil {
		request, ok := asObject(rawRequest)
		if !ok {
			return viewerRow{}, false
		}
		if rawReviewer, exists := request["requestedReviewer"]; exists && rawReviewer != nil {
			reviewer, ok := asObject(rawReviewer)
			if !ok {
				return viewerRow{}, false
			}
			typename, ok := asString(reviewer["__typename"])
			if !ok {
				return viewerRow{}, false
			}
			row.RequestTypename = &typename
			if rawTeam, exists := reviewer["combinedSlug"]; exists {
				team, ok := asString(rawTeam)
				if !ok {
					return viewerRow{}, false
				}
				row.RequestTeam = &team
			}
		} else if !exists {
			return viewerRow{}, false
		}
	} else if !exists {
		return viewerRow{}, false
	}
	return row, true
}

// summaryOf maps one search result; the second result is false for a
// repository this provider cannot address.
func summaryOf(host string, row viewerRow) (forge.ChangeRequestSummary, bool) {
	if !IsSegment(row.Owner) || !IsSegment(row.Name) {
		return forge.ChangeRequestSummary{}, false
	}
	var viewerReview *forge.ChangeRequestViewerReview
	if row.ReviewState != nil {
		if verdict, known := verdicts[*row.ReviewState]; known {
			viewerReview = &forge.ChangeRequestViewerReview{Verdict: verdict, ReviewedSha: row.ReviewCommit}
		}
	}
	var viewerRequest *forge.ViewerRequest
	if row.RequestTypename != nil {
		request := &forge.ViewerRequest{}
		if *row.RequestTypename == "Team" {
			request.Team = row.RequestTeam
		}
		viewerRequest = request
	}
	summary := forge.ChangeRequestSummary{
		Ref: forge.ChangeRequestRef{Repository: forge.ForgeRepository{Forge: "github", Host: host,
			Owner: row.Owner, Name: row.Name}, Number: row.Number},
		URL: row.URL, Title: row.Title, Draft: row.IsDraft, HeadSha: row.HeadRefOid,
		ChecksRollup:   checksRollup(row.RollupState),
		ReviewDecision: reviewDecision(row.ReviewDecision),
		ViewerReview:   viewerReview, ViewerRequest: viewerRequest, UpdatedAt: row.UpdatedAt,
	}
	if row.Author != nil {
		summary.Author = &forge.ForgeCommentAuthor{Login: row.Author.Login, AvatarURL: row.Author.AvatarURL,
			Bot: row.Author.Typename == "Bot"}
	}
	return summary, true
}
