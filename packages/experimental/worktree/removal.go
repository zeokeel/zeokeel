// Port of DSH packages/experimental/worktree/src/removal.ts: identity
// validation shared by restoration and removal, and the conservative
// inspection before a checkout is removed.

package worktree

import (
	"context"
	"slices"
	"strings"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
)

// GitRead runs one Git command in the owner's confinement and reports its
// complete bounded output.
type GitRead func(directory string, args []string) (CommandResult, error)

// GitScan runs one Git command in the owner's confinement and passes each
// NUL-terminated stdout field to onField without retaining the output; false
// from onField ends the command. It reports true when onField ended it.
type GitScan func(directory string, args []string, onField func(field string) bool) (bool, error)

// GitCommands are the confined Git runners inspection and removal use.
type GitCommands struct {
	// Read runs commands whose output stays small, read whole.
	Read GitRead
	// Scan runs commands whose output grows with the repository or its
	// worktrees, read as it arrives.
	Scan GitScan
}

// CheckoutIdentity holds the resolved canonical locations of a recorded
// checkout that validation confirmed.
type CheckoutIdentity struct {
	Root   dshfs.FsTarget
	Target dshfs.FsTarget
}

// trimLineEnd is `.replace(/\r?\n$/, ”)`.
func trimLineEnd(value string) string {
	if strings.HasSuffix(value, "\r\n") {
		return value[:len(value)-2]
	}
	return strings.TrimSuffix(value, "\n")
}

// CheckoutIdentityOf confirms that a recorded checkout names a canonical
// directory inside the configured pool (directory) of the source checkout it
// claims, and that the source is still that repository's top level. It
// returns nil when any identity check fails.
func CheckoutIdentityOf(
	signal context.Context, fs dshfs.FileSystem, directory string, request RestoreWorktreeRequest, run GitRead,
) (*CheckoutIdentity, error) {
	path, repositoryRoot := request.Path, request.RepositoryRoot
	root, err := fs.Resolve(signal, repositoryRoot, dshfs.ResolveOptions{})
	if err != nil {
		return nil, err
	}
	pool, err := fs.Resolve(signal, directory, dshfs.ResolveOptions{Cwd: repositoryRoot})
	if err != nil {
		return nil, err
	}
	target, err := fs.Resolve(signal, path, dshfs.ResolveOptions{Cwd: repositoryRoot})
	if err != nil {
		return nil, err
	}
	if fs.ProcessPath(root) != repositoryRoot || fs.ProcessPath(target) != path ||
		!fs.Contains(root, pool) || !fs.Contains(pool, target) || pool.TargetKey == target.TargetKey {
		return nil, nil
	}
	top, err := run(repositoryRoot, []string{"rev-parse", "--show-toplevel"})
	if err != nil {
		return nil, err
	}
	actualRoot, err := fs.Resolve(signal, trimLineEnd(top.Stdout), dshfs.ResolveOptions{Cwd: repositoryRoot})
	if err != nil {
		return nil, err
	}
	if actualRoot.TargetKey != root.TargetKey {
		return nil, nil
	}
	return &CheckoutIdentity{Root: root, Target: target}, nil
}

// Registration finds the registration of target among the source
// repository's worktrees. The listing grows with the number of worktrees; it
// is streamed without an output limit, and its entries are kept in memory
// while target is resolved. It returns the porcelain fields of the matching
// entry, or nil when none is registered.
func Registration(
	signal context.Context, fs dshfs.FileSystem, repositoryRoot string, target dshfs.FsTarget, scan GitScan,
) ([]string, error) {
	type entry struct {
		path   string
		fields *[]string
	}
	var entries []entry
	// Each entry of the -z porcelain listing starts with its worktree line and ends with an empty field.
	var fields *[]string
	if _, err := scan(repositoryRoot, []string{"worktree", "list", "--porcelain", "-z"}, func(field string) bool {
		if rest, ok := strings.CutPrefix(field, "worktree "); ok {
			fields = &[]string{field}
			entries = append(entries, entry{path: rest, fields: fields})
		} else if field != "" && fields != nil {
			*fields = append(*fields, field)
		}
		return true
	}); err != nil {
		return nil, err
	}
	for _, entry := range entries {
		recorded, err := fs.Resolve(signal, entry.path, dshfs.ResolveOptions{Cwd: repositoryRoot})
		if err != nil {
			return nil, err
		}
		if recorded.TargetKey == target.TargetKey {
			return *entry.fields, nil
		}
	}
	return nil, nil
}

// RemoveCheckout inspects the checkout and, when eligible and still admitted
// after inspection, removes it and its registration with a non-force `git
// worktree remove`. The branch is never deleted; a failure can leave a
// partial directory. It reports true when removed; false when inspection or
// admission retains it; Git failures return an error.
func RemoveCheckout(
	signal context.Context, fs dshfs.FileSystem, directory string, request RestoreWorktreeRequest, git GitCommands, admit func() bool,
) (bool, error) {
	eligible, err := InspectRemoval(signal, fs, directory, request, git)
	if err != nil || !eligible {
		return false, err
	}
	if err := aborted(signal); err != nil {
		return false, err
	}
	if !admit() {
		return false, nil
	}
	if _, err := git.Read(request.RepositoryRoot, []string{"worktree", "remove", "--", request.Path}); err != nil {
		return false, err
	}
	return true, nil
}

// InspectRemoval verifies checkout identity and that `git status` reports no
// tracked changes or untracked files; its output is read only up to the first
// entry. Ignored files are not counted, nor are edits to skip-worktree or
// assume-unchanged files, which `git status` hides; `git worktree remove`
// discards both. A checkout whose administrative directory holds submodule
// repositories is ineligible, as Git refuses to remove it; a committed
// embedded repository is not inspected, so Git's refusal of that removal
// fails. It reports false for an ineligible checkout.
func InspectRemoval(
	signal context.Context, fs dshfs.FileSystem, directory string, request RestoreWorktreeRequest, git GitCommands,
) (bool, error) {
	path, branch := request.Path, request.Branch
	identity, err := CheckoutIdentityOf(signal, fs, directory, request, git.Read)
	if err != nil || identity == nil {
		return false, err
	}
	info, err := fs.Lstat(signal, path, dshfs.ResolveOptions{})
	if err != nil {
		return false, err
	}
	if info == nil || info.Type != "directory" {
		return false, nil
	}
	fields, err := Registration(signal, fs, request.RepositoryRoot, identity.Target, git.Scan)
	if err != nil {
		return false, err
	}
	// The primary registration is excluded even when the configured pool contains it.
	if fields == nil || !slices.Contains(fields, "branch refs/heads/"+branch) || slices.ContainsFunc(fields, func(field string) bool {
		return field == "detached" || strings.HasPrefix(field, "locked") || strings.HasPrefix(field, "prunable")
	}) {
		return false, nil
	}
	head, err := git.Read(path, []string{"symbolic-ref", "HEAD"})
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(head.Stdout) != "refs/heads/"+branch {
		return false, nil
	}
	changed, err := git.Scan(path, []string{"status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignore-submodules=none"}, func(string) bool { return false })
	if err != nil || changed {
		return false, err
	}
	// Git refuses removal whenever this directory exists, populated or not.
	modules, err := git.Read(path, []string{"rev-parse", "--git-path", "modules"})
	if err != nil {
		return false, err
	}
	present, err := fs.Lstat(signal, trimLineEnd(modules.Stdout), dshfs.ResolveOptions{Cwd: path})
	if err != nil {
		return false, err
	}
	return present == nil, nil
}
