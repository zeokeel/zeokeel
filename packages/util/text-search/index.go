// Port of DSH packages/util/text-search/src/index.ts.
//
// Multilingual fuzzy search over an in-memory list.
//
// A TextSearchIndex prepares every key of a list once, then answers any
// number of queries over that list. `fuzzy` keys (names, titles, labels,
// readable ids) match as substrings or as fuzzysort subsequences that start at
// a word start, so `cpt` finds `compact` while `fab` does not match inside
// `Refactor build`. `substring` keys (descriptions, prompts, paths, opaque
// ids) match only as a contiguous substring of each query term: a subsequence
// scattered across a long sentence is noise. Every key may carry several
// values, such as every language of a localized title. Both key kinds ignore
// case, width (NFKC), U+0300–U+036F diacritics, and the stroke of letters such
// as `ł` and `ø`. Matching requires every whitespace-separated query term to
// match some key of the item.
//
// Each term scores by its best tier: a fuzzy-key prefix, then a fuzzy-key
// substring, then a fuzzy subsequence ordered by fuzzysort score, then a
// substring-key hit. Equal scores keep the build order, so a term that
// prefixes every name leaves the list in product order.

package textsearch

import (
	"math"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	pm "github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

// SearchKeys is the text one item offers to a search; empty values never
// match (DSH also skips `undefined`, which Go callers express as "").
type SearchKeys struct {
	// Fuzzy is short identifying text matched as substrings or word-start
	// fuzzy subsequences, ranked first: names, titles, labels, readable ids.
	Fuzzy []string
	// Substring is longer text and opaque ids matched only as contiguous
	// substrings: descriptions, prompts, paths, UUIDs.
	Substring []string
}

// Tier bases; a fuzzy subsequence hit adds its fuzzysort score in [0, 1) to
// its base.
const (
	fuzzyPrefix      = 4
	fuzzySubstring   = 3
	fuzzySubsequence = 2
	substringTier    = 1
)

// LocalizedValues is every language of a localized value: the plain string,
// or every locale's value; none when text is nil.
func LocalizedValues(text *pm.LocalizedText) []string {
	if text == nil {
		return []string{}
	}
	return text.Values()
}

// codePointAt is the code point starting at UTF-16 offset index, which
// callers keep inside text (a lone surrogate reads as itself).
func codePointAt(text []uint16, index int) rune {
	c := rune(text[index])
	if c >= 0xd800 && c <= 0xdbff && index+1 < len(text) && text[index+1] >= 0xdc00 && text[index+1] <= 0xdfff {
		return (c-0xd800)<<10 + (rune(text[index+1]) - 0xdc00) + 0x10000
	}
	return c
}

// codePointBefore is the code point ending just before UTF-16 offset index.
func codePointBefore(text []uint16, index int) rune {
	low := text[index-1]
	start := index - 1
	if low >= 0xdc00 && low <= 0xdfff && index >= 2 {
		start = index - 2
	}
	return codePointAt(text, start)
}

// wordStart reports whether the code point at UTF-16 offset index starts a
// word: after a separator, at a camel-case hump, or in an unspaced script.
func wordStart(text []uint16, index int) bool {
	if index == 0 {
		return true
	}
	char := codePointAt(text, index)
	previous := codePointBefore(text, index)
	return !isWordChar(previous) || isUnspaced(char) || (isUpper(char) && isLower(previous))
}

func isPrintableASCII(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] < 0x20 || value[i] > 0x7e {
			return false
		}
	}
	return true
}

// stroked maps letters with a built-in stroke that decomposition leaves
// intact to their base letter.
var stroked = map[rune]rune{
	'ø': 'o', 'Ø': 'O', 'ł': 'l', 'Ł': 'L', 'đ': 'd', 'Đ': 'D', 'ð': 'd', 'Ð': 'D', 'ı': 'i', 'ħ': 'h', 'Ħ': 'H', 'ŧ': 't', 'Ŧ': 'T',
}

// strip is the width- and diacritic-insensitive form that keeps case, so
// camel-case humps survive for word starts.
func strip(value string) string {
	// Printable ASCII has no width forms or combining marks, and most keys are
	// ASCII.
	if isPrintableASCII(value) {
		return value
	}
	// Combining diacritical marks; other scripts' combining marks, such as
	// kana voicing or Indic vowel signs, change the letter and stay.
	decomposed := nfkdRunes([]rune(value))
	kept := decomposed[:0]
	for _, r := range decomposed {
		if r < 0x300 || r > 0x36f {
			kept = append(kept, r)
		}
	}
	composed := composeRunes(nfkdRunes(kept))
	for i, r := range composed {
		if base, ok := stroked[r]; ok {
			composed[i] = base
		}
	}
	return string(composed)
}

// fold is the case-, width-, and diacritic-insensitive form used for
// substring tests.
func fold(value string) string { return jsLower(strip(value)) }

// preparedName is one fuzzy key prepared at build; word starts and fuzzysort
// targets fill in on first fuzzy attempt.
type preparedName struct {
	stripped string
	folded   string
	mu       sync.Mutex // guards the lazily filled fields and the targets' caches
	units    []uint16   // stripped as UTF-16
	starts   []int      // word-start UTF-16 offsets, nil until computed
	tails    map[int]*fzTarget
}

// preparedKeys is one item's keys prepared at build.
type preparedKeys struct {
	fuzzy     []*preparedName
	substring []string
}

// term is one query term in the two forms the tiers compare.
type term struct {
	stripped string
	units    []uint16
	folded   string
}

// preparations holds the prepared key strings of one index, by original
// string; an update reuses the entries its items still use.
type preparations struct {
	fuzzy     map[string]*preparedName
	substring map[string]string
}

// prepareKeys prepares one item's keys, reusing an earlier index's
// preparation of the same string; into receives every string the item uses.
func prepareKeys(keys SearchKeys, reuse, into *preparations) preparedKeys {
	var out preparedKeys
	for _, value := range keys.Fuzzy {
		if value == "" {
			continue
		}
		name, ok := into.fuzzy[value]
		if !ok && reuse != nil {
			name, ok = reuse.fuzzy[value]
		}
		if !ok {
			stripped := strip(value)
			name = &preparedName{stripped: stripped, folded: jsLower(stripped), tails: map[int]*fzTarget{}}
		}
		into.fuzzy[value] = name
		out.fuzzy = append(out.fuzzy, name)
	}
	for _, value := range keys.Substring {
		if value == "" {
			continue
		}
		folded, ok := into.substring[value]
		if !ok && reuse != nil {
			folded, ok = reuse.substring[value]
		}
		if !ok {
			folded = fold(value)
		}
		into.substring[value] = folded
		out.substring = append(out.substring, folded)
	}
	return out
}

func build[T any](items []T, keys func(item T) SearchKeys, reuse *preparations) ([]preparedKeys, *preparations) {
	prepared := &preparations{fuzzy: map[string]*preparedName{}, substring: map[string]string{}}
	out := make([]preparedKeys, len(items))
	for i, item := range items {
		out[i] = prepareKeys(keys(item), reuse, prepared)
	}
	return out, prepared
}

// inOrder reports whether every character of term occurs in text in order; a
// cheap filter before fuzzysort.
func inOrder(term, text string) bool {
	at := 0
	for _, char := range term {
		found := strings.IndexRune(text[at:], char)
		if found == -1 {
			return false
		}
		at += found + utf8.RuneLen(char)
	}
	return true
}

// fuzzyNameScore is the best fuzzysort score of a term over the subsequences
// of name that start at a word start. fuzzysort reports one alignment per
// target, so each word start whose character equals the term's first
// character is tried as its own target.
func fuzzyNameScore(t term, name *preparedName) (float64, bool) {
	if !inOrder(t.folded, name.folded) {
		return 0, false
	}
	name.mu.Lock()
	defer name.mu.Unlock()
	if name.starts == nil {
		name.units = toU16(name.stripped)
		starts := []int{}
		index := 0
		for _, char := range name.stripped {
			if wordStart(name.units, index) {
				starts = append(starts, index)
			}
			if char >= 0x10000 {
				index += 2
			} else {
				index++
			}
		}
		name.starts = starts
	}
	first := jsLower(string(codePointAt(t.units, 0)))
	best, found := 0.0, false
	for _, start := range name.starts {
		if jsLower(string(codePointAt(name.units, start))) != first {
			continue
		}
		tail, ok := name.tails[start]
		if !ok {
			tail = fzPrepare(name.units[start:])
			name.tails[start] = tail
		}
		result := fzSingle(t.units, tail)
		if result != nil && wordStart(name.units, start+result.indexes[0]) {
			if !found || result.score > best {
				best = result.score
			}
			found = true
		}
	}
	return best, found
}

// termScore is the best score of one term over one item's keys; ok=false
// when no key matches.
func termScore(t term, keys preparedKeys) (float64, bool) {
	best, found := 0.0, false
	take := func(score float64) {
		if !found || score > best {
			best = score
		}
		found = true
	}
	for _, name := range keys.fuzzy {
		at := strings.Index(name.folded, t.folded)
		switch {
		case at == 0:
			take(fuzzyPrefix)
		case at > 0:
			take(fuzzySubstring)
		default:
			// A fuzzysort score of 1 is reserved for exact matches, which the
			// prefix tier already took.
			if score, ok := fuzzyNameScore(t, name); ok {
				take(fuzzySubsequence + math.Min(score, 0.99))
			}
		}
	}
	for _, text := range keys.substring {
		if strings.Contains(text, t.folded) {
			take(substringTier)
		}
	}
	return best, found
}

// TextSearchIndex is a search index over one list. NewTextSearchIndex
// prepares every key of every item; Search then answers queries without
// re-reading the items or their keys. An index holds its list by reference
// and never changes: callers must not mutate the list or its items, and call
// Update with a new list when the list or any item's keys change. Search is
// safe for concurrent use.
type TextSearchIndex[T any] struct {
	items        []T
	keys         []preparedKeys
	preparations *preparations
}

// NewTextSearchIndex prepares every key of every item. items are the
// candidates in their display order, which ties keep; keys is called once per
// item here.
func NewTextSearchIndex[T any](items []T, keys func(item T) SearchKeys) *TextSearchIndex[T] {
	prepared, preps := build(items, keys, nil)
	return &TextSearchIndex[T]{items: items, keys: prepared, preparations: preps}
}

// Update builds the index of a changed list. Items added, removed,
// reordered, or changed are all expressed by the complete new list; a key
// string that this index already prepared is reused instead of prepared
// again, and strings no item uses any more are not carried over. This index
// stays valid.
func (x *TextSearchIndex[T]) Update(items []T, keys func(item T) SearchKeys) *TextSearchIndex[T] {
	prepared, preps := build(items, keys, x.preparations)
	return &TextSearchIndex[T]{items: items, keys: prepared, preparations: preps}
}

// Search filters and ranks the indexed items by a query. It returns the
// build list itself when the query is blank or holds only combining marks;
// otherwise the items matching every query term, best total score first and
// build order on ties.
func (x *TextSearchIndex[T]) Search(query string) []T {
	// A term made only of combining marks folds to nothing and constrains
	// nothing.
	var terms []term
	for _, raw := range splitSpaces(trimU16(toU16(query))) {
		text := fromU16(raw)
		t := term{stripped: strip(text), folded: fold(text)}
		if t.folded == "" {
			continue
		}
		t.units = toU16(t.stripped)
		terms = append(terms, t)
	}
	if len(terms) == 0 {
		return x.items
	}
	type ranked struct {
		index int
		score float64
	}
	var hits []ranked
	for index, itemKeys := range x.keys {
		score, matched := 0.0, true
		for _, t := range terms {
			hit, ok := termScore(t, itemKeys)
			if !ok {
				matched = false
				break
			}
			score += hit
		}
		if matched {
			hits = append(hits, ranked{index, score})
		}
	}
	slices.SortStableFunc(hits, func(left, right ranked) int {
		switch {
		case right.score > left.score:
			return 1
		case right.score < left.score:
			return -1
		}
		return left.index - right.index
	})
	out := make([]T, len(hits))
	for i, hit := range hits {
		out[i] = x.items[hit.index]
	}
	return out
}
