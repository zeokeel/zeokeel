// Port of DSH packages/boot/plugin-market/src/search.ts.
//
// Filtering, fuzzy text matching, and ordering of one validated index's
// plugins. DSH builds a MiniSearch 7 engine; Go has no MiniSearch, so this
// file carries the same engine semantics for the options DSH sets: per-field
// BM25+ scoring (k 1.2, b 0.7, d 0.5) with field boosts, prefix matches
// weighted 0.375 and fuzzy (Levenshtein) matches weighted 0.45 by their
// distance, AND combination, and the matched-term quality factor.

package pluginmarket

import (
	"math"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf16"

	"golang.org/x/text/unicode/norm"

	pm "github.com/zeokeel/zeokeel/packages/util/package-manifest"
	pmi "github.com/zeokeel/zeokeel/packages/util/plugin-market-index"
)

// cjkExtensions are the letters, marks, and digits outside the Han,
// Hiragana, Katakana, and Hangul scripts whose Unicode Script_Extensions
// still include one of them, such as the prolonged sound mark ー and the
// ideographic closing mark 〆 (DSH `\p{scx=...}`).
var cjkExtensions = &unicode.RangeTable{
	R16: []unicode.Range16{
		{Lo: 0x3006, Hi: 0x3006, Stride: 1},
		{Lo: 0x302a, Hi: 0x302d, Stride: 1},
		{Lo: 0x3031, Hi: 0x3035, Stride: 1},
		{Lo: 0x303c, Hi: 0x303c, Stride: 1},
		{Lo: 0x3099, Hi: 0x309a, Stride: 1},
		{Lo: 0x30fc, Hi: 0x30fc, Stride: 1},
		{Lo: 0x3192, Hi: 0x3195, Stride: 1},
		{Lo: 0x3220, Hi: 0x3229, Stride: 1},
		{Lo: 0x3280, Hi: 0x3289, Stride: 1},
		{Lo: 0xff70, Hi: 0xff70, Stride: 1},
		{Lo: 0xff9e, Hi: 0xff9f, Stride: 1},
	},
	R32: []unicode.Range32{
		{Lo: 0x1d360, Hi: 0x1d371, Stride: 1},
	},
}

// isWordChar is `[\p{L}\p{M}\p{N}]`.
func isWordChar(r rune) bool { return unicode.In(r, unicode.L, unicode.M, unicode.N) }

// isCJK is a letter, mark, or digit used by CJK scripts, which write words
// without spaces between them.
func isCJK(r rune) bool {
	return isWordChar(r) && unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, cjkExtensions)
}

// searchTerms splits NFKC-normalized text into search terms, so composed and
// decomposed forms, half-width kana, and compatibility characters yield the
// same terms. A CJK run yields its overlapping character pairs and its last
// character, so a query matches without word segmentation and every
// character of the run starts some term. The terms are in text order, not
// yet lowercased.
func searchTerms(text string) []string {
	runes := []rune(norm.NFKC.String(text))
	var terms []string
	for i := 0; i < len(runes); {
		r := runes[i]
		if !isWordChar(r) {
			i++
			continue
		}
		cjk := isCJK(r)
		j := i + 1
		for j < len(runes) && isWordChar(runes[j]) && isCJK(runes[j]) == cjk {
			j++
		}
		run := runes[i:j]
		if !cjk {
			terms = append(terms, string(run))
		} else {
			for k := 1; k < len(run); k++ {
				terms = append(terms, string(run[k-1:k+1]))
			}
			terms = append(terms, string(run[len(run)-1]))
		}
		i = j
	}
	return terms
}

// processTerm is the engine's term normalization.
func processTerm(term string) string { return strings.ToLower(term) }

// variants is every language variant of a localized text.
func variants(text *pm.LocalizedText) []string {
	if text == nil {
		return nil
	}
	if text.IsPlain() {
		return []string{text.Text}
	}
	values := make([]string, 0, len(text.Locales))
	for _, locale := range text.Locales {
		values = append(values, locale.Text)
	}
	return values
}

// searchFields are the indexed fields in engine order, with their boosts.
var searchFields = []struct {
	name  string
	boost float64
}{{"name", 3}, {"title", 3}, {"keywords", 2}, {"description", 1}, {"author", 1}, {"taxonomy", 1}}

// Engine weights of MiniSearch's defaults and DSH's options.
const (
	prefixWeight = 0.375
	fuzzyWeight  = 0.45
	bm25K        = 1.2
	bm25B        = 0.7
	bm25D        = 0.5
	maxFuzzy     = 2
	fuzzyRatio   = 0.2
)

// textEngine is the built text index: per term, per field, per document,
// the term frequency.
type textEngine struct {
	terms          map[string][]map[int]int
	termList       []string
	fieldLengths   [][]int
	avgFieldLength []float64
	documentCount  int
}

// termResult is one document's running score and matched query terms.
type termResult struct {
	score float64
	terms []string
}

// utf16Len is JavaScript's `string.length`.
func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

// levenshtein is the edit distance in UTF-16 code units.
func levenshtein(a, b []uint16) int {
	previous := make([]int, len(b)+1)
	current := make([]int, len(b)+1)
	for j := range previous {
		previous[j] = j
	}
	for i := 1; i <= len(a); i++ {
		current[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			current[j] = min(previous[j]+1, current[j-1]+1, previous[j-1]+cost)
		}
		previous, current = current, previous
	}
	return previous[len(b)]
}

func newTextEngine(documents [][]string) *textEngine {
	engine := &textEngine{terms: map[string][]map[int]int{}, avgFieldLength: make([]float64, len(searchFields))}
	for id, fields := range documents {
		engine.documentCount++
		lengths := make([]int, len(searchFields))
		for fieldID, value := range fields {
			tokens := searchTerms(value)
			unique := map[string]bool{}
			for _, token := range tokens {
				unique[token] = true
			}
			lengths[fieldID] = len(unique)
			count := float64(engine.documentCount - 1)
			engine.avgFieldLength[fieldID] = (engine.avgFieldLength[fieldID]*count + float64(len(unique))) / (count + 1)
			for _, token := range tokens {
				term := processTerm(token)
				if term == "" {
					continue
				}
				byField, ok := engine.terms[term]
				if !ok {
					byField = make([]map[int]int, len(searchFields))
					engine.terms[term] = byField
					engine.termList = append(engine.termList, term)
				}
				if byField[fieldID] == nil {
					byField[fieldID] = map[int]int{}
				}
				byField[fieldID][id]++
			}
		}
		engine.fieldLengths = append(engine.fieldLengths, lengths)
	}
	return engine
}

func (e *textEngine) bm25(termFreq, matching, fieldLength int, avgFieldLength float64) float64 {
	invDocFreq := math.Log(1 + (float64(e.documentCount-matching)+0.5)/(float64(matching)+0.5))
	return invDocFreq * (bm25D + float64(termFreq)*(bm25K+1)/(float64(termFreq)+bm25K*(1-bm25B+bm25B*float64(fieldLength)/avgFieldLength)))
}

// termResults adds one derived term's matches to results.
func (e *textEngine) termResults(sourceTerm, derivedTerm string, weight float64, results map[int]*termResult) {
	byField := e.terms[derivedTerm]
	if byField == nil {
		return
	}
	for fieldID, field := range searchFields {
		frequencies := byField[fieldID]
		if frequencies == nil {
			continue
		}
		matching := len(frequencies)
		for docID, termFreq := range frequencies {
			raw := e.bm25(termFreq, matching, e.fieldLengths[docID][fieldID], e.avgFieldLength[fieldID])
			weighted := weight * field.boost * raw
			if result, ok := results[docID]; ok {
				result.score += weighted
				if !slices.Contains(result.terms, sourceTerm) {
					result.terms = append(result.terms, sourceTerm)
				}
			} else {
				results[docID] = &termResult{score: weighted, terms: []string{sourceTerm}}
			}
		}
	}
}

// query runs one query term: exact, prefix, and fuzzy matches.
func (e *textEngine) query(term string) map[int]*termResult {
	results := map[int]*termResult{}
	e.termResults(term, term, 1, results)
	length := utf16Len(term)
	maxDistance := 0
	if length >= 4 {
		maxDistance = min(maxFuzzy, int(math.Round(float64(length)*fuzzyRatio)))
	}
	prefixed := map[string]bool{}
	for _, candidate := range e.termList {
		if !strings.HasPrefix(candidate, term) {
			continue
		}
		prefixed[candidate] = true
		distance := utf16Len(candidate) - length
		if distance == 0 {
			continue
		}
		candidateLength := float64(utf16Len(candidate))
		e.termResults(term, candidate, prefixWeight*candidateLength/(candidateLength+0.3*float64(distance)), results)
	}
	if maxDistance > 0 {
		units := utf16.Encode([]rune(term))
		for _, candidate := range e.termList {
			if prefixed[candidate] {
				// A prefix match is always scored as a prefix result.
				continue
			}
			other := utf16.Encode([]rune(candidate))
			if diff := len(other) - len(units); diff > maxDistance || -diff > maxDistance {
				continue
			}
			distance := levenshtein(units, other)
			if distance == 0 || distance > maxDistance {
				continue
			}
			e.termResults(term, candidate, fuzzyWeight*float64(len(other))/(float64(len(other))+float64(distance)), results)
		}
	}
	return results
}

// search is the engine's `search(text)`: every query term must match, and a
// document's score is its summed score times its matched query terms.
func (e *textEngine) search(text string) map[int]float64 {
	var terms []string
	for _, token := range searchTerms(text) {
		if term := processTerm(token); term != "" {
			terms = append(terms, term)
		}
	}
	if len(terms) == 0 {
		return map[int]float64{}
	}
	combined := e.query(terms[0])
	for _, term := range terms[1:] {
		next := e.query(term)
		merged := map[int]*termResult{}
		for docID, result := range next {
			existing, ok := combined[docID]
			if !ok {
				continue
			}
			for _, source := range result.terms {
				if !slices.Contains(existing.terms, source) {
					existing.terms = append(existing.terms, source)
				}
			}
			existing.score += result.score
			merged[docID] = existing
		}
		combined = merged
	}
	scores := make(map[int]float64, len(combined))
	for docID, result := range combined {
		quality := len(result.terms)
		if quality == 0 {
			quality = 1
		}
		scores[docID] = result.score * float64(quality)
	}
	return scores
}

// MarketSelection is the search order and filters of a query, without
// paging.
type MarketSelection struct {
	Text     *string
	Category *string
	Labels   []string
	Sort     MarketSort
}

// MarketSearch matches queries against one index; the text index is built on
// the first query with text.
type MarketSearch struct {
	index *pmi.MarketIndex
	once  sync.Once
	built *textEngine
}

// NewMarketSearch searches a validated index.
func NewMarketSearch(index *pmi.MarketIndex) *MarketSearch { return &MarketSearch{index: index} }

func (s *MarketSearch) engine() *textEngine {
	s.once.Do(func() {
		categories, labels := s.index.Metadata.Categories, s.index.Metadata.Labels
		// ParseMarketIndex accepts only declared category and label ids.
		title := func(declarations pmi.Record[pmi.MarketDeclaration], id string) []string {
			declaration, _ := declarations.Get(id)
			return variants(&declaration.Title)
		}
		documents := make([][]string, 0, len(s.index.Plugins))
		for _, plugin := range s.index.Plugins {
			var taxonomy []string
			if plugin.Metadata.Category != "" {
				taxonomy = append(taxonomy, title(categories, plugin.Metadata.Category)...)
			}
			for _, label := range plugin.Metadata.Labels {
				taxonomy = append(taxonomy, title(labels, label)...)
			}
			documents = append(documents, []string{
				plugin.Name,
				strings.Join(variants(plugin.Title), "\n"),
				strings.Join(plugin.Metadata.Keywords, "\n"),
				strings.Join(variants(plugin.Description), "\n"),
				plugin.Author,
				strings.Join(taxonomy, "\n"),
			})
		}
		s.built = newTextEngine(documents)
	})
	return s.built
}

// Select selects and orders the plugins matching a query: every matching
// plugin in result order.
func (s *MarketSearch) Select(selection MarketSelection) []pmi.MarketPlugin {
	plugins := s.index.Plugins
	text := ""
	if selection.Text != nil {
		text = *selection.Text
	}
	scores := map[int]float64{}
	var positions []int
	if len(searchTerms(text)) == 0 {
		positions = make([]int, len(plugins))
		for position := range plugins {
			positions[position] = position
		}
	} else {
		scores = s.engine().search(text)
		for position := range scores {
			positions = append(positions, position)
		}
		slices.Sort(positions)
	}
	matching := positions[:0:0]
	for _, position := range positions {
		metadata := plugins[position].Metadata
		if selection.Category != nil && metadata.Category != *selection.Category {
			continue
		}
		every := true
		for _, label := range selection.Labels {
			if !slices.Contains(metadata.Labels, label) {
				every = false
				break
			}
		}
		if every {
			matching = append(matching, position)
		}
	}
	ordered := s.order(matching, selection.Sort, scores)
	result := make([]pmi.MarketPlugin, len(ordered))
	for i, position := range ordered {
		result[i] = plugins[position]
	}
	return result
}

func (s *MarketSearch) order(positions []int, sort MarketSort, scores map[int]float64) []int {
	switch sort.Kind {
	case SortRelevance:
		slices.SortStableFunc(positions, func(a, b int) int {
			if d := scores[b] - scores[a]; d != 0 {
				if d > 0 {
					return 1
				}
				return -1
			}
			return a - b
		})
		return positions
	case SortPublished, SortKey:
		value := func(position int) (float64, bool) {
			plugin := s.index.Plugins[position]
			if sort.Kind == SortPublished {
				latest := math.Inf(-1)
				for _, version := range plugin.Versions {
					latest = math.Max(latest, float64(version.PublishTimestamp))
				}
				return latest, true
			}
			return plugin.Metadata.SortKeys.Get(sort.ID)
		}
		sign := -1.0
		if sort.Direction == "asc" {
			sign = 1
		}
		type item struct {
			position int
			value    float64
			has      bool
		}
		items := make([]item, len(positions))
		for i, position := range positions {
			v, ok := value(position)
			items[i] = item{position, v, ok}
		}
		slices.SortStableFunc(items, func(a, b item) int {
			if !a.has || !b.has {
				if a.has == b.has {
					return a.position - b.position
				}
				if !a.has {
					return 1
				}
				return -1
			}
			if d := (a.value - b.value) * sign; d != 0 {
				if d > 0 {
					return 1
				}
				return -1
			}
			return a.position - b.position
		})
		for i, entry := range items {
			positions[i] = entry.position
		}
		return positions
	}
	// `index`; the Gateway validates `sort` against the closed union.
	return positions
}
