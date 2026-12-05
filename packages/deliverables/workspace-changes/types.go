// Port of DSH packages/deliverables/workspace-changes/src/types.ts: per-turn
// workspace change summaries, the Session event announcing them, and the Host
// service serving them with their comparisons.

package workspacechanges

import (
	"context"
	"encoding/json"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

// EventWorkspaceChanges is the Session event announcing a summary: a
// completed top-level turn's changed files were summarized; the summary
// itself stays on the Host and is served by WorkspaceChanges.Summary for the
// event's sequence while the Session lives. The latest event for one turn
// replaces earlier ones.
const EventWorkspaceChanges = "workspace/changes"

// WorkspaceChangesEventData is the `workspace/changes` payload.
type WorkspaceChangesEventData struct {
	Turn int `json:"turn"`
}

// WorkspaceChangedFile is one file changed during a turn, with line counts
// from git or from the whole-file captures around its file-tool edits.
type WorkspaceChangedFile struct {
	// Path is relative to the Session working directory, or an absolute Host
	// path outside it.
	Path string `json:"path"`
	// Display is the sort key and label: the relative path inside the
	// working directory, a `../` path for repository files above it, a `~`
	// path under the home directory, otherwise the absolute path. Always
	// slash-separated.
	Display string `json:"display"`
	// Added is lines added; zero for a binary or oversized file.
	Added int `json:"added"`
	// Deleted is lines deleted; zero for a binary or oversized file.
	Deleted int `json:"deleted"`
	// Binary is present when git reported the file as binary, or when a
	// captured side holds a NUL byte.
	Binary bool `json:"binary,omitempty"`
	// Oversized is present when a captured side exceeded the plugin's
	// `maxFileBytes`; the file is listed without counts or comparison.
	Oversized bool `json:"oversized,omitempty"`
}

// SnapshotTrees are the git tree ids of the turn-start and turn-end snapshots.
type SnapshotTrees struct {
	Before string `json:"before"`
	After  string `json:"after"`
}

// WorkspaceChangesSummary is the files changed during one top-level turn,
// kept on the Host until its Session is disposed.
type WorkspaceChangesSummary struct {
	// Turn is the turn whose file changes this summary describes.
	Turn int `json:"turn"`
	// Cwd is the Session working directory `path` values are relative to, as
	// it stood when the turn started.
	Cwd string `json:"cwd"`
	// Files are the changed files in `display` order, capped at `maxFiles`.
	Files []WorkspaceChangedFile `json:"files"`
	// Total is the complete changed-file count, including files omitted by the cap.
	Total int `json:"total"`
	// Added is lines added over every changed file.
	Added int `json:"added"`
	// Deleted is lines deleted over every changed file.
	Deleted int `json:"deleted"`
	// Snapshot is absent (nil) when no snapshot was taken.
	Snapshot *SnapshotTrees `json:"snapshot,omitempty"`
}

// WorkspaceDiffHunk is one unified-diff hunk with three context lines; every
// line keeps its `+`, `-`, or space prefix.
type WorkspaceDiffHunk struct {
	OldStart int      `json:"oldStart"`
	OldLines int      `json:"oldLines"`
	NewStart int      `json:"newStart"`
	NewLines int      `json:"newLines"`
	Lines    []string `json:"lines"`
}

// WorkspaceFileDiff kinds.
const (
	DiffText      = "text"
	DiffBinary    = "binary"
	DiffOversized = "oversized"
)

// WorkspaceFileDiff is the comparison of one listed file's turn-start and
// turn-end contents, computed when asked for. Kind `binary` and `oversized`
// carry only Path and Display.
type WorkspaceFileDiff struct {
	Kind    string
	Path    string
	Display string
	// Before reports whether the file existed at turn start (text only).
	Before bool
	// After reports whether the file existed at turn end (text only).
	After bool
	// Hunks in file order; empty when both sides hold the same lines (text only).
	Hunks []WorkspaceDiffHunk
	// Coarse is true when the line comparison exceeded `diffTimeoutMs` and
	// every line is shown as replaced (text only).
	Coarse bool
}

// MarshalJSON emits DSH's per-kind shape and member order.
func (d WorkspaceFileDiff) MarshalJSON() ([]byte, error) {
	if d.Kind != DiffText {
		return json.Marshal(struct {
			Kind    string `json:"kind"`
			Path    string `json:"path"`
			Display string `json:"display"`
		}{d.Kind, d.Path, d.Display})
	}
	hunks := d.Hunks
	if hunks == nil {
		hunks = []WorkspaceDiffHunk{}
	}
	return json.Marshal(struct {
		Kind    string              `json:"kind"`
		Path    string              `json:"path"`
		Display string              `json:"display"`
		Before  bool                `json:"before"`
		After   bool                `json:"after"`
		Hunks   []WorkspaceDiffHunk `json:"hunks"`
		Coarse  bool                `json:"coarse"`
	}{d.Kind, d.Path, d.Display, d.Before, d.After, hunks, d.Coarse})
}

// WorkspaceChanges serves the summaries and file comparisons the recorder
// keeps for live Sessions.
type WorkspaceChanges interface {
	// Summary is the summary announced by one `workspace/changes` event; nil
	// once its Session was disposed or when this Host never recorded it.
	Summary(sessionID session.SessionID, seq session.SessionSeq) *WorkspaceChangesSummary
	// Diff compares one listed file's contents at turn start and turn end;
	// nil once its Session was disposed, when this Host never recorded it,
	// or when no file has that index. It fails when a snapshot read fails
	// for a live Session.
	Diff(signal context.Context, sessionID session.SessionID, seq session.SessionSeq, index int) (*WorkspaceFileDiff, error)
}

// ServiceName is the DSH Context property (`ctx.workspaceChanges`).
const ServiceName = "workspaceChanges"

// Key is the `workspaceChanges` service key.
var Key = cordis.NewServiceKey[WorkspaceChanges](ServiceName)
