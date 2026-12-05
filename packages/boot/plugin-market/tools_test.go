// Port of DSH packages/boot/plugin-market/tests/tools.spec.ts.

package pluginmarket

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	native "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	tooltestkit "github.com/zeokeel/zeokeel/packages/test-support/tool-testkit"
)

// mountToolRuntime mounts DSH's tool topology on root: session-projection
// registry, system prompt, tools, and a native root.
func mountToolRuntime(t *testing.T, root cordis.Context) *tools.ToolsService {
	t.Helper()
	for _, plugin := range []cordis.Plugin{sessionprojection.Plugin{}, &systemprompt.Plugin{}, &tools.Plugin{}} {
		if _, err := root.Plugin(plugin, nil); err != nil {
			t.Fatalf("%s: %v", plugin.Name(), err)
		}
	}
	service, found := cordis.Get(root, tools.Key)
	if !found || service == nil {
		t.Fatal("tools service missing")
	}
	if _, err := service.SetRoot(root, native.NewNativeToolRegistry()); err != nil {
		t.Fatal(err)
	}
	return service
}

type toolFixture struct {
	*marketHarness
	tools *tools.ToolsService
	tool  *cordis.Fiber
}

type toolResult struct {
	tools.ToolExecutionResult
	json map[string]any
}

func newToolFixture(t *testing.T, indexes []string, queue *fetchQueue) *toolFixture {
	t.Helper()
	if indexes == nil {
		indexes = []string{urlA}
	}
	if queue == nil {
		queue = &fetchQueue{t: t}
	}
	h := mountMarket(t, map[string]any{"indexes": strings2any(indexes...)}, mountOptions{queue: queue})
	service := mountToolRuntime(t, h.root)
	fiber, err := h.root.Plugin(&ToolsPlugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.root.WhenIdle()
	return &toolFixture{marketHarness: h, tools: service, tool: fiber}
}

func callTool(t *testing.T, root cordis.Context, args any, signal context.Context) toolResult {
	t.Helper()
	if signal == nil {
		signal = context.Background()
	}
	encoded, _ := json.Marshal(args)
	result, err := tooltestkit.ExecuteToolFixture(root, tools.ToolExecutionInput{
		CallID: llm.ToolCallID("market-call"), Name: ToolName, Arguments: encoded, Signal: signal,
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	out := toolResult{ToolExecutionResult: result}
	var text string
	if !result.IsError && json.Unmarshal(result.Value, &text) == nil {
		if err := json.Unmarshal([]byte(text), &out.json); err != nil {
			t.Fatalf("value %s: %v", text, err)
		}
	}
	return out
}

func (f *toolFixture) call(t *testing.T, args any) toolResult {
	t.Helper()
	return callTool(t, f.root, args, nil)
}

var toolDocument = map[string]any{
	"format": 1,
	"title":  map[string]any{"en": "Market", "zh": "市场"},
	"metadata": map[string]any{
		"categories": map[string]any{"tools": map[string]any{"title": "Tools"}}, "labels": map[string]any{"official": map[string]any{"title": "Official"}},
		"sortKeys": map[string]any{"downloads": map[string]any{"title": "Downloads", "order": "desc"}},
	},
	"plugins": []any{
		map[string]any{
			"name": "dsh-a", "author": "Jane", "homepage": "https://example.com/a", "repository": map[string]any{"url": "https://github.com/o/a"},
			"title": map[string]any{"en": "A", "zh": "甲"}, "description": map[string]any{"en": "Does A", "zh": "做甲"},
			"metadata": map[string]any{"category": "tools", "labels": []any{"official"}, "sortKeys": map[string]any{"downloads": 5}},
			"versions": []any{
				map[string]any{"version": "1.0.0", "publishTimestamp": 1790476800, "source": map[string]any{"type": "npm", "registry": "https://r.example/"}},
				map[string]any{"version": "2.0.0", "publishTimestamp": 1790476900, "source": map[string]any{"type": "npm"}, "engines": map[string]any{"dsh": "0.0.1"}},
			},
		},
		map[string]any{"name": "dsh-b", "versions": []any{map[string]any{"version": "2.0.0", "publishTimestamp": 0,
			"source": map[string]any{"type": "git", "url": "https://github.com/o/r", "commit": strings.Repeat("a", 40)}, "engines": map[string]any{"dsh": "0.0.1"}}}},
		map[string]any{"name": "dsh-c", "description": strings.Repeat("x", 400), "versions": []any{map[string]any{"version": "3.0.0", "publishTimestamp": 0, "source": map[string]any{"type": "npm"}}}},
	},
}

// serving answers every index request with document.
func serving(t *testing.T, document any) *fetchQueue {
	queue := &fetchQueue{t: t}
	for range 20 {
		queue.push(jsonRoute(document))
	}
	return queue
}

func TestToolListsConfiguredIndexesWithEnglishTitles(t *testing.T) {
	queue := &fetchQueue{t: t, responses: []route{jsonRoute(map[string]any{"format": 1, "title": "Plain", "plugins": []any{}})}}
	f := newToolFixture(t, nil, queue)
	equalJSON(t, f.call(t, map[string]any{"action": "list_indexes"}).json, `{"indexes":[{"url":"`+urlA+`","title":null}]}`)
	search := func(refresh bool) error {
		_, err := f.market.Search(urlA, MarketQuery{Sort: MarketSort{Kind: SortIndex}, Limit: 1, Refresh: refresh})
		return err
	}
	if err := search(false); err != nil {
		t.Fatal(err)
	}
	equalJSON(t, f.call(t, map[string]any{"action": "list_indexes"}).json, `{"indexes":[{"url":"`+urlA+`","title":"Plain"}]}`)
	queue.push(jsonRoute(map[string]any{"format": 1, "title": map[string]any{"en": "Localized", "zh": "本地化"}, "plugins": []any{}}))
	if err := search(true); err != nil {
		t.Fatal(err)
	}
	equalJSON(t, f.call(t, map[string]any{"action": "list_indexes"}).json, `{"indexes":[{"url":"`+urlA+`","title":"Localized"}]}`)
	queue.push(fail(errOffline))
	if err := search(true); err == nil {
		t.Fatal("resolved")
	}
	equalJSON(t, f.call(t, map[string]any{"action": "list_indexes"}).json,
		`{"indexes":[{"url":"`+urlA+`","title":"Localized","error":"Could not fetch `+urlA+`: offline"}]}`)
}

func TestToolListsUsableGitAddressesWithoutExposingInvalidOnes(t *testing.T) {
	git := "git+ssh://git@github.com/team/plugins.git"
	invalid := "git+https://user:secret@github.com/team/plugins.git"
	f := newToolFixture(t, []string{git, invalid}, nil)
	found := false
	for _, summary := range f.market.ListIndexes() {
		if summary.URL == invalid && summary.Error != "" {
			found = true
		}
	}
	if !found {
		t.Fatal("invalid source listed without an error")
	}
	equalJSON(t, f.call(t, map[string]any{"action": "list_indexes"}).json, `{"indexes":[{"url":"`+git+`","title":null}]}`)
}

func TestToolPagesPluginsWithTheDefaultVersionInstallTarget(t *testing.T) {
	f := newToolFixture(t, nil, serving(t, toolDocument))
	first := f.call(t, map[string]any{"action": "list_plugins", "target": urlA, "limit": 2})
	matchJSON(t, first.json, `{
		"index":"Market",
		"entries":[
			{"name":"dsh-a","title":"A","description":"Does A","author":"Jane","homepage":"https://example.com/a",
			 "repository":{"url":"https://github.com/o/a"},"category":"tools","labels":["official"],"sortKeys":{"downloads":5},
			 "installation":{"status":"not-installed"},
			 "defaultVersion":{"version":"1.0.0","published":"2026-09-27T02:40:00.000Z","compatibility":{"compatible":true},
			   "install":{"target":"dsh-a@1.0.0","registry":"https://r.example/"}},
			 "versionCount":2},
			{"name":"dsh-b","title":"dsh-b","labels":[],"sortKeys":{},"defaultVersion":null,"versionCount":1}
		],
		"total":3,"nextOffset":2}`)
	rest := f.call(t, map[string]any{"action": "list_plugins", "target": urlA, "offset": 2})
	matchJSON(t, rest.json, `{"entries":[{"name":"dsh-c","title":"dsh-c","description":"`+strings.Repeat("x", 300)+`…"}],"total":3,"nextOffset":null}`)
}

func TestToolListsPluginsMatchingAQueryByRelevance(t *testing.T) {
	f := newToolFixture(t, nil, serving(t, toolDocument))
	matchJSON(t, f.call(t, map[string]any{"action": "list_plugins", "target": urlA, "query": "做甲"}).json, `{"entries":[{"name":"dsh-a"}],"total":1,"nextOffset":null}`)
	matchJSON(t, f.call(t, map[string]any{"action": "list_plugins", "target": urlA, "query": "  "}).json, `{"total":3}`)
}

func TestToolPagesOnePluginsVersions(t *testing.T) {
	f := newToolFixture(t, nil, serving(t, toolDocument))
	matchJSON(t, f.call(t, map[string]any{"action": "list_versions", "target": urlA, "name": "dsh-a", "limit": 1}).json, `{
		"name":"dsh-a","defaultVersion":"1.0.0","total":2,"nextOffset":1,
		"versions":[{"version":"2.0.0","compatibility":{"compatible":false,"requirements":{"engines.dsh":"0.0.1"}},"install":{"target":"dsh-a@2.0.0"}}]}`)
	matchJSON(t, f.call(t, map[string]any{"action": "list_versions", "target": urlA, "name": "dsh-b"}).json,
		`{"defaultVersion":null,"nextOffset":null,"versions":[{"install":{"target":"git+https://github.com/o/r.git#`+strings.Repeat("a", 40)+`"}}]}`)
}

func expectFailureInfo(t *testing.T, result toolResult, name, code string) {
	t.Helper()
	if !result.IsError || result.Error == nil || result.Error.Info == nil || result.Error.Info.Name != name || result.Error.Info.Code != code {
		t.Fatalf("result = %+v (%+v)", result.ToolExecutionResult, result.Error)
	}
}

func TestToolRejectsIncompleteOrUnboundedRequests(t *testing.T) {
	for _, args := range []map[string]any{
		{"action": "list_plugins"},
		{"action": "list_plugins", "target": urlA, "offset": -1},
		{"action": "list_plugins", "target": urlA, "limit": 0},
		{"action": "list_plugins", "target": urlA, "limit": 101},
		{"action": "list_plugins", "target": urlA, "offset": 1.5},
		{"action": "list_versions", "name": "dsh-a"},
		{"action": "list_versions", "target": urlA},
		{"action": "list_versions", "target": urlA, "name": "dsh-a", "limit": 101},
	} {
		encoded, _ := json.Marshal(args)
		t.Run(string(encoded), func(t *testing.T) {
			f := newToolFixture(t, nil, serving(t, toolDocument))
			expectFailureInfo(t, f.call(t, args), "ToolArgsError", "INVALID_ARGS")
		})
	}
}

func TestToolRejectsAnUnconfiguredIndexOrUnlistedBundle(t *testing.T) {
	cases := []struct {
		args          map[string]any
		code, message string
	}{
		{map[string]any{"action": "list_plugins", "target": "https://unknown.example/index.json"}, "PLUGIN_MARKET_INDEX_NOT_FOUND", "Not a configured index source: https://unknown.example/index.json"},
		{map[string]any{"action": "list_versions", "target": urlA, "name": "dsh-missing"}, "PLUGIN_MARKET_PLUGIN_NOT_FOUND", "dsh-missing is not listed in " + urlA},
	}
	for _, c := range cases {
		t.Run(c.code, func(t *testing.T) {
			f := newToolFixture(t, nil, serving(t, toolDocument))
			result := f.call(t, c.args)
			want := &tools.ToolFailure{Message: c.message, Info: &tools.ToolErrorInfo{Name: "PluginMarketError", Code: c.code}}
			if !reflect.DeepEqual(result.Error, want) {
				t.Fatalf("error = %+v, %+v", result.Error, result.Error.Info)
			}
		})
	}
}

func TestToolConvertsTheMarketRemoteFailure(t *testing.T) {
	cases := []struct {
		label  string
		answer route
		code   string
	}{
		{"an unreachable index", fail(errors.New("fetch failed")), "PLUGIN_MARKET_FETCH_FAILED"},
		{"a non-2xx index", respond(404, "missing"), "PLUGIN_MARKET_FETCH_FAILED"},
		{"an invalid index document", jsonRoute(map[string]any{"format": 2}), "PLUGIN_MARKET_INVALID_INDEX"},
	}
	for _, c := range cases {
		t.Run(c.label, func(t *testing.T) {
			f := newToolFixture(t, nil, &fetchQueue{t: t, responses: []route{c.answer}})
			expectFailureInfo(t, f.call(t, map[string]any{"action": "list_plugins", "target": urlA}), "PluginMarketError", c.code)
		})
	}
}

func TestToolReportsAConfiguredInvalidIndexURL(t *testing.T) {
	invalid := "https://user:secret@market.example/index.json"
	f := newToolFixture(t, []string{urlA, invalid}, serving(t, toolDocument))
	expectFailureInfo(t, f.call(t, map[string]any{"action": "list_plugins", "target": invalid}), "PluginMarketError", "PLUGIN_MARKET_INVALID_INDEX_URL")
}

// failingMarket fails the next searches with queued errors, then delegates
// (DSH `vi.spyOn(ctx.pluginMarket, 'search').mockRejectedValueOnce`).
type failingMarket struct {
	ToolMarket
	mu       sync.Mutex
	failures []error
}

func (f *failingMarket) Search(url string, query MarketQuery) (*MarketSearchResult, error) {
	f.mu.Lock()
	if len(f.failures) > 0 {
		err := f.failures[0]
		f.failures = f.failures[1:]
		f.mu.Unlock()
		return nil, err
	}
	f.mu.Unlock()
	return f.ToolMarket.Search(url, query)
}

func TestToolKeepsAHarnessErrorAndClassifiesAnyOtherFailure(t *testing.T) {
	h := mountMarket(t, nil, mountOptions{queue: serving(t, toolDocument)})
	market := &failingMarket{ToolMarket: h.market, failures: []error{
		tools.NewToolArgsError([]string{"limit must be small"}), errors.New("index cache broke"), errors.New("bare failure"),
	}}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := cordis.Provide(root, cordis.NewServiceKey[ToolMarket](ServiceName), ToolMarket(market)); err != nil {
		t.Fatal(err)
	}
	mountToolRuntime(t, root)
	if _, err := root.Plugin(&ToolsPlugin{}, nil); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	args := map[string]any{"action": "list_plugins", "target": urlA}
	expectFailureInfo(t, callTool(t, root, args, nil), "ToolArgsError", "INVALID_ARGS")
	result := callTool(t, root, args, nil)
	want := &tools.ToolFailure{Message: "index cache broke", Info: &tools.ToolErrorInfo{Name: "PluginMarketError", Code: "PLUGIN_MARKET_FAILED"}}
	if !reflect.DeepEqual(result.Error, want) {
		t.Fatalf("error = %+v", result.Error)
	}
	if result := callTool(t, root, args, nil); result.Error == nil || result.Error.Message != "bare failure" {
		t.Fatalf("error = %+v", result.Error)
	}
}

func TestToolPresentsAReadAndDisposesItsRegistration(t *testing.T) {
	f := newToolFixture(t, nil, nil)
	definition, err := f.tools.Get(ToolName, nil)
	if err != nil || definition == nil || definition.PresentCall == nil {
		t.Fatalf("definition = %v, %v", definition, err)
	}
	matchJSON(t, definition.PresentCall(json.RawMessage(`{"action":"list_indexes"}`)), `{"card":"generic","kind":"read"}`)
	if err := f.tool.Dispose(); err != nil {
		t.Fatal(err)
	}
	if definition, _ := f.tools.Get(ToolName, nil); definition != nil {
		t.Fatal("tool still registered")
	}
}

func TestToolStopsWaitingForASlowIndexWhenCancelled(t *testing.T) {
	release := make(chan struct{})
	queue := &fetchQueue{t: t, responses: []route{func(request *http.Request) (*http.Response, error) {
		<-release
		return jsonRoute(toolDocument)(request)
	}}}
	f := newToolFixture(t, nil, queue)
	first, cancelFirst := context.WithCancelCause(context.Background())
	second, cancelSecond := context.WithCancelCause(context.Background())
	results := make(chan toolResult, 2)
	for _, signal := range []context.Context{first, second} {
		go func() {
			results <- callTool(t, f.root, map[string]any{"action": "list_plugins", "target": urlA}, signal)
		}()
	}
	eventually(t, func() bool { return queue.count() == 1 })
	cancelFirst(errors.New("cancelled by user"))
	cancelSecond(errors.New("plain reason"))
	for range 2 {
		if result := <-results; !result.IsError {
			t.Fatalf("result = %+v", result)
		}
	}
	close(release)
	eventually(t, func() bool {
		summaries := f.market.ListIndexes()
		return len(summaries) == 1 && summaries[0].Title != nil && reflect.DeepEqual(jsonOf(t, summaries[0].Title), jsonOf(t, toolDocument["title"]))
	})
}

func TestToolRegistersOnlyWhileThePluginMarketServiceIsMounted(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := cordis.Provide(root, cordis.NewServiceKey[MarketPluginManager]("pluginManager"), MarketPluginManager(&fakeManager{})); err != nil {
		t.Fatal(err)
	}
	service := mountToolRuntime(t, root)
	if _, err := root.Plugin(&ToolsPlugin{}, nil); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	registered := func() bool {
		definition, _ := service.Get(ToolName, nil)
		return definition != nil
	}
	if registered() {
		t.Fatal("registered without the market")
	}
	market, err := root.Plugin(&Plugin{}, map[string]any{"indexes": []any{}, "detailCacheDir": unusedCache})
	if err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	eventually(t, registered)
	if err := market.Dispose(); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	eventually(t, func() bool { return !registered() })
}
