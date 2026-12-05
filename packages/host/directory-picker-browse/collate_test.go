package directorypickerbrowse

import (
	"encoding/json"
	"os"
	"testing"
)

// TestLocaleCompareMatchesNode compares localeCompare with Node's
// String.prototype.localeCompare (ICU 78) under LANG=<locale>
// (testdata/collation_node.json: every ordered pair of names).
func TestLocaleCompareMatchesNode(t *testing.T) {
	raw, err := os.ReadFile("testdata/collation_node.json")
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Names   []string          `json:"names"`
		Results map[string]string `json:"results"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	// Known x/text differences (PARITY.md): a compatibility character that
	// expands to several letters is grouped by its first letter only.
	known := map[[2]string]bool{{"x中", "Ⅻ"}: true, {"Ⅻ", "x中"}: true}
	for locale, results := range data.Results {
		c := newCollator(posixLocaleTag(locale + ".UTF-8"))
		n := len(data.Names)
		for i, a := range data.Names {
			for j, b := range data.Names {
				want := map[byte]int{'<': -1, '=': 0, '>': 1}[results[i*n+j]]
				if got := c.compare(a, b); got != want && !known[[2]string{a, b}] {
					t.Errorf("%s: %q.localeCompare(%q) = %d, want %d", locale, a, b, got, want)
				}
			}
		}
	}
}

func TestPosixLocaleTag(t *testing.T) {
	for in, want := range map[string]string{
		"": "und", "C": "en-US", "POSIX": "en-US", "en_US.UTF-8": "en-US",
		"zh_CN.UTF-8": "zh-CN", "sr_RS@latin": "sr-RS", "de_DE": "de-DE",
	} {
		if got := posixLocaleTag(in).String(); got != want {
			t.Errorf("posixLocaleTag(%q) = %s, want %s", in, got, want)
		}
	}
}
