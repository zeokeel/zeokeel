// Port of DSH packages/fs/fs-local/src/index.ts.
//
// Host-filesystem implementation of `ctx.fs`. Realpath-derived target
// identity makes aliases share stale guards, and writes through a symlink
// update its target without replacing the link.

package fslocal

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/fswatch"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fspatch "github.com/zeokeel/zeokeel/packages/fs/fs-patch"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Config is the local filesystem backend configuration.
type Config struct {
	// Cwd is the base directory for relative paths. Defaults to the process cwd.
	Cwd string `json:"cwd"`
	// DiffBasisMaxBytes is the exclusive UTF-8 byte limit on each
	// overwrite-diff side, capped by the runtime's safe allocation/decode
	// maximum. Defaults to 10 MiB.
	DiffBasisMaxBytes float64 `json:"diffBasisMaxBytes"`
}

// DefaultDiffBasisMaxBytes is the default diffBasisMaxBytes (10 MiB).
const DefaultDiffBasisMaxBytes = 10 * 1024 * 1024

// MaxDiffBasisBytes is `Math.min(buffer.constants.MAX_LENGTH,
// buffer.constants.MAX_STRING_LENGTH)` on 64-bit Node (V8's maximum string
// length).
const MaxDiffBasisBytes = 1<<29 - 24

func processCwd() string {
	cwd, _ := os.Getwd()
	return cwd
}

// ConfigSchema is the DSH `LocalFileSystem.Config` schema.
var ConfigSchema = schemastery.Object(
	schemastery.Field("cwd", schemastery.String().Default(processCwd())),
	schemastery.Field("diffBasisMaxBytes", schemastery.Number().Default(DefaultDiffBasisMaxBytes)),
)

// watchFunc is the chokidar boundary (a test seam).
var watchFunc = func(root string, options fswatch.Options, onEvent func(fswatch.Event, string), onError func(error)) (func() error, error) {
	watcher, err := fswatch.Watch(root, options, onEvent, onError)
	if err != nil {
		return nil, err
	}
	return watcher.Close, nil
}

// LocalFileSystem is the host-filesystem backend. Reads resolve relative
// paths from Config.Cwd (a resolution default, NOT a containment boundary);
// enforce containment with a stricter backend or a `tools/execute`
// permission plugin. Embed it to extend the backend (dsh-fs-sandbox).
type LocalFileSystem struct {
	dshfs.BaseFileSystem

	// Config is the validated config (schema defaults applied).
	Config Config
	// Internals is the test hook forwarded to fsio for atomic-publication boundaries.
	Internals FsIoInternals

	ctx cordis.Context
	// Per-targetKey FIFO tails: serializes mutating ops so the
	// read→guard→write window can't interleave.
	mu    sync.Mutex
	locks map[string]chan struct{}
}

var _ dshfs.FileSystem = (*LocalFileSystem)(nil)

// NewLocalFileSystem validates config and builds the backend.
func NewLocalFileSystem(ctx cordis.Context, config Config) (*LocalFileSystem, error) {
	limit := config.DiffBasisMaxBytes
	if limit != math.Trunc(limit) || limit <= 0 || limit > 1<<53-1 || limit > MaxDiffBasisBytes {
		return nil, fmt.Errorf("fs-local: diffBasisMaxBytes must be a positive safe integer no greater than %d", MaxDiffBasisBytes)
	}
	if config.Cwd == "" {
		config.Cwd = processCwd()
	}
	return &LocalFileSystem{Config: config, ctx: ctx, locks: map[string]chan struct{}{}}, nil
}

func (l *LocalFileSystem) diffBasisMaxBytes() int64 { return int64(l.Config.DiffBasisMaxBytes) }

// Watch observes one file or a directory's direct entries.
func (l *LocalFileSystem) Watch(ctx context.Context, target dshfs.FsTarget, changed func(err error)) (func() error, error) {
	if aborted(ctx) {
		return nil, context.Cause(ctx)
	}
	path := filepath.Clean(resolvePath(processCwd(), l.ProcessPath(target)))
	info, err := l.Stat(ctx, target)
	if err != nil {
		return nil, err
	}
	directory := info != nil && info.Type == "directory"
	if aborted(ctx) {
		return nil, context.Cause(ctx)
	}
	root := path
	if !directory {
		root = filepath.Dir(path)
	}
	options := fswatch.Options{
		Depth:          0,
		FollowSymlinks: true,
		Ignored: func(entry string) bool {
			entry = filepath.Clean(entry)
			return !directory && entry != root && entry != path
		},
	}
	closeWatcher, err := watchFunc(root, options, func(_ fswatch.Event, entry string) {
		if directory || filepath.Clean(entry) == path {
			changed(nil)
		}
	}, func(watchErr error) {
		if watchErr == nil {
			watchErr = errors.New("watch failed")
		}
		changed(watchErr)
	})
	if err != nil {
		changed(err)
		return nil, err
	}
	if aborted(ctx) {
		_ = closeWatcher()
		return nil, context.Cause(ctx)
	}
	return closeWatcher, nil
}

// withLock runs one mutation under the same lock ordering as multi-target
// operations.
func (l *LocalFileSystem) withLock(targetKey dshfs.FsTargetKey, op func() error) error {
	return l.withLocks([]dshfs.FsTargetKey{targetKey}, op)
}

// withLocks acquires distinct keys in lexical order and releases inner
// locks before outer locks.
func (l *LocalFileSystem) withLocks(keys []dshfs.FsTargetKey, op func() error) error {
	ordered := make([]string, 0, len(keys))
	for _, key := range keys {
		if !slices.Contains(ordered, string(key)) {
			ordered = append(ordered, string(key))
		}
	}
	slices.Sort(ordered)
	type held struct {
		key  string
		mine chan struct{}
	}
	acquired := make([]held, 0, len(ordered))
	defer func() {
		for i := len(acquired) - 1; i >= 0; i-- {
			close(acquired[i].mine)
			l.mu.Lock()
			if l.locks[acquired[i].key] == acquired[i].mine {
				delete(l.locks, acquired[i].key)
			}
			l.mu.Unlock()
		}
	}()
	for _, key := range ordered {
		mine := make(chan struct{})
		l.mu.Lock()
		prior := l.locks[key]
		l.locks[key] = mine
		l.mu.Unlock()
		if prior != nil {
			<-prior
		}
		acquired = append(acquired, held{key, mine})
	}
	return op()
}

// lockCount reports held or queued target locks (tests).
func (l *LocalFileSystem) lockCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.locks)
}

// Resolve resolves a path into a stable FsTarget.
func (l *LocalFileSystem) Resolve(ctx context.Context, path string, opts dshfs.ResolveOptions) (dshfs.FsTarget, error) {
	if aborted(ctx) {
		return dshfs.FsTarget{}, dshfs.NewFsError("resolve aborted", "FS_ABORTED", nil)
	}
	cwd := opts.Cwd
	if cwd == "" {
		cwd = l.Config.Cwd
	}
	local, err := ResolveLocalTarget(cwd, ExpandHomePrefix(path))
	if err != nil {
		return dshfs.FsTarget{}, err
	}
	if aborted(ctx) {
		return dshfs.FsTarget{}, dshfs.NewFsError("resolve aborted", "FS_ABORTED", nil)
	}
	return local, nil
}

// ProcessPath is the target key: the canonical absolute host path.
func (l *LocalFileSystem) ProcessPath(target dshfs.FsTarget) string {
	return string(target.TargetKey)
}

// ProcessPathFromHostPath maps only absolute host paths.
func (l *LocalFileSystem) ProcessPathFromHostPath(hostPath string) (string, bool) {
	if !filepath.IsAbs(hostPath) {
		return "", false
	}
	return filepath.Clean(hostPath), true
}

// FileURL is `pathToFileURL(processPath).href`.
func (l *LocalFileSystem) FileURL(target dshfs.FsTarget) string {
	return PathToFileURL(l.ProcessPath(target))
}

// Contains tests canonical containment.
func (l *LocalFileSystem) Contains(parent, child dshfs.FsTarget) bool {
	path, err := filepath.Rel(l.ProcessPath(parent), l.ProcessPath(child))
	if err != nil {
		return false
	}
	if path == "." {
		return true
	}
	sep := string(filepath.Separator)
	return path != ".." && !strings.HasPrefix(path, ".."+sep) && !filepath.IsAbs(path)
}

// Stat returns target metadata, or nil when the target does not exist.
func (l *LocalFileSystem) Stat(ctx context.Context, target dshfs.FsTarget) (*dshfs.FsInfo, error) {
	if aborted(ctx) {
		return nil, dshfs.NewFsError("stat aborted", "FS_ABORTED", nil)
	}
	info, err := Probe(string(target.TargetKey))
	if aborted(ctx) {
		return nil, dshfs.NewFsError("stat aborted", "FS_ABORTED", nil)
	}
	if err != nil || info == nil {
		return nil, err
	}
	size := info.Size
	return &dshfs.FsInfo{Version: info.Version, Type: info.Type, Size: &size}, nil
}

// Lstat returns path metadata without following a final symlink.
func (l *LocalFileSystem) Lstat(ctx context.Context, path string, opts dshfs.ResolveOptions) (*dshfs.FsPathInfo, error) {
	if aborted(ctx) {
		return nil, dshfs.NewFsError("lstat aborted", "FS_ABORTED", nil)
	}
	if strings.TrimSpace(path) == "" {
		return nil, dshfs.NewFsError("file_path must be a non-empty string", "FS_NOT_FOUND", nil)
	}
	cwd := opts.Cwd
	if cwd == "" {
		cwd = l.Config.Cwd
	}
	info, err := ProbeNoFollow(LocalDisplayPath(cwd, ExpandHomePrefix(path)))
	if aborted(ctx) {
		return nil, dshfs.NewFsError("lstat aborted", "FS_ABORTED", nil)
	}
	if err != nil || info == nil {
		return nil, err
	}
	size := info.Size
	return &dshfs.FsPathInfo{Version: info.Version, Type: info.Type, Size: &size}, nil
}

// ReadText reads the whole regular text file.
func (l *LocalFileSystem) ReadText(ctx context.Context, target dshfs.FsTarget) (string, error) {
	return ReadWholeText(ctx, target)
}

// StreamText streams the whole regular text file as decoded chunks.
func (l *LocalFileSystem) StreamText(ctx context.Context, target dshfs.FsTarget) (dshfs.TextStream, error) {
	return StreamWholeText(ctx, target), nil
}

// ReadBytes reads the whole regular file, failing FS_TOO_LARGE above maxBytes.
func (l *LocalFileSystem) ReadBytes(ctx context.Context, target dshfs.FsTarget, maxBytes int64) ([]byte, error) {
	return ReadWholeBytes(ctx, target, maxBytes, &l.Internals)
}

// ReadByteRange reads one byte window of the regular file.
func (l *LocalFileSystem) ReadByteRange(ctx context.Context, target dshfs.FsTarget, window dshfs.ByteRange) ([]byte, error) {
	return ReadByteWindow(ctx, target, window)
}

// ListDir lists direct children in stable name order.
func (l *LocalFileSystem) ListDir(ctx context.Context, target dshfs.FsTarget) ([]dshfs.FsDirEntry, error) {
	entries, err := ListDirectory(ctx, target)
	if err != nil {
		return nil, err
	}
	out := make([]dshfs.FsDirEntry, len(entries))
	for i, entry := range entries {
		out[i] = dshfs.FsDirEntry{Name: entry.Name, Type: entry.Type, Target: entry.Target, Version: entry.Version, Size: entry.Size}
	}
	return out, nil
}

// WriteText atomically creates or replaces UTF-8 text. The bare backend
// ignores sandboxPolicy.
func (l *LocalFileSystem) WriteText(ctx context.Context, target dshfs.FsTarget, content string, expected *dshfs.FsWriteIntent, _ *sandbox.SandboxExecutionPolicy) (dshfs.FsWriteOutcome, error) {
	var outcome dshfs.FsWriteOutcome
	err := l.withLock(target.TargetKey, func() error {
		existing, err := l.writeTarget(target, expected)
		if err != nil {
			return err
		}
		// Capture an optional contextual-diff basis before the write. Either
		// side at/above the configured limit yields `before: null`.
		var before *string
		if existing != nil && int64(len(content)) < l.diffBasisMaxBytes() {
			if before, err = ReadTextForDiff(ctx, string(target.TargetKey), l.diffBasisMaxBytes()); err != nil {
				return err
			}
		}
		if err := WriteFileAtomic(ctx, string(target.TargetKey), []byte(content), modeOf(existing), &l.Internals,
			WriteOptions{DisplayPath: target.DisplayPath, CreateIfAbsent: expected != nil && expected.Kind == "createIfAbsent"}); err != nil {
			return err
		}
		after, err := Probe(string(target.TargetKey))
		if err != nil {
			return err
		}
		outcome = dshfs.FsWriteOutcome{
			Operation: operationOf(existing),
			Version:   l.versionAfterWrite(after, target),
			Before:    before,
			// LF-normalized to share the diff basis with `before`.
			After: NormalizeLineEndings(content),
		}
		return nil
	})
	return outcome, err
}

// WriteBytes atomically creates or replaces one file from exact bytes.
func (l *LocalFileSystem) WriteBytes(ctx context.Context, target dshfs.FsTarget, data []byte, expected *dshfs.FsWriteIntent, _ *sandbox.SandboxExecutionPolicy) (dshfs.FsWriteBytesOutcome, error) {
	var outcome dshfs.FsWriteBytesOutcome
	err := l.withLock(target.TargetKey, func() error {
		existing, err := l.writeTarget(target, expected)
		if err != nil {
			return err
		}
		if err := WriteFileAtomic(ctx, string(target.TargetKey), data, modeOf(existing), &l.Internals,
			WriteOptions{DisplayPath: target.DisplayPath, CreateIfAbsent: expected != nil && expected.Kind == "createIfAbsent"}); err != nil {
			return err
		}
		after, err := Probe(string(target.TargetKey))
		if err != nil {
			return err
		}
		outcome = dshfs.FsWriteBytesOutcome{Operation: operationOf(existing), Version: l.versionAfterWrite(after, target)}
		return nil
	})
	return outcome, err
}

// EditText atomically edits literal text under an optional version guard.
func (l *LocalFileSystem) EditText(ctx context.Context, target dshfs.FsTarget, edit dshfs.FsEditRequest, expected *dshfs.FsVersion, _ *sandbox.SandboxExecutionPolicy) (dshfs.FsEditOutcome, error) {
	var outcome dshfs.FsEditOutcome
	err := l.withLock(target.TargetKey, func() error {
		existing, err := Probe(string(target.TargetKey))
		if err != nil {
			return err
		}
		// Stale guard before literal matching; missing targets use the same
		// stale code on guarded and unconditional edit paths.
		if existing == nil {
			return dshfs.NewFsError(fmt.Sprintf("cannot edit %q: file changed since it was read", target.DisplayPath), "FS_STALE_VERSION", nil)
		}
		if existing.Type != "file" {
			return dshfs.NewFsError(fmt.Sprintf("cannot edit %q: not a regular file", target.DisplayPath), "FS_NOT_REGULAR_FILE", nil)
		}
		if expected != nil && existing.Version != *expected {
			return dshfs.NewFsError(fmt.Sprintf("cannot edit %q: file changed since it was read", target.DisplayPath), "FS_STALE_VERSION", nil)
		}
		original, err := ReadForEdit(ctx, string(target.TargetKey), target.DisplayPath)
		if err != nil {
			return err
		}
		edited, err := ApplyLiteralEdit(original.Content, edit.OldString, edit.NewString, edit.ReplaceAll, target.DisplayPath)
		if err != nil {
			return err
		}
		content := RestoreLineEndings(edited.Content, original.LineEndings)
		if err := WriteFileAtomic(ctx, string(target.TargetKey), []byte(content), &existing.Mode, &l.Internals, WriteOptions{DisplayPath: target.DisplayPath}); err != nil {
			return err
		}
		after, err := Probe(string(target.TargetKey))
		if err != nil {
			return err
		}
		outcome = dshfs.FsEditOutcome{Version: l.versionAfterWrite(after, target), Before: original.Content, After: edited.Content}
		return nil
	})
	return outcome, err
}

// PatchText atomically applies parsed hunks.
func (l *LocalFileSystem) PatchText(ctx context.Context, target dshfs.FsTarget, hunks []fspatch.PatchHunk, expected *dshfs.FsVersion, _ *sandbox.SandboxExecutionPolicy) (dshfs.FsEditOutcome, error) {
	var outcome dshfs.FsEditOutcome
	err := l.withLock(target.TargetKey, func() error {
		existing, err := l.requireFile(target, expected, "patch")
		if err != nil {
			return err
		}
		original, err := ReadForEdit(ctx, string(target.TargetKey), target.DisplayPath)
		if err != nil {
			return err
		}
		after, err := l.patchContent(target, original.Content, hunks)
		if err != nil {
			return err
		}
		if err := WriteFileAtomic(ctx, string(target.TargetKey), []byte(RestoreLineEndings(after, original.LineEndings)), &existing.Mode, &l.Internals,
			WriteOptions{DisplayPath: target.DisplayPath}); err != nil {
			return err
		}
		probed, err := Probe(string(target.TargetKey))
		if err != nil {
			return err
		}
		outcome = dshfs.FsEditOutcome{Version: l.versionAfterWrite(probed, target), Before: original.Content, After: after}
		return nil
	})
	return outcome, err
}

// DeleteFile removes a regular file.
func (l *LocalFileSystem) DeleteFile(ctx context.Context, target dshfs.FsTarget, expected *dshfs.FsVersion, _ *sandbox.SandboxExecutionPolicy) (dshfs.FsDeleteOutcome, error) {
	var outcome dshfs.FsDeleteOutcome
	err := l.withLock(target.TargetKey, func() error {
		if _, err := l.requireFile(target, expected, "delete"); err != nil {
			return err
		}
		before, err := ReadTextForDiff(ctx, string(target.TargetKey), l.diffBasisMaxBytes())
		if err != nil {
			return err
		}
		if l.Internals.InspectBeforeMutation != nil {
			if err := l.Internals.InspectBeforeMutation(target); err != nil {
				return err
			}
		}
		if aborted(ctx) {
			return dshfs.NewFsError("delete aborted", "FS_ABORTED", nil)
		}
		if err := RemoveFile(string(target.TargetKey), target.DisplayPath, &l.Internals); err != nil {
			return err
		}
		outcome = dshfs.FsDeleteOutcome{Before: before}
		return nil
	})
	return outcome, err
}

// MoveFile publishes the (optionally patched) source at the destination,
// then removes the source.
func (l *LocalFileSystem) MoveFile(ctx context.Context, source, destination dshfs.FsTarget, options dshfs.MoveOptions, _ *sandbox.SandboxExecutionPolicy) (dshfs.FsMoveOutcome, error) {
	if source.TargetKey == destination.TargetKey {
		return dshfs.FsMoveOutcome{}, dshfs.NewFsError(fmt.Sprintf("cannot move %q to itself", source.DisplayPath), "FS_SAME_TARGET", nil)
	}
	var outcome dshfs.FsMoveOutcome
	err := l.withLocks([]dshfs.FsTargetKey{source.TargetKey, destination.TargetKey}, func() error {
		sourceInfo, err := l.requireFile(source, options.ExpectedSource, "move")
		if err != nil {
			return err
		}
		existing, err := l.writeTarget(destination, options.ExpectedDestination)
		if err != nil {
			return err
		}
		original, err := ReadForEdit(ctx, string(source.TargetKey), source.DisplayPath)
		if err != nil {
			return err
		}
		after := original.Content
		if options.Hunks != nil {
			if after, err = l.patchContent(source, original.Content, options.Hunks); err != nil {
				return err
			}
		}
		content := RestoreLineEndings(after, original.LineEndings)
		var before *string
		if existing != nil && int64(len(content)) < l.diffBasisMaxBytes() {
			if before, err = ReadTextForDiff(ctx, string(destination.TargetKey), l.diffBasisMaxBytes()); err != nil {
				return err
			}
		}
		if l.Internals.InspectBeforeMutation != nil {
			if err := l.Internals.InspectBeforeMutation(source); err != nil {
				return err
			}
		}
		if aborted(ctx) {
			return dshfs.NewFsError("move aborted", "FS_ABORTED", nil)
		}
		// After this checkpoint, complete both effects and report them even
		// if cancellation arrives.
		existingDestination := existing != nil
		if err := WriteFileAtomic(context.Background(), string(destination.TargetKey), []byte(content), &sourceInfo.Mode, &l.Internals, WriteOptions{
			DisplayPath:         destination.DisplayPath,
			CreateIfAbsent:      options.ExpectedDestination != nil && options.ExpectedDestination.Kind == "createIfAbsent",
			ExistingDestination: &existingDestination,
		}); err != nil {
			return err
		}
		probed, err := Probe(string(destination.TargetKey))
		if err != nil {
			return err
		}
		written := dshfs.FsWriteOutcome{
			Operation: operationOf(existing), Version: l.versionAfterWrite(probed, destination), Before: before, After: after,
		}
		var sourceBefore *string
		if int64(len(original.Content)) < l.diffBasisMaxBytes() {
			sourceBefore = &original.Content
		}
		if err := RemoveFile(string(source.TargetKey), source.DisplayPath, &l.Internals); err != nil {
			// RemoveFile maps I/O failures; unexpected defects must still reject.
			typed, ok := isFsError(err)
			if !ok {
				return err
			}
			outcome = dshfs.FsMoveOutcome{SourceBefore: sourceBefore, Destination: written, SourceDeleted: false,
				SourceFailure: &dshfs.FsMoveSourceFailure{Code: typed.Code, Message: typed.Message}}
			return nil
		}
		outcome = dshfs.FsMoveOutcome{SourceBefore: sourceBefore, Destination: written, SourceDeleted: true}
		return nil
	})
	return outcome, err
}

func (l *LocalFileSystem) writeTarget(target dshfs.FsTarget, expected *dshfs.FsWriteIntent) (*PathInfo, error) {
	existing, err := Probe(string(target.TargetKey))
	if err != nil {
		return nil, err
	}
	if existing != nil && existing.Type != "file" {
		return nil, dshfs.NewFsError(fmt.Sprintf("cannot write %q: not a regular file", target.DisplayPath), "FS_NOT_REGULAR_FILE", nil)
	}
	if expected != nil && expected.Kind == "replaceIfVersion" {
		// Stale guard: the file must still exist at the version the owner observed.
		if existing == nil {
			return nil, dshfs.NewFsError(fmt.Sprintf("cannot write %q: file no longer exists", target.DisplayPath), "FS_STALE_VERSION", nil)
		}
		if existing.Version != expected.Version {
			return nil, dshfs.NewFsError(fmt.Sprintf("cannot write %q: file changed since it was read", target.DisplayPath), "FS_STALE_VERSION", nil)
		}
	} else if expected != nil && expected.Kind == "createIfAbsent" && existing != nil {
		// createIfAbsent onto an existing file: a blind overwrite — require a read first.
		return nil, dshfs.NewFsError(fmt.Sprintf("cannot overwrite existing %q without reading it first", target.DisplayPath), "FS_NOT_OBSERVED", nil)
	}
	return existing, nil
}

func (l *LocalFileSystem) requireFile(target dshfs.FsTarget, expected *dshfs.FsVersion, verb string) (*PathInfo, error) {
	existing, err := Probe(string(target.TargetKey))
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, dshfs.NewFsError(fmt.Sprintf("cannot %s %q: file changed since it was read", verb, target.DisplayPath), "FS_STALE_VERSION", nil)
	}
	if existing.Type != "file" {
		return nil, dshfs.NewFsError(fmt.Sprintf("cannot %s %q: not a regular file", verb, target.DisplayPath), "FS_NOT_REGULAR_FILE", nil)
	}
	if expected != nil && existing.Version != *expected {
		return nil, dshfs.NewFsError(fmt.Sprintf("cannot %s %q: file changed since it was read", verb, target.DisplayPath), "FS_STALE_VERSION", nil)
	}
	return existing, nil
}

func (l *LocalFileSystem) patchContent(target dshfs.FsTarget, before string, hunks []fspatch.PatchHunk) (string, error) {
	pointers := make([]*fspatch.PatchHunk, len(hunks))
	for i := range hunks {
		pointers[i] = &hunks[i]
	}
	result := fspatch.ApplyHunks(before, pointers)
	if !result.OK {
		return "", dshfs.NewFsError(fmt.Sprintf("cannot patch %q: hunk at patch line %d (%s) does not match", target.DisplayPath, result.Failure.HunkLineNumber, result.Failure.Stage), "FS_PATCH_MISMATCH", nil)
	}
	return result.After, nil
}

// versionAfterWrite falls back to a sentinel when the post-write probe finds
// the file absent (a concurrent unlink between rename and stat).
func (l *LocalFileSystem) versionAfterWrite(after *PathInfo, target dshfs.FsTarget) dshfs.FsVersion {
	if after != nil {
		return after.Version
	}
	return dshfs.FsVersion("missing:" + string(target.TargetKey))
}

func modeOf(existing *PathInfo) *uint32 {
	if existing == nil {
		return nil
	}
	mode := existing.Mode
	return &mode
}

func operationOf(existing *PathInfo) string {
	if existing != nil {
		return "update"
	}
	return "create"
}

// Plugin is the Loader row `@deepseek-ai/dsh-fs-local`: it provides `ctx.fs`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return "LocalFileSystem" }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate validates the config and provides `ctx.fs`.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	local, err := NewLocalFileSystem(ctx, config)
	if err != nil {
		return err
	}
	_, err = ctx.Provide(dshfs.Key, dshfs.FileSystem(local))
	return err
}
