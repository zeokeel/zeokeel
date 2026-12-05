// Port of DSH packages/fs/tool-fs/src/apply-patch-output.ts.
//
// Canonical patch results, typed refusals, and compact model output.

package toolfs

import (
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

var nullableString = tools.ValueSchemaSpec{OneOf: []tools.ValueSchemaSpec{{Type: "string"}, {Type: "null"}}}

func requiredNullableString() tools.ValueSchemaSpec {
	spec := nullableString
	spec.Required = true
	return spec
}

// patchOutputSchema is the strict canonical output; full file texts feed
// rendering and are excluded from presentation metadata.
var patchOutputSchema = tools.ValueSchemaSpec{
	Type: "object", AdditionalProperties: tools.Bool(false),
	Properties: tools.ParameterSchemaSpec{
		tools.Prop("phase", tools.ValueSchemaSpec{Type: "string", Const: "commit", HasConst: true, Required: true}),
		tools.Prop("cancelled", tools.ValueSchemaSpec{Type: "boolean", Required: true}),
		tools.Prop("operations", tools.ValueSchemaSpec{Type: "array", Required: true, Items: &tools.ValueSchemaSpec{
			Type: "object", AdditionalProperties: tools.Bool(false),
			Properties: tools.ParameterSchemaSpec{
				tools.Prop("index", tools.ValueSchemaSpec{Type: "integer", Required: true}),
				tools.Prop("kind", tools.ValueSchemaSpec{Type: "string", Enum: []any{"add", "update", "delete", "move"}, Required: true}),
				tools.Prop("path", tools.ValueSchemaSpec{Type: "string", Required: true}),
				tools.Prop("destination", tools.ValueSchemaSpec{Type: "string"}),
				tools.Prop("patchLine", tools.ValueSchemaSpec{Type: "integer", Required: true}),
				tools.Prop("status", tools.ValueSchemaSpec{Type: "string", Enum: []any{"completed", "failed", "unknown", "skipped"}, Required: true}),
				tools.Prop("code", tools.ValueSchemaSpec{Type: "string"}),
				tools.Prop("message", tools.ValueSchemaSpec{Type: "string"}),
				tools.Prop("hunkLine", tools.ValueSchemaSpec{Type: "integer"}),
				tools.Prop("changes", tools.ValueSchemaSpec{Type: "array", Items: &tools.ValueSchemaSpec{
					Type: "object", AdditionalProperties: tools.Bool(false),
					Properties: tools.ParameterSchemaSpec{
						tools.Prop("path", tools.ValueSchemaSpec{Type: "string", Required: true}),
						tools.Prop("before", requiredNullableString()),
						tools.Prop("after", requiredNullableString()),
					},
				}}),
			},
		}}),
		tools.Prop("affectedPaths", tools.ValueSchemaSpec{Type: "array", Items: &tools.ValueSchemaSpec{Type: "string"}, Required: true}),
	},
}

// PatchToolOperation is one operation of the canonical patch value.
type PatchToolOperation struct {
	Index       int               `json:"index"`
	Kind        string            `json:"kind"`
	Path        string            `json:"path"`
	PatchLine   int               `json:"patchLine"`
	Destination string            `json:"destination,omitempty"`
	Status      string            `json:"status"`
	Code        string            `json:"code,omitempty"`
	Message     *string           `json:"message,omitempty"`
	HunkLine    int               `json:"hunkLine,omitempty"`
	Changes     []PatchFileChange `json:"changes,omitempty"`
}

// PatchToolValue is the validated commit value shared by rendering and
// presentation.
type PatchToolValue struct {
	Phase         string               `json:"phase"`
	Cancelled     bool                 `json:"cancelled"`
	AffectedPaths []string             `json:"affectedPaths"`
	Operations    []PatchToolOperation `json:"operations"`
}

// PatchToolError is a patch syntax or symbolic-link refusal (name
// `PatchToolError`) keeping its own stable code.
type PatchToolError struct {
	*dsherror.HarnessError
}

// Unwrap exposes the HarnessError.
func (e *PatchToolError) Unwrap() error { return e.HarnessError }

// NewPatchToolError builds a PatchToolError.
func NewPatchToolError(message, code string) *PatchToolError {
	return &PatchToolError{dsherror.Named("PatchToolError", message, code, nil)}
}

func patchRejection(code PatchFailureCode, message string) error {
	if code == "PATCH_SYNTAX" || code == "PATCH_SYMLINK_SOURCE" {
		return NewPatchToolError(message, code)
	}
	return dshfs.NewFsError(message, code, nil)
}

func refusalError(refusals []PatchRefusal) error {
	lines := make([]string, len(refusals))
	for i, refusal := range refusals {
		operation := refusal.Operation
		lines[i] = fmt.Sprintf("- operation %d (%s %s, patch line %d): %s", operation.Index+1, operation.Kind, operation.Path, operation.PatchLine, refusal.Failure.Message)
	}
	return patchRejection(refusals[0].Failure.Code, fmt.Sprintf("Patch rejected before any change (%d problems):\n%s", len(refusals), strings.Join(lines, "\n")))
}

// patchToolValue converts a report into a commit value, or rejects while no
// disk change exists. A commit whose first operation failed without any
// change rejects like a preflight refusal.
func patchToolValue(report PatchExecutionReport) (PatchToolValue, error) {
	switch report.Phase {
	case PhaseSyntax:
		return PatchToolValue{}, patchRejection(report.Failure.Code, report.Failure.Message)
	case PhasePreflight:
		return PatchToolValue{}, refusalError(report.Refusals)
	}
	if len(report.Outcomes) > 0 {
		first := report.Outcomes[0]
		restSkipped := true
		for _, outcome := range report.Outcomes[1:] {
			if outcome.Status != StatusSkipped {
				restSkipped = false
			}
		}
		if first.Status == StatusFailed && len(first.Changes) == 0 && restSkipped {
			return PatchToolValue{}, refusalError([]PatchRefusal{{Operation: first.Operation, Failure: *first.Failure}})
		}
	}
	operations := make([]PatchToolOperation, len(report.Outcomes))
	for i, outcome := range report.Outcomes {
		record := outcome.Operation
		operation := PatchToolOperation{Index: record.Index, Kind: record.Kind, Path: record.Path, PatchLine: record.PatchLine, Destination: record.Destination, Status: outcome.Status}
		if outcome.Failure != nil {
			operation.Code = outcome.Failure.Code
			operation.Message = strp(outcome.Failure.Message)
			operation.HunkLine = outcome.Failure.HunkLine
		}
		if outcome.Status == StatusCompleted || outcome.Status == StatusFailed {
			operation.Changes = outcome.Changes
			if operation.Changes == nil {
				operation.Changes = []PatchFileChange{}
			}
		}
		operations[i] = operation
	}
	affected := report.AffectedPaths
	if affected == nil {
		affected = []string{}
	}
	return PatchToolValue{Phase: PhaseCommit, Cancelled: report.Cancelled, AffectedPaths: affected, Operations: operations}, nil
}

// PatchStopped reports whether the patch did not finish every operation.
func PatchStopped(value PatchToolValue) bool {
	if value.Cancelled {
		return true
	}
	for _, operation := range value.Operations {
		if operation.Status != StatusCompleted {
			return true
		}
	}
	return false
}

func completedLines(operations []PatchToolOperation) []string {
	lines := []string{}
	for _, kind := range []string{"add", "update", "delete"} {
		for _, operation := range operations {
			operationKind := operation.Kind
			if operationKind == "move" {
				operationKind = "update"
			}
			if operation.Status != StatusCompleted || operationKind != kind {
				continue
			}
			letter := "M"
			switch kind {
			case "add":
				letter = "A"
			case "delete":
				letter = "D"
			}
			path := operation.Path
			if operation.Destination != "" {
				path = operation.Destination
			}
			lines = append(lines, letter+" "+path)
		}
	}
	return lines
}

func derefString(value *string) string {
	if value == nil {
		return "undefined"
	}
	return *value
}

// RenderPatch renders completed paths and actionable stopped-operation
// diagnostics.
func RenderPatch(value PatchToolValue) string {
	if !PatchStopped(value) {
		if len(value.Operations) == 0 {
			return "Success. No operations in patch."
		}
		return strings.Join(append([]string{"Success. Updated the following files:"}, completedLines(value.Operations)...), "\n")
	}
	completed := 0
	for _, operation := range value.Operations {
		if operation.Status == StatusCompleted {
			completed++
		}
	}
	lines := []string{fmt.Sprintf("Patch stopped after %d of %d operations.", completed, len(value.Operations))}
	if completed > 0 {
		lines = append(append(lines, "Completed:"), completedLines(value.Operations)...)
	}
	for _, group := range [][2]string{{StatusFailed, "Failed:"}, {StatusUnknown, "Outcome unknown:"}, {StatusSkipped, "Not executed:"}} {
		status, title := group[0], group[1]
		matching := []PatchToolOperation{}
		for _, operation := range value.Operations {
			if operation.Status == status {
				matching = append(matching, operation)
			}
		}
		if len(matching) == 0 {
			continue
		}
		lines = append(lines, title)
		for _, operation := range matching {
			label := fmt.Sprintf("- operation %d (%s %s", operation.Index+1, operation.Kind, operation.Path)
			if status == StatusSkipped {
				lines = append(lines, label+")")
				continue
			}
			destination := ""
			if operation.Destination != "" {
				destination = " -> " + operation.Destination
			}
			lines = append(lines, fmt.Sprintf("%s%s, patch line %d): %s", label, destination, operation.PatchLine, derefString(operation.Message)))
			if status == StatusFailed && operation.Kind == "move" && len(operation.Changes) > 0 {
				lines = append(lines, fmt.Sprintf("  destination %s was written; source %s remains", operation.Destination, operation.Path))
			}
		}
	}
	return strings.Join(lines, "\n")
}

// PatchPresentationMeta is the patch tool's persisted presentation payload.
type PatchPresentationMeta struct {
	Diffs   []tools.FileDiff `json:"diffs"`
	Stopped bool             `json:"stopped"`
}

// PatchPresentationMetaOf derives hunks only from known completed effects,
// including a partial move destination. Creations store no diff; a removal
// without a bounded basis stores none either.
func PatchPresentationMetaOf(value PatchToolValue) PatchPresentationMeta {
	diffs := []tools.FileDiff{}
	for _, operation := range value.Operations {
		if operation.Status != StatusCompleted && operation.Status != StatusFailed {
			continue
		}
		for _, change := range operation.Changes {
			if change.Before == nil {
				continue
			}
			if change.After == nil {
				diffs = append(diffs, tools.FileDiff{Path: change.Path, OldText: strp(*change.Before), NewText: ""})
				continue
			}
			diffs = append(diffs, ComputeHunkDiffs(change.Path, *change.Before, *change.After)...)
		}
	}
	return PatchPresentationMeta{Diffs: diffs, Stopped: PatchStopped(value)}
}
