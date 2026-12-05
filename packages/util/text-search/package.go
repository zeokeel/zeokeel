// Package textsearch is the Go port of DSH packages/util/text-search
// (@deepseek-ai/dsh-util-text-search): multilingual fuzzy search over an
// in-memory list (TextSearchIndex), with fuzzysort 4.0.2 word-start
// subsequence scoring and case-, width- and diacritic-insensitive matching.
//
// The package is a plain library (DSH exports no Cordis plugin from it), so it
// registers no Loader row.
package textsearch

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-util-text-search"
