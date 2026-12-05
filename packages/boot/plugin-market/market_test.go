// Port of DSH packages/boot/plugin-market/tests/market.spec.ts.

package pluginmarket

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	pluginmanager "github.com/zeokeel/zeokeel/packages/boot/plugin-manager"
	plugindetail "github.com/zeokeel/zeokeel/packages/util/plugin-detail"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
)

// gitReads is the RepositoryCache.readIndex double.
type gitReads struct {
	mu      sync.Mutex
	answers []func(ctx context.Context) ([]byte, bool, error)
	calls   [][]any
	signals []context.Context
}

func (g *gitReads) read(ctx context.Context, repository, ref, path string, maxBytes int64) ([]byte, bool, error) {
	g.mu.Lock()
	g.calls = append(g.calls, []any{repository, ref, path, maxBytes})
	g.signals = append(g.signals, ctx)
	if len(g.answers) == 0 {
		g.mu.Unlock()
		return nil, false, errors.New("unexpected Git read")
	}
	answer := g.answers[0]
	g.answers = g.answers[1:]
	g.mu.Unlock()
	return answer(ctx)
}

func (g *gitReads) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.calls)
}

func gitBody(value any) func(context.Context) ([]byte, bool, error) {
	bytes, _ := json.Marshal(value)
	return func(context.Context) ([]byte, bool, error) { return bytes, true, nil }
}

func gitWaitForAbort(ctx context.Context) ([]byte, bool, error) {
	<-ctx.Done()
	return nil, false, context.Cause(ctx)
}

func searchErr(m *PluginMarket, url string) error {
	_, err := readAll(m, url, false)
	return err
}

func entryNames(t *testing.T, m *PluginMarket, url string, refresh bool) []string {
	t.Helper()
	result, err := readAll(m, url, refresh)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	return names(result)
}

func TestUsesGitToReadAConfiguredIndexAndRefreshesIt(t *testing.T) {
	url := "git+ssh://git@github.com/team/plugins.git?path=market%2Findex.json&ref=release%2Fstable"
	git := &gitReads{answers: []func(context.Context) ([]byte, bool, error){
		gitBody(indexDoc(entry("first", nil))), gitBody(indexDoc(entry("second", nil))),
	}}
	queue := &fetchQueue{t: t}
	h := mountMarket(t, map[string]any{"indexes": strings2any(url), "maxBytes": 4096}, mountOptions{
		queue: queue, setup: func(m *PluginMarket) { m.readIndex = git.read },
	})
	for range 2 {
		if got := entryNames(t, h.market, url, false); !reflect.DeepEqual(got, []string{"first"}) {
			t.Fatalf("names = %v", got)
		}
	}
	if git.count() != 1 {
		t.Fatalf("git reads = %d", git.count())
	}
	if got := entryNames(t, h.market, url, true); !reflect.DeepEqual(got, []string{"second"}) {
		t.Fatalf("refreshed names = %v", got)
	}
	want := []any{"ssh://git@github.com/team/plugins.git", "release/stable", "market/index.json", int64(4096)}
	if git.count() != 2 || !reflect.DeepEqual(git.calls[1], want) {
		t.Fatalf("git calls = %v", git.calls)
	}
	if queue.count() != 0 {
		t.Fatal("fetch called")
	}
}

func TestLetsAGitIndexReadOutliveTheHTTPDeadline(t *testing.T) {
	url := "git+ssh://git@github.com/team/plugins.git"
	const fetchTimeoutMs, detailGitTimeoutMs = 15_000, 60_000
	var mu sync.Mutex
	var deadlines []int64
	cancels := map[int64]context.CancelCauseFunc{}
	git := &gitReads{answers: []func(context.Context) ([]byte, bool, error){gitWaitForAbort}}
	queue := &fetchQueue{t: t, responses: []route{waitForAbort}}
	h := mountMarket(t, map[string]any{"indexes": strings2any(urlA, url), "fetchTimeoutMs": fetchTimeoutMs, "detailGitTimeoutMs": detailGitTimeoutMs},
		mountOptions{queue: queue, setup: func(m *PluginMarket) {
			m.readIndex = git.read
			m.deadline = func(parent context.Context, ms int64) (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancelCause(parent)
				mu.Lock()
				deadlines = append(deadlines, ms)
				cancels[ms] = cancel
				mu.Unlock()
				return ctx, func() { cancel(context.Canceled) }
			}
		}})
	httpDone := make(chan error, 1)
	gitDone := make(chan error, 1)
	go func() { httpDone <- searchErr(h.market, urlA) }()
	go func() { gitDone <- searchErr(h.market, url) }()
	eventually(t, func() bool { return queue.count() == 1 && git.count() == 1 })
	mu.Lock()
	cancels[fetchTimeoutMs](errors.New("HTTP deadline"))
	mu.Unlock()
	matchJSON(t, remoteOf(t, <-httpDone), `{"code":"plugin-market/fetch-failed","details":{"reason":"HTTP deadline"}}`)
	if git.signals[0].Err() != nil {
		t.Fatal("the Git read was aborted at the HTTP deadline")
	}
	mu.Lock()
	sorted := slices.Sorted(slices.Values(deadlines))
	mu.Unlock()
	if !reflect.DeepEqual(sorted, []int64{fetchTimeoutMs, detailGitTimeoutMs}) {
		t.Fatalf("deadlines = %v", deadlines)
	}
	mu.Lock()
	cancels[detailGitTimeoutMs](errors.New("Git deadline"))
	mu.Unlock()
	matchJSON(t, remoteOf(t, <-gitDone), `{"code":"plugin-market/fetch-failed","details":{"reason":"Git deadline"}}`)
}

func TestReportsAGitReadFailureWithoutForwardingSubprocessDiagnostics(t *testing.T) {
	raw := "raw Git diagnostics"
	cases := []struct {
		err     error
		message string
	}{
		{plugindetail.NewDetailFailure(plugindetail.ReasonDenied, raw, nil), "Check Host Git authentication"},
		{plugindetail.NewDetailFailure(plugindetail.ReasonGitUnavailable, raw, nil), "Git is unavailable on the Host"},
		{plugindetail.NewDetailFailure(plugindetail.ReasonNetwork, raw, nil), "Git could not connect"},
		{plugindetail.NewDetailFailure(plugindetail.ReasonTooLarge, raw, nil), "exceeds its size limit"},
		{plugindetail.NewDetailFailure(plugindetail.ReasonInvalid, raw, nil), "Git could not read the index file"},
		{errors.New(raw), "Git could not read the index file"},
		{nil, "No regular index file at index.json"},
	}
	for _, c := range cases {
		t.Run(c.message, func(t *testing.T) {
			url := "git+https://github.com/team/plugins.git"
			answer := func(context.Context) ([]byte, bool, error) { return nil, false, c.err }
			git := &gitReads{answers: []func(context.Context) ([]byte, bool, error){answer}}
			h := mountMarket(t, map[string]any{"indexes": strings2any(url)}, mountOptions{setup: func(m *PluginMarket) { m.readIndex = git.read }})
			result := remoteOf(t, searchErr(h.market, url))
			if result["code"] != CodeFetchFailed || !strings.Contains(result["message"].(string), c.message) {
				t.Fatalf("result = %v", result)
			}
			if strings.Contains(h.market.ListIndexes()[0].Error, raw) {
				t.Fatalf("listed error = %s", h.market.ListIndexes()[0].Error)
			}
		})
	}
}

func TestCancelsTheGitIndexReadWhenTheMarketIsDisposed(t *testing.T) {
	url := "git+ssh://git@github.com/team/plugins.git"
	git := &gitReads{answers: []func(context.Context) ([]byte, bool, error){gitWaitForAbort}}
	h := mountMarket(t, map[string]any{"indexes": strings2any(url)}, mountOptions{setup: func(m *PluginMarket) { m.readIndex = git.read }})
	pending := make(chan error, 1)
	go func() { pending <- searchErr(h.market, url) }()
	eventually(t, func() bool { return git.count() == 1 })
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	matchJSON(t, remoteOf(t, <-pending), `{"code":"plugin-market/fetch-failed","details":{"reason":"Plugin market disposed"}}`)
}

func TestRefusesAMalformedGitURLWithoutIncludingTheRawAddress(t *testing.T) {
	h := mountMarket(t, nil, mountOptions{settings: &fakeSettings{}})
	equalJSON(t, remoteOf(t, h.market.SetIndexes([]string{"git+ssh://["})),
		`{"code":"plugin-market/invalid-index-url","message":"Use a valid Git repository address","details":{"url":"","reason":"git-source"}}`)
}

func TestReadsAnIndexWithInstallationStatusCompatibilityAndInstallArguments(t *testing.T) {
	runtime := appboot.DshRuntimeVersion
	queue := &fetchQueue{t: t, responses: []route{jsonRoute(indexDoc(
		entry("absent", map[string]any{"icon": "a.svg", "author": "Jane"}),
		entry("same", nil, release("1.0.0", map[string]any{"engines": map[string]any{"dsh": runtime}})),
		entry("older", nil, release("2.0.0", nil)),
		entry("newer", nil),
		entry("unknown", nil),
		entry("unparsed", nil),
		entry("shipped", nil),
		entry("catalog", nil),
		entry("incompatible", nil, release("1.0.0", map[string]any{"engines": map[string]any{"dsh": "0.0.1"}})),
		entry("exempted", nil, release("1.0.0", map[string]any{"engines": map[string]any{"dsh": "0.0.1"}, "source": map[string]any{"type": "npm", "registry": "https://r.example/"}})),
	))}}
	version := func(v string) func(*pluginmanager.BundleInfo) {
		return func(b *pluginmanager.BundleInfo) { b.Version = v }
	}
	h := mountMarket(t, nil, mountOptions{queue: queue, bundles: []pluginmanager.BundleInfo{
		bundle("same", version("1.0.0")), bundle("older", version("1.5.0")), bundle("newer", version("3.0.0")),
		bundle("unknown", nil), bundle("unparsed", version("local")),
		bundle("shipped", func(b *pluginmanager.BundleInfo) {
			b.Installed, b.Optional, b.Availability, b.Version = false, true, "installation", "1.0.0"
		}),
		bundle("catalog", func(b *pluginmanager.BundleInfo) {
			b.Installed, b.Official, b.Availability = false, true, "missing"
			b.InstallTarget = &pluginmanager.InstallTarget{Spec: "catalog@1.0.0", Version: "1.0.0"}
		}),
		bundle("incompatible", version("0.9.0")),
	}, exemptions: map[string][]string{"exempted@1.0.0": {runtime}}})
	listing, err := readAll(h.market, urlA, false)
	if err != nil {
		t.Fatal(err)
	}
	if queue.requests[0].URL.String() != urlA {
		t.Fatalf("fetched %s", queue.requests[0].URL)
	}
	matchJSON(t, listing, `{"url":"`+urlA+`","title":{"en":"Market","zh":"市场"},"description":"Bundles","metadata":{"categories":{},"labels":{},"sortKeys":{}}}`)
	by := map[string]MarketListingEntry{}
	for _, item := range listing.Entries {
		by[item.Name] = item
	}
	matchJSON(t, by["absent"], `{"icon":"https://market.example/a.svg","author":"Jane","defaultVersion":"1.0.0","installation":{"status":"not-installed"},
		"versions":[{"version":"1.0.0","engines":{},"install":{"spec":"absent@1.0.0"},"compatibility":{"compatible":true}}]}`)
	equalJSON(t, by["same"].Installation, `{"status":"installed","installedVersion":"1.0.0"}`)
	equalJSON(t, by["older"].Installation, `{"status":"update-available","installedVersion":"1.5.0"}`)
	equalJSON(t, by["newer"].Installation, `{"status":"different-version","installedVersion":"3.0.0"}`)
	equalJSON(t, by["unknown"].Installation, `{"status":"different-version"}`)
	equalJSON(t, by["unparsed"].Installation, `{"status":"different-version","installedVersion":"local"}`)
	equalJSON(t, by["shipped"].Installation, `{"status":"provided","installedVersion":"1.0.0"}`)
	equalJSON(t, by["catalog"].Installation, `{"status":"not-installed"}`)
	if by["incompatible"].DefaultVersion != "" {
		t.Fatalf("incompatible default = %s", by["incompatible"].DefaultVersion)
	}
	equalJSON(t, by["incompatible"].Installation, `{"status":"update-available","installedVersion":"0.9.0"}`)
	equalJSON(t, by["incompatible"].Versions[0].Compatibility,
		`{"compatible":false,"runtimeVersion":"`+runtime+`","requirements":{"engines.dsh":"0.0.1"},"exempted":false}`)
	matchJSON(t, by["exempted"].Versions[0], `{"install":{"spec":"exempted@1.0.0","registry":"https://r.example/"},"compatibility":{"compatible":false,"exempted":true}}`)
	equalJSON(t, h.market.ListIndexes(), `[{"url":"`+urlA+`","title":{"en":"Market","zh":"市场"},"description":"Bundles"}]`)
}

func TestHTTPFetchRefusesRedirects(t *testing.T) {
	transport := serve(t, map[string]route{urlA: func(*http.Request) (*http.Response, error) {
		response, _ := respond(302, "")(nil)
		response.Header.Set("Location", urlB)
		return response, nil
	}})
	h := mountMarket(t, nil, mountOptions{transport: transport})
	matchJSON(t, remoteOf(t, searchErr(h.market, urlA)),
		`{"code":"plugin-market/fetch-failed","details":{"reason":"fetch failed: unexpected redirect"}}`)
	if calls := transport.calls(); !reflect.DeepEqual(calls, []string{urlA}) {
		t.Fatalf("calls = %v", calls)
	}
}

func TestDefaultsToTheHighestCompatibleStableVersion(t *testing.T) {
	incompatible := map[string]any{"engines": map[string]any{"dsh": "0.0.1"}}
	queue := &fetchQueue{t: t, responses: []route{jsonRoute(indexDoc(
		entry("mixed", nil, release("2.0.0-rc.1", nil), release("1.0.0", nil), release("1.1.0", incompatible)),
		entry("previews", nil, release("1.0.0-beta.1", nil), release("1.0.0-rc.1", incompatible)),
		entry("only-preview-stable", nil, release("2.0.0-rc.1", nil), release("1.0.0", incompatible)),
	))}}
	h := mountMarket(t, nil, mountOptions{queue: queue, bundles: []pluginmanager.BundleInfo{
		bundle("mixed", func(b *pluginmanager.BundleInfo) { b.Version = "1.0.0" }),
	}})
	result, err := readAll(h.market, urlA, false)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]MarketListingEntry{}
	for _, item := range result.Entries {
		by[item.Name] = item
	}
	var versions []string
	for _, version := range by["mixed"].Versions {
		versions = append(versions, version.Version)
	}
	if !reflect.DeepEqual(versions, []string{"2.0.0-rc.1", "1.1.0", "1.0.0"}) {
		t.Fatalf("versions = %v", versions)
	}
	if by["mixed"].DefaultVersion != "1.0.0" {
		t.Fatalf("mixed default = %s", by["mixed"].DefaultVersion)
	}
	equalJSON(t, by["mixed"].Installation, `{"status":"installed","installedVersion":"1.0.0"}`)
	if by["previews"].DefaultVersion != "1.0.0-beta.1" || by["only-preview-stable"].DefaultVersion != "" {
		t.Fatalf("defaults = %s, %s", by["previews"].DefaultVersion, by["only-preview-stable"].DefaultVersion)
	}
}

func TestReportsAProvidedBundleWithoutAVersion(t *testing.T) {
	queue := &fetchQueue{t: t, responses: []route{jsonRoute(indexDoc(entry("shipped", nil)))}}
	h := mountMarket(t, nil, mountOptions{queue: queue, bundles: []pluginmanager.BundleInfo{
		bundle("shipped", func(b *pluginmanager.BundleInfo) {
			b.Installed, b.Optional, b.Availability = false, true, "installation"
		}),
	}})
	result, err := readAll(h.market, urlA, false)
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, result.Entries[0].Installation, `{"status":"provided"}`)
}

func TestMarksVersionsNewerThanAGitCopyAsUpdates(t *testing.T) {
	commit := func(digit string) string { return strings.Repeat(digit, 40) }
	git := func(version, digit, path string) map[string]any {
		return release(version, map[string]any{"source": map[string]any{"type": "git", "url": "https://git.example/o/plugins", "commit": commit(digit), "path": path}})
	}
	versions := []map[string]any{git("1.3.0", "d", "packages/q"), git("1.2.0", "c", "packages/p"), release("1.1.0", nil), git("1.0.0", "a", "packages/p"), git("0.9.0", "9", "packages/p")}
	var plugins []any
	for _, name := range []string{"from-git", "from-registry", "no-source", "no-version", "unpinned"} {
		plugins = append(plugins, entry(name, nil, versions...))
	}
	queue := &fetchQueue{t: t, responses: []route{jsonRoute(indexDoc(plugins...))}}
	pinned := "git+ssh://git@git.example/o/plugins.git#" + commit("a") + "&path:/packages/p"
	with := func(version, update, source string) func(*pluginmanager.BundleInfo) {
		return func(b *pluginmanager.BundleInfo) { b.Version, b.Update, b.Source = version, update, source }
	}
	h := mountMarket(t, nil, mountOptions{queue: queue, bundles: []pluginmanager.BundleInfo{
		bundle("from-git", with("1.0.0", "git", pinned)),
		bundle("from-registry", with("1.0.0", "registry", "from-registry@1.0.0")),
		bundle("no-source", with("1.0.0", "git", "")),
		bundle("no-version", with("", "git", pinned)),
		bundle("unpinned", with("1.0.0", "git", "git+https://git.example/o/plugins.git#main&path:/packages/p")),
	}})
	result, err := readAll(h.market, urlA, false)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]MarketListingEntry{}
	for _, item := range result.Entries {
		by[item.Name] = item
	}
	// The SSH form a profile saved has the HTTPS form's origin; another
	// directory of the repository is another plugin.
	var updates []string
	for _, version := range by["from-git"].Versions {
		updates = append(updates, fmt.Sprintf("%s=%v", version.Version, version.Update))
	}
	if !reflect.DeepEqual(updates, []string{"1.3.0=false", "1.2.0=true", "1.1.0=false", "1.0.0=false", "0.9.0=false"}) {
		t.Fatalf("updates = %v", updates)
	}
	equalJSON(t, by["from-git"].Versions[1].Install, `{"spec":"git+https://git.example/o/plugins.git#`+commit("c")+`&path:/packages/p"}`)
	for _, name := range []string{"from-registry", "no-source", "no-version", "unpinned"} {
		for _, version := range by[name].Versions {
			if version.Update {
				t.Fatalf("%s %s is an update", name, version.Version)
			}
		}
	}
}

func TestMatchesACopyPnpmSavedAsAKnownHostShortcut(t *testing.T) {
	commit := func(digit string) string { return strings.Repeat(digit, 40) }
	queue := &fetchQueue{t: t, responses: []route{jsonRoute(indexDoc(entry("hosted", nil, release("1.1.0", map[string]any{
		"source": map[string]any{"type": "git", "url": "https://github.com/o/plugins", "commit": commit("b"), "path": "p"},
	}))))}}
	h := mountMarket(t, nil, mountOptions{queue: queue, bundles: []pluginmanager.BundleInfo{
		bundle("hosted", func(b *pluginmanager.BundleInfo) {
			b.Version, b.Update, b.Source = "1.0.0", "git", "github:o/plugins#"+commit("a")+"&path:/p"
		}),
	}})
	result, err := readAll(h.market, urlA, false)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Entries[0].Versions[0].Update {
		t.Fatal("not an update")
	}
}

// msClock is a settable millisecond clock (DSH fake timers).
type msClock struct {
	mu  sync.Mutex
	now int64
}

func (c *msClock) Now() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *msClock) Advance(ms int64) {
	c.mu.Lock()
	c.now += ms
	c.mu.Unlock()
}

func TestSharesConcurrentReadsCachesDocumentsAndRefetches(t *testing.T) {
	clock := &msClock{now: 1_700_000_000_000}
	release := make(chan struct{})
	queue := &fetchQueue{t: t, responses: []route{
		func(request *http.Request) (*http.Response, error) {
			<-release
			return jsonRoute(indexDoc())(request)
		},
		jsonRoute(indexDoc()),
		jsonRoute(map[string]any{"format": 1, "title": "Renamed", "plugins": []any{}}),
	}}
	h := mountMarket(t, map[string]any{"cacheTtlMs": 100}, mountOptions{queue: queue, setup: func(m *PluginMarket) { m.now = clock.Now }})
	var wait sync.WaitGroup
	for range 2 {
		wait.Go(func() {
			if err := searchErr(h.market, urlA); err != nil {
				t.Error(err)
			}
		})
	}
	eventually(t, func() bool { return queue.count() == 1 })
	time.Sleep(20 * time.Millisecond)
	close(release)
	wait.Wait()
	if queue.count() != 1 {
		t.Fatalf("fetches = %d", queue.count())
	}
	if err := searchErr(h.market, urlA); err != nil || queue.count() != 1 {
		t.Fatalf("cached read: %v, %d fetches", err, queue.count())
	}
	if _, err := readAll(h.market, urlA, true); err != nil || queue.count() != 2 {
		t.Fatalf("refresh: %v, %d fetches", err, queue.count())
	}
	clock.Advance(100)
	result, err := readAll(h.market, urlA, false)
	if err != nil || jsonOf(t, result.Title) != "Renamed" || queue.count() != 3 {
		t.Fatalf("expired read: %v, %v, %d fetches", result, err, queue.count())
	}
}

func TestRefusesAnUnconfiguredURLWithoutFetching(t *testing.T) {
	queue := &fetchQueue{t: t}
	h := mountMarket(t, nil, mountOptions{queue: queue})
	matchJSON(t, remoteOf(t, searchErr(h.market, urlB)), `{"code":"plugin-market/unknown-index","details":{"url":"`+urlB+`"}}`)
	if queue.count() != 0 {
		t.Fatal("fetched")
	}
}

// causedError is an Error with a cause (JS `new Error(message, { cause })`).
type causedError struct {
	message string
	cause   error
}

func (e *causedError) Error() string { return e.message }
func (e *causedError) Unwrap() error { return e.cause }

func TestReportsFetchFailuresAndRecordsTheLastError(t *testing.T) {
	queue := &fetchQueue{t: t}
	h := mountMarket(t, map[string]any{"maxBytes": 10}, mountOptions{queue: queue})
	queue.push(fail(&causedError{message: "fetch failed", cause: errors.New("connect ECONNREFUSED")}))
	matchJSON(t, remoteOf(t, searchErr(h.market, urlA)), `{"code":"plugin-market/fetch-failed","details":{"reason":"fetch failed: connect ECONNREFUSED"}}`)
	cyclic := &causedError{message: "loop"}
	cyclic.cause = cyclic
	queue.push(fail(cyclic))
	matchJSON(t, remoteOf(t, searchErr(h.market, urlA)), `{"details":{"reason":"loop: loop: loop: loop: loop"}}`)
	queue.push(fail(errOffline))
	matchJSON(t, remoteOf(t, searchErr(h.market, urlA)), `{"code":"plugin-market/fetch-failed","details":{"reason":"offline"}}`)
	equalJSON(t, h.market.ListIndexes(), `[{"url":"`+urlA+`","error":"Could not fetch `+urlA+`: offline"}]`)
}

// failingReader fails every read with err.
type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) { return 0, r.err }

func TestRefusesUnreadableResponses(t *testing.T) {
	cases := []struct {
		label  string
		answer route
		reason string
	}{
		{"an HTTP failure", respond(404, "missing"), "HTTP 404"},
		{"a declared oversized body", bodyRoute(strings.NewReader("x"), http.Header{"Content-Length": {"11"}}), "body exceeds 10 bytes"},
		{"a streamed oversized body", ok(`{"format":1,"x":"long"}`), "body exceeds 10 bytes"},
		{"a body stream error", bodyRoute(failingReader{errors.New("reset")}, nil), "reset"},
		{"a non-Error body stream error", bodyRoute(failingReader{errors.New("torn")}, nil), "torn"},
	}
	for _, c := range cases {
		t.Run(c.label, func(t *testing.T) {
			h := mountMarket(t, map[string]any{"maxBytes": 10}, mountOptions{queue: &fetchQueue{t: t, responses: []route{c.answer}}})
			matchJSON(t, remoteOf(t, searchErr(h.market, urlA)), `{"code":"plugin-market/fetch-failed","details":{"url":"`+urlA+`","reason":"`+c.reason+`"}}`)
		})
	}
}

func TestReadsAnEmptyBodyAsInvalidJSON(t *testing.T) {
	h := mountMarket(t, nil, mountOptions{queue: &fetchQueue{t: t, responses: []route{ok("")}}})
	result := remoteOf(t, searchErr(h.market, urlA))
	details := result["details"].(map[string]any)
	if result["code"] != CodeInvalidIndex || details["path"] != "$" || !strings.HasPrefix(details["reason"].(string), "must be JSON: ") {
		t.Fatalf("result = %v", result)
	}
}

func TestReportsInvalidEncodingsJSONAndFormatViolations(t *testing.T) {
	queue := &fetchQueue{t: t}
	h := mountMarket(t, nil, mountOptions{queue: queue})
	queue.push(ok(string([]byte{0xff, 0xfe})))
	matchJSON(t, remoteOf(t, searchErr(h.market, urlA)), `{"code":"plugin-market/invalid-index","details":{"path":"$","reason":"must be UTF-8"}}`)
	queue.push(ok("{"))
	result := remoteOf(t, searchErr(h.market, urlA))
	if details := result["details"].(map[string]any); result["code"] != CodeInvalidIndex || !strings.HasPrefix(details["reason"].(string), "must be JSON: ") {
		t.Fatalf("result = %v", result)
	}
	queue.push(jsonRoute(indexDoc(entry("x", nil, release("latest", nil)))))
	matchJSON(t, remoteOf(t, searchErr(h.market, urlA)), `{"code":"plugin-market/invalid-index","details":{"url":"`+urlA+
		`","path":"$.plugins[0].versions[0].version","reason":"must be an exact SemVer version"}}`)
}

func setVolatile(t *testing.T, m *PluginMarket, urls ...string) {
	t.Helper()
	source, err := cosmokit.CreateVolatile(strings2any(urls...))
	if err != nil {
		t.Fatal(err)
	}
	cosmokit.UpdateVolatile(m.config.Indexes, source)
}

func TestKeepsStateOfRemainingSourcesDropsRemovedOnesAndAnnouncesChanges(t *testing.T) {
	queue := &fetchQueue{t: t, responses: []route{jsonRoute(map[string]any{"format": 1, "title": "A", "plugins": []any{}}), fail(errOffline)}}
	h := mountMarket(t, map[string]any{"indexes": strings2any(urlA, urlB)}, mountOptions{queue: queue})
	if err := searchErr(h.market, urlA); err != nil {
		t.Fatal(err)
	}
	if err := searchErr(h.market, urlB); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("B = %v", err)
	}
	var changed int
	if _, err := h.root.On(ChangedEvent, func([]cordis.Value) cordis.EventResult { changed++; return cordis.Continue() }); err != nil {
		t.Fatal(err)
	}
	setVolatile(t, h.market, urlA, "https://user:pw@plain.example/i.json")
	h.root.Emit("loader/volatile-update", []any{[]any{"indexes"}})
	if changed != 1 {
		t.Fatalf("changed = %d", changed)
	}
	equalJSON(t, h.market.ListIndexes()[0], `{"url":"`+urlA+`","title":"A"}`)
	setVolatile(t, h.market, urlA, urlB)
	equalJSON(t, h.market.ListIndexes(), `[{"url":"`+urlA+`","title":"A"},{"url":"`+urlB+`"}]`)
}

func TestIgnoresDocumentsAndFailuresFinishingAfterRemoval(t *testing.T) {
	for _, answer := range []route{jsonRoute(indexDoc()), fail(errOffline)} {
		release := make(chan struct{})
		queue := &fetchQueue{t: t, responses: []route{func(request *http.Request) (*http.Response, error) {
			<-release
			return answer(request)
		}}}
		h := mountMarket(t, nil, mountOptions{queue: queue})
		late := make(chan error, 1)
		go func() { late <- searchErr(h.market, urlA) }()
		eventually(t, func() bool { return queue.count() == 1 })
		setVolatile(t, h.market)
		close(release)
		<-late
		setVolatile(t, h.market, urlA)
		equalJSON(t, h.market.ListIndexes(), `[{"url":"`+urlA+`"}]`)
	}
}

func lastUpdate(t *testing.T, settings *fakeSettings) settingsUpdate {
	t.Helper()
	settings.mu.Lock()
	defer settings.mu.Unlock()
	if len(settings.updates) == 0 {
		t.Fatal("no settings update")
	}
	return settings.updates[len(settings.updates)-1]
}

func TestSavesNormalizedIndexSourcesThroughSettings(t *testing.T) {
	settings := &fakeSettings{}
	h := mountMarket(t, nil, mountOptions{settings: settings})
	if err := h.market.SetIndexes([]string{" https://Market.example/index.json", "http://market.example:8080/i.json"}); err != nil {
		t.Fatal(err)
	}
	update := lastUpdate(t, settings)
	if update.ns != "plugin-market" {
		t.Fatalf("ns = %s", update.ns)
	}
	equalJSON(t, update.patch, `{"indexes":["https://market.example/index.json","http://market.example:8080/i.json"]}`)
}

func TestKeepsAnAlreadyConfiguredUnusableSourceAsWritten(t *testing.T) {
	settings := &fakeSettings{}
	unusable := "https://user:pw@plain.example/index.json"
	h := mountMarket(t, map[string]any{"indexes": strings2any(unusable)}, mountOptions{settings: settings})
	if err := h.market.SetIndexes([]string{unusable, urlA}); err != nil {
		t.Fatal(err)
	}
	equalJSON(t, lastUpdate(t, settings).patch, `{"indexes":["`+unusable+`","`+urlA+`"]}`)
}

func TestCountsANewSpellingOfAKeptSourceAsARepeat(t *testing.T) {
	settings := &fakeSettings{}
	kept := "https://Market.example/index.json"
	h := mountMarket(t, map[string]any{"indexes": strings2any(kept, "https://[")}, mountOptions{settings: settings})
	matchJSON(t, remoteOf(t, h.market.SetIndexes([]string{kept, "https://market.example/index.json"})), `{"details":{"reason":"duplicate"}}`)
	if err := h.market.SetIndexes([]string{"https://[", kept}); err != nil {
		t.Fatal(err)
	}
	equalJSON(t, lastUpdate(t, settings).patch, `{"indexes":["https://[","`+kept+`"]}`)
}

func TestRefusesInvalidIndexURLs(t *testing.T) {
	cases := [][2]string{
		{"not a url", "not-absolute"},
		{"file:///srv/index.json", "scheme"},
		{"https://user:pw@market.example/index.json", "credentials-or-fragment"},
		{"https://market.example/index.json#top", "credentials-or-fragment"},
		{"https://market.example/index.json#", "credentials-or-fragment"},
	}
	for _, c := range cases {
		t.Run(c[0], func(t *testing.T) {
			h := mountMarket(t, nil, mountOptions{settings: &fakeSettings{}})
			matchJSON(t, remoteOf(t, h.market.SetIndexes([]string{c[0]})), `{"code":"plugin-market/invalid-index-url","details":{"url":"`+c[0]+`","reason":"`+c[1]+`"}}`)
		})
	}
}

func TestRefusesARepeatedIndexURL(t *testing.T) {
	h := mountMarket(t, nil, mountOptions{settings: &fakeSettings{}})
	matchJSON(t, remoteOf(t, h.market.SetIndexes([]string{urlA, urlA + " "})),
		`{"code":"plugin-market/invalid-index-url","details":{"url":"`+urlA+`","reason":"duplicate"}}`)
}

func TestRefusesToSaveWithoutSettingsOrAProfileEntry(t *testing.T) {
	h := mountMarket(t, nil, mountOptions{})
	matchJSON(t, remoteOf(t, h.market.SetIndexes([]string{urlA})), `{"code":"plugin-market/settings-unavailable"}`)
	detached := mountMarket(t, nil, mountOptions{settings: &fakeSettings{}, noEntry: true})
	matchJSON(t, remoteOf(t, detached.market.SetIndexes([]string{urlA})), `{"code":"plugin-market/settings-unavailable"}`)
}

func TestListsConfiguredURLsItCannotUseWithTheirRefusal(t *testing.T) {
	queue := &fetchQueue{t: t}
	plain := "https://user:pw@market.example/index.json"
	padded := "https://Market.example/index.json"
	h := mountMarket(t, map[string]any{"indexes": strings2any(plain, padded, plain)}, mountOptions{queue: queue})
	equalJSON(t, h.market.ListIndexes(), `[{"url":"`+plain+`","error":"Index URLs carry no credentials or fragment: `+plain+`"},`+
		`{"url":"`+padded+`","error":"Index URL is not in canonical form; use https://market.example/index.json"}]`)
	matchJSON(t, remoteOf(t, searchErr(h.market, plain)), `{"code":"plugin-market/invalid-index-url","details":{"url":"`+plain+`","reason":"configured"}}`)
	matchJSON(t, remoteOf(t, searchErr(h.market, padded)), `{"code":"plugin-market/invalid-index-url"}`)
	if queue.count() != 0 {
		t.Fatal("fetched")
	}
}

func TestAbortsAnInFlightFetchOnDisposal(t *testing.T) {
	var signal context.Context
	var mu sync.Mutex
	queue := &fetchQueue{t: t, responses: []route{func(request *http.Request) (*http.Response, error) {
		mu.Lock()
		signal = request.Context()
		mu.Unlock()
		return waitForAbort(request)
	}}}
	h := mountMarket(t, nil, mountOptions{queue: queue})
	pending := make(chan error, 1)
	go func() { pending <- searchErr(h.market, urlA) }()
	eventually(t, func() bool { mu.Lock(); defer mu.Unlock(); return signal != nil })
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if signal.Err() == nil {
		t.Fatal("not aborted")
	}
	matchJSON(t, remoteOf(t, <-pending), `{"code":"plugin-market/fetch-failed","details":{"reason":"Plugin market disposed"}}`)
}

var searchable = map[string]any{
	"format": 1,
	"title":  "Market",
	"metadata": map[string]any{
		"categories": map[string]any{"work": map[string]any{"title": map[string]any{"en": "Productivity", "zh": "效率"}}, "fun": map[string]any{"title": "Games"}},
		"labels":     map[string]any{"official": map[string]any{"title": map[string]any{"en": "Official", "zh": "官方"}}, "ui": map[string]any{"title": "UI"}},
		"sortKeys":   map[string]any{"downloads": map[string]any{"title": "Downloads", "order": "desc"}},
	},
	"plugins": []any{
		entry("dsh-weather", map[string]any{
			"description": map[string]any{"en": "Shows the forecast without review", "ja": "天気予報を表示"}, "author": "Kim",
			"metadata": map[string]any{"category": "fun", "labels": []any{"ui"}, "sortKeys": map[string]any{"downloads": 10}},
		}, release("1.0.0", map[string]any{"publishTimestamp": 30})),
		entry("dsh-auto-review", map[string]any{
			"title":    map[string]any{"en": "Automatic review", "zh": "自动代码审查"},
			"metadata": map[string]any{"category": "work", "labels": []any{"official", "ui"}, "keywords": []any{"lint"}, "sortKeys": map[string]any{"downloads": 50}},
		}, release("2.0.0", map[string]any{"publishTimestamp": 10}), release("1.0.0", map[string]any{"publishTimestamp": 40})),
		entry("dsh-notes", map[string]any{"description": "Keep a review checklist", "metadata": map[string]any{"category": "work", "labels": []any{"official"}}},
			release("1.0.0", map[string]any{"publishTimestamp": 20})),
	},
}

func withSearchable(document map[string]any, fields map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range document {
		out[key] = value
	}
	for key, value := range fields {
		out[key] = value
	}
	return out
}

func searching(t *testing.T) func(MarketQuery) []string {
	h := mountMarket(t, nil, mountOptions{queue: &fetchQueue{t: t, responses: []route{jsonRoute(searchable)}}})
	return func(query MarketQuery) []string {
		t.Helper()
		if query.Sort.Kind == "" {
			query.Sort.Kind = SortIndex
		}
		if query.Limit == 0 {
			query.Limit = 100
		}
		result, err := h.market.Search(urlA, query)
		if err != nil {
			t.Fatal(err)
		}
		return names(result)
	}
}

func text(value string) *string { return &value }

func expectNames(t *testing.T, got []string, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("names = %q, want %q", got, want)
	}
}

func TestPreservesPublisherOrderThroughCategoryAndLabelFilters(t *testing.T) {
	query := searching(t)
	expectNames(t, query(MarketQuery{}), "dsh-weather", "dsh-auto-review", "dsh-notes")
	expectNames(t, query(MarketQuery{Labels: []string{"ui"}}), "dsh-weather", "dsh-auto-review")
	expectNames(t, query(MarketQuery{Category: text("work")}), "dsh-auto-review", "dsh-notes")
	expectNames(t, query(MarketQuery{Labels: []string{"official", "ui"}}), "dsh-auto-review")
	expectNames(t, query(MarketQuery{Category: text("fun"), Labels: []string{"official"}}))
	expectNames(t, query(MarketQuery{Category: text("missing")}))
	expectNames(t, query(MarketQuery{Labels: []string{"missing"}}))
}

func TestMatchesText(t *testing.T) {
	cases := []struct {
		label, text string
		want        []string
	}{
		{"a typo of a word", "revew", []string{"dsh-weather", "dsh-auto-review", "dsh-notes"}},
		{"a word prefix", "auto", []string{"dsh-auto-review"}},
		{"words that must all match, across fields", "forecast kim", []string{"dsh-weather"}},
		{"a keyword", "lint", []string{"dsh-auto-review"}},
		{"Chinese title text", "代码审查", []string{"dsh-auto-review"}},
		{"one CJK character", "审", []string{"dsh-auto-review"}},
		{"the last CJK character of a run", "查", []string{"dsh-auto-review"}},
		{"Japanese description text", "天気", []string{"dsh-weather"}},
		{"a localized category title", "效率", []string{"dsh-auto-review", "dsh-notes"}},
		{"a label title", "official", []string{"dsh-auto-review", "dsh-notes"}},
		{"upper case", "KIM", []string{"dsh-weather"}},
		{"words from different plugins", "forecast lint", nil},
		{"a short word with a typo", "dsx", nil},
		{"text without words", " -- ", []string{"dsh-weather", "dsh-auto-review", "dsh-notes"}},
	}
	for _, c := range cases {
		t.Run(c.label, func(t *testing.T) {
			expectNames(t, searching(t)(MarketQuery{Text: text(c.text)}), c.want...)
		})
	}
}

func TestRanksTextMatchesByRelevance(t *testing.T) {
	query := searching(t)
	expectNames(t, query(MarketQuery{Text: text("review")}), "dsh-weather", "dsh-auto-review", "dsh-notes")
	if got := query(MarketQuery{Text: text("review"), Sort: MarketSort{Kind: SortRelevance}}); got[0] != "dsh-auto-review" {
		t.Fatalf("relevance = %v", got)
	}
	expectNames(t, query(MarketQuery{Text: text("checklist review"), Sort: MarketSort{Kind: SortRelevance}}), "dsh-notes")
	expectNames(t, query(MarketQuery{Sort: MarketSort{Kind: SortRelevance}}), "dsh-weather", "dsh-auto-review", "dsh-notes")
}

func TestOrdersByLatestPublishTimeOrASortKey(t *testing.T) {
	query := searching(t)
	expectNames(t, query(MarketQuery{Sort: MarketSort{Kind: SortPublished, Direction: "desc"}}), "dsh-auto-review", "dsh-weather", "dsh-notes")
	expectNames(t, query(MarketQuery{Sort: MarketSort{Kind: SortPublished, Direction: "asc"}}), "dsh-notes", "dsh-weather", "dsh-auto-review")
	expectNames(t, query(MarketQuery{Sort: MarketSort{Kind: SortKey, ID: "downloads", Direction: "desc"}}), "dsh-auto-review", "dsh-weather", "dsh-notes")
	expectNames(t, query(MarketQuery{Sort: MarketSort{Kind: SortKey, ID: "downloads", Direction: "asc"}}), "dsh-weather", "dsh-auto-review", "dsh-notes")
	expectNames(t, query(MarketQuery{Sort: MarketSort{Kind: SortKey, ID: "missing", Direction: "asc"}}), "dsh-weather", "dsh-auto-review", "dsh-notes")
}

func TestPagesMatchesWithTheirTotal(t *testing.T) {
	h := mountMarket(t, nil, mountOptions{queue: &fetchQueue{t: t, responses: []route{jsonRoute(searchable)}}})
	page := func(offset, limit float64) *MarketSearchResult {
		t.Helper()
		result, err := h.market.Search(urlA, MarketQuery{Sort: MarketSort{Kind: SortIndex}, Offset: offset, Limit: limit})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	first := page(0, 2)
	metadata, _ := json.Marshal(searchable["metadata"])
	matchJSON(t, first, `{"url":"`+urlA+`","title":"Market","total":3,"nextOffset":2,"metadata":`+string(metadata)+`}`)
	var defaults []string
	for _, item := range first.Entries {
		defaults = append(defaults, item.Name+"@"+item.DefaultVersion)
	}
	if !reflect.DeepEqual(defaults, []string{"dsh-weather@1.0.0", "dsh-auto-review@2.0.0"}) {
		t.Fatalf("defaults = %v", defaults)
	}
	last := page(2, 2)
	matchJSON(t, last, fmt.Sprintf(`{"total":3,"nextOffset":null,"fetchedAt":%d}`, first.FetchedAt))
	expectNames(t, names(last), "dsh-notes")
	matchJSON(t, page(5, 2), `{"entries":[],"total":3,"nextOffset":null}`)
	if h.manager.listed != 3 {
		t.Fatalf("listBundles calls = %d", h.manager.listed)
	}
}

func TestNamesANewDocumentWithANewFetchTime(t *testing.T) {
	clock := &msClock{now: 1000}
	queue := &fetchQueue{t: t, responses: []route{jsonRoute(searchable), jsonRoute(searchable)}}
	h := mountMarket(t, nil, mountOptions{queue: queue, setup: func(m *PluginMarket) { m.now = clock.Now }})
	fetchedAt := func(refresh bool) int64 {
		t.Helper()
		result, err := readAll(h.market, urlA, refresh)
		if err != nil {
			t.Fatal(err)
		}
		return result.FetchedAt
	}
	if got := fetchedAt(false); got != 1000 {
		t.Fatalf("first = %d", got)
	}
	clock.Advance(5)
	if got := fetchedAt(false); got != 1000 {
		t.Fatalf("cached = %d", got)
	}
	if got := fetchedAt(true); got != 1005 {
		t.Fatalf("refreshed = %d", got)
	}
}

func TestRefusesInvalidPagesWithoutFetching(t *testing.T) {
	cases := []struct {
		offset, limit float64
		field         string
	}{
		{-1, 10, "offset"}, {0.5, 10, "offset"}, {0, 0, "limit"}, {0, 101, "limit"}, {0, 1.5, "limit"},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%v/%v", c.offset, c.limit), func(t *testing.T) {
			queue := &fetchQueue{t: t}
			h := mountMarket(t, nil, mountOptions{queue: queue})
			_, err := h.market.Search(urlA, MarketQuery{Sort: MarketSort{Kind: SortIndex}, Offset: c.offset, Limit: c.limit})
			matchJSON(t, remoteOf(t, err), `{"code":"plugin-market/invalid-query","details":{"field":"`+c.field+`","reason":"range"}}`)
			if queue.count() != 0 {
				t.Fatal("fetched")
			}
		})
	}
}

func TestReadsOnePluginByNameFromTheCachedDocument(t *testing.T) {
	queue := &fetchQueue{t: t, responses: []route{jsonRoute(searchable)}}
	h := mountMarket(t, nil, mountOptions{queue: queue, bundles: []pluginmanager.BundleInfo{
		bundle("dsh-notes", func(b *pluginmanager.BundleInfo) { b.Version = "1.0.0" }),
	}})
	found, err := h.market.Entry(urlA, "dsh-notes")
	if err != nil {
		t.Fatal(err)
	}
	matchJSON(t, found, `{"name":"dsh-notes","defaultVersion":"1.0.0","installation":{"status":"installed"}}`)
	if missing, err := h.market.Entry(urlA, "dsh-missing"); err != nil || missing != nil {
		t.Fatalf("missing = %v, %v", missing, err)
	}
	if queue.count() != 1 {
		t.Fatalf("fetches = %d", queue.count())
	}
	_, err = h.market.Entry(urlB, "dsh-notes")
	matchJSON(t, remoteOf(t, err), `{"code":"plugin-market/unknown-index"}`)
}

func TestKeepsIndexOrderAmongEqualSortKeyValues(t *testing.T) {
	valued := func(name string, downloads any, set bool) map[string]any {
		sortKeys := map[string]any{}
		if set {
			sortKeys["downloads"] = downloads
		}
		return entry(name, map[string]any{"metadata": map[string]any{"sortKeys": sortKeys}})
	}
	document := withSearchable(searchable, map[string]any{"plugins": []any{
		valued("a", nil, false), valued("b", 1, true), valued("c", nil, false), valued("d", 2, true), valued("e", 1, true),
		valued("f", 0, true), valued("g", nil, true), entry("h", nil), entry("i", map[string]any{"metadata": nil}),
	}})
	h := mountMarket(t, nil, mountOptions{queue: &fetchQueue{t: t, responses: []route{jsonRoute(document)}}})
	for direction, want := range map[string][]string{
		"asc":  {"f", "b", "e", "d", "a", "c", "g", "h", "i"},
		"desc": {"d", "b", "e", "f", "a", "c", "g", "h", "i"},
	} {
		result, err := h.market.Search(urlA, MarketQuery{Sort: MarketSort{Kind: SortKey, ID: "downloads", Direction: direction}, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		expectNames(t, names(result), want...)
	}
}

func TestSplitsAndNormalizesText(t *testing.T) {
	document := map[string]any{"format": 1, "title": "Scripts", "plugins": []any{
		entry("p-md", map[string]any{"description": "支持Markdown预览"}),
		entry("p-vue", map[string]any{"title": "Vue插件"}),
		entry("p-coffee", map[string]any{"title": "コーヒーサーバー"}),
		entry("p-sasaki", map[string]any{"author": "佐々木"}),
		entry("p-full", map[string]any{"title": "ＡＢＣ Tools", "metadata": map[string]any{"keywords": []any{"internationalization"}}}),
		entry("p-cafe", map[string]any{"description": "café menu"}),
		entry("p-hangul", map[string]any{"title": "한국어"}),
		entry("p-kana", map[string]any{"title": "ﾊﾟｿｺﾝ"}),
		entry("p-kabu", map[string]any{"author": "株"}),
	}}
	cases := []struct {
		label, text string
		want        []string
	}{
		{"CJK text after Latin text", "预览", []string{"p-md"}},
		{"Latin text between CJK text", "markdown", []string{"p-md"}},
		{"CJK text after a Latin word", "插件", []string{"p-vue"}},
		{"katakana with the prolonged sound mark", "ヒー", []string{"p-coffee"}},
		{"a later katakana word", "サーバー", []string{"p-coffee"}},
		{"the iteration mark", "々木", []string{"p-sasaki"}},
		{"full-width letters as ASCII", "abc", []string{"p-full"}},
		{"a decomposed accent as its composed form", "café", []string{"p-cafe"}},
		{"decomposed Hangul as composed syllables", "국어", []string{"p-hangul"}},
		{"half-width katakana as full-width", "パソコン", []string{"p-kana"}},
		{"a compatibility character as its decomposition", "㈱", []string{"p-kabu"}},
		{"a long word two edits away", "internaxionalizatiox", []string{"p-full"}},
		{"a long word three edits away", "internaxionalixatiox", nil},
	}
	for _, c := range cases {
		t.Run(c.label, func(t *testing.T) {
			h := mountMarket(t, nil, mountOptions{queue: &fetchQueue{t: t, responses: []route{jsonRoute(document)}}})
			result, err := h.market.Search(urlA, MarketQuery{Text: text(c.text), Sort: MarketSort{Kind: SortIndex}, Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			expectNames(t, names(result), c.want...)
		})
	}
}

func TestAnswersLaterPagesFromAPinnedDocumentAfterItExpires(t *testing.T) {
	clock := &msClock{now: 1000}
	queue := &fetchQueue{t: t, responses: []route{jsonRoute(searchable), jsonRoute(withSearchable(searchable, map[string]any{"title": "Replaced"}))}}
	h := mountMarket(t, map[string]any{"cacheTtlMs": 100}, mountOptions{queue: queue, setup: func(m *PluginMarket) { m.now = clock.Now }})
	page := func(offset float64, fetchedAt *float64) *MarketSearchResult {
		t.Helper()
		result, err := h.market.Search(urlA, MarketQuery{Sort: MarketSort{Kind: SortIndex}, Offset: offset, Limit: 2, FetchedAt: fetchedAt})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	first := page(0, nil)
	pinned := float64(first.FetchedAt)
	clock.Advance(100)
	matchJSON(t, page(2, &pinned), fmt.Sprintf(`{"title":"Market","fetchedAt":%d}`, first.FetchedAt))
	if queue.count() != 1 {
		t.Fatalf("fetches = %d", queue.count())
	}
	matchJSON(t, page(2, nil), `{"title":"Replaced","fetchedAt":1100}`)
	matchJSON(t, page(2, &pinned), `{"title":"Replaced","fetchedAt":1100}`)
	if queue.count() != 2 {
		t.Fatalf("fetches = %d", queue.count())
	}
}

func TestGivesANewDocumentANewFetchTimeWithinTheSameMillisecond(t *testing.T) {
	clock := &msClock{now: 1000}
	queue := &fetchQueue{t: t, responses: []route{jsonRoute(searchable), jsonRoute(searchable)}}
	h := mountMarket(t, nil, mountOptions{queue: queue, setup: func(m *PluginMarket) { m.now = clock.Now }})
	for i, refresh := range []bool{false, true} {
		result, err := readAll(h.market, urlA, refresh)
		if err != nil {
			t.Fatal(err)
		}
		if result.FetchedAt != int64(1000+i) {
			t.Fatalf("fetchedAt = %d", result.FetchedAt)
		}
	}
}
