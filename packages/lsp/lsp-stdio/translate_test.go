// Port of DSH packages/lsp/lsp-stdio/tests/translate.spec.ts.

package lspstdio

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/lsp/lsp"
)

func js(t *testing.T, text string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

const rangeJSON = `{"start":{"line":1,"character":2},"end":{"line":1,"character":5}}`

var wantRange = lsp.LspRange{Start: lsp.LspPosition{Line: 1, Character: 2}, End: lsp.LspPosition{Line: 1, Character: 5}}

func TestRequestMethod(t *testing.T) {
	for op, want := range map[lsp.LspOperation]string{
		lsp.GoToDefinition: "textDocument/definition", lsp.FindReferences: "textDocument/references",
		lsp.GoToImplementation: "textDocument/implementation", lsp.Hover: "textDocument/hover",
	} {
		if RequestMethod(op) != want {
			t.Fatal(op)
		}
	}
}

func TestSupportsOperation(t *testing.T) {
	caps := js(t, `{"definitionProvider":true,"referencesProvider":{"workDoneProgress":true},"implementationProvider":false}`).(map[string]any)
	if !SupportsOperation(caps, lsp.GoToDefinition) || !SupportsOperation(caps, lsp.FindReferences) ||
		SupportsOperation(caps, lsp.GoToImplementation) || SupportsOperation(caps, lsp.Hover) {
		t.Fatal("capabilities")
	}
}

func TestSupportsTransientOpen(t *testing.T) {
	for text, want := range map[string]bool{
		`1`: true, `2`: true, `0`: false, `{"openClose":true}`: true, `{"openClose":false,"change":2}`: false,
		`{"change":1}`: false, `{"change":2}`: false, `{}`: false,
	} {
		if SupportsTransientOpen(js(t, text), true) != want {
			t.Fatal(text)
		}
	}
	if SupportsTransientOpen(nil, false) {
		t.Fatal("absent")
	}
}

func TestNegotiatePositionEncoding(t *testing.T) {
	if v, err := NegotiatePositionEncoding(nil, false); v != "utf-16" || err != nil {
		t.Fatal(v, err)
	}
	if v, err := NegotiatePositionEncoding("utf-16", true); v != "utf-16" || err != nil {
		t.Fatal(v, err)
	}
	_, err := NegotiatePositionEncoding("utf-8", true)
	if nameOf(err) != "LspError" || codeOf(err) != "LSP_UNSUPPORTED_ENCODING" || !strings.Contains(err.Error(), `unsupported position encoding "utf-8"`) {
		t.Fatal(err)
	}
}

func TestNormalizeLocations(t *testing.T) {
	if got, err := NormalizeLocations(nil); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	if _, err := NormalizeLocations(undefined); codeOf(err) != "LSP_MALFORMED_RESPONSE" {
		t.Fatal(err)
	}
	got, err := NormalizeLocations(js(t, `{"uri":"file:///a","range":`+rangeJSON+`}`))
	if err != nil || !reflect.DeepEqual(got, []lsp.LspLocation{{URI: "file:///a", Range: wantRange}}) {
		t.Fatal(got, err)
	}
	got, _ = NormalizeLocations(js(t, `[{"uri":"file:///a","range":`+rangeJSON+`},{"uri":"file:///b","range":`+rangeJSON+`}]`))
	if len(got) != 2 || got[1].URI != "file:///b" {
		t.Fatal(got)
	}
	got, _ = NormalizeLocations(js(t, `[{"targetUri":"file:///c","targetSelectionRange":`+rangeJSON+`,"targetRange":`+rangeJSON+`}]`))
	if !reflect.DeepEqual(got, []lsp.LspLocation{{URI: "file:///c", Range: wantRange}}) {
		t.Fatal(got)
	}
	for text, match := range map[string]string{
		`[42]`:                                 "non-object",
		`[{"nope":true}]`:                      "neither a Location nor a LocationLink",
		`[{"uri":"file:///a","range":"nope"}]`: "neither a Location",
		`[{"uri":"file:///a","range":{"start":null,"end":null}}]`:                                           "neither a Location",
		`[{"uri":"file:///a","range":{"start":{"line":-1,"character":0},"end":{"line":1,"character":5}}}]`:  "neither",
		`[{"uri":"file:///a","range":{"start":{"line":1,"character":2},"end":{"line":1.5,"character":5}}}]`: "neither",
	} {
		_, err := NormalizeLocations(js(t, text))
		if codeOf(err) != "LSP_MALFORMED_RESPONSE" || !strings.Contains(err.Error(), match) {
			t.Fatal(text, err)
		}
	}
}

func TestNormalizeHover(t *testing.T) {
	if h, err := NormalizeHover(nil); h != nil || err != nil {
		t.Fatal(h, err)
	}
	if _, err := NormalizeHover(undefined); codeOf(err) != "LSP_MALFORMED_RESPONSE" {
		t.Fatal(err)
	}
	h, _ := NormalizeHover(js(t, `{"contents":{"kind":"markdown","value":"# H"},"range":`+rangeJSON+`}`))
	if h.Contents != "# H" || !reflect.DeepEqual(*h.Range, wantRange) {
		t.Fatal(h)
	}
	for text, want := range map[string]string{
		`{"contents":"plain text"}`:                            "plain text",
		`{"contents":{"language":"ts","value":"const x = 1"}}`: "```ts\nconst x = 1\n```",
		`{"contents":["a",{"language":"ts","value":"b"}]}`:     "a\n\n```ts\nb\n```",
	} {
		h, err := NormalizeHover(js(t, text))
		if err != nil || h.Contents != want || h.Range != nil {
			t.Fatal(text, h, err)
		}
	}
	if h, err := NormalizeHover(js(t, `{"contents":{"kind":"plaintext","value":""}}`)); h != nil || err != nil {
		t.Fatal(h, err)
	}
	for text, match := range map[string]string{
		`{"contents":{"kind":"markdown","value":42}}`: "",
		`42`:                          "was not an object",
		`{"contents":{"weird":true}}`: "were not MarkupContent",
		`{"contents":42}`:             "were not MarkupContent",
		`{"contents":["ok",{"language":"ts","value":42}]}`: "",
		`{"contents":[null]}`:                              "",
		`{"range":` + rangeJSON + `}`:                      "no contents",
		`{"contents":"x","range":{"start":{"line":1}}}`:    "",
	} {
		_, err := NormalizeHover(js(t, text))
		if codeOf(err) != "LSP_MALFORMED_RESPONSE" || !strings.Contains(err.Error(), match) {
			t.Fatal(text, err)
		}
	}
}
