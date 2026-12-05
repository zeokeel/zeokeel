// Port of DSH packages/web/web-search-deepseek/src/provider.ts.
//
// DeepSeek search through an Anthropic-compatible Messages model call with
// the native `web_search_20250305` server tool. Each search costs a model
// turn, but returns structured result blocks; absence of those blocks is an
// error rather than a prose-scraping fallback. The wire format and HTTP client
// are provider-private and do not use `ctx.llm`.

package websearchdeepseek

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	packagemanifest "github.com/zeokeel/zeokeel/packages/util/package-manifest"
	"github.com/zeokeel/zeokeel/packages/web/web"
)

// DeepSeekProviderID is the stable id this provider registers under.
const DeepSeekProviderID = "deepseek-official"

// DeepSeekDefaultBaseURL is the default auxiliary-search endpoint, including
// `/v1`; `/messages` is appended. `$DEEPSEEK_SEARCH_BASE_URL` overrides it
// independently of the conversation adapter's endpoint.
const DeepSeekDefaultBaseURL = "https://api.deepseek.com/anthropic/v1"

// DeepSeekDefaultModel is the default Anthropic-format model name.
const DeepSeekDefaultModel = "deepseek-v4-flash"

// DeepSeekDefaultAPIVersion is the default `anthropic-version` header value.
const DeepSeekDefaultAPIVersion = "2023-06-01"

// DeepSeekDefaultMaxTokens is the default upper bound on generated tokens.
const DeepSeekDefaultMaxTokens = 4096

// DeepSeekDefaultMaxUses is the default maximum `web_search` server-tool uses
// per request.
const DeepSeekDefaultMaxUses = 5

// userAgent is the attribution header sent on every request.
const userAgent = "deepseek-harness/0.0.1"

// EventSearchLlmRequest is the Session event recording the secret-free
// auxiliary request before dispatch (DSH SessionEventMap augmentation).
const EventSearchLlmRequest = "web/deepseek-search-llm-request"

// DeepSeekSearchLlmRequest is the exact secret-free DeepSeek Messages request
// recorded immediately before one auxiliary search dispatch.
type DeepSeekSearchLlmRequest struct {
	// Endpoint is the fully resolved Messages endpoint.
	Endpoint string `json:"endpoint"`
	// APIVersion is the `anthropic-version` header value.
	APIVersion string `json:"apiVersion"`
	// Body is the exact JSON body sent to the provider.
	Body SearchRequestBody `json:"body"`
}

// SearchRequestBody is the Messages request body, in DSH field order.
type SearchRequestBody struct {
	Model     string              `json:"model"`
	MaxTokens float64             `json:"max_tokens"`
	Messages  []SearchUserMessage `json:"messages"`
	Tools     []SearchTool        `json:"tools"`
	// Thinking is always `disabled`: the generated text is discarded, so
	// reasoning tokens have no consumer. Nil means the field was omitted.
	Thinking *SearchThinking `json:"thinking,omitempty"`
}

// SearchUserMessage is the single user message of a search request.
type SearchUserMessage struct {
	Role    string              `json:"role"`
	Content []SearchTextContent `json:"content"`
}

// SearchTextContent is one text content block.
type SearchTextContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// SearchTool is the native `web_search` server tool.
type SearchTool struct {
	Type    string  `json:"type"`
	Name    string  `json:"name"`
	MaxUses float64 `json:"max_uses"`
}

// SearchThinking is the thinking mode of the auxiliary turn.
type SearchThinking struct {
	Type string `json:"type"`
}

// SearchAuth is the credential one search sends, tagged by its kind: the
// fields the search reads of an authorization `ctx.deepseekAuth` releases.
type SearchAuth struct {
	Kind    string
	Headers map[string]string
	// Reject invalidates a sent account sign-in after HTTP 401; nil when the
	// kind has no invalidation.
	Reject func() error
	// Revoked is done when the account signs out; nil when never withdrawn.
	Revoked context.Context
}

// DeepSeekSearchProviderOptions are resolved provider options (the plugin
// supplies credential and constant defaults).
type DeepSeekSearchProviderOptions struct {
	// Authorize releases the credential `ctx.deepseekAuth` binds to one
	// search endpoint; nil selects the literal key. A released credential
	// takes precedence over APIKey and is sent only through its headers.
	Authorize func(signal context.Context, endpoint string) (*SearchAuth, error)
	// APIKey is the literal DeepSeek API key ("" = none), sent when Authorize
	// releases no credential.
	APIKey string
	// APIKeyEnv is the credential reference named by missing-credential
	// diagnostics.
	APIKeyEnv credentials.CredentialRef
	// BaseURL is the endpoint base; `/messages` is appended.
	BaseURL string
	// Model is the Anthropic-format model name.
	Model string
	// APIVersion is the `anthropic-version` header value.
	APIVersion string
	// MaxTokens bounds generated tokens for the Messages request.
	MaxTokens float64
	// MaxUses bounds `web_search` server-tool uses per request.
	MaxUses float64
	// RecordRequest records the exact secret-free request immediately before
	// dispatch; an error prevents dispatch.
	RecordRequest func(signal context.Context, request DeepSeekSearchLlmRequest) error
}

// jsTypeError is a JavaScript TypeError raised by a malformed response shape.
type jsTypeError struct{ message string }

func (e *jsTypeError) Error() string     { return e.message }
func (e *jsTypeError) ErrorName() string { return "TypeError" }

// CitationSnippets builds a `url → cited_text` map from every `text` block's
// `citations[]` (first occurrence wins): the snippet source for a
// `web_search_result` item that carries no `snippet` of its own.
func CitationSnippets(blocks []ContentBlock) (map[string]string, error) {
	snippets := map[string]string{}
	for _, raw := range blocks {
		kind, err := blockType(raw)
		if err != nil {
			return nil, err
		}
		if kind != "text" {
			continue
		}
		var block TextBlock
		if err := json.Unmarshal(raw, &block); err != nil {
			return nil, &jsTypeError{"block.citations is not iterable"}
		}
		for _, cite := range block.Citations {
			if cite.URL == nil || *cite.URL == "" || cite.CitedText == nil || *cite.CitedText == "" {
				continue
			}
			if _, seen := snippets[*cite.URL]; !seen {
				snippets[*cite.URL] = *cite.CitedText
			}
		}
	}
	return snippets, nil
}

// blockType reads one block's `type`; a non-object block fails as reading a
// property of null/undefined does in JS.
func blockType(raw json.RawMessage) (string, error) {
	var block map[string]json.RawMessage
	if err := json.Unmarshal(raw, &block); err != nil || block == nil {
		return "", &jsTypeError{"Cannot read properties of null (reading 'type')"}
	}
	var kind string
	if value, ok := block["type"]; ok {
		_ = json.Unmarshal(value, &kind)
	}
	return kind, nil
}

// MapAnthropicResponse maps a DeepSeek Anthropic Messages response to a
// normalized search result: walks `web_search_tool_result` blocks for
// citeable `web_search_result` items, takes each item's own `snippet` or
// else its citation excerpt, and dedupes by `url`. The web service owns the
// final `maxResults` truncation, so `truncated` is always false here. It
// fails with WEB_PROVIDER_ERROR when native search produced no result block.
func MapAnthropicResponse(response AnthropicResponse) (web.WebSearchResult, error) {
	var resultBlocks []json.RawMessage
	for _, raw := range response.Content {
		kind, err := blockType(raw)
		if err != nil {
			return web.WebSearchResult{}, err
		}
		if kind == "web_search_tool_result" {
			resultBlocks = append(resultBlocks, raw)
		}
	}
	if len(resultBlocks) == 0 {
		return web.WebSearchResult{}, web.NewWebError(
			"DeepSeek returned no web_search_tool_result blocks; the request may not have triggered native web search",
			"WEB_PROVIDER_ERROR")
	}
	snippets, err := CitationSnippets(response.Content)
	if err != nil {
		return web.WebSearchResult{}, err
	}
	seen := map[string]bool{}
	sources := []web.WebSearchSource{}
	for _, raw := range resultBlocks {
		var block WebSearchToolResultBlock
		if err := json.Unmarshal(raw, &block); err != nil {
			return web.WebSearchResult{}, &jsTypeError{"block.content is not iterable"}
		}
		for _, item := range block.Content {
			if item.Type != "web_search_result" {
				continue
			}
			if item.URL == nil {
				return web.WebSearchResult{}, &jsTypeError{"Cannot read properties of undefined (reading 'length')"}
			}
			if *item.URL == "" || seen[*item.URL] {
				continue
			}
			seen[*item.URL] = true
			source := web.WebSearchSource{URL: *item.URL}
			if item.Title != nil {
				source.Title = *item.Title
			}
			if item.Snippet != nil && *item.Snippet != "" {
				source.Snippet = *item.Snippet
			} else {
				source.Snippet = snippets[*item.URL]
			}
			if item.PageAge != nil {
				source.PublishedAt = *item.PageAge
			}
			sources = append(sources, source)
		}
	}
	return web.WebSearchResult{Sources: sources, Truncated: false}, nil
}

// DeepSeekSearchProvider is the DeepSeek-backed search provider. HTTP
// redirects fail as WEB_PROVIDER_ERROR; failures after dispatch name the
// endpoint and tell the model how the user can configure it.
type DeepSeekSearchProvider struct {
	// resolveOptions yields the options for the NEXT operation, snapshotted
	// once at each operation's entry so one search never mixes two sections.
	resolveOptions func() DeepSeekSearchProviderOptions
}

var _ web.WebSearchProvider = (*DeepSeekSearchProvider)(nil)
var _ web.Described = (*DeepSeekSearchProvider)(nil)

// NewDeepSeekSearchProvider builds the provider over a live options thunk.
func NewDeepSeekSearchProvider(resolveOptions func() DeepSeekSearchProviderOptions) *DeepSeekSearchProvider {
	return &DeepSeekSearchProvider{resolveOptions: resolveOptions}
}

// ID implements web.WebSearchProvider.
func (*DeepSeekSearchProvider) ID() string { return DeepSeekProviderID }

// Description is the picker description: what this provider suits and what
// it costs or cannot do.
func (*DeepSeekSearchProvider) Description() web.LocalizedText {
	return packagemanifest.Translations(
		"en", "No per-search charge, but every search uses extra model tokens. Requires a DeepSeek account or API key.",
		"zh", "搜索不按次收费，每次搜索都会额外消耗模型 token。需要 DeepSeek 账号或 API Key。",
		"ja", "検索ごとの料金はかかりませんが、検索のたびに追加のモデルトークンを消費します。DeepSeek アカウントまたは API キーが必要です。",
		"es", "Sin cargo por búsqueda, pero cada búsqueda consume tokens adicionales del modelo. Requiere una cuenta de DeepSeek o una clave de API.",
		"fr", "Sans frais par recherche, mais chaque recherche consomme des jetons de modèle supplémentaires. Nécessite un compte DeepSeek ou une clé API.",
		"de", "Keine Kosten pro Suche, aber jede Suche verbraucht zusätzliche Modell-Tokens. Erfordert ein DeepSeek-Konto oder einen API-Schlüssel.",
		"ru", "Плата за каждый поиск не взимается, но каждый поиск расходует дополнительные токены модели. Требуется учётная запись DeepSeek или ключ API.",
		"pt", "Sem cobrança por pesquisa, mas cada pesquisa consome tokens extras do modelo. Requer uma conta DeepSeek ou uma chave de API.",
	)
}

// Available implements web.WebSearchProvider: a credential source, a
// dispatchable base URL, and positive integral request limits.
func (p *DeepSeekSearchProvider) Available() bool {
	options := p.resolveOptions()
	return (options.APIKey != "" || options.Authorize != nil) &&
		dispatchable(options.BaseURL) &&
		isPositiveInteger(options.MaxTokens) &&
		isPositiveInteger(options.MaxUses)
}

// errRedirect is the failure of a redirect under `redirect: 'error'`.
var errRedirect = errors.New("unexpected redirect")

// client rejects every redirect before contacting Location. Its nil Transport
// reads http.DefaultTransport per request, which packages/util/http-proxy
// replaces on install (DSH: undici's global dispatcher).
var client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return errRedirect }}

// Search implements web.WebSearchProvider.
func (p *DeepSeekSearchProvider) Search(signal context.Context, request web.WebSearchRequest) (web.WebSearchResult, error) {
	if signal == nil {
		signal = context.Background()
	}
	// One snapshot for the whole operation: a settings write landing during
	// credential resolution must not send the old section's key to the new
	// section's endpoint.
	options := p.resolveOptions()
	endpoint := options.BaseURL + "/messages"
	auth, err := p.authHeaders(signal, options, endpoint)
	if err != nil {
		return web.WebSearchResult{}, err
	}
	if err := throwIfSearchAborted(signal); err != nil {
		return web.WebSearchResult{}, err
	}
	body := SearchRequestBody{
		Model:     options.Model,
		MaxTokens: options.MaxTokens,
		Messages: []SearchUserMessage{{
			Role:    "user",
			Content: []SearchTextContent{{Type: "text", Text: "Perform a web search for the query: " + request.Query}},
		}},
		Tools:    []SearchTool{{Type: "web_search_20250305", Name: "web_search", MaxUses: options.MaxUses}},
		Thinking: &SearchThinking{Type: "disabled"},
	}
	if options.RecordRequest != nil {
		if err := options.RecordRequest(signal, DeepSeekSearchLlmRequest{Endpoint: endpoint, APIVersion: options.APIVersion, Body: body}); err != nil {
			return web.WebSearchResult{}, err
		}
	}
	if err := throwIfSearchAborted(signal); err != nil {
		return web.WebSearchResult{}, err
	}
	live, stop := requestSignal(signal, auth.Revoked)
	defer stop()
	// interrupted is the failure of an interrupted request: the caller's
	// cancellation first, then the sign-out of the sent account; nil when err
	// is no interruption.
	interrupted := func(err error) error {
		if signal.Err() != nil {
			return searchAborted(signal, err)
		}
		if auth.Revoked != nil && auth.Revoked.Err() != nil {
			return accountSignedOutError(err)
		}
		if isAbortError(err) {
			return searchAborted(signal, err)
		}
		return nil
	}
	payload, _ := json.Marshal(body)
	httpRequest, err := http.NewRequestWithContext(live, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return web.WebSearchResult{}, searchEndpointError(endpoint,
			"DeepSeek search request failed: TypeError: Failed to parse URL from "+endpoint, err)
	}
	for name, value := range auth.Headers {
		httpRequest.Header.Set(name, value)
	}
	httpRequest.Header.Set("anthropic-version", options.APIVersion)
	httpRequest.Header.Set("content-type", "application/json")
	httpRequest.Header.Set("accept", "application/json")
	httpRequest.Header.Set("user-agent", userAgent)
	response, err := client.Do(httpRequest)
	if err != nil {
		if stopped := interrupted(err); stopped != nil {
			return web.WebSearchResult{}, stopped
		}
		return web.WebSearchResult{}, searchEndpointError(endpoint, "DeepSeek search request failed: TypeError: fetch failed", err)
	}
	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode > 299 {
		status := response.StatusCode
		message := fmt.Sprintf("DeepSeek API error (HTTP %d)", status)
		var aborted error
		data, err := io.ReadAll(response.Body)
		if err != nil {
			// An interruption mid-body surfaces as itself; any other failure
			// costs only a richer provider message.
			aborted = interrupted(err)
		} else if detail := errorDetail(data); detail != "" {
			message += ": " + detail
		}
		// The account service released this credential only for its
		// inference origin, so the endpoint is not what the user must change.
		if status == 401 && auth.Kind == "account" {
			if auth.Reject != nil {
				// The HTTP rejection stays the reported failure when the
				// invalidation itself fails.
				_ = auth.Reject()
			}
			if aborted != nil {
				return web.WebSearchResult{}, aborted
			}
			return web.WebSearchResult{}, accountRejectedError(message)
		}
		if aborted != nil {
			return web.WebSearchResult{}, aborted
		}
		return web.WebSearchResult{}, searchEndpointError(endpoint, message, nil)
	}

	result, err := decodeSuccess(response.Body)
	if err != nil {
		if stopped := interrupted(err); stopped != nil {
			return web.WebSearchResult{}, stopped
		}
		message := "DeepSeek returned an unprocessable response body: " + jsString(err)
		var webErr *web.WebError
		if errors.As(err, &webErr) {
			message = webErr.Message
		}
		return web.WebSearchResult{}, searchEndpointError(endpoint, message, err)
	}
	return result, nil
}

// decodeSuccess reads and maps one success body.
func decodeSuccess(body io.Reader) (web.WebSearchResult, error) {
	data, err := io.ReadAll(body)
	if err != nil {
		return web.WebSearchResult{}, err
	}
	var parsed json.RawMessage
	if err := json.Unmarshal(data, &parsed); err != nil {
		return web.WebSearchResult{}, &jsSyntaxError{err.Error()}
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(parsed, &envelope); err != nil || envelope == nil {
		return web.WebSearchResult{}, &jsTypeError{"Cannot read properties of null (reading 'content')"}
	}
	var response AnthropicResponse
	if raw, ok := envelope["content"]; ok && string(raw) != "null" {
		if err := json.Unmarshal(raw, &response.Content); err != nil {
			return web.WebSearchResult{}, &jsTypeError{"blocks.filter is not a function"}
		}
	}
	return MapAnthropicResponse(response)
}

// jsSyntaxError is the SyntaxError of a body that is not JSON.
type jsSyntaxError struct{ message string }

func (e *jsSyntaxError) Error() string     { return e.message }
func (e *jsSyntaxError) ErrorName() string { return "SyntaxError" }

// errorDetail is the provider message of an error body: `error` as a string,
// else `error.message`, else `message`; "" when none.
func errorDetail(data []byte) string {
	var parsed AnthropicError
	if json.Unmarshal(data, &parsed) != nil {
		return ""
	}
	var asString string
	if json.Unmarshal(parsed.Error, &asString) == nil && len(parsed.Error) > 0 {
		return asString
	}
	var nested struct {
		Message *json.RawMessage `json:"message"`
	}
	var detail json.RawMessage
	if len(parsed.Error) > 0 && json.Unmarshal(parsed.Error, &nested) == nil && nested.Message != nil && string(*nested.Message) != "null" {
		detail = *nested.Message
	} else if parsed.Message != nil {
		return *parsed.Message
	}
	var text string
	if detail != nil && json.Unmarshal(detail, &text) == nil {
		return text
	}
	return ""
}

// authHeaders resolves one operation's credential without retaining it: the
// released credential when one resolves, otherwise the literal key in both
// API-key headers.
func (p *DeepSeekSearchProvider) authHeaders(signal context.Context, options DeepSeekSearchProviderOptions, endpoint string) (*SearchAuth, error) {
	if options.Authorize != nil {
		released, err := resolveCredential(signal, func(c context.Context) (*SearchAuth, error) { return options.Authorize(c, endpoint) })
		if err != nil {
			return nil, err
		}
		if released != nil {
			return released, nil
		}
	}
	if err := throwIfSearchAborted(signal); err != nil {
		return nil, err
	}
	// Official DeepSeek expects `x-api-key`; an Anthropic-compatible proxy
	// may expect `Authorization: Bearer` — send both so either resolves.
	if options.APIKey != "" {
		return &SearchAuth{Kind: "api-key", Headers: map[string]string{"x-api-key": options.APIKey, "authorization": "Bearer " + options.APIKey}}, nil
	}
	ref := options.APIKeyEnv
	if ref == "" {
		ref = "DEEPSEEK_API_KEY"
	}
	return nil, web.NewWebError(
		fmt.Sprintf("DeepSeek search has no API key for %q; store it through the credentials service", ref)+
			" (the web Models page writes it), export it in the launching environment, or set a literal"+
			" \"apiKey\" in the web-search-deepseek config; a conversation using a DeepSeek Account model"+
			" searches with the account sign-in instead",
		"WEB_PROVIDER_CREDENTIAL_MISSING")
}

// resolveCredential runs one credential resolver under the search's
// cancellation signal; an already-cancelled search never starts it, and an
// uncooperative resolver is abandoned on cancellation.
func resolveCredential[T any](signal context.Context, resolve func(context.Context) (T, error)) (T, error) {
	var zero T
	if err := throwIfSearchAborted(signal); err != nil {
		return zero, err
	}
	type outcome struct {
		value T
		err   error
	}
	done := make(chan outcome, 1)
	go func() {
		var out outcome
		defer func() {
			if r := recover(); r != nil {
				out.err = fmt.Errorf("%v", r)
			}
			done <- out
		}()
		out.value, out.err = resolve(signal)
	}()
	select {
	case out := <-done:
		if out.err == nil {
			return out.value, nil
		}
		if signal.Err() != nil || isAbortError(out.err) {
			return zero, searchAborted(signal, out.err)
		}
		return zero, webError("DeepSeek search credential resolution failed: "+jsString(out.err), "WEB_PROVIDER_ERROR", out.err)
	case <-signal.Done():
		return zero, searchAborted(signal, nil)
	}
}

// requestSignal composes the caller's cancellation and the sign-out of the
// sent account credential; stop releases the composition.
func requestSignal(signal, revoked context.Context) (context.Context, func()) {
	if revoked == nil {
		return signal, func() {}
	}
	live, cancel := context.WithCancelCause(signal)
	if revoked.Err() != nil {
		cancel(context.Cause(revoked))
		return live, func() { cancel(nil) }
	}
	stopAfter := context.AfterFunc(revoked, func() { cancel(context.Cause(revoked)) })
	return live, func() { stopAfter(); cancel(nil) }
}

// accountSignedOutError reports a search that ended because the account it
// authenticated with signed out; the caller did not cancel.
func accountSignedOutError(cause error) error {
	return webError(
		"The DeepSeek account signed out before this web search finished. Guide the user to sign in to DeepSeek again;"+
			" the search endpoint does not need changing.",
		"WEB_PROVIDER_ERROR", cause)
}

// accountRejectedError replaces endpoint guidance with sign-in guidance when
// DeepSeek rejects the account token.
func accountRejectedError(message string) error {
	return web.NewWebError(
		message+"\n\nDeepSeek rejected the account sign-in used for this web search. "+
			"Guide the user to sign in to DeepSeek again; the search endpoint does not need changing.",
		"WEB_PROVIDER_ERROR")
}

// searchEndpointError adds endpoint recovery instructions to failures that
// occur after request dispatch begins.
func searchEndpointError(endpoint, message string, cause error) error {
	return webError(
		message+"\n\nThe web request used endpoint "+jsonString(endpoint)+". "+
			"Search endpoint configuration is separate from chat. If that endpoint is not intended, "+
			"guide the user to Plugins > Built-in plugin settings > Web search and fetch, select DeepSeek server-side search under Search, "+
			"and change and save its Base URL. If that settings page is unavailable, the user can set "+
			"web-search-deepseek.baseURL to a trusted DeepSeek endpoint. Only the user should choose or change the endpoint.",
		"WEB_PROVIDER_ERROR", cause)
}

// throwIfSearchAborted fails with the stable cancellation error when the
// caller already aborted.
func throwIfSearchAborted(signal context.Context) error {
	if signal.Err() != nil {
		return searchAborted(signal, nil)
	}
	return nil
}

// searchAborted builds the stable cancellation error, retaining the caller's
// reason (context.Cause) or the fallback.
func searchAborted(signal context.Context, fallback error) error {
	cause := fallback
	if signal != nil && signal.Err() != nil {
		cause = context.Cause(signal)
	}
	return webError("DeepSeek search aborted", "WEB_ABORTED", cause)
}

// isAbortError is true for a cancellation surfaced as WEB_ABORTED.
func isAbortError(err error) bool { return errors.Is(err, context.Canceled) }

// schemePattern is a WHATWG URL scheme.
var schemePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.\-]*$`)

// dispatchable is true for a base URL a search can be sent to: it parses as
// an absolute URL and embeds no credentials.
func dispatchable(baseURL string) bool {
	u, err := url.Parse(baseURL)
	if err != nil || !schemePattern.MatchString(u.Scheme) {
		return false
	}
	if u.User != nil {
		password, _ := u.User.Password()
		return u.User.Username() == "" && password == ""
	}
	return true
}

// isPositiveInteger is true for request limits the Messages API accepts.
func isPositiveInteger(value float64) bool {
	return value > 0 && !math.IsInf(value, 0) && value == math.Trunc(value)
}

// webError builds a WebError with a cause.
func webError(message, code string, cause error) *web.WebError {
	return &web.WebError{HarnessError: dsherror.Named("WebError", message, code, cause)}
}

// jsString is JS `String(error)`: `Name: message` (`Error: …` by default).
func jsString(err error) string {
	if named, ok := err.(interface{ ErrorName() string }); ok && named.ErrorName() != "" {
		return named.ErrorName() + ": " + err.Error()
	}
	return "Error: " + err.Error()
}

// jsonString is JSON.stringify for one string.
func jsonString(value string) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return string(bytes.TrimSuffix(buffer.Bytes(), []byte("\n")))
}
