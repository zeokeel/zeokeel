// Port of DSH packages/web/web/src/types.ts.
//
// Vocabulary for the web capability seam (`ctx.web`). Search and fetch
// deliberately share one seam so provider selection, cancellation, errors,
// and product configuration have one owner, while retaining separate request
// and result types.

package web

import (
	"context"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	packagemanifest "github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

// EventProvidersChanged fires after each committed registry mutation (one
// provider registered, or its registration disposed). Payload-free;
// consumers re-read ListProviders. Mode: emit.
const EventProvidersChanged = "web/providers-changed"

// LocalizedText is the picker description shape (`@deepseek-ai/dsh-package-manifest`).
type LocalizedText = packagemanifest.LocalizedText

// WebSearchRequest is what one search-capable backend is asked to search.
type WebSearchRequest struct {
	Query string `json:"query"`
	// MaxResults bounds returned sources; the seam truncates to it. Nil = no bound.
	MaxResults *int `json:"maxResults,omitempty"`
	// LLMProvider is the provider route id of the model request this search
	// serves; "" = the search serves no model request.
	LLMProvider string `json:"llmProvider,omitempty"`
}

// WebSearchResult is a normalized search outcome.
type WebSearchResult struct {
	// Content is optional provider-generated answer text or summary.
	Content *string `json:"content,omitempty"`
	// Sources are the citeable sources, truncated to the request's MaxResults.
	Sources []WebSearchSource `json:"sources"`
	// Truncated is true when the seam dropped sources to honor MaxResults.
	Truncated bool `json:"truncated"`
}

// WebSearchSource is one citeable source.
type WebSearchSource struct {
	URL         string `json:"url"`
	Title       string `json:"title,omitempty"`
	Snippet     string `json:"snippet,omitempty"`
	Summary     string `json:"summary,omitempty"`
	PublishedAt string `json:"publishedAt,omitempty"`
}

// WebFetchRequest is what one fetch-capable backend is asked to retrieve.
type WebFetchRequest struct {
	URL string `json:"url"`
}

// WebFetchResult is a normalized fetch outcome; a non-2xx response is a
// result, not an error.
type WebFetchResult struct {
	URL        string       `json:"url"`
	StatusCode int          `json:"statusCode"`
	Body       WebFetchBody `json:"body"`
	Truncated  bool         `json:"truncated"`
}

// WebFetchBody is the decoded body; Kind is the closed union "html" | "text".
type WebFetchBody struct {
	Kind    string `json:"kind"`
	Content string `json:"content"`
}

// WebSearchProvider is a search-capable backend.
type WebSearchProvider interface {
	ID() string
	// Available is a cheap local usability check; must not make network calls.
	Available() bool
	// Search runs one search; honor ctx for cancellation.
	Search(ctx context.Context, request WebSearchRequest) (WebSearchResult, error)
}

// WebFetchProvider is a fetch-capable backend.
type WebFetchProvider interface {
	ID() string
	Available() bool
	Fetch(ctx context.Context, request WebFetchRequest) (WebFetchResult, error)
}

// Titled is the optional display name of a provider (DSH `title?`).
type Titled interface{ Title() string }

// Described is the optional picker description of a provider (DSH `description?`).
type Described interface{ Description() LocalizedText }

// Readier is the optional credential check of a provider (DSH `ready?`).
// It checks configuration only and must not make network calls.
type Readier interface {
	Ready(ctx context.Context, llmProvider string) (bool, error)
}

// WebProviderInfo is one registered provider as listed by WebProviderList.
type WebProviderInfo struct {
	ID          string         `json:"id"`
	Title       string         `json:"title,omitempty"`
	Description *LocalizedText `json:"description,omitempty"`
}

// WebProviderList is every currently registered provider, each list in
// registration order; availability does not filter the lists.
type WebProviderList struct {
	Search []WebProviderInfo `json:"search"`
	Fetch  []WebProviderInfo `json:"fetch"`
}

// WebError is the typed web error with a machine-routable open-string code.
type WebError struct{ *dsherror.HarnessError }

// NewWebError builds a WebError (DSH `new WebError(message, code)`).
func NewWebError(message, code string) *WebError {
	return &WebError{dsherror.Named("WebError", message, code, nil)}
}
