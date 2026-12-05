// Port of DSH packages/fs/fs/src/types.ts.
//
// Vocabulary for the filesystem Service Definition (`ctx.fs`): the opaque
// target/version identities, the metadata `stat` returns, the write-intent
// and outcome shapes, the literal-edit request/outcome, and the typed error
// taxonomy.

package fs

import (
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// FsTargetKey is the opaque key for stale guards and target lookup. The local
// backend uses a realpath-like string; consumers MUST NOT parse it.
type FsTargetKey string

// FsVersion is the opaque file-version token a write/edit guards against.
type FsVersion string

// FsObservationKind is `present` or `absent`.
type FsObservationKind = string

// FsObservation is one authoritative observation of a target. A present
// observation carries the version used by guarded replacement.
type FsObservation struct {
	Kind    FsObservationKind `json:"kind"`
	Version FsVersion         `json:"version,omitempty"`
}

// FsTarget is a path resolved by a backend into a stable identity.
type FsTarget struct {
	// TargetKey is the opaque key for stale guards and target lookup.
	TargetKey FsTargetKey `json:"targetKey"`
	// DisplayPath is the path for model/UI-facing output.
	DisplayPath string `json:"displayPath"`
}

// FsInfo is metadata about a target — what FileSystem.Stat returns.
type FsInfo struct {
	Version FsVersion `json:"version"`
	// Type is `file`, `directory`, or `other`.
	Type string `json:"type"`
	// Size is the byte size of a regular file, when reported.
	Size *int64 `json:"size,omitempty"`
}

// FsPathInfo is metadata about a path without following the final
// component; Type may also be `symlink`.
type FsPathInfo struct {
	Version FsVersion `json:"version"`
	Type    string    `json:"type"`
	Size    *int64    `json:"size,omitempty"`
}

// FsDirEntry is one direct child returned by FileSystem.ListDir.
type FsDirEntry struct {
	Name    string     `json:"name"`
	Type    string     `json:"type"`
	Target  FsTarget   `json:"target"`
	Version *FsVersion `json:"version,omitempty"`
	Size    *int64     `json:"size,omitempty"`
}

// FsWriteIntent is a guarded write intent: `createIfAbsent` rejects an
// existing target with FS_NOT_OBSERVED; `replaceIfVersion` rejects absence
// or mismatch with FS_STALE_VERSION. A nil intent means unconditional.
type FsWriteIntent struct {
	Kind    string    `json:"kind"`
	Version FsVersion `json:"version,omitempty"`
}

// FsWriteOutcome is the outcome of a full-file write.
type FsWriteOutcome struct {
	// Operation is `create` or `update`.
	Operation string    `json:"operation"`
	Version   FsVersion `json:"version"`
	// Before is the LF-normalized prior content, nil for a create or a
	// declined contextual basis.
	Before *string `json:"before"`
	After  string  `json:"after"`
}

// FsWriteBytesOutcome is the outcome of a full-file byte write.
type FsWriteBytesOutcome struct {
	Operation string    `json:"operation"`
	Version   FsVersion `json:"version"`
}

// FsEditRequest is a literal-replacement edit request.
type FsEditRequest struct {
	OldString  string `json:"oldString"`
	NewString  string `json:"newString"`
	ReplaceAll bool   `json:"replaceAll"`
}

// FsEditOutcome is the outcome of a literal edit.
type FsEditOutcome struct {
	Version FsVersion `json:"version"`
	Before  string    `json:"before"`
	After   string    `json:"after"`
}

// FsDeleteOutcome is the outcome of a guarded delete.
type FsDeleteOutcome struct {
	Before *string `json:"before"`
}

// FsMoveSourceFailure is a serializable failure after a move has published
// its destination but retained its source.
type FsMoveSourceFailure struct {
	Code    FsErrorCode `json:"code"`
	Message string      `json:"message"`
}

// FsMoveOutcome is the published destination and removal status.
type FsMoveOutcome struct {
	SourceBefore  *string              `json:"sourceBefore"`
	Destination   FsWriteOutcome       `json:"destination"`
	SourceDeleted bool                 `json:"sourceDeleted"`
	SourceFailure *FsMoveSourceFailure `json:"sourceFailure,omitempty"`
}

// FsErrorCode is one machine-routable filesystem failure code.
type FsErrorCode = string

// FS_ERROR_CODES are the stable filesystem failure codes.
var FS_ERROR_CODES = []FsErrorCode{
	"FS_NOT_FOUND",
	"FS_NOT_DIRECTORY",
	"FS_NOT_TEXT",
	"FS_NOT_REGULAR_FILE",
	"FS_TOO_LARGE",
	"FS_PERMISSION_DENIED",
	"FS_SANDBOX_DENIED",
	"FS_IO_ERROR",
	"FS_STALE_VERSION",
	"FS_NOT_OBSERVED",
	"FS_AMBIGUOUS_EDIT",
	"FS_EDIT_NOT_FOUND",
	"FS_ABORTED",
	"FS_PATCH_MISMATCH",
	"FS_SAME_TARGET",
	"FS_ALREADY_EXISTS",
}

// FsError is the typed filesystem error (name `FsError`).
type FsError struct {
	*dsherror.HarnessError
}

// Unwrap exposes the HarnessError so errors.As finds both layers.
func (e *FsError) Unwrap() error { return e.HarnessError }

// NewFsError builds an FsError; cause may be nil.
func NewFsError(message string, code FsErrorCode, cause error) *FsError {
	return &FsError{dsherror.Named("FsError", message, code, cause)}
}
