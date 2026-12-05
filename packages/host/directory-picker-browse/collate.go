// Go-only helper for DSH packages/host/directory-picker-browse/src/index.ts:
// String.prototype.localeCompare with no locale argument, i.e. ICU collation
// for the process's default locale, over golang.org/x/text/collate.

package directorypickerbrowse

import (
	"bytes"
	"os"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"
)

type collator struct {
	mu    sync.Mutex
	full  *collate.Collator
	loose *collate.Collator
	// reorder is CLDR's script reordering for the locale, which x/text does
	// not apply: these scripts' letters sort before all other letters, in
	// this order.
	reorder []*unicode.RangeTable
	// hanIterationMark: U+3005 sorts as Han (zh-Hant stroke order) rather
	// than with the symbols.
	hanIterationMark bool
	buf              collate.Buffer
}

var (
	collatorOnce    sync.Once
	defaultCollator *collator
)

// kana is CLDR's Kana reorder group (Hiragana and Katakana).
var kana = &unicode.RangeTable{}

func newCollator(tag language.Tag) *collator {
	c := &collator{full: collate.New(tag), loose: collate.New(tag, collate.Loose)}
	base, _ := tag.Base()
	switch base.String() {
	case "zh":
		c.reorder = []*unicode.RangeTable{unicode.Han}
		if script, _ := tag.Script(); script.String() == "Hant" {
			c.reorder = append(c.reorder, unicode.Bopomofo)
			c.hanIterationMark = true
		}
	case "ja":
		c.reorder = []*unicode.RangeTable{unicode.Latin, kana, unicode.Han}
	case "ko":
		c.reorder = []*unicode.RangeTable{unicode.Hangul, unicode.Han}
	}
	return c
}

// defaultLocaleFromEnv is ICU's default locale on POSIX: the first of LC_ALL,
// LC_MESSAGES and LANG that is set (even empty, which is the root locale),
// "C"/"POSIX" when none is, which ICU maps to en-US.
func defaultLocaleFromEnv() language.Tag {
	id, ok := "", false
	for _, name := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if id, ok = os.LookupEnv(name); ok {
			break
		}
	}
	if !ok {
		id = "C"
	}
	return posixLocaleTag(id)
}

func posixLocaleTag(id string) language.Tag {
	if i := strings.IndexAny(id, ".@"); i >= 0 {
		id = id[:i]
	}
	switch id {
	case "":
		return language.Und
	case "C", "POSIX":
		return language.AmericanEnglish
	}
	tag, err := language.Parse(strings.ReplaceAll(id, "_", "-"))
	if err != nil {
		return language.Und
	}
	return tag
}

func getCollator() *collator {
	collatorOnce.Do(func() { defaultCollator = newCollator(defaultLocale()) })
	return defaultCollator
}

// localeCompare is `a.localeCompare(b)` in the default locale.
func localeCompare(a, b string) int { return getCollator().compare(a, b) }

func (c *collator) compare(a, b string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.reorder) > 0 {
		pa, pb := c.primaries(a), c.primaries(b)
		for i := 0; i < len(pa) && i < len(pb); i++ {
			if pa[i].group != pb[i].group {
				if pa[i].group < pb[i].group {
					return -1
				}
				return 1
			}
			if !bytes.Equal(pa[i].key, pb[i].key) {
				break
			}
		}
	}
	return c.full.CompareString(a, b)
}

type primary struct {
	group int
	key   []byte
}

// primaries is each code point's loose key with its reorder group: 0 for
// non-letters (spaces, punctuation, symbols, digits — ICU's special groups,
// never reordered), 1… for the locale's reordered scripts, and after them
// every other letter.
func (c *collator) primaries(s string) []primary {
	var out []primary
	for _, r := range s {
		c.buf.Reset()
		key := c.loose.KeyFromString(&c.buf, string(r))
		if len(key) == 0 {
			continue
		}
		out = append(out, primary{c.group(r), bytes.Clone(key)})
	}
	return out
}

func (c *collator) group(r rune) int {
	// U+30FC KATAKANA-HIRAGANA PROLONGED SOUND MARK and U+3005 IDEOGRAPHIC
	// ITERATION MARK sort with symbols in ICU.
	if r == 0x30fc || r == 0x3005 && !c.hanIterationMark {
		return 0
	}
	if base := []rune(norm.NFKD.String(string(r))); len(base) > 0 {
		r = base[0] // Ⅻ, Ⓐ, ａ sort as their Latin letters
	}
	if !unicode.IsLetter(r) && !unicode.Is(unicode.Nl, r) {
		return 0
	}
	for i, table := range c.reorder {
		if unicode.Is(table, r) || table == kana && (unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r)) {
			return 1 + i
		}
	}
	return 1 + len(c.reorder)
}
