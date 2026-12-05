// Port of DSH packages/experimental/forge-gitlab/src/commands.ts.
//
// The GitLab CLI commands that bind merge requests to a Session through
// forge-session.

package forgegitlab

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	forgesession "github.com/zeokeel/zeokeel/packages/experimental/forge-session"
)

var (
	// mergeRequestURLCapture matches one merge request URL, capturing it
	// without page suffixes.
	mergeRequestURLCapture = regexp.MustCompile(`^(https?://[^\s/]+/(?:[^\s/]+/)+-/merge_requests/[1-9][0-9]*)(?:[/?#].*)?$`)
	// projectURLCapture matches an `http` or `https` project URL.
	projectURLCapture = regexp.MustCompile(`(?i)^(https?://[a-z0-9.-]+(?::[0-9]+)?)/((?:[\w.-]+/)+[\w.-]+?)(?:\.git)?/?$`)
	// dotSegment matches a `.`, `..`, or `-` path segment, which no project
	// path has.
	dotSegment = regexp.MustCompile(`/(?:\.{1,2}|-)(?:/|$)`)
	// apiMergeRequest matches a REST path or URL below `/api/v4/` that names
	// one merge request of a project, with the host of a full URL.
	apiMergeRequest = regexp.MustCompile(`^(?:https?://([^/\s?#]+)/api/v4/|/?(?:api/v4/)?)` +
		`projects/([^/?#\s]+)/merge_requests/([1-9][0-9]*)(?:[/?#].*)?$`)
	// projectPath matches a decoded project path.
	projectPathPattern = regexp.MustCompile(`^[\w.-]+(?:/[\w.-]+)+$`)
	// hostPattern matches a host name with an optional port.
	hostPattern = regexp.MustCompile(`(?i)^[a-z0-9.-]+(?::[0-9]+)?$`)
	// numberedSelector matches a merge request number as `glab` accepts it.
	numberedSelector = regexp.MustCompile(`^[1-9][0-9]*$`)
	// currentProjectPlaceholders are the placeholders that `glab api` fills
	// from the repository of the current directory.
	currentProjectPlaceholders = map[string]bool{":fullpath": true, ":id": true}
)

// GLABCommandRules is `GLAB_COMMANDS`: how `glab` commands bind merge requests
// to a Session.
//
// `glab mr create` prints the merge request it opens; `glab mr view`,
// `glab mr update`, and `glab mr checkout` act on the merge request a URL or a
// number with `--repo`/`-R` selects. A number whose repository is a full `http`
// or `https` project URL binds directly; any other repository form resolves
// through `glab mr view` in the call's shell, which applies the GitLab CLI's own
// host resolution. `glab api` binds the merge request its REST path names, such
// as `projects/group%2Fapp/merge_requests/7/changes`: directly with
// `--hostname` or a full URL, else through `glab mr view`, which for the
// `:fullpath` and `:id` placeholders reads the repository of the current
// directory.
var GLABCommandRules = &forgesession.ForgeCommandRule{
	ID:         "glab",
	Version:    2,
	Executable: "glab",
	Creates:    [][]string{{"mr", "create"}, {"mr", "new"}},
	References: forgesession.ForgeCommandGroup{
		Subcommands: [][]string{{"mr", "view"}, {"mr", "update"}, {"mr", "checkout"}},
		ValueOptions: []string{
			"--repo", "-R", "--jq", "--output", "-F", "--page", "-p", "--per-page", "-P", "--assignee", "-a", "--description", "-d",
			"--label", "-l", "--milestone", "-m", "--reviewer", "--target-branch", "--title", "-t", "--unlabel", "-u", "--branch",
			"-b", "--set-upstream-to",
		},
		FlagOptions: []string{
			"--comments", "-c", "--resolved", "--system-logs", "-s", "--unresolved", "--web", "-w", "--draft", "--fill", "-f",
			"--fill-commit-body", "--lock-discussion", "--ready", "-r", "--remove-source-branch", "--squash-before-merge",
			"--unassign", "--unlock-discussion", "--wip", "--yes", "-y", "--force",
		},
	},
	APIRequests: forgesession.ForgeCommandGroup{
		Subcommands: [][]string{{"api"}},
		ValueOptions: []string{
			"--hostname", "--method", "-X", "--field", "-F", "--raw-field", "-f", "--form", "--header", "-H", "--input", "--output",
		},
		FlagOptions: []string{"--include", "-i", "--paginate", "--silent"},
	},
	ChangeRequestPath: `\/-\/merge_requests\/\d+`,
	URLMembers:        []string{"web_url"},
	Select:            selectGitLabChangeRequest,
}

// selectGitLabChangeRequest finds the merge request one literal `glab`
// command names.
func selectGitLabChangeRequest(command forgesession.ForgeCommandArguments, _ map[string]string) *forgesession.ForgeCommandSelection {
	if command.Kind == forgesession.KindAPIRequest {
		return selectAPIMergeRequest(command)
	}
	return selectMergeRequest(command)
}

// selectMergeRequest reads the merge request a `glab mr` command names.
func selectMergeRequest(command forgesession.ForgeCommandArguments) *forgesession.ForgeCommandSelection {
	if len(command.Operands) != 1 {
		return nil
	}
	selector := command.Operands[0]
	if match := mergeRequestURLCapture.FindStringSubmatch(selector); match != nil {
		return forgesession.SelectURL(match[1])
	}
	repository, hasRepository := lastRepository(command.Values)
	if !numberedSelector.MatchString(selector) || !hasRepository {
		return nil
	}
	if number, err := strconv.Atoi(selector); err != nil || int64(number) > 1<<53-1 {
		return nil
	}
	if match := projectURLCapture.FindStringSubmatch(repository); match != nil && !dotSegment.MatchString(repository) {
		return forgesession.SelectURL(match[1] + "/" + match[2] + "/-/merge_requests/" + selector)
	}
	return lookupSelection(selector, &repository)
}

// lastRepository is the repository a command named last with `--repo` or
// `-R`.
func lastRepository(values [][2]string) (string, bool) {
	for index := len(values) - 1; index >= 0; index-- {
		if values[index][0] == "--repo" || values[index][0] == "-R" {
			return values[index][1], true
		}
	}
	return "", false
}

// selectAPIMergeRequest reads the merge request a `glab api` REST path names.
func selectAPIMergeRequest(command forgesession.ForgeCommandArguments) *forgesession.ForgeCommandSelection {
	if len(command.Operands) != 1 {
		return nil
	}
	match := apiMergeRequest.FindStringSubmatch(command.Operands[0])
	if match == nil {
		return nil
	}
	urlHost, encoded, iid := match[1], match[2], match[3]
	if number, err := strconv.Atoi(iid); err != nil || int64(number) > 1<<53-1 {
		return nil
	}
	if currentProjectPlaceholders[encoded] {
		return lookupSelection(iid, nil)
	}
	path, ok := decodeURIComponent(encoded)
	if !ok || !projectPathPattern.MatchString(path) || dotSegment.MatchString("/"+path) {
		return nil
	}
	host := urlHost
	if host == "" {
		if value, found := jsFindLastValue(command.Values, "--hostname"); found {
			host = value
		}
	}
	if host == "" {
		return lookupSelection(iid, &path)
	}
	if !hostPattern.MatchString(host) {
		return nil
	}
	return forgesession.SelectURL("https://" + host + "/" + path + "/-/merge_requests/" + iid)
}

// lookupSelection is `glab mr view` printing one merge request's web URL, in
// repository or in the repository of the current directory.
func lookupSelection(number string, repository *string) *forgesession.ForgeCommandSelection {
	words := []string{"glab", "mr", "view", number}
	if repository != nil {
		words = append(words, "--repo", *repository)
	}
	words = append(words, "--output", "json", "--jq", ".web_url")
	return forgesession.SelectLookup(words)
}

// decodeURIComponent is `decodeURIComponent`: the UTF-8 decoding of every
// `%XX` escape, or false when an escape is malformed or the bytes are not
// UTF-8.
func decodeURIComponent(encoded string) (string, bool) {
	var builder strings.Builder
	for index := 0; index < len(encoded); index++ {
		character := encoded[index]
		if character != '%' {
			builder.WriteByte(character)
			continue
		}
		if index+2 >= len(encoded) {
			return "", false
		}
		high, okHigh := hexValue(encoded[index+1])
		low, okLow := hexValue(encoded[index+2])
		if !okHigh || !okLow {
			return "", false
		}
		builder.WriteByte(high<<4 | low)
		index += 2
	}
	decoded := builder.String()
	if !utf8.ValidString(decoded) {
		return "", false
	}
	return decoded, true
}

// hexValue reads one hexadecimal digit.
func hexValue(digit byte) (byte, bool) {
	switch {
	case digit >= '0' && digit <= '9':
		return digit - '0', true
	case digit >= 'a' && digit <= 'f':
		return digit - 'a' + 10, true
	case digit >= 'A' && digit <= 'F':
		return digit - 'A' + 10, true
	}
	return 0, false
}
