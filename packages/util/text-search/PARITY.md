status: done

# PARITY — packages/util/text-search

DSH: `packages/util/text-search` (`@deepseek-ai/dsh-util-text-search` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| npm `fuzzysort` 4.0.2 (`prepare`, `single`) | `fuzzysort.go` (Go-only glue) |
| JS `normalize` / `toLowerCase` / `\p{…}` classes | `unicode.go` + generated `unicode_tables.go` (Go-only glue) |
| `tests/text-search.spec.ts` | `text_search_test.go` |
| — | `oracle_test.go`: fuzzysort scores/indexes, search rankings and normalization against Node output in `testdata/` |

## Deviations

1. **API shape.** `TextSearchIndex<T>` → generic `*TextSearchIndex[T]` (`NewTextSearchIndex(items,
   keys)`, `Update`, `Search`); `localizedValues` → `LocalizedValues(*LocalizedText)` (nil =
   `undefined`). `SearchKeys` fields are `[]string`; DSH's `undefined` entries are expressed as `""`,
   which is skipped exactly like DSH's empty values. `Search` returns the build slice itself for a
   blank query, as DSH returns the same array.
2. **Concurrency.** DSH mutates prepared names lazily (word starts, fuzzysort targets) on a single
   thread; Go guards each prepared name with a mutex so `Search` is safe for concurrent use.
3. **fuzzysort** is transcribed for the paths `single()` reaches (single-char, two-char, general and
   multi-word `algorithmSpaces` matching, scoring, remapping, normalizeScore); strings are UTF-16 code
   unit arrays so offsets equal JavaScript's. The `go`/snapshot/highlight/keys APIs are not ported.
   Where lowercasing lengthens a target (e.g. `İ`), an out-of-range next-beginning read is treated as
   the end instead of JavaScript's `undefined` arithmetic.
4. **Unicode data.** Character classes (`\p{L}`, `\p{N}`, `\p{Lu}`, `\p{Ll}`, `Cased`,
   `Case_Ignorable`, Script_Extensions Han/Hiragana/Katakana/Hangul) and `toLowerCase` mappings are
   generated from Node 24 (Unicode 17.0) into `unicode_tables.go`. NFKD/NFKC use
   `golang.org/x/text/unicode/norm`, whose go1.27 tables are Unicode 17.0 — the same edition as Node
   24. Verified identical to Node's `String.prototype.normalize` for every code point (single and
   NFKD/NFKC) plus 3 072 base+mark+mark sequences; the former hand-rolled Unicode 15.1 tables differed
   on 57 code points added in Unicode 16–17 (samples kept in `testdata/normalize_node.json`).
   Final_Sigma lowercasing is implemented. Regenerate `unicode_tables.go` with the generator described
   in its header if DSH's Node moves to a newer Unicode.
