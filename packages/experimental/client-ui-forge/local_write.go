// Port of DSH packages/experimental/client-ui-forge/src/local-write.ts: writes
// a person makes from the changes view to a Session's checkout.

package clientuiforge

import (
	"context"
	"fmt"
	"regexp"

	cordis "github.com/zeokeel/zeokeel-kernel"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
)

// LocalChangesStale is why a write was refused before anything was written: a
// file's unstaged change differs from the change the reader saw.
type LocalChangesStale struct{ Message string }

// Error is the message.
func (e *LocalChangesStale) Error() string { return e.Message }

// LocalPathReplaced is why a write was refused: a file listed as deleted has a
// directory at its path.
type LocalPathReplaced struct{ Message string }

// Error is the message.
func (e *LocalPathReplaced) Error() string { return e.Message }

// treeName is a full SHA-1 or SHA-256 object name, the only form of a tree Git
// receives.
var treeName = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// pathCharacters bounds the paths one command receives.
const pathCharacters = 16_000

// LocalWrite applies one write to the checkout at root.
func LocalWrite(
	ctx cordis.Context, config DiffConfig, sess Session, root string, write ForgeLocalWrite, layers *FileLayers, signal context.Context,
) (ForgeLocalWriteResult, error) {
	git := GitUnconfined(ctx, config.GitConfig, root, signal)
	unstaged := func(files []ForgeLocalWriteFile) ([]ForgeDiffFile, error) {
		return listedUnstaged(ctx, config, sess, root, files, layers, signal)
	}
	switch write.Kind {
	case WriteStage:
		files, err := unstaged(write.Files)
		if err != nil {
			return ForgeLocalWriteResult{}, err
		}
		undo, err := indexTree(git)
		if err != nil {
			return ForgeLocalWriteResult{}, err
		}
		paths := []string{}
		for _, file := range files {
			if file.PreviousPath == nil {
				paths = append(paths, file.Path)
			} else {
				paths = append(paths, *file.PreviousPath, file.Path)
			}
		}
		if err := runPaths(git, "add", []string{"add", "--"}, paths); err != nil {
			return ForgeLocalWriteResult{}, err
		}
		return ForgeLocalWriteResult{Undo: undo}, nil
	case WriteUnstage:
		paths, err := containedPaths(write.Paths)
		if err != nil {
			return ForgeLocalWriteResult{}, err
		}
		undo, err := indexTree(git)
		if err != nil {
			return ForgeLocalWriteResult{}, err
		}
		if err := runPaths(git, "reset", []string{"reset", "-q", "--"}, paths); err != nil {
			return ForgeLocalWriteResult{}, err
		}
		return ForgeLocalWriteResult{Undo: undo}, nil
	case WriteRestore:
		files, err := unstaged(write.Files)
		if err != nil {
			return ForgeLocalWriteResult{}, err
		}
		for _, file := range files {
			if !Restorable(file) {
				return ForgeLocalWriteResult{}, fmt.Errorf("forge-panel: %s is a submodule or has no index content, so it cannot be restored", file.Path)
			}
		}
		tracked := []string{}
		untracked := []string{}
		for _, file := range files {
			if file.Untracked {
				untracked = append(untracked, file.Path)
			} else {
				tracked = append(tracked, file.Path)
			}
		}
		if err := runPaths(git, "restore", []string{"restore", "--worktree", "--no-recurse-submodules", "--"}, tracked); err != nil {
			return ForgeLocalWriteResult{}, err
		}
		if err := runPaths(git, "clean", []string{"clean", "-f", "-q", "--"}, untracked); err != nil {
			return ForgeLocalWriteResult{}, err
		}
		return ForgeLocalWriteResult{Undo: nil}, nil
	case WriteReindex:
		if !treeName.MatchString(write.Tree) {
			return ForgeLocalWriteResult{}, fmt.Errorf("forge-panel: the tree to return to is not a full object name")
		}
		paths, err := containedPaths(write.Paths)
		if err != nil {
			return ForgeLocalWriteResult{}, err
		}
		if err := runPaths(git, "reset", []string{"reset", "-q", write.Tree, "--"}, paths); err != nil {
			return ForgeLocalWriteResult{}, err
		}
		return ForgeLocalWriteResult{Undo: nil}, nil
	default:
		return ForgeLocalWriteResult{}, fmt.Errorf("forge-panel: unknown local write %q", write.Kind)
	}
}

// listedUnstaged reads the files as the `unstaged` scope lists them now.
func listedUnstaged(
	ctx cordis.Context, config DiffConfig, sess Session, root string, files []ForgeLocalWriteFile, layers *FileLayers,
	signal context.Context,
) ([]ForgeDiffFile, error) {
	diff, err := LocalDiff(ctx, config, sess, root, nil, ForgeLocalScope{Kind: ScopeUnstaged}, layers, signal, "HEAD")
	if err != nil {
		return nil, err
	}
	current := map[string]ForgeDiffFile{}
	for _, file := range diff.Files {
		current[file.Path] = file
	}
	fileSystem, err := ctx.Require(dshfs.Key)
	if err != nil {
		return nil, err
	}
	matched := make([]ForgeDiffFile, 0, len(files))
	for _, seen := range files {
		file, ok := current[seen.Path]
		if !ok || file.Digest != seen.Digest {
			return nil, &LocalChangesStale{Message: seen.Path + " changed since it was read"}
		}
		matched = append(matched, file)
	}
	for _, file := range matched {
		if file.Status != DiffDeleted {
			continue
		}
		entry, err := fileSystem.Lstat(signal, file.Path, dshfs.ResolveOptions{Cwd: root})
		if err != nil {
			return nil, err
		}
		if entry != nil && entry.Type == "directory" {
			return nil, &LocalPathReplaced{Message: file.Path + " is a directory now; stage or restore the files in it instead"}
		}
	}
	return matched, nil
}

// containedPaths refuses a path outside the checkout.
func containedPaths(paths []string) ([]string, error) {
	for _, path := range paths {
		if !InsideCheckout(path) {
			return nil, fmt.Errorf("forge-panel: %s is not a path inside the checkout", jsQuote(path))
		}
	}
	return paths, nil
}

// indexTree writes the index as a tree; nil while it holds unmerged entries or
// cannot be locked, which the write that follows reports.
func indexTree(git Git) (*string, error) {
	written, err := git("write-tree", []string{"write-tree"}, []int{0, 128}, nil)
	if err != nil {
		return nil, err
	}
	if written.ExitCode != 0 {
		return nil, nil
	}
	value := trimSpace(written.Stdout)
	return &value, nil
}

func trimSpace(text string) string {
	start, end := 0, len(text)
	for start < end && (text[start] == ' ' || text[start] == '\t' || text[start] == '\n' || text[start] == '\r') {
		start++
	}
	for end > start && (text[end-1] == ' ' || text[end-1] == '\t' || text[end-1] == '\n' || text[end-1] == '\r') {
		end--
	}
	return text[start:end]
}

// runPaths runs one subcommand over paths as literal pathspecs, in as many
// commands as the command-line limit needs.
func runPaths(git Git, name string, command []string, paths []string) error {
	batch := []string{}
	characters := 0
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		args := append([]string{"--literal-pathspecs"}, command...)
		args = append(args, batch...)
		batch = []string{}
		characters = 0
		_, err := git(name, args, nil, nil)
		return err
	}
	for _, path := range paths {
		if characters+len(path) > pathCharacters {
			if err := flush(); err != nil {
				return err
			}
		}
		batch = append(batch, path)
		characters += len(path) + 1
	}
	return flush()
}
