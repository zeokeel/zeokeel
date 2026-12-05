// Port of DSH packages/fs/tool-fs/src/patch/types.ts.
//
// Internal patch outcomes, failure diagnostics, and operation-local plans.

package toolfs

import (
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fspatch "github.com/zeokeel/zeokeel/packages/fs/fs-patch"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

// PatchExecutionRequest is one request after the caller resolves its
// per-call sandbox policy.
type PatchExecutionRequest struct {
	// Patch is the raw patch text from the model.
	Patch string
	// SandboxPolicy is the resolved per-call policy; nil under an unconfined backend.
	SandboxPolicy *sandbox.SandboxExecutionPolicy
}

// PatchOperationRecord is one file operation; unresolved paths retain their
// original patch spelling on resolution failure.
type PatchOperationRecord struct {
	Index int `json:"index"`
	// Kind is `add`, `update`, `delete`, or `move`.
	Kind      string `json:"kind"`
	Path      string `json:"path"`
	PatchLine int    `json:"patchLine"`
	// Destination is the move destination ("" = absent).
	Destination string `json:"destination,omitempty"`
}

// PatchFileChange is LF text before and after one effect; nil means
// absence or an unavailable provider basis.
type PatchFileChange struct {
	Path   string  `json:"path"`
	Before *string `json:"before"`
	After  *string `json:"after"`
}

// PatchFailureCode is a filesystem failure code, `PATCH_SYNTAX`, or
// `PATCH_SYMLINK_SOURCE`.
type PatchFailureCode = string

// PatchFailure is an actionable diagnostic ready for model output.
type PatchFailure struct {
	Code    PatchFailureCode `json:"code"`
	Message string           `json:"message"`
	// HunkLine is the patch line of an unmatched hunk (0 = absent).
	HunkLine int `json:"hunkLine,omitempty"`
}

// PatchRefusal is one operation refused before any write.
type PatchRefusal struct {
	Operation PatchOperationRecord `json:"operation"`
	Failure   PatchFailure         `json:"failure"`
}

// Patch operation outcome statuses.
const (
	StatusCompleted = "completed"
	StatusFailed    = "failed"
	StatusUnknown   = "unknown"
	StatusSkipped   = "skipped"
)

// PatchOperationOutcome is one operation's outcome: completed and failed
// carry Changes (non-nil), failed and unknown carry Failure.
type PatchOperationOutcome struct {
	Status    string
	Operation PatchOperationRecord
	Failure   *PatchFailure
	Changes   []PatchFileChange
}

// Patch execution phases.
const (
	PhaseSyntax    = "syntax"
	PhasePreflight = "preflight"
	PhaseCommit    = "commit"
)

// PatchExecutionReport is a syntax failure, preflight refusals (which
// prevent all writes), or the commit outcomes.
type PatchExecutionReport struct {
	Phase         string
	Failure       *PatchFailure
	Refusals      []PatchRefusal
	Outcomes      []PatchOperationOutcome
	AffectedPaths []string
	Cancelled     bool
}

// plannedOperation is a resolved operation with its raw source spelling
// retained for no-follow inspection.
type plannedOperation struct {
	record      *PatchOperationRecord
	target      dshfs.FsTarget
	rawPath     string
	kind        string
	content     string
	hunks       []*fspatch.PatchHunk
	destination dshfs.FsTarget
}

// patchPlan is the resolved operations and resolution refusals.
type patchPlan struct {
	operations []*plannedOperation
	refusals   []PatchRefusal
}
