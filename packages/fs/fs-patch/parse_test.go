// Port of DSH packages/fs/fs-patch/tests/parse.spec.ts (parser cases adapted
// from OpenAI Codex rust-v0.158.0; Apache-2.0, see LICENSE).

package fspatch

import (
	"errors"
	"strconv"
	"strings"
	"testing"
)

func patch(lines ...string) string {
	return strings.Join(append(append([]string{"*** Begin Patch"}, lines...), "*** End Patch"), "\n")
}

func mustParse(t *testing.T, input string) []*PatchOperation {
	t.Helper()
	operations, err := ParsePatch(input)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return operations
}

func expectJSON(t *testing.T, got any, want string) {
	t.Helper()
	if g := mustJSON(got); g != want {
		t.Fatalf("got  %s\nwant %s", g, want)
	}
}

func TestParseOrderAndMoves(t *testing.T) {
	operations := mustParse(t, patch(
		"*** Add File: dir/a.txt", "+hello", "+",
		"*** Update File: dir/a.txt", "*** Move to: dir/b.txt",
		"@@ hello", "-hello", "+hi", "+there", " same", "-same", "+same",
		"@@", " last", "+tail", "*** End of File",
		"*** Delete File: /tmp/obsolete",
		"*** Add File: dir/a.txt",
	))
	expectJSON(t, operations, `[{"kind":"add","path":"dir/a.txt","lineNumber":2,"content":"hello\n\n"},`+
		`{"kind":"update","path":"dir/a.txt","lineNumber":5,"moveTo":"dir/b.txt","hunks":[`+
		`{"lineNumber":7,"context":"hello","oldLines":["hello","same","same"],"newLines":["hi","there","same","same"],"isEndOfFile":false},`+
		`{"lineNumber":14,"oldLines":["last"],"newLines":["last","tail"],"isEndOfFile":true}]},`+
		`{"kind":"delete","path":"/tmp/obsolete","lineNumber":18},`+
		`{"kind":"add","path":"dir/a.txt","lineNumber":19,"content":""}]`)
}

func TestParseEmpty(t *testing.T) {
	expectJSON(t, mustParse(t, patch()), `[]`)
	expectJSON(t, mustParse(t, patch("*** Add File: empty")), `[{"kind":"add","path":"empty","lineNumber":2,"content":""}]`)
}

func TestParseHeredoc(t *testing.T) {
	for _, wrapper := range []string{"<<EOF", "<<'EOF'", `<<"EOF"`} {
		ops := mustParse(t, "\n"+wrapper+"\n"+patch("*** Add File: $(touch sentinel)", "+`literal` $HOME")+"\nEOF\n")
		expectJSON(t, ops, `[{"kind":"add","path":"$(touch sentinel)","lineNumber":4,"content":"`+"`literal`"+` $HOME\n"}]`)
	}
	expectJSON(t, mustParse(t, "<<EOF\n"+patch()+"\nanythingEOF"), `[]`)
}

func TestParseLineEndings(t *testing.T) {
	for _, nl := range []string{"\n", "\r\n", "\r\r\n"} {
		ops := mustParse(t, strings.ReplaceAll(patch("*** Add File: a", "+a", "+b"), "\n", nl))
		expectJSON(t, ops, `[{"kind":"add","path":"a","lineNumber":2,"content":"a\nb\n"}]`)
	}
}

func TestParseWhitespaceAndImplicitHunks(t *testing.T) {
	expectJSON(t, mustParse(t, patch("*** Update File: a", "-a\t ", "+b  ", "", " \t", "@@ anchor  ", "+c")),
		`[{"kind":"update","path":"a","lineNumber":2,"hunks":[{"lineNumber":3,"oldLines":["a\t ","","\t"],"newLines":["b  ","","\t"],"isEndOfFile":false},{"lineNumber":7,"context":"anchor","oldLines":[],"newLines":["c"],"isEndOfFile":false}]}]`)
	for _, line := range []string{"", " ", "+new", "-old"} {
		ops := mustParse(t, patch("*** Update File: a", line))
		if ops[0].Kind != KindUpdate || ops[0].Hunks[0].LineNumber != 3 {
			t.Fatalf("%q: %s", line, mustJSON(ops))
		}
	}
	context := []string{"*** Add File: b", "*** Delete File: c", "*** Update File: d", "*** End Patch", "*** Move to: e", "*** End of File", "@@", "*** Environment ID: e"}
	indented := []string{"*** Update File: a"}
	for _, line := range context {
		indented = append(indented, " "+line)
	}
	ops := mustParse(t, patch(indented...))
	if mustJSON(ops[0].Hunks[0].OldLines) != mustJSON(context) || mustJSON(ops[0].Hunks[0].NewLines) != mustJSON(context) {
		t.Fatal(mustJSON(ops))
	}
}

func TestParseTrimsHeaders(t *testing.T) {
	expectJSON(t, mustParse(t, "\u0085 \n *** Begin Patch \t\n *** Add File: ../a/./文件 \t\n+é é \t\n *** End Patch\u0085"),
		`[{"kind":"add","path":"../a/./文件","lineNumber":3,"content":"é é \t\n"}]`)
	for _, space := range []string{"\u0085", " ", " ", "　"} {
		content := space + "🙂\uFEFF" + space
		input := space + "*** Begin Patch" + space + "\n" + space + "*** Update File: a" + space + "\n*** Move to: b" + space + "\n@@ anchor\uFEFF" + space + "\n+" + content + "\n*** End Patch" + space
		ops := mustParse(t, input)
		h := ops[0].Hunks
		if ops[0].Path != "a" || *ops[0].MoveTo != "b" || len(h) != 1 || *h[0].Context != "anchor\uFEFF" || h[0].NewLines[0] != content || h[0].LineNumber != 4 {
			t.Fatalf("%q: %s", space, mustJSON(ops))
		}
	}
}

func TestParseLongWhitespace(t *testing.T) {
	content := strings.Repeat(" ", 32_000) + "x\t "
	ops := mustParse(t, patch("*** Add File: a", "+"+content, "*** Update File: b", "-"+content, "+"+content+"y"))
	if ops[0].Content != content+"\n" || ops[1].Hunks[0].OldLines[0] != content || ops[1].Hunks[0].NewLines[0] != content+"y" || ops[1].Hunks[0].LineNumber != 5 {
		t.Fatal("long whitespace")
	}
}

func TestParseEOFHandling(t *testing.T) {
	ops := mustParse(t, patch("*** Update File: a", "@@", "-a", "+b", "*** End of File", "", " \t", "@@ next", "+c", "*** End of File", "*** Delete File: b"))
	if len(ops) != 2 || !ops[0].Hunks[0].IsEndOfFile || *ops[0].Hunks[1].Context != "next" || !ops[0].Hunks[1].IsEndOfFile || ops[1].Path != "b" {
		t.Fatal(mustJSON(ops))
	}
	ops = mustParse(t, patch("*** Update File: a", "*** End of File", "+a"))
	if ops[0].Hunks[0].NewLines[0] != "a" || ops[0].Hunks[0].IsEndOfFile {
		t.Fatal(mustJSON(ops))
	}
	if ops := mustParse(t, "*** Begin Patch\n*** Update File: a\n+x\n \t*** End Patch \t\n"); len(ops) != 1 {
		t.Fatal("trimmed final marker")
	}
	expectJSON(t, mustParse(t, patch("*** End Patch", " \t")), `[]`)
}

func TestParseRejects(t *testing.T) {
	cases := []struct {
		input  string
		line   int
		reason string
	}{
		{"", 1, "Begin Patch"},
		{" \t\u0085\n　", 2, "Begin Patch"},
		{"not a patch", 1, "Begin Patch"},
		{"*** Begin Patch", 1, "End Patch"},
		{"*** Begin Patch\n*** Add File: a\n+x", 3, "End Patch"},
		{"\uFEFF*** Begin Patch\n*** End Patch", 1, "Begin Patch"},
		{"<<EOF\nbad\n*** End Patch\nEOF", 2, "Begin Patch"},
		{"<<EOF\n*** Begin Patch\nbad\nEOF", 3, "End Patch"},
		{"<<EOF\n*** Begin Patch\n*** End Patch\nSTOP", 1, "Begin Patch"},
		{"<<EOF\n*** End Patch\nEOF", 1, "Begin Patch"},
		{"apply_patch <<EOF\n*** Begin Patch\n*** End Patch\nEOF", 1, "Begin Patch"},
		{"--- a/file\n+++ b/file\n@@ -1 +1 @@\n-a\n+b", 1, "Begin Patch"},
		{patch(""), 2, "header"},
		{patch("*** Add File: "), 2, "header"},
		{patch("*** Unknown: a"), 2, "header"},
		{patch("*** Add File: a", "unprefixed"), 3, "header"},
		{patch("*** Delete File: a", "+content"), 3, "header"},
		{patch("*** Move to: b"), 2, "header"},
		{patch("*** Update File: a"), 2, "requires at least one hunk"},
		{patch("*** Update File: a", "*** Move to: b"), 2, "requires at least one hunk"},
		{patch("*** Update File: a", "*** Move to: b", "*** Move to: c"), 4, "context"},
		{patch("*** Update File: a", "@@", "*** Move to: b"), 4, "context"},
		{patch("*** Update File: a", "unprefixed"), 3, "context"},
		{patch("*** Update File: a", "@@"), 4, "must contain"},
		{patch("*** Update File: a", "@@", "@@ next"), 4, "must contain"},
		{patch("*** Update File: a", "@@", "*** End of File"), 4, "must contain"},
		{patch("*** Update File: a", "@@", "*** Add File: b"), 4, "must contain"},
		{patch("*** Update File: a", "*** Delete File: b"), 2, "requires at least one hunk"},
		{patch("*** Update File: a", "+a", "*** End of File", "+b"), 5, "Expected '@@'"},
		{patch("*** End Patch", "+later"), 3, "after"},
		{patch("*** Environment ID: env-1"), 2, "unsupported"},
		{patch("*** Environment ID:"), 2, "unsupported"},
		{patch("*** Add File: a", "*** Environment ID: env-1"), 3, "header"},
		{patch("*** Update File: a", "+a", "*** Environment ID: env-1"), 4, "context"},
	}
	for i, c := range cases {
		_, err := ParsePatch(c.input)
		var parseErr *PatchParseError
		if !errors.As(err, &parseErr) {
			t.Fatalf("%d: expected PatchParseError, got %v", i, err)
		}
		if parseErr.LineNumber != c.line || !strings.Contains(parseErr.Reason, c.reason) || !strings.Contains(parseErr.Error(), "line "+itoa(c.line)+":") {
			t.Fatalf("%d: got line %d %q", i, parseErr.LineNumber, parseErr.Reason)
		}
	}
	_, err := ParsePatch("\n \n<<'EOF'\n" + patch("*** Update File: a", "@@") + "\nEOF")
	var parseErr *PatchParseError
	if !errors.As(err, &parseErr) || parseErr.LineNumber != 7 {
		t.Fatalf("heredoc diagnostics: %v", err)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
