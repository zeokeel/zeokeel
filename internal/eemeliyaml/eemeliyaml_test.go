// Go-only smoke tests; the byte-level behaviour is covered by the
// credentials-local and boot/config-editor fixture tests that use it.

package eemeliyaml

import "testing"

func TestParseToModelStringifyRoundTrip(t *testing.T) {
	parsed := Parse("a: 1\nb: [x, 'y']\nc:\n  d: true\n")
	if len(parsed.Errors) > 0 || parsed.Root == nil {
		t.Fatalf("parse: %+v", parsed.Errors)
	}
	m, ok := ToModel(parsed.Root).(*Map)
	if !ok {
		t.Fatal("root is not a map")
	}
	if !m.Has("b") || m.Get("zz") != nil {
		t.Fatal("Has/Get")
	}
	m.Set("e", &Scalar{Value: "needs: quoting"})
	m.Delete("a")
	got := StringifyNode(m, &Ctx{}, nil, nil)
	want := "b: [ x, 'y' ]\nc:\n  d: true\ne: \"needs: quoting\""
	if got != want {
		t.Fatalf("got\n%q\nwant\n%q", got, want)
	}
	if e := Parse("a: 1\na: 2\n").Errors; len(e) != 1 || e[0].Describe() != "DUPLICATE_KEY at line 2, column 1" {
		t.Fatalf("duplicate: %+v", e)
	}
}
