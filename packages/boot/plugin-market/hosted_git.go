// Go-only glue: the part of hosted-git-info 9 (`hostedGitInfo.fromUrl`) that
// DSH's detail.ts reads — the host, user, and project of a GitHub, GitLab,
// Bitbucket, gist, or sourcehut shorthand or URL. hosted-git-info is a
// third-party npm dependency of the DSH package; Go has no counterpart.

package pluginmarket

import (
	"regexp"
	"strings"

	plugindetail "github.com/zeokeel/zeokeel/packages/util/plugin-detail"
	pmi "github.com/zeokeel/zeokeel/packages/util/plugin-market-index"
)

// hostedGit is the `GitHost` fields detail.ts uses.
type hostedGit struct {
	kind    string
	domain  string
	user    *string
	project string
}

// gitHost is one known host of hosted-git-info's hosts table.
type gitHost struct {
	name      string
	domain    string
	protocols []string
	extract   func(url *pmi.WHATWGURL) (user *string, project string, ok bool)
}

func stringRef(value string) *string { return &value }

// splitLimit is JavaScript's `string.split(separator, limit)`.
func splitLimit(value, separator string, limit int) []string {
	parts := strings.Split(value, separator)
	if len(parts) > limit {
		parts = parts[:limit]
	}
	return parts
}

func part(parts []string, index int) string {
	if index < len(parts) {
		return parts[index]
	}
	return ""
}

var gitHosts = []gitHost{
	{
		name: "github", domain: "github.com",
		protocols: []string{"git:", "http:", "git+ssh:", "git+https:", "ssh:", "https:"},
		extract: func(url *pmi.WHATWGURL) (*string, string, bool) {
			parts := splitLimit(url.Pathname(), "/", 5)
			user, project, kind := part(parts, 1), part(parts, 2), part(parts, 3)
			if kind != "" && kind != "tree" {
				return nil, "", false
			}
			project = strings.TrimSuffix(project, ".git")
			if user == "" || project == "" {
				return nil, "", false
			}
			return stringRef(user), project, true
		},
	},
	{
		name: "bitbucket", domain: "bitbucket.org",
		protocols: []string{"git+ssh:", "git+https:", "ssh:", "https:"},
		extract: func(url *pmi.WHATWGURL) (*string, string, bool) {
			parts := splitLimit(url.Pathname(), "/", 4)
			user, project, aux := part(parts, 1), part(parts, 2), part(parts, 3)
			if aux == "get" {
				return nil, "", false
			}
			project = strings.TrimSuffix(project, ".git")
			if user == "" || project == "" {
				return nil, "", false
			}
			return stringRef(user), project, true
		},
	},
	{
		name: "gitlab", domain: "gitlab.com",
		protocols: []string{"git+ssh:", "git+https:", "ssh:", "https:"},
		extract: func(url *pmi.WHATWGURL) (*string, string, bool) {
			path := ""
			if len(url.Pathname()) > 0 {
				path = url.Pathname()[1:]
			}
			if strings.Contains(path, "/-/") || strings.Contains(path, "/archive.tar.gz") {
				return nil, "", false
			}
			segments := strings.Split(path, "/")
			project := strings.TrimSuffix(segments[len(segments)-1], ".git")
			user := strings.Join(segments[:len(segments)-1], "/")
			if user == "" || project == "" {
				return nil, "", false
			}
			return stringRef(user), project, true
		},
	},
	{
		name: "gist", domain: "gist.github.com",
		protocols: []string{"git:", "git+ssh:", "git+https:", "ssh:", "https:"},
		extract: func(url *pmi.WHATWGURL) (*string, string, bool) {
			parts := splitLimit(url.Pathname(), "/", 4)
			user, project, aux := part(parts, 1), part(parts, 2), part(parts, 3)
			if aux == "raw" {
				return nil, "", false
			}
			if project == "" {
				if user == "" {
					return nil, "", false
				}
				return nil, strings.TrimSuffix(user, ".git"), true
			}
			return stringRef(user), strings.TrimSuffix(project, ".git"), true
		},
	},
	{
		name: "sourcehut", domain: "git.sr.ht",
		protocols: []string{"git+ssh:", "https:"},
		extract: func(url *pmi.WHATWGURL) (*string, string, bool) {
			parts := splitLimit(url.Pathname(), "/", 4)
			user, project, aux := part(parts, 1), part(parts, 2), part(parts, 3)
			if aux == "archive" {
				return nil, "", false
			}
			project = strings.TrimSuffix(project, ".git")
			if user == "" || project == "" {
				return nil, "", false
			}
			return stringRef(user), project, true
		},
	},
}

// gitProtocols are hosted-git-info's known protocols, including every host
// shortcut.
var gitProtocols = map[string]bool{
	"git+ssh:": true, "ssh:": true, "git+https:": true, "git:": true, "http:": true, "https:": true, "git+http:": true,
	"github:": true, "bitbucket:": true, "gitlab:": true, "gist:": true, "sourcehut:": true,
}

var jsWhitespacePattern = regexp.MustCompile(`[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`)

// isGitHubShorthand is hosted-git-info's `owner/repo` shorthand test.
func isGitHubShorthand(arg string) bool {
	firstHash := strings.Index(arg, "#")
	firstSlash := strings.Index(arg, "/")
	secondSlash := -1
	if index := strings.Index(arg[firstSlash+1:], "/"); index != -1 {
		secondSlash = firstSlash + 1 + index
	}
	firstColon := strings.Index(arg, ":")
	firstSpace := jsWhitespacePattern.FindStringIndex(arg)
	firstAt := strings.Index(arg, "@")
	spaceOnlyAfterHash := firstSpace == nil || (firstHash > -1 && firstSpace[0] > firstHash)
	atOnlyAfterHash := firstAt == -1 || (firstHash > -1 && firstAt > firstHash)
	colonOnlyAfterHash := firstColon == -1 || (firstHash > -1 && firstColon > firstHash)
	secondSlashOnlyAfterHash := secondSlash == -1 || (firstHash > -1 && secondSlash > firstHash)
	hasSlash := firstSlash > 0
	var doesNotEndWithSlash bool
	if firstHash > -1 {
		doesNotEndWithSlash = firstHash == 0 || arg[firstHash-1] != '/'
	} else {
		doesNotEndWithSlash = !strings.HasSuffix(arg, "/")
	}
	doesNotStartWithDot := !strings.HasPrefix(arg, ".")
	return spaceOnlyAfterHash && hasSlash && doesNotEndWithSlash && doesNotStartWithDot && atOnlyAfterHash &&
		colonOnlyAfterHash && secondSlashOnlyAfterHash
}

// correctProtocol inserts `//` after the first `:` of input such as
// `git:github.com:user/repo`.
func correctProtocol(arg string) string {
	firstColon := strings.Index(arg, ":")
	proto := arg[:firstColon+1]
	if gitProtocols[proto] {
		return arg
	}
	firstAt := strings.Index(arg, "@")
	if firstAt > -1 {
		if firstAt > firstColon {
			return "git+ssh://" + arg
		}
		return arg
	}
	if strings.Index(arg, "//") == firstColon+1 {
		return arg
	}
	return arg[:firstColon+1] + "//" + arg[firstColon+1:]
}

// lastIndexOfBefore is the last index of char before the first beforeChar.
func lastIndexOfBefore(value, char, beforeChar string) int {
	if start := strings.Index(value, beforeChar); start > -1 {
		return strings.LastIndex(value[:min(len(value), start+len(char))], char)
	}
	return strings.LastIndex(value, char)
}

// correctURL makes an scp-style address parse as a URL.
func correctURL(giturl string) string {
	firstAt := lastIndexOfBefore(giturl, "@", "#")
	lastColonBeforeHash := lastIndexOfBefore(giturl, ":", "#")
	if lastColonBeforeHash > firstAt {
		giturl = giturl[:lastColonBeforeHash] + "/" + giturl[lastColonBeforeHash+1:]
	}
	if lastIndexOfBefore(giturl, ":", "#") == -1 && !strings.Contains(giturl, "//") {
		giturl = "git+ssh://" + giturl
	}
	return giturl
}

func parseGitURL(giturl string) (*pmi.WHATWGURL, bool) {
	withProtocol := correctProtocol(giturl)
	if url, ok := pmi.ParseWHATWGURL(withProtocol); ok {
		return url, true
	}
	return pmi.ParseWHATWGURL(correctURL(withProtocol))
}

// hostedGitFromURL is `hostedGitInfo.fromUrl(giturl)`; ok=false is
// undefined.
func hostedGitFromURL(giturl string) (hostedGit, bool) {
	if giturl == "" {
		return hostedGit{}, false
	}
	corrected := giturl
	if isGitHubShorthand(giturl) {
		corrected = "github:" + giturl
	}
	parsed, ok := parseGitURL(corrected)
	if !ok {
		return hostedGit{}, false
	}
	var host *gitHost
	shortcut := false
	for i := range gitHosts {
		if parsed.Protocol() == gitHosts[i].name+":" {
			host, shortcut = &gitHosts[i], true
			break
		}
	}
	if host == nil {
		hostname := strings.TrimPrefix(parsed.Hostname(), "www.")
		for i := range gitHosts {
			if gitHosts[i].domain == hostname {
				host = &gitHosts[i]
				break
			}
		}
	}
	if host == nil {
		return hostedGit{}, false
	}
	result := hostedGit{kind: host.name, domain: host.domain}
	if shortcut {
		pathname := strings.TrimPrefix(parsed.Pathname(), "/")
		if at := strings.Index(pathname, "@"); at > -1 {
			pathname = pathname[at+1:]
		}
		if slash := strings.LastIndex(pathname, "/"); slash > -1 {
			user, err := plugindetail.DecodeURIComponent(pathname[:slash])
			if err != nil {
				return hostedGit{}, false
			}
			if user != "" {
				result.user = &user
			}
			project, err := plugindetail.DecodeURIComponent(pathname[slash+1:])
			if err != nil {
				return hostedGit{}, false
			}
			result.project = project
		} else {
			project, err := plugindetail.DecodeURIComponent(pathname)
			if err != nil {
				return hostedGit{}, false
			}
			result.project = project
		}
		result.project = strings.TrimSuffix(result.project, ".git")
		return result, true
	}
	supported := false
	for _, protocol := range host.protocols {
		if protocol == parsed.Protocol() {
			supported = true
		}
	}
	if !supported {
		return hostedGit{}, false
	}
	user, project, ok := host.extract(parsed)
	if !ok {
		return hostedGit{}, false
	}
	if user != nil {
		decoded, err := plugindetail.DecodeURIComponent(*user)
		if err != nil {
			return hostedGit{}, false
		}
		result.user = &decoded
	}
	decoded, err := plugindetail.DecodeURIComponent(project)
	if err != nil {
		return hostedGit{}, false
	}
	result.project = decoded
	return result, true
}
