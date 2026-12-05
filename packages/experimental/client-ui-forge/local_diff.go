// Port of DSH packages/experimental/client-ui-forge/src/local-diff.ts: local
// changes of a Session's checkout, the text of one side of one file, and the
// size of the `branch` scope for the panel's card.

package clientuiforge

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// DiffConfig is Git limits plus the size limits of local diffs.
type DiffConfig struct {
	GitConfig
	// MaxDiffBytes is the largest patch, untracked file, or new-side file.
	MaxDiffBytes float64
	// MaxUntrackedFiles is most untracked files listed.
	MaxUntrackedFiles float64
}

// ForkPoint is the commit the `branch` scope compares with and its label.
type ForkPoint struct {
	Commit string
	Label  string
	// Worktree says whether Commit is the base of the Session's created worktree.
	Worktree bool
}

// DiffTooLarge is why a patch, a file list, or a file was refused.
type DiffTooLarge struct{ Message string }

// Error is the message.
func (e *DiffTooLarge) Error() string { return e.Message }

// FilterConfigError is why no comparison ran: filter configuration could not be
// read completely.
type FilterConfigError struct {
	Message string
	Cause   error
}

// Error is the message.
func (e *FilterConfigError) Error() string { return e.Message }

// Unwrap exposes the cause.
func (e *FilterConfigError) Unwrap() error { return e.Cause }

// NoForkPoint is why the `branch` scope has no fork point.
type NoForkPoint struct{ Message string }

// Error is the message.
func (e *NoForkPoint) Error() string { return e.Message }

// BaseMissing is why the chosen base branch of the `branch` scope failed.
type BaseMissing struct{ Message string }

// Error is the message.
func (e *BaseMissing) Error() string { return e.Message }

// HeadMissing is why the branch a scope reads in place of the checkout failed.
type HeadMissing struct{ Message string }

// Error is the message.
func (e *HeadMissing) Error() string { return e.Message }

// CommitsMissing is why chosen commits are not among the `branch` scope's.
type CommitsMissing struct{ Message string }

// Error is the message.
func (e *CommitsMissing) Error() string { return e.Message }

// CommitsNotLinear is why chosen commits are not one run of first parents.
type CommitsNotLinear struct{ Message string }

// Error is the message.
func (e *CommitsNotLinear) Error() string { return e.Message }

// SessionHead is the Session's own HEAD, which another branch is compared with.
type SessionHead struct {
	Commit string
	Label  string
	// Ref is the full ref of the checked-out branch, nil when HEAD is detached.
	Ref *string
}

var commitName = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// LOG_FORMAT is one commit per record: object name, first parent, author,
// author date, and subject, separated by NUL.
const logFormat = "--format=%H%x00%P%x00%an%x00%aI%x00%s%x1e"

// diffArgs disables executable diff helpers and submodule working-tree
// inspection, and preserves recorded submodule commit changes.
var diffArgs = []string{
	"-c", "core.quotePath=false", "diff", "--no-ext-diff", "--no-textconv", "--submodule=short",
	"--ignore-submodules=dirty", "--no-color", "-M", "--src-prefix=a/", "--dst-prefix=b/",
}

// diffFilterOverrides disables enumerated clean/process filters for one diff
// without modifying Git configuration.
func diffFilterOverrides(git Git) (map[string]string, error) {
	configured, err := git("filters", []string{"config", "--null", "--name-only", "--get-regexp", `^filter\.`}, []int{0, 1}, nil)
	if err != nil {
		return nil, &FilterConfigError{Message: "Cannot read complete Git filter configuration; comparison was not run", Cause: err}
	}
	overrides := map[string]string{}
	for _, key := range strings.Split(configured.Stdout, "\x00") {
		if !strings.HasSuffix(key, ".clean") && !strings.HasSuffix(key, ".process") {
			continue
		}
		driver := key[:strings.LastIndex(key, ".")]
		overrides[driver+".clean"] = ""
		overrides[driver+".process"] = ""
		overrides[driver+".required"] = "false"
	}
	return overrides, nil
}

// SessionHeadOf reads the Session's own HEAD; nil while the checked-out branch
// has no commit.
func SessionHeadOf(git Git, checkout ForgeCheckout) (*SessionHead, error) {
	head, err := git("session-head", []string{"rev-parse", "--verify", "--quiet", "HEAD^{commit}"}, []int{0, 1}, nil)
	if err != nil {
		return nil, err
	}
	var commit *string
	if head.ExitCode == 0 {
		commit = ParseName(head.Stdout)
	}
	if commit == nil {
		return nil, nil
	}
	if checkout.Branch == nil {
		short := *commit
		if len(short) > 7 {
			short = short[:7]
		}
		return &SessionHead{Commit: *commit, Label: short}, nil
	}
	ref := LOCAL_REF_PREFIX + *checkout.Branch
	return &SessionHead{Commit: *commit, Label: *checkout.Branch, Ref: &ref}, nil
}

// ForkPointOf finds where the `branch` scope forks while no base branch is
// chosen.
func ForkPointOf(
	git Git, inspection *Inspection, created *ForgeSessionWorktree, tip string, against *SessionHead,
) (*ForkPoint, error) {
	if against != nil {
		return mergeBaseOfTwo(git, tip, against.Commit, against.Label)
	}
	if tip == "HEAD" && created != nil && created.Path == inspection.Checkout.Root {
		label := created.BaseCommit
		if created.From != nil {
			label = BranchLabel(*created.From)
		} else if len(label) > 7 {
			label = label[:7]
		}
		return &ForkPoint{Commit: created.BaseCommit, Label: label, Worktree: true}, nil
	}
	for _, remote := range RemoteOrder(inspection.Upstream, inspection.Remotes) {
		head, err := git("remote-head", []string{"symbolic-ref", "--quiet", "--short", "refs/remotes/" + remote.Name + "/HEAD"}, []int{0, 1, 128}, nil)
		if err != nil {
			return nil, err
		}
		if head.ExitCode != 0 {
			continue
		}
		base := ParseName(head.Stdout)
		if base == nil {
			continue
		}
		return mergeBaseOfTwo(git, tip, *base, *base)
	}
	return nil, nil
}

// mergeBaseOfTwo is the merge base of tip with a revision, under a label.
func mergeBaseOfTwo(git Git, tip, revision, label string) (*ForkPoint, error) {
	merge, err := git("merge-base", []string{"merge-base", tip, revision}, []int{0, 1, 128}, nil)
	if err != nil {
		return nil, err
	}
	if merge.ExitCode != 0 {
		return nil, nil
	}
	commit := ParseName(merge.Stdout)
	if commit == nil {
		return nil, nil
	}
	return &ForkPoint{Commit: *commit, Label: label}, nil
}

// ChosenForkPoint finds where the `branch` scope forks from a chosen base.
func ChosenForkPoint(git Git, ref string, tip string) (*ForkPoint, error) {
	branch, present, err := branchOf(git, ref)
	if err != nil {
		return nil, err
	}
	if !present {
		return nil, &BaseMissing{Message: "The base branch " + branch + " does not exist"}
	}
	return mergeBaseOfTwo(git, tip, ref, branch)
}

// BranchTip checks the branch a scope shows in place of the checkout.
func BranchTip(git Git, ref string) (string, error) {
	branch, present, err := branchOf(git, ref)
	if err != nil {
		return "", err
	}
	if !present {
		return "", &HeadMissing{Message: "The branch " + branch + " does not exist"}
	}
	return ref, nil
}

// branchOf is the name of a branch ref and whether the ref exists.
func branchOf(git Git, ref string) (string, bool, error) {
	prefix := ""
	for _, candidate := range BASE_REF_PREFIXES {
		if strings.HasPrefix(ref, candidate) && len(ref) > len(candidate) {
			prefix = candidate
			break
		}
	}
	if prefix == "" {
		return "", false, fmt.Errorf("forge-panel: %s is not a branch ref", jsQuote(ref))
	}
	present, err := git("show-ref", []string{"show-ref", "--verify", "--quiet", ref}, []int{0, 1}, nil)
	if err != nil {
		return "", false, err
	}
	return ref[len(prefix):], present.ExitCode == 0, nil
}

// BaseBranches lists the branches the `branch` scope can compare with.
func BaseBranches(
	git Git, inspection *Inspection, created *ForgeSessionWorktree, query string, limit int, tip string, against *SessionHead,
) (ForgeBaseBranches, error) {
	fork, err := ForkPointOf(git, inspection, created, tip, against)
	if err != nil {
		return ForgeBaseBranches{}, err
	}
	args := append([]string{"for-each-ref", "--sort=-committerdate", "--format=%(refname)%00%(symref)"}, BASE_REF_PREFIXES...)
	refs, err := git("base-branches", args, nil, nil)
	if err != nil {
		return ForgeBaseBranches{}, err
	}
	hidden := []string{}
	if tip != "HEAD" {
		hidden = append(hidden, tip)
	} else if inspection.Checkout.Branch != nil {
		hidden = append(hidden, LOCAL_REF_PREFIX+*inspection.Checkout.Branch)
	}
	if against != nil && against.Ref != nil {
		hidden = append(hidden, *against.Ref)
	}
	selection := ParseBaseBranches(refs.Stdout, hidden, query, limit)
	trees, err := BranchWorktrees(git)
	if err != nil {
		return ForgeBaseBranches{}, err
	}
	result := ForgeBaseBranches{Remote: selection.Remote, Local: []ForgeBaseBranch{}}
	if fork != nil {
		result.Automatic = &ForgeAutomaticBase{Name: fork.Label, Worktree: fork.Worktree}
	}
	for _, branch := range selection.Local {
		if worktree, ok := trees[branch.Ref]; ok {
			value := worktree
			branch.Worktree = &value
		}
		result.Local = append(result.Local, branch)
	}
	return result, nil
}

// BranchWorktrees finds the worktree that has each branch checked out.
func BranchWorktrees(git Git) (map[string]string, error) {
	listing, err := git("worktrees", []string{"worktree", "list", "--porcelain"}, nil, nil)
	if err != nil {
		return nil, err
	}
	return ParseWorktrees(listing.Stdout), nil
}

// LocalDiff reads the changes one scope covers at root.
func LocalDiff(
	ctx cordis.Context, config DiffConfig, sess Session, root string, fork *ForkPoint, scope ForgeLocalScope,
	layers *FileLayers, signal context.Context, tip string,
) (ForgeLocalDiff, error) {
	git, err := GitIn(ctx, configWithOutput(config, config.MaxDiffBytes), sess, root, signal, nil)
	if err != nil {
		return ForgeLocalDiff{}, err
	}
	rangeArgs := []string{}
	switch scope.Kind {
	case ScopeBranch:
		if fork == nil {
			return ForgeLocalDiff{}, &NoForkPoint{Message: "The checkout has no fork point to compare its branch with"}
		}
		if scope.Commits != nil {
			return commitsDiff(git, fork, *scope.Commits, layers, tip)
		}
		if tip != "HEAD" {
			return treeDiff(git, fork, fork.Commit, tip, layers)
		}
		rangeArgs = []string{fork.Commit}
	case ScopeUncommitted:
		head, err := headOrEmptyTree(git)
		if err != nil {
			return ForgeLocalDiff{}, err
		}
		rangeArgs = []string{head}
	case ScopeUnstaged:
	case ScopeStaged:
		head, err := headOrEmptyTree(git)
		if err != nil {
			return ForgeLocalDiff{}, err
		}
		rangeArgs = []string{"--cached", head}
	default:
		return ForgeLocalDiff{}, fmt.Errorf("forge-panel: unknown local scope %q", scope.Kind)
	}
	overrides, err := diffFilterOverrides(git)
	if err != nil {
		return ForgeLocalDiff{}, err
	}
	diffArgsFull := append(append([]string{}, diffArgs...), rangeArgs...)
	diffArgsFull = append(diffArgsFull, "--")
	output, err := boundedGit(git("diff", diffArgsFull, nil, overrides))
	if err != nil {
		return ForgeLocalDiff{}, err
	}
	tracked, err := ParseDiff(output.Stdout)
	if err != nil {
		return ForgeLocalDiff{}, err
	}
	if scope.Kind == ScopeStaged {
		shown, err := boundedGit(git("attributes", []string{"show", ":" + ATTRIBUTES_PATH}, []int{0, 128}, nil))
		if err != nil {
			return ForgeLocalDiff{}, err
		}
		attributes := ""
		if shown.ExitCode == 0 {
			attributes = shown.Stdout
		}
		return ForgeLocalDiff{Base: nil, Files: layers.Classify(tracked, attributes), Omitted: 0}, nil
	}
	untracked, omitted, err := untrackedFiles(ctx, config, git, root, signal)
	if err != nil {
		return ForgeLocalDiff{}, err
	}
	attributes := ""
	content, readErr := readFile(ctx, config, root, ATTRIBUTES_PATH, signal)
	if readErr == nil {
		if text, ok := decodeText(content); ok {
			attributes = text
		}
	} else if !isFsError(readErr, "FS_NOT_FOUND") {
		return ForgeLocalDiff{}, readErr
	}
	var base *string
	if scope.Kind == ScopeBranch && fork != nil {
		label := fork.Label
		base = &label
	}
	files := append(append([]ParsedDiffFile{}, tracked...), untracked...)
	return ForgeLocalDiff{Base: base, Files: layers.Classify(files, attributes), Omitted: omitted}, nil
}

// LocalText reads the new side of one file in a scope.
func LocalText(
	ctx cordis.Context, config DiffConfig, sess Session, root string, scope ForgeLocalScope, path string,
	signal context.Context, tip string,
) (string, error) {
	if !InsideCheckout(path) {
		return "", fmt.Errorf("forge-panel: %s is not a path inside the checkout", jsQuote(path))
	}
	var chosen *string
	if scope.Kind == ScopeBranch && scope.Commits != nil {
		chosen = &scope.Commits.To
	}
	if chosen != nil && !commitName.MatchString(*chosen) {
		return "", &CommitsMissing{Message: "The chosen commit is not a full object name"}
	}
	commit := ""
	hasCommit := false
	switch {
	case scope.Kind == ScopeStaged:
		hasCommit = true
	case chosen != nil:
		commit, hasCommit = *chosen, true
	case scope.Kind == ScopeBranch && tip != "HEAD":
		commit, hasCommit = tip, true
	}
	var text string
	var ok bool
	if hasCommit {
		git, err := GitIn(ctx, configWithOutput(config, config.MaxDiffBytes), sess, root, signal, nil)
		if err != nil {
			return "", err
		}
		shown, err := boundedGit(git("show", []string{"show", commit + ":" + path}, nil, nil))
		if err != nil {
			return "", err
		}
		text, ok = shown.Stdout, true
		if strings.ContainsRune(probeText(shown.Stdout), 0) {
			ok = false
		}
	} else {
		content, err := readFile(ctx, config, root, path, signal)
		if err != nil {
			return "", err
		}
		text, ok = decodeText(content)
	}
	if !ok {
		return "", fmt.Errorf("forge-panel: %s is binary", path)
	}
	return text, nil
}

// probeText is the first 8000 bytes Git inspects before calling content binary.
func probeText(text string) string {
	if len(text) > BINARY_PROBE_BYTES {
		return text[:BINARY_PROBE_BYTES]
	}
	return text
}

// LocalOldText reads the old side of one changed file in a scope; nil when the
// old side has no such file or holds binary content.
func LocalOldText(
	ctx cordis.Context, config DiffConfig, sess Session, root string, scope ForgeLocalScope, fork *ForkPoint,
	path string, signal context.Context,
) (*string, error) {
	if !InsideCheckout(path) {
		return nil, fmt.Errorf("forge-panel: %s is not a path inside the checkout", jsQuote(path))
	}
	revision := ""
	switch scope.Kind {
	case ScopeBranch:
		if fork == nil {
			return nil, &NoForkPoint{Message: "The checkout has no fork point to compare its branch with"}
		}
		if scope.Commits != nil {
			if !commitName.MatchString(scope.Commits.From) {
				return nil, &CommitsMissing{Message: "The chosen commit is not a full object name"}
			}
			revision = scope.Commits.From + "^"
		} else {
			revision = fork.Commit
		}
	case ScopeUnstaged:
	case ScopeUncommitted, ScopeStaged:
		revision = "HEAD"
	default:
		return nil, fmt.Errorf("forge-panel: unknown local scope %q", scope.Kind)
	}
	git, err := GitIn(ctx, configWithOutput(config, config.MaxDiffBytes), sess, root, signal, nil)
	if err != nil {
		return nil, err
	}
	shown, err := boundedGit(git("show", []string{"show", revision + ":" + path}, []int{0, 128}, nil))
	if err != nil {
		return nil, err
	}
	if shown.ExitCode != 0 || strings.ContainsRune(probeText(shown.Stdout), 0) {
		return nil, nil
	}
	text := shown.Stdout
	return &text, nil
}

// LocalChanges measures the `branch` scope for the panel's card.
func LocalChanges(
	ctx cordis.Context, config DiffConfig, sess Session, inspection *Inspection, created *ForgeSessionWorktree, signal context.Context,
) (*ForgeLocalChanges, error) {
	root := inspection.Checkout.Root
	git, err := GitIn(ctx, config.GitConfig, sess, root, signal, nil)
	if err != nil {
		return nil, err
	}
	fork, err := ForkPointOf(git, inspection, created, "HEAD", nil)
	if err != nil || fork == nil {
		return nil, err
	}
	overrides, err := diffFilterOverrides(git)
	if err != nil {
		return nil, err
	}
	numstatArgs := append(append([]string{}, diffArgs...), "--numstat", "-z", fork.Commit, "--")
	numstat, err := git("numstat", numstatArgs, nil, overrides)
	if err != nil {
		return nil, err
	}
	listing, err := GitIn(ctx, configWithOutput(config, config.MaxDiffBytes), sess, root, signal, nil)
	if err != nil {
		return nil, err
	}
	untracked, _, err := untrackedFiles(ctx, config, listing, root, signal)
	if err != nil {
		return nil, err
	}
	files := ParseNumstat(numstat.Stdout)
	for _, file := range untracked {
		files = append(files, ForgeChangedFile{Path: file.Path, Additions: file.Additions, Deletions: 0, Binary: file.Binary})
	}
	return &ForgeLocalChanges{Base: fork.Label, Files: files}, nil
}

// AheadOf counts the commits the checkout has beyond a change request's head.
func AheadOf(git Git, branch, commit string) (*int, error) {
	head, err := git("symbolic-ref", []string{"symbolic-ref", "--quiet", "--short", "HEAD"}, []int{0, 1, 128}, nil)
	if err != nil {
		return nil, err
	}
	if head.ExitCode != 0 {
		return nil, nil
	}
	name := ParseName(head.Stdout)
	if name == nil || *name != branch {
		return nil, nil
	}
	present, err := git("cat-file", []string{"cat-file", "-e", commit + "^{commit}"}, []int{0, 1, 128}, nil)
	if err != nil {
		return nil, err
	}
	if present.ExitCode != 0 {
		return nil, nil
	}
	count, err := git("rev-list", []string{"rev-list", "--count", commit + "..HEAD"}, nil, nil)
	if err != nil {
		return nil, err
	}
	value, convErr := strconv.Atoi(strings.TrimSpace(count.Stdout))
	if convErr != nil {
		return nil, convErr
	}
	return &value, nil
}

// LocalCommits lists the commits of the `branch` scope.
func LocalCommits(git Git, fork *ForkPoint, limit int, tip string) (ForgeLocalCommits, error) {
	head, err := git("head", []string{"rev-parse", "--verify", tip}, nil, nil)
	if err != nil {
		return ForgeLocalCommits{}, err
	}
	listed, err := branchCommits(git, fork, tip, limit+1)
	if err != nil {
		return ForgeLocalCommits{}, err
	}
	commits := listed
	truncated := false
	if len(listed) > limit {
		commits = listed[len(listed)-limit:]
		truncated = true
	}
	return ForgeLocalCommits{HeadSha: strings.TrimSpace(head.Stdout), Commits: commits, Truncated: truncated}, nil
}

// branchCommits reads the commits between the fork point and the tip, parents
// before children.
func branchCommits(git Git, fork *ForkPoint, tip string, limit int) ([]forge.ForgeCommit, error) {
	args := []string{"log", "--no-show-signature", "--topo-order", "--reverse"}
	if limit > 0 {
		args = append(args, "--max-count="+strconv.Itoa(limit))
	}
	args = append(args, logFormat, fork.Commit+".."+tip, "--")
	output, err := git("log", args, nil, nil)
	if err != nil {
		return nil, err
	}
	commits := []forge.ForgeCommit{}
	for _, record := range strings.Split(output.Stdout, "\x1e") {
		fields := strings.Split(strings.TrimPrefix(record, "\n"), "\x00")
		if len(fields) != 5 {
			continue
		}
		var parent *string
		if first := strings.Fields(fields[1]); len(first) > 0 {
			parent = &first[0]
		}
		commits = append(commits, forge.ForgeCommit{
			Sha: fields[0], Parent: parent, Title: fields[4], Author: strPtrOrNil(fields[2]), AuthoredAt: fields[3],
		})
	}
	return commits, nil
}

func strPtrOrNil(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// commitsDiff reads the committed changes of consecutive commits.
func commitsDiff(git Git, fork *ForkPoint, chosen ForgeCommitRange, layers *FileLayers, tip string) (ForgeLocalDiff, error) {
	if !commitName.MatchString(chosen.From) || !commitName.MatchString(chosen.To) {
		return ForgeLocalDiff{}, &CommitsMissing{Message: "The chosen commits are not full object names"}
	}
	listed, err := branchCommits(git, fork, tip, 0)
	if err != nil {
		return ForgeLocalDiff{}, err
	}
	start := RangeStart(listed, chosen)
	if start.Kind == RangeStartMissing {
		return ForgeLocalDiff{}, &CommitsMissing{Message: "The chosen commits are no longer on the branch"}
	}
	if start.Kind == RangeStartNotLinear {
		return ForgeLocalDiff{}, &CommitsNotLinear{Message: "The chosen commits are not one run of first parents"}
	}
	from := start.Commit.Parent
	if from == nil {
		empty, err := emptyTree(git)
		if err != nil {
			return ForgeLocalDiff{}, err
		}
		from = &empty
	}
	return treeDiff(git, fork, *from, chosen.To, layers)
}

// treeDiff reads the committed changes from one revision to another.
func treeDiff(git Git, fork *ForkPoint, from, to string, layers *FileLayers) (ForgeLocalDiff, error) {
	overrides, err := diffFilterOverrides(git)
	if err != nil {
		return ForgeLocalDiff{}, err
	}
	args := append(append([]string{}, diffArgs...), from, to, "--")
	output, err := boundedGit(git("diff", args, nil, overrides))
	if err != nil {
		return ForgeLocalDiff{}, err
	}
	tracked, err := ParseDiff(output.Stdout)
	if err != nil {
		return ForgeLocalDiff{}, err
	}
	shown, err := boundedGit(git("attributes", []string{"show", to + ":" + ATTRIBUTES_PATH}, []int{0, 128}, nil))
	if err != nil {
		return ForgeLocalDiff{}, err
	}
	attributes := ""
	if shown.ExitCode == 0 {
		attributes = shown.Stdout
	}
	label := fork.Label
	return ForgeLocalDiff{Base: &label, Files: layers.Classify(tracked, attributes), Omitted: 0}, nil
}

// headOrEmptyTree is HEAD, or the empty tree while the branch has no commit.
func headOrEmptyTree(git Git) (string, error) {
	head, err := git("head", []string{"rev-parse", "--verify", "--quiet", "HEAD"}, []int{0, 1}, nil)
	if err != nil {
		return "", err
	}
	if head.ExitCode == 0 {
		return "HEAD", nil
	}
	return emptyTree(git)
}

// emptyTree is the object name of the empty tree.
func emptyTree(git Git) (string, error) {
	out, err := git("empty-tree", []string{"hash-object", "-t", "tree", "--stdin"}, nil, nil)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out.Stdout), nil
}

// untrackedFiles lists untracked files Git does not ignore, at most
// `maxUntrackedFiles`, with the count left out.
func untrackedFiles(
	ctx cordis.Context, config DiffConfig, git Git, root string, signal context.Context,
) ([]ParsedDiffFile, int, error) {
	listed, err := boundedGit(git("untracked", []string{"ls-files", "--others", "--exclude-standard", "-z"}, nil, nil))
	if err != nil {
		return nil, 0, err
	}
	paths := []string{}
	for _, path := range strings.Split(listed.Stdout, "\x00") {
		if len(path) > 0 && !strings.HasSuffix(path, "/") {
			paths = append(paths, path)
		}
	}
	files := []ParsedDiffFile{}
	limit := int(config.MaxUntrackedFiles)
	for index, path := range paths {
		if index >= limit {
			break
		}
		content, readErr := readFile(ctx, config, root, path, signal)
		if readErr != nil {
			var tooLarge *DiffTooLarge
			if errors.As(readErr, &tooLarge) {
				files = append(files, OversizedUntrackedFile(path))
				continue
			}
			if isFsError(readErr, "") {
				continue
			}
			return nil, 0, readErr
		}
		files = append(files, UntrackedFile(path, content))
	}
	omitted := len(paths) - limit
	if omitted < 0 {
		omitted = 0
	}
	return files, omitted, nil
}

// readFile reads one file of the checkout through `ctx.fs`, at most
// `maxDiffBytes`.
func readFile(ctx cordis.Context, config DiffConfig, root, path string, signal context.Context) ([]byte, error) {
	fileSystem, err := ctx.Require(dshfs.Key)
	if err != nil {
		return nil, err
	}
	target, err := fileSystem.Resolve(signal, path, dshfs.ResolveOptions{Cwd: root})
	if err != nil {
		return nil, err
	}
	content, err := fileSystem.ReadBytes(signal, target, int64(config.MaxDiffBytes))
	if err != nil {
		if isFsError(err, "FS_TOO_LARGE") {
			return nil, &DiffTooLarge{Message: path + " exceeds maxDiffBytes"}
		}
		return nil, err
	}
	return content, nil
}

// isFsError reports whether err is a filesystem error with the code (any code
// when code is empty).
func isFsError(err error, code string) bool {
	var fsError *dshfs.FsError
	if !errors.As(err, &fsError) {
		return false
	}
	if code == "" {
		return true
	}
	actual, _ := dsherror.CodeOf(err)
	return actual == code
}

// boundedGit translates the runner's output limit into DiffTooLarge.
func boundedGit(output GitOutput, err error) (GitOutput, error) {
	if err != nil {
		var tooLarge *GitOutputTooLarge
		if errors.As(err, &tooLarge) {
			return GitOutput{}, &DiffTooLarge{Message: tooLarge.Message}
		}
		return GitOutput{}, err
	}
	return output, nil
}

// InsideCheckout reports whether a diff path stays inside the checkout:
// relative, without NUL, and without a `..` segment.
func InsideCheckout(path string) bool {
	if len(path) == 0 || strings.ContainsRune(path, 0) || strings.HasPrefix(path, "/") {
		return false
	}
	if len(path) >= 2 && path[1] == ':' && ((path[0] >= 'A' && path[0] <= 'Z') || (path[0] >= 'a' && path[0] <= 'z')) {
		return false
	}
	for _, segment := range regexp.MustCompile(`[/\\]`).Split(path, -1) {
		if segment == ".." {
			return false
		}
	}
	return true
}

// configWithOutput is the Git configuration with another output limit.
func configWithOutput(config DiffConfig, maxOutputBytes float64) GitConfig {
	config.GitConfig.MaxOutputBytes = maxOutputBytes
	return config.GitConfig
}
