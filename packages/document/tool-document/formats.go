// Port of DSH packages/document/tool-document/src/formats.ts.
//
// Office document families, accepted formats, and input-dependent argument
// rules.

package tooldocument

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/zeokeel/zeokeel/packages/core/tools"
)

// OfficeOperationName is the operation requested by one Office tool call.
type OfficeOperationName = string

// The three operations.
const (
	OperationRender      OfficeOperationName = "render"
	OperationConvert     OfficeOperationName = "convert"
	OperationRecalculate OfficeOperationName = "recalculate"
)

// OfficeFamily is the document family selected by an input extension.
type OfficeFamily = string

// Document families.
const (
	FamilyText         OfficeFamily = "text"
	FamilySpreadsheet  OfficeFamily = "spreadsheet"
	FamilyPresentation OfficeFamily = "presentation"
	FamilyPDF          OfficeFamily = "pdf"
)

// OfficeToolName is the model-facing Office tool name.
type OfficeToolName = string

// The three model-facing tool names.
const (
	ToolRender      OfficeToolName = "document_render"
	ToolConvert     OfficeToolName = "document_convert"
	ToolRecalculate OfficeToolName = "document_recalculate"
)

// families maps a lowercase extension to its document family.
var families = map[string]OfficeFamily{
	"doc": FamilyText, "docx": FamilyText, "odt": FamilyText,
	"xls": FamilySpreadsheet, "xlsx": FamilySpreadsheet, "ods": FamilySpreadsheet,
	"ppt": FamilyPresentation, "pptx": FamilyPresentation, "odp": FamilyPresentation,
	"pdf": FamilyPDF,
}

// ConversionOutputs is the conversion output per input family.
var ConversionOutputs = map[OfficeFamily][]string{
	FamilyText:         {"pdf", "docx", "odt", "txt"},
	FamilySpreadsheet:  {"pdf", "xlsx", "ods", "csv"},
	FamilyPresentation: {"pdf", "pptx", "odp"},
}

// OutputFormats lists every conversion or recalculation output format.
var OutputFormats = []any{"pdf", "docx", "odt", "txt", "xlsx", "ods", "csv", "pptx", "odp"}

// RecalculationFormats lists every recalculation output format.
var RecalculationFormats = []any{"xlsx", "ods"}

// Renderers are the two rendering backends.
var Renderers = []any{"libreoffice", "poppler"}

// RenderArgs are the arguments of `document_render`.
type RenderArgs struct {
	Input string `json:"input"`
	// Pages are distinct one-based pages or slides; nil when absent.
	Pages []int `json:"pages"`
	// Sheet is the exact worksheet name; nil when absent.
	Sheet *string `json:"sheet"`
	// Range is an A1 rectangle inside Sheet; nil when absent.
	Range *string `json:"range"`
	// DPI is the raster resolution; nil when absent.
	DPI *int `json:"dpi"`
	// Renderer is the backend to use exclusively; nil lets the Office service
	// choose.
	Renderer *string `json:"renderer"`
}

// ConvertArgs are the arguments of `document_convert`.
type ConvertArgs struct {
	Input string `json:"input"`
	// Format is the requested output format.
	Format string `json:"format"`
	// Sheet is the exact worksheet name for CSV output; nil when absent.
	Sheet *string `json:"sheet"`
}

// RecalculateArgs are the arguments of `document_recalculate`.
type RecalculateArgs struct {
	Input string `json:"input"`
	// Format is the requested workbook format.
	Format string `json:"format"`
}

// argumentNames lists the declared parameter names of each Office tool.
var argumentNames = map[OfficeToolName][]string{
	ToolRender:      {"input", "pages", "sheet", "range", "dpi", "renderer"},
	ToolConvert:     {"input", "format", "sheet"},
	ToolRecalculate: {"input", "format"},
}

// CheckParameterNames refuses argument keys the called tool does not declare,
// because the open parameter object would otherwise ignore them; a key that
// another Office tool declares names that tool.
func CheckParameterNames(tool OfficeToolName, args json.RawMessage) error {
	for _, key := range argumentKeys(args) {
		if contains(argumentNames[tool], key) {
			continue
		}
		owners := []string{}
		for _, other := range []OfficeToolName{ToolRender, ToolConvert, ToolRecalculate} {
			if contains(argumentNames[other], key) {
				owners = append(owners, other)
			}
		}
		if len(owners) == 0 {
			return tools.NewToolArgsError([]string{tool + " does not accept " + key})
		}
		return tools.NewToolArgsError([]string{key + " applies only to " + strings.Join(owners, " or ")})
	}
	return nil
}

// argumentKeys lists the top-level member names of one raw JSON object in wire
// order (JavaScript `Object.keys`).
func argumentKeys(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	token, err := decoder.Token()
	if err != nil {
		return nil
	}
	if delim, ok := token.(json.Delim); !ok || delim != '{' {
		return nil
	}
	keys := []string{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return keys
		}
		key, ok := token.(string)
		if !ok {
			return keys
		}
		keys = append(keys, key)
		var skip json.RawMessage
		if err := decoder.Decode(&skip); err != nil && err != io.EOF {
			return keys
		}
	}
	return keys
}

func contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

// ExtensionOf is the lowercase file extension of a path without its dot.
func ExtensionOf(path string) string {
	name := path
	if index := strings.LastIndexAny(name, `/\`); index >= 0 {
		name = name[index+1:]
	}
	dot := strings.LastIndex(name, ".")
	if dot <= 0 {
		return ""
	}
	return strings.ToLower(name[dot+1:])
}

// InputFamily selects the document family of an input for one operation.
func InputFamily(operation OfficeOperationName, path string) (OfficeFamily, error) {
	extension := ExtensionOf(path)
	family, known := families[extension]
	if operation == OperationRecalculate {
		if !known || family != FamilySpreadsheet {
			return "", tools.NewToolArgsError([]string{`cannot recalculate "` + path + `": recalculate accepts xls, xlsx, or ods workbooks`})
		}
		return family, nil
	}
	if !known || (family == FamilyPDF && operation == OperationConvert) {
		accepted := "doc, docx, odt, xls, xlsx, ods, ppt, pptx, or odp"
		if operation == OperationRender {
			accepted = "doc, docx, odt, xls, xlsx, ods, ppt, pptx, odp, or pdf"
		}
		return "", tools.NewToolArgsError([]string{`cannot ` + operation + ` "` + path + `": ` + operation + ` accepts ` + accepted + ` files`})
	}
	return family, nil
}

// CheckRenderArguments checks render selections that the tool schema subset
// cannot express.
func CheckRenderArguments(args RenderArgs, family OfficeFamily) error {
	if args.Pages != nil {
		if family == FamilySpreadsheet {
			return tools.NewToolArgsError([]string{"pages does not apply to spreadsheets; select sheet and range instead"})
		}
		seen := map[int]bool{}
		distinct := make([]int, 0, len(args.Pages))
		for _, page := range args.Pages {
			if page < 1 || seen[page] {
				return tools.NewToolArgsError([]string{"pages must list distinct one-based page numbers"})
			}
			seen[page] = true
			distinct = append(distinct, page)
		}
		if len(distinct) == 0 {
			return tools.NewToolArgsError([]string{"pages must list distinct one-based page numbers"})
		}
	}
	if family != FamilySpreadsheet && args.Sheet != nil {
		return tools.NewToolArgsError([]string{"sheet applies only to spreadsheets"})
	}
	if args.Range != nil && args.Sheet == nil {
		return tools.NewToolArgsError([]string{"range requires sheet"})
	}
	if args.Sheet != nil && strings.TrimSpace(*args.Sheet) == "" {
		return tools.NewToolArgsError([]string{"sheet must be an exact worksheet name"})
	}
	if args.DPI != nil && (*args.DPI < 24 || *args.DPI > 600) {
		return tools.NewToolArgsError([]string{"dpi must be an integer from 24 to 600"})
	}
	if args.Renderer != nil && *args.Renderer == "poppler" && family != FamilyPDF {
		return tools.NewToolArgsError([]string{"renderer poppler renders only pdf; omit renderer or choose libreoffice"})
	}
	return nil
}

// CheckConversionArguments checks conversion formats and worksheet selection
// against the input family.
func CheckConversionArguments(args ConvertArgs, family OfficeFamily) error {
	accepted, known := ConversionOutputs[family]
	if !known {
		return tools.NewToolArgsError([]string{fmt.Sprintf("cannot convert %q: unsupported family %q", args.Input, family)})
	}
	if !contains(accepted, args.Format) {
		return tools.NewToolArgsError([]string{`cannot convert "` + args.Input + `" to ` + args.Format + `: this file converts to ` + strings.Join(accepted, ", ")})
	}
	if args.Sheet != nil && args.Format != "csv" {
		return tools.NewToolArgsError([]string{"sheet applies only to CSV conversion"})
	}
	if args.Sheet != nil && strings.TrimSpace(*args.Sheet) == "" {
		return tools.NewToolArgsError([]string{"sheet must be an exact worksheet name"})
	}
	return nil
}
