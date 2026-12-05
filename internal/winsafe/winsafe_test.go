package winsafe

import "testing"

func TestRoundTrip(t *testing.T) {
	cases := map[string]string{
		"golden~0020~007Eid~002F~00E9.": "golden~0020~007Eid~002F~00E9%2E",
		"nul.json":                      "%6Eul.json",
		"NUL":                           "%4EUL",
		"com3.txt":                      "%63om3.txt",
		"com0.txt":                      "com0.txt",
		"console.json":                  "console.json",
		"a:b":                           "a%3Ab",
		"100%":                          "100%25",
		"trailing ":                     "trailing%20",
		"session.v4.jsonl":              "session.v4.jsonl",
	}
	for in, want := range cases {
		if got := EncodeName(in); got != want {
			t.Errorf("EncodeName(%q) = %q, want %q", in, got, want)
		}
		if got := DecodeName(want); got != in {
			t.Errorf("DecodeName(%q) = %q, want %q", want, got, in)
		}
	}
	if got := DecodeRel(`a/golden%2E/%6Eul.json`); got != "a/golden./nul.json" {
		t.Fatal(got)
	}
}
