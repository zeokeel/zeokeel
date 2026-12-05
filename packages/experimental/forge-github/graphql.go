// Port of DSH packages/experimental/forge-github/src/graphql.ts.
//
// GitHub GraphQL documents and their mapping into provider-neutral results.

package forgegithub

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// pageSize is the most nodes GitHub returns in one connection page.
const pageSize = 100

// overviewPage is the most review requests, reviews per kind, and closing
// issues one snapshot reads.
const overviewPage = 25

const threadFields = "pageInfo { hasNextPage endCursor } nodes { isResolved }"

const reviewFields = "totalCount nodes { state commit { oid } author { __typename login avatarUrl } }"

const checkFields = `pageInfo { hasNextPage endCursor }
  nodes {
    __typename
    ... on CheckRun {
      id databaseId name status conclusion detailsUrl startedAt completedAt
      checkSuite { app { id } workflowRun { databaseId event workflow { id name } } }
    }
    ... on StatusContext { context state targetUrl createdAt }
  }`

const repositoryFields = "squashMergeAllowed mergeCommitAllowed rebaseMergeAllowed viewerPermission viewerDefaultMergeMethod"

// briefFields are the fields of one pull request's brief.
const briefFields = "url title state isDraft mergeable reviewDecision commits(last: 1) { nodes { commit { statusCheckRollup { state } } } }"

// checksQuery continues reading the same commit's rollup even if the pull
// request head moves.
const checksQuery = `query($id: ID!, $cursor: String!) {
  node(id: $id) { ... on StatusCheckRollup { contexts(first: ` + "100" + `, after: $cursor) { ` + checkFields + ` } } }
}`

// threadsQuery continues counting a pull request's review threads.
const threadsQuery = `query($id: ID!, $cursor: String!, $first: Int!) {
  node(id: $id) { ... on PullRequest { reviewThreads(first: $first, after: $cursor) { ` + threadFields + ` } } }
}`

// headQuery is the head-branch lookup; variables `owner`, `name`, and `branch`
// are passed as strings.
const headQuery = `query($owner: String!, $name: String!, $branch: String!) {
  repository(owner: $owner, name: $name) {
    defaultBranchRef { name }
    pullRequests(headRefName: $branch, states: OPEN, first: 20, orderBy: { field: CREATED_AT, direction: DESC }) { nodes { number isCrossRepository } }
  }
}`

// pullRequestCommitsQuery reads the head and base commits of one pull request.
const pullRequestCommitsQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) { pullRequest(number: $number) { headRefOid baseRefOid } }
}`

// pullRequestFields selects the snapshot fields of one pull request.
func pullRequestFields(threads int) string {
	return `id number url title state isDraft updatedAt closedAt
  author { login }
  headRefName headRefOid baseRefName baseRefOid additions deletions mergeable mergeStateStatus reviewDecision viewerCanUpdateBranch
  canBeRebased
  viewerCanEnableAutoMerge viewerCanDisableAutoMerge isMergeQueueEnabled autoMergeRequest { mergeMethod enabledBy { login } }
  reviewThreads(first: ` + strconv.Itoa(threads) + `) { ` + threadFields + ` }
  reviewRequests(first: ` + strconv.Itoa(overviewPage) + `) { totalCount nodes { asCodeOwner requestedReviewer {
    __typename ... on User { login avatarUrl } ... on Bot { login avatarUrl } ... on Team { combinedSlug avatarUrl }
  } } }
  latestReviews(first: ` + strconv.Itoa(overviewPage) + `) { ` + reviewFields + ` }
  latestOpinionatedReviews(first: ` + strconv.Itoa(overviewPage) + `) { ` + reviewFields + ` }
  closingIssuesReferences(first: ` + strconv.Itoa(overviewPage) + `) { totalCount nodes { number title state url repository { name owner { login } } } }
  commits(last: 1) { nodes { commit { statusCheckRollup { id state contexts(first: ` + strconv.Itoa(pageSize) + `) {
    ` + checkFields + `
  } } } } }`
}

// statusQueryDocument builds one aliased document reading the same fields of
// every change request in refs.
func statusQueryDocument(refs []forge.ChangeRequestRef, repositorySelection string, pullRequestSelection string) (string, []statusTargetRef, error) {
	type repositoryEntry struct {
		repository forge.ForgeRepository
		numbers    []int
		refs       []forge.ChangeRequestRef
		seen       map[int]bool
	}
	repositories := []*repositoryEntry{}
	byID := map[string]*repositoryEntry{}
	for _, ref := range refs {
		repository, err := CheckedRepository(ref)
		if err != nil {
			return "", nil, err
		}
		id := strings.ToLower(repository.Owner + "/" + repository.Name)
		entry := byID[id]
		if entry == nil {
			entry = &repositoryEntry{repository: repository, seen: map[int]bool{}}
			byID[id] = entry
			repositories = append(repositories, entry)
		}
		if !entry.seen[ref.Number] {
			entry.seen[ref.Number] = true
			entry.numbers = append(entry.numbers, ref.Number)
			entry.refs = append(entry.refs, ref)
		}
	}
	targets := []statusTargetRef{}
	fields := []string{}
	for r, entry := range repositories {
		pulls := []string{}
		for p, number := range entry.numbers {
			pulls = append(pulls, "p"+strconv.Itoa(p)+": pullRequest(number: "+strconv.Itoa(number)+") { ...ChangeRequestFields }")
			targets = append(targets, statusTargetRef{Alias: "r" + strconv.Itoa(r) + ".p" + strconv.Itoa(p), Ref: entry.refs[p]})
		}
		fields = append(fields, "r"+strconv.Itoa(r)+": repository(owner: "+jsonQuote(entry.repository.Owner)+
			", name: "+jsonQuote(entry.repository.Name)+") { "+repositorySelection+" "+strings.Join(pulls, " ")+" }")
	}
	document := "query { " + strings.Join(fields, " ") + " }\nfragment ChangeRequestFields on PullRequest { " + pullRequestSelection + " }"
	return document, targets, nil
}

// statusTargetRef is one alias of a status query and the change request behind
// it.
type statusTargetRef struct {
	Alias string
	Ref   forge.ChangeRequestRef
}

// StatusQuery is one batched status query and the change request behind each
// alias.
type StatusQuery struct {
	// Document is the GraphQL document with one aliased field per change
	// request.
	Document string
	// Targets are change requests in alias order.
	Targets []statusTargetRef
}

// SnapshotQuery is one batched snapshot query.
type SnapshotQuery struct {
	StatusQuery
	// MaxReviewThreads is the most review threads counted per change request.
	MaxReviewThreads int
}

// SnapshotQueryOf builds one query that reads the snapshot of every change
// request in refs.
func SnapshotQueryOf(refs []forge.ChangeRequestRef, maxReviewThreads int) (SnapshotQuery, error) {
	threads := maxReviewThreads
	if threads > pageSize {
		threads = pageSize
	}
	document, targets, err := statusQueryDocument(refs, repositoryFields, pullRequestFields(threads))
	if err != nil {
		return SnapshotQuery{}, err
	}
	return SnapshotQuery{StatusQuery: StatusQuery{Document: document, Targets: targets}, MaxReviewThreads: maxReviewThreads}, nil
}

// BriefQuery builds one query that reads the brief of every change request in
// refs.
func BriefQuery(refs []forge.ChangeRequestRef) (StatusQuery, error) {
	document, targets, err := statusQueryDocument(refs, "", briefFields)
	if err != nil {
		return StatusQuery{}, err
	}
	return StatusQuery{Document: document, Targets: targets}, nil
}

// pageInfo is one connection page's position.
type pageInfo struct {
	HasNextPage bool
	EndCursor   *string
}

// pageContent is one validated connection page.
type pageContent[T any] struct {
	Nodes    []T
	PageInfo pageInfo
}

// PageResult is one validated connection page or a failure that prevents
// publishing a partial count.
type PageResult[T any] = forge.Result[pageContent[T]]

// SnapshotPages are the continuation reads that complete one snapshot
// response.
type SnapshotPages struct {
	// Threads reads the next page of a pull request's review threads.
	Threads func(id string, cursor string, first int) PageResult[threadNodeBrief]
	// Checks reads the next check page of a rollup; nil keeps the first page
	// with its truncation flag.
	Checks func(id string, cursor string) PageResult[any]
}

// threadNodeBrief is one thread's resolution on the counting page.
type threadNodeBrief struct {
	IsResolved bool
}

// StatusTarget is what a status response holds for one alias target.
type StatusTarget struct {
	Ref        forge.ChangeRequestRef
	Key        forge.ChangeRequestKey
	Node       any
	Repository any
	Failure    forge.ForgeFailure
}

// graphqlResponse is the parsed envelope every status read accepts.
type graphqlResponse struct {
	Data    map[string]map[string]any
	HasData bool
	Errors  []graphqlError
}

type graphqlError struct {
	Type    *string
	Path    []any
	HasPath bool
	Message string
}

// decodeGraphqlResponse validates `{ data, errors }` as zod's responseSchema
// does.
func decodeGraphqlResponse(body any) (graphqlResponse, bool) {
	object, ok := asObject(body)
	if !ok {
		return graphqlResponse{}, false
	}
	var response graphqlResponse
	if raw, exists := object["data"]; exists && raw != nil {
		data, ok := asObject(raw)
		if !ok {
			return graphqlResponse{}, false
		}
		response.Data = map[string]map[string]any{}
		for key, value := range data {
			if value == nil {
				response.Data[key] = nil
				continue
			}
			entry, ok := asObject(value)
			if !ok {
				return graphqlResponse{}, false
			}
			response.Data[key] = entry
		}
		response.HasData = true
	} else if exists && raw != nil {
		return graphqlResponse{}, false
	}
	if raw, exists := object["errors"]; exists {
		if raw == nil {
			return graphqlResponse{}, false
		}
		errors, ok := asArray(raw)
		if !ok {
			return graphqlResponse{}, false
		}
		for _, item := range errors {
			entry, ok := asObject(item)
			if !ok {
				return graphqlResponse{}, false
			}
			message, ok := asString(entry["message"])
			if !ok {
				return graphqlResponse{}, false
			}
			parsed := graphqlError{Message: message}
			if rawType, exists := entry["type"]; exists && rawType != nil {
				value, ok := asString(rawType)
				if !ok {
					return graphqlResponse{}, false
				}
				parsed.Type = &value
			}
			if rawPath, exists := entry["path"]; exists && rawPath != nil {
				path, ok := asArray(rawPath)
				if !ok {
					return graphqlResponse{}, false
				}
				for _, part := range path {
					if _, ok := asString(part); ok {
						parsed.Path = append(parsed.Path, part)
						continue
					}
					if _, ok := asNumber(part); ok {
						parsed.Path = append(parsed.Path, part)
						continue
					}
					return graphqlResponse{}, false
				}
				parsed.HasPath = true
			}
			response.Errors = append(response.Errors, parsed)
		}
	}
	if !response.HasData && response.Errors == nil {
		if _, hasErrors := object["errors"]; !hasErrors {
			return graphqlResponse{}, false
		}
	}
	return response, true
}

// HasGraphqlFields distinguishes GraphQL response fields from HTTP error
// bodies.
func HasGraphqlFields(body any) bool {
	object, ok := asObject(body)
	if !ok {
		return false
	}
	_, hasData := object["data"]
	_, hasErrors := object["errors"]
	return hasData || hasErrors
}

// statusTargets resolves every alias target of a status response, including
// GitHub's partial-error form.
func statusTargets(body any, query StatusQuery) []StatusTarget {
	parsed, valid := decodeGraphqlResponse(body)
	repositories := map[string]bool{}
	for _, target := range query.Targets {
		repositories[strings.SplitN(target.Alias, ".", 2)[0]] = true
	}
	targets := make([]StatusTarget, 0, len(query.Targets))
	for _, aliasRef := range query.Targets {
		target := StatusTarget{Ref: aliasRef.Ref, Key: forge.ChangeRequestKeyOf(aliasRef.Ref),
			Failure: forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitHub response"}}
		if !valid {
			targets = append(targets, target)
			continue
		}
		parts := strings.SplitN(aliasRef.Alias, ".", 2)
		repositoryAlias, pullAlias := parts[0], ""
		if len(parts) > 1 {
			pullAlias = parts[1]
		}
		var matched *graphqlError
		for index := range parsed.Errors {
			entry := &parsed.Errors[index]
			if !entry.HasPath || len(entry.Path) == 0 {
				continue
			}
			first, _ := asString(entry.Path[0])
			if first != repositoryAlias {
				continue
			}
			if len(entry.Path) == 1 {
				matched = entry
				break
			}
			if second, ok := asString(entry.Path[1]); ok && second == pullAlias {
				matched = entry
				break
			}
		}
		if matched == nil {
			for index := range parsed.Errors {
				entry := &parsed.Errors[index]
				if !entry.HasPath {
					matched = entry
					break
				}
				first, ok := asString(entry.Path[0])
				if !ok || !repositories[first] {
					matched = entry
					break
				}
			}
		}
		var repository map[string]any
		if parsed.Data != nil {
			repository = parsed.Data[repositoryAlias]
		}
		var node any
		if repository != nil {
			node = repository[pullAlias]
			target.Repository = repository
		}
		target.Node = node
		if matched != nil {
			code := forge.FailureUnavailable
			if matched.Type != nil {
				switch *matched.Type {
				case "NOT_FOUND":
					code = forge.FailureNotFound
				case "RATE_LIMITED":
					code = forge.FailureRateLimited
				}
			}
			target.Failure = forge.ForgeFailure{Code: code, Message: matched.Message}
		} else if node == nil {
			target.Failure = forge.ForgeFailure{Code: forge.FailureNotFound, Message: "pull request not found"}
		} else {
			target.Failure = forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected pull request fields"}
		}
		targets = append(targets, target)
	}
	return targets
}

// mapSnapshotResponse maps a snapshot response into one result per alias
// target.
func mapSnapshotResponse(body any, query SnapshotQuery, pages SnapshotPages) map[forge.ChangeRequestKey]forge.Result[forge.ChangeRequestSnapshot] {
	results := map[forge.ChangeRequestKey]forge.Result[forge.ChangeRequestSnapshot]{}
	for _, target := range statusTargets(body, query.StatusQuery) {
		node, ok := decodePullRequestNode(target.Node)
		if !ok {
			results[target.Key] = forge.Failed[forge.ChangeRequestSnapshot](target.Failure)
			continue
		}
		settings, settingsOK := decodeRepositorySettings(target.Repository)
		rollup := node.statusRollup()
		var failure *forge.ForgeFailure
		failure = readPages(&node.ReviewThreads.Nodes, &node.ReviewThreads.PageInfo, query.MaxReviewThreads, "review thread",
			func(cursor string, first int) PageResult[threadNodeBrief] {
				return pages.Threads(node.ID, cursor, first)
			})
		if failure == nil && rollup != nil && pages.Checks != nil {
			failure = readPages(&rollup.Contexts.Nodes, &rollup.Contexts.PageInfo, math.MaxInt, "check",
				func(cursor string, _ int) PageResult[any] {
					return pages.Checks(rollup.ID, cursor)
				})
		}
		if failure != nil {
			results[target.Key] = forge.Failed[forge.ChangeRequestSnapshot](*failure)
			continue
		}
		var settingsValue *repositorySettings
		if settingsOK {
			settingsValue = &settings
		}
		snapshot, snapshotFailure := toSnapshot(target.Ref, node, settingsValue)
		if snapshotFailure != nil {
			results[target.Key] = forge.Failed[forge.ChangeRequestSnapshot](*snapshotFailure)
			continue
		}
		results[target.Key] = forge.Read(snapshot)
	}
	return results
}

// mapBriefResponse maps a brief response into one result per alias target.
func mapBriefResponse(body any, query StatusQuery) map[forge.ChangeRequestKey]forge.Result[forge.ChangeRequestBrief] {
	results := map[forge.ChangeRequestKey]forge.Result[forge.ChangeRequestBrief]{}
	for _, target := range statusTargets(body, query) {
		node, ok := decodeBriefNode(target.Node)
		if !ok {
			results[target.Key] = forge.Failed[forge.ChangeRequestBrief](target.Failure)
			continue
		}
		results[target.Key] = forge.Read(forge.ChangeRequestBrief{
			Ref:            target.Ref,
			URL:            node.URL,
			Title:          node.Title,
			State:          changeRequestState(node.State),
			Draft:          node.IsDraft,
			Mergeability:   mergeability(node.Mergeable),
			ReviewDecision: reviewDecision(node.ReviewDecision),
			ChecksRollup:   checksRollup(node.RollupState),
		})
	}
	return results
}

// readPages appends the following pages of a connection until it ends or holds
// limit nodes.
func readPages[T any](nodes *[]T, info *pageInfo, limit int, label string,
	read func(cursor string, first int) PageResult[T]) *forge.ForgeFailure {
	cursors := map[string]bool{}
	for info.HasNextPage && len(*nodes) < limit {
		if info.EndCursor == nil || cursors[*info.EndCursor] {
			return &forge.ForgeFailure{Code: forge.FailureUnavailable,
				Message: "GitHub " + label + " pagination did not advance"}
		}
		cursor := *info.EndCursor
		cursors[cursor] = true
		first := limit - len(*nodes)
		if first > pageSize {
			first = pageSize
		}
		next := read(cursor, first)
		if !next.OK() {
			return next.Failure
		}
		*nodes = append(*nodes, next.Value.Nodes...)
		*info = next.Value.PageInfo
	}
	return nil
}

// MapCheckPageResponse validates a continuation response of checksQuery.
func MapCheckPageResponse(body any) PageResult[any] {
	return mapPageResponse(body, decodeChecksNode, "check")
}

// MapThreadPageResponse validates a continuation response of threadsQuery.
func MapThreadPageResponse(body any) PageResult[threadNodeBrief] {
	return mapPageResponse(body, decodeThreadsNode, "review thread")
}

// mapPageResponse validates one continuation response of a `node(id:)` query.
func mapPageResponse[T any](body any, page func(any) (pageContent[T], bool), label string) PageResult[T] {
	object, ok := asObject(body)
	if !ok {
		return failedPage[T]("unexpected GitHub " + label + " page")
	}
	if raw, exists := object["errors"]; exists {
		if raw == nil {
			return failedPage[T]("unexpected GitHub " + label + " page")
		}
		errors, ok := asArray(raw)
		if !ok {
			return failedPage[T]("unexpected GitHub " + label + " page")
		}
		for _, item := range errors {
			entry, ok := asObject(item)
			if !ok {
				return failedPage[T]("unexpected GitHub " + label + " page")
			}
			if _, ok := asString(entry["message"]); !ok {
				return failedPage[T]("unexpected GitHub " + label + " page")
			}
		}
		if len(errors) > 0 {
			first, _ := asObject(errors[0])
			message, _ := asString(first["message"])
			return failedPage[T](message)
		}
	}
	if raw, exists := object["data"]; exists && raw != nil {
		data, ok := asObject(raw)
		if !ok {
			return failedPage[T]("unexpected GitHub " + label + " page")
		}
		if rawNode, exists := data["node"]; exists && rawNode != nil {
			if value, ok := page(rawNode); ok {
				return forge.Read(value)
			}
			return failedPage[T]("unexpected GitHub " + label + " page")
		}
	}
	return failedPage[T]("GitHub " + label + " page is unavailable")
}

func failedPage[T any](message string) PageResult[T] {
	return forge.Failed[pageContent[T]](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: message})
}

// decodeChecksNode validates `{ contexts: page }`.
func decodeChecksNode(value any) (pageContent[any], bool) {
	object, ok := asObject(value)
	if !ok {
		return pageContent[any]{}, false
	}
	return decodeCheckPage(object["contexts"])
}

// decodeThreadsNode validates `{ reviewThreads: page }`.
func decodeThreadsNode(value any) (pageContent[threadNodeBrief], bool) {
	object, ok := asObject(value)
	if !ok {
		return pageContent[threadNodeBrief]{}, false
	}
	return decodeThreadPage(object["reviewThreads"])
}

// decodePageInfo validates `{ hasNextPage, endCursor }`.
func decodePageInfo(value any) (pageInfo, bool) {
	object, ok := asObject(value)
	if !ok {
		return pageInfo{}, false
	}
	hasNext, ok := asBool(object["hasNextPage"])
	if !ok {
		return pageInfo{}, false
	}
	var cursor *string
	if raw, exists := object["endCursor"]; exists && raw != nil {
		text, ok := asString(raw)
		if !ok {
			return pageInfo{}, false
		}
		cursor = &text
	}
	return pageInfo{HasNextPage: hasNext, EndCursor: cursor}, true
}

// decodeCheckPage validates a check contexts page.
func decodeCheckPage(value any) (pageContent[any], bool) {
	object, ok := asObject(value)
	if !ok {
		return pageContent[any]{}, false
	}
	info, ok := decodePageInfo(object["pageInfo"])
	if !ok {
		return pageContent[any]{}, false
	}
	rawNodes, ok := asArray(object["nodes"])
	if !ok {
		return pageContent[any]{}, false
	}
	return pageContent[any]{Nodes: rawNodes, PageInfo: info}, true
}

// decodeThreadPage validates a review thread page.
func decodeThreadPage(value any) (pageContent[threadNodeBrief], bool) {
	object, ok := asObject(value)
	if !ok {
		return pageContent[threadNodeBrief]{}, false
	}
	info, ok := decodePageInfo(object["pageInfo"])
	if !ok {
		return pageContent[threadNodeBrief]{}, false
	}
	rawNodes, ok := asArray(object["nodes"])
	if !ok {
		return pageContent[threadNodeBrief]{}, false
	}
	nodes := make([]threadNodeBrief, 0, len(rawNodes))
	for _, raw := range rawNodes {
		node, ok := asObject(raw)
		if !ok {
			return pageContent[threadNodeBrief]{}, false
		}
		resolved, ok := asBool(node["isResolved"])
		if !ok {
			return pageContent[threadNodeBrief]{}, false
		}
		nodes = append(nodes, threadNodeBrief{IsResolved: resolved})
	}
	return pageContent[threadNodeBrief]{Nodes: nodes, PageInfo: info}, true
}

// PullRequestCommits is the head and base commits of a pull request as one
// read of pullRequestCommitsQuery named them.
type PullRequestCommits struct {
	Head string
	Base string
}

// MapPullRequestCommitsResponse maps a read of pullRequestCommitsQuery.
func MapPullRequestCommitsResponse(body any) (PullRequestCommits, bool) {
	object, ok := asObject(body)
	if !ok {
		return PullRequestCommits{}, false
	}
	data, ok := asObject(object["data"])
	if !ok {
		return PullRequestCommits{}, false
	}
	repository, ok := asObject(data["repository"])
	if !ok {
		return PullRequestCommits{}, false
	}
	pull, ok := asObject(repository["pullRequest"])
	if !ok {
		return PullRequestCommits{}, false
	}
	head, ok := asString(pull["headRefOid"])
	if !ok || !IsCommit(head) {
		return PullRequestCommits{}, false
	}
	base, ok := asString(pull["baseRefOid"])
	if !ok || !IsCommit(base) {
		return PullRequestCommits{}, false
	}
	return PullRequestCommits{Head: head, Base: base}, true
}

// MapHeadResponse maps a head-branch lookup into change requests.
func MapHeadResponse(body any, repository forge.ForgeRepository, branch string) ([]forge.ChangeRequestRef, error) {
	object, ok := asObject(body)
	if !ok {
		return nil, fmt.Errorf("forge-github: unexpected GitHub response to the head branch lookup")
	}
	data, ok := asObject(object["data"])
	if !ok {
		return nil, fmt.Errorf("forge-github: unexpected GitHub response to the head branch lookup")
	}
	rawRepository, exists := data["repository"]
	if !exists {
		return nil, fmt.Errorf("forge-github: unexpected GitHub response to the head branch lookup")
	}
	if rawRepository == nil {
		return nil, fmt.Errorf("forge-github: repository %s/%s is not visible", repository.Owner, repository.Name)
	}
	found, ok := asObject(rawRepository)
	if !ok {
		return nil, fmt.Errorf("forge-github: unexpected GitHub response to the head branch lookup")
	}
	if rawDefault, exists := found["defaultBranchRef"]; exists && rawDefault != nil {
		defaultBranch, ok := asObject(rawDefault)
		if !ok {
			return nil, fmt.Errorf("forge-github: unexpected GitHub response to the head branch lookup")
		}
		if name, ok := asString(defaultBranch["name"]); !ok {
			return nil, fmt.Errorf("forge-github: unexpected GitHub response to the head branch lookup")
		} else if name == branch {
			return []forge.ChangeRequestRef{}, nil
		}
	} else if !exists {
		return nil, fmt.Errorf("forge-github: unexpected GitHub response to the head branch lookup")
	}
	pulls, ok := asObject(found["pullRequests"])
	if !ok {
		return nil, fmt.Errorf("forge-github: unexpected GitHub response to the head branch lookup")
	}
	rawNodes, ok := asArray(pulls["nodes"])
	if !ok {
		return nil, fmt.Errorf("forge-github: unexpected GitHub response to the head branch lookup")
	}
	refs := []forge.ChangeRequestRef{}
	for _, raw := range rawNodes {
		node, ok := asObject(raw)
		if !ok {
			return nil, fmt.Errorf("forge-github: unexpected GitHub response to the head branch lookup")
		}
		number, ok := asNumber(node["number"])
		if !ok {
			return nil, fmt.Errorf("forge-github: unexpected GitHub response to the head branch lookup")
		}
		cross, ok := asBool(node["isCrossRepository"])
		if !ok {
			return nil, fmt.Errorf("forge-github: unexpected GitHub response to the head branch lookup")
		}
		if cross {
			continue
		}
		refs = append(refs, forge.ChangeRequestRef{Repository: repository, Number: int(number)})
	}
	return refs, nil
}

// repositorySettings are the repository merge settings of one snapshot query.
type repositorySettings struct {
	SquashMergeAllowed       bool
	MergeCommitAllowed       bool
	RebaseMergeAllowed       bool
	ViewerPermission         *string
	ViewerDefaultMergeMethod string
}

// decodeRepositorySettings validates the repository node.
func decodeRepositorySettings(value any) (repositorySettings, bool) {
	object, ok := asObject(value)
	if !ok {
		return repositorySettings{}, false
	}
	squash, ok := asBool(object["squashMergeAllowed"])
	if !ok {
		return repositorySettings{}, false
	}
	merge, ok := asBool(object["mergeCommitAllowed"])
	if !ok {
		return repositorySettings{}, false
	}
	rebase, ok := asBool(object["rebaseMergeAllowed"])
	if !ok {
		return repositorySettings{}, false
	}
	var permission *string
	if raw, exists := object["viewerPermission"]; exists && raw != nil {
		text, ok := asString(raw)
		if !ok {
			return repositorySettings{}, false
		}
		permission = &text
	}
	usual, ok := asString(object["viewerDefaultMergeMethod"])
	if !ok {
		return repositorySettings{}, false
	}
	return repositorySettings{SquashMergeAllowed: squash, MergeCommitAllowed: merge, RebaseMergeAllowed: rebase,
		ViewerPermission: permission, ViewerDefaultMergeMethod: usual}, true
}

// actor is one GitHub account as GraphQL reports it.
type actor struct {
	Typename  string
	Login     string
	AvatarURL *string
}

// decodeActor validates `{ __typename, login, avatarUrl }`.
func decodeActor(value any) (actor, bool) {
	object, ok := asObject(value)
	if !ok {
		return actor{}, false
	}
	typename, ok := asString(object["__typename"])
	if !ok {
		return actor{}, false
	}
	login, ok := asString(object["login"])
	if !ok {
		return actor{}, false
	}
	var avatar *string
	if raw, exists := object["avatarUrl"]; exists && raw != nil {
		text, ok := asString(raw)
		if !ok {
			return actor{}, false
		}
		avatar = &text
	}
	return actor{Typename: typename, Login: login, AvatarURL: avatar}, true
}

// checkRun is one CheckRun context node.
type checkRun struct {
	ID          string
	DatabaseID  *int
	Name        string
	Status      string
	Conclusion  *string
	DetailsURL  *string
	StartedAt   *string
	CompletedAt *string
	AppID       *string
	WorkflowRun *workflowRun
}

type workflowRun struct {
	DatabaseID   *int
	Event        string
	WorkflowID   string
	WorkflowName string
}

// decodeCheckRun validates a CheckRun node.
func decodeCheckRun(value any) (checkRun, bool) {
	object, ok := asObject(value)
	if !ok {
		return checkRun{}, false
	}
	typename, ok := asString(object["__typename"])
	if !ok || typename != "CheckRun" {
		return checkRun{}, false
	}
	id, ok := asString(object["id"])
	if !ok {
		return checkRun{}, false
	}
	var databaseID *int
	if raw, exists := object["databaseId"]; exists && raw != nil {
		number, ok := asNonNegativeInt(raw)
		if !ok {
			return checkRun{}, false
		}
		databaseID = &number
	}
	name, ok := asString(object["name"])
	if !ok {
		return checkRun{}, false
	}
	status, ok := asString(object["status"])
	if !ok {
		return checkRun{}, false
	}
	var conclusion *string
	if raw, exists := object["conclusion"]; exists && raw != nil {
		text, ok := asString(raw)
		if !ok {
			return checkRun{}, false
		}
		conclusion = &text
	}
	detailsURL := nullableString(object, "detailsUrl")
	if detailsURL.bad {
		return checkRun{}, false
	}
	startedAt := nullableString(object, "startedAt")
	if startedAt.bad {
		return checkRun{}, false
	}
	completedAt := nullableString(object, "completedAt")
	if completedAt.bad {
		return checkRun{}, false
	}
	var appID *string
	var run *workflowRun
	if raw, exists := object["checkSuite"]; exists && raw != nil {
		suite, ok := asObject(raw)
		if !ok {
			return checkRun{}, false
		}
		if rawApp, exists := suite["app"]; exists && rawApp != nil {
			app, ok := asObject(rawApp)
			if !ok {
				return checkRun{}, false
			}
			appIDValue, ok := asString(app["id"])
			if !ok {
				return checkRun{}, false
			}
			appID = &appIDValue
		} else if !exists {
			return checkRun{}, false
		}
		if rawRun, exists := suite["workflowRun"]; exists && rawRun != nil {
			entry, ok := asObject(rawRun)
			if !ok {
				return checkRun{}, false
			}
			parsed := &workflowRun{}
			if rawID, exists := entry["databaseId"]; exists && rawID != nil {
				number, ok := asNonNegativeInt(rawID)
				if !ok {
					return checkRun{}, false
				}
				parsed.DatabaseID = &number
			}
			event, ok := asString(entry["event"])
			if !ok {
				return checkRun{}, false
			}
			workflow, ok := asObject(entry["workflow"])
			if !ok {
				return checkRun{}, false
			}
			workflowID, ok := asString(workflow["id"])
			if !ok {
				return checkRun{}, false
			}
			workflowName, ok := asString(workflow["name"])
			if !ok {
				return checkRun{}, false
			}
			parsed.Event = event
			parsed.WorkflowID = workflowID
			parsed.WorkflowName = workflowName
			run = parsed
		} else if !exists {
			return checkRun{}, false
		}
	} else if !exists {
		return checkRun{}, false
	}
	return checkRun{ID: id, DatabaseID: databaseID, Name: name, Status: status, Conclusion: conclusion,
		DetailsURL: detailsURL.value, StartedAt: startedAt.value, CompletedAt: completedAt.value, AppID: appID,
		WorkflowRun: run}, true
}

// optionalString is a nullable object member; bad reports a present but
// wrongly typed value.
type optionalString struct {
	value *string
	bad   bool
}

// nullableString reads an optional nullable string member.
func nullableString(object map[string]any, key string) optionalString {
	raw, exists := object[key]
	if !exists || raw == nil {
		return optionalString{}
	}
	text, ok := asString(raw)
	if !ok {
		return optionalString{bad: true}
	}
	return optionalString{value: &text}
}

// statusContext is one StatusContext node.
type statusContext struct {
	Context   string
	State     string
	TargetURL *string
	CreatedAt string
}

// decodeStatusContext validates a StatusContext node.
func decodeStatusContext(value any) (statusContext, bool) {
	object, ok := asObject(value)
	if !ok {
		return statusContext{}, false
	}
	typename, ok := asString(object["__typename"])
	if !ok || typename != "StatusContext" {
		return statusContext{}, false
	}
	context, ok := asString(object["context"])
	if !ok {
		return statusContext{}, false
	}
	createdAt, ok := asString(object["createdAt"])
	if !ok || !isISODateTime(createdAt) {
		return statusContext{}, false
	}
	state, ok := asString(object["state"])
	if !ok {
		return statusContext{}, false
	}
	url := nullableString(object, "targetUrl")
	if url.bad {
		return statusContext{}, false
	}
	return statusContext{Context: context, State: state, TargetURL: url.value, CreatedAt: createdAt}, true
}

// autoMergeRequest is GitHub's automatic merge state.
type autoMergeRequest struct {
	MergeMethod string
	EnabledBy   *string
}

// rollup is the head commit's status check rollup.
type rollup struct {
	ID       string
	State    string
	Contexts pageContent[any]
}

// commitNode is one node of the `commits(last: 1)` connection.
type commitNode struct {
	Rollup *rollup
}

// connection is a counted connection.
type connection[T any] struct {
	TotalCount int
	Nodes      []T
}

// reviewRequest is one requested reviewer.
type reviewRequest struct {
	AsCodeOwner       bool
	RequestedReviewer *requestedReviewer
}

type requestedReviewer struct {
	Typename     string
	Login        *string
	CombinedSlug *string
	AvatarURL    *string
}

// reviewNode is one submitted review.
type reviewNode struct {
	State  string
	Commit *string
	Author *actor
}

// closingIssue is one linked issue.
type closingIssue struct {
	Number     int
	Title      string
	State      string
	URL        string
	OwnerLogin string
	RepoName   string
}

// pullRequestNode is one pull request as the snapshot query selects it.
type pullRequestNodeData struct {
	ID                        string
	URL                       string
	Title                     string
	State                     string
	IsDraft                   bool
	UpdatedAt                 string
	ClosedAt                  *string
	Author                    *string
	HeadRefName               string
	HeadRefOid                string
	BaseRefName               string
	BaseRefOid                *string
	Additions                 int
	Deletions                 int
	Mergeable                 string
	MergeStateStatus          string
	ReviewDecision            *string
	ViewerCanUpdateBranch     bool
	CanBeRebased              bool
	ViewerCanEnableAutoMerge  bool
	ViewerCanDisableAutoMerge bool
	IsMergeQueueEnabled       bool
	AutoMergeRequest          *autoMergeRequest
	ReviewThreads             pageContent[threadNodeBrief]
	ReviewRequests            connection[reviewRequest]
	LatestReviews             connection[reviewNode]
	LatestOpinionatedReviews  connection[reviewNode]
	ClosingIssues             connection[closingIssue]
	Commits                   []commitNode
}

// statusRollup returns the first commit's rollup, or nil.
func (n pullRequestNodeData) statusRollup() *rollup {
	if len(n.Commits) == 0 {
		return nil
	}
	return n.Commits[0].Rollup
}

// decodePullRequestNode validates the snapshot schema of one pull request.
func decodePullRequestNode(value any) (pullRequestNodeData, bool) {
	object, ok := asObject(value)
	if !ok {
		return pullRequestNodeData{}, false
	}
	node := pullRequestNodeData{}
	if node.ID, ok = asString(object["id"]); !ok {
		return pullRequestNodeData{}, false
	}
	if node.URL, ok = asString(object["url"]); !ok {
		return pullRequestNodeData{}, false
	}
	if node.Title, ok = asString(object["title"]); !ok {
		return pullRequestNodeData{}, false
	}
	if node.State, ok = asString(object["state"]); !ok {
		return pullRequestNodeData{}, false
	}
	switch node.State {
	case "OPEN", "CLOSED", "MERGED":
	default:
		return pullRequestNodeData{}, false
	}
	if node.IsDraft, ok = asBool(object["isDraft"]); !ok {
		return pullRequestNodeData{}, false
	}
	if node.UpdatedAt, ok = asString(object["updatedAt"]); !ok {
		return pullRequestNodeData{}, false
	}
	closed := nullableString(object, "closedAt")
	if closed.bad {
		return pullRequestNodeData{}, false
	}
	node.ClosedAt = closed.value
	if raw, exists := object["author"]; exists && raw != nil {
		author, ok := asObject(raw)
		if !ok {
			return pullRequestNodeData{}, false
		}
		login, ok := asString(author["login"])
		if !ok {
			return pullRequestNodeData{}, false
		}
		node.Author = &login
	} else if !exists {
		return pullRequestNodeData{}, false
	}
	if node.HeadRefName, ok = asString(object["headRefName"]); !ok {
		return pullRequestNodeData{}, false
	}
	if node.HeadRefOid, ok = asString(object["headRefOid"]); !ok {
		return pullRequestNodeData{}, false
	}
	if node.BaseRefName, ok = asString(object["baseRefName"]); !ok {
		return pullRequestNodeData{}, false
	}
	if raw, exists := object["baseRefOid"]; exists {
		if text, ok := asString(raw); ok && IsCommit(text) {
			node.BaseRefOid = &text
		}
	}
	if node.Additions, ok = asNonNegativeInt(object["additions"]); !ok {
		return pullRequestNodeData{}, false
	}
	if node.Deletions, ok = asNonNegativeInt(object["deletions"]); !ok {
		return pullRequestNodeData{}, false
	}
	if node.Mergeable, ok = asString(object["mergeable"]); !ok {
		return pullRequestNodeData{}, false
	}
	if node.MergeStateStatus, ok = asString(object["mergeStateStatus"]); !ok {
		return pullRequestNodeData{}, false
	}
	decision := nullableString(object, "reviewDecision")
	if decision.bad {
		return pullRequestNodeData{}, false
	}
	node.ReviewDecision = decision.value
	for _, field := range []struct {
		key    string
		target *bool
	}{
		{"viewerCanUpdateBranch", &node.ViewerCanUpdateBranch},
		{"canBeRebased", &node.CanBeRebased},
		{"viewerCanEnableAutoMerge", &node.ViewerCanEnableAutoMerge},
		{"viewerCanDisableAutoMerge", &node.ViewerCanDisableAutoMerge},
		{"isMergeQueueEnabled", &node.IsMergeQueueEnabled},
	} {
		if *field.target, ok = asBool(object[field.key]); !ok {
			return pullRequestNodeData{}, false
		}
	}
	if raw, exists := object["autoMergeRequest"]; exists && raw != nil {
		entry, ok := asObject(raw)
		if !ok {
			return pullRequestNodeData{}, false
		}
		method, ok := asString(entry["mergeMethod"])
		if !ok {
			return pullRequestNodeData{}, false
		}
		parsed := &autoMergeRequest{MergeMethod: method}
		if rawBy, exists := entry["enabledBy"]; exists && rawBy != nil {
			by, ok := asObject(rawBy)
			if !ok {
				return pullRequestNodeData{}, false
			}
			login, ok := asString(by["login"])
			if !ok {
				return pullRequestNodeData{}, false
			}
			parsed.EnabledBy = &login
		} else if !exists {
			return pullRequestNodeData{}, false
		}
		node.AutoMergeRequest = parsed
	} else if !exists {
		return pullRequestNodeData{}, false
	}
	var threads pageContent[threadNodeBrief]
	if threads, ok = decodeThreadPage(object["reviewThreads"]); !ok {
		return pullRequestNodeData{}, false
	}
	node.ReviewThreads = threads
	if node.ReviewRequests, ok = decodeReviewRequests(object["reviewRequests"]); !ok {
		return pullRequestNodeData{}, false
	}
	if node.LatestReviews, ok = decodeReviews(object["latestReviews"]); !ok {
		return pullRequestNodeData{}, false
	}
	if node.LatestOpinionatedReviews, ok = decodeReviews(object["latestOpinionatedReviews"]); !ok {
		return pullRequestNodeData{}, false
	}
	if node.ClosingIssues, ok = decodeClosingIssues(object["closingIssuesReferences"]); !ok {
		return pullRequestNodeData{}, false
	}
	commits, ok := asObject(object["commits"])
	if !ok {
		return pullRequestNodeData{}, false
	}
	rawCommitNodes, ok := asArray(commits["nodes"])
	if !ok {
		return pullRequestNodeData{}, false
	}
	for _, raw := range rawCommitNodes {
		entry, ok := asObject(raw)
		if !ok {
			return pullRequestNodeData{}, false
		}
		commit, ok := asObject(entry["commit"])
		if !ok {
			return pullRequestNodeData{}, false
		}
		nodes := commitNode{}
		if rawRollup, exists := commit["statusCheckRollup"]; exists && rawRollup != nil {
			value, ok := asObject(rawRollup)
			if !ok {
				return pullRequestNodeData{}, false
			}
			parsed := &rollup{}
			if parsed.ID, ok = asString(value["id"]); !ok {
				return pullRequestNodeData{}, false
			}
			if parsed.State, ok = asString(value["state"]); !ok {
				return pullRequestNodeData{}, false
			}
			if parsed.Contexts, ok = decodeCheckPage(value["contexts"]); !ok {
				return pullRequestNodeData{}, false
			}
			nodes.Rollup = parsed
		} else if !exists {
			return pullRequestNodeData{}, false
		}
		node.Commits = append(node.Commits, nodes)
	}
	return node, true
}

// decodeReviewRequests validates the review requests connection.
func decodeReviewRequests(value any) (connection[reviewRequest], bool) {
	object, ok := asObject(value)
	if !ok {
		return connection[reviewRequest]{}, false
	}
	total, ok := asNonNegativeInt(object["totalCount"])
	if !ok {
		return connection[reviewRequest]{}, false
	}
	rawNodes, ok := asArray(object["nodes"])
	if !ok {
		return connection[reviewRequest]{}, false
	}
	entries := make([]reviewRequest, 0, len(rawNodes))
	for _, raw := range rawNodes {
		node, ok := asObject(raw)
		if !ok {
			return connection[reviewRequest]{}, false
		}
		codeOwner, ok := asBool(node["asCodeOwner"])
		if !ok {
			return connection[reviewRequest]{}, false
		}
		entry := reviewRequest{AsCodeOwner: codeOwner}
		if rawReviewer, exists := node["requestedReviewer"]; exists && rawReviewer != nil {
			reviewer, ok := asObject(rawReviewer)
			if !ok {
				return connection[reviewRequest]{}, false
			}
			parsed := &requestedReviewer{}
			if parsed.Typename, ok = asString(reviewer["__typename"]); !ok {
				return connection[reviewRequest]{}, false
			}
			if rawLogin, exists := reviewer["login"]; exists {
				login, ok := asString(rawLogin)
				if !ok {
					return connection[reviewRequest]{}, false
				}
				parsed.Login = &login
			}
			if rawSlug, exists := reviewer["combinedSlug"]; exists {
				slug, ok := asString(rawSlug)
				if !ok {
					return connection[reviewRequest]{}, false
				}
				parsed.CombinedSlug = &slug
			}
			avatar := nullableString(reviewer, "avatarUrl")
			if avatar.bad {
				return connection[reviewRequest]{}, false
			}
			parsed.AvatarURL = avatar.value
			entry.RequestedReviewer = parsed
		} else if !exists {
			return connection[reviewRequest]{}, false
		}
		entries = append(entries, entry)
	}
	return connection[reviewRequest]{TotalCount: total, Nodes: entries}, true
}

// decodeReviews validates a reviews connection.
func decodeReviews(value any) (connection[reviewNode], bool) {
	object, ok := asObject(value)
	if !ok {
		return connection[reviewNode]{}, false
	}
	total, ok := asNonNegativeInt(object["totalCount"])
	if !ok {
		return connection[reviewNode]{}, false
	}
	rawNodes, ok := asArray(object["nodes"])
	if !ok {
		return connection[reviewNode]{}, false
	}
	entries := make([]reviewNode, 0, len(rawNodes))
	for _, raw := range rawNodes {
		node, ok := asObject(raw)
		if !ok {
			return connection[reviewNode]{}, false
		}
		state, ok := asString(node["state"])
		if !ok {
			return connection[reviewNode]{}, false
		}
		entry := reviewNode{State: state}
		if rawCommit, exists := node["commit"]; exists && rawCommit != nil {
			commit, ok := asObject(rawCommit)
			if !ok {
				return connection[reviewNode]{}, false
			}
			oid, ok := asString(commit["oid"])
			if !ok {
				return connection[reviewNode]{}, false
			}
			entry.Commit = &oid
		} else if !exists {
			return connection[reviewNode]{}, false
		}
		if rawAuthor, exists := node["author"]; exists && rawAuthor != nil {
			author, ok := decodeActor(rawAuthor)
			if !ok {
				return connection[reviewNode]{}, false
			}
			entry.Author = &author
		} else if !exists {
			return connection[reviewNode]{}, false
		}
		entries = append(entries, entry)
	}
	return connection[reviewNode]{TotalCount: total, Nodes: entries}, true
}

// decodeClosingIssues validates the closing issues connection.
func decodeClosingIssues(value any) (connection[closingIssue], bool) {
	object, ok := asObject(value)
	if !ok {
		return connection[closingIssue]{}, false
	}
	total, ok := asNonNegativeInt(object["totalCount"])
	if !ok {
		return connection[closingIssue]{}, false
	}
	rawNodes, ok := asArray(object["nodes"])
	if !ok {
		return connection[closingIssue]{}, false
	}
	entries := make([]closingIssue, 0, len(rawNodes))
	for _, raw := range rawNodes {
		node, ok := asObject(raw)
		if !ok {
			return connection[closingIssue]{}, false
		}
		entry := closingIssue{}
		if entry.Number, ok = asPositiveInt(node["number"]); !ok {
			return connection[closingIssue]{}, false
		}
		if entry.Title, ok = asString(node["title"]); !ok {
			return connection[closingIssue]{}, false
		}
		if entry.State, ok = asString(node["state"]); !ok {
			return connection[closingIssue]{}, false
		}
		if entry.URL, ok = asString(node["url"]); !ok {
			return connection[closingIssue]{}, false
		}
		repository, ok := asObject(node["repository"])
		if !ok {
			return connection[closingIssue]{}, false
		}
		if entry.RepoName, ok = asString(repository["name"]); !ok {
			return connection[closingIssue]{}, false
		}
		owner, ok := asObject(repository["owner"])
		if !ok {
			return connection[closingIssue]{}, false
		}
		if entry.OwnerLogin, ok = asString(owner["login"]); !ok {
			return connection[closingIssue]{}, false
		}
		entries = append(entries, entry)
	}
	return connection[closingIssue]{TotalCount: total, Nodes: entries}, true
}

// briefNode is one pull request as the brief query selects it.
type briefNode struct {
	URL            string
	Title          string
	State          string
	IsDraft        bool
	Mergeable      string
	ReviewDecision *string
	RollupState    *string
}

// decodeBriefNode validates the brief schema of one pull request.
func decodeBriefNode(value any) (briefNode, bool) {
	object, ok := asObject(value)
	if !ok {
		return briefNode{}, false
	}
	node := briefNode{}
	if node.URL, ok = asString(object["url"]); !ok {
		return briefNode{}, false
	}
	if node.Title, ok = asString(object["title"]); !ok {
		return briefNode{}, false
	}
	if node.State, ok = asString(object["state"]); !ok {
		return briefNode{}, false
	}
	switch node.State {
	case "OPEN", "CLOSED", "MERGED":
	default:
		return briefNode{}, false
	}
	if node.IsDraft, ok = asBool(object["isDraft"]); !ok {
		return briefNode{}, false
	}
	if node.Mergeable, ok = asString(object["mergeable"]); !ok {
		return briefNode{}, false
	}
	decision := nullableString(object, "reviewDecision")
	if decision.bad {
		return briefNode{}, false
	}
	node.ReviewDecision = decision.value
	commits, ok := asObject(object["commits"])
	if !ok {
		return briefNode{}, false
	}
	rawNodes, ok := asArray(commits["nodes"])
	if !ok {
		return briefNode{}, false
	}
	for _, raw := range rawNodes {
		entry, ok := asObject(raw)
		if !ok {
			return briefNode{}, false
		}
		commit, ok := asObject(entry["commit"])
		if !ok {
			return briefNode{}, false
		}
		if rawRollup, exists := commit["statusCheckRollup"]; exists && rawRollup != nil {
			rollupValue, ok := asObject(rawRollup)
			if !ok {
				return briefNode{}, false
			}
			state, ok := asString(rollupValue["state"])
			if !ok {
				return briefNode{}, false
			}
			node.RollupState = &state
		} else if !exists {
			return briefNode{}, false
		}
	}
	return node, true
}

// MERGEABLE_NOW are the merge states in which the merge button works.
var mergeableNow = map[string]bool{"CLEAN": true, "HAS_HOOKS": true, "UNSTABLE": true}

// mergers are the repository permissions that may merge and rerun workflow
// jobs.
var mergers = map[string]bool{"ADMIN": true, "MAINTAIN": true, "WRITE": true}

// triagers are the repository permissions that may request reviews.
var triagers = map[string]bool{"ADMIN": true, "MAINTAIN": true, "WRITE": true, "TRIAGE": true}

// verdicts maps GitHub's review state to a provider-neutral verdict; a pending
// review is not submitted.
var verdicts = map[string]forge.ReviewVerdict{
	"APPROVED": forge.VerdictApproved, "CHANGES_REQUESTED": forge.VerdictChangesRequested,
	"COMMENTED": forge.VerdictCommented, "DISMISSED": forge.VerdictDismissed,
}

// mergeMethodNames is GitHub's PullRequestMergeMethod value of each merge
// method.
var mergeMethodNames = map[forge.MergeMethod]string{
	forge.MergeMethodSquash: "SQUASH", forge.MergeMethodMerge: "MERGE", forge.MergeMethodRebase: "REBASE",
}

// mergeMethodsOrder is the merge methods in menu order, with the repository
// setting that allows each.
var mergeMethodsOrder = []struct {
	Method  forge.MergeMethod
	Allowed string
}{
	{forge.MergeMethodSquash, "squashMergeAllowed"},
	{forge.MergeMethodMerge, "mergeCommitAllowed"},
	{forge.MergeMethodRebase, "rebaseMergeAllowed"},
}

// toSnapshot maps one validated pull request node into a snapshot.
func toSnapshot(ref forge.ChangeRequestRef, node pullRequestNodeData, settings *repositorySettings) (forge.ChangeRequestSnapshot, *forge.ForgeFailure) {
	// latest keeps the newest run of each workflow, in first-seen order.
	type retainedCheck struct {
		order int
		check forge.ChangeRequestCheck
	}
	keys := []string{}
	latest := map[string]retainedCheck{}
	unknownContext := false
	retain := func(key string, rank int, check forge.ChangeRequestCheck) {
		previous, exists := latest[key]
		if !exists {
			keys = append(keys, key)
			latest[key] = retainedCheck{order: rank, check: check}
			return
		}
		if rank > previous.order {
			latest[key] = retainedCheck{order: rank, check: check}
		}
	}
	rollupValue := node.statusRollup()
	var contexts []any
	if rollupValue != nil {
		contexts = rollupValue.Contexts.Nodes
	}
	for _, context := range contexts {
		if run, ok := decodeCheckRun(context); ok {
			key := ""
			rank := 0
			if run.DatabaseID == nil {
				key = marshalJSON([]any{"unranked-run", run.ID})
			} else {
				var app any
				if run.AppID != nil {
					app = *run.AppID
				}
				var workflowID, event any
				if run.WorkflowRun != nil {
					workflowID = run.WorkflowRun.WorkflowID
					event = run.WorkflowRun.Event
				}
				key = marshalJSON([]any{"run", run.Name, app, workflowID, event})
				rank = *run.DatabaseID
			}
			var workflow *string
			if run.WorkflowRun != nil {
				name := run.WorkflowRun.WorkflowName
				workflow = &name
			}
			var rerun *forge.ForgeCheckID
			if run.WorkflowRun != nil && run.WorkflowRun.DatabaseID != nil {
				id := forge.ForgeCheckID("actions:" + itoa(*run.WorkflowRun.DatabaseID))
				rerun = &id
			}
			retain(key, rank, forge.ChangeRequestCheck{
				Name: run.Name, State: checkRunState(run.Status, run.Conclusion), URL: run.DetailsURL,
				Workflow: workflow, StartedAt: run.StartedAt, CompletedAt: run.CompletedAt, Rerun: rerun,
			})
			continue
		}
		if status, ok := decodeStatusContext(context); ok {
			moment, err := parseISODateTime(status.CreatedAt)
			if err != nil {
				return forge.ChangeRequestSnapshot{}, &forge.ForgeFailure{Code: forge.FailureUnavailable,
					Message: "unexpected GitHub check fields"}
			}
			retain(marshalJSON([]any{"status", status.Context}), int(moment), forge.ChangeRequestCheck{
				Name: status.Context, State: statusContextState(status.State), URL: status.TargetURL,
			})
			continue
		}
		if object, ok := asObject(context); ok {
			if typename, ok := asString(object["__typename"]); ok && (typename == "CheckRun" || typename == "StatusContext") {
				return forge.ChangeRequestSnapshot{}, &forge.ForgeFailure{Code: forge.FailureUnavailable,
					Message: "unexpected GitHub check fields"}
			}
		}
		unknownContext = true
	}
	checks := make([]forge.ChangeRequestCheck, 0, len(keys))
	for _, key := range keys {
		checks = append(checks, latest[key].check)
	}
	var summary forge.ChecksRollup
	incomplete := unknownContext || len(checks) == 0
	if rollupValue != nil && rollupValue.Contexts.PageInfo.HasNextPage {
		incomplete = true
	}
	switch {
	case rollupValue == nil:
		summary = checksRollup(nil)
	case incomplete:
		state := rollupValue.State
		summary = checksRollup(&state)
	case hasFailure(checks):
		summary = forge.RollupFailure
	case hasPending(checks):
		summary = forge.RollupPending
	default:
		summary = forge.RollupSuccess
	}
	permission := ""
	if settings != nil && settings.ViewerPermission != nil {
		permission = *settings.ViewerPermission
	}
	open := node.State == "OPEN"
	snapshot := forge.ChangeRequestSnapshot{
		Ref: ref, URL: node.URL, Title: node.Title, State: changeRequestState(node.State), Draft: node.IsDraft,
		Author: node.Author, HeadBranch: node.HeadRefName, HeadSha: node.HeadRefOid, BaseBranch: node.BaseRefName,
		BaseSha: node.BaseRefOid, Additions: node.Additions, Deletions: node.Deletions,
		Mergeability:   mergeability(node.Mergeable),
		MergeReady:     settings != nil && mergers[permission] && open && !node.IsDraft && mergeableNow[node.MergeStateStatus],
		MergeMethods:   mergeMethodsOf(settings),
		AutoMerge:      autoMergeOf(node),
		BranchUpdates:  branchUpdatesOf(node, open),
		ReviewDecision: reviewDecision(node.ReviewDecision),
		Reviewers:      reviewersOf(node),
		ReviewersTruncated: node.ReviewRequests.TotalCount > len(node.ReviewRequests.Nodes) ||
			node.LatestReviews.TotalCount > len(node.LatestReviews.Nodes) ||
			node.LatestOpinionatedReviews.TotalCount > len(node.LatestOpinionatedReviews.Nodes),
		CanRequestReviews:      open && triagers[permission],
		Checks:                 checks,
		ChecksRollup:           summary,
		ChecksTruncated:        rollupValue != nil && rollupValue.Contexts.PageInfo.HasNextPage,
		CanRerunChecks:         mergers[permission],
		UnresolvedThreads:      unresolvedThreads(node.ReviewThreads.Nodes),
		ThreadsTruncated:       node.ReviewThreads.PageInfo.HasNextPage,
		ClosingIssues:          closingIssuesOf(ref, node.ClosingIssues.Nodes),
		ClosingIssuesTruncated: node.ClosingIssues.TotalCount > len(node.ClosingIssues.Nodes),
		UpdatedAt:              node.UpdatedAt,
		ClosedAt:               node.ClosedAt,
	}
	return snapshot, nil
}

func hasFailure(checks []forge.ChangeRequestCheck) bool {
	for _, check := range checks {
		if check.State == forge.CheckFailure || check.State == forge.CheckCancelled {
			return true
		}
	}
	return false
}

func hasPending(checks []forge.ChangeRequestCheck) bool {
	for _, check := range checks {
		if check.State == forge.CheckPending {
			return true
		}
	}
	return false
}

func unresolvedThreads(threads []threadNodeBrief) int {
	count := 0
	for _, thread := range threads {
		if !thread.IsResolved {
			count++
		}
	}
	return count
}

// reviewersOf lists the requested reviewers in host order, then the other
// accounts that submitted a review, each with their latest outcome.
func reviewersOf(node pullRequestNodeData) []forge.ChangeRequestReviewer {
	reviewers := []forge.ChangeRequestReviewer{}
	positions := map[string]int{}
	keyOf := func(kind forge.ReviewerKind, login string) string {
		return string(kind) + ":" + strings.ToLower(login)
	}
	put := func(key string, reviewer forge.ChangeRequestReviewer) {
		if position, exists := positions[key]; exists {
			reviewers[position] = reviewer
			return
		}
		positions[key] = len(reviewers)
		reviewers = append(reviewers, reviewer)
	}
	for _, request := range node.ReviewRequests.Nodes {
		reviewer := request.RequestedReviewer
		var kind forge.ReviewerKind
		var login *string
		if reviewer != nil {
			switch reviewer.Typename {
			case "User":
				kind = forge.ReviewerUser
				login = reviewer.Login
			case "Bot":
				kind = forge.ReviewerBot
				login = reviewer.Login
			case "Team":
				kind = forge.ReviewerTeam
				login = reviewer.CombinedSlug
			}
		}
		if kind == "" || login == nil {
			continue
		}
		var avatar *string
		if reviewer != nil {
			avatar = reviewer.AvatarURL
		}
		put(keyOf(kind, *login), forge.ChangeRequestReviewer{
			Kind: kind, Login: *login, AvatarURL: avatar, Requested: true, CodeOwner: request.AsCodeOwner,
		})
	}
	author := ""
	if node.Author != nil {
		author = strings.ToLower(*node.Author)
	}
	allReviews := make([]reviewNode, 0, len(node.LatestReviews.Nodes)+len(node.LatestOpinionatedReviews.Nodes))
	allReviews = append(allReviews, node.LatestReviews.Nodes...)
	allReviews = append(allReviews, node.LatestOpinionatedReviews.Nodes...)
	for _, review := range allReviews {
		verdict, known := verdicts[review.State]
		account := review.Author
		if !known || account == nil || strings.ToLower(account.Login) == author {
			continue
		}
		kind := forge.ReviewerUser
		if account.Typename == "Bot" {
			kind = forge.ReviewerBot
		}
		key := keyOf(kind, account.Login)
		var previous forge.ChangeRequestReviewer
		position, exists := positions[key]
		if exists {
			previous = reviewers[position]
		}
		var avatar *string
		if exists && previous.AvatarURL != nil {
			avatar = previous.AvatarURL
		} else {
			avatar = account.AvatarURL
		}
		value := forge.ChangeRequestReviewer{Kind: kind, Login: account.Login, AvatarURL: avatar, Verdict: &verdict,
			ReviewedSha: review.Commit}
		if exists {
			value.Requested = previous.Requested
			value.CodeOwner = previous.CodeOwner
		}
		put(key, value)
	}
	return reviewers
}

// mergeMethodsOf lists the methods the repository allows, the viewer's default
// first.
func mergeMethodsOf(settings *repositorySettings) []forge.MergeMethod {
	allowed := []struct {
		Method  forge.MergeMethod
		Allowed string
	}{}
	if settings != nil {
		for _, entry := range mergeMethodsOrder {
			switch entry.Allowed {
			case "squashMergeAllowed":
				if settings.SquashMergeAllowed {
					allowed = append(allowed, entry)
				}
			case "mergeCommitAllowed":
				if settings.MergeCommitAllowed {
					allowed = append(allowed, entry)
				}
			case "rebaseMergeAllowed":
				if settings.RebaseMergeAllowed {
					allowed = append(allowed, entry)
				}
			}
		}
	}
	usual := []struct {
		Method  forge.MergeMethod
		Allowed string
	}{}
	rest := []struct {
		Method  forge.MergeMethod
		Allowed string
	}{}
	for _, entry := range allowed {
		if settings != nil && mergeMethodNames[entry.Method] == settings.ViewerDefaultMergeMethod {
			usual = append(usual, entry)
		} else {
			rest = append(rest, entry)
		}
	}
	methods := make([]forge.MergeMethod, 0, len(allowed))
	for _, entry := range append(usual, rest...) {
		methods = append(methods, entry.Method)
	}
	return methods
}

// autoMergeOf reports how the pull request stands with GitHub's auto-merge.
func autoMergeOf(node pullRequestNodeData) *forge.ChangeRequestAutoMerge {
	request := node.AutoMergeRequest
	autoMerge := &forge.ChangeRequestAutoMerge{
		Enabled:    request != nil,
		CanEnable:  node.ViewerCanEnableAutoMerge && !node.IsMergeQueueEnabled,
		CanDisable: node.ViewerCanDisableAutoMerge,
	}
	if request != nil {
		for _, entry := range mergeMethodsOrder {
			if mergeMethodNames[entry.Method] == request.MergeMethod {
				method := entry.Method
				autoMerge.Method = &method
				break
			}
		}
		autoMerge.EnabledBy = request.EnabledBy
	}
	return autoMerge
}

// branchUpdatesOf lists the ways the base's new commits can enter the head now.
func branchUpdatesOf(node pullRequestNodeData, open bool) []forge.BranchUpdateMethod {
	if !open || !node.ViewerCanUpdateBranch || node.Mergeable == "CONFLICTING" {
		return []forge.BranchUpdateMethod{}
	}
	if node.CanBeRebased {
		return []forge.BranchUpdateMethod{forge.BranchUpdateMerge, forge.BranchUpdateRebase}
	}
	return []forge.BranchUpdateMethod{forge.BranchUpdateMerge}
}

// closingIssuesOf maps the linked issues of any repository on the host.
func closingIssuesOf(ref forge.ChangeRequestRef, issues []closingIssue) []forge.ChangeRequestIssue {
	out := make([]forge.ChangeRequestIssue, 0, len(issues))
	for _, issue := range issues {
		state := "closed"
		if issue.State == "OPEN" {
			state = "open"
		}
		out = append(out, forge.ChangeRequestIssue{
			Repository: forge.ForgeRepository{Forge: ref.Repository.Forge, Host: ref.Repository.Host,
				Owner: issue.OwnerLogin, Name: issue.RepoName},
			Number: issue.Number, Title: issue.Title, State: state, URL: issue.URL,
		})
	}
	return out
}

// changeRequestState maps GitHub's state enum.
func changeRequestState(state string) forge.ChangeRequestState {
	switch state {
	case "OPEN":
		return forge.StateOpen
	case "CLOSED":
		return forge.StateClosed
	case "MERGED":
		return forge.StateMerged
	}
	return forge.StateOpen
}

// checkRunState maps a check run's status and conclusion; GitHub enum values
// outside the documented set read as the most conservative state.
func checkRunState(status string, conclusion *string) forge.CheckState {
	if status != "COMPLETED" {
		return forge.CheckPending
	}
	if conclusion == nil {
		return forge.CheckPending
	}
	switch *conclusion {
	case "SUCCESS":
		return forge.CheckSuccess
	case "ACTION_REQUIRED", "FAILURE", "TIMED_OUT", "STARTUP_FAILURE":
		return forge.CheckFailure
	case "CANCELLED":
		return forge.CheckCancelled
	case "SKIPPED":
		return forge.CheckSkipped
	case "NEUTRAL":
		return forge.CheckNeutral
	}
	return forge.CheckPending
}

// statusContextState maps a status context's state.
func statusContextState(state string) forge.CheckState {
	switch state {
	case "SUCCESS":
		return forge.CheckSuccess
	case "FAILURE", "ERROR":
		return forge.CheckFailure
	}
	return forge.CheckPending
}

// ChecksRollup maps GitHub's StatusCheckRollup.state.
func ChecksRollup(state string) forge.ChecksRollup { return checksRollupValue(state) }

// checksRollup maps the rollup state; nil means a head commit without checks.
func checksRollup(state *string) forge.ChecksRollup {
	if state == nil {
		return forge.RollupNone
	}
	return checksRollupValue(*state)
}

func checksRollupValue(state string) forge.ChecksRollup {
	switch state {
	case "SUCCESS":
		return forge.RollupSuccess
	case "FAILURE", "ERROR":
		return forge.RollupFailure
	}
	return forge.RollupPending
}

// mergeability maps GitHub's mergeable field.
func mergeability(value string) forge.Mergeability {
	switch value {
	case "MERGEABLE":
		return forge.Mergeable
	case "CONFLICTING":
		return forge.Conflicting
	}
	return forge.Unknown
}

// reviewDecision maps GitHub's PullRequest.reviewDecision.
func reviewDecision(value *string) forge.ReviewDecision {
	if value == nil {
		return forge.DecisionNone
	}
	switch *value {
	case "APPROVED":
		return forge.DecisionApproved
	case "CHANGES_REQUESTED":
		return forge.DecisionChangesRequested
	case "REVIEW_REQUIRED":
		return forge.DecisionReviewRequired
	}
	return forge.DecisionNone
}

// actionsRunOf reads the workflow run database id from a check's rerun
// identity.
func actionsRunOf(id forge.ForgeCheckID) (int, bool) {
	text := string(id)
	const prefix = "actions:"
	if !strings.HasPrefix(text, prefix) {
		return 0, false
	}
	digits := text[len(prefix):]
	if digits == "" || len(digits) > 15 {
		return 0, false
	}
	for index := 0; index < len(digits); index++ {
		if digits[index] < '0' || digits[index] > '9' {
			return 0, false
		}
	}
	value, err := strconv.Atoi(digits)
	if err != nil {
		return 0, false
	}
	return value, true
}
