package pluginmarket

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	pluginmanager "github.com/zeokeel/zeokeel/packages/boot/plugin-manager"
	connection "github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// unusedCache is the clone cache directory of services whose tests read no
// repository; nothing creates it.
const unusedCache = "/nonexistent/plugin-market-detail-cache"

const (
	urlA = "https://market.example/index.json"
	urlB = "https://other.example/index.json"
)

// fakeManager is the `pluginManager` double.
type fakeManager struct {
	mu         sync.Mutex
	bundles    []pluginmanager.BundleInfo
	exemptions map[string][]string
	listed     int
}

func (f *fakeManager) ListBundles() ([]pluginmanager.BundleInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listed++
	return f.bundles, nil
}

func (f *fakeManager) ListVersionExemptions() (pluginmanager.VersionExemptions, error) {
	exemptions := f.exemptions
	if exemptions == nil {
		exemptions = map[string][]string{}
	}
	return pluginmanager.VersionExemptions{Exemptions: exemptions, Warnings: []string{}}, nil
}

// fakeSettings is the `settings` double.
type fakeSettings struct {
	mu      sync.Mutex
	updates []settingsUpdate
}

type settingsUpdate struct {
	ns    string
	patch any
}

func (f *fakeSettings) Update(ns string, patch any, _ *int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates = append(f.updates, settingsUpdate{ns: ns, patch: patch})
	return nil
}

// fakeConnection is the `connection` double recording Fetch routes.
type fakeConnection struct {
	mu     sync.Mutex
	routes map[string]func(*http.Request) (*connection.Response, error)
}

func (f *fakeConnection) RegisterFetch(_ cordis.Context, route connection.ConnectionFetchRoute) (func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.routes == nil {
		f.routes = map[string]func(*http.Request) (*connection.Response, error){}
	}
	f.routes[route.Path] = route.Fetch
	return func() {
		f.mu.Lock()
		delete(f.routes, route.Path)
		f.mu.Unlock()
	}, nil
}

func (f *fakeConnection) route(path string) func(*http.Request) (*connection.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.routes[path]
}

// fetchQueue is the index request seam answering requests in order (DSH
// `serve(...responses)`); a request past the end fails the test.
type fetchQueue struct {
	t         *testing.T
	mu        sync.Mutex
	responses []route
	requests  []*http.Request
}

func (q *fetchQueue) fetch(request *http.Request) (*http.Response, error) {
	q.mu.Lock()
	q.requests = append(q.requests, request)
	if len(q.responses) == 0 {
		q.mu.Unlock()
		q.t.Errorf("unexpected fetch %s", request.URL)
		return nil, fmt.Errorf("unexpected fetch")
	}
	next := q.responses[0]
	q.responses = q.responses[1:]
	q.mu.Unlock()
	return next(request)
}

func (q *fetchQueue) count() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.requests)
}

func (q *fetchQueue) push(responses ...route) {
	q.mu.Lock()
	q.responses = append(q.responses, responses...)
	q.mu.Unlock()
}

// jsonRoute answers 200 with value as JSON.
func jsonRoute(value any) route {
	bytes, _ := json.Marshal(value)
	return ok(string(bytes))
}

// waitForAbort settles only when its request is aborted.
func waitForAbort(request *http.Request) (*http.Response, error) {
	<-request.Context().Done()
	return nil, context.Cause(request.Context())
}

// bodyRoute answers 200 with a body reader.
func bodyRoute(body io.Reader, header http.Header) route {
	return func(*http.Request) (*http.Response, error) {
		if header == nil {
			header = http.Header{}
		}
		return &http.Response{StatusCode: 200, Header: header, Body: io.NopCloser(body)}, nil
	}
}

type mountOptions struct {
	bundles    []pluginmanager.BundleInfo
	exemptions map[string][]string
	settings   *fakeSettings
	noEntry    bool
	profile    *appboot.ProfileContext
	connection *fakeConnection
	// transport serves detail reads; nil leaves the default.
	transport http.RoundTripper
	// queue answers index requests; nil uses transport through the default
	// fetch.
	queue *fetchQueue
	setup func(*PluginMarket)
	// noManagerMethods mounts a manager without the listing methods.
	noManagerMethods bool
}

// testMarketPlugin is the Loader row with the seams a test sets before the
// service mounts (DSH `CapturingMarket`).
type testMarketPlugin struct {
	options mountOptions
	market  *PluginMarket
}

func (*testMarketPlugin) Name() string                      { return PackageName }
func (*testMarketPlugin) Inject() []string                  { return Inject }
func (*testMarketPlugin) ConfigSchema() cordis.ConfigSchema { return Config }

func (p *testMarketPlugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var options Options
	if err := schemastery.Decode(value, &options); err != nil {
		return err
	}
	raw, _ := ctx.GetNamed(pluginmanager.ServiceName)
	manager, _ := raw.(MarketPluginManager)
	profile, _ := ctx.Get(appboot.ProfileContextKey)
	entryID := "plugin-market"
	if p.options.noEntry {
		entryID = ""
	}
	market, err := newPluginMarket(ctx, options, manager, profile, entryID, marketOptions{transport: p.options.transport})
	if err != nil {
		return err
	}
	if p.options.queue != nil {
		market.fetch = p.options.queue.fetch
	}
	if p.options.setup != nil {
		p.options.setup(market)
	}
	p.market = market
	return market.mount(ctx)
}

type marketHarness struct {
	root    cordis.Context
	fiber   *cordis.Fiber
	market  *PluginMarket
	manager *fakeManager
}

// emptyManager is a `pluginManager` without listing methods.
type emptyManager struct{}

// mountMarket mounts the service with config over `{ indexes: [urlA],
// detailCacheDir: unusedCache }`.
func mountMarket(t *testing.T, config map[string]any, options mountOptions) *marketHarness {
	t.Helper()
	harness, err := tryMountMarket(t, config, options)
	if err != nil {
		t.Fatalf("mount: %v", err)
	}
	return harness
}

func tryMountMarket(t *testing.T, config map[string]any, options mountOptions) (*marketHarness, error) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	manager := &fakeManager{bundles: options.bundles, exemptions: options.exemptions}
	if manager.bundles == nil {
		manager.bundles = []pluginmanager.BundleInfo{}
	}
	if options.noManagerMethods {
		if _, err := cordis.Provide(root, cordis.NewServiceKey[emptyManager](pluginmanager.ServiceName), emptyManager{}); err != nil {
			t.Fatal(err)
		}
	} else if _, err := cordis.Provide(root, cordis.NewServiceKey[MarketPluginManager](pluginmanager.ServiceName), MarketPluginManager(manager)); err != nil {
		t.Fatal(err)
	}
	if options.settings != nil {
		if _, err := cordis.Provide(root, cordis.NewServiceKey[settingsWriter]("settings"), settingsWriter(options.settings)); err != nil {
			t.Fatal(err)
		}
	}
	if options.profile != nil {
		if _, err := cordis.Provide(root, appboot.ProfileContextKey, options.profile); err != nil {
			t.Fatal(err)
		}
	}
	if options.connection != nil {
		if _, err := cordis.Provide(root, cordis.NewServiceKey[fetchRegistry](connection.ServiceName), fetchRegistry(options.connection)); err != nil {
			t.Fatal(err)
		}
	}
	resolved := map[string]any{"indexes": []any{urlA}}
	if options.profile == nil {
		resolved["detailCacheDir"] = unusedCache
	}
	for key, value := range config {
		// nil leaves a field unset.
		if value == nil {
			delete(resolved, key)
			continue
		}
		resolved[key] = value
	}
	plugin := &testMarketPlugin{options: options}
	fiber, err := root.Plugin(plugin, resolved)
	if err != nil {
		return nil, err
	}
	root.WhenIdle()
	if err := fiber.Error(); err != nil {
		return nil, err
	}
	if plugin.market == nil {
		return nil, fmt.Errorf("market did not mount")
	}
	return &marketHarness{root: root, fiber: fiber, market: plugin.market, manager: manager}, nil
}

// readAll is the first page of up to 100 plugins in index order.
func readAll(m *PluginMarket, url string, refresh bool) (*MarketSearchResult, error) {
	return m.Search(url, MarketQuery{Sort: MarketSort{Kind: SortIndex}, Offset: 0, Limit: 100, Refresh: refresh})
}

func names(result *MarketSearchResult) []string {
	out := []string{}
	for _, entry := range result.Entries {
		out = append(out, entry.Name)
	}
	return out
}

func indexDoc(plugins ...any) map[string]any {
	if plugins == nil {
		plugins = []any{}
	}
	return map[string]any{"format": 1, "title": map[string]any{"en": "Market", "zh": "市场"}, "description": "Bundles", "plugins": plugins}
}

func release(version string, fields map[string]any) map[string]any {
	out := map[string]any{"version": version, "publishTimestamp": 1, "source": map[string]any{"type": "npm"}}
	for key, value := range fields {
		out[key] = value
	}
	return out
}

func entry(name string, fields map[string]any, versions ...map[string]any) map[string]any {
	if versions == nil {
		versions = []map[string]any{release("1.0.0", nil)}
	}
	out := map[string]any{"name": name, "versions": versions}
	for key, value := range fields {
		out[key] = value
	}
	return out
}

func bundle(name string, edit func(*pluginmanager.BundleInfo)) pluginmanager.BundleInfo {
	info := pluginmanager.BundleInfo{
		Name: name, Availability: "profile", Enabled: true, Installed: true, Removable: true,
		Rows: []pluginmanager.BundleRowInfo{}, Overrides: []string{},
	}
	if edit != nil {
		edit(&info)
	}
	return info
}

func strings2any(values ...string) []any {
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = value
	}
	return out
}

var _ = strings.TrimSpace
