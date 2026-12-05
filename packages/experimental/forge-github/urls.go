// Port of DSH packages/experimental/forge-github/src/urls.ts.
//
// GitHub remote URL and pull request URL parsing, and validation of the parts
// inlined into requests.

package forgegithub

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

var (
	// segmentPattern matches the characters GitHub permits in owner and
	// repository names.
	segmentPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	// commitPattern matches a full SHA-1 or SHA-256 object name.
	commitPattern = regexp.MustCompile(`(?i)^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
	// httpRemote matches `http(s)://[user@]host[:port]/path`.
	httpRemote = regexp.MustCompile(`(?i)^https?://(?:[^@/]+@)?([^/:]+(?::\d+)?)/(.+)$`)
	// sshRemote matches `ssh://` and `git://` remotes; a transport port is not
	// part of the host identity.
	sshRemote = regexp.MustCompile(`(?i)^(?:ssh|git)://(?:[^@/]+@)?([^/:]+)(?::\d+)?/(.+)$`)
	// scpRemote matches the scp-like `[user@]host:path` form. DSH's negative
	// lookahead `(?!//)` becomes a check on the path below.
	scpRemote = regexp.MustCompile(`^(?:[^@/:]+@)?([^/:]+):(.+)$`)
	// pullURL matches a pull request web URL's repository path and number.
	pullURL = regexp.MustCompile(`(?i)^https?://([^/]+)/([^/]+)/([^/]+)/pull/(\d+)(?:[/?#].*)?$`)
	// trailingSlashes strips the path's trailing slashes.
	trailingSlashes = regexp.MustCompile(`/+$`)
	// gitSuffix strips a `.git` suffix.
	gitSuffix = regexp.MustCompile(`(?i)\.git$`)
)

// GitHubLocation is the host, owner, and repository name addressed by a URL.
type GitHubLocation struct {
	// Host is the lowercase host name, the HTTP port included.
	Host string
	// Owner is the owner as the URL spells it.
	Owner string
	// Name is the repository name without a `.git` suffix.
	Name string
}

// IsSegment reports whether GitHub permits the segment and it is not a dot
// path.
func IsSegment(value string) bool {
	return segmentPattern.MatchString(value) && value != "." && value != ".."
}

// CheckedRepository validates a pull request before its owner, name, and number
// are inlined into a GraphQL document, a `gh` argument, or an API path.
func CheckedRepository(ref forge.ChangeRequestRef) (forge.ForgeRepository, error) {
	repository := ref.Repository
	if !IsSegment(repository.Owner) || !IsSegment(repository.Name) {
		return forge.ForgeRepository{}, fmt.Errorf("forge-github: invalid repository %s",
			jsonQuote(repository.Owner+"/"+repository.Name))
	}
	if ref.Number <= 0 {
		return forge.ForgeRepository{}, fmt.Errorf("forge-github: invalid pull request number %d", ref.Number)
	}
	return repository, nil
}

// IsCommit reports whether value is a full commit object name that can be
// inlined into a request.
func IsCommit(value string) bool { return commitPattern.MatchString(value) }

// ParseRemoteURL parses a Git remote URL. It accepts
// `http(s)://[user@]host[:port]/owner/name`, `ssh://[user@]host[:port]/owner/name`,
// `git://host/owner/name`, and the scp-like `[user@]host:owner/name`, each with
// an optional `.git` suffix or trailing slash. HTTP(S) ports belong to the host
// identity; SSH and Git transport ports do not.
func ParseRemoteURL(url string) (GitHubLocation, bool) {
	trimmed := strings.TrimSpace(url)
	match := httpRemote.FindStringSubmatch(trimmed)
	if match == nil {
		match = sshRemote.FindStringSubmatch(trimmed)
	}
	if match == nil {
		if candidate := scpRemote.FindStringSubmatch(trimmed); candidate != nil && !strings.HasPrefix(candidate[2], "//") {
			match = candidate
		}
	}
	if match == nil {
		return GitHubLocation{}, false
	}
	host, path := match[1], match[2]
	path = gitSuffix.ReplaceAllString(trailingSlashes.ReplaceAllString(path, ""), "")
	parts := strings.Split(path, "/")
	if len(parts) != 2 {
		return GitHubLocation{}, false
	}
	owner, name := parts[0], parts[1]
	if !IsSegment(owner) || !IsSegment(name) {
		return GitHubLocation{}, false
	}
	return GitHubLocation{Host: strings.ToLower(host), Owner: owner, Name: name}, true
}

// PullRequestLocation is a GitHubLocation with the pull request number.
type PullRequestLocation struct {
	GitHubLocation
	Number int
}

// ParsePullRequestURL parses a pull request web URL such as
// `https://github.com/owner/name/pull/12/files`.
func ParsePullRequestURL(url string) (PullRequestLocation, bool) {
	match := pullURL.FindStringSubmatch(strings.TrimSpace(url))
	if match == nil {
		return PullRequestLocation{}, false
	}
	host, owner, name, digits := match[1], match[2], match[3], match[4]
	number, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || number <= 0 || number > 9_007_199_254_740_991 {
		return PullRequestLocation{}, false
	}
	if !IsSegment(owner) || !IsSegment(name) {
		return PullRequestLocation{}, false
	}
	return PullRequestLocation{
		GitHubLocation: GitHubLocation{Host: strings.ToLower(host), Owner: owner, Name: name},
		Number:         int(number),
	}, true
}

// encodedPath returns a repository path with each segment percent-encoded, for
// an API path or a web URL (DSH `encodeURIComponent`).
func encodedPath(path string) string {
	segments := strings.Split(path, "/")
	for index, segment := range segments {
		segments[index] = encodeURIComponent(segment)
	}
	return strings.Join(segments, "/")
}

// encodeURIComponent mirrors JavaScript's encodeURIComponent: UTF-8 bytes
// outside the unreserved set become uppercase `%XX`.
func encodeURIComponent(value string) string {
	const hex = "0123456789ABCDEF"
	var builder strings.Builder
	for index := 0; index < len(value); index++ {
		char := value[index]
		if (char >= 'A' && char <= 'Z') || (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') ||
			strings.IndexByte("-_.!~*'()", char) >= 0 {
			builder.WriteByte(char)
			continue
		}
		builder.WriteByte('%')
		builder.WriteByte(hex[char>>4])
		builder.WriteByte(hex[char&0x0f])
	}
	return builder.String()
}
