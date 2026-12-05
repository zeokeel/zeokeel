// Go-only goldens: the launcher's help texts are DSH's, byte for byte.
//
// testdata/dsh/root-help.txt and testdata/dsh/plugin-help.txt are the stdout of
// `dsh --help` and `dsh plugin --help` from the published DSH CLI (captured
// 2026-12-04; see testdata/dsh/README.md). Each test renders the DSH text for
// this product and compares byte for byte:
//
//   - `zeokeel --help` is DSH's text with the product renamed. The rename makes
//     two blocks longer (`zeokeel` for `dsh`, `$ZEOKEEL_HOME` for `$DSH_HOME`),
//     so commander's 80-column formatter breaks them one word earlier; the test
//     re-wraps them with the same greedy rule instead of trusting hand-typed
//     breaks. The one semantic deviation is the `plugin` command (PARITY 偏差
//     6): DSH forwards to pnpm, so its second usage line and last example name
//     pnpm, while ZeoKeel manages a profile's rows itself.
//   - `zeokeel plugin --help` keeps DSH's Usage/Arguments/Options skeleton,
//     blank lines, columns, and option texts; only the description and the
//     `args` help block are ZeoKeel's own, because the command does something
//     else. Those two blocks are listed as deviations with DSH's text verbatim,
//     so nothing else in the file can drift silently.

package cli

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/bundle/web-app"
)

const (
	dshRootHelpGoldenPath   = "../../testdata/dsh/root-help.txt"
	dshPluginHelpGoldenPath = "../../testdata/dsh/plugin-help.txt"

	// commander's help width and the description columns the launcher uses.
	helpWidth      = 80
	optionColumn   = 33
	examplesColumn = 44
)

// optionLine matches a term, its padding, and the description that follows.
var optionLine = regexp.MustCompile(`^( {2}\S.*?)( {2,})(\S.*)$`)

func TestRootHelpMatchesTheRecordedDSHText(t *testing.T) {
	golden := readHelpGolden(t, dshRootHelpGoldenPath)
	if want, got := dshRootHelpForZeokeel(golden), rootHelpText; want != got {
		t.Fatalf("`zeokeel --help` is not DSH's text for this product:\n%s",
			helpLineDiff("dsh --help", "zeokeel --help", want, got))
	}
}

// helpDeviation is one recorded difference between DSH's help and ours.
type helpDeviation struct {
	why string
	dsh string
	our string
}

// dshRootHelpForZeokeel renders the recorded DSH launcher help for this
// product: the rename (`zeokeel`, `$ZEOKEEL_HOME`), commander's 80-column
// re-wrap of the two blocks the longer names push past the margin, and the
// `plugin` command's one semantic deviation.
func dshRootHelpForZeokeel(dshHelp string) string {
	text := strings.ReplaceAll(dshHelp, "$DSH_HOME", "$ZEOKEEL_HOME")
	text = strings.ReplaceAll(text, "dsh", "zeokeel")
	lines := strings.Split(text, "\n")

	// The program description grew past 80 columns: `zeokeel` is six
	// characters longer than `dsh`.
	lines = rewrapFirstParagraph(lines, helpWidth)
	// `$ZEOKEEL_HOME` is seven characters longer than `$DSH_HOME`, so the
	// `--profile` help no longer fits on one line either.
	lines = rewrapOptionHelps(lines, optionColumn, helpWidth)
	text = strings.Join(lines, "\n")

	// 偏差 6: `zeokeel plugin` lists, enables, disables, and configures a
	// profile's rows instead of forwarding to pnpm.
	text = strings.ReplaceAll(text, "<pnpm-args...>", "<plugin-args...>")
	text = strings.ReplaceAll(text,
		"  zeokeel plugin --profile tui add <package>    install a plugin into the tui profile",
		"  zeokeel plugin --profile web list         list, enable, disable, or configure a profile's rows")

	// The Examples block keeps DSH's description column; the rename left the
	// old padding behind.
	return realignExamples(text, examplesColumn)
}

func TestPluginHelpKeepsDSHsSkeleton(t *testing.T) {
	golden := readHelpGolden(t, dshPluginHelpGoldenPath)
	renamed := strings.ReplaceAll(golden, "dsh", "zeokeel")

	deviations := []helpDeviation{
		{
			why: "偏差 6: the command manages a profile's rows; it does not forward to pnpm",
			dsh: "manage a profile's plugins by forwarding the remaining arguments to pnpm in the\nprofile directory",
			our: "manage a profile's plugins: compiled-in rows can be listed, enabled, disabled,\nand configured from the command line",
		},
		{
			why: "偏差 6: `args` is the row-management command and its arguments, not pnpm argv",
			dsh: "  args              pnpm arguments, forwarded verbatim (add <pkg>, remove <pkg>,\n                    why <pkg>, ...)",
			our: "  args              plugin command and its arguments (list, enable <entry-id>,\n                    disable <entry-id>, config <entry-id> [json])",
		},
	}
	want := renamed
	for _, deviation := range deviations {
		if deviation.dsh == deviation.our {
			t.Fatalf("this is no longer a difference (%s): delete the entry and align the text", deviation.why)
		}
		if count := strings.Count(want, deviation.dsh); count != 1 {
			t.Fatalf("DSH's block appears %d times, not once (%s): %q", count, deviation.why, deviation.dsh)
		}
		want = strings.Replace(want, deviation.dsh, deviation.our, 1)
	}
	if want != pluginHelpText {
		t.Fatalf("`zeokeel plugin --help` drifted outside its recorded deviations:\n%s",
			helpLineDiff("dsh plugin --help", "zeokeel plugin --help", want, pluginHelpText))
	}
}

func TestWebHelpIsPrintedByteForByte(t *testing.T) {
	var out, errOut strings.Builder
	if code := Run([]string{"web", "--help"}, &out, &errOut, nil); code != 0 || out.String() != webapp.WebHelp {
		t.Fatalf("`zeokeel web --help` (%d): stdout %q, stderr %q", code, out.String(), errOut.String())
	}
	// `--patch` is the launcher's own overlay flag: still accepted and still
	// stripped before the app parses its flags, but absent from the app's help
	// because DSH's web command table has no such option.
	out.Reset()
	errOut.Reset()
	if code := Run([]string{"web", "--patch", "./extra.yml", "--help"}, &out, &errOut, nil); code != 0 || out.String() != webapp.WebHelp {
		t.Fatalf("`zeokeel web --patch <file> --help` (%d): stdout %q, stderr %q", code, out.String(), errOut.String())
	}
	if strings.Contains(webapp.WebHelp, "--patch") {
		t.Fatal("the web help lists the launcher's --patch; DSH's web command table has no such option")
	}
}

// rewrapFirstParagraph re-wraps the help paragraph that follows the usage block
// at the given width, the way commander does for the program description.
func rewrapFirstParagraph(lines []string, limit int) []string {
	from := 0
	for from < len(lines) && lines[from] != "" {
		from++
	}
	from++
	to := from
	for to < len(lines) && lines[to] != "" {
		to++
	}
	if from >= to {
		return lines
	}
	paragraph := strings.Join(trimmed(lines[from:to]), " ")
	out := append([]string{}, lines[:from]...)
	out = append(out, wrapWords(paragraph, limit)...)
	return append(out, lines[to:]...)
}

// rewrapOptionHelps joins each option's help and re-wraps it at limit columns,
// keeping the option column. Only the Options section is touched: its options
// carry their help on the term line and continue at the option column.
func rewrapOptionHelps(lines []string, column, limit int) []string {
	from := indexOf(lines, "Options:")
	if from < 0 {
		return lines
	}
	to := from + 1
	for to < len(lines) && lines[to] != "" {
		to++
	}
	indent := strings.Repeat(" ", column)
	out := append([]string{}, lines[:from+1]...)
	for i := from + 1; i < to; i++ {
		line := lines[i]
		match := optionLine.FindStringSubmatch(line)
		if match == nil || strings.HasPrefix(line, indent) {
			out = append(out, line)
			continue
		}
		help := match[3]
		for i+1 < to && strings.HasPrefix(lines[i+1], indent) {
			i++
			help += " " + strings.TrimSpace(lines[i])
		}
		term := match[1]
		wrapped := wrapWords(help, limit-column)
		out = append(out, term+strings.Repeat(" ", column-len(term))+wrapped[0])
		for _, extra := range wrapped[1:] {
			out = append(out, indent+extra)
		}
	}
	return append(out, lines[to:]...)
}

// wrapWords greedily fills lines of at most limit columns, breaking on spaces.
func wrapWords(text string, limit int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(text) {
		candidate := word
		if line != "" {
			candidate = line + " " + word
		}
		if line != "" && len([]rune(candidate)) > limit {
			lines = append(lines, line)
			line = word
			continue
		}
		line = candidate
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

// realignExamples re-pads each example command so its description starts at
// column, leaving DSH's description-only break lines and the examples without a
// description alone.
func realignExamples(text string, column int) string {
	lines := strings.Split(text, "\n")
	at := indexOf(lines, "Examples:")
	if at < 0 {
		return text
	}
	for i := at + 1; i < len(lines); i++ {
		line := lines[i]
		if strings.HasPrefix(line, strings.Repeat(" ", column)) {
			continue
		}
		match := optionLine.FindStringSubmatch(line)
		if match == nil || len(match[1]) >= column {
			continue
		}
		lines[i] = match[1] + strings.Repeat(" ", column-len(match[1])) + match[3]
	}
	return strings.Join(lines, "\n")
}

func trimmed(lines []string) []string {
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = strings.TrimSpace(line)
	}
	return out
}

func indexOf(lines []string, want string) int {
	for i, line := range lines {
		if line == want {
			return i
		}
	}
	return -1
}

func readHelpGolden(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v", path, err)
	}
	return string(data)
}

// helpLineDiff names the first line that differs and shows its neighbourhood.
func helpLineDiff(wantName, gotName, want, got string) string {
	wantLines, gotLines := strings.Split(want, "\n"), strings.Split(got, "\n")
	at := 0
	for at < len(wantLines) && at < len(gotLines) && wantLines[at] == gotLines[at] {
		at++
	}
	var b strings.Builder
	fmt.Fprintf(&b, "first difference at line %d (want %d lines, got %d)\n", at+1, len(wantLines), len(gotLines))
	for i := at; i < len(wantLines) && i < at+4; i++ {
		fmt.Fprintf(&b, " %s %d| %q\n", wantName, i+1, wantLines[i])
	}
	for i := at; i < len(gotLines) && i < at+4; i++ {
		fmt.Fprintf(&b, " %s %d| %q\n", gotName, i+1, gotLines[i])
	}
	return b.String()
}
