// Port of DSH packages/experimental/forge-github/src/overview.ts.
//
// GitHub writes and reads of the change request overview: review requests,
// reviewer candidates, branch updates, and auto-merge.

package forgegithub

import (
	"context"
	"strings"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// requestReviewsMutation adds review requests from users and teams by node id.
const requestReviewsMutation = `mutation($input: RequestReviewsInput!) {
  requestReviews(input: $input) { clientMutationId }
}`

// requestBotReviewsMutation adds review requests from bots by login.
const requestBotReviewsMutation = `mutation($input: RequestReviewsByLoginInput!) {
  requestReviewsByLogin(input: $input) { clientMutationId }
}`

// updateBranchMutation merges or rebases the base branch into the head branch.
const updateBranchMutation = `mutation($input: UpdatePullRequestBranchInput!) {
  updatePullRequestBranch(input: $input) { clientMutationId }
}`

// enableAutoMergeMutation turns auto-merge on with a merge method for an
// expected head.
const enableAutoMergeMutation = `mutation($input: EnablePullRequestAutoMergeInput!) {
  enablePullRequestAutoMerge(input: $input) { clientMutationId }
}`

// disableAutoMergeMutation turns auto-merge off.
const disableAutoMergeMutation = `mutation($input: DisablePullRequestAutoMergeInput!) {
  disablePullRequestAutoMerge(input: $input) { clientMutationId }
}`

// candidateCount is the most accounts one candidate listing returns.
const candidateCount = 20

// candidatesQuery reads the accounts that can review and GitHub's suggestions.
const candidatesQuery = `query($owner: String!, $name: String!, $number: Int!, $search: String!) {
  repository(owner: $owner, name: $name) {
    assignableUsers(first: ` + "20" + `, query: $search) { nodes { login name avatarUrl } }
    pullRequest(number: $number) { author { login } suggestedReviewers { reviewer { login name avatarUrl } } }
  }
}`

// teamOf splits a team reviewer named `organization/slug`.
func teamOf(login string) (string, string, bool) {
	parts := strings.Split(login, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// requestGitHubReviews requests reviews, adding to the requests GitHub holds.
func requestGitHubReviews(read GraphqlReader, write GraphqlWriter, ref forge.ChangeRequestRef, request forge.ForgeReviewersRequest, signal context.Context) (*forge.ForgeActionFailure, error) {
	if len(request.Reviewers) == 0 {
		return &forge.ForgeActionFailure{Code: forge.ActionFailed, Message: "No reviewer was named"}, nil
	}
	logins := func(kind forge.ReviewerKind) []string {
		out := []string{}
		for _, reviewer := range request.Reviewers {
			if reviewer.Kind == kind {
				out = append(out, reviewer.Login)
			}
		}
		return out
	}
	users := logins(forge.ReviewerUser)
	teams := [][2]string{}
	for _, login := range logins(forge.ReviewerTeam) {
		organization, slug, ok := teamOf(login)
		if !ok {
			return &forge.ForgeActionFailure{Code: forge.ActionFailed,
				Message: "Team " + jsonQuote(login) + " is not named organization/slug"}, nil
		}
		teams = append(teams, [2]string{organization, slug})
	}
	bots := []string{}
	for _, login := range logins(forge.ReviewerBot) {
		if strings.HasSuffix(login, "[bot]") {
			bots = append(bots, login)
		} else {
			bots = append(bots, login+"[bot]")
		}
	}
	id, failure, err := pullRequestNode(read, ref, nil, signal)
	if err != nil {
		return nil, err
	}
	if failure != nil {
		return failure, nil
	}
	host := ref.Repository.Host
	if len(users) > 0 || len(teams) > 0 {
		userIDs, teamIDs, failure, err := reviewerIDs(read, host, users, teams, signal)
		if err != nil {
			return nil, err
		}
		if failure != nil {
			return failure, nil
		}
		input := newOrderedObject().Set("pullRequestId", id).Set("union", true)
		if len(userIDs) > 0 {
			input.Set("userIds", userIDs)
		}
		if len(teamIDs) > 0 {
			input.Set("teamIds", teamIDs)
		}
		failure, err = write(signal, host, GraphqlMutation{Query: requestReviewsMutation, Field: "requestReviews",
			Variables: newOrderedObject().Set("input", input)})
		if err != nil {
			return nil, err
		}
		if failure != nil {
			return failure, nil
		}
	}
	if len(bots) == 0 {
		return nil, nil
	}
	return write(signal, host, GraphqlMutation{Query: requestBotReviewsMutation, Field: "requestReviewsByLogin",
		Variables: newOrderedObject().Set("input", newOrderedObject().
			Set("pullRequestId", id).Set("union", true).Set("botLogins", bots))})
}

// reviewerIDs resolves user logins and team slugs to node ids with one aliased
// query whose names are variables.
func reviewerIDs(read GraphqlReader, host string, users []string, teams [][2]string, signal context.Context) ([]string, []string, *forge.ForgeActionFailure, error) {
	declarations := []string{}
	for index := range users {
		declarations = append(declarations, "$u"+itoa(index)+": String!")
	}
	for index := range teams {
		declarations = append(declarations, "$o"+itoa(index)+": String!", "$t"+itoa(index)+": String!")
	}
	fields := []string{}
	for index := range users {
		fields = append(fields, "u"+itoa(index)+": user(login: $u"+itoa(index)+") { id }")
	}
	for index := range teams {
		fields = append(fields, "t"+itoa(index)+": organization(login: $o"+itoa(index)+") { team(slug: $t"+itoa(index)+") { id } }")
	}
	query := "query(" + strings.Join(declarations, ", ") + ") { " + strings.Join(fields, " ") + " }"
	args := []string{"api", "graphql", "--hostname", host, "-f", "query=" + query}
	for index, login := range users {
		args = append(args, "-f", "u"+itoa(index)+"="+login)
	}
	for index, team := range teams {
		args = append(args, "-f", "o"+itoa(index)+"="+team[0], "-f", "t"+itoa(index)+"="+team[1])
	}
	body, failure, readErr := read(signal, args)
	if readErr != nil {
		return nil, nil, nil, readErr
	}
	if failure != nil {
		code := forge.ActionFailed
		if failure.Code == forge.FailureUnauthenticated {
			code = forge.ActionUnauthenticated
		}
		return nil, nil, &forge.ForgeActionFailure{Code: code, Message: failure.Message}, nil
	}
	data, ok := asObject(body)
	if !ok {
		return nil, nil, &forge.ForgeActionFailure{Code: forge.ActionFailed,
			Message: "unexpected GitHub response to the reviewer lookup"}, nil
	}
	dataValue, ok := asObject(data["data"])
	if !ok {
		return nil, nil, &forge.ForgeActionFailure{Code: forge.ActionFailed,
			Message: "unexpected GitHub response to the reviewer lookup"}, nil
	}
	userIDs := []string{}
	for index, login := range users {
		node, ok := asObject(dataValue["u"+itoa(index)])
		if !ok {
			return nil, nil, &forge.ForgeActionFailure{Code: forge.ActionFailed,
				Message: "GitHub has no user " + login}, nil
		}
		id, ok := asString(node["id"])
		if !ok {
			return nil, nil, &forge.ForgeActionFailure{Code: forge.ActionFailed,
				Message: "GitHub has no user " + login}, nil
		}
		userIDs = append(userIDs, id)
	}
	teamIDs := []string{}
	for index, team := range teams {
		node, ok := asObject(dataValue["t"+itoa(index)])
		if !ok {
			return nil, nil, &forge.ForgeActionFailure{Code: forge.ActionFailed,
				Message: "GitHub shows the signed-in user no team " + team[0] + "/" + team[1]}, nil
		}
		inner, ok := asObject(node["team"])
		if !ok {
			return nil, nil, &forge.ForgeActionFailure{Code: forge.ActionFailed,
				Message: "GitHub shows the signed-in user no team " + team[0] + "/" + team[1]}, nil
		}
		id, ok := asString(inner["id"])
		if !ok {
			return nil, nil, &forge.ForgeActionFailure{Code: forge.ActionFailed,
				Message: "GitHub shows the signed-in user no team " + team[0] + "/" + team[1]}, nil
		}
		teamIDs = append(teamIDs, id)
	}
	return userIDs, teamIDs, nil, nil
}

// updateGitHubBranch updates the head branch with updatePullRequestBranch.
func updateGitHubBranch(read GraphqlReader, write GraphqlWriter, ref forge.ChangeRequestRef, request forge.BranchUpdateRequest, signal context.Context) (*forge.ForgeActionFailure, error) {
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
	method := "MERGE"
	if request.Method == forge.BranchUpdateRebase {
		method = "REBASE"
	}
	return write(signal, ref.Repository.Host, GraphqlMutation{Query: updateBranchMutation, Field: "updatePullRequestBranch",
		Variables: newOrderedObject().Set("input", newOrderedObject().
			Set("pullRequestId", id).Set("expectedHeadOid", request.HeadSha).Set("updateMethod", method))})
}

// setGitHubAutoMerge turns a pull request's auto-merge on or off.
func setGitHubAutoMerge(read GraphqlReader, write GraphqlWriter, ref forge.ChangeRequestRef, request forge.AutoMergeRequest, signal context.Context) (*forge.ForgeActionFailure, error) {
	host := ref.Repository.Host
	if !request.Enabled {
		id, failure, err := pullRequestNode(read, ref, nil, signal)
		if err != nil {
			return nil, err
		}
		if failure != nil {
			return failure, nil
		}
		return write(signal, host, GraphqlMutation{Query: disableAutoMergeMutation, Field: "disablePullRequestAutoMerge",
			Variables: newOrderedObject().Set("input", newOrderedObject().Set("pullRequestId", id))})
	}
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
	method := mergeMethodNames[request.Method]
	failure, err = write(signal, host, GraphqlMutation{Query: enableAutoMergeMutation, Field: "enablePullRequestAutoMerge",
		Variables: newOrderedObject().Set("input", newOrderedObject().Set("pullRequestId", id).
			Set("mergeMethod", method).Set("expectedHeadOid", request.HeadSha))})
	if err != nil {
		return nil, err
	}
	if failure == nil || failure.Code != forge.ActionFailed {
		return failure, nil
	}
	moved, afterFailure, movedErr := pullRequestNode(read, ref, &request.HeadSha, signal)
	if movedErr != nil {
		return nil, movedErr
	}
	if afterFailure != nil && afterFailure.Code == forge.ActionStale {
		return afterFailure, nil
	}
	_ = moved
	return failure, nil
}

// gitHubReviewerCandidates lists accounts a review can be requested from.
func gitHubReviewerCandidates(read GraphqlReader, ref forge.ChangeRequestRef, query string, signal context.Context) ([]forge.ForgeReviewerCandidate, *forge.ForgeFailure, error) {
	repository, err := CheckedRepository(ref)
	if err != nil {
		return nil, nil, err
	}
	search := strings.TrimSpace(query)
	body, failure, readErr := read(signal, []string{"api", "graphql", "--hostname", repository.Host,
		"-f", "query=" + candidatesQuery, "-f", "owner=" + repository.Owner, "-f", "name=" + repository.Name,
		"-F", "number=" + itoa(ref.Number), "-f", "search=" + search})
	if readErr != nil {
		return nil, nil, readErr
	}
	if failure != nil {
		return nil, failure, nil
	}
	listing, ok := decodeCandidates(body)
	if !ok {
		return nil, &forge.ForgeFailure{Code: forge.FailureUnavailable,
			Message: "unexpected GitHub response to the reviewer listing"}, nil
	}
	if !listing.Visible {
		return nil, &forge.ForgeFailure{Code: forge.FailureNotFound,
			Message: "repository " + repository.Owner + "/" + repository.Name + " is not visible"}, nil
	}
	author := ""
	if listing.Author != nil {
		author = strings.ToLower(*listing.Author)
	}
	type entry struct {
		Login     string
		Name      *string
		AvatarURL *string
		Suggested bool
	}
	listed := []entry{}
	seen := map[string]bool{}
	add := func(candidate candidateAccount, suggested bool) {
		key := strings.ToLower(candidate.Login)
		if key == author || seen[key] {
			return
		}
		seen[key] = true
		listed = append(listed, entry{Login: candidate.Login, Name: candidate.Name,
			AvatarURL: candidate.AvatarURL, Suggested: suggested})
	}
	if search == "" && listing.HasPull {
		for _, suggestion := range listing.Suggested {
			add(suggestion, true)
		}
	}
	for _, user := range listing.Assignable {
		add(user, false)
	}
	if len(listed) > candidateCount {
		listed = listed[:candidateCount]
	}
	out := make([]forge.ForgeReviewerCandidate, 0, len(listed))
	for _, candidate := range listed {
		out = append(out, forge.ForgeReviewerCandidate{Login: candidate.Login, Name: candidate.Name,
			AvatarURL: candidate.AvatarURL, Suggested: candidate.Suggested})
	}
	return out, nil, nil
}

// candidateAccount is one account of the candidate listing.
type candidateAccount struct {
	Login     string
	Name      *string
	AvatarURL *string
}

// candidateListing is a validated candidatesQuery answer.
type candidateListing struct {
	Visible    bool
	Assignable []candidateAccount
	Author     *string
	HasPull    bool
	Suggested  []candidateAccount
}

// decodeAccount validates `{ login, name, avatarUrl }`.
func decodeAccount(value any) (candidateAccount, bool) {
	object, ok := asObject(value)
	if !ok {
		return candidateAccount{}, false
	}
	account := candidateAccount{}
	if account.Login, ok = asString(object["login"]); !ok {
		return candidateAccount{}, false
	}
	name := nullableString(object, "name")
	if name.bad {
		return candidateAccount{}, false
	}
	account.Name = name.value
	avatar := nullableString(object, "avatarUrl")
	if avatar.bad {
		return candidateAccount{}, false
	}
	account.AvatarURL = avatar.value
	return account, true
}

// decodeCandidates validates candidatesQuery's answer.
func decodeCandidates(body any) (candidateListing, bool) {
	object, ok := asObject(body)
	if !ok {
		return candidateListing{}, false
	}
	data, ok := asObject(object["data"])
	if !ok {
		return candidateListing{}, false
	}
	rawRepository, exists := data["repository"]
	if !exists {
		return candidateListing{}, false
	}
	if rawRepository == nil {
		return candidateListing{}, true
	}
	repository, ok := asObject(rawRepository)
	if !ok {
		return candidateListing{}, false
	}
	result := candidateListing{Visible: true}
	assignable, ok := asObject(repository["assignableUsers"])
	if !ok {
		return candidateListing{}, false
	}
	rawUsers, ok := asArray(assignable["nodes"])
	if !ok {
		return candidateListing{}, false
	}
	for _, raw := range rawUsers {
		account, ok := decodeAccount(raw)
		if !ok {
			return candidateListing{}, false
		}
		result.Assignable = append(result.Assignable, account)
	}
	if rawPull, exists := repository["pullRequest"]; exists && rawPull != nil {
		pull, ok := asObject(rawPull)
		if !ok {
			return candidateListing{}, false
		}
		result.HasPull = true
		if rawAuthor, exists := pull["author"]; exists && rawAuthor != nil {
			author, ok := asObject(rawAuthor)
			if !ok {
				return candidateListing{}, false
			}
			login, ok := asString(author["login"])
			if !ok {
				return candidateListing{}, false
			}
			result.Author = &login
		} else if !exists {
			return candidateListing{}, false
		}
		rawSuggestions, ok := asArray(pull["suggestedReviewers"])
		if !ok {
			return candidateListing{}, false
		}
		for _, raw := range rawSuggestions {
			suggestion, ok := asObject(raw)
			if !ok {
				return candidateListing{}, false
			}
			account, ok := decodeAccount(suggestion["reviewer"])
			if !ok {
				return candidateListing{}, false
			}
			result.Suggested = append(result.Suggested, account)
		}
	} else if !exists {
		return candidateListing{}, false
	}
	return result, true
}
