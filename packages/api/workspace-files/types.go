// Port of DSH packages/api/workspace-files/src/types.ts.
//
// Wire types of the `workspaceFiles` Remote namespace. Two path vocabularies
// leave here, and each method uses exactly one:
//
//   - `read`, `readBytes`, `stat`, and `changes` name a file by its absolute
//     path in the filesystem's execution world, because their consumer is the
//     Client resource system.
//   - `list` speaks workspace paths — the same syntax its `path` argument
//     accepts — because its consumer is a tree rooted at the workspace root.
//   - `search` reports `/`-joined workspace-relative paths, and its query and
//     exclusions use the same relative syntax.

package workspacefiles

import "github.com/zeokeel/zeokeel/packages/api/gateway"

// WorkspaceFileStat is the identity and freshness of one workspace file,
// without its content.
type WorkspaceFileStat struct {
	// AbsolutePath is the file's absolute path in the filesystem's execution
	// world, symlinks resolved.
	AbsolutePath string `json:"absolutePath"`
	// Version is the opaque freshness token at the time of the stat.
	Version string `json:"version"`
	// Bytes is the complete file's byte size, when the backend reports it.
	Bytes *int64 `json:"bytes,omitempty"`
}

// WorkspaceFileRange is the line window one `read` returns. Lines are 1-based
// and end at `\n`; a final `\n` terminates the last line rather than starting
// an empty one. Wire numbers are JSON numbers; non-integers are refused.
type WorkspaceFileRange struct {
	// Offset is the first line of the page. Defaults to 1.
	Offset *float64 `json:"offset,omitempty"`
	// Limit is the largest number of lines on the page. Defaults to, and may
	// not exceed, the configured `maxLines`.
	Limit *float64 `json:"limit,omitempty"`
}

// WorkspaceFileText is one page of a workspace text file.
type WorkspaceFileText struct {
	WorkspaceFileStat
	// Offset is the first line of the page, as requested.
	Offset int64 `json:"offset"`
	// Text is the page's lines joined by `\n`, without a terminator after the
	// last one.
	Text string `json:"text"`
	// Lines is how many lines the page holds; 0 when Offset lies past the
	// file's last line.
	Lines int `json:"lines"`
	// EOF is whether the page includes the file's last line.
	EOF bool `json:"eof"`
}

// WorkspaceByteRange is the byte window one `readBytes` returns. Offsets are
// 0-based.
type WorkspaceByteRange struct {
	// Offset is the first byte of the window. Defaults to 0.
	Offset *float64 `json:"offset,omitempty"`
	// Length is the largest number of bytes in the window. Defaults to, and
	// may not exceed, the configured `maxBytes`.
	Length *float64 `json:"length,omitempty"`
}

// WorkspaceByteReadOptions is the target resolution and optional byte range
// for one binary file read.
type WorkspaceByteReadOptions struct {
	// Range is the byte window; nil reads the complete file under the
	// configured `maxFileBytes` cap.
	Range *WorkspaceByteRange `json:"range,omitempty"`
	// BaseFile is a base file, absolute or workspace-relative; the relative
	// target resolves from its directory.
	BaseFile *string `json:"baseFile,omitempty"`
}

// WorkspaceFileBytes is one byte window of a workspace file: raw bytes, no
// text decoding and no binary rejection. Bytes is the complete file's size.
type WorkspaceFileBytes struct {
	WorkspaceFileStat
	// Offset is the first byte of the window, as requested.
	Offset int64 `json:"offset"`
	// Data is the native file bytes; empty at or past EOF.
	Data gateway.Bytes `json:"data"`
	// EOF is whether the window includes the file's last byte.
	EOF bool `json:"eof"`
}

// WorkspaceDirectoryEntry is one direct child of a listed workspace directory.
type WorkspaceDirectoryEntry struct {
	// Name is the basename inside the listed directory.
	Name string `json:"name"`
	// Type is what the child resolves to: "file" | "directory" | "other".
	Type string `json:"type"`
	// Size is present only for a regular file whose backend reports it.
	Size *int64 `json:"size,omitempty"`
}

// WorkspaceDirectoryListing is the direct children of one workspace directory.
type WorkspaceDirectoryListing struct {
	// Path is the listed directory as a workspace path, relative to the
	// workspace root and empty for the root itself.
	Path string `json:"path"`
	// Entries are the direct children in the backend's stable name order, cut
	// to the configured entry cap.
	Entries []WorkspaceDirectoryEntry `json:"entries"`
	// Truncated is whether the entry cap dropped children from Entries.
	Truncated bool `json:"truncated"`
}

// WorkspaceFileSearchRequest is one workspace-wide search by entry name or
// workspace-relative path.
type WorkspaceFileSearchRequest struct {
	// Query is the case-insensitive substring to find (trimmed; empty is
	// refused). Without `/` it matches entry names; with `/` it matches
	// `/`-joined workspace-relative paths.
	Query string `json:"query"`
	// ExcludedPaths are literal exclusions passed as escaped rg globs.
	ExcludedPaths []string `json:"excludedPaths"`
	// IncludeHidden is whether rg includes hidden files and directories.
	IncludeHidden bool `json:"includeHidden"`
	// RespectGitignore is whether native rg ignore rules apply.
	RespectGitignore bool `json:"respectGitignore"`
}

// WorkspaceFileSearchMatch is one entry a workspace search found.
type WorkspaceFileSearchMatch struct {
	// Path is `/`-joined, relative to the workspace root, never empty.
	Path string `json:"path"`
	// Type is what the entry resolves to.
	Type string `json:"type"`
}

// WorkspaceFileSearchResult is the outcome of one workspace search.
type WorkspaceFileSearchResult struct {
	Matches []WorkspaceFileSearchMatch `json:"matches"`
	// Truncated is whether matches exceeded the result cap.
	Truncated bool `json:"truncated"`
	// Incomplete is whether rg listed more files than the file cap and was
	// terminated early, or exited with code 2.
	Incomplete bool `json:"incomplete"`
}

// WorkspaceFileChange is the current target metadata after a filesystem
// invalidation: either {absolutePath, version} or {absolutePath, absent: true}.
type WorkspaceFileChange struct {
	AbsolutePath string `json:"absolutePath"`
	Version      string `json:"version,omitempty"`
	Absent       bool   `json:"absent,omitempty"`
}

// WorkspaceFileWatchFrame is one frame of a workspace file watch generation:
// {kind: "ready"} or {kind: "change", change}.
type WorkspaceFileWatchFrame struct {
	Kind   string               `json:"kind"`
	Change *WorkspaceFileChange `json:"change,omitempty"`
}

// Remote error codes of the namespace (DSH RemoteErrorDetailsMap augmentation).
const (
	CodeSearchFailed     = "workspace-file/search-failed"
	CodeWatchUnsupported = "workspace-file/watch-unsupported"
	CodeNotFound         = "workspace-file/not-found"
	CodeOutsideWorkspace = "workspace-file/outside-workspace"
	CodeTooLarge         = "workspace-file/too-large"
	CodeNotText          = "workspace-file/not-text"
	CodeNotRegularFile   = "workspace-file/not-regular-file"
	CodeNotDirectory     = "workspace-file/not-directory"
	codeBadRequest       = "gateway/bad-request"
)
