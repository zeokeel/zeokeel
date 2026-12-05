// Port of DSH packages/experimental/forge-gitlab/src/urls.ts.
//
// GitLab remote URL and merge request URL parsing, and validation of the
// project paths inlined into requests.

package forgegitlab

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// segmentPattern holds the characters GitLab permits in one group or project
// path segment.
var segmentPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// GitLabLocation is the host, namespace, and project addressed by a URL.
type GitLabLocation struct {
	// Host is the lowercase host name.
	Host string
	// Owner is the group or user namespace, with nested groups joined by `/`.
	Owner string
	// Name is the project path without a `.git` suffix.
	Name string
}

// IssueLocation is a location with a work item number.
type IssueLocation struct {
	GitLabLocation
	Number int
}

// IsSegment reports whether GitLab permits value as one group or project path
// segment and it is not a dot path.
func IsSegment(value string) bool {
	return segmentPattern.MatchString(value) && value != "." && value != ".."
}

// Location splits a namespace and project path, rejecting an empty or invalid
// segment. parts holds the path segments with the project last.
func Location(host string, parts []string) (GitLabLocation, bool) {
	if len(parts) < 2 {
		return GitLabLocation{}, false
	}
	for _, part := range parts {
		if !IsSegment(part) {
			return GitLabLocation{}, false
		}
	}
	return GitLabLocation{
		Host:  jsLower(host),
		Owner: strings.Join(parts[:len(parts)-1], "/"),
		Name:  parts[len(parts)-1],
	}, true
}

// CheckedProject validates a merge request before its project path and number
// are inlined into an API path or a GraphQL variable. It returns the project's
// full path, `namespace/project`.
func CheckedProject(ref forge.ChangeRequestRef) (string, error) {
	owner, name := ref.Repository.Owner, ref.Repository.Name
	valid := true
	for _, part := range strings.Split(owner, "/") {
		if !IsSegment(part) {
			valid = false
			break
		}
	}
	if !valid || !IsSegment(name) {
		return "", fmt.Errorf("forge-gitlab: invalid project %s", jsQuote(owner+"/"+name))
	}
	if ref.Number <= 0 {
		return "", fmt.Errorf("forge-gitlab: invalid merge request number %d", ref.Number)
	}
	return owner + "/" + name, nil
}

// MergeRequestPath is the REST path prefix of a merge request, with the
// project path percent-encoded as GitLab requires:
// `projects/<encoded path>/merge_requests/<iid>`.
func MergeRequestPath(ref forge.ChangeRequestRef) (string, error) {
	project, err := CheckedProject(ref)
	if err != nil {
		return "", err
	}
	return "projects/" + jsEncodeURIComponent(project) + "/merge_requests/" + strconv.Itoa(ref.Number), nil
}

var (
	// httpRemote matches `http(s)://[user@]host[:port]/namespace/project`.
	httpRemote = regexp.MustCompile(`(?i)^https?://(?:[^@/]+@)?([^/:]+(?::[0-9]+)?)/(.+)$`)
	// sshRemote matches `ssh://[user@]host[:port]/namespace/project` and
	// `git://host/namespace/project`.
	sshRemote = regexp.MustCompile(`(?i)^(?:ssh|git)://(?:[^@/]+@)?([^/:]+)(?::[0-9]+)?/(.+)$`)
	// scpRemote matches the scp-like `[user@]host:namespace/project`.
	scpRemote = regexp.MustCompile(`^(?:[^@/:]+@)?([^/:]+):(.+)$`)
)

// ParseRemoteURL parses a Git remote URL. It accepts
// `http(s)://[user@]host[:port]/namespace/project`,
// `ssh://[user@]host[:port]/…`, `git://host/…`, and the scp-like
// `[user@]host:namespace/project`, each with an optional `.git` suffix or
// trailing slash and with nested groups in the namespace. HTTP(S) ports belong
// to the host identity; SSH and Git transport ports do not.
func ParseRemoteURL(url string) (GitLabLocation, bool) {
	trimmed := jsTrimSpace(url)
	host, path := "", ""
	if match := httpRemote.FindStringSubmatch(trimmed); match != nil {
		host, path = match[1], match[2]
	} else if match := sshRemote.FindStringSubmatch(trimmed); match != nil {
		host, path = match[1], match[2]
	} else if match := scpRemote.FindStringSubmatch(trimmed); match != nil {
		if strings.HasPrefix(match[2], "//") {
			return GitLabLocation{}, false
		}
		host, path = match[1], match[2]
	} else {
		return GitLabLocation{}, false
	}
	path = strings.TrimRight(path, "/")
	path = stripGitSuffix(path)
	return Location(host, strings.Split(path, "/"))
}

// stripGitSuffix removes a trailing `.git`, case-insensitively.
func stripGitSuffix(path string) string {
	if len(path) < 4 || !strings.EqualFold(path[len(path)-4:], ".git") {
		return path
	}
	return path[:len(path)-4]
}

var (
	// mergeRequestURL matches `https://host/group/project/-/merge_requests/12`.
	mergeRequestURL = regexp.MustCompile(`(?i)^https?://([^/]+)/(.+?)/-/merge_requests/([0-9]+)(?:[/?#].*)?$`)
	// issueURL matches `https://host/group/project/-/issues/12` and its work
	// item pages.
	issueURL = regexp.MustCompile(`(?i)^https?://([^/]+)/(.+?)/-/(?:issues|work_items)/([0-9]+)(?:[/?#].*)?$`)
)

// ParseMergeRequestURL parses a merge request web URL such as
// `https://gitlab.com/group/project/-/merge_requests/12/diffs`.
func ParseMergeRequestURL(url string) (IssueLocation, bool) {
	match := mergeRequestURL.FindStringSubmatch(jsTrimSpace(url))
	if match == nil {
		return IssueLocation{}, false
	}
	location, ok := Location(match[1], strings.Split(match[2], "/"))
	if !ok {
		return IssueLocation{}, false
	}
	number, err := parsePositiveInt(match[3])
	if err != nil || number <= 0 {
		return IssueLocation{}, false
	}
	return IssueLocation{GitLabLocation: location, Number: number}, true
}

// ParseIssueURL parses an issue web URL such as
// `https://gitlab.com/group/project/-/issues/12`.
func ParseIssueURL(url string) (IssueLocation, bool) {
	match := issueURL.FindStringSubmatch(jsTrimSpace(url))
	if match == nil {
		return IssueLocation{}, false
	}
	location, ok := Location(match[1], strings.Split(match[2], "/"))
	if !ok {
		return IssueLocation{}, false
	}
	number, err := parsePositiveInt(match[3])
	if err != nil {
		return IssueLocation{}, false
	}
	return IssueLocation{GitLabLocation: location, Number: number}, true
}

// parsePositiveInt reads decimal digits as a safe integer, as
// `Number.isSafeInteger(Number(digits))` does.
func parsePositiveInt(digits string) (int, error) {
	value, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || value > 1<<53-1 {
		return 0, errInvalidNumber
	}
	return int(value), nil
}

// EncodedPath percent-encodes each segment of a repository-relative path for a
// web or API URL.
func EncodedPath(path string) string {
	segments := strings.Split(path, "/")
	for index, segment := range segments {
		segments[index] = jsEncodeURIComponent(segment)
	}
	return strings.Join(segments, "/")
}

// RepositoryOf builds the repository of a location.
func RepositoryOf(location GitLabLocation) forge.ForgeRepository {
	return forge.ForgeRepository{Forge: "gitlab", Host: location.Host, Owner: location.Owner, Name: location.Name}
}

// AvatarURLOf resolves an avatar URL GitLab names by its path on the host, as
// it does for an uploaded avatar without a separate asset host.
func AvatarURLOf(host string, url *string) *string {
	if url == nil || !strings.HasPrefix(*url, "/") {
		return url
	}
	resolved := "https://" + host + *url
	return &resolved
}

// errInvalidNumber is a number that is not a safe integer.
var errInvalidNumber = errors.New("forge-gitlab: invalid number")
