// Port of DSH packages/web/web/src/index.ts.
//
// Service Definition for the web access capability seam (`ctx.web`):
// registries and provider-selecting execution for search and fetch. Duplicate
// ids are rejected. At execution time, a configured provider must exist and
// be usable; without one, exactly one usable provider is required, except
// that a search prefers the usable DeepSeek provider assigned to the route of
// the model request it serves, so selection never depends on registration
// order.

package web

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service key (`ctx.web`) and Remote namespace.
const ServiceName = "web"

// Key resolves the web runtime.
var Key = cordis.NewServiceKey[*WebRuntime](ServiceName)

// deepseekModelRoutes are the provider routes of the DeepSeek API-key and
// account models.
var deepseekModelRoutes = map[string]bool{"deepseek-official": true, "deepseek-account": true}

// deepseekRouteSearchProvider is preferred for a model request on a DeepSeek
// model route while none is configured.
const deepseekRouteSearchProvider = "deepseek-official"

// otherRouteSearchProvider is preferred on every other route and outside a
// model request while none is configured.
const otherRouteSearchProvider = "deepseek-search-api"

// Config is the DSH `WebRuntime.Config` schema: both fields are volatile so a
// settings change applies to the next search or fetch.
var Config = schemastery.Object(
	schemastery.Field("searchProvider", schemastery.String().Volatile()),
	schemastery.Field("fetchProvider", schemastery.String().Volatile()),
)

// WebRuntimeConfig is the decoded Config.
type WebRuntimeConfig struct {
	SearchProvider *cosmokit.Volatile `json:"searchProvider"`
	FetchProvider  *cosmokit.Volatile `json:"fetchProvider"`
}

// Plugin mounts the web runtime service.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "web" }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	// The kernel validated value against ConfigSchema (defaults filled,
	// volatile references bound).
	var config WebRuntimeConfig
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	runtime := New(ctx, config)
	if _, err := ctx.Provide(Key, runtime); err != nil {
		return err
	}
	_, err := gateway.Register(ctx, webRuntimeMethods...)
	return err
}

type registered[P any] struct {
	id       string
	provider P
}

// WebRuntime is the web access service (`ctx.web`), exposed to Clients as
// the `web` Remote namespace (`listProviders`).
type WebRuntime struct {
	ctx    cordis.Context
	config WebRuntimeConfig

	mu              sync.Mutex
	searchProviders []registered[WebSearchProvider]
	fetchProviders  []registered[WebFetchProvider]

	searchProviderEnv string
	fetchProviderEnv  string
	hasSearchEnv      bool
	hasFetchEnv       bool
}

// New builds a runtime owned by ctx. `$ZEOKEEL_WEB_SEARCH_PROVIDER` /
// `$ZEOKEEL_WEB_FETCH_PROVIDER` feed the same fields as the config.
//
// Product deviation (HANDOFF D15): DSH reads `$DSH_WEB_SEARCH_PROVIDER` /
// `$DSH_WEB_FETCH_PROVIDER`; non-home `DSH_*` names are renamed and the
// DSH-named variables are no longer read.
func New(ctx cordis.Context, config WebRuntimeConfig) *WebRuntime {
	w := &WebRuntime{ctx: ctx, config: config}
	w.searchProviderEnv, w.hasSearchEnv = os.LookupEnv("ZEOKEEL_WEB_SEARCH_PROVIDER")
	w.fetchProviderEnv, w.hasFetchEnv = os.LookupEnv("ZEOKEEL_WEB_FETCH_PROVIDER")
	return w
}

// RegisterSearchProvider registers a search provider in the caller's fiber
// (owner). It is listed until the registration is disposed (with owner or
// through the returned disposer); registration and disposal each emit
// `web/providers-changed`. A duplicate id fails with WEB_DUPLICATE_PROVIDER.
func (w *WebRuntime) RegisterSearchProvider(owner cordis.Context, provider WebSearchProvider) (func(), error) {
	return registerProvider(w, owner, &w.searchProviders, provider.ID(), provider)
}

// RegisterFetchProvider registers a fetch provider, with the listing,
// disposal, and event behavior of RegisterSearchProvider.
func (w *WebRuntime) RegisterFetchProvider(owner cordis.Context, provider WebFetchProvider) (func(), error) {
	return registerProvider(w, owner, &w.fetchProviders, provider.ID(), provider)
}

func registerProvider[P any](w *WebRuntime, owner cordis.Context, store *[]registered[P], id string, provider P) (func(), error) {
	w.mu.Lock()
	for _, entry := range *store {
		if entry.id == id {
			w.mu.Unlock()
			return nil, NewWebError(fmt.Sprintf("a web provider with id %q is already registered", id), "WEB_DUPLICATE_PROVIDER")
		}
	}
	w.mu.Unlock()
	disposer, err := owner.EffectLabeled("web.registerProvider()", func() cordis.Effect {
		w.mu.Lock()
		*store = append(*store, registered[P]{id: id, provider: provider})
		w.mu.Unlock()
		w.emitProvidersChanged()
		return cordis.Effect{cordis.CleanupOf(func() {
			w.mu.Lock()
			for i, entry := range *store {
				if entry.id == id {
					*store = append((*store)[:i:i], (*store)[i+1:]...)
					break
				}
			}
			w.mu.Unlock()
			w.emitProvidersChanged()
		})}
	})
	if err != nil {
		return nil, err
	}
	return func() { disposer.Dispose() }, nil
}

// ListProviders lists every registered search and fetch provider for
// provider pickers; availability does not filter the lists.
func (w *WebRuntime) ListProviders() WebProviderList {
	w.mu.Lock()
	defer w.mu.Unlock()
	list := WebProviderList{Search: []WebProviderInfo{}, Fetch: []WebProviderInfo{}}
	for _, entry := range w.searchProviders {
		list.Search = append(list.Search, providerInfo(entry.id, entry.provider))
	}
	for _, entry := range w.fetchProviders {
		list.Fetch = append(list.Fetch, providerInfo(entry.id, entry.provider))
	}
	return list
}

// emitProvidersChanged emits `web/providers-changed`; the kernel contains
// each listener's failure so none vetoes the mutation.
func (w *WebRuntime) emitProvidersChanged() {
	w.ctx.Emit(EventProvidersChanged)
}

// Search runs one search through the selected provider and enforces
// request.MaxResults on the result.
func (w *WebRuntime) Search(ctx context.Context, request WebSearchRequest) (WebSearchResult, error) {
	provider, err := w.selectSearchProvider(request.LLMProvider)
	if err != nil {
		return WebSearchResult{}, err
	}
	result, err := provider.Search(ctx, request)
	if err != nil {
		return WebSearchResult{}, err
	}
	return capSources(result, request.MaxResults), nil
}

// SearchReady reports whether the provider Search would select can
// authenticate a search for the llmProvider route. A selection failure
// answers true, because Search reports that failure itself.
func (w *WebRuntime) SearchReady(ctx context.Context, llmProvider string) (bool, error) {
	provider, err := w.selectSearchProvider(llmProvider)
	if err != nil {
		return true, nil
	}
	return providerReady(ctx, provider, llmProvider)
}

func (w *WebRuntime) selectSearchProvider(llmProvider string) (WebSearchProvider, error) {
	configured, has := volatileString(w.config.SearchProvider)
	if !has && w.hasSearchEnv {
		configured, has = w.searchProviderEnv, true
	}
	preferred := otherRouteSearchProvider
	if llmProvider != "" && deepseekModelRoutes[llmProvider] {
		preferred = deepseekRouteSearchProvider
	}
	w.mu.Lock()
	providers := append([]registered[WebSearchProvider](nil), w.searchProviders...)
	w.mu.Unlock()
	return resolveProvider(providers, configured, has, preferred, func(p WebSearchProvider) bool { return p.Available() })
}

// Fetch retrieves one URL through the selected provider.
func (w *WebRuntime) Fetch(ctx context.Context, request WebFetchRequest) (WebFetchResult, error) {
	provider, err := w.selectFetchProvider()
	if err != nil {
		return WebFetchResult{}, err
	}
	return provider.Fetch(ctx, request)
}

// FetchReady is SearchReady for the fetch capability.
func (w *WebRuntime) FetchReady(ctx context.Context, llmProvider string) (bool, error) {
	provider, err := w.selectFetchProvider()
	if err != nil {
		return true, nil
	}
	return providerReady(ctx, provider, llmProvider)
}

func (w *WebRuntime) selectFetchProvider() (WebFetchProvider, error) {
	configured, has := volatileString(w.config.FetchProvider)
	if !has && w.hasFetchEnv {
		configured, has = w.fetchProviderEnv, true
	}
	w.mu.Lock()
	providers := append([]registered[WebFetchProvider](nil), w.fetchProviders...)
	w.mu.Unlock()
	return resolveProvider(providers, configured, has, "", func(p WebFetchProvider) bool { return p.Available() })
}

func volatileString(v *cosmokit.Volatile) (string, bool) {
	if v == nil {
		return "", false
	}
	s, ok := v.Get().(string)
	return s, ok
}

func providerInfo(id string, provider any) WebProviderInfo {
	info := WebProviderInfo{ID: id}
	if titled, ok := provider.(Titled); ok {
		info.Title = titled.Title()
	}
	if described, ok := provider.(Described); ok {
		description := described.Description()
		info.Description = &description
	}
	return info
}

func providerReady(ctx context.Context, provider any, llmProvider string) (bool, error) {
	if readier, ok := provider.(Readier); ok {
		return readier.Ready(ctx, llmProvider)
	}
	return true, nil
}

// resolveProvider resolves the selected provider or fails with the matching
// WebError.
func resolveProvider[P any](providers []registered[P], configuredID string, configured bool, preferredID string, available func(P) bool) (P, error) {
	var zero P
	if configured {
		for _, entry := range providers {
			if entry.id == configuredID {
				if !available(entry.provider) {
					return zero, NewWebError(fmt.Sprintf("configured web provider %q is registered but unavailable", configuredID), "WEB_PROVIDER_CONFIGURED_UNAVAILABLE")
				}
				return entry.provider, nil
			}
		}
		return zero, NewWebError(fmt.Sprintf("configured web provider %q is not registered", configuredID), "WEB_PROVIDER_CONFIGURED_MISSING")
	}
	var usable []registered[P]
	for _, entry := range providers {
		if available(entry.provider) {
			usable = append(usable, entry)
		}
	}
	for _, entry := range usable {
		if preferredID != "" && entry.id == preferredID {
			return entry.provider, nil
		}
	}
	if len(usable) == 0 {
		return zero, NewWebError("no usable web provider is registered", "WEB_PROVIDER_UNAVAILABLE")
	}
	if len(usable) > 1 {
		ids := make([]string, len(usable))
		for i, entry := range usable {
			ids[i] = entry.id
		}
		return zero, NewWebError(fmt.Sprintf("multiple usable web providers are registered (%s); configure one explicitly", strings.Join(ids, ", ")), "WEB_PROVIDER_AMBIGUOUS")
	}
	return usable[0].provider, nil
}

// capSources enforces maxResults on a search result.
func capSources(result WebSearchResult, maxResults *int) WebSearchResult {
	if maxResults == nil || len(result.Sources) <= *maxResults {
		return result
	}
	result.Sources = append([]WebSearchSource(nil), result.Sources[:*maxResults]...)
	result.Truncated = true
	return result
}

func decodeConfig(validated cordis.Value, out *WebRuntimeConfig) error {
	return schemastery.Decode(validated, out)
}

// webRuntimeOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func webRuntimeOf(inv *gateway.Invocation) *WebRuntime {
	return gateway.MustReceiver[*WebRuntime](inv)
}

// webRuntimeMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var webRuntimeMethods = []gateway.Method{
	gateway.Unary(ServiceName, "listProviders", func(inv *gateway.Invocation, _ struct{}) (WebProviderList, error) {
		return webRuntimeOf(inv).ListProviders(), nil
	}, gateway.WithService(ServiceName)),
}

func init() { gateway.Declare(PackageName, webRuntimeMethods...) }
