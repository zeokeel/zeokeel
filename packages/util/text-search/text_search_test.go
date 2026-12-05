// Port of DSH packages/util/text-search/tests/text-search.spec.ts.

package textsearch

import (
	"reflect"
	"slices"
	"testing"

	pm "github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

type row struct{ id, title, description string }

var rows = []row{
	{"compact", "Compact context", "Summarize earlier turns to free model context"},
	{"clipboard-paste", "Clipboard paste", "Paste images and text into the composer"},
	{"computer-use", "Computer use", "Control the mouse, keyboard, and screen"},
	{"session-title", "Session title", "Generate a title for each session with a model"},
}

func keys(r row) SearchKeys {
	return SearchKeys{Fuzzy: []string{r.id, r.title}, Substring: []string{r.description}}
}

func ids(query string, items ...row) []string {
	if items == nil {
		items = rows
	}
	out := []string{}
	for _, r := range NewTextSearchIndex(items, keys).Search(query) {
		out = append(out, r.id)
	}
	return out
}

func expectIDs(t *testing.T, query string, items []row, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if got := ids(query, items...); !reflect.DeepEqual(got, want) {
		t.Errorf("search(%q) = %v, want %v", query, got, want)
	}
}

func TestLocalizedValues(t *testing.T) {
	if got := LocalizedValues(nil); len(got) != 0 {
		t.Fatal(got)
	}
	plain := pm.PlainText("Plain")
	if got := LocalizedValues(&plain); !reflect.DeepEqual(got, []string{"Plain"}) {
		t.Fatal(got)
	}
	localized := pm.Translations("en", "Filter", "zh", "筛选")
	if got := LocalizedValues(&localized); !reflect.DeepEqual(got, []string{"Filter", "筛选"}) {
		t.Fatal(got)
	}
}

func TestReturnsTheBuildListForABlankQuery(t *testing.T) {
	got := NewTextSearchIndex(rows, keys).Search("   ")
	if &got[0] != &rows[0] || len(got) != len(rows) {
		t.Fatal("blank query did not return the build list")
	}
}

func TestMatchesFuzzyKeysAsFuzzySubsequences(t *testing.T) {
	got := ids("cpt")
	if !slices.Contains(got, "compact") || !slices.Contains(got, "computer-use") || slices.Contains(got, "session-title") {
		t.Fatalf("cpt = %v", got)
	}
	expectIDs(t, "xyz", nil)
}

func TestRanksTiers(t *testing.T) {
	items := []row{{id: "notes", description: "Keep model notes"}, {id: "mxoxdxexl"}, {id: "big-model"}, {id: "model-list"}}
	expectIDs(t, "model", items, "model-list", "big-model", "mxoxdxexl", "notes")
}

func TestOrdersFuzzySubsequenceHitsByFuzzysortScore(t *testing.T) {
	// Word starts outrank letters scattered inside one word.
	expectIDs(t, "ftr", []row{{id: "filter"}, {id: "f-t-r-x"}}, "f-t-r-x", "filter")
}

func TestKeepsBuildOrderAmongEqualMatches(t *testing.T) {
	expectIDs(t, "open", []row{{id: "open-z"}, {id: "open-a"}, {id: "x-open"}}, "open-z", "open-a", "x-open")
}

func TestAcceptsAFuzzyHitOnlyAtAWordStart(t *testing.T) {
	items := []row{{id: "refactor", title: "Refactor build pipeline"}, {id: "flash", title: "DeepSeekFlash"}, {id: "zh", title: "插件筛选"}}
	expectIDs(t, "fab", items)
	expectIDs(t, "rbp", items, "refactor")
	expectIDs(t, "sflsh", items, "flash")
	expectIDs(t, "件选", items, "zh")
	// A word start after a separator also begins a match.
	expectIDs(t, "bz", []row{{id: "foo-bar baz"}}, "foo-bar baz")
}

func TestFindsAWordStartMatchWhenAnEarlierLetterWouldAlignFirst(t *testing.T) {
	expectIDs(t, "plg", []row{{id: "Open plugin manager"}}, "Open plugin manager")
	expectIDs(t, "cpt", []row{{id: "Script compact"}}, "Script compact")
}

func TestScoresEveryTermAgainstTheSameKey(t *testing.T) {
	expectIDs(t, "plgn mngr", []row{{id: "Open plugin manager"}, {id: "Open plugin list"}}, "Open plugin manager")
	expectIDs(t, "plgn plg", []row{{id: "Open plugin manager"}}, "Open plugin manager")
}

func TestMatchesOpaqueIDsBySubstringOnly(t *testing.T) {
	items := []row{
		{id: "title-only", description: "session-3f2a9c1d-77aa-4b1e-9d0e-5a6b7c8d9e0f"},
		{id: "other", description: "session-a1b2c3d4-0000-4000-8000-000000000000"},
	}
	expectIDs(t, "a1", items, "other")
	expectIDs(t, "3f2a9c", items, "title-only")
}

func TestMatchesSubstringKeysOnlyContiguously(t *testing.T) {
	expectIDs(t, "mouse", nil, "computer-use")
	// The letters of "invoice" occur in order across the long descriptions,
	// but nowhere contiguously.
	expectIDs(t, "invoice", nil)
}

func TestRequiresEveryQueryTerm(t *testing.T) {
	expectIDs(t, "paste composer", nil, "clipboard-paste")
	expectIDs(t, "paste mouse", nil)
}

func TestMatchesEveryLanguageOfLocalizedValues(t *testing.T) {
	type item struct {
		id                 string
		title, description pm.LocalizedText
	}
	items := []item{{"plugin-filter", pm.Translations("en", "Plugin filter", "zh", "插件筛选"), pm.Translations("en", "Filter by name", "zh", "按名称筛选")}}
	localizedKeys := func(i item) SearchKeys {
		return SearchKeys{Fuzzy: append([]string{i.id}, LocalizedValues(&i.title)...), Substring: LocalizedValues(&i.description)}
	}
	index := NewTextSearchIndex(items, localizedKeys)
	for _, query := range []string{"筛选", "名称", "plugin 筛选"} {
		if len(index.Search(query)) != 1 {
			t.Errorf("%q did not match", query)
		}
	}
	if len(index.Search("选筛")) != 0 {
		t.Error("选筛 matched")
	}
}

func TestIgnoresCaseWidthAndDiacritics(t *testing.T) {
	items := []row{{id: "ＷＥＢ-search", description: "Café résumé"}}
	for _, query := range []string{"web", "WEB", "cafe", "RESUME"} {
		expectIDs(t, query, items, "ＷＥＢ-search")
	}
}

func TestAppliesTheSameNormalizationToFuzzyMatches(t *testing.T) {
	expectIDs(t, "ｃｐｔ", []row{{id: "Compact"}}, "Compact")
	expectIDs(t, "wb", []row{{id: "ＷＥＢ-search"}}, "ＷＥＢ-search")
	// A decomposed query and a composed name match alike.
	expectIDs(t, "résm", []row{{id: "Résumé"}}, "Résumé")
	expectIDs(t, "resm", []row{{id: "Résumé"}}, "Résumé")
	// Stroked letters fold to their base letter on both paths.
	expectIDs(t, "lodz", []row{{id: "Łódź"}}, "Łódź")
	expectIDs(t, "ostf", []row{{id: "Østfold"}}, "Østfold")
	expectIDs(t, "mlg", []row{{id: "Małgorzata"}}, "Małgorzata")
	// A kana voicing mark changes the letter, so か does not find が.
	expectIDs(t, "か", []row{{id: "が"}})
}

func TestTreatsATermOfCombiningMarksAsNoTerm(t *testing.T) {
	items := []row{{id: "alpha"}, {id: "beta"}}
	got := NewTextSearchIndex(items, func(r row) SearchKeys { return SearchKeys{Fuzzy: []string{r.id}} }).Search("́")
	if &got[0] != &items[0] {
		t.Fatal("combining-mark query did not return the build list")
	}
	expectIDs(t, "́ beta", items, "beta")
}

func TestFindsWordStartsByCodePointOutsideTheBMP(t *testing.T) {
	// 𠀀 (U+20000) is a Han character stored as a surrogate pair.
	expectIDs(t, "𠀀b", []row{{id: "中𠀀x-b"}}, "中𠀀x-b")
	expectIDs(t, "x𠀀", []row{{id: "a 𠀀"}})
}

func TestSkipsEmptyValues(t *testing.T) {
	items := []row{{id: ""}, {id: "kept"}}
	got := NewTextSearchIndex(items, func(r row) SearchKeys {
		return SearchKeys{Fuzzy: []string{r.id, r.title, ""}, Substring: []string{"", ""}}
	}).Search("kept")
	if len(got) != 1 || got[0].id != "kept" {
		t.Fatalf("got %v", got)
	}
	if got := NewTextSearchIndex(items, func(row) SearchKeys { return SearchKeys{} }).Search("kept"); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func searchIDs(index *TextSearchIndex[row], query string) []string {
	out := []string{}
	for _, r := range index.Search(query) {
		out = append(out, r.id)
	}
	return out
}

func TestUpdateSearchesTheCompleteNewList(t *testing.T) {
	index := NewTextSearchIndex(rows, keys)
	var kept []row
	for _, r := range rows {
		if r.id != "compact" {
			kept = append(kept, r)
		}
	}
	added := row{id: "context-window", title: "Context window"}
	next := index.Update(append(slices.Clone(kept), added), keys)
	if slices.Contains(searchIDs(next, "cpt"), "compact") {
		t.Fatal("removed item found")
	}
	if got := searchIDs(next, "ctx"); !reflect.DeepEqual(got, []string{"context-window"}) {
		t.Fatalf("ctx = %v", got)
	}
	if got := next.Search(""); !reflect.DeepEqual(got, append(slices.Clone(kept), added)) {
		t.Fatalf("blank = %v", got)
	}
}

func TestUpdateReadsChangedKeysAndLeavesTheEarlierIndex(t *testing.T) {
	index := NewTextSearchIndex(rows, keys)
	renamed := slices.Clone(rows)
	renamed[0] = row{id: "shrink", title: "Shrink history", description: rows[0].description}
	next := index.Update(renamed, keys)
	if got := searchIDs(next, "shrnk"); !reflect.DeepEqual(got, []string{"shrink"}) {
		t.Fatalf("shrnk = %v", got)
	}
	if got := searchIDs(next, "cmpct"); len(got) != 0 {
		t.Fatalf("cmpct = %v", got)
	}
	if got := searchIDs(index, "cmpct"); !reflect.DeepEqual(got, []string{"compact"}) {
		t.Fatalf("old cmpct = %v", got)
	}
	if got := index.Search(""); &got[0] != &rows[0] {
		t.Fatal("old index list changed")
	}
}

func TestUpdateReturnsWhatAFreshBuildReturns(t *testing.T) {
	index := NewTextSearchIndex(rows, keys)
	queries := []string{"cpt", "model", "mouse", "paste composer", "ses tit"}
	for _, query := range queries {
		index.Search(query)
	}
	var changed []row
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].id != "computer-use" {
			changed = append(changed, rows[i])
		}
	}
	next := index.Update(changed, keys)
	fresh := NewTextSearchIndex(changed, keys)
	for _, query := range queries {
		if a, b := searchIDs(next, query), searchIDs(fresh, query); !reflect.DeepEqual(a, b) {
			t.Errorf("%q: update %v, fresh %v", query, a, b)
		}
	}
}

func TestReadsKeysOnlyWhileBuilding(t *testing.T) {
	calls := 0
	counted := func(r row) SearchKeys { calls++; return keys(r) }
	index := NewTextSearchIndex(rows, counted)
	index.Search("cpt")
	index.Search("model")
	if calls != len(rows) {
		t.Fatalf("calls = %d", calls)
	}
	index.Update(rows, counted)
	if calls != len(rows)*2 {
		t.Fatalf("calls = %d", calls)
	}
}
