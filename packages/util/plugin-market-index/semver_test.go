package pluginmarketindex

import (
	"encoding/json"
	"os"
	"testing"
)

// TestSemverMatchesNode checks validRange and rcompare against outputs that
// node-semver 7.8.5 produced for the same inputs (testdata/semver_node.json).
func TestSemverMatchesNode(t *testing.T) {
	raw, err := os.ReadFile("testdata/semver_node.json")
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Cases [][2]*string `json:"cases"`
		Cmp   [][3]any     `json:"cmp"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	for _, c := range data.Cases {
		got, ok := semverValidRange(*c[0])
		if c[1] == nil {
			if ok {
				t.Errorf("validRange(%q) = %q, want null", *c[0], got)
			}
			continue
		}
		if !ok || got != *c[1] {
			t.Errorf("validRange(%q) = %q %v, want %q", *c[0], got, ok, *c[1])
		}
	}
	for _, c := range data.Cmp {
		got, err := semverRcompare(c[0].(string), c[1].(string))
		if err != nil || float64(got) != c[2].(float64) {
			t.Errorf("rcompare(%v, %v) = %d %v, want %v", c[0], c[1], got, err, c[2])
		}
	}
}
