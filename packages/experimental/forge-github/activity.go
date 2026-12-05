// Port of DSH packages/experimental/forge-github/src/activity.ts.
//
// Pull request activity through GraphQL: the latest timeline entries as
// comments, reviews, commits, and changes of state.

package forgegithub

import (
	"context"
	"strconv"
	"strings"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// activityEntries is the most entries one read lists, GitHub's connection
// maximum.
const activityEntries = 100

const activityAccount = "__typename login avatarUrl(size: 48)"

// stateEvents are timeline events that carry only their time and the account
// that caused them.
var stateEvents = []string{
	"MergedEvent", "ClosedEvent", "ReopenedEvent", "ReadyForReviewEvent", "ConvertToDraftEvent", "HeadRefForcePushedEvent",
	"AutoMergeEnabledEvent", "AutoMergeDisabledEvent",
}

// activityQuery reads the latest timeline entries of one pull request, with the
// fields that decide whether the viewer may comment.
var activityQuery = buildActivityQuery()

func buildActivityQuery() string {
	stateSelections := make([]string, 0, len(stateEvents))
	for _, event := range stateEvents {
		stateSelections = append(stateSelections, "... on "+event+" { createdAt actor { "+activityAccount+" } }")
	}
	return `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    isArchived viewerPermission
    pullRequest(number: $number) {
      locked merged
      timelineItems(last: ` + strconv.Itoa(activityEntries) + `, itemTypes: [
        PULL_REQUEST_COMMIT, ISSUE_COMMENT, PULL_REQUEST_REVIEW, REVIEW_REQUESTED_EVENT, RENAMED_TITLE_EVENT, MERGED_EVENT, CLOSED_EVENT,
        REOPENED_EVENT, READY_FOR_REVIEW_EVENT, CONVERT_TO_DRAFT_EVENT, HEAD_REF_FORCE_PUSHED_EVENT, AUTO_MERGE_ENABLED_EVENT,
        AUTO_MERGE_DISABLED_EVENT
      ]) {
        pageInfo { hasPreviousPage }
        nodes {
          __typename
          ... on PullRequestCommit { commit { oid messageHeadline committedDate author { user { ` + activityAccount + ` } } } }
          ... on IssueComment { createdAt url body author { ` + activityAccount + ` } }
          ... on PullRequestReview { createdAt submittedAt url body state author { ` + activityAccount + ` } comments { totalCount } }
          ... on ReviewRequestedEvent {
            createdAt actor { ` + activityAccount + ` } requestedReviewer { ... on Actor { login } ... on Team { combinedSlug } }
          }
          ... on RenamedTitleEvent { createdAt actor { ` + activityAccount + ` } previousTitle currentTitle }
          ` + strings.Join(stateSelections, "\n          ") + `
        }
      }
    }
  }
}`
}

// readActivity reads the latest 100 entries of a pull request's timeline in one
// request.
func readActivity(read GraphqlReader, ref forge.ChangeRequestRef, signal context.Context) (forge.ChangeRequestActivity, *forge.ForgeFailure, error) {
	repository, err := CheckedRepository(ref)
	if err != nil {
		return forge.ChangeRequestActivity{}, nil, err
	}
	body, failure, readErr := read(signal, []string{
		"api", "graphql", "--hostname", repository.Host, "-f", "query=" + activityQuery,
		"-f", "owner=" + repository.Owner, "-f", "name=" + repository.Name, "-F", "number=" + itoa(ref.Number),
	})
	if readErr != nil {
		return forge.ChangeRequestActivity{}, nil, readErr
	}
	if failure != nil {
		return forge.ChangeRequestActivity{}, failure, nil
	}
	activity, ok := decodeActivity(body)
	if !ok {
		return forge.ChangeRequestActivity{}, &forge.ForgeFailure{Code: forge.FailureUnavailable,
			Message: "unexpected GitHub response to the activity read"}, nil
	}
	if activity == nil {
		return forge.ChangeRequestActivity{}, &forge.ForgeFailure{Code: forge.FailureNotFound,
			Message: "pull request " + itoa(ref.Number) + " was not found"}, nil
	}
	impliedAfter := len(activity.Nodes)
	if activity.Merged {
		impliedAfter = -1
		for index := len(activity.Nodes) - 1; index >= 0; index-- {
			if activity.Nodes[index] != nil && activity.Nodes[index].Typename == "ReopenedEvent" {
				impliedAfter = index
				break
			}
		}
	}
	items := []forge.ChangeRequestActivityItem{}
	for index, node := range activity.Nodes {
		if node == nil || (node.Typename == "ClosedEvent" && index > impliedAfter) {
			continue
		}
		item, ok := activityItemOf(node)
		if !ok {
			continue
		}
		items = append(items, item)
	}
	return forge.ChangeRequestActivity{Items: items, Truncated: activity.HasPreviousPage,
		ViewerCanComment: viewerMayComment(activity.IsArchived, activity.ViewerPermission, activity.Locked)}, nil, nil
}

// activityEntry is one timeline entry of any mapped type.
type activityEntry struct {
	Typename        string
	CreatedAt       string
	SubmittedAt     *string
	URL             string
	Body            string
	State           string
	Author          *actor
	Actor           *actor
	CommentCount    int
	CommitOid       string
	MessageHeadline string
	CommittedDate   string
	CommitAuthor    *actor
	RequestedLogin  *string
	RequestedSlug   *string
	PreviousTitle   string
	CurrentTitle    string
}

// activityAnswer is the validated activity answer.
type activityAnswer struct {
	IsArchived       bool
	ViewerPermission *string
	Locked           bool
	Merged           bool
	HasPreviousPage  bool
	Nodes            []*activityEntry
}

// decodeActivity validates activityQuery's answer; a nil result with ok
// reports a missing repository or pull request.
func decodeActivity(body any) (*activityAnswer, bool) {
	object, ok := asObject(body)
	if !ok {
		return nil, false
	}
	data, ok := asObject(object["data"])
	if !ok {
		return nil, false
	}
	rawRepository, exists := data["repository"]
	if !exists {
		return nil, false
	}
	if rawRepository == nil {
		return nil, true
	}
	repository, ok := asObject(rawRepository)
	if !ok {
		return nil, false
	}
	answer := &activityAnswer{}
	if answer.IsArchived, ok = asBool(repository["isArchived"]); !ok {
		return nil, false
	}
	permission := nullableString(repository, "viewerPermission")
	if permission.bad {
		return nil, false
	}
	answer.ViewerPermission = permission.value
	rawPull, exists := repository["pullRequest"]
	if !exists {
		return nil, false
	}
	if rawPull == nil {
		return nil, true
	}
	pull, ok := asObject(rawPull)
	if !ok {
		return nil, false
	}
	if answer.Locked, ok = asBool(pull["locked"]); !ok {
		return nil, false
	}
	if answer.Merged, ok = asBool(pull["merged"]); !ok {
		return nil, false
	}
	items, ok := asObject(pull["timelineItems"])
	if !ok {
		return nil, false
	}
	info, ok := asObject(items["pageInfo"])
	if !ok {
		return nil, false
	}
	if answer.HasPreviousPage, ok = asBool(info["hasPreviousPage"]); !ok {
		return nil, false
	}
	rawNodes, ok := asArray(items["nodes"])
	if !ok {
		return nil, false
	}
	for _, raw := range rawNodes {
		if raw == nil {
			answer.Nodes = append(answer.Nodes, nil)
			continue
		}
		entry, ok := decodeActivityEntry(raw)
		if !ok {
			return nil, false
		}
		answer.Nodes = append(answer.Nodes, &entry)
	}
	return answer, true
}

// decodeActivityEntry validates one timeline entry of the discriminated union.
func decodeActivityEntry(value any) (activityEntry, bool) {
	object, ok := asObject(value)
	if !ok {
		return activityEntry{}, false
	}
	typename, ok := asString(object["__typename"])
	if !ok {
		return activityEntry{}, false
	}
	entry := activityEntry{Typename: typename}
	accountOf := func(raw any) (*actor, bool) {
		if raw == nil {
			return nil, true
		}
		parsed, ok := decodeActor(raw)
		if !ok {
			return nil, false
		}
		return &parsed, true
	}
	switch typename {
	case "PullRequestCommit":
		commit, ok := asObject(object["commit"])
		if !ok {
			return activityEntry{}, false
		}
		if entry.CommitOid, ok = asString(commit["oid"]); !ok {
			return activityEntry{}, false
		}
		if entry.MessageHeadline, ok = asString(commit["messageHeadline"]); !ok {
			return activityEntry{}, false
		}
		if entry.CommittedDate, ok = asString(commit["committedDate"]); !ok {
			return activityEntry{}, false
		}
		if rawAuthor, exists := commit["author"]; exists && rawAuthor != nil {
			author, ok := asObject(rawAuthor)
			if !ok {
				return activityEntry{}, false
			}
			if rawUser, exists := author["user"]; exists {
				user, ok := accountOf(rawUser)
				if !ok {
					return activityEntry{}, false
				}
				entry.CommitAuthor = user
			} else {
				return activityEntry{}, false
			}
		} else if !exists {
			return activityEntry{}, false
		}
	case "IssueComment":
		if entry.CreatedAt, ok = asString(object["createdAt"]); !ok {
			return activityEntry{}, false
		}
		if entry.URL, ok = asString(object["url"]); !ok {
			return activityEntry{}, false
		}
		if entry.Body, ok = asString(object["body"]); !ok {
			return activityEntry{}, false
		}
		if raw, exists := object["author"]; !exists {
			return activityEntry{}, false
		} else if entry.Author, ok = accountOf(raw); !ok {
			return activityEntry{}, false
		}
	case "PullRequestReview":
		if entry.CreatedAt, ok = asString(object["createdAt"]); !ok {
			return activityEntry{}, false
		}
		submitted := nullableString(object, "submittedAt")
		if submitted.bad {
			return activityEntry{}, false
		}
		entry.SubmittedAt = submitted.value
		if entry.URL, ok = asString(object["url"]); !ok {
			return activityEntry{}, false
		}
		if entry.Body, ok = asString(object["body"]); !ok {
			return activityEntry{}, false
		}
		if entry.State, ok = asString(object["state"]); !ok {
			return activityEntry{}, false
		}
		if raw, exists := object["author"]; !exists {
			return activityEntry{}, false
		} else if entry.Author, ok = accountOf(raw); !ok {
			return activityEntry{}, false
		}
		comments, ok := asObject(object["comments"])
		if !ok {
			return activityEntry{}, false
		}
		if entry.CommentCount, ok = asNonNegativeInt(comments["totalCount"]); !ok {
			return activityEntry{}, false
		}
	case "ReviewRequestedEvent":
		if entry.CreatedAt, ok = asString(object["createdAt"]); !ok {
			return activityEntry{}, false
		}
		if raw, exists := object["actor"]; !exists {
			return activityEntry{}, false
		} else if entry.Actor, ok = accountOf(raw); !ok {
			return activityEntry{}, false
		}
		if rawReviewer, exists := object["requestedReviewer"]; exists && rawReviewer != nil {
			reviewer, ok := asObject(rawReviewer)
			if !ok {
				return activityEntry{}, false
			}
			if rawLogin, exists := reviewer["login"]; exists {
				if entry.RequestedLogin, ok = asStringPtr(rawLogin); !ok {
					return activityEntry{}, false
				}
			}
			if rawSlug, exists := reviewer["combinedSlug"]; exists {
				if entry.RequestedSlug, ok = asStringPtr(rawSlug); !ok {
					return activityEntry{}, false
				}
			}
		} else if !exists {
			return activityEntry{}, false
		}
	case "RenamedTitleEvent":
		if entry.CreatedAt, ok = asString(object["createdAt"]); !ok {
			return activityEntry{}, false
		}
		if raw, exists := object["actor"]; !exists {
			return activityEntry{}, false
		} else if entry.Actor, ok = accountOf(raw); !ok {
			return activityEntry{}, false
		}
		if entry.PreviousTitle, ok = asString(object["previousTitle"]); !ok {
			return activityEntry{}, false
		}
		if entry.CurrentTitle, ok = asString(object["currentTitle"]); !ok {
			return activityEntry{}, false
		}
	default:
		known := false
		for _, event := range stateEvents {
			if event == typename {
				known = true
				break
			}
		}
		if !known {
			return activityEntry{}, false
		}
		if entry.CreatedAt, ok = asString(object["createdAt"]); !ok {
			return activityEntry{}, false
		}
		if raw, exists := object["actor"]; !exists {
			return activityEntry{}, false
		} else if entry.Actor, ok = accountOf(raw); !ok {
			return activityEntry{}, false
		}
	}
	return entry, true
}

// asStringPtr narrows a present string member.
func asStringPtr(value any) (*string, bool) {
	text, ok := asString(value)
	if !ok {
		return nil, false
	}
	return &text, true
}

// activityItemOf maps one timeline entry; the second result is false for a
// review that is not submitted.
func activityItemOf(node *activityEntry) (forge.ChangeRequestActivityItem, bool) {
	accountOf := func(value *actor) *forge.ForgeCommentAuthor {
		if value == nil {
			return nil
		}
		bot := value.Typename == "Bot" || strings.HasSuffix(value.Login, "[bot]")
		return &forge.ForgeCommentAuthor{Login: value.Login, AvatarURL: value.AvatarURL, Bot: bot}
	}
	switch node.Typename {
	case "PullRequestCommit":
		return forge.ChangeRequestActivityItem{Kind: forge.ActivityCommit, At: node.CommittedDate,
			Actor: accountOf(node.CommitAuthor), Sha: node.CommitOid, Title: node.MessageHeadline}, true
	case "IssueComment":
		return forge.ChangeRequestActivityItem{Kind: forge.ActivityComment, At: node.CreatedAt,
			Actor: accountOf(node.Author), Body: node.Body, URL: stringPtr(node.URL)}, true
	case "PullRequestReview":
		verdict, known := verdicts[node.State]
		if !known {
			return forge.ChangeRequestActivityItem{}, false
		}
		at := node.CreatedAt
		if node.SubmittedAt != nil {
			at = *node.SubmittedAt
		}
		return forge.ChangeRequestActivityItem{Kind: forge.ActivityReview, At: at, Actor: accountOf(node.Author),
			Verdict: verdict, Body: node.Body, Comments: node.CommentCount, URL: stringPtr(node.URL)}, true
	case "ReviewRequestedEvent":
		reviewer := node.RequestedSlug
		if reviewer == nil {
			reviewer = node.RequestedLogin
		}
		return forge.ChangeRequestActivityItem{Kind: forge.ActivityReviewRequested, At: node.CreatedAt,
			Actor: accountOf(node.Actor), Reviewer: reviewer}, true
	case "RenamedTitleEvent":
		return forge.ChangeRequestActivityItem{Kind: forge.ActivityRenamed, At: node.CreatedAt,
			Actor: accountOf(node.Actor), From: node.PreviousTitle, To: node.CurrentTitle}, true
	case "MergedEvent":
		return forge.ChangeRequestActivityItem{Kind: forge.ActivityMerged, At: node.CreatedAt, Actor: accountOf(node.Actor)}, true
	case "ClosedEvent":
		return forge.ChangeRequestActivityItem{Kind: forge.ActivityClosed, At: node.CreatedAt, Actor: accountOf(node.Actor)}, true
	case "ReopenedEvent":
		return forge.ChangeRequestActivityItem{Kind: forge.ActivityReopened, At: node.CreatedAt, Actor: accountOf(node.Actor)}, true
	case "ReadyForReviewEvent":
		return forge.ChangeRequestActivityItem{Kind: forge.ActivityReadyForReview, At: node.CreatedAt, Actor: accountOf(node.Actor)}, true
	case "ConvertToDraftEvent":
		return forge.ChangeRequestActivityItem{Kind: forge.ActivityConvertedToDraft, At: node.CreatedAt, Actor: accountOf(node.Actor)}, true
	case "HeadRefForcePushedEvent":
		return forge.ChangeRequestActivityItem{Kind: forge.ActivityForcePushed, At: node.CreatedAt, Actor: accountOf(node.Actor)}, true
	case "AutoMergeEnabledEvent":
		return forge.ChangeRequestActivityItem{Kind: forge.ActivityAutoMergeEnabled, At: node.CreatedAt, Actor: accountOf(node.Actor)}, true
	case "AutoMergeDisabledEvent":
		return forge.ChangeRequestActivityItem{Kind: forge.ActivityAutoMergeDisabled, At: node.CreatedAt, Actor: accountOf(node.Actor)}, true
	}
	return forge.ChangeRequestActivityItem{}, false
}

// stringPtr returns a pointer to value.
func stringPtr(value string) *string { return &value }

// viewerMayComment reports whether GitHub's two general refusals leave the
// signed-in user free to comment on a pull request.
func viewerMayComment(isArchived bool, viewerPermission *string, locked bool) bool {
	if isArchived {
		return false
	}
	if !locked {
		return true
	}
	permission := ""
	if viewerPermission != nil {
		permission = *viewerPermission
	}
	return permission == "ADMIN" || permission == "MAINTAIN" || permission == "WRITE"
}
