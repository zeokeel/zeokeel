// Port of DSH packages/web/web-deepseek-api/src/search.ts.
//
// DeepSeek Search API provider: one direct request per search, without an
// auxiliary model request.

package webdeepseekapi

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"time"

	packagemanifest "github.com/zeokeel/zeokeel/packages/util/package-manifest"
	"github.com/zeokeel/zeokeel/packages/web/web"
)

// DeepSeekSearchAPIProviderID is the stable id the Search API provider
// registers under in the search registry.
const DeepSeekSearchAPIProviderID = "deepseek-search-api"

// DeepSeekWebAPIBaseURL is the default Search and Fetch API base, including
// its `/v1/tools` prefix; `/search` and `/fetch` are appended.
const DeepSeekWebAPIBaseURL = "https://api.deepseek.com/v1/tools"

// DeepSeekDefaultCount is the default Search API result count, the
// service's own default.
const DeepSeekDefaultCount = 10

// DeepSeekSearchRequestsPerSecond is the default Search requests started per
// second, the service's account-wide 5 QPS limit.
const DeepSeekSearchRequestsPerSecond = 5

// originalQuestionMaxChars is the longest `ori_question` the Search API
// accepts, in characters.
const originalQuestionMaxChars = 128

// DeepSeekSearchAPIOptions are the authentication, endpoint, and result
// settings snapshotted for one search.
type DeepSeekSearchAPIOptions struct {
	// Auth is the ordered authentication sources of the search.
	Auth DeepSeekWebAuth
	// Guidance is the settings that endpoint failures of the search name.
	Guidance DeepSeekWebGuidance
	// Count is the results requested per search, from 1 through 50; a
	// smaller request bound wins.
	Count float64
	// RequestsPerSecond is the most Search requests this provider starts in
	// any one-second window.
	RequestsPerSecond float64
	// OriginalQuestion reads the user question that triggered the search
	// (signal carries the initiator); nil, or a blank answer, sends none.
	OriginalQuestion func(signal context.Context) string
}

// searchRequestBody is the Search API request body, in DSH field order.
type searchRequestBody struct {
	Query       string  `json:"query"`
	Count       float64 `json:"count"`
	NeedContent bool    `json:"need_content"`
	OriQuestion string  `json:"ori_question,omitempty"`
}

// MapSearchResponse validates a Search API response and projects its sources
// into the web service: provider order, the display `snippet`, the
// model-facing `summary`, and nullable publication dates preserved.
func MapSearchResponse(response any) (web.WebSearchResult, error) {
	record, ok := isRecord(response)
	if !ok {
		return web.WebSearchResult{}, invalidResponse()
	}
	results, ok := record["results"].([]any)
	if !ok {
		return web.WebSearchResult{}, invalidResponse()
	}
	sources := make([]web.WebSearchSource, 0, len(results))
	for _, raw := range results {
		item, ok := isRecord(raw)
		if !ok {
			return web.WebSearchResult{}, invalidResponse()
		}
		url, urlOK := item["url"].(string)
		title, titleOK := item["title"].(string)
		snippet, snippetOK := item["snippet"].(string)
		summaryRaw, hasSummary := item["summary"]
		summary, summaryOK := summaryRaw.(string)
		dateRaw, hasDate := item["date"]
		date, dateOK := dateRaw.(string)
		if !urlOK || url == "" || !titleOK || !snippetOK ||
			(hasSummary && !summaryOK) ||
			// `date` must be null or a string; an absent date is undefined, not null.
			!(hasDate && (dateRaw == nil || dateOK)) {
			return web.WebSearchResult{}, invalidResponse()
		}
		sources = append(sources, web.WebSearchSource{URL: url, Title: title, Snippet: snippet, Summary: summary, PublishedAt: date})
	}
	return web.WebSearchResult{Sources: sources, Truncated: false}, nil
}

// DeepSeekSearchAPIProvider searches through the DeepSeek Search API. HTTP
// redirects fail as WEB_PROVIDER_ERROR; failures after dispatch name the
// endpoint and tell the model how the user can configure it.
type DeepSeekSearchAPIProvider struct {
	resolveOptions func(signal context.Context) DeepSeekSearchAPIOptions

	mu sync.Mutex
	// starts are the monotonic start times of requests inside the current
	// window, oldest first.
	starts []time.Time
}

var _ web.WebSearchProvider = (*DeepSeekSearchAPIProvider)(nil)
var _ web.Described = (*DeepSeekSearchAPIProvider)(nil)

// NewDeepSeekSearchAPIProvider builds the provider; resolveOptions yields the
// options for the NEXT search (signal carries the initiating Agent; nil
// outside an operation), read once at each search's entry.
func NewDeepSeekSearchAPIProvider(resolveOptions func(signal context.Context) DeepSeekSearchAPIOptions) *DeepSeekSearchAPIProvider {
	return &DeepSeekSearchAPIProvider{resolveOptions: resolveOptions}
}

// ID implements web.WebSearchProvider.
func (*DeepSeekSearchAPIProvider) ID() string { return DeepSeekSearchAPIProviderID }

// Description is the picker description.
func (*DeepSeekSearchAPIProvider) Description() web.LocalizedText {
	return packagemanifest.Translations(
		"en", "Incurs charges, paid by the account or API key chosen under Billing.",
		"zh", "会产生费用，由「计费方式」选定的账号或 API Key 支付。",
		"ja", "料金が発生し、「課金方法」で選んだアカウントまたは API キーに請求されます。",
		"es", "Genera cargos, que paga la cuenta o la clave de API elegida en Facturación.",
		"fr", "Entraîne des frais, payés par le compte ou la clé API choisi dans Facturation.",
		"de", "Verursacht Kosten, die das unter Abrechnung gewählte Konto oder der API-Schlüssel trägt.",
		"ru", "Услуга платная: оплата идёт с аккаунта или ключа API, выбранного в разделе «Оплата».",
		"pt", "Gera cobranças, pagas pela conta ou chave de API escolhida em Cobrança.",
	)
}

// Available implements web.WebSearchProvider.
func (p *DeepSeekSearchAPIProvider) Available() bool {
	options := p.resolveOptions(nil)
	return HasDeepSeekWebCredential(options.Auth) &&
		isPositiveInteger(options.Count) && isPositiveInteger(options.RequestsPerSecond)
}

// Search implements web.WebSearchProvider.
func (p *DeepSeekSearchAPIProvider) Search(signal context.Context, request web.WebSearchRequest) (web.WebSearchResult, error) {
	if signal == nil {
		signal = context.Background()
	}
	options := p.resolveOptions(signal)
	question := ""
	if options.OriginalQuestion != nil {
		question = boundedQuestion(options.OriginalQuestion(signal))
	}
	count := options.Count
	if request.MaxResults != nil && float64(*request.MaxResults) < count {
		count = float64(*request.MaxResults)
	}
	return dispatchDeepSeekWeb(signal, options.Auth, deepSeekWebRequest[web.WebSearchResult]{
		body:   searchRequestBody{Query: request.Query, Count: count, NeedContent: false, OriQuestion: question},
		decode: MapSearchResponse,
		waitToSend: func(waitSignal context.Context) error {
			return p.waitForRequestSlot(options.RequestsPerSecond, waitSignal)
		},
		guidance: options.Guidance,
	})
}

// waitForRequestSlot waits until fewer than limit requests started within
// the last second, inclusive of its first millisecond, then records this
// start. It fails with WEB_ABORTED when signal aborts while waiting.
func (p *DeepSeekSearchAPIProvider) waitForRequestSlot(limit float64, signal context.Context) error {
	for {
		if signal.Err() != nil {
			return searchAborted(signal, nil)
		}
		p.mu.Lock()
		now := time.Now()
		for len(p.starts) > 0 && p.starts[0].Before(now.Add(-time.Second)) {
			p.starts = p.starts[1:]
		}
		if len(p.starts) == 0 || float64(len(p.starts)) < limit {
			p.starts = append(p.starts, now)
			p.mu.Unlock()
			return nil
		}
		wait := p.starts[0].Add(1001 * time.Millisecond).Sub(now)
		p.mu.Unlock()
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-signal.Done():
			timer.Stop()
		}
	}
}

// jsWhitespace is JS `\s` under the `u` flag.
var jsWhitespace = regexp.MustCompile(`[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]+`)

// boundedQuestion bounds the triggering question to what `ori_question`
// accepts: whitespace collapses to single spaces and the first 128 characters
// (code points) remain; "" when nothing remains.
func boundedQuestion(question string) string {
	collapsed := strings.Trim(jsWhitespace.ReplaceAllString(question, " "), " ")
	if collapsed == "" {
		return ""
	}
	runes := []rune(collapsed)
	if len(runes) > originalQuestionMaxChars {
		runes = runes[:originalQuestionMaxChars]
	}
	return string(runes)
}

// isPositiveInteger is true for positive integral request limits.
func isPositiveInteger(value float64) bool {
	return value > 0 && value == float64(int64(value)) && value < 1<<53
}
