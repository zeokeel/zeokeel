// Port of DSH packages/lsp/tool-lsp/tests/render.spec.ts.

package toollsp

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/lsp/lsp"
)

const ws = "/home/u/proj"
const wsURI = "file:///home/u/proj"

func fileURI(path string) string { return "file://" + filepath.ToSlash(path) }

func loc(uri string, line, character int) lsp.LspLocation {
	return lsp.LspLocation{URI: uri, Range: lsp.LspRange{Start: lsp.LspPosition{Line: line, Character: character}, End: lsp.LspPosition{Line: line, Character: character + 1}}}
}

func argsError(t *testing.T, err error, message string) {
	t.Helper()
	var argsErr *tools.ToolArgsError
	if !errors.As(err, &argsErr) || argsErr.Code != "INVALID_ARGS" || argsErr.Name != "ToolArgsError" || !strings.Contains(argsErr.Error(), message) {
		t.Fatalf("got %v, want ToolArgsError %q", err, message)
	}
}

func TestParseLspArgsAcceptsTheFourOperationsAndConvertsOneBasedToZeroBased(t *testing.T) {
	for _, operation := range LSP_OPERATIONS {
		input, err := ParseLspArgs(LspToolArgs{Operation: string(operation), FilePath: "a.ts", Line: 3, Character: 5})
		if err != nil || input.Operation != operation || input.Position != (lsp.LspPosition{Line: 2, Character: 4}) {
			t.Fatalf("%s: %+v %v", operation, input, err)
		}
	}
}

func TestParseLspArgsRejectsAnUnknownOperation(t *testing.T) {
	_, err := ParseLspArgs(LspToolArgs{Operation: "rename", FilePath: "a.ts", Line: 1, Character: 1})
	argsError(t, err, "operation must be one of")
}

func TestParseLspArgsRejectsABlankFilePath(t *testing.T) {
	_, err := ParseLspArgs(LspToolArgs{Operation: "hover", FilePath: "   ", Line: 1, Character: 1})
	argsError(t, err, "file_path must be a non-empty string")
	if err.Error() != "invalid arguments: file_path must be a non-empty string" {
		t.Fatal(err)
	}
}

func TestParseLspArgsRejectsNonPositiveOrNonIntegerCoordinates(t *testing.T) {
	_, err := ParseLspArgs(LspToolArgs{Operation: "hover", FilePath: "a.ts", Line: 0, Character: 1})
	argsError(t, err, "line must be a positive integer")
	_, err = ParseLspArgs(LspToolArgs{Operation: "hover", FilePath: "a.ts", Line: 1, Character: 0})
	argsError(t, err, "character must be a positive integer")
	_, err = ParseLspArgs(LspToolArgs{Operation: "hover", FilePath: "a.ts", Line: 1.5, Character: 1})
	argsError(t, err, "line must be a positive integer")
}

func expectURI(t *testing.T, uri, workspace, want string) {
	t.Helper()
	if got := RenderURI(uri, workspace); got != want {
		t.Fatalf("RenderURI(%q, %q) = %q, want %q", uri, workspace, got, want)
	}
}

func TestRenderURI(t *testing.T) {
	t.Run("relativizes a file: URI inside the workspace with forward slashes", func(t *testing.T) {
		expectURI(t, fileURI(ws+"/src/a.ts"), wsURI, "src/a.ts")
	})
	t.Run("returns an absolute path for a file: URI outside the workspace", func(t *testing.T) {
		expectURI(t, fileURI("/home/u/other/lib/b.ts"), wsURI, "/home/u/other/lib/b.ts")
	})
	t.Run("renders the workspace root itself as .", func(t *testing.T) {
		expectURI(t, wsURI, wsURI, ".")
	})
	t.Run("keeps an in-workspace path whose first segment starts with dots relative", func(t *testing.T) {
		expectURI(t, fileURI(ws+"/..generated/a.ts"), wsURI, "..generated/a.ts")
	})
	t.Run("relativizes Windows execution-world URIs on a non-Windows host", func(t *testing.T) {
		expectURI(t, "file:///C:/WORKSPACE/src/a.ts", "file:///c:/workspace", "src/a.ts")
		expectURI(t, "file:///D:/lib/b.ts", "file:///C:/workspace", "D:/lib/b.ts")
	})
	t.Run("renders remote file authorities without host path conversion", func(t *testing.T) {
		expectURI(t, "file://server/share/workspace/a.ts", "file://server/share/workspace", "a.ts")
		expectURI(t, "file://SERVER/share/workspace/src/A.ts", "file://server/Share/Workspace", "src/A.ts")
		expectURI(t, "file://other/share/b.ts", "file://server/share/workspace", "//other/share/b.ts")
		expectURI(t, "file:///D:/lib/a.ts", "file://server/share/workspace", "D:/lib/a.ts")
		expectURI(t, "file:///a.ts", "file://server/", "/a.ts")
		expectURI(t, "file:///a.ts", "file:///", "a.ts")
	})
	t.Run("preserves backslashes as ordinary POSIX filename characters", func(t *testing.T) {
		expectURI(t, "file:///home/u/proj/dir%5Cname/a.ts", "file:///home/u/proj", `dir\name/a.ts`)
	})
	t.Run("keeps malformed or mismatched URI coordinates verbatim", func(t *testing.T) {
		expectURI(t, "file://[", wsURI, "file://[")
		expectURI(t, "file:///a.ts", "https://example.com/workspace", "file:///a.ts")
		expectURI(t, "file:///a.ts", "file:///bad%ZZ", "file:///a.ts")
		expectURI(t, "file:///C:/workspace/bad%5Cpath", "file:///C:/workspace", "file:///C:/workspace/bad%5Cpath")
		expectURI(t, "file:///short", "file:///short/deeper", "/short")
		expectURI(t, "file:///", "file:///C:/workspace", "/")
	})
	t.Run("keeps a non-file URI verbatim", func(t *testing.T) {
		expectURI(t, "untitled:Untitled-1", wsURI, "untitled:Untitled-1")
		expectURI(t, "jdt://contents/Foo.class", wsURI, "jdt://contents/Foo.class")
	})
	t.Run("keeps a malformed file: URI verbatim when it cannot be parsed to a path", func(t *testing.T) {
		expectURI(t, "file:///bad%2Fpath", wsURI, "file:///bad%2Fpath")
		expectURI(t, "file:///bad%00path", wsURI, "file:///bad%00path")
	})
	t.Run("decodes percent-encoded and normalizes dot segments", func(t *testing.T) {
		expectURI(t, "file:///home/u/proj/a%20b/../c.ts", wsURI, "c.ts")
		expectURI(t, "file://localhost/home/u/proj/a.ts", wsURI, "a.ts")
	})
}

func TestFormatLocations(t *testing.T) {
	a := fileURI(ws + "/a.ts")
	if got := FormatLocations(nil, wsURI, DEFAULT_MAX_LOCATIONS, DEFAULT_MAX_RESULT_CHARS); got != "No results." {
		t.Fatal(got)
	}
	if got := FormatLocations([]lsp.LspLocation{loc(a, 0, 0), loc(a, 4, 2)}, wsURI, DEFAULT_MAX_LOCATIONS, DEFAULT_MAX_RESULT_CHARS); got != "a.ts:1:1\na.ts:5:3" {
		t.Fatal(got)
	}
	var many []lsp.LspLocation
	for i := 0; i < 5; i++ {
		many = append(many, loc(a, i, 0))
	}
	got := FormatLocations(many, wsURI, 2, DEFAULT_MAX_RESULT_CHARS)
	if !strings.Contains(got, "a.ts:1:1") || !strings.Contains(got, "3 more locations omitted (limit 2).") {
		t.Fatal(got)
	}
	if got := FormatLocations([]lsp.LspLocation{loc(a, 0, 0), loc(a, 1, 0)}, wsURI, 1, DEFAULT_MAX_RESULT_CHARS); !strings.Contains(got, "1 more location omitted (limit 1).") {
		t.Fatal(got)
	}
	huge := FormatLocations([]lsp.LspLocation{loc("custom:"+strings.Repeat("x", 1_000_000), 0, 0)}, wsURI, 1, 80)
	if len(utf16.Encode([]rune(huge))) != 80 || !strings.Contains(huge, "locations truncated") {
		t.Fatal(huge)
	}
	// Grouping keeps first-seen file order with each file's entries together.
	b := fileURI(ws + "/b.ts")
	if got := FormatLocations([]lsp.LspLocation{loc(a, 0, 0), loc(b, 1, 0), loc(a, 2, 0)}, wsURI, 10, DEFAULT_MAX_RESULT_CHARS); got != "a.ts:1:1\na.ts:3:1\nb.ts:2:1" {
		t.Fatal(got)
	}
}

func TestFormatHover(t *testing.T) {
	if got := FormatHover(nil, DEFAULT_MAX_RESULT_CHARS); got != "No hover information." {
		t.Fatal(got)
	}
	if got := FormatHover(&lsp.LspHover{Contents: "```ts\nx: number\n```"}, DEFAULT_MAX_RESULT_CHARS); got != "```ts\nx: number\n```" {
		t.Fatal(got)
	}
	got := FormatHover(&lsp.LspHover{Contents: strings.Repeat("a", 100)}, 60)
	if len(utf16.Encode([]rune(got))) != 60 || !strings.Contains(got, "hover truncated (limit 60 characters).") {
		t.Fatal(got)
	}
	if got := FormatHover(&lsp.LspHover{Contents: strings.Repeat("a", 100)}, 10); len(utf16.Encode([]rune(got))) != 10 {
		t.Fatal(got)
	}
}

func TestPresentLspCall(t *testing.T) {
	view := PresentLspCall(LspToolArgs{Operation: "findReferences", FilePath: "a.ts", Line: 3, Character: 7})
	want := tools.GenericCallView{Kind: tools.KindSearch, Title: "LSP findReferences a.ts:3:7", Locations: []tools.FileLocation{{Path: "a.ts", Line: 3}}}
	if view.Title != want.Title || view.Kind != want.Kind || len(view.Locations) != 1 || view.Locations[0] != want.Locations[0] {
		t.Fatalf("%+v", view)
	}
}
