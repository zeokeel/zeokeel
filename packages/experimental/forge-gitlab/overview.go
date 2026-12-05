// Port of DSH packages/experimental/forge-gitlab/src/overview.ts.
//
// GitLab writes and reads of the merge request overview: pipeline retries,
// review requests, reviewer candidates, rebases, and automatic merges.

package forgegitlab

import (
	"context"
	"regexp"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// candidatesRead is the most accounts one candidate listing returns.
const candidatesRead = 20

// reviewersRead is how many reviewers are read before a review request; more
// than GitLab's paid tiers usually assign.
const reviewersRead = 100

// pipelinePattern matches the global id of a CI pipeline, which names the rerun
// of its jobs.
var pipelinePattern = regexp.MustCompile(`^gid://gitlab/Ci::Pipeline/([1-9][0-9]{0,17})$`)

// headMovedPattern matches the error with which `mergeRequestAccept` refuses a
// `sha` that is not the head commit; GitLab gives it no code.
var headMovedPattern = regexp.MustCompile(`(?i)merge-head is not at the anticipated SHA`)

// ReviewersQuery reads the merge request's reviewers and whether it takes more
// than one; variables `path` and `iid` are strings.
var ReviewersQuery = `query($path: ID!, $iid: String!) {
  project(fullPath: $path) { mergeRequest(iid: $iid) { allowsMultipleReviewers reviewers(first: ` + jsInt(reviewersRead) + `) { nodes { id username } } } }
}`

// SetReviewersMutation adds reviewers by username; variables `path`, `iid`, and
// `usernames` name them.
var SetReviewersMutation = `mutation($path: ID!, $iid: String!, $usernames: [String!]!) {
  mergeRequestSetReviewers(input: { projectPath: $path, iid: $iid, reviewerUsernames: $usernames, operationMode: APPEND }) { errors }
}`

// RereviewMutation asks a reviewer for another review; variables `path`, `iid`,
// and `user`, the reviewer's global id.
var RereviewMutation = `mutation($path: ID!, $iid: String!, $user: UserID!) {
  mergeRequestReviewerRereview(input: { projectPath: $path, iid: $iid, userId: $user }) { errors }
}`

// CandidatesQuery reads the accounts that match a search and the merge
// request's author; variables `path`, `iid`, and `search` are strings.
var CandidatesQuery = `query($path: ID!, $iid: String!, $search: String!) {
  project(fullPath: $path) { autocompleteUsers(search: $search) { username name avatarUrl } mergeRequest(iid: $iid) { author { username } } }
}`

// AutoMergeMutation turns on the automatic merge that waits for every merge
// check; variables `path`, `iid`, and `sha`, the head commit, are strings, and
// `squash` is a boolean.
var AutoMergeMutation = `mutation($path: ID!, $iid: String!, $sha: String!, $squash: Boolean!) {
  mergeRequestAccept(input: { projectPath: $path, iid: $iid, sha: $sha, squash: $squash, strategy: MERGE_WHEN_CHECKS_PASS }) {
    errors
  }
}`

// RerunGitLabChecks retries the head pipeline when it has failed jobs and none
// pending. GitLab retries a pipeline's failed and cancelled jobs together, so
// every job names its pipeline as its rerun; the head is read first through
// `read`, and a head other than `request.HeadSha` is refused with `stale`.
func RerunGitLabChecks(ctx context.Context, api *GitLabApi, read func() (forge.ChangeRequestSnapshot, *forge.ForgeFailure, error),
	ref forge.ChangeRequestRef, request forge.ForgeRerunRequest) (*forge.ForgeActionFailure, error) {
	snapshot, failure, err := read()
	if err != nil {
		return nil, err
	}
	if failure != nil {
		code := forge.ActionFailed
		if failure.Code == forge.FailureUnauthenticated {
			code = forge.ActionUnauthenticated
		}
		return &forge.ForgeActionFailure{Code: code, Message: failure.Message}, nil
	}
	if jsLower(snapshot.HeadSha) != jsLower(request.HeadSha) {
		return &forge.ForgeActionFailure{Code: forge.ActionStale,
			Message: "the merge request head moved from " + request.HeadSha + " to " + snapshot.HeadSha}, nil
	}
	failed := map[string]bool{}
	running := map[string]bool{}
	order := []string{}
	for _, check := range snapshot.Checks {
		if check.Rerun == nil {
			continue
		}
		match := pipelinePattern.FindStringSubmatch(string(*check.Rerun))
		if match == nil {
			continue
		}
		pipeline := match[1]
		switch check.State {
		case forge.CheckFailure:
			if !failed[pipeline] {
				failed[pipeline] = true
				order = append(order, pipeline)
			}
		case forge.CheckPending:
			running[pipeline] = true
		}
	}
	pipelines := make([]string, 0, len(order))
	for _, pipeline := range order {
		if !running[pipeline] {
			pipelines = append(pipelines, pipeline)
		}
	}
	if len(pipelines) == 0 {
		message := "No failed GitLab job of the head pipeline can be retried"
		if len(failed) > 0 {
			message = "The head pipeline still runs jobs; retry its failed jobs once they finish"
		}
		return &forge.ForgeActionFailure{Code: forge.ActionFailed, Message: message}, nil
	}
	project, err := CheckedProject(ref)
	if err != nil {
		return nil, err
	}
	for _, pipeline := range pipelines {
		retried := api.Write(ctx, ref.Repository.Host,
			[]string{"-X", "POST", "projects/" + jsEncodeURIComponent(project) + "/pipelines/" + pipeline + "/retry"}, nil)
		if retried.Err != nil {
			return nil, retried.Err
		}
		if !retried.OK {
			return retried.Failure, nil
		}
	}
	return nil, nil
}

// RequestGitLabReviews requests reviews, adding to GitLab's reviewers. Accounts
// that are not reviewers yet are added by username; a reviewer named again is
// asked for another review. GitLab has no team reviewers, and a merge request
// that takes one reviewer, as on GitLab's free tier, refuses a second before
// anything is sent.
func RequestGitLabReviews(ctx context.Context, api *GitLabApi, ref forge.ChangeRequestRef,
	request forge.ForgeReviewersRequest) (*forge.ForgeActionFailure, error) {
	if len(request.Reviewers) == 0 {
		return &forge.ForgeActionFailure{Code: forge.ActionFailed, Message: "No reviewer was named"}, nil
	}
	for _, reviewer := range request.Reviewers {
		if reviewer.Kind == forge.ReviewerTeam {
			return &forge.ForgeActionFailure{Code: forge.ActionFailed, Message: "GitLab has no team reviewers"}, nil
		}
	}
	host := ref.Repository.Host
	path, err := CheckedProject(ref)
	if err != nil {
		return nil, err
	}
	variables := map[string]any{"path": path, "iid": jsInt(ref.Number)}
	read := api.Graphql(ctx, host, ReviewersQuery, variables)
	if read.Err != nil {
		return nil, read.Err
	}
	if !read.OK {
		code := forge.ActionFailed
		if read.Failure.Code == forge.FailureUnauthenticated {
			code = forge.ActionUnauthenticated
		}
		return &forge.ForgeActionFailure{Code: code, Message: read.Failure.Message}, nil
	}
	allowsMultiple, current, mergePresent, ok := parseReviewersAnswer(read.Body)
	if !ok || !mergePresent {
		return &forge.ForgeActionFailure{Code: forge.ActionFailed, Message: "unexpected GitLab response to the reviewer read"}, nil
	}
	again := []string{}
	againSeen := map[string]bool{}
	added := []string{}
	addedSeen := map[string]bool{}
	for _, reviewer := range request.Reviewers {
		key := jsLower(reviewer.Login)
		if id, present := current[key]; present {
			if !againSeen[id] {
				againSeen[id] = true
				again = append(again, id)
			}
			continue
		}
		if !addedSeen[key] {
			addedSeen[key] = true
			added = append(added, reviewer.Login)
		}
	}
	if !allowsMultiple && len(current)+len(added) > 1 {
		return &forge.ForgeActionFailure{Code: forge.ActionFailed,
			Message: "This GitLab merge request takes one reviewer; change its reviewer on GitLab"}, nil
	}
	if len(added) > 0 {
		setVariables := map[string]any{"path": path, "iid": jsInt(ref.Number), "usernames": added}
		set := api.Mutate(ctx, host, SetReviewersMutation, setVariables, "mergeRequestSetReviewers")
		if set.Err != nil {
			return nil, set.Err
		}
		if !set.OK {
			return set.Failure, nil
		}
	}
	for _, user := range again {
		askVariables := map[string]any{"path": path, "iid": jsInt(ref.Number), "user": user}
		asked := api.Mutate(ctx, host, RereviewMutation, askVariables, "mergeRequestReviewerRereview")
		if asked.Err != nil {
			return nil, asked.Err
		}
		if !asked.OK {
			return asked.Failure, nil
		}
	}
	return nil, nil
}

// parseReviewersAnswer validates the answer to ReviewersQuery: whether the merge
// request takes more than one reviewer, the reviewers by lowercase username, and
// whether the answer names the merge request at all.
func parseReviewersAnswer(body any) (bool, map[string]string, bool, bool) {
	record, ok := asObject(body)
	if !ok {
		return false, nil, false, false
	}
	projectValue, present := record["project"]
	if !present {
		return false, nil, false, false
	}
	current := map[string]string{}
	if projectValue == nil {
		return false, current, false, true
	}
	project, ok := asObject(projectValue)
	if !ok {
		return false, nil, false, false
	}
	mergeValue, present := project["mergeRequest"]
	if !present {
		return false, nil, false, false
	}
	if mergeValue == nil {
		return false, current, false, true
	}
	merge, ok := asObject(mergeValue)
	if !ok {
		return false, nil, false, false
	}
	allowsMultiple, ok := merge.requiredBoolean("allowsMultipleReviewers")
	if !ok {
		return false, nil, false, false
	}
	reviewers, ok := merge.requiredObject("reviewers")
	if !ok {
		return false, nil, false, false
	}
	nodes, ok := reviewers.requiredArray("nodes")
	if !ok {
		return false, nil, false, false
	}
	for _, entry := range nodes {
		node, ok := asObject(entry)
		if !ok {
			return false, nil, false, false
		}
		id, ok := node.requiredString("id")
		if !ok {
			return false, nil, false, false
		}
		username, ok := node.requiredString("username")
		if !ok {
			return false, nil, false, false
		}
		current[jsLower(username)] = id
	}
	return allowsMultiple, current, true, true
}

// GitLabReviewerCandidates lists accounts a review can be requested from:
// GitLab's matches for `query` among the users who can see the project, without
// the author. GitLab suggests no reviewers on its free tier, so no account is
// marked suggested.
func GitLabReviewerCandidates(ctx context.Context, api *GitLabApi, ref forge.ChangeRequestRef, query string) ([]forge.ForgeReviewerCandidate, *forge.ForgeFailure, error) {
	host := ref.Repository.Host
	path, err := CheckedProject(ref)
	if err != nil {
		return nil, nil, err
	}
	variables := map[string]any{"path": path, "iid": jsInt(ref.Number), "search": jsTrimSpace(query)}
	read := api.Graphql(ctx, host, CandidatesQuery, variables)
	if read.Err != nil {
		return nil, nil, read.Err
	}
	if !read.OK {
		return nil, read.Failure, nil
	}
	record, ok := asObject(read.Body)
	if !ok {
		return nil, unavailable("unexpected GitLab response to the reviewer listing"), nil
	}
	projectValue, present := record["project"]
	if !present {
		return nil, unavailable("unexpected GitLab response to the reviewer listing"), nil
	}
	if projectValue == nil {
		return nil, &forge.ForgeFailure{Code: forge.FailureNotFound, Message: "project " + path + " is not visible"}, nil
	}
	project, ok := asObject(projectValue)
	if !ok {
		return nil, unavailable("unexpected GitLab response to the reviewer listing"), nil
	}
	author := ""
	mergeValue, present := project["mergeRequest"]
	if !present {
		return nil, unavailable("unexpected GitLab response to the reviewer listing"), nil
	}
	if mergeValue != nil {
		merge, ok := asObject(mergeValue)
		if !ok {
			return nil, unavailable("unexpected GitLab response to the reviewer listing"), nil
		}
		authorValue, present := merge["author"]
		if !present {
			return nil, unavailable("unexpected GitLab response to the reviewer listing"), nil
		}
		if authorValue != nil {
			authorRecord, ok := asObject(authorValue)
			if !ok {
				return nil, unavailable("unexpected GitLab response to the reviewer listing"), nil
			}
			username, ok := authorRecord.requiredString("username")
			if !ok {
				return nil, unavailable("unexpected GitLab response to the reviewer listing"), nil
			}
			author = jsLower(username)
		}
	}
	var users []any
	usersValue, present := project["autocompleteUsers"]
	if !present {
		return nil, unavailable("unexpected GitLab response to the reviewer listing"), nil
	}
	if usersValue != nil {
		users, ok = usersValue.([]any)
		if !ok {
			return nil, unavailable("unexpected GitLab response to the reviewer listing"), nil
		}
	}
	candidates := []forge.ForgeReviewerCandidate{}
	for _, entry := range users {
		user, ok := asObject(entry)
		if !ok {
			return nil, unavailable("unexpected GitLab response to the reviewer listing"), nil
		}
		username, ok := user.requiredString("username")
		if !ok {
			return nil, unavailable("unexpected GitLab response to the reviewer listing"), nil
		}
		name, ok := user.requiredString("name")
		if !ok {
			return nil, unavailable("unexpected GitLab response to the reviewer listing"), nil
		}
		avatar, ok := user.nullableString("avatarUrl")
		if !ok {
			return nil, unavailable("unexpected GitLab response to the reviewer listing"), nil
		}
		if jsLower(username) == author {
			continue
		}
		copiedName := name
		candidates = append(candidates, forge.ForgeReviewerCandidate{
			Login: username, Name: &copiedName, AvatarURL: AvatarURLOf(host, avatar), Suggested: false,
		})
	}
	if len(candidates) > candidatesRead {
		candidates = candidates[:candidatesRead]
	}
	return candidates, nil, nil
}

// UpdateGitLabBranch rebases the head branch onto the target branch. GitLab
// names no head commit in a rebase request, so the merge request is read first
// and the rebase is refused with `stale` once its head is another commit; a push
// between the read and the request is rebased too. GitLab rebases in the
// background and answers once it accepted the rebase.
func UpdateGitLabBranch(ctx context.Context, api *GitLabApi, ref forge.ChangeRequestRef,
	request forge.BranchUpdateRequest) (*forge.ForgeActionFailure, error) {
	if request.Method != forge.BranchUpdateRebase {
		return &forge.ForgeActionFailure{Code: forge.ActionFailed,
			Message: "GitLab updates a merge request branch only by rebasing it"}, nil
	}
	host := ref.Repository.Host
	path, err := MergeRequestPath(ref)
	if err != nil {
		return nil, err
	}
	read := api.Rest(ctx, host, path+"?include_rebase_in_progress=true")
	if read.Err != nil {
		return nil, read.Err
	}
	if !read.OK {
		code := forge.ActionFailed
		if read.Failure.Code == forge.FailureUnauthenticated {
			code = forge.ActionUnauthenticated
		}
		return &forge.ForgeActionFailure{Code: code, Message: read.Failure.Message}, nil
	}
	record, ok := asObject(read.Body)
	if !ok {
		return &forge.ForgeActionFailure{Code: forge.ActionFailed,
			Message: "unexpected GitLab response to the merge request read"}, nil
	}
	sha, ok := record.requiredString("sha")
	if !ok {
		return &forge.ForgeActionFailure{Code: forge.ActionFailed,
			Message: "unexpected GitLab response to the merge request read"}, nil
	}
	rebaseInProgress, ok := record.optionalBoolean("rebase_in_progress")
	if !ok {
		return &forge.ForgeActionFailure{Code: forge.ActionFailed,
			Message: "unexpected GitLab response to the merge request read"}, nil
	}
	if jsLower(sha) != jsLower(request.HeadSha) {
		return &forge.ForgeActionFailure{Code: forge.ActionStale,
			Message: "the merge request head moved from " + request.HeadSha + " to " + sha}, nil
	}
	if rebaseInProgress != nil && *rebaseInProgress {
		return &forge.ForgeActionFailure{Code: forge.ActionFailed,
			Message: "GitLab is already rebasing the merge request"}, nil
	}
	rebased := api.Write(ctx, host, []string{"-X", "PUT", path + "/rebase"}, nil)
	if rebased.Err != nil {
		return nil, rebased.Err
	}
	if rebased.OK {
		return nil, nil
	}
	return rebased.Failure, nil
}

// SetGitLabAutoMerge turns GitLab's automatic merge of a merge request on or
// off, each through one request that is never sent again. Turning it on calls
// the GraphQL `mergeRequestAccept` mutation with the strategy that waits for
// every merge check, the confirmed head as `sha`, and `squash` for the squash
// method. Turning it off posts REST `cancel_auto_merge`.
func SetGitLabAutoMerge(ctx context.Context, api *GitLabApi, ref forge.ChangeRequestRef,
	request forge.AutoMergeRequest) (*forge.ForgeActionFailure, error) {
	host := ref.Repository.Host
	path, err := MergeRequestPath(ref)
	if err != nil {
		return nil, err
	}
	if !request.Enabled {
		cancelled := api.Write(ctx, host, []string{"-X", "POST", path + "/cancel_auto_merge"}, nil)
		if cancelled.Err != nil {
			return nil, cancelled.Err
		}
		if cancelled.OK {
			return nil, nil
		}
		return cancelled.Failure, nil
	}
	checked, err := CheckedProject(ref)
	if err != nil {
		return nil, err
	}
	variables := map[string]any{
		"path": checked, "iid": jsInt(ref.Number), "sha": request.HeadSha, "squash": request.Method == forge.MergeMethodSquash,
	}
	accepted := api.Mutate(ctx, host, AutoMergeMutation, variables, "mergeRequestAccept")
	if accepted.Err != nil {
		return nil, accepted.Err
	}
	if accepted.OK {
		return nil, nil
	}
	if accepted.Failure.Code == forge.ActionFailed && headMovedPattern.MatchString(accepted.Failure.Message) {
		return &forge.ForgeActionFailure{Code: forge.ActionStale, Message: accepted.Failure.Message}, nil
	}
	return accepted.Failure, nil
}
