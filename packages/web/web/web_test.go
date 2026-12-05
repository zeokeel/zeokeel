// Port of DSH packages/web/web/tests/web.spec.ts (selected cases) plus the
// end-to-end `web/listProviders` call through the real Gateway.

package web

import (
	"context"
	"encoding/json"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	packagemanifest "github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

type searchProvider struct {
	id        string
	available bool
	title     string
	marker    string
	sources   int
}

func (p *searchProvider) ID() string      { return p.id }
func (p *searchProvider) Available() bool { return p.available }
func (p *searchProvider) Search(context.Context, WebSearchRequest) (WebSearchResult, error) {
	marker := p.marker
	result := WebSearchResult{Content: &marker, Sources: []WebSearchSource{}}
	for i := 0; i < p.sources; i++ {
		result.Sources = append(result.Sources, WebSearchSource{URL: "https://example.com"})
	}
	return result, nil
}

type titledSearch struct{ *searchProvider }

func (p titledSearch) Title() string { return p.title }

type fetchProvider struct {
	id          string
	available   bool
	description *LocalizedText
}

func (p *fetchProvider) ID() string      { return p.id }
func (p *fetchProvider) Available() bool { return p.available }
func (p *fetchProvider) Fetch(context.Context, WebFetchRequest) (WebFetchResult, error) {
	return WebFetchResult{URL: "https://example.com", StatusCode: 200, Body: WebFetchBody{Kind: "text", Content: p.id}}, nil
}

type describedFetch struct{ *fetchProvider }

func (p describedFetch) Title() string              { return "Direct fetch" }
func (p describedFetch) Description() LocalizedText { return *p.description }

func mount(t *testing.T, config map[string]any) (cordis.Context, *WebRuntime) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	runtime := New(root, WebRuntimeConfig{})
	if config != nil {
		validated, err := Config.Validate(config)
		if err != nil {
			t.Fatal(err)
		}
		var decoded WebRuntimeConfig
		if err := decodeConfig(validated, &decoded); err != nil {
			t.Fatal(err)
		}
		runtime = New(root, decoded)
	}
	return root, runtime
}

func code(err error) string {
	c, _ := dsherror.CodeOf(err)
	return c
}

func TestRegistersAndUnregistersSearchProvider(t *testing.T) {
	root, web := mount(t, nil)
	dispose, err := web.RegisterSearchProvider(root, &searchProvider{id: "exa", available: true, marker: "exa"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := web.Search(context.Background(), WebSearchRequest{Query: "q"})
	if err != nil || *result.Content != "exa" {
		t.Fatalf("%v %v", result, err)
	}
	dispose()
	if _, err := web.Search(context.Background(), WebSearchRequest{Query: "q"}); code(err) != "WEB_PROVIDER_UNAVAILABLE" {
		t.Fatalf("%v", err)
	}
}

func TestDuplicateAndIndependentNamespaces(t *testing.T) {
	root, web := mount(t, nil)
	changes := 0
	_, _ = root.On(EventProvidersChanged, func([]cordis.Value) cordis.EventResult { changes++; return cordis.Continue() })
	if _, err := web.RegisterSearchProvider(root, &searchProvider{id: "shared", available: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := web.RegisterSearchProvider(root, &searchProvider{id: "shared", available: true}); code(err) != "WEB_DUPLICATE_PROVIDER" || err.Error() != `a web provider with id "shared" is already registered` {
		t.Fatalf("%v", err)
	}
	if changes != 1 {
		t.Fatalf("changes %d", changes)
	}
	if _, err := web.RegisterFetchProvider(root, &fetchProvider{id: "shared", available: true}); err != nil {
		t.Fatal(err)
	}
}

func TestListsInRegistrationOrderAndDisposesWithFiber(t *testing.T) {
	root, web := mount(t, nil)
	if got := mustJSON(t, web.ListProviders()); got != `{"search":[],"fetch":[]}` {
		t.Fatal(got)
	}
	_, _ = web.RegisterSearchProvider(root, titledSearch{&searchProvider{id: "b", available: true, title: "B search"}})
	disposeA, _ := web.RegisterSearchProvider(root, &searchProvider{id: "a", available: false})
	description := packagemanifest.Translations("en", "Fetches from this machine.", "zh", "本机获取")
	_, _ = web.RegisterFetchProvider(root, describedFetch{&fetchProvider{id: "http", available: true, description: &description}})
	want := `{"search":[{"id":"b","title":"B search"},{"id":"a"}],"fetch":[{"id":"http","title":"Direct fetch","description":{"en":"Fetches from this machine.","zh":"本机获取"}}]}`
	if got := mustJSON(t, web.ListProviders()); got != want {
		t.Fatal(got)
	}
	disposeA()
	if got := mustJSON(t, web.ListProviders().Search); got != `[{"id":"b","title":"B search"}]` {
		t.Fatal(got)
	}
	fiber, err := root.Plugin(contributor{web}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(web.ListProviders().Search); n != 2 {
		t.Fatalf("search %d", n)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if n := len(web.ListProviders().Search); n != 1 {
		t.Fatalf("after dispose %d", n)
	}
}

func TestResolution(t *testing.T) {
	root, web := mount(t, nil)
	_, _ = web.RegisterSearchProvider(root, &searchProvider{id: "x", available: true, marker: "x"})
	_, _ = web.RegisterSearchProvider(root, &searchProvider{id: "y", available: true, marker: "y"})
	if _, err := web.Search(context.Background(), WebSearchRequest{Query: "q"}); code(err) != "WEB_PROVIDER_AMBIGUOUS" || err.Error() != "multiple usable web providers are registered (x, y); configure one explicitly" {
		t.Fatalf("%v", err)
	}
	_, _ = web.RegisterSearchProvider(root, &searchProvider{id: "deepseek-official", available: true, marker: "official"})
	_, _ = web.RegisterSearchProvider(root, &searchProvider{id: "deepseek-search-api", available: true, marker: "api", sources: 3})
	max := 2
	result, err := web.Search(context.Background(), WebSearchRequest{Query: "q", MaxResults: &max})
	if err != nil || *result.Content != "api" || len(result.Sources) != 2 || !result.Truncated {
		t.Fatalf("%+v %v", result, err)
	}
	result, _ = web.Search(context.Background(), WebSearchRequest{Query: "q", LLMProvider: "deepseek-account"})
	if *result.Content != "official" {
		t.Fatal(*result.Content)
	}
	ready, err := web.SearchReady(context.Background(), "")
	if !ready || err != nil {
		t.Fatal(ready, err)
	}

	root2, configured := mount(t, map[string]any{"searchProvider": "missing", "fetchProvider": "off"})
	_, _ = configured.RegisterFetchProvider(root2, &fetchProvider{id: "off", available: false})
	if _, err := configured.Search(context.Background(), WebSearchRequest{Query: "q"}); code(err) != "WEB_PROVIDER_CONFIGURED_MISSING" || err.Error() != `configured web provider "missing" is not registered` {
		t.Fatalf("%v", err)
	}
	if _, err := configured.Fetch(context.Background(), WebFetchRequest{URL: "u"}); code(err) != "WEB_PROVIDER_CONFIGURED_UNAVAILABLE" {
		t.Fatalf("%v", err)
	}
}

func TestE2EListProviders(t *testing.T) {
	h := gatewaytest.Compose(t, gatewaytest.Step{Plugin: &Plugin{}, Config: map[string]any{"fetchProvider": "http"}})
	// Empty home without provider packages: both lists empty.
	if status, body := h.Call(t, "web/listProviders", `{}`); status != 200 || body != gatewaytest.Value(`{"search":[],"fetch":[]}`) {
		t.Fatalf("%d %s", status, body)
	}
	web, _ := h.Root.Get(Key)
	description := packagemanifest.Translations("en", "Free.", "zh", "免费")
	_, _ = web.RegisterFetchProvider(h.Root, describedFetch{&fetchProvider{id: "http", available: true, description: &description}})
	if status, body := h.Call(t, "web/listProviders", `{}`); status != 200 || body != gatewaytest.Value(`{"search":[],"fetch":[{"id":"http","title":"Direct fetch","description":{"en":"Free.","zh":"免费"}}]}`) {
		t.Fatalf("%d %s", status, body)
	}
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

type contributor struct{ web *WebRuntime }

func (contributor) Name() string { return "contributor" }
func (c contributor) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := c.web.RegisterSearchProvider(ctx, &searchProvider{id: "custom", available: true})
	return err
}
