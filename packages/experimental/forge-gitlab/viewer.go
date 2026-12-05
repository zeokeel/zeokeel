// Port of DSH packages/experimental/forge-gitlab/src/viewer.ts.
//
// Lists and counts of the signed-in user's open merge requests through GraphQL.

package forgegitlab

import (
	"context"
	"regexp"
	"sort"
	"strings"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// ViewerFilters are the lists the provider reads on every host it serves.
var ViewerFilters = []forge.ForgeViewerFilter{forge.ViewerReviewRequested, forge.ViewerAuthored, forge.ViewerInvolved}

// ViewerPage is the most merge requests one list read returns, GitLab's
// connection page maximum.
const ViewerPage = 100

// reviewerCount is the reviewers one list row reads.
const reviewerCount = 20

// awaitedStatesExpression is the review states of a reviewer whose review is
// still awaited, as a GraphQL list.
var awaitedStatesExpression = "[" + joinStrings(AwaitedReviewStates, ", ") + "]"

// givenStatesExpression is the review states of a reviewer who gave a review, as
// a GraphQL list.
var givenStatesExpression = "[" + joinStrings(GivenReviewStates, ", ") + "]"

// openSelection selects the open merge requests of a connection.
const openSelection = "state: opened"

// pageSelection is the arguments of one list page: most recently updated first,
// `$first` merge requests, in `$project` or in every project.
const pageSelection = openSelection + ", sort: UPDATED_DESC, first: $first, projectPath: $project"

// viewerRows selects one page of merge request rows with their count.
const viewerRows = "{ count nodes { ...ViewerRow } }"

// viewerRowFragment reads the merge request fields one list row takes; the
// reviewers decide the review outcome and name the signed-in user's own review
// state.
var viewerRowFragment = `fragment ViewerRow on MergeRequest {
  iid title webUrl draft updatedAt diffHeadSha approved
  author { username avatarUrl bot }
  project { fullPath }
  headPipeline { status }
  reviewers(first: ` + jsInt(reviewerCount) + `) { nodes { username mergeRequestInteraction { reviewState } } }
}`

// awaitedConnection selects the merge requests that await the user's review.
func awaitedConnection(selected string) string {
	return "reviewRequestedMergeRequests(" + selected + ", reviewStates: " + awaitedStatesExpression + ")"
}

// authoredConnection selects the merge requests the user wrote.
func authoredConnection(selected string) string { return "authoredMergeRequests(" + selected + ")" }

// reviewedConnection selects the merge requests the user reviewed and did not
// write. The states of a given review are listed, since `reviewStates` reads the
// user's own state; GitLab 19.5.1 applies `not: { reviewStates }` to every
// reviewer, which would leave out a merge request another reviewer has yet to
// review.
func reviewedConnection(selected string) string {
	return "reviewRequestedMergeRequests(" + selected + ", reviewStates: " + givenStatesExpression +
		", not: { authorUsername: $me })"
}

// assignedConnection selects the merge requests assigned to the user who
// neither wrote nor reviews them.
func assignedConnection(selected string) string {
	return "assignedMergeRequests(" + selected + ", not: { authorUsername: $me, reviewerUsername: $me })"
}

// ViewerReviewRequestedQuery is one page of the `review-requested` list read
// from one connection; variables: the integer `first` and the nullable string
// `project`.
var ViewerReviewRequestedQuery = `query($first: Int!, $project: String) {
  currentUser { username list: ` + awaitedConnection(pageSelection) + ` ` + viewerRows + ` }
}
` + viewerRowFragment

// ViewerAuthoredQuery is one page of the `authored` list.
var ViewerAuthoredQuery = `query($first: Int!, $project: String) {
  currentUser { username list: ` + authoredConnection(pageSelection) + ` ` + viewerRows + ` }
}
` + viewerRowFragment

// ViewerInvolvedQuery is one page of each connection of the `involved` list;
// variables: `first`, `project`, and `me`, the signed-in user's username.
var ViewerInvolvedQuery = `query($first: Int!, $project: String, $me: String!) {
  currentUser {
    username
    reviewed: ` + reviewedConnection(pageSelection) + ` ` + viewerRows + `
    assigned: ` + assignedConnection(pageSelection) + ` ` + viewerRows + `
  }
}
` + viewerRowFragment

// ViewerCountQuery counts every connection in every project; variable `me` is
// the signed-in user's username.
var ViewerCountQuery = `query($me: String!) {
  currentUser {
    username
    awaited: ` + awaitedConnection(openSelection) + ` { count }
    authored: ` + authoredConnection(openSelection) + ` { count }
    reviewed: ` + reviewedConnection(openSelection) + ` { count }
    assigned: ` + assignedConnection(openSelection) + ` { count }
  }
}`

// ViewerNameQuery reads the signed-in user's username.
var ViewerNameQuery = "query { currentUser { username } }"

// viewerRow is one merge request as the list queries return it.
type viewerRow struct {
	iid          string
	title        string
	webURL       string
	draft        bool
	updatedAt    string
	diffHeadSha  *string
	approved     bool
	author       *personNode
	projectPath  string
	headPipeline *string
	reviewers    []reviewerNode
}

// parseViewerRow validates one list row.
func parseViewerRow(value any) (viewerRow, bool) {
	record, ok := asObject(value)
	if !ok {
		return viewerRow{}, false
	}
	iid, ok := record.requiredString("iid")
	if !ok {
		return viewerRow{}, false
	}
	title, ok := record.requiredString("title")
	if !ok {
		return viewerRow{}, false
	}
	webURL, ok := record.requiredString("webUrl")
	if !ok {
		return viewerRow{}, false
	}
	draft, ok := record.requiredBoolean("draft")
	if !ok {
		return viewerRow{}, false
	}
	updatedAt, ok := record.requiredString("updatedAt")
	if !ok {
		return viewerRow{}, false
	}
	diffHeadSha, ok := record.nullableString("diffHeadSha")
	if !ok {
		return viewerRow{}, false
	}
	approved, ok := record.requiredBoolean("approved")
	if !ok {
		return viewerRow{}, false
	}
	authorValue, present := record["author"]
	if !present {
		return viewerRow{}, false
	}
	var author *personNode
	if authorValue != nil {
		person, ok := parsePerson(authorValue)
		if !ok {
			return viewerRow{}, false
		}
		author = &person
	}
	project, ok := record.requiredObject("project")
	if !ok {
		return viewerRow{}, false
	}
	projectPath, ok := project.requiredString("fullPath")
	if !ok {
		return viewerRow{}, false
	}
	pipelineValue, present := record["headPipeline"]
	if !present {
		return viewerRow{}, false
	}
	var pipeline *string
	if pipelineValue != nil {
		pipelineRecord, ok := asObject(pipelineValue)
		if !ok {
			return viewerRow{}, false
		}
		status, ok := pipelineRecord.requiredString("status")
		if !ok {
			return viewerRow{}, false
		}
		pipeline = &status
	}
	reviewers, ok := parseViewerReviewers(record["reviewers"])
	if !ok {
		return viewerRow{}, false
	}
	return viewerRow{
		iid: iid, title: title, webURL: webURL, draft: draft, updatedAt: updatedAt, diffHeadSha: diffHeadSha,
		approved: approved, author: author, projectPath: projectPath, headPipeline: pipeline, reviewers: reviewers,
	}, true
}

// parseViewerReviewers validates the reviewers of one row, which carry no bot
// mark or avatar.
func parseViewerReviewers(value any) ([]reviewerNode, bool) {
	record, ok := asObject(value)
	if !ok {
		return nil, false
	}
	nodes, ok := record.requiredArray("nodes")
	if !ok {
		return nil, false
	}
	reviewers := make([]reviewerNode, 0, len(nodes))
	for _, entry := range nodes {
		node, ok := asObject(entry)
		if !ok {
			return nil, false
		}
		username, ok := node.requiredString("username")
		if !ok {
			return nil, false
		}
		interaction, present := node["mergeRequestInteraction"]
		if !present {
			return nil, false
		}
		var state *string
		if interaction != nil {
			interactionRecord, ok := asObject(interaction)
			if !ok {
				return nil, false
			}
			state, ok = interactionRecord.nullableString("reviewState")
			if !ok {
				return nil, false
			}
		}
		reviewers = append(reviewers, reviewerNode{personNode: personNode{Username: username}, ReviewState: state})
	}
	return reviewers, true
}

// parseViewerPage validates one page of rows with its count.
func parseViewerPage(value any) ([]viewerRow, int, bool) {
	record, ok := asObject(value)
	if !ok {
		return nil, 0, false
	}
	count, ok := record.requiredInteger("count")
	if !ok || count < 0 {
		return nil, 0, false
	}
	nodes, ok := record.requiredArray("nodes")
	if !ok {
		return nil, 0, false
	}
	rows := make([]viewerRow, 0, len(nodes))
	for _, entry := range nodes {
		row, ok := parseViewerRow(entry)
		if !ok {
			return nil, 0, false
		}
		rows = append(rows, row)
	}
	return rows, count, true
}

// viewerSize is one connection's count.
type viewerSize struct {
	count int
}

// parseViewerSize validates `{ count }`.
func parseViewerSize(value any) (viewerSize, bool) {
	record, ok := asObject(value)
	if !ok {
		return viewerSize{}, false
	}
	count, ok := record.requiredInteger("count")
	if !ok || count < 0 {
		return viewerSize{}, false
	}
	return viewerSize{count: count}, true
}

// bodyCurrentUser is the `currentUser` of an answer, or nil.
func bodyCurrentUser(body any) (object, bool, bool) {
	record, ok := asObject(body)
	if !ok {
		return nil, false, false
	}
	value, present := record["currentUser"]
	if !present {
		return nil, false, false
	}
	if value == nil {
		return nil, true, true
	}
	user, ok := asObject(value)
	if !ok {
		return nil, false, false
	}
	return user, false, true
}

// unauthenticated is the failure of an answer that names no signed-in user.
func unauthenticated(host string) *forge.ForgeFailure {
	return &forge.ForgeFailure{Code: forge.FailureUnauthenticated, Message: "GitLab named no signed-in user on " + host}
}

// ViewerScope is the host, project, and limit of one list read.
type ViewerScope struct {
	// Host is the GitLab host.
	Host string
	// Repository limits the read to one repository, nil for every one.
	Repository *forge.RepositoryName
	// Limit bounds the returned change requests.
	Limit int
}

// ReadViewerList reads the `review-requested` or the `authored` list through one
// request: the open merge requests on which the user's review state is
// unreviewed or started, or the ones the user wrote, most recently updated
// first. Merge requests this provider cannot address and ones without a head
// commit are left out of `items` and still counted in `total`.
func ReadViewerList(ctx context.Context, api *GitLabApi, filter forge.ForgeViewerFilter, scope ViewerScope) (forge.ForgeViewerList, *forge.ForgeFailure, error) {
	project, ok := projectPathOf(scope.Repository)
	if !ok {
		return forge.ForgeViewerList{}, unsearchable(), nil
	}
	query := ViewerAuthoredQuery
	if filter == forge.ViewerReviewRequested {
		query = ViewerReviewRequestedQuery
	}
	variables := map[string]any{"first": scope.Limit, "project": nil}
	if project != nil {
		variables["project"] = *project
	}
	read := api.Graphql(ctx, scope.Host, query, variables)
	if read.Err != nil {
		return forge.ForgeViewerList{}, nil, read.Err
	}
	if !read.OK {
		return forge.ForgeViewerList{}, read.Failure, nil
	}
	user, isNull, ok := bodyCurrentUser(read.Body)
	if !ok {
		return forge.ForgeViewerList{}, unavailable("unexpected GitLab response to the merge request list"), nil
	}
	if isNull {
		return forge.ForgeViewerList{}, unauthenticated(scope.Host), nil
	}
	username, ok := user.requiredString("username")
	if !ok {
		return forge.ForgeViewerList{}, unavailable("unexpected GitLab response to the merge request list"), nil
	}
	rows, total, ok := parseViewerPage(user["list"])
	if !ok {
		return forge.ForgeViewerList{}, unavailable("unexpected GitLab response to the merge request list"), nil
	}
	awaited := filter == forge.ViewerReviewRequested
	items := []forge.ChangeRequestSummary{}
	for _, row := range rows {
		if summary, ok := summaryOf(scope.Host, row, username, awaited); ok {
			items = append(items, summary)
		}
	}
	return forge.ForgeViewerList{Viewer: username, Items: items, Total: total}, nil, nil
}

// ReadInvolvedList reads the `involved` list through one request of two
// connections, since GitLab has no single one for it: the open merge requests
// the user reviewed and did not write, and the ones assigned to the user who
// neither wrote nor reviews them. Both are merged most recently updated first
// and cut to the limit; `total` is the sum of their sizes.
func ReadInvolvedList(ctx context.Context, api *GitLabApi, scope ViewerScope, me string) (forge.ForgeViewerList, *forge.ForgeFailure, error) {
	project, ok := projectPathOf(scope.Repository)
	if !ok {
		return forge.ForgeViewerList{}, unsearchable(), nil
	}
	variables := map[string]any{"first": scope.Limit, "project": nil, "me": me}
	if project != nil {
		variables["project"] = *project
	}
	read := api.Graphql(ctx, scope.Host, ViewerInvolvedQuery, variables)
	if read.Err != nil {
		return forge.ForgeViewerList{}, nil, read.Err
	}
	if !read.OK {
		return forge.ForgeViewerList{}, read.Failure, nil
	}
	user, isNull, ok := bodyCurrentUser(read.Body)
	if !ok {
		return forge.ForgeViewerList{}, unavailable("unexpected GitLab response to the merge request list"), nil
	}
	if isNull {
		return forge.ForgeViewerList{}, unauthenticated(scope.Host), nil
	}
	username, ok := user.requiredString("username")
	if !ok {
		return forge.ForgeViewerList{}, unavailable("unexpected GitLab response to the merge request list"), nil
	}
	reviewedRows, reviewedCount, ok := parseViewerPage(user["reviewed"])
	if !ok {
		return forge.ForgeViewerList{}, unavailable("unexpected GitLab response to the merge request list"), nil
	}
	assignedRows, assignedCount, ok := parseViewerPage(user["assigned"])
	if !ok {
		return forge.ForgeViewerList{}, unavailable("unexpected GitLab response to the merge request list"), nil
	}
	items := []forge.ChangeRequestSummary{}
	for _, row := range append(append([]viewerRow{}, reviewedRows...), assignedRows...) {
		if summary, ok := summaryOf(scope.Host, row, username, false); ok {
			items = append(items, summary)
		}
	}
	sort.SliceStable(items, func(left, right int) bool {
		leftAt, _ := jsDateParse(items[left].UpdatedAt)
		rightAt, _ := jsDateParse(items[right].UpdatedAt)
		return leftAt > rightAt
	})
	if len(items) > scope.Limit {
		items = items[:scope.Limit]
	}
	return forge.ForgeViewerList{Viewer: username, Items: items, Total: reviewedCount + assignedCount}, nil, nil
}

// CountViewerLists counts every list on one host, in every project, through one
// request: `involved` is the sum of its two connections.
func CountViewerLists(ctx context.Context, api *GitLabApi, host, me string) (ViewerCounts, *forge.ForgeFailure, error) {
	read := api.Graphql(ctx, host, ViewerCountQuery, map[string]any{"me": me})
	if read.Err != nil {
		return ViewerCounts{}, nil, read.Err
	}
	if !read.OK {
		return ViewerCounts{}, read.Failure, nil
	}
	user, isNull, ok := bodyCurrentUser(read.Body)
	if !ok {
		return ViewerCounts{}, unavailable("unexpected GitLab response to the merge request count"), nil
	}
	if isNull {
		return ViewerCounts{}, unauthenticated(host), nil
	}
	username, ok := user.requiredString("username")
	if !ok {
		return ViewerCounts{}, unavailable("unexpected GitLab response to the merge request count"), nil
	}
	counts := map[forge.ForgeViewerFilter]int{}
	for _, field := range []struct {
		key    string
		filter forge.ForgeViewerFilter
	}{
		{"awaited", forge.ViewerReviewRequested}, {"authored", forge.ViewerAuthored},
	} {
		size, ok := parseViewerSize(user[field.key])
		if !ok {
			return ViewerCounts{}, unavailable("unexpected GitLab response to the merge request count"), nil
		}
		counts[field.filter] = size.count
	}
	involved := 0
	for _, key := range []string{"reviewed", "assigned"} {
		size, ok := parseViewerSize(user[key])
		if !ok {
			return ViewerCounts{}, unavailable("unexpected GitLab response to the merge request count"), nil
		}
		involved += size.count
	}
	counts[forge.ViewerInvolved] = involved
	return ViewerCounts{Viewer: username, Counts: counts}, nil, nil
}

// ReadViewerName reads the username of the signed-in user.
func ReadViewerName(ctx context.Context, api *GitLabApi, host string) (string, *forge.ForgeFailure, error) {
	read := api.Graphql(ctx, host, ViewerNameQuery, map[string]any{})
	if read.Err != nil {
		return "", nil, read.Err
	}
	if !read.OK {
		return "", read.Failure, nil
	}
	user, isNull, ok := bodyCurrentUser(read.Body)
	if !ok {
		return "", unavailable("unexpected GitLab response to the user read"), nil
	}
	if isNull {
		return "", unauthenticated(host), nil
	}
	username, ok := user.requiredString("username")
	if !ok {
		return "", unavailable("unexpected GitLab response to the user read"), nil
	}
	return username, nil, nil
}

// ViewerCounts is the size of every list with the user GitLab counted them for.
type ViewerCounts struct {
	// Viewer is the username of the signed-in user GitLab answered as.
	Viewer string
	// Counts is the number of open merge requests in each list.
	Counts map[forge.ForgeViewerFilter]int
}

// unsearchable is the failure of a project path GitLab cannot hold.
func unsearchable() *forge.ForgeFailure {
	return &forge.ForgeFailure{Code: forge.FailureNotFound, Message: "the project path cannot be searched"}
}

// projectPathOf is the `projectPath` argument of a list read: the project's full
// path, nil for every project, or false for a path with a segment GitLab does
// not permit.
func projectPathOf(repository *forge.RepositoryName) (*string, bool) {
	if repository == nil {
		return nil, true
	}
	valid := true
	for _, part := range strings.Split(repository.Owner, "/") {
		if !IsSegment(part) {
			valid = false
			break
		}
	}
	if !valid || !IsSegment(repository.Name) {
		return nil, false
	}
	path := repository.Owner + "/" + repository.Name
	return &path, true
}

// issueNumberPattern is a merge request number as GitLab spells it, short enough
// to be a safe integer.
var issueNumberPattern = regexp.MustCompile(`^[1-9][0-9]{0,14}$`)

// summaryOf maps one merge request of a list. GitLab has no team review requests
// and records no commit with a review, so a request never names a team and a
// review never names a commit; the row reads no merge status, so an approval
// GitLab demands reads as no review decision.
func summaryOf(host string, row viewerRow, viewer string, awaited bool) (forge.ChangeRequestSummary, bool) {
	location, ok := Location(host, strings.Split(row.projectPath, "/"))
	if !ok || !issueNumberPattern.MatchString(row.iid) || row.diffHeadSha == nil {
		return forge.ChangeRequestSummary{}, false
	}
	number, err := parsePositiveInt(row.iid)
	if err != nil {
		return forge.ChangeRequestSummary{}, false
	}
	var author *forge.ForgeCommentAuthor
	if row.author != nil {
		author = &forge.ForgeCommentAuthor{Login: row.author.Username, AvatarURL: AvatarURLOf(host, row.author.AvatarURL), Bot: row.author.Bot}
	}
	var review *reviewerNode
	for index := range row.reviewers {
		if jsLower(row.reviewers[index].Username) == jsLower(viewer) {
			review = &row.reviewers[index]
			break
		}
	}
	reviewed := ReviewedMergeRequest{Approved: row.approved}
	for _, entry := range row.reviewers {
		reviewed.Reviewers = append(reviewed.Reviewers, ReviewerInteraction{ReviewState: entry.ReviewState})
	}
	summarized := forge.ChangeRequestSummary{
		Ref:            forge.ChangeRequestRef{Repository: RepositoryOf(location), Number: number},
		URL:            row.webURL,
		Title:          row.title,
		Draft:          row.draft,
		Author:         author,
		HeadSha:        *row.diffHeadSha,
		ChecksRollup:   Rollup(row.headPipeline),
		ReviewDecision: reviewDecision(reviewed, nil),
		UpdatedAt:      row.updatedAt,
	}
	if review != nil {
		requested, verdict := ReviewStateOf(review.ReviewState)
		if verdict != nil {
			summarized.ViewerReview = &forge.ChangeRequestViewerReview{Verdict: *verdict, ReviewedSha: nil}
		}
		if awaited || requested {
			summarized.ViewerRequest = &forge.ViewerRequest{Team: nil}
		}
	} else if awaited {
		summarized.ViewerRequest = &forge.ViewerRequest{Team: nil}
	}
	return summarized, true
}
