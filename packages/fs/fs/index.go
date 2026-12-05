// Port of DSH packages/fs/fs/src/index.ts.
//
// Filesystem Service Definition for one execution world. Backends own stable
// target identity, process paths and file URIs, containment, text and byte
// reads, decoding and binary rejection where text is required, and atomic
// mutations over the same locking and version guards. Read windows and
// observed-state policy stay in consumer and policy plugins; EditText remains
// here so version check, literal match, and rewrite share one critical
// section.

package fs

import (
	"context"
	"iter"

	cordis "github.com/zeokeel/zeokeel-kernel"

	fspatch "github.com/zeokeel/zeokeel/packages/fs/fs-patch"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

// ServiceName is the Cordis service name (`ctx.fs`).
const ServiceName = "fs"

// Key is the typed handle of the `fs` service.
var Key = cordis.NewServiceKey[FileSystem](ServiceName)

// Policy event names (DSH `Events`), verbatim.
const (
	// EventWriteIntent is the single-slot waterfall decision for the next WriteText.
	EventWriteIntent = "fs/write-intent"
	// EventEditIntent is the single-slot waterfall decision for the next EditText.
	EventEditIntent = "fs/edit-intent"
	// EventDeleteIntent is the single-slot waterfall decision for DeleteFile.
	EventDeleteIntent = "fs/delete-intent"
	// EventObserved records an authoritative positive or negative observation (emit).
	EventObserved = "fs/observed"
)

// TextStream yields decoded text chunks; a non-nil error ends the stream.
type TextStream = iter.Seq2[string, error]

// ByteRange is one byte window `[Offset, Offset+Length)`.
type ByteRange struct {
	Offset int64 `json:"offset"`
	Length int64 `json:"length"`
}

// ResolveOptions are FileSystem.Resolve / Lstat options.
type ResolveOptions struct {
	// Cwd overrides the backend's default base for relative paths ("" = default).
	Cwd string
}

// MoveOptions are FileSystem.MoveFile options.
type MoveOptions struct {
	Hunks               []fspatch.PatchHunk
	ExpectedSource      *FsVersion
	ExpectedDestination *FsWriteIntent
}

// FileSystem is the abstract filesystem provider. Targets must preserve
// identity across aliases; reads expose regular UTF-8 text or typed errors,
// listings are stable and content-free, and single-file publication is
// atomic. A context.Context argument is DSH's AbortSignal; `expected` nil is
// the unguarded variant; `sandboxPolicy` nil leaves the backend its own
// default. Embed BaseFileSystem for DSH's non-abstract defaults.
type FileSystem interface {
	// Watch observes one file or a directory's direct entries; it returns the
	// asynchronous close function once observation is active.
	Watch(ctx context.Context, target FsTarget, changed func(err error)) (func() error, error)
	// SandboxMode is the mode this backend enforces on mutations by default,
	// or "" when it never confines.
	SandboxMode() sandbox.SandboxMode
	// Resolve resolves a path into a stable FsTarget.
	Resolve(ctx context.Context, path string, opts ResolveOptions) (FsTarget, error)
	// ProcessPath returns the canonical absolute path a subprocess in this
	// filesystem's execution world can open.
	ProcessPath(target FsTarget) string
	// ProcessPathFromHostPath maps a host absolute path into this execution
	// world; ok false when unavailable.
	ProcessPathFromHostPath(hostPath string) (string, bool)
	// FileURL returns the canonical `file:` URI for a target.
	FileURL(target FsTarget) string
	// Contains tests canonical containment (child is parent or a descendant).
	Contains(parent, child FsTarget) bool
	// Stat returns target metadata, or nil when the target does not exist.
	Stat(ctx context.Context, target FsTarget) (*FsInfo, error)
	// Lstat returns path metadata without following a final symlink, nil when absent.
	Lstat(ctx context.Context, path string, opts ResolveOptions) (*FsPathInfo, error)
	// ReadText reads the whole regular text file.
	ReadText(ctx context.Context, target FsTarget) (string, error)
	// StreamText streams the whole regular text file as decoded chunks.
	StreamText(ctx context.Context, target FsTarget) (TextStream, error)
	// ReadBytes reads the whole regular file; content over maxBytes fails FS_TOO_LARGE.
	ReadBytes(ctx context.Context, target FsTarget, maxBytes int64) ([]byte, error)
	// ReadByteRange reads one byte window of the regular file.
	ReadByteRange(ctx context.Context, target FsTarget, window ByteRange) ([]byte, error)
	// ListDir lists direct children in stable name order.
	ListDir(ctx context.Context, target FsTarget) ([]FsDirEntry, error)
	// WriteText atomically creates or replaces UTF-8 text.
	WriteText(ctx context.Context, target FsTarget, content string, expected *FsWriteIntent, sandboxPolicy *sandbox.SandboxExecutionPolicy) (FsWriteOutcome, error)
	// WriteBytes atomically creates or replaces one file from exact bytes.
	WriteBytes(ctx context.Context, target FsTarget, data []byte, expected *FsWriteIntent, sandboxPolicy *sandbox.SandboxExecutionPolicy) (FsWriteBytesOutcome, error)
	// EditText atomically edits literal text under an optional version guard.
	EditText(ctx context.Context, target FsTarget, edit FsEditRequest, expected *FsVersion, sandboxPolicy *sandbox.SandboxExecutionPolicy) (FsEditOutcome, error)
	// PatchText atomically applies parsed hunks.
	PatchText(ctx context.Context, target FsTarget, hunks []fspatch.PatchHunk, expected *FsVersion, sandboxPolicy *sandbox.SandboxExecutionPolicy) (FsEditOutcome, error)
	// DeleteFile removes a regular file.
	DeleteFile(ctx context.Context, target FsTarget, expected *FsVersion, sandboxPolicy *sandbox.SandboxExecutionPolicy) (FsDeleteOutcome, error)
	// MoveFile publishes the (optionally patched) source at the destination,
	// then removes the source.
	MoveFile(ctx context.Context, source, destination FsTarget, options MoveOptions, sandboxPolicy *sandbox.SandboxExecutionPolicy) (FsMoveOutcome, error)
}

// BaseFileSystem supplies DSH FileSystem's non-abstract method bodies; embed
// it in a backend and override as needed.
type BaseFileSystem struct{}

// Watch rejects: the provider does not support watching.
func (BaseFileSystem) Watch(ctx context.Context, _ FsTarget, _ func(error)) (func() error, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	return nil, NewFsError("Filesystem watching is not supported by this provider.", "FS_IO_ERROR", nil)
}

// SandboxMode reports no confinement.
func (BaseFileSystem) SandboxMode() sandbox.SandboxMode { return "" }

// ProcessPathFromHostPath exposes no mapping.
func (BaseFileSystem) ProcessPathFromHostPath(string) (string, bool) { return "", false }

// WriteBytes rejects: the provider cannot store bytes.
func (BaseFileSystem) WriteBytes(context.Context, FsTarget, []byte, *FsWriteIntent, *sandbox.SandboxExecutionPolicy) (FsWriteBytesOutcome, error) {
	return FsWriteBytesOutcome{}, NewFsError("This filesystem provider cannot write bytes.", "FS_IO_ERROR", nil)
}
