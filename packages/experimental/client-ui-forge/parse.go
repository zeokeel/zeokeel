// Port of DSH packages/experimental/client-ui-forge/src/parse.ts: parsers for
// the porcelain output of the read-only Git commands the panel runs.

package clientuiforge

import (
	"errors"
	"regexp"
	"sort"
	"strings"
)

// GitRemote is one remote with the URLs `git remote -v` prints for it.
type GitRemote struct {
	// Name is the remote name such as `origin`.
	Name string
	// URLs are the distinct URLs, fetch URL first.
	URLs []string
}

// BASE_REF_PREFIXES are the ref prefixes of the branches the `branch` scope can
// compare with: local branches, then remote-tracking branches.
var BASE_REF_PREFIXES = []string{"refs/heads/", "refs/remotes/"}

var remoteLine = regexp.MustCompile(`^(\S+)\t(.+) \((fetch|push)\)$`)
var urlUserInfo = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*://)[^/?#]*@`)

// ParseTopLevel reads the first line that `git rev-parse` prints for a directory
// query such as `--show-toplevel`.
func ParseTopLevel(output string) (string, error) {
	root := firstLineOf(output)
	if len(root) == 0 {
		return "", errors.New("git rev-parse printed no directory")
	}
	return root, nil
}

// ParseName reads the first line of a one-name output such as `git symbolic-ref
// --quiet HEAD`; nil when the command printed none.
func ParseName(output string) *string {
	name := firstLineOf(output)
	if len(name) == 0 {
		return nil
	}
	return &name
}

// firstLineOf splits on the first `\r?\n`.
func firstLineOf(output string) string {
	if index := strings.IndexByte(output, '\n'); index >= 0 {
		line := output[:index]
		return strings.TrimSuffix(line, "\r")
	}
	return strings.TrimSuffix(output, "\r")
}

// splitLines splits on `\r?\n`, keeping an empty trailing field as DSH's
// `String.split` does.
func splitLines(output string) []string {
	normalized := strings.ReplaceAll(output, "\r\n", "\n")
	return strings.Split(normalized, "\n")
}

// BaseBranchSelection is DSH's `{ remote, local }`.
type BaseBranchSelection struct {
	Remote []ForgeBaseBranch `json:"remote"`
	Local  []ForgeBaseBranch `json:"local"`
}

// ParseBaseBranches selects the branches the `branch` scope can compare with.
func ParseBaseBranches(output string, hidden []string, query string, limit int) BaseBranchSelection {
	heads, remotes := BASE_REF_PREFIXES[0], BASE_REF_PREFIXES[1]
	needle := strings.ToLower(strings.TrimSpace(query))
	remote := []ForgeBaseBranch{}
	local := []ForgeBaseBranch{}
	for _, line := range splitLines(output) {
		fields := strings.SplitN(line, "\x00", 3)
		ref := fields[0]
		symref := ""
		if len(fields) > 1 {
			symref = fields[1]
		}
		if len(symref) > 0 {
			continue
		}
		var group *[]ForgeBaseBranch
		name := ""
		switch {
		case strings.HasPrefix(ref, heads):
			group = &local
			name = ref[len(heads):]
		case strings.HasPrefix(ref, remotes):
			group = &remote
			name = ref[len(remotes):]
		default:
			continue
		}
		if len(*group) >= limit {
			continue
		}
		if len(name) == 0 || contains(hidden, ref) || !strings.Contains(strings.ToLower(name), needle) {
			continue
		}
		*group = append(*group, ForgeBaseBranch{Ref: ref, Name: name})
	}
	return BaseBranchSelection{Remote: remote, Local: local}
}

func contains(values []string, value string) bool {
	for _, held := range values {
		if held == value {
			return true
		}
	}
	return false
}

// ParseWorktrees reads which worktree has each branch checked out from
// `git worktree list --porcelain` output.
func ParseWorktrees(output string) map[string]string {
	found := map[string]string{}
	for _, entry := range strings.Split(output, "\n\n") {
		fields := strings.Split(entry, "\n")
		value := func(name string) *string {
			for _, field := range fields {
				if strings.HasPrefix(field, name+" ") {
					text := field[len(name)+1:]
					return &text
				}
			}
			return nil
		}
		path := value("worktree")
		branch := value("branch")
		prunable := false
		for _, field := range fields {
			if field == "prunable" || strings.HasPrefix(field, "prunable ") {
				prunable = true
			}
		}
		if path == nil || branch == nil || prunable {
			continue
		}
		found[*branch] = *path
	}
	return found
}

// ParseWorktreeBases selects the branches a new worktree can start from out of
// `git for-each-ref` output.
func ParseWorktreeBases(
	output string, current *string, remotes []GitRemote, query string, limit int,
	repositoryOf func(remote GitRemote) *string,
) ForgeWorktreeBases {
	heads, tracking := BASE_REF_PREFIXES[0], BASE_REF_PREFIXES[1]
	needle := strings.ToLower(strings.TrimSpace(query))
	matches := func(name string) bool { return strings.Contains(strings.ToLower(name), needle) }
	listed := []string{}
	remoteHeads := map[string]string{}
	for _, line := range splitLines(output) {
		fields := strings.SplitN(line, "\x00", 3)
		ref := fields[0]
		symref := ""
		if len(fields) > 1 {
			symref = fields[1]
		}
		if len(ref) == 0 {
			continue
		}
		if len(symref) == 0 {
			listed = append(listed, ref)
			continue
		}
		if strings.HasPrefix(ref, tracking) {
			if owner := upstreamBranch(strings.TrimPrefix(ref, tracking), remotes); owner != nil && owner.Branch == "HEAD" {
				remoteHeads[owner.Remote.Name] = symref
			}
		}
	}
	present := map[string]bool{}
	for _, ref := range listed {
		present[ref] = true
	}
	defaultRefs := map[string]bool{}
	defaults := []ForgeRemoteDefault{}
	for _, remote := range remotes {
		target, ok := remoteHeads[remote.Name]
		if !ok || !present[target] || !strings.HasPrefix(target, tracking+remote.Name+"/") {
			continue
		}
		defaultRefs[target] = true
		name := target[len(tracking):]
		if matches(name) {
			defaults = append(defaults, ForgeRemoteDefault{ForgeBaseBranch: ForgeBaseBranch{Ref: target, Name: name}, Remote: remote.Name})
		}
	}
	local := []ForgeBaseBranch{}
	type group struct {
		remote   GitRemote
		branches []ForgeBaseBranch
	}
	groups := make([]*group, 0, len(remotes))
	for _, remote := range remotes {
		groups = append(groups, &group{remote: remote, branches: []ForgeBaseBranch{}})
	}
	for _, ref := range listed {
		if strings.HasPrefix(ref, heads) {
			name := ref[len(heads):]
			if current == nil || name != *current {
				if len(local) < limit && matches(name) {
					local = append(local, ForgeBaseBranch{Ref: ref, Name: name})
				}
			}
			continue
		}
		if !strings.HasPrefix(ref, tracking) || defaultRefs[ref] {
			continue
		}
		name := ref[len(tracking):]
		owner := upstreamBranch(name, remotes)
		if owner == nil {
			continue
		}
		for _, candidate := range groups {
			if candidate.remote.Name != owner.Remote.Name {
				continue
			}
			if len(candidate.branches) < limit && matches(name) {
				candidate.branches = append(candidate.branches, ForgeBaseBranch{Ref: ref, Name: name})
			}
			break
		}
	}
	result := ForgeWorktreeBases{Defaults: defaults, Local: local, Remotes: []ForgeRemoteBranches{}}
	if current != nil {
		currentRef := heads + *current
		if present[currentRef] && matches(*current) {
			result.Current = &ForgeBaseBranch{Ref: currentRef, Name: *current}
		}
	}
	for _, candidate := range groups {
		if len(candidate.branches) == 0 {
			continue
		}
		result.Remotes = append(result.Remotes, ForgeRemoteBranches{
			Name: candidate.remote.Name, Repository: repositoryOf(candidate.remote), Branches: candidate.branches,
		})
	}
	return result
}

// ParseRemotes groups the lines of `git remote -v` by remote.
func ParseRemotes(output string) []GitRemote {
	names := []string{}
	urls := map[string][]string{}
	for _, line := range splitLines(output) {
		match := remoteLine.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		name, url, direction := match[1], match[2], match[3]
		held, ok := urls[name]
		if !ok {
			held = []string{}
			urls[name] = held
			names = append(names, name)
		}
		if contains(held, url) {
			continue
		}
		if direction == "fetch" {
			urls[name] = append([]string{url}, held...)
		} else {
			urls[name] = append(held, url)
		}
	}
	remotes := make([]GitRemote, 0, len(names))
	for _, name := range names {
		remotes = append(remotes, GitRemote{Name: name, URLs: urls[name]})
	}
	return remotes
}

// UpstreamOwner is DSH's `{ remote, branch }`.
type UpstreamOwner struct {
	Remote GitRemote
	Branch string
}

// UpstreamBranch splits an upstream branch such as `origin/feature/x` into its
// remote and the branch on that remote.
func upstreamBranch(upstream string, remotes []GitRemote) *UpstreamOwner {
	var longest *GitRemote
	for index := range remotes {
		candidate := &remotes[index]
		if !strings.HasPrefix(upstream, candidate.Name+"/") {
			continue
		}
		if longest == nil || len(candidate.Name) > len(longest.Name) {
			longest = candidate
		}
	}
	if longest == nil {
		return nil
	}
	return &UpstreamOwner{Remote: *longest, Branch: upstream[len(longest.Name)+1:]}
}

// RemoteRepository names the repository a remote's group shows.
func RemoteRepository(remote GitRemote, recognize func(url string) *ForgeRepositoryName) *string {
	for _, url := range remote.URLs {
		if repository := recognize(url); repository != nil {
			value := repository.Owner + "/" + repository.Name
			return &value
		}
	}
	if len(remote.URLs) == 0 {
		return nil
	}
	value := urlUserInfo.ReplaceAllString(remote.URLs[0], "$1")
	return &value
}

// ForgeRepositoryName is the owner and name a provider recognizes from a URL.
type ForgeRepositoryName struct {
	Owner string
	Name  string
}

// RemoteOrder orders remotes for code host recognition: the upstream's remote
// first, then `origin`, then the rest in listed order.
func RemoteOrder(upstream *string, remotes []GitRemote) []GitRemote {
	var tracked *GitRemote
	if upstream != nil {
		if owner := upstreamBranch(*upstream, remotes); owner != nil {
			tracked = &owner.Remote
		}
	}
	rank := func(remote GitRemote) int {
		if tracked != nil && remote.Name == tracked.Name {
			return 0
		}
		if remote.Name == "origin" {
			return 1
		}
		return 2
	}
	ordered := append([]GitRemote{}, remotes...)
	sort.SliceStable(ordered, func(left, right int) bool { return rank(ordered[left]) < rank(ordered[right]) })
	return ordered
}
