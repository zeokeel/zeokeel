// Port of the argument-rule cases of DSH
// packages/document/tool-document/tests/tool-document.spec.ts: declared
// parameter names, per-input-family rules, and the schema subset the format
// checks complete.

package tooldocument

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/tools"
)

// failureText is one argument rule's refusal text.
func failureText(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		return ""
	}
	var argsError *tools.ToolArgsError
	if !asToolArgsError(err, &argsError) {
		t.Fatalf("not a ToolArgsError: %v", err)
	}
	return strings.Join(argsError.Violations, "; ")
}

// asToolArgsError reports whether err is a *tools.ToolArgsError.
func asToolArgsError(err error, target **tools.ToolArgsError) bool {
	for err != nil {
		if value, ok := err.(*tools.ToolArgsError); ok {
			*target = value
			return true
		}
		type unwrapper interface{ Unwrap() error }
		next, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = next.Unwrap()
	}
	return false
}

func TestExtensionOf(t *testing.T) {
	cases := map[string]string{
		"deck.pptx": "pptx", "report.DOCX": "docx", `C:\docs\book.xlsx`: "xlsx",
		"dir/book.tar.gz": "gz", "no-extension": "", ".hidden": "", "a.b/c": "",
	}
	for input, want := range cases {
		if got := ExtensionOf(input); got != want {
			t.Fatalf("ExtensionOf(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestInputFamily(t *testing.T) {
	cases := []struct {
		operation string
		path      string
		family    OfficeFamily
		message   string
	}{
		{OperationRender, "deck.pptx", FamilyPresentation, ""},
		{OperationRender, "book.xlsx", FamilySpreadsheet, ""},
		{OperationRender, "report.docx", FamilyText, ""},
		{OperationRender, "manual.pdf", FamilyPDF, ""},
		{OperationRender, "notes.txt", "", `cannot render "notes.txt": render accepts doc, docx, odt, xls, xlsx, ods, ppt, pptx, odp, or pdf files`},
		{OperationConvert, "manual.pdf", "", `cannot convert "manual.pdf": convert accepts doc, docx, odt, xls, xlsx, ods, ppt, pptx, or odp files`},
		{OperationConvert, "report.docx", FamilyText, ""},
		{OperationRecalculate, "manual.pdf", "", `cannot recalculate "manual.pdf": recalculate accepts xls, xlsx, or ods workbooks`},
		{OperationRecalculate, "book.ods", FamilySpreadsheet, ""},
	}
	for _, test := range cases {
		family, err := InputFamily(test.operation, test.path)
		if test.message == "" {
			if err != nil || family != test.family {
				t.Fatalf("%s %s: family %q err %v", test.operation, test.path, family, err)
			}
			continue
		}
		if got := failureText(t, err); got != test.message {
			t.Fatalf("%s %s: %q, want %q", test.operation, test.path, got, test.message)
		}
	}
}

func strp(value string) *string { return &value }
func intp(value int) *int       { return &value }

func TestCheckRenderArguments(t *testing.T) {
	cases := []struct {
		args    RenderArgs
		family  OfficeFamily
		message string
	}{
		{RenderArgs{Input: "book.xlsx", Pages: []int{1}}, FamilySpreadsheet,
			"pages does not apply to spreadsheets; select sheet and range instead"},
		{RenderArgs{Input: "deck.pptx", Pages: []int{}}, FamilyPresentation,
			"pages must list distinct one-based page numbers"},
		{RenderArgs{Input: "deck.pptx", Pages: []int{2, 2}}, FamilyPresentation,
			"pages must list distinct one-based page numbers"},
		{RenderArgs{Input: "deck.pptx", Pages: []int{0}}, FamilyPresentation,
			"pages must list distinct one-based page numbers"},
		{RenderArgs{Input: "deck.pptx", Sheet: strp("Data")}, FamilyPresentation,
			"sheet applies only to spreadsheets"},
		{RenderArgs{Input: "book.xlsx", Range: strp("A1:B2")}, FamilySpreadsheet, "range requires sheet"},
		{RenderArgs{Input: "book.xlsx", Sheet: strp("  ")}, FamilySpreadsheet,
			"sheet must be an exact worksheet name"},
		{RenderArgs{Input: "deck.pptx", DPI: intp(23)}, FamilyPresentation, "dpi must be an integer from 24 to 600"},
		{RenderArgs{Input: "deck.pptx", DPI: intp(601)}, FamilyPresentation, "dpi must be an integer from 24 to 600"},
		{RenderArgs{Input: "deck.pptx", Renderer: strp("poppler")}, FamilyPresentation,
			"renderer poppler renders only pdf; omit renderer or choose libreoffice"},
		{RenderArgs{Input: "manual.pdf", Renderer: strp("poppler")}, FamilyPDF, ""},
		{RenderArgs{Input: "deck.pptx", Pages: []int{1, 3}, DPI: intp(24), Renderer: strp("libreoffice")}, FamilyPresentation, ""},
		{RenderArgs{Input: "book.xlsx", Sheet: strp("Data"), Range: strp("A1:B2")}, FamilySpreadsheet, ""},
	}
	for index, test := range cases {
		if got := failureText(t, CheckRenderArguments(test.args, test.family)); got != test.message {
			t.Fatalf("case %d: %q, want %q", index, got, test.message)
		}
	}
}

func TestCheckConversionArguments(t *testing.T) {
	cases := []struct {
		args    ConvertArgs
		family  OfficeFamily
		message string
	}{
		{ConvertArgs{Input: "report.docx", Format: "pdf"}, FamilyText, ""},
		{ConvertArgs{Input: "report.docx", Format: "xlsx"}, FamilyText,
			`cannot convert "report.docx" to xlsx: this file converts to pdf, docx, odt, txt`},
		{ConvertArgs{Input: "book.xlsx", Format: "csv", Sheet: strp("Data")}, FamilySpreadsheet, ""},
		{ConvertArgs{Input: "book.xlsx", Format: "csv", Sheet: strp("")}, FamilySpreadsheet,
			"sheet must be an exact worksheet name"},
		{ConvertArgs{Input: "book.xlsx", Format: "pdf", Sheet: strp("Data")}, FamilySpreadsheet,
			"sheet applies only to CSV conversion"},
		{ConvertArgs{Input: "deck.pptx", Format: "odp"}, FamilyPresentation, ""},
	}
	for index, test := range cases {
		if got := failureText(t, CheckConversionArguments(test.args, test.family)); got != test.message {
			t.Fatalf("case %d: %q, want %q", index, got, test.message)
		}
	}
}

func TestCheckParameterNames(t *testing.T) {
	cases := []struct {
		tool    OfficeToolName
		args    string
		message string
	}{
		{ToolRender, `{"input":"deck.pptx"}`, ""},
		{ToolRender, `{"input":"deck.pptx","format":"pdf"}`, "format applies only to document_convert or document_recalculate"},
		{ToolConvert, `{"input":"report.docx","format":"pdf","pages":[1]}`, "pages applies only to document_render"},
		{ToolRecalculate, `{"input":"book.xlsx","format":"xlsx","sheet":"Data"}`, "sheet applies only to document_render or document_convert"},
		{ToolRender, `{"input":"deck.pptx","bogus":1}`, "document_render does not accept bogus"},
	}
	for _, test := range cases {
		got := failureText(t, CheckParameterNames(test.tool, json.RawMessage(test.args)))
		if got != test.message {
			t.Fatalf("%s %s: %q, want %q", test.tool, test.args, got, test.message)
		}
	}
}
