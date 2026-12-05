package textsearch

import (
	"encoding/json"
	"math"
	"os"
	"reflect"
	"testing"
)

// TestMatchesNodeOracle compares fuzzysort.single and TextSearchIndex.search
// with what fuzzysort 4.0.2 and DSH's index.ts returned under Node for the
// same inputs (testdata/node_oracle.json).
func TestMatchesNodeOracle(t *testing.T) {
	raw, err := os.ReadFile("testdata/node_oracle.json")
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Fz [][3]json.RawMessage `json:"fz"`
		Ts [][2]json.RawMessage `json:"ts"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	for _, c := range data.Fz {
		var search, target string
		_ = json.Unmarshal(c[0], &search)
		_ = json.Unmarshal(c[1], &target)
		var want *struct {
			Score   float64 `json:"score"`
			Indexes []int   `json:"indexes"`
		}
		_ = json.Unmarshal(c[2], &want)
		got := fzSingle(toU16(search), fzPrepare(toU16(target)))
		switch {
		case want == nil && got != nil:
			t.Errorf("single(%q, %q) = %+v, want null", search, target, got)
		case want != nil && got == nil:
			t.Errorf("single(%q, %q) = null, want %+v", search, target, want)
		case want != nil && (math.Abs(got.score-want.Score) > 1e-12 || !reflect.DeepEqual(got.indexes, want.Indexes)):
			t.Errorf("single(%q, %q) = %+v, want %+v", search, target, got, want)
		}
	}
	var names []string
	for _, c := range data.Ts {
		var results []string
		_ = json.Unmarshal(c[1], &results)
		for _, name := range results {
			found := false
			for _, n := range names {
				found = found || n == name
			}
			if !found {
				names = append(names, name)
			}
		}
	}
	all := []string{"compact", "Compact context", "clipboard-paste", "Clipboard paste", "computer-use", "Computer use", "session-title", "Session title",
		"Open plugin manager", "DeepSeekFlash", "Refactor build pipeline", "model-list", "big-model", "mxoxdxexl", "f-t-r-x", "filter", "ＷＥＢ-search", "Łódź", "Østfold",
		"Résumé", "插件筛选", "カタカナ テスト", "naïve café", "Ǆemal", "ﬁle ﬂow", "①②③", "Ⅻ roman", "ẞtraße", "İstanbul", "ΣΊΣΥΦΟΣ", "한국어 검색", "中𠀀x-b"}
	index := NewTextSearchIndex(all, func(n string) SearchKeys { return SearchKeys{Fuzzy: []string{n}} })
	for _, c := range data.Ts {
		var query string
		var want []string
		_ = json.Unmarshal(c[0], &query)
		_ = json.Unmarshal(c[1], &want)
		got := index.Search(query)
		if len(got) == 0 && len(want) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("search(%q)\n got %q\nwant %q", query, got, want)
		}
	}
}

// TestNormalizationMatchesNode compares nfkd, nfkc and toLowerCase with
// Node's String.prototype.normalize / toLowerCase (testdata/normalize_node.json).
func TestNormalizationMatchesNode(t *testing.T) {
	raw, err := os.ReadFile("testdata/normalize_node.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases [][4]string
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if got := nfkd(c[0]); got != c[1] {
			t.Errorf("NFKD(%q) = %q, want %q", c[0], got, c[1])
		}
		if got := nfkc(c[0]); got != c[2] {
			t.Errorf("NFKC(%q) = %q, want %q", c[0], got, c[2])
		}
		if got := jsLower(c[0]); got != c[3] {
			t.Errorf("lower(%q) = %q, want %q", c[0], got, c[3])
		}
	}
}
