// Port of DSH packages/web/web-search-deepseek/src/types.ts.
//
// Provider-private wire types for DeepSeek's Anthropic-compatible Messages
// API. A citeable result item may carry its own excerpt; citation excerpts
// arrive in separate blocks, and the provider joins them to items by URL.
// These types do not create a dependency on `ctx.llm`.

package websearchdeepseek

import "encoding/json"

// WebSearchResultItem is a `web_search_result` item inside a
// `web_search_tool_result` block. Nil pointers are absent or null fields.
type WebSearchResultItem struct {
	Type string  `json:"type"`
	URL  *string `json:"url"`
	// Title is the optional page title.
	Title *string `json:"title"`
	// PageAge is the provider-supplied page age/recency string (mapped to
	// `publishedAt`).
	PageAge *string `json:"page_age"`
	// Snippet is an excerpt of the page, when the endpoint returns one with
	// the item.
	Snippet *string `json:"snippet"`
}

// WebSearchToolResultBlock is a `web_search_tool_result` content block: the
// citeable result shape.
type WebSearchToolResultBlock struct {
	Type    string                `json:"type"`
	Content []WebSearchResultItem `json:"content"`
}

// CitationLocation is one citation location inside a `text` block (the
// snippet source).
type CitationLocation struct {
	Type      string  `json:"type,omitempty"`
	URL       *string `json:"url"`
	CitedText *string `json:"cited_text"`
}

// TextBlock is a `text` content block: the model's prose plus per-URL
// citations.
type TextBlock struct {
	Type      string             `json:"type"`
	Text      *string            `json:"text"`
	Citations []CitationLocation `json:"citations"`
}

// ContentBlock is any content block, kept raw; only `web_search_tool_result`
// and `text` are consumed.
type ContentBlock = json.RawMessage

// AnthropicResponse is DeepSeek's Anthropic Messages response envelope.
type AnthropicResponse struct {
	Content []ContentBlock `json:"content"`
}

// AnthropicError is DeepSeek's error response envelope (best-effort; fields
// vary): `error` is a string or `{message}`.
type AnthropicError struct {
	Error   json.RawMessage `json:"error"`
	Message *string         `json:"message"`
}
