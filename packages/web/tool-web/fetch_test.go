// Port of the `fetch formatting` and `web_fetch presentation meta and result
// view` cases of DSH packages/web/tool-web/tests/tool-web.spec.ts.

package toolweb

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	web "github.com/zeokeel/zeokeel/packages/web/web"
)

const noCap = 1_000_000

// fetchHeader is the fixed header a rendered fetch starts with.
func fetchHeader(sourceURL string, status int) string {
	return "Fetched " + sourceURL + " (HTTP " + strconv.Itoa(status) + ")\n\n" + ExternalWebContentNotice + "\n\n"
}

// renderHTML converts one HTML body through formatFetchOutput.
func renderHTML(content string) string {
	header := fetchHeader("https://a.test", 200)
	rendered := FormatFetchOutput(web.WebFetchResult{
		URL: "https://a.test", StatusCode: 200,
		Body: webFetchBody("html", content),
	}, noCap)
	return strings.TrimPrefix(rendered, header)
}

// TestRendersHTMLBodyAsMarkdown is DSH "renders an html body to markdown text
// with a status header".
func TestRendersHTMLBodyAsMarkdown(t *testing.T) {
	out := FormatFetchOutput(web.WebFetchResult{
		URL: "https://a.test", StatusCode: 200,
		Body: webFetchBody("html", "<h1>Title</h1><p>Body text</p>"),
	}, noCap)
	if !strings.Contains(out, "Fetched https://a.test (HTTP 200)") {
		t.Fatalf("missing header: %q", out)
	}
	if !strings.Contains(out, "# Title") || !strings.Contains(out, "Body text") {
		t.Fatalf("missing converted body: %q", out)
	}
	if !strings.Contains(out, ExternalWebContentNotice) {
		t.Fatalf("missing untrusted-content notice: %q", out)
	}
}

// TestPassesTextBodyThroughAndNotesTruncation is DSH "passes a text body through
// and notes truncation".
func TestPassesTextBodyThroughAndNotesTruncation(t *testing.T) {
	out := FormatFetchOutput(web.WebFetchResult{
		URL: "https://a.test", StatusCode: 200, Truncated: true,
		Body: webFetchBody("text", "plain"),
	}, noCap)
	if !strings.Contains(out, "plain") || !strings.Contains(out, "Content truncated") {
		t.Fatalf("out = %q", out)
	}
}

// TestCapsCompleteOutput is DSH "caps the complete output and notes truncation,
// even when markdown escaping expands the body".
func TestCapsCompleteOutput(t *testing.T) {
	value := web.WebFetchResult{
		URL: "https://a.test", StatusCode: 200,
		Body: webFetchBody("html", "<p>"+strings.Repeat("_", 1000)+"</p>"),
	}
	out := FormatFetchOutput(value, 500)
	if len(out) > 500 {
		t.Fatalf("out length = %d", len(out))
	}
	if !strings.Contains(out, `\_\_`) || !strings.Contains(out, "Content truncated") {
		t.Fatalf("out = %q", out)
	}
	// Exact cap: a body that fits exactly is returned unchanged.
	header := fetchHeader("https://a.test", 200)
	exact := FormatFetchOutput(web.WebFetchResult{
		URL: "https://a.test", StatusCode: 200, Body: webFetchBody("text", "abc"),
	}, len(header)+3)
	if exact != header+"abc" {
		t.Fatalf("exact = %q", exact)
	}
	// A cap below the footer truncates the header itself.
	tiny := FormatFetchOutput(web.WebFetchResult{
		URL: "https://a.test", StatusCode: 200, Truncated: true, Body: webFetchBody("text", "abcdef"),
	}, 10)
	if len(tiny) > 10 || tiny != "Fetched ht" {
		t.Fatalf("tiny = %q (len %d)", tiny, len(tiny))
	}
}

// TestDispatchesTextAndHTMLBodies is DSH "dispatches text and html bodies".
func TestDispatchesTextAndHTMLBodies(t *testing.T) {
	header := fetchHeader("https://a.test", 200)
	if got := FormatFetchOutput(web.WebFetchResult{
		URL: "https://a.test", StatusCode: 200, Body: webFetchBody("text", "x"),
	}, noCap); got != header+"x" {
		t.Fatalf("text body = %q", got)
	}
	if got := renderHTML("<p>y</p>"); got != "y" {
		t.Fatalf("html body = %q", got)
	}
}

// TestBoundsSourceConversionWork is DSH "bounds source conversion work before
// rendering a custom provider body": the cap limits the source prefix the
// converter sees.
func TestBoundsSourceConversionWork(t *testing.T) {
	seen := ""
	original := fetchHTMLConverter
	fetchHTMLConverter = func(input string) (string, error) {
		seen = input
		return "converted", nil
	}
	t.Cleanup(func() { fetchHTMLConverter = original })
	out := FormatFetchOutput(web.WebFetchResult{
		URL: "https://a.test", StatusCode: 200,
		Body: webFetchBody("html", "<p>"+strings.Repeat("x", 10_000)+"</p>"),
	}, 500)
	if seen != "<p>"+strings.Repeat("x", 497) {
		t.Fatalf("converter saw %d chars", len(seen))
	}
	if len(out) > 500 || !strings.Contains(out, "Content truncated") {
		t.Fatalf("out = %d chars", len(out))
	}
}

// TestValidatesURLWithoutTimeoutParameter is DSH "validates url (non-empty), no
// timeout parameter".
func TestValidatesURLWithoutTimeoutParameter(t *testing.T) {
	if _, err := ParseFetchArgs(fetchArgs{URL: " "}); err == nil {
		t.Fatal("a blank url was accepted")
	} else if argsError, ok := err.(*tools.ToolArgsError); !ok || argsError.Code != "INVALID_ARGS" {
		t.Fatalf("err = %v", err)
	}
	if _, err := ParseFetchArgs(fetchArgs{URL: "https://a.test"}); err != nil {
		t.Fatalf("valid url rejected: %v", err)
	}
}

// TestPresentsFetchCall is DSH "presents a fetch call as a fetch-kind card
// titled by the url".
func TestPresentsFetchCall(t *testing.T) {
	view := PresentFetchCall(fetchArgs{URL: "https://a.test"})
	generic, ok := view.(tools.GenericCallView)
	if !ok {
		t.Fatalf("view = %T", view)
	}
	if generic.Title != "https://a.test" || generic.Kind != tools.KindFetch || generic.RawInput != "https://a.test" {
		t.Fatalf("view = %+v", generic)
	}
}

// TestFetchMetaFromValueTracksEffectiveTruncation is DSH "projects url, status,
// and the provider truncation into meta" plus the cap-agreement cases.
func TestFetchMetaFromValueTracksEffectiveTruncation(t *testing.T) {
	truncated := FetchMetaFromValue(web.WebFetchResult{
		URL: "https://a.test", StatusCode: 404, Truncated: true, Body: webFetchBody("text", "x"),
	}, noCap).(WebFetchMeta)
	if !truncated.Truncated || truncated.StatusCode != 404 || truncated.URL != "https://a.test" {
		t.Fatalf("meta = %+v", truncated)
	}
	// The provider reports no truncation, but escaping outgrows the cap, so the
	// render text carries the footer; the meta must agree.
	capped := web.WebFetchResult{
		URL: "https://a.test", StatusCode: 200,
		Body: webFetchBody("html", "<p>"+strings.Repeat("_", 1000)+"</p>"),
	}
	if meta := FetchMetaFromValue(capped, 500).(WebFetchMeta); !meta.Truncated {
		t.Fatal("capped meta reports no truncation")
	}
	if !strings.Contains(FormatFetchOutput(capped, 500), "Content truncated") {
		t.Fatal("capped render has no footer")
	}
	short := web.WebFetchResult{URL: "https://a.test", StatusCode: 200, Body: webFetchBody("text", "short")}
	if meta := FetchMetaFromValue(short, noCap).(WebFetchMeta); meta.Truncated {
		t.Fatal("short meta reports truncation")
	}
	if strings.Contains(FormatFetchOutput(short, noCap), "Content truncated") {
		t.Fatal("short render has a footer")
	}
}

// TestConvertsOneBodyOnceAcrossProjections is DSH "converts one HTML body once
// across the render and meta projections of the same result".
func TestConvertsOneBodyOnceAcrossProjections(t *testing.T) {
	conversions := 0
	original := fetchHTMLConverter
	fetchHTMLConverter = func(input string) (string, error) {
		conversions++
		return original(input)
	}
	t.Cleanup(func() { fetchHTMLConverter = original })
	value := web.WebFetchResult{
		URL: "https://a.test", StatusCode: 200, Body: webFetchBody("html", "<p>hello</p>"),
	}
	FormatFetchOutput(value, noCap)
	FetchMetaFromValue(value, noCap)
	if conversions != 1 {
		t.Fatalf("conversions = %d after render and meta", conversions)
	}
	FormatFetchOutput(value, noCap-1)
	if conversions != 2 {
		t.Fatalf("conversions = %d after a second cap", conversions)
	}
}

// TestPresentsFetchResult is DSH "presents a completed fetch as a web/fetch card
// carrying the summary, titled by the url, without content".
func TestPresentsFetchResult(t *testing.T) {
	meta := FetchMetaFromValue(web.WebFetchResult{
		URL: "https://a.test", StatusCode: 200, Body: webFetchBody("text", "# Title"),
	}, noCap)
	view := PresentFetchResult(fetchArgs{URL: "https://a.test"}, toolResult(t, meta, "# Title", false))
	fetchView, ok := view.(*tools.WebFetchResultView)
	if !ok {
		t.Fatalf("view = %T", view)
	}
	encoded := string(mustMarshal(t, fetchView))
	if encoded != `{"card":"web","kind":"fetch","title":"https://a.test","url":"https://a.test","statusCode":200,"truncated":false}` {
		t.Fatalf("view = %s", encoded)
	}
	if view := PresentFetchResult(fetchArgs{URL: "https://a.test"}, toolResult(t, meta, "body", true)); view != nil {
		t.Fatalf("error result presented a card: %T", view)
	}
}

// TestFetchMetaFromResultRejectsMalformedMeta is DSH "falls back to the generic
// card on absent or malformed meta".
func TestFetchMetaFromResultRejectsMalformedMeta(t *testing.T) {
	valid := FetchMetaFromValue(web.WebFetchResult{URL: "https://a.test", StatusCode: 200}, noCap)
	if _, ok := FetchMetaFromResult(mustMarshal(t, valid)); !ok {
		t.Fatal("valid meta rejected")
	}
	for _, malformed := range []json.RawMessage{
		nil,
		json.RawMessage(`null`),
		json.RawMessage(`"nope"`),
		json.RawMessage(`[]`),
		json.RawMessage(`{}`),
		json.RawMessage(`{"url":1,"statusCode":200,"truncated":false}`),
		json.RawMessage(`{"url":"u","statusCode":"x","truncated":false}`),
		json.RawMessage(`{"url":"u","statusCode":200,"truncated":"no"}`),
	} {
		if _, ok := FetchMetaFromResult(malformed); ok {
			t.Fatalf("accepted malformed meta %s", malformed)
		}
	}
}
