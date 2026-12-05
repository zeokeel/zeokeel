// Go-only golden: the `web` app's help is DSH's, byte for byte.
//
// testdata/dsh/web-help.txt is the stdout of `dsh web --help` from the
// published DSH CLI (captured 2026-12-04; see testdata/dsh/README.md). WebHelp
// is that text under the ZeoKeel product name: DSH spells this profile
// `dsh --profile web` and ZeoKeel's launcher spells it `zeokeel web`, so the
// Usage line and the seven Examples lines carry the name and the padding that
// follows it. Nothing else may differ — option order, wording, wrap points,
// continuation indent, blank lines, and the trailing blank line are DSH's.

package webapp

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

const (
	dshWebHelpGolden = "../../../testdata/dsh/web-help.txt"
	// The two names for the same profile.
	dshWebCommand     = "dsh --profile web"
	zeokeelWebCommand = "zeokeel web"
	// dshExamplesColumn is the zero-based column DSH starts every Examples
	// description at. ZeoKeel keeps it, so the padding after the shorter
	// command name is recomputed.
	dshExamplesColumn = 45
)

func TestWebHelpMatchesTheRecordedDSHText(t *testing.T) {
	golden := readGolden(t, dshWebHelpGolden)
	if want, got := rewriteWebHelp(golden), WebHelp; want != got {
		t.Fatalf("`zeokeel web --help` is not DSH's text for the ZeoKeel name:\n%s",
			lineDiff("dsh web --help", "zeokeel web --help", want, got))
	}

	// The rewrite may only rename the command and re-pad around it: every line
	// has to read exactly like DSH's once whitespace is squeezed.
	goldenLines := strings.Split(golden, "\n")
	helpLines := strings.Split(WebHelp, "\n")
	if len(goldenLines) != len(helpLines) {
		t.Fatalf("line count: DSH %d, WebHelp %d", len(goldenLines), len(helpLines))
	}
	changed := 0
	for i := range goldenLines {
		if goldenLines[i] != helpLines[i] {
			changed++
		}
		want := squeezeSpace(strings.ReplaceAll(goldenLines[i], dshWebCommand, zeokeelWebCommand))
		if got := squeezeSpace(helpLines[i]); got != want {
			t.Fatalf("line %d is not DSH's text with another command name:\n DSH: %q\n got: %q", i+1, want, got)
		}
	}
	// The recorded deviation, in full: the Usage line plus the six example
	// commands (two of which wrap onto a second, description-only line).
	if changed != 7 {
		t.Fatalf("the command name may only change 7 lines (Usage + 6 Examples), got %d", changed)
	}
}

// rewriteWebHelp renders the recorded DSH help for the ZeoKeel command name:
// the Usage line and each Examples command are renamed, and the padding after
// the name is recomputed so every description keeps DSH's column.
func rewriteWebHelp(dshHelp string) string {
	lines := strings.Split(dshHelp, "\n")
	for i, line := range lines {
		if !strings.Contains(line, dshWebCommand) {
			continue
		}
		term, description, ok := cutAtColumn(line, dshExamplesColumn)
		if !ok {
			// The Usage line: no description column to preserve.
			lines[i] = strings.ReplaceAll(line, dshWebCommand, zeokeelWebCommand)
			continue
		}
		term = strings.ReplaceAll(term, dshWebCommand, zeokeelWebCommand)
		lines[i] = term + strings.Repeat(" ", dshExamplesColumn-len(term)) + description
	}
	return strings.Join(lines, "\n")
}

// cutAtColumn splits line into the padded term and the description that starts
// at column col. It reports false when no column padding precedes col.
func cutAtColumn(line string, col int) (term, description string, ok bool) {
	if len(line) <= col || line[col] == ' ' || line[col-1] != ' ' {
		return "", "", false
	}
	return strings.TrimRight(line[:col], " "), line[col:], true
}

// squeezeSpace collapses every whitespace run so lines that differ only in
// padding compare equal.
func squeezeSpace(line string) string { return strings.Join(strings.Fields(line), " ") }

func readGolden(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v", path, err)
	}
	return string(data)
}

// lineDiff names the first line that differs and shows its neighbourhood.
func lineDiff(wantName, gotName, want, got string) string {
	wantLines, gotLines := strings.Split(want, "\n"), strings.Split(got, "\n")
	at := 0
	for at < len(wantLines) && at < len(gotLines) && wantLines[at] == gotLines[at] {
		at++
	}
	var b strings.Builder
	fmt.Fprintf(&b, "first difference at line %d (want %d lines, got %d)\n", at+1, len(wantLines), len(gotLines))
	for i := at; i < len(wantLines) && i < at+3; i++ {
		fmt.Fprintf(&b, " %s %d| %q\n", wantName, i+1, wantLines[i])
	}
	for i := at; i < len(gotLines) && i < at+3; i++ {
		fmt.Fprintf(&b, " %s %d| %q\n", gotName, i+1, gotLines[i])
	}
	return b.String()
}
