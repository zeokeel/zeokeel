// Port of DSH packages/boot/plugin-market/tests/parse.spec.ts.

package pluginmarket

import (
	"strings"
	"testing"
)

const parseURL = "https://market.example/index.json"

func TestParseIndexBodyResolvesRelativeIcons(t *testing.T) {
	body := `{"format":1,"title":"M","plugins":[{"name":"p","icon":"p.svg","versions":[{"version":"1.0.0","publishTimestamp":1,"source":{"type":"npm"}}]}]}`
	result := ParseIndexBody([]byte(body), parseURL)
	if !result.OK || result.Index.Plugins[0].Icon != "https://market.example/p.svg" {
		t.Fatalf("result = %+v", result)
	}
}

func TestParseIndexBodyReportsFailures(t *testing.T) {
	cases := []struct {
		label   string
		body    []byte
		path    string
		reason  string
		message string
	}{
		{"malformed UTF-8", []byte{0xff, 0xfe}, "$", "must be UTF-8", "must be UTF-8"},
		{"malformed JSON", []byte("{"), "$", "must be JSON: ", ""},
		{"a format violation", []byte(`{"format":2}`), "$.format", "must be 1", "$.format must be 1"},
	}
	for _, c := range cases {
		t.Run(c.label, func(t *testing.T) {
			result := ParseIndexBody(c.body, parseURL)
			if result.OK || result.Path != c.path {
				t.Fatalf("result = %+v", result)
			}
			if c.message == "" {
				if !strings.HasPrefix(result.Reason, c.reason) {
					t.Fatalf("reason = %q", result.Reason)
				}
				return
			}
			if result.Reason != c.reason || result.Message != c.message {
				t.Fatalf("result = %+v", result)
			}
		})
	}
}
