// Port of the conversion cases DSH packages/web/tool-web/tests/tool-web.spec.ts
// asserts byte for byte (the `fetch formatting` block), plus the lexical-depth
// preflight its robustness cases cover.
//
// The markdown goldens in testdata/turndown.json are produced by
// tools/dshgolden/tool-web-turndown.mjs from the published turndown and
// @joplin/turndown-plugin-gfm packages with the exact configuration
// fetch.ts uses, so a divergence in either direction fails here.

package toolweb

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

type turndownGolden struct {
	TurndownVersion string `json:"turndownVersion"`
	GFMVersion      string `json:"gfmVersion"`
	Cases           []struct {
		HTML     string `json:"html"`
		Markdown string `json:"markdown"`
	} `json:"cases"`
}

// TestTurndownGolden converts every recorded fragment and compares it with the
// published converter's output.
func TestTurndownGolden(t *testing.T) {
	raw, err := os.ReadFile("testdata/turndown.json")
	if err != nil {
		t.Fatal(err)
	}
	var golden turndownGolden
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	if len(golden.Cases) == 0 {
		t.Fatal("the turndown golden has no cases; run tools/dshgolden/tool-web-turndown.mjs")
	}
	for index, testCase := range golden.Cases {
		got, err := convertHTML(testCase.HTML)
		if err != nil {
			t.Errorf("case %d (%q): conversion failed: %v", index, testCase.HTML, err)
			continue
		}
		if got != testCase.Markdown {
			t.Errorf("case %d\n in: %q\nwant: %q\n got: %q", index, testCase.HTML, testCase.Markdown, got)
		}
	}
}

// TestConversionDropsActiveAndHiddenContent is DSH "converts html via turndown
// and drops active or hidden content".
func TestConversionDropsActiveAndHiddenContent(t *testing.T) {
	input := `<style>.x{}</style><script>bad()</script><noscript>ns</noscript><template>template</template>` +
		`<iframe>frame</iframe><object>object</object><embed src="hidden"><p hidden>hidden</p>` +
		`<p aria-hidden="true">aria</p><p style="display: none !important">display</p>` +
		`<p style="visibility:collapse">visibility</p><input type="hidden" value="secret">` +
		`<p style="color red">Tom &amp; Jerry &copy; R&eacute;sum&eacute;</p><a href="https://a.test">link</a>`
	want := "Tom & Jerry © Résumé\n\n[link](https://a.test)"
	if got, err := convertHTML(input); err != nil || got != want {
		t.Fatalf("got %q (err %v), want %q", got, err, want)
	}
}

// TestPreflightRejectsDeepNesting is DSH "omits deeply nested html without
// attempting conversion".
func TestPreflightRejectsDeepNesting(t *testing.T) {
	depth := 20_000
	pathological := strings.Repeat("<div>", depth) + "x" + strings.Repeat("</div>", depth)
	if !exceedsConversionDepth(pathological) {
		t.Fatal("deep nesting was not detected")
	}
	started := time.Now()
	rendered := renderBody(webFetchBody("html", pathological), 1_000_000)
	if rendered.Text != htmlOmittedNotice {
		t.Fatalf("rendered = %q", rendered.Text)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("preflight took %s", elapsed)
	}
}

// TestPreflightCannotBeHiddenByCommentsOrMismatchedTags is DSH "comments and
// mismatched closing tags cannot hide deep nesting from the preflight".
func TestPreflightCannotBeHiddenByCommentsOrMismatchedTags(t *testing.T) {
	for _, pathological := range []string{
		strings.Repeat("<div><!-- </div> --></span>", 600) + "x",
		strings.Repeat("<div><!-->", 600) + "x",
	} {
		if got := renderBody(webFetchBody("html", pathological), 1_000_000); got.Text != htmlOmittedNotice {
			t.Fatalf("rendered = %q for %q", got.Text, pathological[:40])
		}
	}
}

// TestPreflightAcceptsOrdinaryMarkup is DSH "the preflight accepts ordinary
// closed, void, self-closing, quoted, and raw-text markup".
func TestPreflightAcceptsOrdinaryMarkup(t *testing.T) {
	paragraphs := strings.Repeat(`<p title='>'>x<br   ><img src="x"><input/></p>`, 600)
	script := "<script>const invalid = '</scriptx>'; const template = '" + strings.Repeat("<div>", 600) + "'</script >"
	if got, err := convertHTML(`<!doctype html><?pi><1bad>` + paragraphs + script); err != nil || strings.Contains(got, "<p") {
		t.Fatalf("rendered = %q (err %v)", got, err)
	}
	for input, want := range map[string]string{
		"plain text":                        "plain text",
		"<p>x</p><!-- unfinished":           "x",
		"<script>unclosed":                  "",
		"<script>closed by slash</script/>": "",
		"<script>closed at end</script":     "",
	} {
		if got, err := convertHTML(input); err != nil || got != want {
			t.Fatalf("convertHTML(%q) = %q (err %v), want %q", input, got, err, want)
		}
	}
}

// TestMalformedInputScansInBoundedTime is DSH "scans malformed unterminated tags
// in bounded time".
func TestMalformedInputScansInBoundedTime(t *testing.T) {
	malformed := strings.Repeat("<a", 100_000)
	started := time.Now()
	rendered := renderBody(webFetchBody("html", malformed), 200_000)
	if len(rendered.Text) > 200_000 {
		t.Fatalf("rendered %d bytes", len(rendered.Text))
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("conversion took %s", elapsed)
	}
}

// TestTableCellsIgnoreColspan is DSH "does not expand numeric colspan
// attributes into unbounded output".
func TestTableCellsIgnoreColspan(t *testing.T) {
	table := `<table><thead><tr><th colspan="1000000">A</th></tr></thead><tbody><tr><td>B</td></tr></tbody></table>`
	if got, err := convertHTML(table); err != nil || got != "| A   |\n| --- |\n| B   |" {
		t.Fatalf("got %q (err %v)", got, err)
	}
}

// TestTableAlignmentAndPipes covers the alignment markers and pipe escaping the
// package rules add over GFM's own table rules.
func TestTableAlignmentAndPipes(t *testing.T) {
	input := `<table><thead><tr><th align="left">L</th><th align="right">R</th><th style="text-align:center">C</th></tr></thead>` +
		`<tbody><tr><td>1</td><td>a|b</td><td>3</td></tr></tbody></table>`
	want := "| L   | R   | C   |\n| :--- | ---: | :---: |\n| 1   | a\\|b | 3   |"
	if got, err := convertHTML(input); err != nil || got != want {
		t.Fatalf("got %q (err %v), want %q", got, err, want)
	}
}
