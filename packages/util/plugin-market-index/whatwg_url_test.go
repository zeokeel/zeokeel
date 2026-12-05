package pluginmarketindex

import (
	"encoding/json"
	"os"
	"testing"
)

type urlFields struct {
	Href     string `json:"href"`
	Origin   string `json:"origin"`
	Protocol string `json:"protocol"`
	Host     string `json:"host"`
	Hostname string `json:"hostname"`
	Pathname string `json:"pathname"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// TestURLMatchesNode checks the WHATWG parser against what Node's URL
// produced for the same inputs (testdata/url_node.json).
func TestURLMatchesNode(t *testing.T) {
	raw, err := os.ReadFile("testdata/url_node.json")
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Out [][3]json.RawMessage `json:"out"`
		Sp  [][4]string          `json:"sp"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	for _, c := range data.Out {
		var input, base string
		_ = json.Unmarshal(c[0], &input)
		_ = json.Unmarshal(c[1], &base)
		var want *urlFields
		_ = json.Unmarshal(c[2], &want)
		u, ok := newURL(input, base)
		if want == nil {
			if ok {
				t.Errorf("new URL(%q, %q) parsed as %q", input, base, u.href())
			}
			continue
		}
		if !ok {
			t.Errorf("new URL(%q, %q) failed, want %q", input, base, want.Href)
			continue
		}
		got := urlFields{u.href(), u.origin(), u.protocol(), u.hostWithPort(), u.hostname(), u.pathname(), u.username, u.password}
		if got != *want {
			t.Errorf("new URL(%q, %q)\n got %+v\nwant %+v", input, base, got, *want)
		}
	}
	for _, c := range data.Sp {
		u, _ := newURL(c[0], "")
		u.searchSet(c[1], c[2])
		if u.href() != c[3] {
			t.Errorf("searchParams.set on %q = %q, want %q", c[0], u.href(), c[3])
		}
	}
}
