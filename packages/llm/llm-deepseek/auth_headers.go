// Port of DSH packages/llm/llm-deepseek/src/auth-headers.ts.
//
// Deterministic serialization of credential headers for credential-scoped
// caches.

package llmdeepseek

import (
	"slices"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

// SerializeAuthHeaders serializes credential headers so caches scoped by
// credential digest the same credential to the same value whatever the header
// order (`JSON.stringify` of the entries sorted by `localeCompare`). The
// result is hash input only: never persist or log it.
func SerializeAuthHeaders(headers map[string]string) string {
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	collator := collate.New(language.Und)
	slices.SortStableFunc(names, func(a, b string) int { return collator.CompareString(a, b) })
	entries := make([]any, 0, len(names))
	for _, name := range names {
		entries = append(entries, []any{name, headers[name]})
	}
	return string(mustJSJSON(entries))
}
