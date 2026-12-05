// Port of DSH packages/lsp/tool-lsp/src/render.ts.
//
// Pure formatting and coordinate conversion for the `lsp` tool:
// one-based↔zero-based UTF-16 cursor conversion, workspace-grouped location
// rendering with `file:`-URI resolution, complete-result capping, and UI
// presentation. No I/O.

package toollsp

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/lsp/lsp"
)

// LSP_OPERATIONS is the four operations the tool exposes, as a runtime
// tuple for schema enum + validation.
var LSP_OPERATIONS = []lsp.LspOperation{lsp.GoToDefinition, lsp.FindReferences, lsp.GoToImplementation, lsp.Hover}

// DEFAULT_MAX_LOCATIONS is the default cap on rendered locations before an
// omission marker is appended.
const DEFAULT_MAX_LOCATIONS = 100

// DEFAULT_MAX_RESULT_CHARS is the default cap on the complete rendered tool
// result, including truncation metadata.
const DEFAULT_MAX_RESULT_CHARS = 16_000

// LspToolInput is validated `lsp` arguments after coordinate checks.
type LspToolInput struct {
	Operation lsp.LspOperation
	FilePath  string
	// Position is the zero-based UTF-16 position converted from the
	// one-based model coordinates.
	Position lsp.LspPosition
}

// LspToolArgs is the raw, schema-typed argument shape.
type LspToolArgs struct {
	Operation string  `json:"operation"`
	FilePath  string  `json:"file_path"`
	Line      float64 `json:"line"`
	Character float64 `json:"character"`
}

// jsTrim is String.prototype.trim (white space and line terminators, BOM included).
func jsTrim(s string) string {
	return strings.TrimFunc(s, func(r rune) bool { return unicode.IsSpace(r) || r == 0xFEFF })
}

// ParseLspArgs validates and converts model arguments: `operation` must be
// one of the four; `line`/`character` are positive one-based integers
// converted to the seam's zero-based position. It fails with ToolArgsError
// (`INVALID_ARGS`).
func ParseLspArgs(args LspToolArgs) (LspToolInput, error) {
	operation, ok := isOperation(args.Operation)
	if !ok {
		names := make([]string, len(LSP_OPERATIONS))
		for i, op := range LSP_OPERATIONS {
			names[i] = string(op)
		}
		return LspToolInput{}, tools.NewToolArgsError([]string{"operation must be one of " + strings.Join(names, ", ")})
	}
	if len(jsTrim(args.FilePath)) == 0 {
		return LspToolInput{}, tools.NewToolArgsError([]string{"file_path must be a non-empty string"})
	}
	line, err := oneBased(args.Line, "line")
	if err != nil {
		return LspToolInput{}, err
	}
	character, err := oneBased(args.Character, "character")
	if err != nil {
		return LspToolInput{}, err
	}
	return LspToolInput{
		Operation: operation,
		FilePath:  args.FilePath,
		// The model counts from 1; the seam (and protocol) count from 0.
		Position: lsp.LspPosition{Line: line - 1, Character: character - 1},
	}, nil
}

func isOperation(value string) (lsp.LspOperation, bool) {
	for _, op := range LSP_OPERATIONS {
		if string(op) == value {
			return op, true
		}
	}
	return "", false
}

func oneBased(value float64, name string) (int, error) {
	if value != value || value != float64(int64(value)) || value < 1 || value > 1<<53 {
		return 0, tools.NewToolArgsError([]string{name + " must be a positive integer (one-based)"})
	}
	return int(value), nil
}

// FormatLocations renders a locations result grouped by file, converting each
// zero-based location back to a one-based `path:line:character` entry. A
// `file:` URI inside the workspace becomes a workspace-relative path; outside
// it, a URI-derived absolute path; a non-`file:` URI is kept verbatim. It
// applies maxLocations and appends an omission marker when it truncates by
// count, then applies the complete result cap.
func FormatLocations(locations []lsp.LspLocation, workspaceURI string, maxLocations, maxResultChars int) string {
	if len(locations) == 0 {
		return boundResult("No results.", maxResultChars, "locations")
	}
	shown := locations
	if len(shown) > maxLocations {
		shown = shown[:maxLocations]
	}
	omitted := len(locations) - len(shown)
	var order []string
	grouped := map[string][]string{}
	for _, location := range shown {
		path := RenderURI(location.URI, workspaceURI)
		entry := fmt.Sprintf("%s:%d:%d", path, location.Range.Start.Line+1, location.Range.Start.Character+1)
		if _, ok := grouped[path]; !ok {
			order = append(order, path)
		}
		grouped[path] = append(grouped[path], entry)
	}
	var lines []string
	for _, path := range order {
		lines = append(lines, grouped[path]...)
	}
	if omitted > 0 {
		plural := "s"
		if omitted == 1 {
			plural = ""
		}
		lines = append(lines, fmt.Sprintf("… %d more location%s omitted (limit %d).", omitted, plural, maxLocations))
	}
	return boundResult(strings.Join(lines, "\n"), maxResultChars, "locations")
}

// FormatHover renders a hover result, applying maxResultChars last and
// keeping its marker within the cap; nil renders the no-result line.
func FormatHover(hover *lsp.LspHover, maxResultChars int) string {
	text := "No hover information."
	if hover != nil {
		text = hover.Contents
	}
	return boundResult(text, maxResultChars, "hover")
}

// boundResult bounds a complete rendered result, including the truncation
// notice itself. Lengths count UTF-16 code units, as DSH does.
func boundResult(text string, maxChars int, label string) string {
	units := utf16.Encode([]rune(text))
	if len(units) <= maxChars {
		return text
	}
	notice := utf16.Encode([]rune(fmt.Sprintf("\n… %s truncated (limit %d characters).", label, maxChars)))
	if len(notice) >= maxChars {
		return string(utf16.Decode(notice[:maxChars]))
	}
	return string(utf16.Decode(units[:maxChars-len(notice)])) + string(utf16.Decode(notice))
}

// PresentLspCall is the UI presentation for a pending `lsp` call: a generic
// search card whose title carries the operation and one-based cursor, and
// whose location focuses the queried line.
func PresentLspCall(args LspToolArgs) tools.GenericCallView {
	return tools.GenericCallView{
		Kind:      tools.KindSearch,
		Title:     fmt.Sprintf("LSP %s %s:%s:%s", args.Operation, args.FilePath, jsNumber(args.Line), jsNumber(args.Character)),
		Locations: []tools.FileLocation{{Path: args.FilePath, Line: int(args.Line)}},
	}
}

// jsNumber is `String(number)` for the values a tool call carries.
func jsNumber(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}
