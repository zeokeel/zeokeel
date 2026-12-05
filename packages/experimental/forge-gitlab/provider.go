// Port of DSH packages/experimental/forge-gitlab/src/provider.ts.
//
// GitLab implementation of the forge provider contract, read and written through
// the GitLab CLI on the host.

package forgegitlab

import (
	"context"
	"sync"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// closingIssuesRead is the number of closing issues one snapshot lists, as many
// as the GitHub provider lists.
const closingIssuesRead = 25

// headLookup is the number of open merge requests a head lookup returns.
const headLookup = 20

// Outcomes of reading one file's text for a collapsed diff.
const (
	textOK = iota
	textMissing
	textFailed
)

// GitLabLimits are the bounds of the provider's reads and caches.
type GitLabLimits struct {
	// MaxOutputBytes is the maximum combined JSON bytes one check read or
	// review read keeps.
	MaxOutputBytes int
	// MaxReviewThreads is the most review threads one review read returns.
	MaxReviewThreads int
	// MaxCommits is the most commits one commit listing returns.
	MaxCommits int
	// StatusBatchSize is the most merge requests one status query reads.
	StatusBatchSize int
	// MaxConcurrentRequests is the most `glab` processes one status fetch runs
	// at once.
	MaxConcurrentRequests int
	// MaxCachedVersionBytes is the most bytes of diff version patches kept for
	// the hunks of outdated threads and the positions of new comments.
	MaxCachedVersionBytes int
}

// closingIssuesEntry is the issues a merge request closes, kept until its update
// time changes.
type closingIssuesEntry struct {
	updatedAt string
	issues    []forge.ChangeRequestIssue
	truncated bool
}

// cachedFiles is the per-file patches of one diff.
type cachedFiles struct {
	bytes int
	files map[string]VersionFile
}

// fileFill is one cache fill in flight, which concurrent readers share.
type fileFill struct {
	done  chan struct{}
	files map[string]VersionFile
	found bool
}

// GitLabProvider reads and writes GitLab.com and self-managed GitLab merge
// requests through a `glab` runner.
type GitLabProvider struct {
	hosts  []string
	served map[string]bool
	api    *GitLabApi
	viewer forge.ForgeViewerCapability
	limits GitLabLimits

	mu           sync.Mutex
	viewers      map[string]string
	closing      map[forge.ChangeRequestKey]closingIssuesEntry
	versions     map[string]*cachedFiles
	versionOrder []string
	filling      map[string]*fileFill
	versionBytes int
}

// NewGitLabProvider builds the provider of one `glab` runner and host list.
// hosts is deduplicated and lowercased.
func NewGitLabProvider(glab GlabRunner, hosts []string, limits GitLabLimits) *GitLabProvider {
	unique := []string{}
	seen := map[string]bool{}
	for _, host := range hosts {
		lowered := jsLower(host)
		if seen[lowered] {
			continue
		}
		seen[lowered] = true
		unique = append(unique, lowered)
	}
	return &GitLabProvider{
		hosts:    unique,
		served:   seen,
		api:      NewGitLabApi(glab),
		viewer:   forge.ForgeViewerCapability{Hosts: unique, Filters: append([]forge.ForgeViewerFilter{}, ViewerFilters...), MaxItems: ViewerPage},
		limits:   limits,
		viewers:  map[string]string{},
		closing:  map[forge.ChangeRequestKey]closingIssuesEntry{},
		versions: map[string]*cachedFiles{},
		filling:  map[string]*fileFill{},
	}
}

// Forge is the family name stored in every repository this provider returns.
func (*GitLabProvider) Forge() string { return "gitlab" }

// Hosts are the lowercase host names this provider serves.
func (p *GitLabProvider) Hosts() []string { return append([]string{}, p.hosts...) }

// Label is the product name readers know these hosts by.
func (*GitLabProvider) Label() string { return "GitLab" }

// ChangeRequestNoun is what these hosts call a change request.
func (*GitLabProvider) ChangeRequestNoun() forge.ChangeRequestNoun {
	return forge.NounMergeRequest
}

// SnapshotBatchSize is `snapshotBatchSize`.
func (p *GitLabProvider) SnapshotBatchSize() (int, bool) { return p.limits.StatusBatchSize, true }

// ViewerCapability is the hosts and lists the provider reads.
func (p *GitLabProvider) ViewerCapability() forge.ForgeViewerCapability {
	return forge.ForgeViewerCapability{Hosts: append([]string{}, p.hosts...), Filters: append([]forge.ForgeViewerFilter{}, ViewerFilters...), MaxItems: ViewerPage}
}

// ListForViewer reads one list of the signed-in user's open merge requests
// through one GraphQL request; the `involved` list names the user in its request.
func (p *GitLabProvider) ListForViewer(ctx context.Context, query forge.ForgeViewerQuery) forge.Result[forge.ForgeViewerList] {
	if failure := p.hostFailure(query.Host); failure != nil {
		return forge.Failed[forge.ForgeViewerList](*failure)
	}
	if query.Limit <= 0 || query.Limit > ViewerPage {
		return forge.Failed[forge.ForgeViewerList](forge.ForgeFailure{Code: forge.FailureUnsupported,
			Message: "forge-gitlab: viewer list limit must be a positive integer no greater than " + jsInt(ViewerPage)})
	}
	scope := ViewerScope{Host: query.Host, Repository: query.Repository, Limit: query.Limit}
	if query.Filter == forge.ViewerInvolved {
		list, failure, err := asViewer(p, ctx, query.Host, func(value forge.ForgeViewerList) string { return value.Viewer },
			func(me string) (forge.ForgeViewerList, *forge.ForgeFailure, error) {
				return ReadInvolvedList(ctx, p.api, scope, me)
			})
		return viewerResult(list, failure, err)
	}
	list, failure, err := ReadViewerList(ctx, p.api, query.Filter, scope)
	if err != nil {
		return forge.Failed[forge.ForgeViewerList](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure != nil {
		return forge.Failed[forge.ForgeViewerList](*failure)
	}
	p.rememberViewer(query.Host, list.Viewer)
	return forge.Read(list)
}

// CountForViewer counts the signed-in user's open merge requests in every list
// through one GraphQL request, which names the user.
func (p *GitLabProvider) CountForViewer(ctx context.Context, host string) forge.Result[map[forge.ForgeViewerFilter]int] {
	if failure := p.hostFailure(host); failure != nil {
		return forge.Failed[map[forge.ForgeViewerFilter]int](*failure)
	}
	counted, failure, err := asViewer(p, ctx, host, func(value ViewerCounts) string { return value.Viewer },
		func(me string) (ViewerCounts, *forge.ForgeFailure, error) {
			return CountViewerLists(ctx, p.api, host, me)
		})
	if err != nil {
		return forge.Failed[map[forge.ForgeViewerFilter]int](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure != nil {
		return forge.Failed[map[forge.ForgeViewerFilter]int](*failure)
	}
	return forge.Read(counted.Counts)
}

// ReadDescription reads a merge request's description and labels through
// GraphQL.
func (p *GitLabProvider) ReadDescription(ctx context.Context, ref forge.ChangeRequestRef) forge.Result[forge.ChangeRequestDescription] {
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return forge.Failed[forge.ChangeRequestDescription](*failure)
	}
	description, failure, err := ReadDescription(ctx, p.api, ref)
	return resultOf(description, failure, err)
}

// ReadActivity reads a merge request's latest notes through GraphQL and its state
// changes through REST. An activity that names a commit also reads the commit
// listing, which gives each commit it lists its full object name.
func (p *GitLabProvider) ReadActivity(ctx context.Context, ref forge.ChangeRequestRef) forge.Result[forge.ChangeRequestActivity] {
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return forge.Failed[forge.ChangeRequestActivity](*failure)
	}
	activity, failure, err := ReadActivity(ctx, p.api, ref)
	if err != nil {
		return forge.Failed[forge.ChangeRequestActivity](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure != nil {
		return forge.Failed[forge.ChangeRequestActivity](*failure)
	}
	namesCommit := false
	for _, item := range activity.Items {
		if item.Kind == forge.ActivityCommit {
			namesCommit = true
			break
		}
	}
	if !namesCommit {
		return forge.Read(activity)
	}
	listed, listedFailure, err := ReadCommits(ctx, p.api, ref, p.limits.MaxCommits)
	if err != nil || listedFailure != nil {
		return forge.Read(activity)
	}
	activity.Items = WithListedCommitNames(activity.Items, listed.Commits)
	return forge.Read(activity)
}

// AddComment adds a comment through one REST request that creates a note. The
// comment is saved once GitLab answers with the note's id.
func (p *GitLabProvider) AddComment(ctx context.Context, ref forge.ChangeRequestRef, body string) (*forge.ForgeActionFailure, error) {
	if refused, err := p.writable(ref, nil); refused != nil || err != nil {
		return refused, err
	}
	path, err := MergeRequestPath(ref)
	if err != nil {
		return nil, err
	}
	input := jsonCompact(map[string]any{"body": body})
	written := p.api.Write(ctx, ref.Repository.Host, []string{"-X", "POST", path + "/notes", "--input", "-",
		"-H", "Content-Type: application/json"}, &input)
	if written.Err != nil {
		return nil, written.Err
	}
	if !written.OK {
		return written.Failure, nil
	}
	if record, ok := asObject(written.Body); ok {
		if _, ok := record.requiredInteger("id"); ok {
			return nil, nil
		}
	}
	return &forge.ForgeActionFailure{Code: forge.ActionUnknown, Message: "unexpected GitLab response to the comment"}, nil
}

// MapRemote maps a Git remote URL through the provider of its host.
func (p *GitLabProvider) MapRemote(url string) (forge.ForgeRepository, bool) {
	location, ok := ParseRemoteURL(url)
	if !ok || !p.serves(location.Host) {
		return forge.ForgeRepository{}, false
	}
	return RepositoryOf(location), true
}

// ChangeRequestFromURL maps a merge request web URL to its reference.
func (p *GitLabProvider) ChangeRequestFromURL(url string) (forge.ChangeRequestRef, bool) {
	parsed, ok := ParseMergeRequestURL(url)
	if !ok || !p.serves(parsed.Host) {
		return forge.ChangeRequestRef{}, false
	}
	return forge.ChangeRequestRef{Repository: RepositoryOf(parsed.GitLabLocation), Number: parsed.Number}, true
}

// ChangeRequestURL builds the canonical web URL of a merge request.
func (p *GitLabProvider) ChangeRequestURL(ref forge.ChangeRequestRef) string {
	return "https://" + ref.Repository.Host + "/" + ref.Repository.Owner + "/" + ref.Repository.Name +
		"/-/merge_requests/" + jsInt(ref.Number)
}

// Fetch reads the status of several change requests.
func (p *GitLabProvider) Fetch(ctx context.Context, refs []forge.ChangeRequestRef) (map[forge.ChangeRequestKey]forge.Result[forge.ChangeRequestSnapshot], error) {
	results := map[forge.ChangeRequestKey]forge.Result[forge.ChangeRequestSnapshot]{}
	var resultsMu sync.Mutex
	byHost := map[string][]forge.ChangeRequestRef{}
	hostOrder := []string{}
	for _, ref := range refs {
		failure := p.hostFailure(ref.Repository.Host)
		if failure != nil {
			results[forge.ChangeRequestKeyOf(ref)] = forge.Failed[forge.ChangeRequestSnapshot](*failure)
			continue
		}
		host := ref.Repository.Host
		if _, present := byHost[host]; !present {
			hostOrder = append(hostOrder, host)
		}
		byHost[host] = append(byHost[host], ref)
	}
	chunks := [][]forge.ChangeRequestRef{}
	for _, host := range hostOrder {
		group := byHost[host]
		size := p.limits.StatusBatchSize
		if size < 1 {
			size = 1
		}
		for index := 0; index < len(group); index += size {
			end := index + size
			if end > len(group) {
				end = len(group)
			}
			chunks = append(chunks, group[index:end])
		}
	}
	err := Pool(chunks, p.limits.MaxConcurrentRequests, func(chunk []forge.ChangeRequestRef) error {
		read, err := p.status(ctx, chunk, PollJobs, false)
		if err != nil {
			return err
		}
		resultsMu.Lock()
		for key, result := range read {
			results[key] = result
		}
		resultsMu.Unlock()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

// FetchChecks reads complete check details independently of periodic polling.
func (p *GitLabProvider) FetchChecks(ctx context.Context, ref forge.ChangeRequestRef) forge.Result[forge.ChangeRequestSnapshot] {
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return forge.Failed[forge.ChangeRequestSnapshot](*failure)
	}
	read, err := p.status(ctx, []forge.ChangeRequestRef{ref}, JobPage, true)
	if err != nil {
		return forge.Failed[forge.ChangeRequestSnapshot](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	result, present := read[forge.ChangeRequestKeyOf(ref)]
	if !present {
		return forge.Failed[forge.ChangeRequestSnapshot](forge.ForgeFailure{Code: forge.FailureUnavailable,
			Message: "provider returned no result for " + string(forge.ChangeRequestKeyOf(ref))})
	}
	return result
}

// FindByHead finds open change requests whose head is branch.
func (p *GitLabProvider) FindByHead(ctx context.Context, repository forge.ForgeRepository, branch string) ([]forge.ChangeRequestRef, error) {
	if failure := p.hostFailure(repository.Host); failure != nil {
		return nil, errMessage(failure.Message)
	}
	project, err := CheckedProject(forge.ChangeRequestRef{Repository: repository, Number: 1})
	if err != nil {
		return nil, err
	}
	encoded := jsEncodeURIComponent(project)
	settings := p.api.Rest(ctx, repository.Host, "projects/"+encoded)
	if settings.Err != nil {
		return nil, settings.Err
	}
	listing := p.api.Rest(ctx, repository.Host, "projects/"+encoded+"/merge_requests?state=opened&source_branch="+
		jsEncodeURIComponent(branch)+"&order_by=created_at&sort=desc&per_page="+jsInt(headLookup))
	if listing.Err != nil {
		return nil, listing.Err
	}
	if !settings.OK {
		return nil, errMessage("forge-gitlab: head branch lookup failed: " + settings.Failure.Message)
	}
	if !listing.OK {
		return nil, errMessage("forge-gitlab: head branch lookup failed: " + listing.Failure.Message)
	}
	settingsRecord, ok := asObject(settings.Body)
	if !ok {
		return nil, errMessage("forge-gitlab: unexpected GitLab response to the head branch lookup")
	}
	defaultBranch, ok := settingsRecord.nullableString("default_branch")
	if !ok {
		return nil, errMessage("forge-gitlab: unexpected GitLab response to the head branch lookup")
	}
	values, ok := listing.Body.([]any)
	if !ok {
		return nil, errMessage("forge-gitlab: unexpected GitLab response to the head branch lookup")
	}
	type request struct {
		iid      int
		sourceID int
		targetID int
	}
	requests := make([]request, 0, len(values))
	for _, entry := range values {
		record, ok := asObject(entry)
		if !ok {
			return nil, errMessage("forge-gitlab: unexpected GitLab response to the head branch lookup")
		}
		iid, okIID := record.requiredInteger("iid")
		source, okSource := record.requiredInteger("source_project_id")
		target, okTarget := record.requiredInteger("target_project_id")
		if !okIID || !okSource || !okTarget {
			return nil, errMessage("forge-gitlab: unexpected GitLab response to the head branch lookup")
		}
		requests = append(requests, request{iid: iid, sourceID: source, targetID: target})
	}
	if defaultBranch != nil && *defaultBranch == branch {
		return []forge.ChangeRequestRef{}, nil
	}
	found := []forge.ChangeRequestRef{}
	for _, entry := range requests {
		if entry.sourceID == entry.targetID {
			found = append(found, forge.ChangeRequestRef{Repository: repository, Number: entry.iid})
		}
	}
	return found, nil
}

// Readiness reports whether the provider can reach host with current
// credentials.
func (p *GitLabProvider) Readiness(ctx context.Context, host string) (forge.ForgeReadiness, error) {
	if failure := p.hostFailure(host); failure != nil {
		message := failure.Message
		return forge.ForgeReadiness{State: forge.ReadinessUnavailable, Message: &message}, nil
	}
	read := p.api.Rest(ctx, host, "user")
	if read.Err != nil {
		return forge.ForgeReadiness{}, read.Err
	}
	if read.OK {
		return forge.ForgeReadiness{State: forge.ReadinessReady}, nil
	}
	message := read.Failure.Message
	if read.Failure.Code == forge.FailureUnauthenticated {
		return forge.ForgeReadiness{State: forge.ReadinessUnauthenticated, Message: &message,
			SignIn: &forge.SignInCommand{Command: "glab auth login --hostname " + host}}, nil
	}
	return forge.ForgeReadiness{State: forge.ReadinessUnavailable, Message: &message}, nil
}

// MarkReady marks a draft merge request ready through the GraphQL
// `mergeRequestSetDraft` mutation; a ready one stays ready.
func (p *GitLabProvider) MarkReady(ctx context.Context, ref forge.ChangeRequestRef) (*forge.ForgeActionFailure, error) {
	if refused, err := p.writable(ref, nil); refused != nil || err != nil {
		return refused, err
	}
	path, err := CheckedProject(ref)
	if err != nil {
		return nil, err
	}
	query := "mutation($path: ID!, $iid: String!) { mergeRequestSetDraft(input: { projectPath: $path, iid: $iid, draft: false }) { errors } }"
	written := p.api.Mutate(ctx, ref.Repository.Host, query, map[string]any{"path": path, "iid": jsInt(ref.Number)}, "mergeRequestSetDraft")
	if written.Err != nil {
		return nil, written.Err
	}
	if written.OK {
		return nil, nil
	}
	return written.Failure, nil
}

// Merge merges a merge request through the REST merge endpoint with `sha` set to
// the confirmed head, so GitLab refuses with HTTP 409 once the head moved.
func (p *GitLabProvider) Merge(ctx context.Context, ref forge.ChangeRequestRef, request forge.MergeRequest) (*forge.ForgeActionFailure, error) {
	if refused, err := p.writable(ref, &request.HeadSha); refused != nil || err != nil {
		return refused, err
	}
	path, err := MergeRequestPath(ref)
	if err != nil {
		return nil, err
	}
	written := p.api.Write(ctx, ref.Repository.Host, []string{"-X", "PUT", path + "/merge",
		"-f", "sha=" + request.HeadSha, "-F", "squash=" + boolText(request.Method == forge.MergeMethodSquash)}, nil)
	if written.Err != nil {
		return nil, written.Err
	}
	if written.OK {
		return nil, nil
	}
	if written.Status != nil && *written.Status == 409 {
		return &forge.ForgeActionFailure{Code: forge.ActionStale, Message: written.Failure.Message}, nil
	}
	return written.Failure, nil
}

// SetAutoMerge turns the automatic merge on through the GraphQL
// `mergeRequestAccept` mutation at the confirmed head, or off through REST
// `cancel_auto_merge`.
func (p *GitLabProvider) SetAutoMerge(ctx context.Context, ref forge.ChangeRequestRef, request forge.AutoMergeRequest) (*forge.ForgeActionFailure, error) {
	head := (*string)(nil)
	if request.Enabled {
		head = &request.HeadSha
	}
	if refused, err := p.writable(ref, head); refused != nil || err != nil {
		return refused, err
	}
	return SetGitLabAutoMerge(ctx, p.api, ref, request)
}

// SubmitReview publishes a comment or a complete review through discussions and
// draft notes after a check of the head.
func (p *GitLabProvider) SubmitReview(ctx context.Context, ref forge.ChangeRequestRef, request forge.ForgeReviewRequest) forge.ForgeReviewResult {
	refused, err := p.writable(ref, &request.HeadSha)
	if err != nil {
		return forge.ForgeReviewResult{OK: false, Code: string(forge.ActionFailed), Message: err.Error()}
	}
	if refused != nil {
		return forge.ForgeReviewResult{OK: false, Code: string(forge.ActionFailed), Message: refused.Message}
	}
	result, err := SubmitGitLabReview(ctx, p.api, p.filesOf(ctx, ref), ref, request)
	if err != nil {
		return forge.ForgeReviewResult{OK: false, Code: string(forge.ActionFailed), Message: err.Error()}
	}
	return result
}

// WriteReview writes to the discussions or the draft notes of a merge request
// after a check of the head.
func (p *GitLabProvider) WriteReview(ctx context.Context, ref forge.ChangeRequestRef, write forge.ForgeReviewWrite) forge.ForgeReviewWriteResult {
	refused, err := p.writable(ref, &write.HeadSha)
	if err != nil {
		return forge.ForgeReviewWriteResult{OK: false, Code: string(forge.ActionFailed), Message: err.Error()}
	}
	if refused != nil {
		return forge.ForgeReviewWriteResult{OK: false, Code: string(forge.ActionFailed), Message: refused.Message}
	}
	result, err := WriteGitLabReview(ctx, p.api, p.filesOf(ctx, ref), ref, write)
	if err != nil {
		return forge.ForgeReviewWriteResult{OK: false, Code: string(forge.ActionFailed), Message: err.Error()}
	}
	return result
}

// RerunChecks retries the failed jobs of the head pipeline once none of its jobs
// is pending.
func (p *GitLabProvider) RerunChecks(ctx context.Context, ref forge.ChangeRequestRef, request forge.ForgeRerunRequest) (*forge.ForgeActionFailure, error) {
	if refused, err := p.writable(ref, &request.HeadSha); refused != nil || err != nil {
		return refused, err
	}
	read := func() (forge.ChangeRequestSnapshot, *forge.ForgeFailure, error) {
		result := p.FetchChecks(ctx, ref)
		return result.Value, result.Failure, nil
	}
	return RerunGitLabChecks(ctx, p.api, read, ref, request)
}

// RequestReviews asks reviews of a merge request from more reviewers.
func (p *GitLabProvider) RequestReviews(ctx context.Context, ref forge.ChangeRequestRef, request forge.ForgeReviewersRequest) (*forge.ForgeActionFailure, error) {
	if refused, err := p.writable(ref, nil); refused != nil || err != nil {
		return refused, err
	}
	return RequestGitLabReviews(ctx, p.api, ref, request)
}

// ReviewerCandidates lists accounts a review can be requested from.
func (p *GitLabProvider) ReviewerCandidates(ctx context.Context, ref forge.ChangeRequestRef, query string) forge.Result[[]forge.ForgeReviewerCandidate] {
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return forge.Failed[[]forge.ForgeReviewerCandidate](*failure)
	}
	candidates, failure, err := GitLabReviewerCandidates(ctx, p.api, ref, query)
	return resultOf(candidates, failure, err)
}

// UpdateBranch brings the base branch's new commits into the head branch.
func (p *GitLabProvider) UpdateBranch(ctx context.Context, ref forge.ChangeRequestRef, request forge.BranchUpdateRequest) (*forge.ForgeActionFailure, error) {
	if refused, err := p.writable(ref, &request.HeadSha); refused != nil || err != nil {
		return refused, err
	}
	return UpdateGitLabBranch(ctx, p.api, ref, request)
}

// Diff reads the patch of the newest diff version, which GitLab records for
// every push, once it is at headSha; base is not needed because the version
// names its own merge base.
func (p *GitLabProvider) Diff(ctx context.Context, ref forge.ChangeRequestRef, headSha string, _ *string) forge.Result[string] {
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return forge.Failed[string](*failure)
	}
	if !IsCommit(headSha) {
		return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureUnavailable,
			Message: "forge-gitlab: invalid head commit " + jsQuote(headSha)})
	}
	version, failure, err := NewestVersion(ctx, p.api, ref, headSha)
	if err != nil {
		return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure != nil {
		return forge.Failed[string](*failure)
	}
	patch, failure, err := VersionPatch(ctx, p.api, ref, version, func(commit, path string) (string, *forge.ForgeFailure, error) {
		return FileTextOf(ctx, p.api, ref, commit, path)
	})
	return resultOf(patch, failure, err)
}

// FileText reads the text of path at commit.
func (p *GitLabProvider) FileText(ctx context.Context, ref forge.ChangeRequestRef, commit, path string) forge.Result[string] {
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return forge.Failed[string](*failure)
	}
	if !IsCommit(commit) {
		return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureUnavailable,
			Message: "forge-gitlab: invalid commit " + jsQuote(commit)})
	}
	text, failure, err := FileTextOf(ctx, p.api, ref, commit, path)
	return resultOf(text, failure, err)
}

// FileURL builds the web page of path at commit.
func (p *GitLabProvider) FileURL(ref forge.ChangeRequestRef, commit, path string) string {
	return "https://" + ref.Repository.Host + "/" + ref.Repository.Owner + "/" + ref.Repository.Name +
		"/-/blob/" + commit + "/" + EncodedPath(path)
}

// Commits lists the commits of a merge request at its current head.
func (p *GitLabProvider) Commits(ctx context.Context, ref forge.ChangeRequestRef) forge.Result[forge.ForgeCommitList] {
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return forge.Failed[forge.ForgeCommitList](*failure)
	}
	listed, failure, err := ReadCommits(ctx, p.api, ref, p.limits.MaxCommits)
	return resultOf(listed, failure, err)
}

// Compare reads the changes between two commits of a repository.
func (p *GitLabProvider) Compare(ctx context.Context, ref forge.ChangeRequestRef, base, head string) forge.Result[string] {
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return forge.Failed[string](*failure)
	}
	if !IsCommit(base) || !IsCommit(head) {
		return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureUnavailable,
			Message: "forge-gitlab: invalid commits " + jsQuote(base+".."+head)})
	}
	patch, failure, err := ComparePatch(ctx, p.api, ref, base, head,
		func(commit, path string) (string, *forge.ForgeFailure, error) {
			return FileTextOf(ctx, p.api, ref, commit, path)
		})
	return resultOf(patch, failure, err)
}

// MergeBase finds the merge base of two commits of a repository.
func (p *GitLabProvider) MergeBase(ctx context.Context, ref forge.ChangeRequestRef, base, head string) forge.Result[string] {
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return forge.Failed[string](*failure)
	}
	if !IsCommit(base) || !IsCommit(head) {
		return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureUnavailable,
			Message: "forge-gitlab: invalid commits " + jsQuote(base+".."+head)})
	}
	found, failure, err := MergeBaseOf(ctx, p.api, ref, base, head)
	return resultOf(found, failure, err)
}

// ReadReview reads the review threads of a merge request at head commit headSha.
func (p *GitLabProvider) ReadReview(ctx context.Context, ref forge.ChangeRequestRef, headSha string) forge.Result[forge.ForgeReviewData] {
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return forge.Failed[forge.ForgeReviewData](*failure)
	}
	limits := ReviewLimits{MaxReviewThreads: p.limits.MaxReviewThreads, MaxOutputBytes: p.limits.MaxOutputBytes,
		MaxConcurrentRequests: p.limits.MaxConcurrentRequests}
	data, failure, err := ReadReviewThreads(ctx, p.api, ref, headSha, limits, func(file PositionFile) (string, bool, error) {
		return p.positionPatch(ctx, ref, file)
	})
	return resultOf(data, failure, err)
}

// asViewer runs a read that names the signed-in user of host in its request:
// with the username the latest viewer read on the host returned, which one
// request reads first when there is none. An answer that names another user
// replaces the kept username, and the read runs once more with it.
func asViewer[T any](p *GitLabProvider, ctx context.Context, host string, viewerOf func(T) string,
	read func(me string) (T, *forge.ForgeFailure, error)) (T, *forge.ForgeFailure, error) {
	var zero T
	me, known := p.keptViewer(host)
	if !known {
		named, failure, err := ReadViewerName(ctx, p.api, host)
		if err != nil {
			return zero, nil, err
		}
		if failure != nil {
			return zero, failure, nil
		}
		me, known = named, true
		p.rememberViewer(host, me)
	}
	result, failure, err := read(me)
	if err != nil {
		return zero, nil, err
	}
	if failure != nil || viewerOf(result) == me {
		return result, failure, nil
	}
	answered := viewerOf(result)
	p.rememberViewer(host, answered)
	return read(answered)
}

// keptViewer is the username the latest viewer read on host returned.
func (p *GitLabProvider) keptViewer(host string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	value, ok := p.viewers[host]
	return value, ok
}

// rememberViewer keeps one host's signed-in username.
func (p *GitLabProvider) rememberViewer(host, username string) {
	p.mu.Lock()
	p.viewers[host] = username
	p.mu.Unlock()
}

// status reads the status of merge requests on one host with one GraphQL query,
// halving the batch while GitLab refuses it as too complex, then reads each one's
// closing issues unless its update time is the one they were read at.
func (p *GitLabProvider) status(ctx context.Context, refs []forge.ChangeRequestRef, jobs int,
	allJobs bool) (map[forge.ChangeRequestKey]forge.Result[forge.ChangeRequestSnapshot], error) {
	results := map[forge.ChangeRequestKey]forge.Result[forge.ChangeRequestSnapshot]{}
	host := refs[0].Repository.Host
	variables := map[string]any{"jobs": jobs}
	for index, ref := range refs {
		project, err := CheckedProject(ref)
		if err != nil {
			return nil, err
		}
		variables["p"+jsInt(index)] = project
		variables["i"+jsInt(index)] = jsInt(ref.Number)
	}
	read := p.api.Graphql(ctx, host, StatusQuery(len(refs)), variables)
	if read.Err != nil {
		return nil, read.Err
	}
	if !read.OK {
		if read.Failure.Code == forge.FailureTooLarge && len(refs) > 1 {
			half := (len(refs) + 1) / 2
			for _, part := range [][]forge.ChangeRequestRef{refs[:half], refs[half:]} {
				nested, err := p.status(ctx, part, jobs, allJobs)
				if err != nil {
					return nil, err
				}
				for key, result := range nested {
					results[key] = result
				}
			}
			return results, nil
		}
		for _, ref := range refs {
			results[forge.ChangeRequestKeyOf(ref)] = forge.Failed[forge.ChangeRequestSnapshot](*read.Failure)
		}
		return results, nil
	}
	data, ok := asObject(read.Body)
	if !ok {
		for _, ref := range refs {
			results[forge.ChangeRequestKeyOf(ref)] = forge.Failed[forge.ChangeRequestSnapshot](
				*unavailable("unexpected GitLab response to the status read"))
		}
		return results, nil
	}
	viewer := StatusViewer(data)
	for index, ref := range refs {
		key := forge.ChangeRequestKeyOf(ref)
		projectValue := data["m"+jsInt(index)]
		var project *ProjectNode
		ok := true
		if projectValue != nil {
			project, ok = ParseProjectNode(projectValue)
		}
		switch {
		case !ok:
			results[key] = forge.Failed[forge.ChangeRequestSnapshot](*unavailable("unexpected GitLab response to the status read"))
		case project == nil || project.MergeRequest == nil:
			results[key] = forge.Failed[forge.ChangeRequestSnapshot](*notFound("merge request " + jsInt(ref.Number) + " was not found"))
		default:
			parts := StatusParts{Ref: ref, FastForwardOnly: project.FastForwardOnly, Viewer: viewer, Node: *project.MergeRequest}
			snapshot, err := p.snapshot(ctx, parts, allJobs)
			if err != nil {
				return nil, err
			}
			results[key] = snapshot
		}
	}
	return results, nil
}

// snapshot completes one merge request's snapshot with the rest of its jobs, when
// asked for, and its closing issues, asking GitLab to check its conflicts when it
// has not since a change.
func (p *GitLabProvider) snapshot(ctx context.Context, parts StatusParts, allJobs bool) (forge.Result[forge.ChangeRequestSnapshot], error) {
	ref, node := parts.Ref, parts.Node
	jobs := []JobNode{}
	var page *pageInfo
	if node.HeadPipeline != nil && node.HeadPipeline.Jobs != nil {
		jobs = append(jobs, node.HeadPipeline.Jobs.Nodes...)
		copied := node.HeadPipeline.Jobs.pageInfo
		page = &copied
	}
	bytes := jsJSONBytes(node)
	for allJobs && page != nil && page.HasNextPage {
		if page.EndCursor == nil {
			return forge.Failed[forge.ChangeRequestSnapshot](*unavailable("GitLab job pagination did not advance")), nil
		}
		project, err := CheckedProject(ref)
		if err != nil {
			return forge.Result[forge.ChangeRequestSnapshot]{}, err
		}
		variables := map[string]any{"path": project, "iid": jsInt(ref.Number), "cursor": *page.EndCursor}
		read := p.api.Graphql(ctx, ref.Repository.Host, JobsQuery, variables)
		if read.Err != nil {
			return forge.Result[forge.ChangeRequestSnapshot]{}, read.Err
		}
		if !read.OK {
			return forge.Failed[forge.ChangeRequestSnapshot](*read.Failure), nil
		}
		bytes += jsJSONBytes(read.Body)
		if bytes > p.limits.MaxOutputBytes {
			return forge.Failed[forge.ChangeRequestSnapshot](forge.ForgeFailure{Code: forge.FailureTooLarge,
				Message: "the checks of merge request " + jsInt(ref.Number) + " exceed maxOutputBytes"}), nil
		}
		next, ok := ParseJobsPage(read.Body)
		if !ok || next == nil || next.Jobs == nil {
			return forge.Failed[forge.ChangeRequestSnapshot](*unavailable("unexpected GitLab response to the job read")), nil
		}
		currentHead := ""
		if node.DiffRefs != nil {
			currentHead = node.DiffRefs.HeadSha
		}
		nextHead := ""
		if next.HeadSha != nil {
			nextHead = *next.HeadSha
		}
		if jsLower(nextHead) != jsLower(currentHead) || next.HeadSha == nil && node.DiffRefs != nil {
			return forge.Failed[forge.ChangeRequestSnapshot](*unavailable(
				"the merge request head moved while its checks were read")), nil
		}
		jobs = append(jobs, next.Jobs.Nodes...)
		copied := next.Jobs.pageInfo
		page = &copied
	}
	// A REST read asks GitLab to check the merge request again, whose outcome a
	// later poll reads; the snapshot reports unknown.
	if NeedsMergeCheck(node) {
		path, err := MergeRequestPath(ref)
		if err != nil {
			return forge.Result[forge.ChangeRequestSnapshot]{}, err
		}
		read := p.api.Rest(ctx, ref.Repository.Host, path)
		if read.Err != nil {
			return forge.Result[forge.ChangeRequestSnapshot]{}, read.Err
		}
	}
	closing, err := p.closingIssues(ctx, ref, node.UpdatedAt)
	if err != nil {
		return forge.Result[forge.ChangeRequestSnapshot]{}, err
	}
	parts.Jobs = jobs
	parts.JobsTruncated = page != nil && page.HasNextPage
	parts.ClosingIssues = closing.issues
	parts.ClosingIssuesTruncated = closing.truncated
	snapshot, failure := SnapshotOf(parts)
	if failure != nil {
		return forge.Failed[forge.ChangeRequestSnapshot](*failure), nil
	}
	return forge.Read(snapshot), nil
}

// closingIssues is the issues a merge request closes. GitLab derives them from
// its description and commit messages, and changing either changes its update
// time, so a list read at the same update time is reused. A failed read keeps the
// last list, or none, marked truncated.
func (p *GitLabProvider) closingIssues(ctx context.Context, ref forge.ChangeRequestRef, updatedAt string) (closingIssuesEntry, error) {
	key := forge.ChangeRequestKeyOf(ref)
	p.mu.Lock()
	kept, hasKept := p.closing[key]
	p.mu.Unlock()
	if hasKept && kept.updatedAt == updatedAt {
		return kept, nil
	}
	path, err := MergeRequestPath(ref)
	if err != nil {
		return closingIssuesEntry{}, err
	}
	read := p.api.Rest(ctx, ref.Repository.Host, path+"/closes_issues?per_page="+jsInt(closingIssuesRead+1))
	if read.Err != nil {
		return closingIssuesEntry{}, read.Err
	}
	var listed ClosingIssues
	found := false
	if read.OK {
		listed, found = ClosingIssuesOf(read.Body, closingIssuesRead)
	}
	if !found {
		issues := []forge.ChangeRequestIssue{}
		if hasKept {
			issues = kept.issues
		}
		return closingIssuesEntry{updatedAt: updatedAt, issues: issues, truncated: true}, nil
	}
	entry := closingIssuesEntry{updatedAt: updatedAt, issues: listed.Issues, truncated: listed.Truncated}
	p.mu.Lock()
	p.closing[key] = entry
	p.mu.Unlock()
	return entry, nil
}

// positionPatch is one file's patch in the diff a thread position names: from the
// diff version when GitLab keeps its files, else by comparing the file's text at
// the position's merge base and head, where a missing file reads as empty.
func (p *GitLabProvider) positionPatch(ctx context.Context, ref forge.ChangeRequestRef, file PositionFile) (string, bool, error) {
	if file.Version != nil {
		files, err := p.versionFiles(ctx, ref, *file.Version)
		if err != nil {
			return "", false, err
		}
		if files != nil {
			if patch, present := files[file.NewPath]; present && patch.Diff != "" {
				return patch.Diff, true, nil
			}
			if patch, present := files[file.OldPath]; present && patch.Diff != "" {
				return patch.Diff, true, nil
			}
		}
	}
	key := string(forge.ChangeRequestKeyOf(ref)) + ":" + file.BaseSha + ".." + file.HeadSha + ":" + file.NewPath
	files, err := p.cached(key, func() (map[string]VersionFile, bool, error) {
		text := func(commit, path string) (string, int, error) {
			value, failure, err := FileTextOf(ctx, p.api, ref, commit, path)
			if err != nil {
				return "", textFailed, err
			}
			if failure != nil {
				if failure.Code == forge.FailureNotFound {
					return "", textMissing, nil
				}
				return "", textFailed, nil
			}
			return value, textOK, nil
		}
		before, beforeState, err := text(file.BaseSha, file.OldPath)
		if err != nil {
			return nil, false, err
		}
		if beforeState == textFailed {
			return nil, false, nil
		}
		if beforeState == textMissing {
			before = ""
		}
		after, afterState, err := text(file.HeadSha, file.NewPath)
		if err != nil {
			return nil, false, err
		}
		if afterState == textFailed {
			return nil, false, nil
		}
		if afterState == textMissing {
			after = ""
		}
		diff := TextPatch("a/"+file.OldPath, "b/"+file.NewPath, before, after)
		return map[string]VersionFile{file.NewPath: {OldPath: file.OldPath, NewPath: file.NewPath, Diff: diff}}, true, nil
	})
	if err != nil {
		return "", false, err
	}
	if files == nil {
		return "", false, nil
	}
	if patch, present := files[file.NewPath]; present {
		return patch.Diff, true, nil
	}
	return "", false, nil
}

// versionFiles is the changed files of one diff version by their path on either
// side, which never change, kept with the patches of outdated threads. A file's
// new path names it over another file's old path, so after `a → b` and `b → c`
// the path `b` names the first file.
func (p *GitLabProvider) versionFiles(ctx context.Context, ref forge.ChangeRequestRef, version int) (map[string]VersionFile, error) {
	return p.cached(string(forge.ChangeRequestKeyOf(ref))+"@"+jsInt(version), func() (map[string]VersionFile, bool, error) {
		readText := func(commit, path string) (string, *forge.ForgeFailure, error) {
			return FileTextOf(ctx, p.api, ref, commit, path)
		}
		files, ok, err := VersionFileDiffs(ctx, p.api, ref, version, readText)
		if err != nil {
			return nil, false, err
		}
		if !ok {
			return nil, false, nil
		}
		byPath := map[string]VersionFile{}
		for _, file := range files {
			byPath[file.OldPath] = VersionFile{OldPath: file.OldPath, NewPath: file.NewPath, Diff: file.Diff}
		}
		for _, file := range files {
			byPath[file.NewPath] = VersionFile{OldPath: file.OldPath, NewPath: file.NewPath, Diff: file.Diff}
		}
		return byPath, true, nil
	})
}

// filesOf reads the changed files of the merge request's diff versions for
// comment positions.
func (p *GitLabProvider) filesOf(ctx context.Context, ref forge.ChangeRequestRef) VersionFiles {
	return func(version int) (map[string]VersionFile, bool, error) {
		files, err := p.versionFiles(ctx, ref, version)
		if err != nil {
			return nil, false, err
		}
		return files, files != nil, nil
	}
}

// cached reads one cache entry, or fills it from read unless the read fails;
// concurrent callers of one key share one fill.
func (p *GitLabProvider) cached(key string, read func() (map[string]VersionFile, bool, error)) (map[string]VersionFile, error) {
	p.mu.Lock()
	if kept, present := p.versions[key]; present {
		p.touchLocked(key)
		files := kept.files
		p.mu.Unlock()
		return files, nil
	}
	if pending, present := p.filling[key]; present {
		p.mu.Unlock()
		<-pending.done
		if !pending.found {
			return nil, nil
		}
		return pending.files, nil
	}
	fill := &fileFill{done: make(chan struct{})}
	p.filling[key] = fill
	p.mu.Unlock()
	files, found, err := read()
	p.mu.Lock()
	if err == nil && found {
		p.storeLocked(key, files)
		fill.found = true
		fill.files = files
	}
	delete(p.filling, key)
	p.mu.Unlock()
	close(fill.done)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, nil
	}
	return files, nil
}

// touchLocked marks one cache entry as most recently read.
func (p *GitLabProvider) touchLocked(key string) {
	for index, entry := range p.versionOrder {
		if entry == key {
			p.versionOrder = append(p.versionOrder[:index:index], p.versionOrder[index+1:]...)
			break
		}
	}
	p.versionOrder = append(p.versionOrder, key)
}

// storeLocked keeps one cache entry, then drops the least recently read entries
// over the limit; an entry over the limit by itself serves this read only.
func (p *GitLabProvider) storeLocked(key string, files map[string]VersionFile) {
	// A file listed under both of its paths counts once.
	unique := map[VersionFile]bool{}
	for _, file := range files {
		unique[file] = true
	}
	bytes := 0
	for file := range unique {
		bytes += len(file.Diff)
	}
	if bytes > p.limits.MaxCachedVersionBytes {
		return
	}
	p.touchLocked(key)
	p.versions[key] = &cachedFiles{bytes: bytes, files: files}
	p.versionBytes += bytes
	for _, kept := range append([]string{}, p.versionOrder...) {
		if p.versionBytes <= p.limits.MaxCachedVersionBytes {
			break
		}
		entry, present := p.versions[kept]
		if !present {
			continue
		}
		delete(p.versions, kept)
		p.versionBytes -= entry.bytes
		p.versionOrder = removeKey(p.versionOrder, kept)
	}
}

// removeKey removes one key from a key order.
func removeKey(values []string, key string) []string {
	for index, entry := range values {
		if entry == key {
			return append(values[:index:index], values[index+1:]...)
		}
	}
	return values
}

// writable refuses a write to a host this provider does not serve. It reports an
// error when headSha is given and is not a full commit object name, which callers
// check before they write.
func (p *GitLabProvider) writable(ref forge.ChangeRequestRef, headSha *string) (*forge.ForgeActionFailure, error) {
	if failure := p.hostFailure(ref.Repository.Host); failure != nil {
		return &forge.ForgeActionFailure{Code: forge.ActionFailed, Message: failure.Message}, nil
	}
	if headSha != nil && !IsCommit(*headSha) {
		return nil, errMessage("forge-gitlab: invalid head commit " + jsQuote(*headSha))
	}
	return nil, nil
}

// hostFailure refuses a host this provider does not serve.
func (p *GitLabProvider) hostFailure(host string) *forge.ForgeFailure {
	if p.serves(host) {
		return nil
	}
	return &forge.ForgeFailure{Code: forge.FailureUnavailable,
		Message: "forge-gitlab does not serve " + host + "; add it to the provider's hosts setting"}
}

// serves reports whether host is one this provider serves.
func (p *GitLabProvider) serves(host string) bool { return p.served[jsLower(host)] }

// resultOf renders one read as a forge result: a failure, or the value.
func resultOf[T any](value T, failure *forge.ForgeFailure, err error) forge.Result[T] {
	if err != nil {
		return forge.Failed[T](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: err.Error()})
	}
	if failure != nil {
		return forge.Failed[T](*failure)
	}
	return forge.Read(value)
}

// viewerResult renders one viewer read.
func viewerResult(list forge.ForgeViewerList, failure *forge.ForgeFailure, err error) forge.Result[forge.ForgeViewerList] {
	return resultOf(list, failure, err)
}

// boolText is `String(boolean)`.
func boolText(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

// errMessage is an error with a fixed message.
func errMessage(message string) error { return &messageError{message: message} }

// messageError is an error with a fixed message.
type messageError struct{ message string }

func (e *messageError) Error() string { return e.message }
