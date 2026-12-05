// Additional cases from DSH packages/web/web/tests/web.spec.ts: provider
// resolution rules, route-preferred search selection, readiness per route,
// maxResults enforcement, listener containment, and live config selection.

package web

import (
	"context"
	"errors"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/cosmokit"
)

// specSearch is a search backend with scripted readiness and recorded calls.
type specSearch struct {
	id        string
	available bool
	ready     *bool
	asked     []string
	signals   []context.Context
	searches  int
}

// ID implements WebSearchProvider.
func (p *specSearch) ID() string { return p.id }

// Available implements WebSearchProvider.
func (p *specSearch) Available() bool { return p.available }

// Search implements WebSearchProvider.
func (p *specSearch) Search(ctx context.Context, request WebSearchRequest) (WebSearchResult, error) {
	p.searches++
	p.signals = append(p.signals, ctx)
	marker := p.id
	return WebSearchResult{Content: &marker, Sources: []WebSearchSource{}}, nil
}

// Ready implements Readier.
func (p *specSearch) Ready(_ context.Context, llmProvider string) (bool, error) {
	p.asked = append(p.asked, llmProvider)
	if p.ready == nil {
		return true, nil
	}
	return *p.ready, nil
}

// specFetch is a fetch backend with scripted readiness and recorded calls.
type specFetch struct {
	id        string
	available bool
	ready     *bool
	asked     []string
}

// ID implements WebFetchProvider.
func (p *specFetch) ID() string { return p.id }

// Available implements WebFetchProvider.
func (p *specFetch) Available() bool { return p.available }

// Fetch implements WebFetchProvider.
func (p *specFetch) Fetch(context.Context, WebFetchRequest) (WebFetchResult, error) {
	content := p.id
	return WebFetchResult{URL: "https://example.com", StatusCode: 200, Body: WebFetchBody{Kind: "text", Content: content}}, nil
}

// Ready implements Readier.
func (p *specFetch) Ready(_ context.Context, llmProvider string) (bool, error) {
	p.asked = append(p.asked, llmProvider)
	if p.ready == nil {
		return true, nil
	}
	return *p.ready, nil
}

// runtimeHost is one runtime over a fresh root.
type runtimeHost struct {
	root cordis.Context
	web  *WebRuntime
}

// newRuntimeHost mounts the runtime with one validated config.
func newRuntimeHost(t *testing.T, config map[string]any) *runtimeHost {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	runtimeConfig := WebRuntimeConfig{}
	if config != nil {
		validated, err := Config.Validate(config)
		if err != nil {
			t.Fatal(err)
		}
		if err := decodeConfig(validated, &runtimeConfig); err != nil {
			t.Fatal(err)
		}
	}
	return &runtimeHost{root: root, web: New(root, runtimeConfig)}
}

// flag returns a pointer to one boolean (a scripted readiness answer).
func flag(value bool) *bool { return &value }

// TestSearchReadinessAsksOnlyTheSelectedProvider is DSH "answers from the
// selected provider and passes it the request route" and "does not ask a
// provider that search() would not select".
func TestSearchReadinessAsksOnlyTheSelectedProvider(t *testing.T) {
	host := newRuntimeHost(t, map[string]any{"searchProvider": "deepseek"})
	selected := &specSearch{id: "deepseek", available: true, ready: flag(false)}
	if _, err := host.web.RegisterSearchProvider(host.root, selected); err != nil {
		t.Fatal(err)
	}
	ready, err := host.web.SearchReady(context.Background(), "deepseek-official")
	if err != nil || ready {
		t.Fatalf("ready = %v (%v)", ready, err)
	}
	if len(selected.asked) != 1 || selected.asked[0] != "deepseek-official" {
		t.Fatalf("asked = %v", selected.asked)
	}

	// A configured provider means a different usable provider is never asked.
	other := newRuntimeHost(t, map[string]any{"searchProvider": "exa"})
	exa := &specSearch{id: "exa", available: true, ready: flag(true)}
	deepseek := &specSearch{id: "deepseek", available: true, ready: flag(false)}
	for _, provider := range []*specSearch{exa, deepseek} {
		if _, err := other.web.RegisterSearchProvider(other.root, provider); err != nil {
			t.Fatal(err)
		}
	}
	if ready, err := other.web.SearchReady(context.Background(), "deepseek-official"); err != nil || !ready {
		t.Fatalf("ready = %v (%v)", ready, err)
	}
	if len(deepseek.asked) != 0 {
		t.Fatalf("the unselected provider was asked: %v", deepseek.asked)
	}
}

// TestSearchReadinessAutoSelects is DSH "asks the single usable provider when
// none is configured", "asks the provider preferred for the request route", and
// "treats a selected provider without ready() as ready".
func TestSearchReadinessAutoSelects(t *testing.T) {
	// One usable provider, no configuration: it is asked.
	single := newRuntimeHost(t, nil)
	only := &specSearch{id: "usable", available: true, ready: flag(false)}
	if _, err := single.web.RegisterSearchProvider(single.root, only); err != nil {
		t.Fatal(err)
	}
	if ready, err := single.web.SearchReady(context.Background(), "deepseek-official"); err != nil || ready {
		t.Fatalf("ready = %v (%v)", ready, err)
	}

	// Both DeepSeek providers registered and none configured: the route picks.
	table := newRuntimeHost(t, nil)
	official := &specSearch{id: "deepseek-official", available: true, ready: flag(true)}
	searchAPI := &specSearch{id: "deepseek-search-api", available: true, ready: flag(false)}
	for _, provider := range []*specSearch{official, searchAPI} {
		if _, err := table.web.RegisterSearchProvider(table.root, provider); err != nil {
			t.Fatal(err)
		}
	}
	if ready, err := table.web.SearchReady(context.Background(), "deepseek-account"); err != nil || !ready {
		t.Fatalf("deepseek route ready = %v (%v)", ready, err)
	}
	if ready, err := table.web.SearchReady(context.Background(), "openai"); err != nil || ready {
		t.Fatalf("other route ready = %v (%v)", ready, err)
	}

	// A provider without readiness counts as ready.
	plain := newRuntimeHost(t, nil)
	if _, err := plain.web.RegisterSearchProvider(plain.root, &searchProvider{id: "plain", available: true}); err != nil {
		t.Fatal(err)
	}
	if ready, err := plain.web.SearchReady(context.Background(), ""); err != nil || !ready {
		t.Fatalf("ready = %v (%v)", ready, err)
	}

	// No qualifying provider: the answer is true and search() reports the real
	// failure.
	empty := newRuntimeHost(t, map[string]any{"searchProvider": "missing"})
	if ready, err := empty.web.SearchReady(context.Background(), ""); err != nil || !ready {
		t.Fatalf("ready = %v (%v)", ready, err)
	}
	if _, err := empty.web.Search(context.Background(), WebSearchRequest{Query: "q"}); code(err) != "WEB_PROVIDER_CONFIGURED_MISSING" {
		t.Fatalf("search err = %v", err)
	}
}

// TestFetchReadiness is the fetch counterpart: only the selected provider is
// asked, readiness passes the route, and an unusable configuration answers true.
func TestFetchReadiness(t *testing.T) {
	host := newRuntimeHost(t, map[string]any{"fetchProvider": "deepseek"})
	selected := &specFetch{id: "deepseek", available: true, ready: flag(false)}
	other := &specFetch{id: "http", available: true, ready: flag(true)}
	for _, provider := range []*specFetch{selected, other} {
		if _, err := host.web.RegisterFetchProvider(host.root, provider); err != nil {
			t.Fatal(err)
		}
	}
	if ready, err := host.web.FetchReady(context.Background(), "deepseek-official"); err != nil || ready {
		t.Fatalf("ready = %v (%v)", ready, err)
	}
	if len(selected.asked) != 1 || selected.asked[0] != "deepseek-official" || len(other.asked) != 0 {
		t.Fatalf("asked = %v / %v", selected.asked, other.asked)
	}

	// A provider without readiness counts as ready.
	plain := newRuntimeHost(t, nil)
	if _, err := plain.web.RegisterFetchProvider(plain.root, &fetchProvider{id: "http", available: true}); err != nil {
		t.Fatal(err)
	}
	if ready, err := plain.web.FetchReady(context.Background(), "deepseek-official"); err != nil || !ready {
		t.Fatalf("ready = %v (%v)", ready, err)
	}

	// The configured provider is unusable: the answer is true and fetch reports
	// the structured failure.
	down := newRuntimeHost(t, map[string]any{"fetchProvider": "down"})
	if _, err := down.web.RegisterFetchProvider(down.root, &specFetch{id: "down", available: false, ready: flag(false)}); err != nil {
		t.Fatal(err)
	}
	if ready, err := down.web.FetchReady(context.Background(), "deepseek-official"); err != nil || !ready {
		t.Fatalf("ready = %v (%v)", ready, err)
	}
	if _, err := down.web.Fetch(context.Background(), WebFetchRequest{URL: "https://example.com"}); code(err) != "WEB_PROVIDER_CONFIGURED_UNAVAILABLE" {
		t.Fatalf("fetch err = %v", err)
	}
}

// TestPropagatesTheAbortSignal is DSH "propagates the abort signal to the
// provider".
func TestPropagatesTheAbortSignal(t *testing.T) {
	host := newRuntimeHost(t, nil)
	provider := &specSearch{id: "exa", available: true}
	if _, err := host.web.RegisterSearchProvider(host.root, provider); err != nil {
		t.Fatal(err)
	}
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := host.web.Search(signal, WebSearchRequest{Query: "q"}); err != nil {
		t.Fatal(err)
	}
	if len(provider.signals) != 1 || provider.signals[0] != signal {
		t.Fatalf("the provider did not receive the caller signal")
	}
}

// TestEnforcesMaxResults is DSH's maxResults group: a provider that
// over-returns is truncated and flagged, a result within the bound is not, and
// an omitted bound never truncates.
func TestEnforcesMaxResults(t *testing.T) {
	host := newRuntimeHost(t, nil)
	result := WebSearchResult{Sources: []WebSearchSource{
		{URL: "https://a.test"}, {URL: "https://b.test"}, {URL: "https://c.test"},
	}}
	capped := capSources(result, func() *int { value := 1; return &value }())
	if len(capped.Sources) != 1 || !capped.Truncated {
		t.Fatalf("capped = %+v", capped)
	}
	if len(result.Sources) != 3 {
		t.Fatal("capSources mutated the caller's result")
	}
	within := capSources(result, func() *int { value := 5; return &value }())
	if len(within.Sources) != 3 || within.Truncated {
		t.Fatalf("within = %+v", within)
	}
	unbounded := capSources(result, nil)
	if len(unbounded.Sources) != 3 || unbounded.Truncated {
		t.Fatalf("unbounded = %+v", unbounded)
	}
	_ = host
}

// TestContainsListenerFailures is DSH "contains a throwing or rejecting
// listener so later listeners still run and registration commits".
func TestContainsListenerFailures(t *testing.T) {
	host := newRuntimeHost(t, nil)
	ran := 0
	if _, err := host.root.On(EventProvidersChanged, func([]cordis.Value) cordis.EventResult {
		return cordis.Bail(errors.New("listener exploded"))
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := host.root.On(EventProvidersChanged, func([]cordis.Value) cordis.EventResult {
		ran++
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	dispose, err := host.web.RegisterSearchProvider(host.root, &searchProvider{id: "exa", available: true})
	if err != nil {
		t.Fatalf("a failing listener vetoed the registration: %v", err)
	}
	dispose()
	if ran != 2 {
		t.Fatalf("the second listener ran %d times", ran)
	}
}

// TestRoutePreferredSearchSelection is DSH's "with both DeepSeek search
// providers and none configured" table.
func TestRoutePreferredSearchSelection(t *testing.T) {
	host := newRuntimeHost(t, nil)
	official := &specSearch{id: "deepseek-official", available: true}
	searchAPI := &specSearch{id: "deepseek-search-api", available: true}
	for _, provider := range []*specSearch{official, searchAPI} {
		if _, err := host.web.RegisterSearchProvider(host.root, provider); err != nil {
			t.Fatal(err)
		}
	}
	for _, testCase := range []struct {
		route string
		want  string
	}{
		{"deepseek-official", "deepseek-official"},
		{"deepseek-account", "deepseek-official"},
		{"openai", "deepseek-search-api"},
		{"", "deepseek-search-api"},
	} {
		result, err := host.web.Search(context.Background(), WebSearchRequest{Query: "q", LLMProvider: testCase.route})
		if err != nil || result.Content == nil || *result.Content != testCase.want {
			t.Fatalf("route %q selected %v (%v), want %q", testCase.route, result.Content, err, testCase.want)
		}
	}

	// The preferred provider unregistered and the other unusable leaves exactly
	// one usable provider, which runs.
	onlyAPI := newRuntimeHost(t, nil)
	if _, err := onlyAPI.web.RegisterSearchProvider(onlyAPI.root, &specSearch{id: "deepseek-official", available: false}); err != nil {
		t.Fatal(err)
	}
	if _, err := onlyAPI.web.RegisterSearchProvider(onlyAPI.root, &specSearch{id: "deepseek-search-api", available: true}); err != nil {
		t.Fatal(err)
	}
	result, err := onlyAPI.web.Search(context.Background(), WebSearchRequest{Query: "q", LLMProvider: "deepseek-account"})
	if err != nil || *result.Content != "deepseek-search-api" {
		t.Fatalf("fallback selected %v (%v)", result.Content, err)
	}

	// Two usable providers, neither preferred: ambiguous.
	ambiguous := newRuntimeHost(t, nil)
	for _, id := range []string{"first", "second"} {
		if _, err := ambiguous.web.RegisterSearchProvider(ambiguous.root, &specSearch{id: id, available: true}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ambiguous.web.Search(context.Background(), WebSearchRequest{Query: "q", LLMProvider: "deepseek-account"}); code(err) != "WEB_PROVIDER_AMBIGUOUS" {
		t.Fatalf("err = %v", err)
	}
}

// TestConfiguredProviderWinsAndUnusableProvidersAreIgnored is DSH "runs the
// configured provider even when another usable provider is registered" and
// "ignores unusable providers when auto-selecting".
func TestConfiguredProviderWinsAndUnusableProvidersAreIgnored(t *testing.T) {
	configured := newRuntimeHost(t, map[string]any{"searchProvider": "second"})
	first := &specSearch{id: "first", available: true}
	second := &specSearch{id: "second", available: true}
	for _, provider := range []*specSearch{first, second} {
		if _, err := configured.web.RegisterSearchProvider(configured.root, provider); err != nil {
			t.Fatal(err)
		}
	}
	result, err := configured.web.Search(context.Background(), WebSearchRequest{Query: "q"})
	if err != nil || *result.Content != "second" {
		t.Fatalf("selected %v (%v)", result.Content, err)
	}

	auto := newRuntimeHost(t, nil)
	if _, err := auto.web.RegisterSearchProvider(auto.root, &specSearch{id: "broken", available: false}); err != nil {
		t.Fatal(err)
	}
	if _, err := auto.web.RegisterSearchProvider(auto.root, &specSearch{id: "working", available: true}); err != nil {
		t.Fatal(err)
	}
	result, err = auto.web.Search(context.Background(), WebSearchRequest{Query: "q"})
	if err != nil || *result.Content != "working" {
		t.Fatalf("auto-selected %v (%v)", result.Content, err)
	}
}

// TestLiveProviderSelection is DSH "applies a saved search and fetch selection
// to the next operation without remounting": both config fields are volatile
// references the settings runtime rewrites in place.
func TestLiveProviderSelection(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	searchRef, err := cosmokit.CreateVolatile("first")
	if err != nil {
		t.Fatal(err)
	}
	fetchRef, err := cosmokit.CreateVolatile("first")
	if err != nil {
		t.Fatal(err)
	}
	runtime := New(root, WebRuntimeConfig{SearchProvider: searchRef, FetchProvider: fetchRef})
	for _, id := range []string{"first", "second"} {
		if _, err := runtime.RegisterSearchProvider(root, &specSearch{id: id, available: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := runtime.RegisterFetchProvider(root, &specFetch{id: id, available: true}); err != nil {
			t.Fatal(err)
		}
	}
	result, err := runtime.Search(context.Background(), WebSearchRequest{Query: "q"})
	if err != nil || *result.Content != "first" {
		t.Fatalf("search = %v (%v)", result.Content, err)
	}
	fetched, err := runtime.Fetch(context.Background(), WebFetchRequest{URL: "https://example.com"})
	if err != nil || fetched.Body.Content != "first" {
		t.Fatalf("fetch = %v (%v)", fetched.Body.Content, err)
	}
	// A settings commit replaces the reference's snapshot; the next operation
	// reads it without remounting.
	next, err := cosmokit.CreateVolatile("second")
	if err != nil {
		t.Fatal(err)
	}
	cosmokit.UpdateVolatile(searchRef, next)
	cosmokit.UpdateVolatile(fetchRef, next)
	result, err = runtime.Search(context.Background(), WebSearchRequest{Query: "q"})
	if err != nil || *result.Content != "second" {
		t.Fatalf("search after update = %v (%v)", result.Content, err)
	}
	fetched, err = runtime.Fetch(context.Background(), WebFetchRequest{URL: "https://example.com"})
	if err != nil || fetched.Body.Content != "second" {
		t.Fatalf("fetch after update = %v (%v)", fetched.Body.Content, err)
	}
}

// TestWebErrorIdentity is DSH "is a HarnessError carrying its code".
func TestWebErrorIdentity(t *testing.T) {
	failure := NewWebError("boom", "WEB_INVALID_URL")
	if failure.Code != "WEB_INVALID_URL" || failure.Name != "WebError" || failure.Error() != "boom" {
		t.Fatalf("error = %+v", failure)
	}
}
