// Port of DSH packages/experimental/forge-gitlab/src/status.ts.
//
// GitLab merge request status through GraphQL, mapped to forge snapshots.

package forgegitlab

import (
	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// PeoplePage is the reviewers and approvers read per merge request; GitLab
// counts list sizes toward a query's complexity.
const PeoplePage = 20

// PollJobs is the jobs of the head pipeline a status poll reads; `fetchChecks`
// reads the rest.
const PollJobs = 50

// JobPage is the jobs per page of a complete check read.
const JobPage = 100

// checksPassStrategy is the automatic merge strategy that merges once every
// merge check passes, as `availableAutoMergeStrategies` names it.
const checksPassStrategy = "merge_when_checks_pass"

// jobFields are the job fields every job page reads.
const jobFields = "name status allowFailure stage { name } webPath startedAt finishedAt"

// MergeRequestFragment reads the merge request fields one status read takes;
// `$jobs` sizes the first page of head pipeline jobs, which leaves out jobs a
// retry replaced, since GitLab lists those beside their retries. The merge
// status comes before `diffStatsSummary`, after which GitLab 19.5 reports
// `CONFLICT` for a merge request it found mergeable.
var MergeRequestFragment = `fragment MergeRequestStatus on MergeRequest {
  iid title webUrl state draft updatedAt closedAt mergedAt
  author { username }
  sourceBranch targetBranch
  diffRefs { baseSha headSha }
  detailedMergeStatus mergeStatusEnum conflicts divergedFromTargetBranch rebaseInProgress
  autoMergeEnabled availableAutoMergeStrategies mergeUser { username }
  diffStatsSummary { additions deletions }
  squash squashOnMerge squashReadOnly approved
  resolvableDiscussionsCount resolvedDiscussionsCount
  userPermissions { canMerge pushToSourceBranch updateMergeRequest }
  approvedBy(first: ` + jsInt(PeoplePage) + `) { pageInfo { hasNextPage } nodes { username avatarUrl bot } }
  reviewers(first: ` + jsInt(PeoplePage) + `) { pageInfo { hasNextPage } nodes { username avatarUrl bot mergeRequestInteraction { reviewState } } }
  headPipeline { id status userPermissions { updatePipeline } jobs(first: $jobs, retried: false) { pageInfo { hasNextPage endCursor } nodes { ` + jobFields + ` } } }
}`

// JobsQuery reads the following page of head pipeline jobs, without jobs a
// retry replaced; variables `path`, `iid`, and `cursor` are strings.
var JobsQuery = `query($path: ID!, $iid: String!, $cursor: String!) {
  project(fullPath: $path) { mergeRequest(iid: $iid) { diffRefs { headSha } headPipeline { jobs(first: ` + jsInt(JobPage) + `, after: $cursor, retried: false) {
    pageInfo { hasNextPage endCursor } nodes { ` + jobFields + ` } } } } }
}`

// StatusQuery builds one query that reads the signed-in user's username and the
// status of several merge requests, each under the alias `m<index>` with the
// variables `p<index>` (project path) and `i<index>` (number as a string).
func StatusQuery(count int) string {
	declared := make([]string, 0, count)
	selected := make([]string, 0, count)
	for index := 0; index < count; index++ {
		declared = append(declared, "$p"+jsInt(index)+": ID!, $i"+jsInt(index)+": String!")
		selected = append(selected,
			"m"+jsInt(index)+": project(fullPath: $p"+jsInt(index)+") { mergeRequestsFfOnlyEnabled mergeRequest(iid: $i"+jsInt(index)+") { ...MergeRequestStatus } }")
	}
	arguments := append([]string{"$jobs: Int!"}, declared...)
	fields := append([]string{"currentUser { username }"}, selected...)
	return "query(" + joinStrings(arguments, ", ") + ") {\n  " + joinStrings(fields, "\n  ") + "\n}\n" + MergeRequestFragment
}

// joinStrings joins values with separator.
func joinStrings(values []string, separator string) string {
	result := ""
	for index, value := range values {
		if index > 0 {
			result += separator
		}
		result += value
	}
	return result
}

// JobNode is one job as GitLab returned it.
type JobNode struct {
	Name         string
	Status       *string
	AllowFailure bool
	Stage        *string
	WebPath      *string
	StartedAt    *string
	FinishedAt   *string
}

// personNode is one account as GitLab returned it.
type personNode struct {
	Username  string
	AvatarURL *string
	Bot       bool
}

// reviewerNode is one reviewer with their review state.
type reviewerNode struct {
	personNode
	ReviewState *string
}

// pageInfo is one connection's page cursor.
type pageInfo struct {
	HasNextPage bool
	EndCursor   *string
}

// personPage is one page of accounts.
type personPage struct {
	pageInfo
	Nodes []personNode
}

// reviewerPage is one page of reviewers.
type reviewerPage struct {
	pageInfo
	Nodes []reviewerNode
}

// jobPage is one page of jobs.
type jobPage struct {
	pageInfo
	Nodes []JobNode
}

// diffRefs are the commits one status read reports.
type diffRefs struct {
	BaseSha *string
	HeadSha string
}

// diffStats are the line counts of one status read.
type diffStats struct {
	Additions int
	Deletions int
}

// headPipeline is the head commit's pipeline.
type headPipeline struct {
	ID             string
	Status         string
	UpdatePipeline bool
	Jobs           *jobPage
}

// MergeRequestNode is one merge request as MergeRequestFragment reads it.
type MergeRequestNode struct {
	Iid                          string
	Title                        string
	WebURL                       string
	State                        string
	Draft                        bool
	UpdatedAt                    string
	ClosedAt                     *string
	MergedAt                     *string
	Author                       *string
	SourceBranch                 string
	TargetBranch                 string
	DiffRefs                     *diffRefs
	DiffStats                    *diffStats
	DetailedMergeStatus          *string
	MergeStatusEnum              *string
	Conflicts                    bool
	DivergedFromTargetBranch     bool
	RebaseInProgress             bool
	AutoMergeEnabled             bool
	AvailableAutoMergeStrategies []string
	MergeUser                    *string
	Squash                       bool
	SquashOnMerge                bool
	SquashReadOnly               bool
	Approved                     bool
	ResolvableDiscussionsCount   *int
	ResolvedDiscussionsCount     *int
	CanMerge                     bool
	PushToSourceBranch           bool
	UpdateMergeRequest           bool
	ApprovedBy                   *personPage
	Reviewers                    reviewerPage
	HeadPipeline                 *headPipeline
}

// ProjectNode is one aliased project of a status query.
type ProjectNode struct {
	FastForwardOnly bool
	MergeRequest    *MergeRequestNode
}

// parsePageInfo validates one connection's page cursor.
func parsePageInfo(value any) (pageInfo, bool) {
	record, ok := asObject(value)
	if !ok {
		return pageInfo{}, false
	}
	hasNext, ok := record.requiredBoolean("hasNextPage")
	if !ok {
		return pageInfo{}, false
	}
	cursor, ok := record.optionalString("endCursor")
	if !ok {
		return pageInfo{}, false
	}
	return pageInfo{HasNextPage: hasNext, EndCursor: cursor}, true
}

// parsePerson validates one account.
func parsePerson(value any) (personNode, bool) {
	record, ok := asObject(value)
	if !ok {
		return personNode{}, false
	}
	username, ok := record.requiredString("username")
	if !ok {
		return personNode{}, false
	}
	avatar, ok := record.nullableString("avatarUrl")
	if !ok {
		return personNode{}, false
	}
	bot, ok := record.requiredBoolean("bot")
	if !ok {
		return personNode{}, false
	}
	return personNode{Username: username, AvatarURL: avatar, Bot: bot}, true
}

// parseJob validates one job.
func parseJob(value any) (JobNode, bool) {
	record, ok := asObject(value)
	if !ok {
		return JobNode{}, false
	}
	name, ok := record.requiredString("name")
	if !ok {
		return JobNode{}, false
	}
	status, ok := record.nullableString("status")
	if !ok {
		return JobNode{}, false
	}
	allowFailure, ok := record.requiredBoolean("allowFailure")
	if !ok {
		return JobNode{}, false
	}
	stageValue, present := record["stage"]
	if !present {
		return JobNode{}, false
	}
	var stage *string
	if stageValue != nil {
		stageRecord, ok := asObject(stageValue)
		if !ok {
			return JobNode{}, false
		}
		name, ok := stageRecord.requiredString("name")
		if !ok {
			return JobNode{}, false
		}
		stage = &name
	}
	webPath, ok := record.nullableString("webPath")
	if !ok {
		return JobNode{}, false
	}
	startedAt, ok := record.nullableString("startedAt")
	if !ok {
		return JobNode{}, false
	}
	finishedAt, ok := record.nullableString("finishedAt")
	if !ok {
		return JobNode{}, false
	}
	return JobNode{Name: name, Status: status, AllowFailure: allowFailure, Stage: stage, WebPath: webPath,
		StartedAt: startedAt, FinishedAt: finishedAt}, true
}

// parseJobPage validates one page of jobs.
func parseJobPage(value any) (jobPage, bool) {
	record, ok := asObject(value)
	if !ok {
		return jobPage{}, false
	}
	info, ok := parsePageInfo(record["pageInfo"])
	if !ok {
		return jobPage{}, false
	}
	nodes, ok := record.requiredArray("nodes")
	if !ok {
		return jobPage{}, false
	}
	jobs := make([]JobNode, 0, len(nodes))
	for _, entry := range nodes {
		job, ok := parseJob(entry)
		if !ok {
			return jobPage{}, false
		}
		jobs = append(jobs, job)
	}
	return jobPage{pageInfo: info, Nodes: jobs}, true
}

// parseReviewerPage validates one page of reviewers.
func parseReviewerPage(value any) (reviewerPage, bool) {
	record, ok := asObject(value)
	if !ok {
		return reviewerPage{}, false
	}
	info, ok := parsePageInfo(record["pageInfo"])
	if !ok {
		return reviewerPage{}, false
	}
	nodes, ok := record.requiredArray("nodes")
	if !ok {
		return reviewerPage{}, false
	}
	reviewers := make([]reviewerNode, 0, len(nodes))
	for _, entry := range nodes {
		person, ok := parsePerson(entry)
		if !ok {
			return reviewerPage{}, false
		}
		record, _ := asObject(entry)
		interaction, present := record["mergeRequestInteraction"]
		if !present {
			return reviewerPage{}, false
		}
		var state *string
		if interaction != nil {
			interactionRecord, ok := asObject(interaction)
			if !ok {
				return reviewerPage{}, false
			}
			state, ok = interactionRecord.nullableString("reviewState")
			if !ok {
				return reviewerPage{}, false
			}
		}
		reviewers = append(reviewers, reviewerNode{personNode: person, ReviewState: state})
	}
	return reviewerPage{pageInfo: info, Nodes: reviewers}, true
}

// parsePersonPage validates one page of accounts.
func parsePersonPage(value any) (personPage, bool) {
	record, ok := asObject(value)
	if !ok {
		return personPage{}, false
	}
	info, ok := parsePageInfo(record["pageInfo"])
	if !ok {
		return personPage{}, false
	}
	nodes, ok := record.requiredArray("nodes")
	if !ok {
		return personPage{}, false
	}
	people := make([]personNode, 0, len(nodes))
	for _, entry := range nodes {
		person, ok := parsePerson(entry)
		if !ok {
			return personPage{}, false
		}
		people = append(people, person)
	}
	return personPage{pageInfo: info, Nodes: people}, true
}

// ParseMergeRequestNode validates one merge request of a status answer.
func ParseMergeRequestNode(value any) (MergeRequestNode, bool) {
	record, ok := asObject(value)
	if !ok {
		return MergeRequestNode{}, false
	}
	node := MergeRequestNode{}
	for _, field := range []struct {
		key    string
		target *string
	}{
		{"iid", &node.Iid}, {"title", &node.Title}, {"webUrl", &node.WebURL}, {"state", &node.State}, {"updatedAt", &node.UpdatedAt},
		{"sourceBranch", &node.SourceBranch}, {"targetBranch", &node.TargetBranch},
	} {
		value, ok := record.requiredString(field.key)
		if !ok {
			return MergeRequestNode{}, false
		}
		*field.target = value
	}
	for _, field := range []struct {
		key    string
		target *bool
	}{
		{"draft", &node.Draft}, {"conflicts", &node.Conflicts}, {"divergedFromTargetBranch", &node.DivergedFromTargetBranch},
		{"rebaseInProgress", &node.RebaseInProgress}, {"autoMergeEnabled", &node.AutoMergeEnabled}, {"squash", &node.Squash},
		{"squashOnMerge", &node.SquashOnMerge}, {"squashReadOnly", &node.SquashReadOnly}, {"approved", &node.Approved},
	} {
		value, ok := record.requiredBoolean(field.key)
		if !ok {
			return MergeRequestNode{}, false
		}
		*field.target = value
	}
	for _, field := range []struct {
		key    string
		target **string
	}{
		{"closedAt", &node.ClosedAt}, {"mergedAt", &node.MergedAt}, {"detailedMergeStatus", &node.DetailedMergeStatus},
		{"mergeStatusEnum", &node.MergeStatusEnum},
	} {
		value, ok := record.nullableString(field.key)
		if !ok {
			return MergeRequestNode{}, false
		}
		*field.target = value
	}
	for _, field := range []struct {
		key    string
		target **int
	}{
		{"resolvableDiscussionsCount", &node.ResolvableDiscussionsCount}, {"resolvedDiscussionsCount", &node.ResolvedDiscussionsCount},
	} {
		value, ok := record.nullableInteger(field.key)
		if !ok {
			return MergeRequestNode{}, false
		}
		*field.target = value
	}
	// author
	authorValue, present := record["author"]
	if !present {
		return MergeRequestNode{}, false
	}
	if authorValue != nil {
		authorRecord, ok := asObject(authorValue)
		if !ok {
			return MergeRequestNode{}, false
		}
		username, ok := authorRecord.requiredString("username")
		if !ok {
			return MergeRequestNode{}, false
		}
		node.Author = &username
	}
	// diffRefs
	refsValue, present := record["diffRefs"]
	if !present {
		return MergeRequestNode{}, false
	}
	if refsValue != nil {
		refsRecord, ok := asObject(refsValue)
		if !ok {
			return MergeRequestNode{}, false
		}
		base, ok := refsRecord.nullableString("baseSha")
		if !ok {
			return MergeRequestNode{}, false
		}
		head, ok := refsRecord.requiredString("headSha")
		if !ok {
			return MergeRequestNode{}, false
		}
		node.DiffRefs = &diffRefs{BaseSha: base, HeadSha: head}
	}
	// diffStatsSummary
	statsValue, present := record["diffStatsSummary"]
	if !present {
		return MergeRequestNode{}, false
	}
	if statsValue != nil {
		statsRecord, ok := asObject(statsValue)
		if !ok {
			return MergeRequestNode{}, false
		}
		additions, ok := statsRecord.requiredInteger("additions")
		if !ok {
			return MergeRequestNode{}, false
		}
		deletions, ok := statsRecord.requiredInteger("deletions")
		if !ok {
			return MergeRequestNode{}, false
		}
		node.DiffStats = &diffStats{Additions: additions, Deletions: deletions}
	}
	// availableAutoMergeStrategies
	strategies, present, ok := record.nullableArray("availableAutoMergeStrategies")
	if !present || !ok {
		return MergeRequestNode{}, false
	}
	node.AvailableAutoMergeStrategies = []string{}
	for _, entry := range strategies {
		strategy, ok := entry.(string)
		if !ok {
			return MergeRequestNode{}, false
		}
		node.AvailableAutoMergeStrategies = append(node.AvailableAutoMergeStrategies, strategy)
	}
	// mergeUser
	mergeUserValue, present := record["mergeUser"]
	if !present {
		return MergeRequestNode{}, false
	}
	if mergeUserValue != nil {
		mergeUserRecord, ok := asObject(mergeUserValue)
		if !ok {
			return MergeRequestNode{}, false
		}
		username, ok := mergeUserRecord.requiredString("username")
		if !ok {
			return MergeRequestNode{}, false
		}
		node.MergeUser = &username
	}
	// userPermissions
	permissions, ok := record.requiredObject("userPermissions")
	if !ok {
		return MergeRequestNode{}, false
	}
	for _, field := range []struct {
		key    string
		target *bool
	}{
		{"canMerge", &node.CanMerge}, {"pushToSourceBranch", &node.PushToSourceBranch}, {"updateMergeRequest", &node.UpdateMergeRequest},
	} {
		value, ok := permissions.requiredBoolean(field.key)
		if !ok {
			return MergeRequestNode{}, false
		}
		*field.target = value
	}
	// approvedBy
	approvedValue, present := record["approvedBy"]
	if !present {
		return MergeRequestNode{}, false
	}
	if approvedValue != nil {
		page, ok := parsePersonPage(approvedValue)
		if !ok {
			return MergeRequestNode{}, false
		}
		node.ApprovedBy = &page
	}
	// reviewers
	reviewersValue, present := record["reviewers"]
	if !present {
		return MergeRequestNode{}, false
	}
	reviewers, ok := parseReviewerPage(reviewersValue)
	if !ok {
		return MergeRequestNode{}, false
	}
	node.Reviewers = reviewers
	// headPipeline
	pipelineValue, present := record["headPipeline"]
	if !present {
		return MergeRequestNode{}, false
	}
	if pipelineValue != nil {
		pipelineRecord, ok := asObject(pipelineValue)
		if !ok {
			return MergeRequestNode{}, false
		}
		id, ok := pipelineRecord.requiredString("id")
		if !ok {
			return MergeRequestNode{}, false
		}
		status, ok := pipelineRecord.requiredString("status")
		if !ok {
			return MergeRequestNode{}, false
		}
		pipelinePermissions, ok := pipelineRecord.requiredObject("userPermissions")
		if !ok {
			return MergeRequestNode{}, false
		}
		updatePipeline, ok := pipelinePermissions.requiredBoolean("updatePipeline")
		if !ok {
			return MergeRequestNode{}, false
		}
		jobsValue, present := pipelineRecord["jobs"]
		if !present {
			return MergeRequestNode{}, false
		}
		pipeline := &headPipeline{ID: id, Status: status, UpdatePipeline: updatePipeline}
		if jobsValue != nil {
			jobs, ok := parseJobPage(jobsValue)
			if !ok {
				return MergeRequestNode{}, false
			}
			pipeline.Jobs = &jobs
		}
		node.HeadPipeline = pipeline
	}
	return node, true
}

// ParseProjectNode validates one aliased project of a status answer; the first
// result is nil for a null project.
func ParseProjectNode(value any) (*ProjectNode, bool) {
	record, ok := asObject(value)
	if !ok {
		return nil, false
	}
	fastForwardOnly, ok := record.requiredBoolean("mergeRequestsFfOnlyEnabled")
	if !ok {
		return nil, false
	}
	mergeValue, present := record["mergeRequest"]
	if !present {
		return nil, false
	}
	project := &ProjectNode{FastForwardOnly: fastForwardOnly}
	if mergeValue != nil {
		merge, ok := ParseMergeRequestNode(mergeValue)
		if !ok {
			return nil, false
		}
		project.MergeRequest = &merge
	}
	return project, true
}

// JobsPageSchema is the following page of head pipeline jobs as JobsQuery reads
// it: the head commit and the jobs page, or nil when GitLab answered with
// neither.
type JobsPage struct {
	HeadSha *string
	Jobs    *jobPage
}

// ParseJobsPage validates the answer to JobsQuery.
func ParseJobsPage(body any) (*JobsPage, bool) {
	record, ok := asObject(body)
	if !ok {
		return nil, false
	}
	projectValue, present := record["project"]
	if !present {
		return nil, false
	}
	if projectValue == nil {
		return nil, true
	}
	project, ok := asObject(projectValue)
	if !ok {
		return nil, false
	}
	mergeValue, present := project["mergeRequest"]
	if !present {
		return nil, false
	}
	if mergeValue == nil {
		return nil, true
	}
	merge, ok := asObject(mergeValue)
	if !ok {
		return nil, false
	}
	page := &JobsPage{}
	refsValue, present := merge["diffRefs"]
	if !present {
		return nil, false
	}
	if refsValue != nil {
		refs, ok := asObject(refsValue)
		if !ok {
			return nil, false
		}
		head, ok := refs.requiredString("headSha")
		if !ok {
			return nil, false
		}
		page.HeadSha = &head
	}
	pipelineValue, present := merge["headPipeline"]
	if !present {
		return nil, false
	}
	if pipelineValue != nil {
		pipeline, ok := asObject(pipelineValue)
		if !ok {
			return nil, false
		}
		jobsValue, present := pipeline["jobs"]
		if !present {
			return nil, false
		}
		if jobsValue != nil {
			jobs, ok := parseJobPage(jobsValue)
			if !ok {
				return nil, false
			}
			page.Jobs = &jobs
		}
	}
	return page, true
}

// StatusViewer reads the signed-in user's username from the answer to a status
// query.
func StatusViewer(data map[string]any) *string {
	record, ok := asObject(data["currentUser"])
	if !ok {
		return nil
	}
	username, ok := record.requiredString("username")
	if !ok {
		return nil
	}
	return &username
}

// undecidedStatuses are merge statuses during which GitLab has not decided
// whether the merge request can merge.
var undecidedStatuses = map[string]bool{"UNCHECKED": true, "CHECKING": true, "PREPARING": true, "APPROVALS_SYNCING": true}

// uncheckedConflictStatuses are conflict states GitLab has not checked since
// the merge request or its target changed. GitLab checks them again only when a
// REST read of the merge request asks it to, and meanwhile reports its last
// outcome, such as `CONFLICT`.
var uncheckedConflictStatuses = map[string]bool{"UNCHECKED": true, "CANNOT_BE_MERGED_RECHECK": true}

// NeedsMergeCheck reports whether GitLab has not checked the merge request for
// conflicts since it or its target changed, so a REST read should ask it to.
func NeedsMergeCheck(node MergeRequestNode) bool {
	return node.MergeStatusEnum != nil && uncheckedConflictStatuses[*node.MergeStatusEnum]
}

// AwaitedReviewStates are the review states of a reviewer whose review is still
// awaited, in declaration order.
var AwaitedReviewStates = []string{"UNREVIEWED", "REVIEW_STARTED"}

// reviewVerdicts maps the review state of a reviewer who gave a review to their
// outcome; the order is the one DSH's object literal keeps.
var reviewVerdicts = []struct {
	state   string
	verdict forge.ReviewVerdict
}{
	{"REVIEWED", forge.VerdictCommented},
	{"REQUESTED_CHANGES", forge.VerdictChangesRequested},
	{"APPROVED", forge.VerdictApproved},
	{"UNAPPROVED", forge.VerdictDismissed},
}

// GivenReviewStates are the review states of a reviewer who gave a review.
var GivenReviewStates = []string{"REVIEWED", "REQUESTED_CHANGES", "APPROVED", "UNAPPROVED"}

// ReviewerInteraction is one reviewer's review state as GitLab returns it with a
// merge request.
type ReviewerInteraction struct {
	// ReviewState is the reviewer's interaction with the merge request, nil
	// when GitLab reports none.
	ReviewState *string
}

// ReviewedMergeRequest is the approval and reviewers of a merge request, which
// decide its aggregate review outcome with its merge status.
type ReviewedMergeRequest struct {
	// Approved says whether GitLab reports the merge request approved.
	Approved bool
	// Reviewers are the reviewers GitLab listed.
	Reviewers []ReviewerInteraction
}

// StatusParts is a merge request whose status is known, and the parts of it read
// elsewhere.
type StatusParts struct {
	// Ref is the merge request.
	Ref forge.ChangeRequestRef
	// FastForwardOnly says whether the project merges by fast-forward only.
	FastForwardOnly bool
	// Viewer is the username of the signed-in user, nil when GitLab named none.
	Viewer *string
	// Node is the merge request node.
	Node MergeRequestNode
	// Jobs are every job read for the head pipeline, in GitLab's order.
	Jobs []JobNode
	// JobsTruncated says whether GitLab listed more jobs than Jobs holds.
	JobsTruncated bool
	// ClosingIssues are the issues the merge request closes, in GitLab's order.
	ClosingIssues []forge.ChangeRequestIssue
	// ClosingIssuesTruncated says whether GitLab listed more closing issues.
	ClosingIssuesTruncated bool
}

// SnapshotOf maps a merge request to a forge snapshot. GitLab's open, closed,
// merged, and locked states map to open, closed, merged, and open; the merge
// status decides mergeability: a status GitLab has not decided or not checked
// since a change is unknown, whatever `conflicts` and `CONFLICT` say, and
// `CONFLICT` is conflicting even while `conflicts` is false. Every job of the
// head pipeline names the pipeline as its rerun, since GitLab retries a
// pipeline's failed and cancelled jobs together. GitLab updates a head branch
// only by rebasing it onto the target branch, which a user who can push to the
// head branch may start while the branches have diverged without conflicts and
// no rebase runs.
func SnapshotOf(parts StatusParts) (forge.ChangeRequestSnapshot, *forge.ForgeFailure) {
	ref, node := parts.Ref, parts.Node
	if node.DiffRefs == nil {
		return forge.ChangeRequestSnapshot{}, unavailable("merge request " + jsInt(ref.Number) + " has no diff yet")
	}
	state := forge.StateOpen
	switch node.State {
	case "merged":
		state = forge.StateMerged
	case "closed":
		state = forge.StateClosed
	}
	status := "UNCHECKED"
	if node.DetailedMergeStatus != nil {
		status = *node.DetailedMergeStatus
	}
	undecided := undecidedStatuses[status] || NeedsMergeCheck(node) ||
		(node.MergeStatusEnum != nil && *node.MergeStatusEnum == "CHECKING")
	mergeability := forge.Mergeable
	if undecided {
		mergeability = forge.Unknown
	} else if node.Conflicts || status == "CONFLICT" {
		mergeability = forge.Conflicting
	}
	isOpen := state == forge.StateOpen
	var rerun *forge.ForgeCheckID
	if node.HeadPipeline != nil {
		id := forge.ForgeCheckID(node.HeadPipeline.ID)
		rerun = &id
	}
	rebase := isOpen && node.DivergedFromTargetBranch && !node.RebaseInProgress && mergeability != forge.Conflicting &&
		node.PushToSourceBranch
	reviewed := ReviewedMergeRequest{Approved: node.Approved, Reviewers: make([]ReviewerInteraction, 0, len(node.Reviewers.Nodes))}
	for _, reviewer := range node.Reviewers.Nodes {
		reviewed.Reviewers = append(reviewed.Reviewers, ReviewerInteraction{ReviewState: reviewer.ReviewState})
	}
	branchUpdates := []forge.BranchUpdateMethod{}
	if rebase {
		branchUpdates = append(branchUpdates, forge.BranchUpdateRebase)
	}
	reviewers, reviewersTruncated := reviewersOf(node, ref.Repository.Host)
	checks := make([]forge.ChangeRequestCheck, 0, len(parts.Jobs))
	for _, job := range parts.Jobs {
		checks = append(checks, checkOf(ref.Repository.Host, job, rerun))
	}
	var closedAt *string
	switch state {
	case forge.StateMerged:
		closedAt = node.MergedAt
		if closedAt == nil {
			closedAt = node.ClosedAt
		}
	case forge.StateClosed:
		closedAt = node.ClosedAt
	}
	snapshot := forge.ChangeRequestSnapshot{
		Ref: ref, URL: node.WebURL, Title: node.Title, State: state, Draft: node.Draft,
		Author: node.Author, HeadBranch: node.SourceBranch, HeadSha: node.DiffRefs.HeadSha,
		BaseBranch: node.TargetBranch, BaseSha: node.DiffRefs.BaseSha,
		Additions: 0, Deletions: 0,
		Mergeability:   mergeability,
		MergeReady:     isOpen && !node.Draft && status == "MERGEABLE" && mergeability == forge.Mergeable && node.CanMerge,
		MergeMethods:   mergeMethods(parts.FastForwardOnly, node),
		AutoMerge:      autoMergeOf(parts, isOpen),
		BranchUpdates:  branchUpdates,
		ReviewDecision: reviewDecision(reviewed, &status),
		Reviewers:      reviewers, ReviewersTruncated: reviewersTruncated,
		CanRequestReviews:      isOpen && node.UpdateMergeRequest,
		Checks:                 checks,
		ChecksRollup:           rollup(pipelineStatus(node)),
		ChecksTruncated:        parts.JobsTruncated,
		CanRerunChecks:         isOpen && node.HeadPipeline != nil && node.HeadPipeline.UpdatePipeline,
		UnresolvedThreads:      unresolvedThreads(node),
		ThreadsTruncated:       false,
		ClosingIssues:          parts.ClosingIssues,
		ClosingIssuesTruncated: parts.ClosingIssuesTruncated,
		UpdatedAt:              node.UpdatedAt,
		ClosedAt:               closedAt,
	}
	if node.DiffStats != nil {
		snapshot.Additions = node.DiffStats.Additions
		snapshot.Deletions = node.DiffStats.Deletions
	}
	return snapshot, nil
}

// pipelineStatus is the head pipeline's status, nil without one.
func pipelineStatus(node MergeRequestNode) *string {
	if node.HeadPipeline == nil {
		return nil
	}
	status := node.HeadPipeline.Status
	return &status
}

// unresolvedThreads counts the counted review threads that are unresolved.
func unresolvedThreads(node MergeRequestNode) int {
	resolvable, resolved := 0, 0
	if node.ResolvableDiscussionsCount != nil {
		resolvable = *node.ResolvableDiscussionsCount
	}
	if node.ResolvedDiscussionsCount != nil {
		resolved = *node.ResolvedDiscussionsCount
	}
	return max(0, resolvable-resolved)
}

// mergeMethods are the methods a merge may use: the project's fast-forward
// setting decides between a merge commit and a rebase, and the merge request's
// squash setting adds or forces squashing, with GitLab's default for the merge
// request first.
func mergeMethods(fastForwardOnly bool, node MergeRequestNode) []forge.MergeMethod {
	base := forge.MergeMethodMerge
	if fastForwardOnly {
		base = forge.MergeMethodRebase
	}
	if node.SquashReadOnly {
		if node.SquashOnMerge {
			return []forge.MergeMethod{forge.MergeMethodSquash}
		}
		return []forge.MergeMethod{base}
	}
	if node.Squash {
		return []forge.MergeMethod{forge.MergeMethodSquash, base}
	}
	return []forge.MergeMethod{base, forge.MergeMethodSquash}
}

// autoMergeOf is how a merge request stands with GitLab's automatic merge, which
// counts as on only while the merge request is open. Its method is the one a
// merge uses then: squashing when GitLab reports that the merge squashes, else
// the project's merge commit or fast-forward. It can be turned on while the
// merge request is open and not a draft, the signed-in user may merge it, and
// GitLab lists the strategy that waits for every merge check as available.
func autoMergeOf(parts StatusParts, isOpen bool) *forge.ChangeRequestAutoMerge {
	node := parts.Node
	enabled := isOpen && node.AutoMergeEnabled
	mayMerge := node.CanMerge
	authored := node.Author != nil && parts.Viewer != nil && *node.Author == *parts.Viewer
	autoMerge := &forge.ChangeRequestAutoMerge{
		Enabled:   enabled,
		Method:    nil,
		EnabledBy: nil,
		CanEnable: isOpen && !node.Draft && !node.AutoMergeEnabled && mayMerge &&
			containsString(node.AvailableAutoMergeStrategies, checksPassStrategy),
		CanDisable: enabled && (mayMerge || authored),
	}
	if enabled {
		method := forge.MergeMethodMerge
		if node.SquashOnMerge {
			method = forge.MergeMethodSquash
		} else if parts.FastForwardOnly {
			method = forge.MergeMethodRebase
		}
		autoMerge.Method = &method
		autoMerge.EnabledBy = node.MergeUser
	}
	return autoMerge
}

// containsString reports whether values holds value.
func containsString(values []string, value string) bool {
	for _, entry := range values {
		if entry == value {
			return true
		}
	}
	return false
}

// reviewDecision decides a merge request's aggregate review outcome: a reviewer
// who requested changes decides first, then an approval, then GitLab's demand
// for one. status is the merge request's `detailedMergeStatus`, nil for a read
// that does not select it, which then reports a demanded approval as `none`.
func reviewDecision(node ReviewedMergeRequest, status *string) forge.ReviewDecision {
	for _, reviewer := range node.Reviewers {
		if reviewer.ReviewState != nil && *reviewer.ReviewState == "REQUESTED_CHANGES" {
			return forge.DecisionChangesRequested
		}
	}
	if node.Approved {
		return forge.DecisionApproved
	}
	if status != nil && *status == "NOT_APPROVED" {
		return forge.DecisionReviewRequired
	}
	return forge.DecisionNone
}

// reviewersOf lists reviewers in GitLab's order, then approvers who are not
// reviewers; the author is never listed.
func reviewersOf(node MergeRequestNode, host string) ([]forge.ChangeRequestReviewer, bool) {
	author := ""
	if node.Author != nil {
		author = jsLower(*node.Author)
	}
	listed := []forge.ChangeRequestReviewer{}
	seen := map[string]bool{}
	add := func(login string, entry forge.ChangeRequestReviewer) {
		key := jsLower(login)
		if key == author || seen[key] {
			return
		}
		seen[key] = true
		listed = append(listed, entry)
	}
	for _, reviewer := range node.Reviewers.Nodes {
		requested, verdict := ReviewStateOf(reviewer.ReviewState)
		kind := forge.ReviewerUser
		if reviewer.Bot {
			kind = forge.ReviewerBot
		}
		add(reviewer.Username, forge.ChangeRequestReviewer{
			Kind: kind, Login: reviewer.Username, AvatarURL: AvatarURLOf(host, reviewer.AvatarURL),
			Requested: requested, CodeOwner: false, Verdict: verdict, ReviewedSha: nil,
		})
	}
	if node.ApprovedBy != nil {
		for _, approver := range node.ApprovedBy.Nodes {
			kind := forge.ReviewerUser
			if approver.Bot {
				kind = forge.ReviewerBot
			}
			verdict := forge.VerdictApproved
			add(approver.Username, forge.ChangeRequestReviewer{
				Kind: kind, Login: approver.Username, AvatarURL: AvatarURLOf(host, approver.AvatarURL),
				Requested: false, CodeOwner: false, Verdict: &verdict, ReviewedSha: nil,
			})
		}
	}
	truncated := node.Reviewers.HasNextPage || (node.ApprovedBy != nil && node.ApprovedBy.HasNextPage)
	return listed, truncated
}

// ReviewStateOf reads one reviewer's review state; a reviewer GitLab reports no
// state for has not reviewed. It returns whether the review is still awaited and
// the outcome of the reviewer's latest review.
func ReviewStateOf(state *string) (bool, *forge.ReviewVerdict) {
	reviewState := "UNREVIEWED"
	if state != nil {
		reviewState = *state
	}
	requested := false
	for _, awaited := range AwaitedReviewStates {
		if awaited == reviewState {
			requested = true
			break
		}
	}
	return requested, verdictOf(reviewState)
}

// verdictOf maps a reviewer state to the outcome of their latest review; states
// outside the documented set read as none.
func verdictOf(state string) *forge.ReviewVerdict {
	for _, entry := range reviewVerdicts {
		if entry.state == state {
			verdict := entry.verdict
			return &verdict
		}
	}
	return nil
}

// checkOf maps one job to a check. A failed job allowed to fail is neutral, as
// GitLab shows it passing with a warning; a manual job allowed to fail is
// skipped, and one that blocks the pipeline is pending until someone runs it.
func checkOf(host string, job JobNode, rerun *forge.ForgeCheckID) forge.ChangeRequestCheck {
	var url *string
	if job.WebPath != nil {
		resolved := "https://" + host + *job.WebPath
		url = &resolved
	}
	return forge.ChangeRequestCheck{
		Name: job.Name, State: jobState(job), URL: url, Workflow: job.Stage,
		StartedAt: job.StartedAt, CompletedAt: job.FinishedAt, Rerun: rerun,
	}
}

// jobState maps a job status to a check state; statuses outside the documented
// set read as pending.
func jobState(job JobNode) forge.CheckState {
	status := ""
	if job.Status != nil {
		status = *job.Status
	}
	switch status {
	case "SUCCESS":
		return forge.CheckSuccess
	case "FAILED":
		if job.AllowFailure {
			return forge.CheckNeutral
		}
		return forge.CheckFailure
	case "CANCELED", "CANCELING":
		return forge.CheckCancelled
	case "SKIPPED":
		return forge.CheckSkipped
	case "MANUAL":
		if job.AllowFailure {
			return forge.CheckSkipped
		}
		return forge.CheckPending
	}
	return forge.CheckPending
}

// Rollup maps a pipeline status to the combined check outcome; statuses outside
// the documented set read as pending, and a merge request without a pipeline has
// no checks.
func Rollup(status *string) forge.ChecksRollup {
	if status == nil {
		return forge.RollupNone
	}
	switch *status {
	case "SUCCESS", "SKIPPED":
		return forge.RollupSuccess
	case "FAILED", "CANCELED":
		return forge.RollupFailure
	}
	return forge.RollupPending
}

// rollup is Rollup for a value.
func rollup(status *string) forge.ChecksRollup { return Rollup(status) }

// ClosingIssues is the issues a merge request closes: the ones whose page names
// a project, up to limit, and whether more were listed.
type ClosingIssues struct {
	Issues    []forge.ChangeRequestIssue
	Truncated bool
}

// ClosingIssuesOf maps the REST list of issues a merge request closes, keeping
// the ones whose page names a project.
func ClosingIssuesOf(body any, limit int) (ClosingIssues, bool) {
	list, ok := body.([]any)
	if !ok {
		return ClosingIssues{}, false
	}
	issues := []forge.ChangeRequestIssue{}
	for _, entry := range list {
		record, ok := asObject(entry)
		if !ok {
			return ClosingIssues{}, false
		}
		iid, ok := record.requiredInteger("iid")
		if !ok {
			return ClosingIssues{}, false
		}
		title, ok := record.requiredString("title")
		if !ok {
			return ClosingIssues{}, false
		}
		state, ok := record.requiredString("state")
		if !ok {
			return ClosingIssues{}, false
		}
		url, ok := record.requiredString("web_url")
		if !ok {
			return ClosingIssues{}, false
		}
		location, parsed := ParseIssueURL(url)
		if !parsed {
			continue
		}
		issueState := "open"
		if state == "closed" {
			issueState = "closed"
		}
		issues = append(issues, forge.ChangeRequestIssue{
			Repository: RepositoryOf(location.GitLabLocation), Number: iid, Title: title, State: issueState, URL: url,
		})
	}
	kept := issues
	if len(issues) > limit {
		kept = issues[:limit]
	}
	return ClosingIssues{Issues: kept, Truncated: len(issues) > limit}, true
}
