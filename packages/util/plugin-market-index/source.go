// Port of DSH packages/util/plugin-market-index/src/source.ts (the
// `@deepseek-ai/dsh-plugin-market-index/source` subpath).
//
// Address syntax for Git-backed market indexes, shared by the Host and
// Discover.

package pluginmarketindex

import (
	"errors"
	"regexp"
	"slices"
	"strings"
)

var (
	gitAddressRe       = regexp.MustCompile(`^git\+(?:https|ssh)://`)
	sshSchemeRe        = regexp.MustCompile(`^ssh://`)
	sshShorthandRe     = regexp.MustCompile(`(?i)^git@github\.com:([^\s?#]+)$`)
	githubRepositoryRe = regexp.MustCompile(`^/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/?$`)
	sshUserRe          = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
	dotGitRe           = regexp.MustCompile(`\.git/?$`)
	whitespaceOrBSRe   = regexp.MustCompile(`[\s\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}\x{0b}\\]`)
	badPathRe          = regexp.MustCompile(`[\x00-\x1f\x7f\\]`)
	badRefRe           = regexp.MustCompile(`[\x00-\x20\x7f~^:?*\[\\]`)
	fullCommitRe       = regexp.MustCompile(`(?i)^[0-9a-f]{40}$`)
)

const defaultIndexPath = "index.json"

// GitMarketIndexSource is a Git remote and the file it provides to a market
// index.
type GitMarketIndexSource struct {
	URL        string `json:"url"`
	Repository string `json:"repository"`
	Path       string `json:"path"`
	// Ref is the branch or full commit SHA; "" when absent.
	Ref string `json:"ref,omitempty"`
}

// IsGitMarketIndexSourceAddress recognizes Git repository addresses without
// contacting the source. Other addresses use direct JSON validation.
func IsGitMarketIndexSourceAddress(input string) bool {
	address := jsTrim(input)
	if gitAddressRe.MatchString(address) || sshSchemeRe.MatchString(address) || sshShorthandRe.MatchString(address) {
		return true
	}
	url, ok := newURL(address, "")
	if !ok {
		return false
	}
	if url.scheme != "https" || url.hostname() == "raw.githubusercontent.com" {
		return false
	}
	if url.hostWithPort() == "github.com" {
		return githubRepositoryRe.MatchString(url.pathname())
	}
	return dotGitRe.MatchString(url.pathname())
}

// ParseGitMarketIndexSource parses a Git index address for use as a source
// key and a Git remote. The options belong to the index address. It returns
// the canonical address, the remote without index options, and the file
// location, and fails for an unsupported remote, option, repository-relative
// path, or ref.
func ParseGitMarketIndexSource(input string) (GitMarketIndexSource, error) {
	if !gitAddressRe.MatchString(input) {
		return GitMarketIndexSource{}, errors.New("Use a git+https or git+ssh index address")
	}
	remote, ok := newURL(input[4:], "")
	if !ok {
		return GitMarketIndexSource{}, errors.New("Invalid URL")
	}
	ssh := remote.scheme == "ssh"
	badUser := remote.username != ""
	if ssh {
		badUser = !sshUserRe.MatchString(remote.username)
	}
	if strings.Contains(remote.href(), "#") || remote.password != "" || badUser {
		return GitMarketIndexSource{}, errors.New("Git index addresses cannot contain credentials or fragments; SSH addresses include an SSH user")
	}
	if remote.hostname() == "" || remote.pathname() == "" || remote.pathname() == "/" || whitespaceOrBSRe.MatchString(input) {
		return GitMarketIndexSource{}, errors.New("Use a Git repository address with a host and repository path")
	}
	if remote.hostWithPort() == "github.com" {
		if !githubRepositoryRe.MatchString(remote.pathname()) {
			return GitMarketIndexSource{}, errors.New("Use the GitHub repository address and specify the index file separately")
		}
		project := strings.TrimSuffix(remote.pathname(), "/")
		if !strings.HasSuffix(project, ".git") {
			project += ".git"
		}
		remote.setPathname(project)
	}
	path, hasPath := remote.searchGet("path")
	if !hasPath {
		path = defaultIndexPath
	}
	requestedRef, hasRef := remote.searchGet("ref")
	for _, entry := range remote.searchParams() {
		if entry.name != "path" && entry.name != "ref" {
			return GitMarketIndexSource{}, errors.New("A Git index address accepts one path and one ref option")
		}
	}
	if len(remote.searchGetAll("path")) > 1 || len(remote.searchGetAll("ref")) > 1 {
		return GitMarketIndexSource{}, errors.New("A Git index address accepts one path and one ref option")
	}
	if badPathRe.MatchString(path) || slices.ContainsFunc(strings.Split(path, "/"), func(part string) bool {
		return part == "" || part == "." || part == ".."
	}) {
		return GitMarketIndexSource{}, errors.New("Use an index file path relative to the repository root")
	}
	if hasRef && (badRefRe.MatchString(requestedRef) || requestedRef == "@" || requestedRef == "HEAD" ||
		strings.HasPrefix(requestedRef, "-") || strings.Contains(requestedRef, "..") || strings.Contains(requestedRef, "@{") ||
		strings.HasSuffix(requestedRef, ".") || slices.ContainsFunc(strings.Split(requestedRef, "/"), func(part string) bool {
		return part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock")
	})) {
		return GitMarketIndexSource{}, errors.New("Use a Git branch name or a full commit SHA")
	}
	ref := requestedRef
	if hasRef && fullCommitRe.MatchString(requestedRef) {
		ref = strings.ToLower(requestedRef)
	}
	remote.setSearch("")
	repo := remote.href()
	if path != defaultIndexPath {
		remote.searchSet("path", path)
	}
	if hasRef {
		remote.searchSet("ref", ref)
	}
	return GitMarketIndexSource{URL: "git+" + remote.href(), Repository: repo, Path: path, Ref: ref}, nil
}

// GitMarketIndexSourceOf turns a pasted Git repository link (HTTPS or SSH
// repository URL, GitHub SSH shorthand, or an existing Git index address)
// into an explicit Git index address (DSH gitMarketIndexSource). path and ref
// override the repository-relative index file and the branch or full commit
// SHA when non-empty. It fails when the address or options cannot be used by
// a Git index source.
func GitMarketIndexSourceOf(input, path, ref string) (string, error) {
	address := jsTrim(input)
	var url *whatwgURL
	var ok bool
	if m := sshShorthandRe.FindStringSubmatch(address); m != nil {
		url, ok = newURL("ssh://git@github.com/"+m[1], "")
	} else {
		url, ok = newURL(strings.TrimPrefix(address, "git+"), "")
	}
	if !ok {
		return "", errors.New("Invalid URL")
	}
	if path != "" {
		url.searchSet("path", path)
	}
	if ref != "" {
		url.searchSet("ref", ref)
	}
	source, err := ParseGitMarketIndexSource("git+" + url.href())
	if err != nil {
		return "", err
	}
	return source.URL, nil
}
