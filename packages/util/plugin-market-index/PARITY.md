status: done

# PARITY — packages/util/plugin-market-index

DSH: `packages/util/plugin-market-index` (`@deepseek-ai/dsh-plugin-market-index` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `src/types.ts` | `types.go` |
| `src/source.ts` (`./source` subpath) | `source.go` |
| npm `semver` 7.8.5 (`validRange`, `rcompare`) | `semver.go` (Go-only glue) |
| WHATWG `URL` / `URLSearchParams` | `whatwg_url.go` (Go-only glue) |
| `JSON.parse` key order | `json_value.go` (Go-only glue) |
| `tests/plugin-market-index.spec.ts` | `plugin_market_index_test.go` |
| `tests/source.spec.ts` | `source_test.go` |
| — | `semver_test.go`, `whatwg_url_test.go` (against Node outputs in `testdata/`) |

## Deviations

1. **Input.** `ParseMarketIndex(value any, indexURL)` validates a parsed document: `*JSONObject` (from
   `DecodeJSON`, which keeps JavaScript own-key order) or encoding/json's `map[string]any` (no
   insertion order: array-index keys first, then sorted). `ParseMarketIndexJSON(data, url)` is
   `parseMarketIndex(JSON.parse(data), url)`. Numbers must be `float64`, as `JSON.parse` yields.
2. **Records.** `Readonly<Record<string, T>>` → `Record[T]` (ordered; `Keys/Get/Has/Len`;
   marshals as an object). Optional members are `""`/nil + `omitempty`, so JSON output equals DSH's.
   `MarketSource` is one struct with `Type` `npm`/`git`.
3. **Errors.** `MarketIndexError{Path, Reason}`; message `"<path> <reason>"` verbatim. A version
   semver itself cannot represent (component > 2^53−1) fails with semver's TypeError text as a plain
   error, as DSH throws from the sort.
4. **Names.** `marketInstallTarget` → `MarketInstallTargetOf` and `gitMarketIndexSource` →
   `GitMarketIndexSourceOf` (Go cannot share a name with the `MarketInstallTarget` /
   `GitMarketIndexSource` types); `gitMarketIndexSource(input, path?, ref?)` takes `""` for absent.
   `parseGitMarketIndexSource` returns `(GitMarketIndexSource, error)` with DSH's messages; a URL
   `new URL` rejects reports `Invalid URL`.
5. **`semver`.** Only `validRange` and `rcompare` (strict mode) are reimplemented, transcribing
   node-semver 7.8.5's ReDoS-safe regexes and range desugaring; verified against Node output.
6. **`URL`.** A WHATWG URL parser was written for this package (special/non-special schemes, file,
   relative resolution, dot segments, percent-encode sets, IPv4/IPv6 hosts, opaque hosts, origin,
   `pathname`/`search` setters, `URLSearchParams` get/getAll/set). IDNA is the URL Standard's
   "domain to ASCII" (ASCII hosts without `xn--` labels are only lowercased) over
   `golang.org/x/net/idna` UTS #46 (non-transitional, CheckHyphens/UseSTD3ASCIIRules/VerifyDnsLength
   off, CheckJoiners on). Two gaps in x/net were closed to match Node (ada): a label mapping to exactly
   `xn--` fails, and the Bidi check is ada's (only labels starting with R/AL are checked, against RFC
   5893 rules 2–4) instead of x/net's full RFC 5893 rule, which rejects hosts Node accepts (e.g.
   `١٢.example`, `aא.example`). Verified against Node output (`testdata/url_node.json`, incl. 66 IDNA
   cases).
7. JavaScript `\s` is spelled out in regexes where Go's `\s` (ASCII only) would differ.
