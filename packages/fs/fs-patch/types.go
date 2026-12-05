// Port of DSH packages/fs/fs-patch/src/types.ts.
//
// Serializable patch syntax and text-application results; paths remain
// unresolved.

package fspatch

import "encoding/json"

// PatchHunk is one contiguous update.
type PatchHunk struct {
	// LineNumber is the one-based input line containing the marker or first
	// implicit hunk line.
	LineNumber int `json:"lineNumber"`
	// Context is the text following `@@ `, used as a search anchor; nil when
	// absent.
	Context *string `json:"context,omitempty"`
	// OldLines are context and removed lines, without prefixes or line endings.
	OldLines []string `json:"oldLines"`
	// NewLines are context and added lines, without prefixes or line endings.
	NewLines []string `json:"newLines"`
	// IsEndOfFile reports whether `*** End of File` follows this hunk.
	IsEndOfFile bool `json:"isEndOfFile"`
}

// Operation kinds (PatchOperation.kind).
const (
	KindAdd    = "add"
	KindDelete = "delete"
	KindUpdate = "update"
)

// PatchOperation is one ordered file operation; a move is an update with a
// destination path. Content is meaningful for `add`; MoveTo and Hunks for
// `update`.
type PatchOperation struct {
	Kind       string
	Path       string
	LineNumber int
	// Content is the added lines joined with LF, including a final LF for
	// every added line (`add` only).
	Content string
	// MoveTo is the move destination (`update` only); nil when absent.
	MoveTo *string
	// Hunks are the ordered hunks (`update` only).
	Hunks []*PatchHunk
}

// MarshalJSON renders the DSH discriminated-union shape of the operation.
func (o PatchOperation) MarshalJSON() ([]byte, error) {
	switch o.Kind {
	case KindAdd:
		return json.Marshal(struct {
			Kind       string `json:"kind"`
			Path       string `json:"path"`
			LineNumber int    `json:"lineNumber"`
			Content    string `json:"content"`
		}{o.Kind, o.Path, o.LineNumber, o.Content})
	case KindDelete:
		return json.Marshal(struct {
			Kind       string `json:"kind"`
			Path       string `json:"path"`
			LineNumber int    `json:"lineNumber"`
		}{o.Kind, o.Path, o.LineNumber})
	}
	hunks := o.Hunks
	if hunks == nil {
		hunks = []*PatchHunk{}
	}
	return json.Marshal(struct {
		Kind       string       `json:"kind"`
		Path       string       `json:"path"`
		LineNumber int          `json:"lineNumber"`
		MoveTo     *string      `json:"moveTo,omitempty"`
		Hunks      []*PatchHunk `json:"hunks"`
	}{o.Kind, o.Path, o.LineNumber, o.MoveTo, hunks})
}

// Failure stages (HunkApplyFailure.stage).
const (
	StageContext  = "context"
	StageOldLines = "oldLines"
)

// HunkApplyFailure is the first hunk whose anchor or old lines could not be
// located in the original text.
type HunkApplyFailure struct {
	// HunkLineNumber is the one-based line of the failing hunk in the input.
	HunkLineNumber int `json:"hunkLineNumber"`
	// Stage is the failed anchor or old-content search.
	Stage string `json:"stage"`
	// SearchStart is the zero-based sequential search cursor; EOF searches
	// override it with the tail candidate.
	SearchStart int `json:"searchStart"`
	// Pattern is the original anchor or old lines, including any trailing
	// empty line retried without its sentinel.
	Pattern []string `json:"pattern"`
}

// ApplyHunksResult is complete new text (OK) or a match failure; failures
// contain no partially updated text.
type ApplyHunksResult struct {
	OK      bool
	After   string
	Failure *HunkApplyFailure
}

// MarshalJSON renders `{ ok: true, after }` or `{ ok: false, failure }`.
func (r ApplyHunksResult) MarshalJSON() ([]byte, error) {
	if r.OK {
		return json.Marshal(struct {
			OK    bool   `json:"ok"`
			After string `json:"after"`
		}{true, r.After})
	}
	return json.Marshal(struct {
		OK      bool              `json:"ok"`
		Failure *HunkApplyFailure `json:"failure"`
	}{false, r.Failure})
}
