// Port of DSH packages/experimental/forge-github/src/provider.ts.
//
// GitHub implementation of the forge provider contract.

package forgegithub

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

var (
	// authenticationPattern matches GitHub's wording of a rejected credential.
	authenticationPattern = regexp.MustCompile(`(?i)gh auth login|authentication|bad credentials|HTTP 401`)
	// rateLimitPattern matches GitHub's wording of a primary or secondary rate
	// limit refusal.
	rateLimitPattern = regexp.MustCompile(`(?i)\brate limit\b`)
	// httpStatusPattern matches the status code `gh api` appends to the
	// message of a failed request.
	httpStatusPattern = regexp.MustCompile(`\(HTTP (\d{3})\)`)
	// tooLargePattern matches GitHub's error code for an answer over its size
	// limits.
	tooLargePattern = regexp.MustCompile(`\btoo_large\b`)
	// pullRequestNotFoundPattern matches GitHub's GraphQL wording for a pull
	// request that does not exist.
	pullRequestNotFoundPattern = regexp.MustCompile(`(?i)could not resolve to a pullrequest`)
)

// tooManyRequests is the HTTP status GitHub answers when a client sends
// requests too quickly.
const tooManyRequests = "429"

// notAcceptable is the HTTP status GitHub answers when it refuses to render a
// diff over its limits.
const notAcceptable = "406"

// GitHubLimits are bounds on what one read retains or counts, and on the pull
// requests one status query reads.
type GitHubLimits struct {
	MaxOutputBytes    int
	MaxReviewThreads  int
	SnapshotBatchSize int
	BriefBatchSize    int
	MaxCommits        int
	MaxViewedFiles    int
	MaxViewerItems    int
}

// GitHubProvider reads GitHub and GitHub Enterprise pull requests through a
// `gh` runner.
type GitHubProvider struct {
	gh     GhRunner
	hosts  []string
	served map[string]bool
	limits GitHubLimits
	viewer forge.ForgeViewerCapability
}

// NewGitHubProvider builds the provider for hosts and limits.
func NewGitHubProvider(gh GhRunner, hosts []string, limits GitHubLimits) *GitHubProvider {
	unique := []string{}
	seen := map[string]bool{}
	for _, host := range hosts {
		lower := strings.ToLower(host)
		if seen[lower] {
			continue
		}
		seen[lower] = true
		unique = append(unique, lower)
	}
	return &GitHubProvider{gh: gh, hosts: unique, served: seen, limits: limits,
		viewer: forge.ForgeViewerCapability{Hosts: unique, Filters: ViewerFilters, MaxItems: limits.MaxViewerItems}}
}

// Forge implements forge.Provider.
func (*GitHubProvider) Forge() string { return "github" }

// Hosts implements forge.Provider.
func (p *GitHubProvider) Hosts() []string { return append([]string{}, p.hosts...) }

// Label implements forge.Provider.
func (*GitHubProvider) Label() string { return "GitHub" }

// ChangeRequestNoun implements forge.Provider.
func (*GitHubProvider) ChangeRequestNoun() forge.ChangeRequestNoun { return forge.NounPullRequest }

// MapRemote implements forge.Provider.
func (p *GitHubProvider) MapRemote(url string) (forge.ForgeRepository, bool) {
	location, ok := ParseRemoteURL(url)
	if !ok || !p.served[location.Host] {
		return forge.ForgeRepository{}, false
	}
	return forge.ForgeRepository{Forge: "github", Host: location.Host, Owner: location.Owner, Name: location.Name}, true
}

// ChangeRequestFromURL implements forge.Provider.
func (p *GitHubProvider) ChangeRequestFromURL(url string) (forge.ChangeRequestRef, bool) {
	parsed, ok := ParsePullRequestURL(url)
	if !ok || !p.served[parsed.Host] {
		return forge.ChangeRequestRef{}, false
	}
	return forge.ChangeRequestRef{Repository: forge.ForgeRepository{Forge: "github", Host: parsed.Host,
		Owner: parsed.Owner, Name: parsed.Name}, Number: parsed.Number}, true
}

// ChangeRequestURL implements forge.Provider.
func (p *GitHubProvider) ChangeRequestURL(ref forge.ChangeRequestRef) string {
	return "https://" + ref.Repository.Host + "/" + ref.Repository.Owner + "/" + ref.Repository.Name + "/pull/" + itoa(ref.Number)
}

// SnapshotBatchSize implements forge.SnapshotBatcher.
func (p *GitHubProvider) SnapshotBatchSize() (int, bool) { return p.limits.SnapshotBatchSize, true }

// BriefBatchSize implements forge.BriefBatcher.
func (p *GitHubProvider) BriefBatchSize() (int, bool) { return p.limits.BriefBatchSize, true }

// ViewerCapability implements forge.ViewerLister.
func (p *GitHubProvider) ViewerCapability() forge.ForgeViewerCapability { return p.viewer }

// Fetch reads snapshots through GraphQL, at most snapshotBatchSize pull
// requests of one host per query, one query after another.
func (p *GitHubProvider) Fetch(signal context.Context, refs []forge.ChangeRequestRef) (map[forge.ChangeRequestKey]forge.Result[forge.ChangeRequestSnapshot], error) {
	results := map[forge.ChangeRequestKey]forge.Result[forge.ChangeRequestSnapshot]{}
	groups, err := p.statusGroups(refs, p.limits.SnapshotBatchSize, func(ref forge.ChangeRequestRef, failure *forge.ForgeFailure) {
		results[forge.ChangeRequestKeyOf(ref)] = forge.Failed[forge.ChangeRequestSnapshot](*failure)
	})
	if err != nil {
		return nil, err
	}
	type builtQuery struct {
		Host  string
		Query SnapshotQuery
	}
	queries := make([]builtQuery, 0, len(groups))
	for _, group := range groups {
		query, err := SnapshotQueryOf(group.Refs, p.limits.MaxReviewThreads)
		if err != nil {
			return nil, err
		}
		queries = append(queries, builtQuery{Host: group.Host, Query: query})
	}
	for _, query := range queries {
		values, err := p.fetchSnapshots(query.Host, query.Query, signal, false)
		if err != nil {
			return nil, err
		}
		for key, result := range values {
			results[key] = result
		}
	}
	return results, nil
}

// FetchBriefs reads briefs through GraphQL, at most briefBatchSize pull
// requests of one host per query.
func (p *GitHubProvider) FetchBriefs(signal context.Context, refs []forge.ChangeRequestRef) (map[forge.ChangeRequestKey]forge.Result[forge.ChangeRequestBrief], error) {
	results := map[forge.ChangeRequestKey]forge.Result[forge.ChangeRequestBrief]{}
	groups, err := p.statusGroups(refs, p.limits.BriefBatchSize, func(ref forge.ChangeRequestRef, failure *forge.ForgeFailure) {
		results[forge.ChangeRequestKeyOf(ref)] = forge.Failed[forge.ChangeRequestBrief](*failure)
	})
	if err != nil {
		return nil, err
	}
	type builtQuery struct {
		Host  string
		Query StatusQuery
	}
	queries := make([]builtQuery, 0, len(groups))
	for _, group := range groups {
		query, err := BriefQuery(group.Refs)
		if err != nil {
			return nil, err
		}
		queries = append(queries, builtQuery{Host: group.Host, Query: query})
	}
	for _, query := range queries {
		output, failure, err := p.statusOutput(query.Host, []string{"-f", "query=" + query.Query.Document}, signal)
		if err != nil {
			return nil, err
		}
		var briefs map[forge.ChangeRequestKey]forge.Result[forge.ChangeRequestBrief]
		if failure == nil {
			body, _ := parseJSON(output.Stdout)
			if HasGraphqlFields(body) {
				briefs = mapBriefResponse(body, query.Query)
			} else {
				responseValue := responseFailure(output, body)
				failure = &responseValue
			}
		}
		if failure != nil {
			briefs = failAllBriefs(query.Query, *failure)
		}
		for key, result := range briefs {
			results[key] = result
		}
	}
	return results, nil
}

// FetchChecks reads complete check details on demand.
func (p *GitHubProvider) FetchChecks(signal context.Context, ref forge.ChangeRequestRef) forge.Result[forge.ChangeRequestSnapshot] {
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return forge.Failed[forge.ChangeRequestSnapshot](*failure)
	}
	query, err := SnapshotQueryOf([]forge.ChangeRequestRef{ref}, p.limits.MaxReviewThreads)
	if err != nil {
		return forge.Failed[forge.ChangeRequestSnapshot](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	values, err := p.fetchSnapshots(ref.Repository.Host, query, signal, true)
	if err != nil {
		return forge.Failed[forge.ChangeRequestSnapshot](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	for _, result := range values {
		return result
	}
	return forge.Failed[forge.ChangeRequestSnapshot](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitHub response"})
}

// FindByHead finds open change requests whose head is branch.
func (p *GitHubProvider) FindByHead(signal context.Context, repository forge.ForgeRepository, branch string) ([]forge.ChangeRequestRef, error) {
	if failure := p.hostFailure(repository.Host); failure != nil {
		return nil, errors.New(failure.Message)
	}
	output, failure, err := p.statusOutput(repository.Host, []string{"-f", "query=" + headQuery,
		"-f", "owner=" + repository.Owner, "-f", "name=" + repository.Name, "-f", "branch=" + branch}, signal)
	if err != nil {
		return nil, err
	}
	if failure != nil {
		return nil, fmt.Errorf("forge-github: head branch lookup failed: %s", failure.Message)
	}
	body, _ := parseJSON(output.Stdout)
	if !HasGraphqlFields(body) {
		return nil, fmt.Errorf("forge-github: head branch lookup failed: %s", responseFailure(output, body).Message)
	}
	return MapHeadResponse(body, repository, branch)
}

// Readiness reports whether the provider can reach host with current
// credentials.
func (p *GitHubProvider) Readiness(signal context.Context, host string) (forge.ForgeReadiness, error) {
	if failure := p.hostFailure(host); failure != nil {
		message := failure.Message
		return forge.ForgeReadiness{State: forge.ReadinessUnavailable, Message: &message}, nil
	}
	output, err := p.gh(signal, []string{"auth", "status", "--hostname", host}, nil)
	if err != nil {
		var unavailable *GhUnavailableError
		if asUnavailable(err, &unavailable) {
			message := err.Error()
			return forge.ForgeReadiness{State: forge.ReadinessUnavailable, Message: &message}, nil
		}
		return forge.ForgeReadiness{}, err
	}
	if output.ExitCode == 0 {
		return forge.ForgeReadiness{State: forge.ReadinessReady}, nil
	}
	message := firstLine(output.Stderr)
	if message == nil {
		message = firstLine(output.Stdout)
	}
	if message == nil {
		fallback := "gh is not signed in to " + host
		message = &fallback
	}
	return forge.ForgeReadiness{State: forge.ReadinessUnauthenticated, Message: message,
		SignIn: &forge.SignInCommand{Command: "gh auth login --hostname " + host}}, nil
}

// MarkReady marks a draft pull request ready for review.
func (p *GitHubProvider) MarkReady(signal context.Context, ref forge.ChangeRequestRef) (*forge.ForgeActionFailure, error) {
	repository, err := CheckedRepository(ref)
	if err != nil {
		return nil, err
	}
	if failure := p.hostFailure(repository.Host); failure != nil {
		return &forge.ForgeActionFailure{Code: forge.ActionFailed, Message: failure.Message}, nil
	}
	return p.act(signal, []string{"pr", "ready", itoa(ref.Number), "--repo",
		repository.Host + "/" + repository.Owner + "/" + repository.Name})
}

// Merge merges a pull request through the REST merge endpoint with the
// expected head commit.
func (p *GitHubProvider) Merge(signal context.Context, ref forge.ChangeRequestRef, request forge.MergeRequest) (*forge.ForgeActionFailure, error) {
	repository, err := CheckedRepository(ref)
	if err != nil {
		return nil, err
	}
	if failure := p.hostFailure(repository.Host); failure != nil {
		return &forge.ForgeActionFailure{Code: forge.ActionFailed, Message: failure.Message}, nil
	}
	if !IsCommit(request.HeadSha) {
		return nil, invalidHeadCommitError(request.HeadSha)
	}
	return p.act(signal, []string{"api", "--hostname", repository.Host, "--method", "PUT",
		"repos/" + repository.Owner + "/" + repository.Name + "/pulls/" + itoa(ref.Number) + "/merge",
		"-f", "merge_method=" + string(request.Method), "-f", "sha=" + request.HeadSha})
}

// Diff reads the changes at headSha as one unified patch.
func (p *GitHubProvider) Diff(signal context.Context, ref forge.ChangeRequestRef, headSha string, base *string) forge.Result[string] {
	repository, err := CheckedRepository(ref)
	if err != nil {
		return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure := p.hostFailure(repository.Host); failure != nil {
		return forge.Failed[string](*failure)
	}
	if !IsCommit(headSha) {
		return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: invalidHeadCommitError(headSha).Error()})
	}
	if base != nil && !IsCommit(*base) {
		return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: invalidBaseCommitError(*base).Error()})
	}
	compare := func(from string, operation context.Context) forge.Result[string] {
		patch, failure, err := readComparison(func(ctx context.Context, args []string) (string, *forge.ForgeFailure, error) {
			return p.read(ctx, args)
		}, repository, from, headSha, operation)
		if err != nil {
			return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
		}
		if failure != nil {
			return forge.Failed[string](*failure)
		}
		return forge.Read(patch)
	}
	var speculation *string
	var earlyDone chan struct{}
	var earlyResult forge.Result[string]
	var earlyCancel context.CancelFunc
	if base != nil {
		speculation = base
		speculationContext, cancel := context.WithCancel(signal)
		earlyCancel = cancel
		earlyDone = make(chan struct{})
		go func() {
			defer close(earlyDone)
			earlyResult = compare(*speculation, speculationContext)
		}()
	}
	discarded := false
	discard := func() {
		if discarded {
			return
		}
		discarded = true
		if earlyCancel != nil {
			earlyCancel()
		}
		if earlyDone != nil {
			<-earlyDone
		}
	}
	defer discard()
	output, failure, err := p.read(signal, []string{"api", "graphql", "--hostname", repository.Host,
		"-f", "query=" + pullRequestCommitsQuery, "-f", "owner=" + repository.Owner,
		"-f", "name=" + repository.Name, "-F", "number=" + itoa(ref.Number)})
	if err != nil {
		return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure != nil {
		return forge.Failed[string](*failure)
	}
	body, _ := parseJSON(output)
	commits, ok := MapPullRequestCommitsResponse(body)
	if !ok {
		return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureUnavailable,
			Message: "unexpected GitHub response to the pull request commit read"})
	}
	if !strings.EqualFold(commits.Head, headSha) {
		return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureStale,
			Message: "the pull request head moved from " + headSha + " to " + commits.Head})
	}
	if speculation != nil && strings.EqualFold(*speculation, commits.Base) {
		<-earlyDone
		return earlyResult
	}
	discard()
	return compare(commits.Base, signal)
}

// FileText reads the text of path at commit through the contents API in its
// raw form.
func (p *GitHubProvider) FileText(signal context.Context, ref forge.ChangeRequestRef, commit, path string) forge.Result[string] {
	repository, err := CheckedRepository(ref)
	if err != nil {
		return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure := p.hostFailure(repository.Host); failure != nil {
		return forge.Failed[string](*failure)
	}
	if !IsCommit(commit) {
		return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: invalidCommitError(commit).Error()})
	}
	text, failure, err := p.read(signal, []string{"api", "--hostname", repository.Host,
		"-H", "Accept: application/vnd.github.raw+json",
		"repos/" + repository.Owner + "/" + repository.Name + "/contents/" + encodedPath(path) + "?ref=" + commit})
	if err != nil {
		return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure != nil {
		return forge.Failed[string](*failure)
	}
	return forge.Read(text)
}

// FileURL builds the web page of path at commit.
func (p *GitHubProvider) FileURL(ref forge.ChangeRequestRef, commit, path string) string {
	return "https://" + ref.Repository.Host + "/" + ref.Repository.Owner + "/" + ref.Repository.Name +
		"/blob/" + commit + "/" + encodedPath(path)
}

// Commits lists the pull request's commits through GraphQL.
func (p *GitHubProvider) Commits(signal context.Context, ref forge.ChangeRequestRef) forge.Result[forge.ForgeCommitList] {
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return forge.Failed[forge.ForgeCommitList](*failure)
	}
	list, failure, err := listCommits(p.graphql, ref, p.limits.MaxCommits, signal)
	if err != nil {
		return forge.Failed[forge.ForgeCommitList](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure != nil {
		return forge.Failed[forge.ForgeCommitList](*failure)
	}
	return forge.Read(list)
}

// Compare reads the changes between two commits through the compare API in its
// diff form.
func (p *GitHubProvider) Compare(signal context.Context, ref forge.ChangeRequestRef, base, head string) forge.Result[string] {
	if _, err := CheckedRepository(ref); err != nil {
		return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return forge.Failed[string](*failure)
	}
	patch, failure, err := readComparison(func(ctx context.Context, args []string) (string, *forge.ForgeFailure, error) {
		return p.read(ctx, args)
	}, ref.Repository, base, head, signal)
	if err != nil {
		return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure != nil {
		return forge.Failed[string](*failure)
	}
	return forge.Read(patch)
}

// MergeBase finds the merge base through the compare API.
func (p *GitHubProvider) MergeBase(signal context.Context, ref forge.ChangeRequestRef, base, head string) forge.Result[string] {
	repository, err := CheckedRepository(ref)
	if err != nil {
		return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure := p.hostFailure(repository.Host); failure != nil {
		return forge.Failed[string](*failure)
	}
	for _, commit := range []string{base, head} {
		if !IsCommit(commit) {
			return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: invalidCommitError(commit).Error()})
		}
	}
	output, failure, err := p.read(signal, []string{"api", "--hostname", repository.Host, "--jq", ".merge_base_commit.sha",
		"repos/" + repository.Owner + "/" + repository.Name + "/compare/" + base + "..." + head + "?page=2&per_page=1"})
	if err != nil {
		return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure != nil {
		return forge.Failed[string](*failure)
	}
	commit := strings.ToLower(strings.TrimSpace(output))
	if !IsCommit(commit) {
		return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureUnavailable,
			Message: "unexpected GitHub response to the merge base read"})
	}
	return forge.Read(commit)
}

// ViewedFiles reads the viewer's viewed marks through GraphQL.
func (p *GitHubProvider) ViewedFiles(signal context.Context, ref forge.ChangeRequestRef, headSha string) forge.Result[forge.ForgeViewedFiles] {
	if _, err := CheckedRepository(ref); err != nil {
		return forge.Failed[forge.ForgeViewedFiles](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return forge.Failed[forge.ForgeViewedFiles](*failure)
	}
	value, failure, err := readViewed(p.graphql, ref, headSha, p.limits.MaxViewedFiles, signal)
	if err != nil {
		return forge.Failed[forge.ForgeViewedFiles](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure != nil {
		return forge.Failed[forge.ForgeViewedFiles](*failure)
	}
	return forge.Read(value)
}

// SetViewed sets or clears the viewer's mark after confirming the head.
func (p *GitHubProvider) SetViewed(signal context.Context, ref forge.ChangeRequestRef, request forge.ForgeViewedRequest) (*forge.ForgeActionFailure, error) {
	if _, err := CheckedRepository(ref); err != nil {
		return nil, err
	}
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return &forge.ForgeActionFailure{Code: forge.ActionFailed, Message: failure.Message}, nil
	}
	return writeViewed(p.graphql, p.mutate, ref, request, signal)
}

// RerunChecks reruns every finished workflow run with a failed GitHub Actions
// job on the head commit.
func (p *GitHubProvider) RerunChecks(signal context.Context, ref forge.ChangeRequestRef, request forge.ForgeRerunRequest) (*forge.ForgeActionFailure, error) {
	repository, err := CheckedRepository(ref)
	if err != nil {
		return nil, err
	}
	if failure := p.hostFailure(repository.Host); failure != nil {
		return &forge.ForgeActionFailure{Code: forge.ActionFailed, Message: failure.Message}, nil
	}
	if !IsCommit(request.HeadSha) {
		return nil, invalidHeadCommitError(request.HeadSha)
	}
	snapshot := p.FetchChecks(signal, ref)
	if snapshot.Failure != nil {
		code := forge.ActionFailed
		if snapshot.Failure.Code == forge.FailureUnauthenticated {
			code = forge.ActionUnauthenticated
		}
		return &forge.ForgeActionFailure{Code: code, Message: snapshot.Failure.Message}, nil
	}
	if !strings.EqualFold(snapshot.Value.HeadSha, request.HeadSha) {
		return &forge.ForgeActionFailure{Code: forge.ActionStale,
			Message: "the pull request head moved from " + request.HeadSha + " to " + snapshot.Value.HeadSha}, nil
	}
	endpoint := "repos/" + repository.Owner + "/" + repository.Name + "/actions"
	failed := map[int]bool{}
	running := map[int]bool{}
	order := []int{}
	for _, check := range snapshot.Value.Checks {
		if check.Rerun == nil {
			continue
		}
		run, ok := actionsRunOf(*check.Rerun)
		if !ok {
			continue
		}
		if !failed[run] && !running[run] {
			order = append(order, run)
		}
		switch check.State {
		case forge.CheckFailure:
			failed[run] = true
		case forge.CheckPending:
			running[run] = true
		}
	}
	runs := []int{}
	for _, run := range order {
		if failed[run] && !running[run] {
			runs = append(runs, run)
		}
	}
	if len(runs) == 0 {
		message := "No failed GitHub Actions job of the head commit can be rerun"
		if len(failed) > 0 {
			message = "Every workflow run with a failed job is still running; rerun it once it finishes"
		}
		return &forge.ForgeActionFailure{Code: forge.ActionFailed, Message: message}, nil
	}
	refusals := []string{}
	for _, run := range runs {
		refused, err := p.act(signal, []string{"api", "--hostname", repository.Host, "--method", "POST",
			endpoint + "/runs/" + itoa(run) + "/rerun-failed-jobs"})
		if err != nil {
			return nil, err
		}
		if refused == nil {
			continue
		}
		if refused.Code == forge.ActionUnauthenticated {
			return refused, nil
		}
		refusals = append(refusals, "run "+itoa(run)+": "+refused.Message)
	}
	if len(refusals) == 0 {
		return nil, nil
	}
	return &forge.ForgeActionFailure{Code: forge.ActionFailed,
		Message: "GitHub refused to rerun " + itoa(len(refusals)) + " of " + itoa(len(runs)) +
			" workflow runs: " + strings.Join(refusals, "; ")}, nil
}

// RequestReviews adds review requests.
func (p *GitHubProvider) RequestReviews(signal context.Context, ref forge.ChangeRequestRef, request forge.ForgeReviewersRequest) (*forge.ForgeActionFailure, error) {
	if _, err := CheckedRepository(ref); err != nil {
		return nil, err
	}
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return &forge.ForgeActionFailure{Code: forge.ActionFailed, Message: failure.Message}, nil
	}
	return requestGitHubReviews(p.graphql, p.mutate, ref, request, signal)
}

// ReviewerCandidates lists accounts a review can be requested from.
func (p *GitHubProvider) ReviewerCandidates(signal context.Context, ref forge.ChangeRequestRef, query string) forge.Result[[]forge.ForgeReviewerCandidate] {
	if _, err := CheckedRepository(ref); err != nil {
		return forge.Failed[[]forge.ForgeReviewerCandidate](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return forge.Failed[[]forge.ForgeReviewerCandidate](*failure)
	}
	candidates, failure, err := gitHubReviewerCandidates(p.graphql, ref, query, signal)
	if err != nil {
		return forge.Failed[[]forge.ForgeReviewerCandidate](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure != nil {
		return forge.Failed[[]forge.ForgeReviewerCandidate](*failure)
	}
	return forge.Read(candidates)
}

// UpdateBranch updates the head branch with the base's commits.
func (p *GitHubProvider) UpdateBranch(signal context.Context, ref forge.ChangeRequestRef, request forge.BranchUpdateRequest) (*forge.ForgeActionFailure, error) {
	if _, err := CheckedRepository(ref); err != nil {
		return nil, err
	}
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return &forge.ForgeActionFailure{Code: forge.ActionFailed, Message: failure.Message}, nil
	}
	return updateGitHubBranch(p.graphql, p.mutate, ref, request, signal)
}

// SetAutoMerge turns GitHub's auto-merge of a pull request on or off.
func (p *GitHubProvider) SetAutoMerge(signal context.Context, ref forge.ChangeRequestRef, request forge.AutoMergeRequest) (*forge.ForgeActionFailure, error) {
	if _, err := CheckedRepository(ref); err != nil {
		return nil, err
	}
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return &forge.ForgeActionFailure{Code: forge.ActionFailed, Message: failure.Message}, nil
	}
	return setGitHubAutoMerge(p.graphql, p.mutate, ref, request, signal)
}

// ListForViewer reads one list of the signed-in user's open pull requests.
func (p *GitHubProvider) ListForViewer(signal context.Context, query forge.ForgeViewerQuery) forge.Result[forge.ForgeViewerList] {
	if failure := p.hostFailure(query.Host); failure != nil {
		return forge.Failed[forge.ForgeViewerList](*failure)
	}
	if query.Limit <= 0 || query.Limit > p.limits.MaxViewerItems {
		return forge.Failed[forge.ForgeViewerList](forge.ForgeFailure{Code: forge.FailureUnavailable,
			Message: "forge-github: viewer list limit must be a positive integer no greater than " + itoa(p.limits.MaxViewerItems)})
	}
	list, failure, err := readViewerList(p.graphql, query, signal)
	if err != nil {
		return forge.Failed[forge.ForgeViewerList](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure != nil {
		return forge.Failed[forge.ForgeViewerList](*failure)
	}
	return forge.Read(list)
}

// CountForViewer counts the change requests of every list on one host.
func (p *GitHubProvider) CountForViewer(signal context.Context, host string) forge.Result[map[forge.ForgeViewerFilter]int] {
	if failure := p.hostFailure(host); failure != nil {
		return forge.Failed[map[forge.ForgeViewerFilter]int](*failure)
	}
	counts, failure, err := countViewerLists(p.graphql, host, signal)
	if err != nil {
		return forge.Failed[map[forge.ForgeViewerFilter]int](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure != nil {
		return forge.Failed[map[forge.ForgeViewerFilter]int](*failure)
	}
	return forge.Read(counts)
}

// ReadDescription reads a pull request's description and labels.
func (p *GitHubProvider) ReadDescription(signal context.Context, ref forge.ChangeRequestRef) forge.Result[forge.ChangeRequestDescription] {
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return forge.Failed[forge.ChangeRequestDescription](*failure)
	}
	value, failure, err := readDescription(p.graphql, ref, signal)
	if err != nil {
		return forge.Failed[forge.ChangeRequestDescription](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure != nil {
		return forge.Failed[forge.ChangeRequestDescription](*failure)
	}
	return forge.Read(value)
}

// ReadActivity reads the latest entries of a pull request's timeline.
func (p *GitHubProvider) ReadActivity(signal context.Context, ref forge.ChangeRequestRef) forge.Result[forge.ChangeRequestActivity] {
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return forge.Failed[forge.ChangeRequestActivity](*failure)
	}
	value, failure, err := readActivity(p.graphql, ref, signal)
	if err != nil {
		return forge.Failed[forge.ChangeRequestActivity](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure != nil {
		return forge.Failed[forge.ChangeRequestActivity](*failure)
	}
	return forge.Read(value)
}

// AddComment adds a comment through one REST request.
func (p *GitHubProvider) AddComment(signal context.Context, ref forge.ChangeRequestRef, body string) (*forge.ForgeActionFailure, error) {
	repository, err := CheckedRepository(ref)
	if err != nil {
		return nil, err
	}
	if failure := p.hostFailure(repository.Host); failure != nil {
		return &forge.ForgeActionFailure{Code: forge.ActionFailed, Message: failure.Message}, nil
	}
	if signal.Err() != nil {
		return nil, abortError(signal)
	}
	input := marshalJSON(struct {
		Body string `json:"body"`
	}{Body: body})
	output, ghErr := p.gh(signal, []string{"api", "--hostname", repository.Host, "--method", "POST",
		"repos/" + repository.Owner + "/" + repository.Name + "/issues/" + itoa(ref.Number) + "/comments", "--input", "-"}, &input)
	if ghErr != nil {
		code := forge.ActionUnknown
		var unavailable *GhUnavailableError
		if asUnavailable(ghErr, &unavailable) {
			code = forge.ActionFailed
		}
		return &forge.ForgeActionFailure{Code: code, Message: ghErr.Error()}, nil
	}
	if output.ExitCode == 0 {
		parsed, _ := parseJSON(output.Stdout)
		if isSavedComment(parsed) {
			return nil, nil
		}
		return &forge.ForgeActionFailure{Code: forge.ActionUnknown, Message: "unexpected GitHub response to the comment"}, nil
	}
	message, _ := p.refusal(output)
	if authenticationPattern.MatchString(output.Stderr) {
		return &forge.ForgeActionFailure{Code: forge.ActionUnauthenticated, Message: message}, nil
	}
	code := forge.ActionUnknown
	if refusedStatus.MatchString(output.Stderr) {
		code = forge.ActionFailed
	}
	return &forge.ForgeActionFailure{Code: code, Message: message}, nil
}

// SubmitReview publishes one comment or one completed review.
func (p *GitHubProvider) SubmitReview(signal context.Context, ref forge.ChangeRequestRef, request forge.ForgeReviewRequest) forge.ForgeReviewResult {
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return forge.ForgeReviewResult{Code: "failed", Message: failure.Message}
	}
	result, err := submitGitHubReview(p.gh, ref, request, signal)
	if err != nil {
		return forge.ForgeReviewResult{Code: "failed", Message: err.Error()}
	}
	return result
}

// ReadReview reads the review threads of a pull request at headSha.
func (p *GitHubProvider) ReadReview(signal context.Context, ref forge.ChangeRequestRef, headSha string) forge.Result[forge.ForgeReviewData] {
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return forge.Failed[forge.ForgeReviewData](*failure)
	}
	if !IsCommit(headSha) {
		return forge.Failed[forge.ForgeReviewData](forge.ForgeFailure{Code: forge.FailureUnavailable,
			Message: invalidHeadCommitError(headSha).Error()})
	}
	value, failure, err := readReviewThreads(p.graphql, ref, headSha, ReviewLimits{
		MaxReviewThreads: p.limits.MaxReviewThreads, MaxOutputBytes: p.limits.MaxOutputBytes}, signal)
	if err != nil {
		return forge.Failed[forge.ForgeReviewData](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure != nil {
		return forge.Failed[forge.ForgeReviewData](*failure)
	}
	return forge.Read(value)
}

// WriteReview writes to the review threads or the pending review of a pull
// request.
func (p *GitHubProvider) WriteReview(signal context.Context, ref forge.ChangeRequestRef, write forge.ForgeReviewWrite) forge.ForgeReviewWriteResult {
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return forge.ForgeReviewWriteResult{Code: "failed", Message: failure.Message}
	}
	if !IsCommit(write.HeadSha) {
		return forge.ForgeReviewWriteResult{Code: "failed", Message: invalidHeadCommitError(write.HeadSha).Error()}
	}
	result, err := writeGitHubReview(p.graphql, p.gh, ref, write, signal)
	if err != nil {
		return forge.ForgeReviewWriteResult{Code: "failed", Message: err.Error()}
	}
	return result
}

// read runs one reading `gh` command, returning its output.
func (p *GitHubProvider) read(signal context.Context, args []string) (string, *forge.ForgeFailure, error) {
	output, err := p.attempt(signal, args)
	if err != nil {
		var limited *GhOutputLimitError
		var timedOut *GhTimeoutError
		switch {
		case errors.As(err, &limited):
			return "", &forge.ForgeFailure{Code: forge.FailureTooLarge, Message: err.Error()}, nil
		case errors.As(err, &timedOut):
			return "", &forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()}, nil
		}
		return "", nil, err
	}
	if output.unavailable != nil {
		return "", &forge.ForgeFailure{Code: forge.FailureUnavailable, Message: output.unavailable.Message}, nil
	}
	value := output.output
	if value.ExitCode == 0 {
		return value.Stdout, nil, nil
	}
	message, status := p.refusal(value)
	if authenticationPattern.MatchString(value.Stderr) {
		return "", &forge.ForgeFailure{Code: forge.FailureUnauthenticated, Message: message}, nil
	}
	if status == notAcceptable || tooLargePattern.MatchString(value.Stderr) || tooLargePattern.MatchString(value.Stdout) {
		return "", &forge.ForgeFailure{Code: forge.FailureTooLarge, Message: message}, nil
	}
	if status == tooManyRequests || rateLimitPattern.MatchString(message) {
		return "", &forge.ForgeFailure{Code: forge.FailureRateLimited, Message: message}, nil
	}
	code := forge.FailureUnavailable
	if status == "404" || pullRequestNotFoundPattern.MatchString(value.Stderr) {
		code = forge.FailureNotFound
	}
	return "", &forge.ForgeFailure{Code: code, Message: message}, nil
}

// graphql runs one GraphQL request; a refusal, a body that is not GraphQL, and
// GraphQL errors become failures.
func (p *GitHubProvider) graphql(signal context.Context, args []string) (any, *forge.ForgeFailure, error) {
	output, failure, err := p.read(signal, args)
	if err != nil {
		return nil, nil, err
	}
	if failure != nil {
		return nil, failure, nil
	}
	body, _ := parseJSON(output)
	if !HasGraphqlFields(body) {
		return nil, &forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitHub response"}, nil
	}
	if entries := graphqlErrorList(body); len(entries) > 0 {
		failure := graphqlErrorFailure(entries[0])
		return nil, &failure, nil
	}
	return body, nil, nil
}

// graphqlErrorList reads the errors array of a GraphQL body.
func graphqlErrorList(body any) []any {
	object, ok := asObject(body)
	if !ok {
		return nil
	}
	raw, exists := object["errors"]
	if !exists {
		return nil
	}
	entries, ok := asArray(raw)
	if !ok {
		return nil
	}
	return entries
}

// graphqlErrorFailure maps one GraphQL error entry, as the provider's
// `responseFailure` does for a refusal.
func graphqlErrorFailure(entry any) forge.ForgeFailure {
	object, ok := asObject(entry)
	if !ok {
		return forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitHub response"}
	}
	message, _ := asString(object["message"])
	kind, _ := asString(object["type"])
	message = firstLineOf(message)
	code := forge.FailureUnavailable
	if authenticationPattern.MatchString(message) {
		code = forge.FailureUnauthenticated
	} else if kind == "RATE_LIMITED" || rateLimitPattern.MatchString(message) {
		code = forge.FailureRateLimited
	}
	return forge.ForgeFailure{Code: code, Message: message}
}

// firstLineOf is firstLine applied to text, empty when there is none.
func firstLineOf(text string) string {
	if first := firstLine(text); first != nil {
		return *first
	}
	return ""
}

// mutate runs one GraphQL mutation through SendMutation.
func (p *GitHubProvider) mutate(signal context.Context, host string, mutation GraphqlMutation) (*forge.ForgeActionFailure, error) {
	sent, err := SendMutation(p.gh, host, mutation, signal)
	if err != nil {
		return nil, err
	}
	if sent.OK {
		return nil, nil
	}
	code := forge.ActionUnknown
	if sent.Code == "failed" {
		code = forge.ActionFailed
	}
	return &forge.ForgeActionFailure{Code: code, Message: sent.Message}, nil
}

// act runs one changing `gh` command.
func (p *GitHubProvider) act(signal context.Context, args []string) (*forge.ForgeActionFailure, error) {
	output, err := p.attempt(signal, args)
	if err != nil {
		return nil, err
	}
	if output.unavailable != nil {
		return &forge.ForgeActionFailure{Code: forge.ActionFailed, Message: output.unavailable.Message}, nil
	}
	value := output.output
	if value.ExitCode == 0 {
		return nil, nil
	}
	message, status := p.refusal(value)
	if status == "409" {
		return &forge.ForgeActionFailure{Code: forge.ActionStale, Message: message}, nil
	}
	if authenticationPattern.MatchString(value.Stderr) {
		return &forge.ForgeActionFailure{Code: forge.ActionUnauthenticated, Message: message}, nil
	}
	return &forge.ForgeActionFailure{Code: forge.ActionFailed, Message: message}, nil
}

// ghResult is one executed command: output, or the availability failure.
type ghResult struct {
	output      GhOutput
	unavailable *GhUnavailableError
}

// attempt runs one `gh` command; a `gh` that cannot start resolves to its
// error, and every other rejection passes on.
func (p *GitHubProvider) attempt(signal context.Context, args []string) (ghResult, error) {
	output, err := p.gh(signal, args, nil)
	if err != nil {
		var unavailable *GhUnavailableError
		if asUnavailable(err, &unavailable) {
			return ghResult{unavailable: unavailable}, nil
		}
		return ghResult{}, err
	}
	return ghResult{output: output}, nil
}

// hostFailure reports a host this provider does not serve.
func (p *GitHubProvider) hostFailure(host string) *forge.ForgeFailure {
	if p.served[strings.ToLower(host)] {
		return nil
	}
	return &forge.ForgeFailure{Code: forge.FailureUnavailable,
		Message: "forge-github: host " + jsonQuote(host) + " is not configured"}
}

// statusGroup is one host's chunk of a status read.
type statusGroup struct {
	Host string
	Refs []forge.ChangeRequestRef
}

// statusGroups groups the pull requests of a status read by host in the order
// given, at most size per group, reporting the failure of each pull request on
// a host this provider does not serve.
func (p *GitHubProvider) statusGroups(refs []forge.ChangeRequestRef, size int,
	skip func(forge.ChangeRequestRef, *forge.ForgeFailure)) ([]statusGroup, error) {
	if size <= 0 {
		return nil, fmt.Errorf("forge: %s batch size must be a positive integer", "github")
	}
	hostOrder := []string{}
	byHost := map[string][]forge.ChangeRequestRef{}
	for _, ref := range refs {
		if failure := p.hostFailure(ref.Repository.Host); failure != nil {
			skip(ref, failure)
			continue
		}
		host := ref.Repository.Host
		if _, exists := byHost[host]; !exists {
			hostOrder = append(hostOrder, host)
		}
		byHost[host] = append(byHost[host], ref)
	}
	groups := []statusGroup{}
	for _, host := range hostOrder {
		group := byHost[host]
		for start := 0; start < len(group); start += size {
			end := start + size
			if end > len(group) {
				end = len(group)
			}
			groups = append(groups, statusGroup{Host: host, Refs: group[start:end]})
		}
	}
	return groups, nil
}

// fetchSnapshots reads one snapshot query and the continuation pages of its
// pull requests.
func (p *GitHubProvider) fetchSnapshots(host string, query SnapshotQuery, signal context.Context, completeChecks bool) (map[forge.ChangeRequestKey]forge.Result[forge.ChangeRequestSnapshot], error) {
	output, failure, err := p.statusOutput(host, []string{"-f", "query=" + query.Document}, signal)
	if err != nil {
		return nil, err
	}
	if failure != nil {
		return failAllSnapshots(query, *failure), nil
	}
	body, _ := parseJSON(output.Stdout)
	bytes := len([]byte(output.Stdout))
	tooLarge := forge.ForgeFailure{Code: forge.FailureTooLarge, Message: "GitHub check details exceed the output size limit"}
	overBudget := func(page GhOutput) bool {
		if !completeChecks {
			return false
		}
		bytes += len([]byte(page.Stdout))
		return bytes > p.limits.MaxOutputBytes
	}
	// continuation runs one status request and reports the parsed body, its
	// failure, or the thrown error of a cancelled read.
	continuation := func(variables []string) (any, *forge.ForgeFailure, error) {
		page, pageFailure, pageErr := p.statusOutput(host, variables, signal)
		if pageErr != nil {
			return nil, nil, pageErr
		}
		if pageFailure != nil {
			return nil, pageFailure, nil
		}
		if overBudget(page) {
			return nil, &tooLarge, nil
		}
		value, _ := parseJSON(page.Stdout)
		if !HasGraphqlFields(value) {
			responseValue := responseFailure(page, value)
			return nil, &responseValue, nil
		}
		return value, nil, nil
	}
	pages := SnapshotPages{Threads: func(id string, cursor string, first int) PageResult[threadNodeBrief] {
		value, pageFailure, pageErr := continuation([]string{"-f", "query=" + threadsQuery, "-f", "id=" + id,
			"-f", "cursor=" + cursor, "-F", "first=" + itoa(first)})
		if pageErr != nil {
			return forge.Failed[pageContent[threadNodeBrief]](forge.ForgeFailure{Code: forge.FailureUnavailable,
				Message: pageErr.Error()})
		}
		if pageFailure != nil {
			return forge.Failed[pageContent[threadNodeBrief]](*pageFailure)
		}
		return MapThreadPageResponse(value)
	}}
	if !completeChecks && HasGraphqlFields(body) {
		return mapSnapshotResponse(body, query, pages), nil
	}
	if bytes > p.limits.MaxOutputBytes {
		return failAllSnapshots(query, tooLarge), nil
	}
	if HasGraphqlFields(body) {
		pages.Checks = func(id string, cursor string) PageResult[any] {
			value, pageFailure, pageErr := continuation([]string{"-f", "query=" + checksQuery, "-f", "id=" + id,
				"-f", "cursor=" + cursor})
			if pageErr != nil {
				return forge.Failed[pageContent[any]](forge.ForgeFailure{Code: forge.FailureUnavailable,
					Message: pageErr.Error()})
			}
			if pageFailure != nil {
				return forge.Failed[pageContent[any]](*pageFailure)
			}
			return MapCheckPageResponse(value)
		}
		return mapSnapshotResponse(body, query, pages), nil
	}
	failureValue := responseFailure(output, body)
	return failAllSnapshots(query, failureValue), nil
}

// statusOutput runs one GraphQL request of a status read.
func (p *GitHubProvider) statusOutput(host string, variables []string, signal context.Context) (GhOutput, *forge.ForgeFailure, error) {
	if signal.Err() != nil {
		return GhOutput{}, nil, abortError(signal)
	}
	output, err := p.gh(signal, append([]string{"api", "graphql", "--hostname", host}, variables...), nil)
	if err != nil {
		if signal.Err() != nil {
			return GhOutput{}, nil, abortError(signal)
		}
		failure := processFailure(err)
		if failure == nil {
			return GhOutput{}, nil, err
		}
		return GhOutput{}, failure, nil
	}
	return output, nil, nil
}

// refusal reports why `gh` refused: GitHub's message, else its first
// diagnostic line, with the HTTP status it names.
func (p *GitHubProvider) refusal(output GhOutput) (string, string) {
	message := hostMessage(output.Stdout)
	if message == "" {
		if first := firstLine(output.Stderr); first != nil {
			message = *first
		}
	}
	if message == "" {
		message = "gh exited with " + itoa(output.ExitCode)
	}
	status := ""
	if match := httpStatusPattern.FindStringSubmatch(output.Stderr); match != nil {
		status = match[1]
	}
	return message, status
}

// hostMessage reads the `message` of the JSON error body `gh api` prints for a
// failed request.
func hostMessage(stdout string) string {
	body, ok := parseJSON(stdout)
	if !ok {
		return ""
	}
	object, ok := asObject(body)
	if !ok {
		return ""
	}
	message, ok := asString(object["message"])
	if !ok || strings.TrimSpace(message) == "" {
		return ""
	}
	return message
}

// isSavedComment reports whether a REST answer is a saved issue comment.
func isSavedComment(body any) bool {
	object, ok := asObject(body)
	if !ok {
		return false
	}
	_, ok = asNumber(object["id"])
	return ok
}

// responseFailure maps a GraphQL body that names an error to a failure.
func responseFailure(output GhOutput, body any) forge.ForgeFailure {
	detail := ""
	if object, ok := asObject(body); ok {
		if message, ok := asString(object["message"]); ok {
			if first := firstLine(message); first != nil {
				detail = *first
			}
		}
	}
	message := ""
	if first := firstLine(output.Stderr); first != nil {
		message = *first
	} else if detail != "" {
		message = detail
	} else if output.ExitCode == 0 {
		message = "unexpected GitHub response"
	} else {
		message = "gh exited with " + itoa(output.ExitCode)
	}
	limited := false
	if object, ok := asObject(body); ok {
		if kind, ok := asString(object["type"]); ok && kind == "RATE_LIMITED" {
			limited = true
		}
	}
	code := forge.FailureUnavailable
	if authenticationPattern.MatchString(message) {
		code = forge.FailureUnauthenticated
	} else if limited || rateLimitPattern.MatchString(message) {
		code = forge.FailureRateLimited
	}
	return forge.ForgeFailure{Code: code, Message: message}
}

// firstLine is the first non-empty trimmed line.
func firstLine(text string) *string {
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			return &trimmed
		}
	}
	return nil
}

// processFailure maps a `gh` invocation that did not run to an exit code.
func processFailure(err error) *forge.ForgeFailure {
	var limited *GhOutputLimitError
	var unavailable *GhUnavailableError
	var timedOut *GhTimeoutError
	switch {
	case errors.As(err, &limited):
		return &forge.ForgeFailure{Code: forge.FailureTooLarge, Message: err.Error()}
	case errors.As(err, &unavailable), errors.As(err, &timedOut):
		return &forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()}
	}
	return nil
}

// failAllSnapshots is the same failure for every pull request of a status
// query.
func failAllSnapshots(query SnapshotQuery, failure forge.ForgeFailure) map[forge.ChangeRequestKey]forge.Result[forge.ChangeRequestSnapshot] {
	results := map[forge.ChangeRequestKey]forge.Result[forge.ChangeRequestSnapshot]{}
	for _, target := range query.Targets {
		results[forge.ChangeRequestKeyOf(target.Ref)] = forge.Failed[forge.ChangeRequestSnapshot](failure)
	}
	return results
}

// failAllBriefs is the same failure for every pull request of a brief query.
func failAllBriefs(query StatusQuery, failure forge.ForgeFailure) map[forge.ChangeRequestKey]forge.Result[forge.ChangeRequestBrief] {
	results := map[forge.ChangeRequestKey]forge.Result[forge.ChangeRequestBrief]{}
	for _, target := range query.Targets {
		results[forge.ChangeRequestKeyOf(target.Ref)] = forge.Failed[forge.ChangeRequestBrief](failure)
	}
	return results
}

// invalidCommitError reports a commit that cannot be inlined.
func invalidCommitError(commit string) error {
	return fmt.Errorf("forge-github: invalid commit %s", jsonQuote(commit))
}

// invalidHeadCommitError reports a head commit that cannot be inlined.
func invalidHeadCommitError(commit string) error {
	return fmt.Errorf("forge-github: invalid head commit %s", jsonQuote(commit))
}

// invalidBaseCommitError reports a base commit that cannot be inlined.
func invalidBaseCommitError(commit string) error {
	return fmt.Errorf("forge-github: invalid base commit %s", jsonQuote(commit))
}

// equalFold compares two strings without regard to case.
func equalFold(left, right string) bool { return strings.EqualFold(left, right) }

// The provider implements the whole DSH capability set of the GitHub package.
var (
	_ forge.Provider           = (*GitHubProvider)(nil)
	_ forge.BriefFetcher       = (*GitHubProvider)(nil)
	_ forge.ChecksFetcher      = (*GitHubProvider)(nil)
	_ forge.SnapshotBatcher    = (*GitHubProvider)(nil)
	_ forge.BriefBatcher       = (*GitHubProvider)(nil)
	_ forge.ViewerLister       = (*GitHubProvider)(nil)
	_ forge.DescriptionReader  = (*GitHubProvider)(nil)
	_ forge.ActivityReader     = (*GitHubProvider)(nil)
	_ forge.Commenter          = (*GitHubProvider)(nil)
	_ forge.ReviewSubmitter    = (*GitHubProvider)(nil)
	_ forge.ReviewReader       = (*GitHubProvider)(nil)
	_ forge.ReviewWriter       = (*GitHubProvider)(nil)
	_ forge.CommitsReader      = (*GitHubProvider)(nil)
	_ forge.MergeBaseReader    = (*GitHubProvider)(nil)
	_ forge.ViewedFilesService = (*GitHubProvider)(nil)
	_ forge.ChecksRerunner     = (*GitHubProvider)(nil)
	_ forge.ReviewRequester    = (*GitHubProvider)(nil)
	_ forge.BranchUpdater      = (*GitHubProvider)(nil)
	_ forge.AutoMerger         = (*GitHubProvider)(nil)
)
