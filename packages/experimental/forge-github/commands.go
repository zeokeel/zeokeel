// Port of DSH packages/experimental/forge-github/src/commands.ts.
//
// The GitHub CLI commands that bind pull requests to a Session through
// forge-session.

package forgegithub

import (
	"regexp"
	"strconv"

	forgesession "github.com/zeokeel/zeokeel/packages/experimental/forge-session"
)

var (
	// ghRepository matches a `--repo` value with an optional host.
	ghRepository = regexp.MustCompile(`^(?:([a-z\d.-]+(?::\d+)?)/)?([a-z\d_-]+)/([a-z\d_.-]+)$`)
	// ghPullURL matches a pull request URL operand.
	ghPullURL = regexp.MustCompile(`^(https?://[^\s/]+/[^\s/]+/[^\s/]+/pull/[1-9]\d*)(?:[/?#].*)?$`)
	// ghHost matches a host name with an optional port.
	ghHost = regexp.MustCompile(`^[a-z\d.-]+(?::\d+)?$`)
	// ghAPIPull matches a REST path that names one pull request of a
	// repository.
	ghAPIPull = regexp.MustCompile(`^/?repos/([^/\s?#]+)/([^/\s?#]+)/pulls/([1-9]\d*)(?:[/?#].*)?$`)
	// ghPullNumber matches a pull request number selector.
	ghPullNumber = regexp.MustCompile(`^[1-9]\d*$`)
	// ghScheme strips an HTTP scheme from a repository value.
	ghScheme = regexp.MustCompile(`^https?://`)
	// ghGitSuffix strips a `.git` suffix from a repository value.
	ghGitSuffix = regexp.MustCompile(`\.git$`)
)

// GhCommands is DSH `GH_COMMANDS`: the `gh` commands that create pull requests
// and the ones that act on them.
func GhCommands() *forgesession.ForgeCommandRule {
	rule := &forgesession.ForgeCommandRule{
		ID:                "gh",
		Version:           2,
		Executable:        "gh",
		Creates:           [][]string{{"pr", "create"}, {"pr", "new"}},
		ChangeRequestPath: `\/pull\/\d+`,
		URLMembers:        []string{"url"},
		References: forgesession.ForgeCommandGroup{
			Subcommands: [][]string{{"pr", "view"}, {"pr", "edit"}, {"pr", "checkout"}},
			ValueOptions: []string{
				"--repo", "-R", "--json", "--jq", "-q", "--template", "-t", "--title", "--body", "-b", "--body-file", "-F", "--base",
				"-B", "--add-assignee", "--add-label", "--add-project", "--add-reviewer", "--milestone", "-m", "--remove-assignee",
				"--remove-label", "--remove-project", "--remove-reviewer", "--branch",
			},
			FlagOptions: []string{"--comments", "-c", "--web", "-w", "--detach", "-d", "--force", "-f", "--recurse-submodules", "--remove-milestone"},
		},
		APIRequests: forgesession.ForgeCommandGroup{
			Subcommands: [][]string{{"api"}},
			ValueOptions: []string{
				"--hostname", "--method", "-X", "--field", "-F", "--raw-field", "-f", "--header", "-H", "--input", "--jq", "-q", "--template",
				"-t", "--preview", "-p", "--cache",
			},
			FlagOptions: []string{"--include", "-i", "--paginate", "--slurp", "--silent", "--verbose", "--allow-escape-sequences"},
		},
	}
	rule.Select = func(command forgesession.ForgeCommandArguments, environment map[string]string) *forgesession.ForgeCommandSelection {
		if command.Kind == forgesession.KindAPIRequest {
			return selectAPIPullRequest(command, environment)
		}
		return selectPullRequest(command, environment)
	}
	return rule
}

// selectPullRequest finds the pull request a `gh pr view`, `gh pr edit`, or
// `gh pr checkout` command names.
func selectPullRequest(command forgesession.ForgeCommandArguments, environment map[string]string) *forgesession.ForgeCommandSelection {
	if len(command.Operands) != 1 {
		return nil
	}
	selector := command.Operands[0]
	if match := ghPullURL.FindStringSubmatch(selector); match != nil {
		return forgesession.SelectURL(match[1])
	}
	repository := ""
	for index := len(command.Values) - 1; index >= 0; index-- {
		if command.Values[index][0] == "--repo" || command.Values[index][0] == "-R" {
			repository = command.Values[index][1]
			break
		}
	}
	if !ghPullNumber.MatchString(selector) || repository == "" || !safeNumberSelector(selector) {
		return nil
	}
	cleaned := ghGitSuffix.ReplaceAllString(ghScheme.ReplaceAllString(repository, ""), "")
	match := ghRepository.FindStringSubmatch(cleaned)
	if match == nil || match[3] == "." || match[3] == ".." {
		return nil
	}
	repoHost, owner, name := match[1], match[2], match[3]
	host := repoHost
	if host == "" {
		host = environment["GH_HOST"]
	}
	if host != "" && ghHost.MatchString(host) {
		return forgesession.SelectURL("https://" + host + "/" + owner + "/" + name + "/pull/" + selector)
	}
	return forgesession.SelectLookup(ghLookup(selector, repository))
}

// selectAPIPullRequest finds the pull request a `gh api` REST path names.
func selectAPIPullRequest(command forgesession.ForgeCommandArguments, environment map[string]string) *forgesession.ForgeCommandSelection {
	if len(command.Operands) != 1 {
		return nil
	}
	match := ghAPIPull.FindStringSubmatch(command.Operands[0])
	if match == nil {
		return nil
	}
	owner, name, number := match[1], match[2], match[3]
	if !safeNumberSelector(number) {
		return nil
	}
	if owner+"/"+name == "{owner}/{repo}" || owner+"/"+name == ":owner/:repo" {
		return forgesession.SelectLookup(ghLookup(number))
	}
	repository := ghRepository.FindStringSubmatch(owner + "/" + name)
	if repository == nil || name == "." || name == ".." {
		return nil
	}
	host := ""
	for index := len(command.Values) - 1; index >= 0; index-- {
		if command.Values[index][0] == "--hostname" {
			host = command.Values[index][1]
			break
		}
	}
	if host == "" {
		host = environment["GH_HOST"]
	}
	if host == "" {
		return forgesession.SelectLookup(ghLookup(number, owner+"/"+name))
	}
	if !ghHost.MatchString(host) {
		return nil
	}
	return forgesession.SelectURL("https://" + host + "/" + owner + "/" + name + "/pull/" + number)
}

// safeNumberSelector reports whether a decimal selector is a safe integer.
func safeNumberSelector(selector string) bool {
	value, err := strconv.ParseInt(selector, 10, 64)
	return err == nil && value > 0 && value <= maxSafeInteger
}

// ghLookup is `gh pr view` printing one pull request's URL.
func ghLookup(number string, repository ...string) []string {
	words := []string{"gh", "pr", "view", number}
	if len(repository) > 0 {
		words = append(words, "--repo", repository[0])
	}
	return append(words, "--json", "url", "--jq", ".url")
}
