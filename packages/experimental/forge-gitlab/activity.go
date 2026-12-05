// Port of DSH packages/experimental/forge-gitlab/src/activity.ts.
//
// Merge request activity: the latest notes through GraphQL and the state
// changes through REST, mapped to the entries of the forge contract.

package forgegitlab

import (
	"context"
	"regexp"
	"sort"
	"strings"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// ActivityPage is the most entries one read returns, and the most notes and the
// most state changes it reads: GitLab's page maximum.
const ActivityPage = 100

// ActivityQuery reads the latest notes of one merge request, oldest first, with
// the signed-in user's right to add a note and the project's id; variables
// `path` and `iid` are strings. `position` is set on a note of a diff thread,
// and `systemNoteMetadata.action` names what a system note records, whatever
// language its sentence is in.
var ActivityQuery = `query($path: ID!, $iid: String!) {
  project(fullPath: $path) {
    id
    mergeRequest(iid: $iid) {
      userPermissions { createNote }
      notes(last: ` + jsInt(ActivityPage) + `) {
        pageInfo { hasPreviousPage }
        nodes { system body createdAt url author { username avatarUrl bot } position { positionType } systemNoteMetadata { action } }
      }
    }
  }
}`

var (
	// mentionPattern matches a username after `@`, as GitLab writes an account
	// in a system note.
	mentionPattern = regexp.MustCompile(`@(?:[\w.][\w.-]*[\w-]|\w)`)
	// draftMarkPattern matches a draft mark that was set or cleared.
	draftMarkPattern = regexp.MustCompile(`^marked this merge request as \*\*(draft|ready)\*\*$`)
	// titlesAsHTML matches a title change as GitLab 19 writes it: each title
	// in a `code` element whose `span` elements mark the changed words.
	titlesAsHTML = regexp.MustCompile(`(?s)<code class="idiff">(.*?)</code>.*?<code class="idiff">(.*?)</code>`)
	// titlesAsMarkdown matches a title change as earlier versions wrote it.
	titlesAsMarkdown = regexp.MustCompile(`(?s)^changed title from \*\*(.*)\*\* to \*\*(.*)\*\*$`)
	// changedWords matches the marks around the changed words of a title in
	// titlesAsMarkdown.
	changedWords = regexp.MustCompile(`(?s)\{-(.*?)-\}|\{\+(.*?)\+\}`)
	// listedItems matches one item of the list in a note about added commits.
	listedItems = regexp.MustCompile(`(?s)<li>(.*?)</li>`)
	// listedCommit matches a list item that names one commit.
	listedCommit = regexp.MustCompile(`^([0-9a-f]{7,64}) - ([^<]*)$`)
	// autoMergeEnabled matches the note of an enabled automatic merge.
	autoMergeEnabled = regexp.MustCompile(`^enabled an automatic merge\b`)
	// autoMergeDisabled matches the note of a cancelled or aborted automatic
	// merge.
	autoMergeDisabled = regexp.MustCompile(`^(?:canceled|aborted) the automatic merge\b`)
	// blockTag matches elements whose ends separate words.
	blockTag = regexp.MustCompile(`(?i)</?(?:p|ul|ol|li|br|div)\b[^>]*>`)
	// tag matches any element.
	tag = regexp.MustCompile(`<[^>]+>`)
	// markdownLink matches a Markdown link.
	markdownLink = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	// markdownBold matches bold text.
	markdownBold = regexp.MustCompile(`\*\*(.+?)\*\*`)
	// markdownCode matches inline code.
	markdownCode = regexp.MustCompile("`([^`]*)`")
	// requestsRemoved is the clause that lists the accounts a review request
	// was withdrawn from.
	requestsRemoved = "removed review request for"
)

// ActivityNote is one note of a merge request as ActivityQuery selects it.
type ActivityNote struct {
	System       bool
	Body         string
	CreatedAt    string
	URL          *string
	Author       *personNode
	Position     *string
	SystemAction *string
}

// stateEvent is one state change of a merge request as the REST
// `resource_state_events` list reports it.
type stateEvent struct {
	State     string
	CreatedAt string
	Username  *string
	AvatarURL *string
}

// diffRun is one run of diff comments one author wrote, from the first of them.
type diffRun struct {
	first    ActivityNote
	comments int
}

// parseActivityNote validates one note.
func parseActivityNote(value any) (ActivityNote, bool) {
	record, ok := asObject(value)
	if !ok {
		return ActivityNote{}, false
	}
	system, ok := record.requiredBoolean("system")
	if !ok {
		return ActivityNote{}, false
	}
	body, ok := record.requiredString("body")
	if !ok {
		return ActivityNote{}, false
	}
	createdAt, ok := record.requiredString("createdAt")
	if !ok || !acceptedTime(createdAt) {
		return ActivityNote{}, false
	}
	url, ok := record.nullableString("url")
	if !ok {
		return ActivityNote{}, false
	}
	authorValue, present := record["author"]
	if !present {
		return ActivityNote{}, false
	}
	var author *personNode
	if authorValue != nil {
		person, ok := parsePerson(authorValue)
		if !ok {
			return ActivityNote{}, false
		}
		author = &person
	}
	positionValue, present := record["position"]
	if !present {
		return ActivityNote{}, false
	}
	var position *string
	if positionValue != nil {
		positionRecord, ok := asObject(positionValue)
		if !ok {
			return ActivityNote{}, false
		}
		text, ok := positionRecord.requiredString("positionType")
		if !ok {
			return ActivityNote{}, false
		}
		position = &text
	}
	metadataValue, present := record["systemNoteMetadata"]
	if !present {
		return ActivityNote{}, false
	}
	var action *string
	if metadataValue != nil {
		metadata, ok := asObject(metadataValue)
		if !ok {
			return ActivityNote{}, false
		}
		text, ok := metadata.nullableString("action")
		if !ok {
			return ActivityNote{}, false
		}
		action = text
	}
	return ActivityNote{System: system, Body: body, CreatedAt: createdAt, URL: url, Author: author,
		Position: position, SystemAction: action}, true
}

// acceptedTime reports whether Date.parse accepts value.
func acceptedTime(value string) bool {
	_, ok := jsDateParse(value)
	return ok
}

// parseStateEvent validates one state change.
func parseStateEvent(value any) (stateEvent, bool) {
	record, ok := asObject(value)
	if !ok {
		return stateEvent{}, false
	}
	state, ok := record.requiredString("state")
	if !ok {
		return stateEvent{}, false
	}
	createdAt, ok := record.requiredString("created_at")
	if !ok || !acceptedTime(createdAt) {
		return stateEvent{}, false
	}
	userValue, present := record["user"]
	if !present {
		return stateEvent{}, false
	}
	event := stateEvent{State: state, CreatedAt: createdAt}
	if userValue != nil {
		user, ok := asObject(userValue)
		if !ok {
			return stateEvent{}, false
		}
		username, ok := user.requiredString("username")
		if !ok {
			return stateEvent{}, false
		}
		avatar, ok := user.nullableString("avatar_url")
		if !ok {
			return stateEvent{}, false
		}
		event.Username = &username
		event.AvatarURL = avatar
	}
	return event, true
}

// parseHasPreviousPage validates `{ hasPreviousPage }`.
func parseHasPreviousPage(value any) (bool, bool) {
	record, ok := asObject(value)
	if !ok {
		return false, false
	}
	return record.requiredBoolean("hasPreviousPage")
}

// ReadActivity reads a merge request's activity through two requests: one
// GraphQL query for its latest notes and the signed-in user's right to add one,
// and one REST read of its state changes, which GitLab does not keep as notes:
// each is `merged`, `closed`, or `reopened`, and any other state GitLab records
// is an `other` entry with the state's name. A page that leaves out earlier
// notes drops the state changes before its first note, and the entries of both
// are cut to the latest ActivityPage.
func ReadActivity(ctx context.Context, api *GitLabApi, ref forge.ChangeRequestRef) (forge.ChangeRequestActivity, *forge.ForgeFailure, error) {
	host := ref.Repository.Host
	path, err := CheckedProject(ref)
	if err != nil {
		return forge.ChangeRequestActivity{}, nil, err
	}
	requestPath, err := MergeRequestPath(ref)
	if err != nil {
		return forge.ChangeRequestActivity{}, nil, err
	}
	read := api.Graphql(ctx, host, ActivityQuery, map[string]any{"path": path, "iid": jsInt(ref.Number)})
	if read.Err != nil {
		return forge.ChangeRequestActivity{}, nil, read.Err
	}
	states := api.Rest(ctx, host, requestPath+"/resource_state_events?per_page="+jsInt(ActivityPage))
	if states.Err != nil {
		return forge.ChangeRequestActivity{}, nil, states.Err
	}
	if !read.OK {
		return forge.ChangeRequestActivity{}, read.Failure, nil
	}
	record, ok := asObject(read.Body)
	if !ok {
		return forge.ChangeRequestActivity{}, unavailable("unexpected GitLab response to the activity read"), nil
	}
	projectValue, present := record["project"]
	if !present {
		return forge.ChangeRequestActivity{}, unavailable("unexpected GitLab response to the activity read"), nil
	}
	if projectValue == nil {
		return forge.ChangeRequestActivity{}, notFound("merge request " + jsInt(ref.Number) + " was not found"), nil
	}
	project, ok := asObject(projectValue)
	if !ok {
		return forge.ChangeRequestActivity{}, unavailable("unexpected GitLab response to the activity read"), nil
	}
	projectID, ok := project.requiredString("id")
	if !ok || !ProjectIDPattern.MatchString(projectID) {
		return forge.ChangeRequestActivity{}, unavailable("unexpected GitLab response to the activity read"), nil
	}
	mergeValue, present := project["mergeRequest"]
	if !present {
		return forge.ChangeRequestActivity{}, unavailable("unexpected GitLab response to the activity read"), nil
	}
	if mergeValue == nil {
		return forge.ChangeRequestActivity{}, notFound("merge request " + jsInt(ref.Number) + " was not found"), nil
	}
	merge, ok := asObject(mergeValue)
	if !ok {
		return forge.ChangeRequestActivity{}, unavailable("unexpected GitLab response to the activity read"), nil
	}
	permissions, ok := merge.requiredObject("userPermissions")
	if !ok {
		return forge.ChangeRequestActivity{}, unavailable("unexpected GitLab response to the activity read"), nil
	}
	createNote, ok := permissions.requiredBoolean("createNote")
	if !ok {
		return forge.ChangeRequestActivity{}, unavailable("unexpected GitLab response to the activity read"), nil
	}
	notesValue, ok := merge.requiredObject("notes")
	if !ok {
		return forge.ChangeRequestActivity{}, unavailable("unexpected GitLab response to the activity read"), nil
	}
	cut, ok := parseHasPreviousPage(notesValue["pageInfo"])
	if !ok {
		return forge.ChangeRequestActivity{}, unavailable("unexpected GitLab response to the activity read"), nil
	}
	nodes, ok := notesValue.requiredArray("nodes")
	if !ok {
		return forge.ChangeRequestActivity{}, unavailable("unexpected GitLab response to the activity read"), nil
	}
	notes := make([]ActivityNote, 0, len(nodes))
	for _, entry := range nodes {
		if entry == nil {
			continue
		}
		note, ok := parseActivityNote(entry)
		if !ok {
			return forge.ChangeRequestActivity{}, unavailable("unexpected GitLab response to the activity read"), nil
		}
		notes = append(notes, note)
	}
	if !states.OK {
		return forge.ChangeRequestActivity{}, states.Failure, nil
	}
	eventValues, ok := states.Body.([]any)
	if !ok {
		return forge.ChangeRequestActivity{}, unavailable("unexpected GitLab response to the state change read"), nil
	}
	events := make([]stateEvent, 0, len(eventValues))
	for _, entry := range eventValues {
		event, ok := parseStateEvent(entry)
		if !ok {
			return forge.ChangeRequestActivity{}, unavailable("unexpected GitLab response to the state change read"), nil
		}
		events = append(events, event)
	}
	since := float64(0)
	hasSince := false
	if cut && len(notes) > 0 {
		if parsed, ok := jsDateParse(notes[0].CreatedAt); ok {
			since, hasSince = parsed, true
		}
	}
	changes := make([]forge.ChangeRequestActivityItem, 0, len(events))
	for _, event := range events {
		parsed, _ := jsDateParse(event.CreatedAt)
		if hasSince && !(parsed >= since) {
			continue
		}
		changes = append(changes, stateEntry(host, event))
	}
	items := append(noteEntries(host, projectID, notes), changes...)
	// GitLab reports a note's time in whole seconds, so a note sorts before a
	// state change of its second.
	sort.SliceStable(items, func(left, right int) bool {
		leftAt, _ := jsDateParse(items[left].At)
		rightAt, _ := jsDateParse(items[right].At)
		return leftAt < rightAt
	})
	truncated := cut || len(items) > ActivityPage
	if len(items) > ActivityPage {
		items = items[len(items)-ActivityPage:]
	}
	return forge.ChangeRequestActivity{Items: items, Truncated: truncated, ViewerCanComment: createNote}, nil, nil
}

// WithListedCommitNames names the commits of activity entries in full. GitLab's
// notes list a pushed commit by an abbreviated object name; an entry whose
// abbreviation starts the name of exactly one listed commit takes that name, and
// any other entry keeps the name it has.
func WithListedCommitNames(items []forge.ChangeRequestActivityItem, commits []forge.ForgeCommit) []forge.ChangeRequestActivityItem {
	result := make([]forge.ChangeRequestActivityItem, 0, len(items))
	for _, item := range items {
		if item.Kind != forge.ActivityCommit {
			result = append(result, item)
			continue
		}
		matches := []string{}
		for _, commit := range commits {
			if strings.HasPrefix(commit.Sha, item.Sha) {
				matches = append(matches, commit.Sha)
			}
		}
		if len(matches) == 1 {
			item.Sha = matches[0]
		}
		result = append(result, item)
	}
	return result
}

// NoteEntries maps notes to activity entries, in their order.
//
// A note a person wrote outside the diff is a `comment`, with its uploads at the
// addresses GitLab serves them from. GitLab has no review that holds comments,
// so diff comments one author wrote in a row are one `review` with the verdict
// `commented`. A system note in a diff thread is left out. Any other system note
// maps by `systemNoteMetadata.action`.
func NoteEntries(host, project string, notes []ActivityNote) []forge.ChangeRequestActivityItem {
	return noteEntries(host, project, notes)
}

func noteEntries(host, project string, notes []ActivityNote) []forge.ChangeRequestActivityItem {
	items := []forge.ChangeRequestActivityItem{}
	var run *diffRun
	for _, note := range notes {
		diffComment := note.Position != nil && !note.System
		if diffComment && run != nil && sameAuthor(run.first.Author, note.Author) {
			run.comments++
			continue
		}
		if run != nil {
			items = append(items, diffReview(host, *run))
		}
		if diffComment {
			run = &diffRun{first: note, comments: 1}
		} else {
			run = nil
		}
		if note.Position != nil {
			continue
		}
		origin := originOf(host, note)
		if note.System {
			items = append(items, systemEntries(origin, note)...)
			continue
		}
		body := WithUploadAddresses(note.Body, host, project)
		items = append(items, forge.ChangeRequestActivityItem{At: origin.at, Actor: origin.actor, Kind: forge.ActivityComment,
			Body: body, URL: note.URL})
	}
	if run != nil {
		items = append(items, diffReview(host, *run))
	}
	return items
}

// sameAuthor reports whether two notes have the same author username, both nil
// counting as the same.
func sameAuthor(left, right *personNode) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return left.Username == right.Username
}

// origin is the time and the account that every entry of one note or state
// change carries.
type origin struct {
	at    string
	actor *forge.ForgeCommentAuthor
}

// stateEntry maps one state change: `merged`, `closed`, or `reopened`, or an
// `other` entry with the state's name for any other state GitLab records.
// GitLab's REST user carries no bot mark, so the actor is never marked as one.
func stateEntry(host string, event stateEvent) forge.ChangeRequestActivityItem {
	var actor *forge.ForgeCommentAuthor
	if event.Username != nil {
		actor = &forge.ForgeCommentAuthor{Login: *event.Username, AvatarURL: AvatarURLOf(host, event.AvatarURL), Bot: false}
	}
	switch event.State {
	case "merged":
		return forge.ChangeRequestActivityItem{At: event.CreatedAt, Actor: actor, Kind: forge.ActivityMerged}
	case "closed":
		return forge.ChangeRequestActivityItem{At: event.CreatedAt, Actor: actor, Kind: forge.ActivityClosed}
	case "reopened":
		return forge.ChangeRequestActivityItem{At: event.CreatedAt, Actor: actor, Kind: forge.ActivityReopened}
	}
	// GitLab's set of states is open, and a state without a kind of its own
	// reads as its name.
	return forge.ChangeRequestActivityItem{At: event.CreatedAt, Actor: actor, Kind: forge.ActivityOther, Text: event.State}
}

// originOf is the time and the author of a note.
func originOf(host string, note ActivityNote) origin {
	var actor *forge.ForgeCommentAuthor
	if note.Author != nil {
		actor = &forge.ForgeCommentAuthor{Login: note.Author.Username, AvatarURL: AvatarURLOf(host, note.Author.AvatarURL), Bot: note.Author.Bot}
	}
	return origin{at: note.CreatedAt, actor: actor}
}

// diffReview is the review entry of diff comments one author wrote in a row.
func diffReview(host string, run diffRun) forge.ChangeRequestActivityItem {
	base := originOf(host, run.first)
	return forge.ChangeRequestActivityItem{At: base.at, Actor: base.actor, Kind: forge.ActivityReview,
		Verdict: forge.VerdictCommented, Body: "", Comments: run.comments, URL: run.first.URL}
}

// systemEntries is the entries of a system note outside the diff, by the action
// GitLab records with it.
func systemEntries(base origin, note ActivityNote) []forge.ChangeRequestActivityItem {
	review := func(verdict forge.ReviewVerdict) []forge.ChangeRequestActivityItem {
		return []forge.ChangeRequestActivityItem{{At: base.at, Actor: base.actor, Kind: forge.ActivityReview,
			Verdict: verdict, Body: "", Comments: 0, URL: note.URL}}
	}
	action := ""
	if note.SystemAction != nil {
		action = *note.SystemAction
	}
	switch action {
	case "approved":
		return review(forge.VerdictApproved)
	case "requested_changes":
		return review(forge.VerdictChangesRequested)
	case "reviewed":
		return review(forge.VerdictCommented)
	case "reviewer":
		return reviewRequests(base, note.Body)
	case "title":
		return []forge.ChangeRequestActivityItem{titleEntry(base, note.Body)}
	case "commit":
		return commitEntries(base, note.Body)
	case "merge":
		return []forge.ChangeRequestActivityItem{autoMergeEntry(base, note.Body)}
	}
	// GitLab's set of actions is open: every other one, and a note without one,
	// has no kind of its own.
	return []forge.ChangeRequestActivityItem{otherEntry(base, note.Body)}
}

// otherEntry is a record with no kind of its own.
func otherEntry(base origin, markup string) forge.ChangeRequestActivityItem {
	return forge.ChangeRequestActivityItem{At: base.at, Actor: base.actor, Kind: forge.ActivityOther, Text: plainText(markup)}
}

// reviewRequests is one request for each account a reviewer note asks, then the
// clause about the requests it withdraws.
func reviewRequests(base origin, body string) []forge.ChangeRequestActivityItem {
	items := []forge.ChangeRequestActivityItem{}
	removed := strings.Index(body, requestsRemoved)
	asked := body
	if removed >= 0 {
		asked = body[:removed]
	}
	for _, mention := range mentionPattern.FindAllString(asked, -1) {
		reviewer := mention[1:]
		items = append(items, forge.ChangeRequestActivityItem{At: base.at, Actor: base.actor,
			Kind: forge.ActivityReviewRequested, Reviewer: &reviewer})
	}
	if removed >= 0 {
		items = append(items, otherEntry(base, body[removed:]))
	}
	if len(items) > 0 {
		return items
	}
	return []forge.ChangeRequestActivityItem{otherEntry(base, body)}
}

// titleEntry is a draft mark or a title change, which GitLab records under one
// action.
func titleEntry(base origin, body string) forge.ChangeRequestActivityItem {
	if mark := draftMarkPattern.FindStringSubmatch(body); mark != nil {
		kind := forge.ActivityReadyForReview
		if mark[1] == "draft" {
			kind = forge.ActivityConvertedToDraft
		}
		return forge.ChangeRequestActivityItem{At: base.at, Actor: base.actor, Kind: kind}
	}
	if html := titlesAsHTML.FindStringSubmatch(body); html != nil {
		return forge.ChangeRequestActivityItem{At: base.at, Actor: base.actor, Kind: forge.ActivityRenamed,
			From: unescaped(tag.ReplaceAllString(html[1], "")), To: unescaped(tag.ReplaceAllString(html[2], ""))}
	}
	markdown := titlesAsMarkdown.FindStringSubmatch(body)
	if markdown == nil {
		return otherEntry(base, body)
	}
	return forge.ChangeRequestActivityItem{At: base.at, Actor: base.actor, Kind: forge.ActivityRenamed,
		From: changedWords.ReplaceAllString(markdown[1], "$1$2"), To: changedWords.ReplaceAllString(markdown[2], "$1$2")}
}

// commitEntries is one entry for each item of the list in a note about added
// commits, or the note's sentence when it lists none.
func commitEntries(base origin, body string) []forge.ChangeRequestActivityItem {
	items := []forge.ChangeRequestActivityItem{}
	for _, match := range listedItems.FindAllStringSubmatch(body, -1) {
		commit := listedCommit.FindStringSubmatch(match[1])
		if commit == nil {
			items = append(items, otherEntry(base, match[1]))
			continue
		}
		items = append(items, forge.ChangeRequestActivityItem{At: base.at, Actor: base.actor, Kind: forge.ActivityCommit,
			Sha: commit[1], Title: unescaped(commit[2])})
	}
	if len(items) > 0 {
		return items
	}
	return []forge.ChangeRequestActivityItem{otherEntry(base, body)}
}

// autoMergeEntry is a change of the automatic merge, or the sentence of another
// note about merging, such as one about a merge train.
func autoMergeEntry(base origin, body string) forge.ChangeRequestActivityItem {
	if autoMergeEnabled.MatchString(body) {
		return forge.ChangeRequestActivityItem{At: base.at, Actor: base.actor, Kind: forge.ActivityAutoMergeEnabled}
	}
	if autoMergeDisabled.MatchString(body) {
		return forge.ChangeRequestActivityItem{At: base.at, Actor: base.actor, Kind: forge.ActivityAutoMergeDisabled}
	}
	return otherEntry(base, body)
}

// plainText is the sentence of a system note without the Markdown and HTML that
// GitLab writes it with: links read as their text, bold and code as their
// content, and elements as theirs, on one line.
func plainText(markup string) string {
	text := blockTag.ReplaceAllString(markup, " ")
	text = tag.ReplaceAllString(text, "")
	text = markdownLink.ReplaceAllString(text, "$1")
	text = markdownBold.ReplaceAllString(text, "$1")
	text = markdownCode.ReplaceAllString(text, "$1")
	text = unescaped(text)
	return jsTrimSpace(collapseWhitespace.ReplaceAllString(text, " "))
}

// collapseWhitespace matches a run of whitespace.
var collapseWhitespace = regexp.MustCompile(`\s+`)

// unescaped is text with the five characters GitLab escapes in the HTML of a
// system note.
func unescaped(text string) string {
	text = strings.ReplaceAll(text, "&lt;", "<")
	text = strings.ReplaceAll(text, "&gt;", ">")
	text = strings.ReplaceAll(text, "&quot;", "\"")
	text = strings.ReplaceAll(text, "&#39;", "'")
	return strings.ReplaceAll(text, "&amp;", "&")
}
