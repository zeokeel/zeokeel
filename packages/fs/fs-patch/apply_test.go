// Port of DSH packages/fs/fs-patch/tests/apply.spec.ts (text fixtures adapted
// from OpenAI Codex rust-v0.158.0; Apache-2.0, see LICENSE).

package fspatch

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func update(t *testing.T, body ...string) []*PatchHunk {
	t.Helper()
	input := strings.Join(append(append([]string{"*** Begin Patch", "*** Update File: a"}, body...), "*** End Patch"), "\n")
	operations, err := ParsePatch(input)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(operations) != 1 || operations[0].Kind != KindUpdate {
		t.Fatal("Expected one parsed update")
	}
	return operations[0].Hunks
}

func mustJSON(v any) string {
	out, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(out)
}

func TestApplyHunksSuccess(t *testing.T) {
	cases := []struct {
		name, before string
		body         []string
		after        string
	}{
		{"multiple hunks search the original text", "foo\nbar\nbaz\nqux\n", []string{"@@", " foo", "-bar", "+BAR", "@@", " baz", "-qux", "+QUX"}, "foo\nBAR\nbaz\nQUX\n"},
		{"interleaved replacements and an EOF addition", "a\nb\nc\nd\ne\nf\n", []string{"@@", " a", "-b", "+B", "@@", " c", " d", "-e", "+E", "@@", " f", "+g", "*** End of File"}, "a\nB\nc\nd\nE\nf\ng\n"},
		{"an append precedes a removal in patch order", "line1\nline2\nline3\n", []string{"@@", "+after-context", "+second-line", "@@", " line1", "-line2", "-line3", "+line2-replacement"}, "line1\nline2-replacement\nafter-context\nsecond-line\n"},
		{"ASCII patch matches Unicode dashes", "import asyncio  # local import – avoids top‑level dep\n", []string{"-import asyncio  # local import - avoids top-level dep", "+import asyncio  # HELLO"}, "import asyncio  # HELLO\n"},
		{"first line replacement", "foo\nbar\nbaz\n", []string{"-foo", "+FOO", " bar"}, "FOO\nbar\nbaz\n"},
		{"last line replacement", "foo\nbar\nbaz\n", []string{" foo", " bar", "-baz", "+BAZ"}, "foo\nbar\nBAZ\n"},
		{"pure insertion with an EOF marker", "foo\nbar\nbaz\n", []string{"+quux", "*** End of File"}, "foo\nbar\nbaz\nquux\n"},
		{"exact sequence", "foo\nbar\nbaz\n", []string{"-bar", "-baz", "+done"}, "foo\ndone\n"},
		{"trailing whitespace is ignored on both sides", "foo   \nbar\t\t\n", []string{"-foo\t", "-bar ", "+done"}, "done\n"},
		{"leading and trailing whitespace is ignored", "    foo   \n   bar\t\n", []string{"- foo", "-bar", "+done"}, "done\n"},
		{"exact match wins over an earlier trimmed match", "x \nx\n", []string{"-x", "+X"}, "x \nX\n"},
		{"trailing-only match wins over an earlier fully trimmed match", " x\nx \n", []string{"-x", "+X"}, " x\nX\n"},
		{"trimmed match wins over an earlier punctuation match", "x–y\n x-y \n", []string{"-x-y", "+X"}, "x–y\nX\n"},
		{"each hunk takes the first remaining repeated sequence", "x\nx\nx\n", []string{"-x", "+first", "@@", "-x", "+second"}, "first\nsecond\nx\n"},
		{"anchors advance beyond the matching line", "fn a\nx\nfn b\nx\n", []string{"@@ fn b", "-x", "+X"}, "fn a\nx\nfn b\nX\n"},
		{"repeated anchors use the advancing cursor", "fn\nx\nfn\nx\n", []string{"@@ fn", "-x", "+first", "@@ fn", "-x", "+second"}, "fn\nfirst\nfn\nsecond\n"},
		{"anchors also use punctuation tolerance", "fn “a”\nx\n", []string{`@@ fn "a"`, "-x", "+X"}, "fn “a”\nX\n"},
		{"empty-file insertion", "", []string{"+hello"}, "hello\n"},
		{"insertion after an unterminated final line", "hello", []string{"+world"}, "hello\nworld\n"},
		{"insertion before the final empty source line", "hello\n\n", []string{"+world"}, "hello\nworld\n"},
		{"insertion into a one-newline file", "\n", []string{"+hello"}, "hello\n"},
		{"anchored pure insertion still appends at EOF", "fn\nx\ny\n", []string{"@@ fn", "+last"}, "fn\nx\ny\nlast\n"},
		{"multiple pure insertions retain patch order", "x\n", []string{"+first", "@@", "+second"}, "x\nfirst\nsecond\n"},
		{"pure deletion retains surrounding lines", "a\nb\nc\n", []string{"-b"}, "a\nc\n"},
		{"deletion to empty text", "a\n", []string{"-a"}, ""},
		{"replacement adds a missing final newline", "a", []string{"-a", "+b"}, "b\n"},
		{"EOF prefers the tail over an earlier exact match", "x\nx \n", []string{"-x", "+X", "*** End of File"}, "x\nX\n"},
		{"EOF may search before the sequential cursor", "x\n", []string{"@@ x", "-x", "+X", "*** End of File"}, "X\n"},
		{"overlapping EOF hunks retain upstream replacement order", "x\n", []string{"-x", "+first", "@@", "-x", "+second", "*** End of File"}, "first\n"},
		{"trailing empty context retries without both sentinels", "a\n", []string{"-a", "+b", ""}, "b\n"},
		{"trailing empty old line can retry without trimming the insertion", "a\n", []string{"-a", "-", "+b"}, "b\n"},
		{"empty retry pattern matches the cursor", "", []string{"-", "+b"}, "b\n"},
		{"empty retry after an anchor matches its cursor", "a\n", []string{"@@ a", "-", "+b"}, "a\nb\n"},
		{"explicit context is replaced from patch text in NormalizeToLf", "  context\r\nold\n", []string{" context", "-old", "+new"}, "context\nnew\n"},
		{"CRLF input retains CR on untouched lines", "a\r\nb\r\n", []string{"-a", "+A"}, "A\nb\r\n"},
		{"appending does not normalize existing CRLF", "a\r\n", []string{"+b"}, "a\r\nb\n"},
		{"lone CR remains an ordinary character", "a\rb\n", []string{"-a\rb", "+c"}, "c\n"},
		{"non-ASCII content survives unchanged", "你好🙂\n", []string{" 你好🙂", "+é"}, "你好🙂\né\n"},
		{"long interior whitespace survives all failed earlier candidates", strings.Repeat(" ", 32_000) + "x–y\n", []string{"-x-y", "+done"}, "done\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			hunks := update(t, c.body...)
			original := mustJSON(hunks)
			result := ApplyHunks(c.before, hunks)
			if !result.OK || result.After != c.after {
				t.Fatalf("got %+v, want after %q", result, c.after)
			}
			if mustJSON(result) != `{"ok":true,"after":`+mustJSON(c.after)+`}` {
				t.Fatalf("json %s", mustJSON(result))
			}
			if mustJSON(hunks) != original {
				t.Fatal("hunks mutated")
			}
		})
	}
}

func TestApplyHunksPunctuation(t *testing.T) {
	groups := map[string]string{"‐‑‒–—―−": "-", "‘’‚‛": "'", "“”„‟": `"`, "            　": " "}
	for chars, ascii := range groups {
		for _, character := range chars {
			c := string(character)
			if r := ApplyHunks("a"+c+"b\n", update(t, "-a"+ascii+"b", "+done")); !r.OK || r.After != "done\n" {
				t.Fatalf("%q source: %+v", c, r)
			}
			if r := ApplyHunks("a"+ascii+"b\n", update(t, "-a"+c+"b", "+done")); !r.OK || r.After != "done\n" {
				t.Fatalf("%q patch: %+v", c, r)
			}
		}
	}
	for _, space := range []string{"\u0085", " ", " ", "　"} {
		if r := ApplyHunks(space+"x"+space+"\n", update(t, "-x", "+done")); !r.OK || r.After != "done\n" {
			t.Fatalf("trim %q: %+v", space, r)
		}
	}
}

func TestApplyHunksFailure(t *testing.T) {
	cases := []struct {
		name, before string
		body         []string
		failure      HunkApplyFailure
	}{
		{"pattern longer than the file", "one\n", []string{"-too", "-many", "-lines"}, HunkApplyFailure{3, StageOldLines, 0, []string{"too", "many", "lines"}}},
		{"anchor not found", "a\n", []string{"@@ missing", "-a", "+b"}, HunkApplyFailure{3, StageContext, 0, []string{"missing"}}},
		{"old content not found after an anchor", "fn\na\n", []string{"@@ fn", "-missing", "+b"}, HunkApplyFailure{3, StageOldLines, 1, []string{"missing"}}},
		{"later context exists only before the previous hunk", "fn\na\n", []string{"-a", "+b", "@@ fn", "+c"}, HunkApplyFailure{5, StageContext, 2, []string{"fn"}}},
		{"later old lines exist only before the previous hunk", "a\nb\n", []string{"-b", "+B", "@@", "-a", "+A"}, HunkApplyFailure{5, StageOldLines, 2, []string{"a"}}},
		{"inserted text is not a later search candidate", "a\n", []string{"-a", "+b", "@@", "-b", "+c"}, HunkApplyFailure{5, StageOldLines, 1, []string{"b"}}},
		{"EOF does not fall back to an earlier match", "x\ny\n", []string{"-x", "+X", "*** End of File"}, HunkApplyFailure{3, StageOldLines, 0, []string{"x"}}},
		{"failed sentinel retry reports the original pattern", "a\n", []string{"-missing", "-", "+b", "+"}, HunkApplyFailure{3, StageOldLines, 0, []string{"missing", ""}}},
		{"BOM is not Rust whitespace", "\uFEFFa\n", []string{"-a", "+b"}, HunkApplyFailure{3, StageOldLines, 0, []string{"a"}}},
		{"combining marks are not Unicode-normalized", "é\n", []string{"-é", "+b"}, HunkApplyFailure{3, StageOldLines, 0, []string{"é"}}},
		{"interior EN QUAD is outside the punctuation mapping", "a b\n", []string{"-a b", "+b"}, HunkApplyFailure{3, StageOldLines, 0, []string{"a b"}}},
		{"lone CR does not split source lines", "a\rb", []string{"-a", "-b", "+c"}, HunkApplyFailure{3, StageOldLines, 0, []string{"a", "b"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			hunks := update(t, c.body...)
			original := mustJSON(hunks)
			result := ApplyHunks(c.before, hunks)
			if result.OK || !reflect.DeepEqual(*result.Failure, c.failure) {
				t.Fatalf("got %+v, want %+v", result.Failure, c.failure)
			}
			if mustJSON(hunks) != original {
				t.Fatal("hunks mutated")
			}
		})
	}
}

func TestApplyHunksEmptyList(t *testing.T) {
	for _, c := range [][2]string{{"", ""}, {"a", "a\n"}, {"a\n", "a\n"}, {"a\n\n", "a\n"}} {
		if r := ApplyHunks(c[0], nil); !r.OK || r.After != c[1] {
			t.Fatalf("%q: %+v", c[0], r)
		}
	}
}

func TestFailurePatternIndependent(t *testing.T) {
	hunks := update(t, "-missing", "+replacement")
	result := ApplyHunks("other\n", hunks)
	if result.OK {
		t.Fatal("Expected failure")
	}
	result.Failure.Pattern = append(result.Failure.Pattern, "caller annotation")
	result.Failure.Pattern[0] = "changed"
	if !reflect.DeepEqual(hunks[0].OldLines, []string{"missing"}) {
		t.Fatal(hunks[0].OldLines)
	}
	if mustJSON(result) != `{"ok":false,"failure":{"hunkLineNumber":3,"stage":"oldLines","searchStart":0,"pattern":["changed","caller annotation"]}}` {
		t.Fatal(mustJSON(result))
	}
}
